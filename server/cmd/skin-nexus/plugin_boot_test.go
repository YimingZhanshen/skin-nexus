package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/account"
	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/union"
	"skin-nexus/server/internal/webapi"
)

func pluginPlayer(t *testing.T, db *store.Mysql) (int64, int64, string) {
	t.Helper()
	uid, err := db.CreateUserAdmin(t.Context(), "owner", "owner", "", 3)
	if err != nil {
		t.Fatal(err)
	}
	pid, uuid, err := db.CreatePlayer(t.Context(), uid, "Before")
	if err != nil {
		t.Fatal(err)
	}
	return uid, pid, uuid
}

func waitPluginJob(t *testing.T, q *jobs.Store, id string) jobs.Job {
	t.Helper()
	timeout := time.After(6 * time.Second)
	for {
		j, err := q.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if j.State == "done" || j.State == "failed" {
			return j
		}
		select {
		case <-timeout:
			t.Fatal("job did not finish", j.State, j.LastError)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

type retirementBarrier struct {
	pluginAccount
	entered  chan struct{}
	draining <-chan struct{}
}

func (a retirementBarrier) DeletePlayer(ctx context.Context, uid, pid int64, meta plugin.AccountCallMeta) error {
	close(a.entered)
	select {
	case <-a.draining:
		return a.pluginAccount.DeletePlayer(ctx, uid, pid, meta)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestRestoredDeletionWaitsForUnion(t *testing.T) {
	db := pluginDatabase(t)
	ctx := t.Context()
	uid, pid, uuid := pluginPlayer(t, db)
	root := t.TempDir()
	pluginFiles(t, root, "owner", `{"name":"owner","version":"1.0.0","entrypoint":"index.js","hookApi":2,"permissions":["schedule:jobs","players:write"],"jobs":[{"name":"remove"}]}`,
		`skin.jobs.register("remove",function(j){return {done:skin.players.delete(j.payload.pid).ok}})`)
	if err := db.SetOption(ctx, "plugin_enabled:owner", "1"); err != nil {
		t.Fatal(err)
	}
	q := jobs.New(db.DBX())
	if err := q.Create(ctx, jobs.Job{ID: "retire", Plugin: "owner", Handler: "remove", OwnerUID: uid, State: "paused", Payload: fmt.Appendf(nil, `{"pid":%d}`, pid), MaxAttempts: 1}); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	m := loadPluginHost(t, plugin.RuntimeConfig{Dir: root, Jobs: q, JobsReady: ready, Store: pluginStore{st: db}})
	defer m.Close()
	b := webapi.New(db, nil, nil)
	b.UnionTasks = jobs.NewBackground(1, 1)
	defer b.UnionTasks.Shutdown(ctx)
	b.Account = &account.Service{Store: db, CheckGuard: m.CheckGuard, UnionRetire: b.SyncProfileDelete}
	entered, draining := make(chan struct{}), make(chan struct{})
	m.SetAccountService(retirementBarrier{pluginAccount{svc: b.Account, signer: m.PluginSigner}, entered, draining})
	// Cross a complete production polling interval with an account bridge
	// but no outbound yet. The direct worker test also drives this tick.
	<-time.After(1100 * time.Millisecond)
	if j, err := q.Get(ctx, "retire"); err != nil || j.State != "queued" || !j.StartedAt.IsZero() {
		t.Fatal("claimed during startup", j.State, err)
	}
	sent := make(chan string, 2)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent <- r.Method + " " + r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hub.Close()
	out, err := union.NewOutbound(union.Config{Enabled: true, ApiRoot: hub.URL}, hub.Client())
	if err != nil {
		t.Fatal(err)
	}
	b.MountUnion(out, nil, nil)
	close(ready)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("restored job did not enter account bridge")
	}
	// Admit a host hook to observe the production shutdown signal. The
	// claimed job cannot enter its deletion transaction before that signal.
	hooked := make(chan struct{})
	if err := m.Bus().OnUserLifecycle(func(inner context.Context, _ plugin.UserLifecycleEvent) error {
		close(hooked)
		<-inner.Done()
		if inner.Err() == context.Canceled {
			close(draining)
		}
		return nil
	}, plugin.HostOptions{TimeoutMS: 1000}); err != nil {
		t.Fatal(err)
	}
	m.EmitUserLifecycle(ctx, plugin.UserLifecycleEvent{})
	select {
	case <-hooked:
	case <-time.After(time.Second):
		t.Fatal("shutdown observer did not start")
	}
	grace, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if err := b.UnionTasks.DrainAfter(grace, func() error { return m.Shutdown(grace) }); err != nil || grace.Err() != nil {
		t.Fatal("producer drain", err, grace.Err())
	}
	if j := waitPluginJob(t, q, "retire"); j.State != "done" || j.Attempts != 0 {
		t.Fatal("delete job", j.State, j.LastError)
	}
	select {
	case request := <-sent:
		if request != "DELETE /profile/"+uuid || len(sent) != 0 {
			t.Fatal("unexpected retirement", request)
		}
	default:
		t.Fatal("committed deletion without Union retirement")
	}
}

func TestRejectedUnionAuditUsesMutationDeadline(t *testing.T) {
	db := pluginDatabase(t)
	uid, pid, _ := pluginPlayer(t, db)
	db.DB().SetMaxOpenConns(1)
	b := webapi.New(db, nil, nil)
	q := jobs.NewBackground(1, 0)
	b.UnionTasks = q
	release := make(chan struct{})
	defer func() { close(release); q.Shutdown(t.Context()) }()
	if !q.TryGo(func(context.Context) { <-release }) {
		t.Fatal("could not saturate queue")
	}
	out, err := union.NewOutbound(union.Config{Enabled: true, ApiRoot: "https://hub.invalid"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.MountUnion(out, nil, nil)
	// After the mutation commits, occupy the only real SQL connection just
	// before the production continuation attempts its failure audit.
	var held *sql.Conn
	var before int64
	svc := &account.Service{Store: db, UnionRetire: func(ctx context.Context, uuid, name string) {
		held, err = db.DB().Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		before = db.DB().Stats().WaitCount
		b.SyncProfileDelete(ctx, uuid, name)
	}}
	defer func() {
		if held != nil {
			held.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := (pluginAccount{svc: svc}).DeletePlayer(ctx, uid, pid, plugin.AccountCallMeta{}); err != nil {
		t.Fatal(err)
	}
	if held == nil || db.DB().Stats().WaitCount <= before || ctx.Err() != nil || time.Since(start) > time.Second {
		t.Fatal("audit missed caller deadline", time.Since(start), ctx.Err())
	}
}

func TestBusyRouteGuardRespectsJobDeadline(t *testing.T) {
	ctx := t.Context()
	db := pluginDatabase(t)
	uid, pid, _ := pluginPlayer(t, db)
	root := t.TempDir()
	pluginFiles(t, root, "policy", `{"name":"policy","version":"1.0.0","entrypoint":"index.js","hookApi":2,"permissions":["auth:guards","store:kv","http:routes"],"routes":[{"method":"GET","path":"/busy","tier":"public","timeoutMS":10000}]}`,
		`skin.guards.on("player.rename.check",function(){return true},{onError:"deny"})
skin.route("GET","/busy",function(){skin.store.kv.set("entered","yes");while(true){}})`)
	pluginFiles(t, root, "writer", `{"name":"writer","version":"1.0.0","entrypoint":"index.js","hookApi":2,"permissions":["schedule:jobs","players:write"],"jobs":[{"name":"rename","timeoutMS":100,"maxAttempts":1}]}`,
		`skin.jobs.register("rename",function(j){return {get done(){return skin.players.rename(j.payload.pid,"After").ok}}})`)
	q := jobs.New(db.DBX())
	m := loadPluginHost(t, plugin.RuntimeConfig{Dir: root, Jobs: q, Store: pluginStore{st: db}, AuthTimeout: 5 * time.Second})
	defer m.Close()
	for _, name := range []string{"policy", "writer"} {
		if err := m.Enable(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	m.SetAccountService(pluginAccount{svc: &account.Service{Store: db, CheckGuard: m.CheckGuard}, signer: m.PluginSigner})
	busy, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(busy, "GET", "/api/plugins/policy/busy", nil))
	}()
	defer func() { cancel(); <-done }()
	timeout := time.After(4 * time.Second)
	for {
		if _, _, ok, err := db.GetPluginKV(ctx, "policy", "", "entered"); err != nil {
			t.Fatal(err)
		} else if ok {
			break
		}
		select {
		case <-timeout:
			t.Fatal("route never held the guard VM")
		case <-done:
			t.Fatal("route exited early")
		case <-time.After(time.Millisecond):
		}
	}
	if err := q.Create(ctx, jobs.Job{ID: "rename", Plugin: "writer", Handler: "rename", OwnerUID: uid, State: "queued", Payload: fmt.Appendf(nil, `{"pid":%d}`, pid), MaxAttempts: 1}); err != nil {
		t.Fatal(err)
	}
	j := waitPluginJob(t, q, "rename")
	if j.State != "failed" || !strings.Contains(j.LastError, "timeout") || j.FinishedAt.Sub(j.StartedAt) > time.Second {
		t.Fatal("unbounded nested guard", j.State, j.LastError, j.FinishedAt.Sub(j.StartedAt))
	}
	select {
	case <-done:
		t.Fatal("job waited for the route")
	default:
	}
	if list := m.List(); list[0].Name != "policy" || !strings.Contains(list[0].LastError, "timeout") {
		t.Fatal("no guard admission timeout")
	}
	if p, err := db.PlayerByID(ctx, pid); err != nil || p.Name != "Before" {
		t.Fatal("write escaped guard", err)
	}
}
