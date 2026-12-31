package plugin

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/jobs"
)

func TestClaimOverlapsRetirement(t *testing.T) {
	for _, op := range []string{"disable", "reload", "upgrade", "uninstall", "purge"} {
		t.Run(op, func(t *testing.T) {
			q := jobStore(t)
			m := newJobHost(t, putPlugin(t, "probe", probeManifest, probeScript), q)
			ctx := t.Context()
			if err := q.Create(ctx, jobs.Job{ID: "claim", Plugin: "probe", Handler: "watch", State: "queued", OwnerUID: 1, Payload: []byte("{}"), MaxAttempts: 1}); err != nil {
				t.Fatal(err)
			}
			claimed, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				j, err := q.Claim(ctx, "worker", time.Now(), time.Minute)
				if err != nil || j == nil {
					t.Error("claim", err)
					close(claimed)
					return
				}
				m.mu.RLock()
				inst := m.instances["probe"]
				rt, sem := inst.jobRt, inst.jobSem
				m.mu.RUnlock()
				close(claimed)
				<-release
				m.runClaimedJob(ctx, "worker", j, rt, sem)
			}()
			<-claimed
			var err error
			switch op {
			case "disable":
				err = m.Disable(ctx, "probe")
			case "reload":
				err = m.Reload(ctx, "probe")
			case "upgrade":
				pkg := filepath.Join(t.TempDir(), "probe.zip")
				writeZip(t, pkg, map[string]string{"plugin.json": strings.Replace(probeManifest, "1.0.0", "2.0.0", 1), "index.js": probeScript})
				_, err = m.InstallBundle(ctx, pkg, InstallOptions{AcceptUnverified: true})
			case "uninstall", "purge":
				err = m.Uninstall(ctx, "probe", op == "purge")
			}
			close(release)
			<-done
			if err != nil {
				t.Fatal(err)
			}
			j, err := q.Get(ctx, "claim")
			if op == "purge" {
				if !errors.Is(err, jobs.ErrNotFound) {
					t.Fatal("retired worker restored a purged claim", err)
				}
				return
			}
			want := "paused"
			if op == "reload" || op == "upgrade" {
				want = "queued"
			}
			if err != nil || j.State != want || j.Attempts != 0 || j.LeaseOwner != "" {
				t.Fatalf("unexecuted step %+v %v", j, err)
			}
			if op == "uninstall" {
				if j.LastError != jobs.HandlerUnavailable {
					t.Fatal("missing reason", j.LastError)
				}
				return
			}
			if err := m.Enable(ctx, "probe"); err != nil {
				t.Fatal(err)
			}
			m.SetAccountService(&fakeAccount{})
			m.runOneJob("retry")
			if j, err := q.Get(ctx, "claim"); err != nil || j.State != "done" {
				t.Fatal(j, err)
			}
		})
	}
}

func TestRemovedJobHandlerParksUntilRestored(t *testing.T) {
	ctx := t.Context()
	q := jobStore(t)
	m := newJobHost(t, putPlugin(t, "probe", probeManifest, probeScript), q)
	create := func(id, state string) {
		t.Helper()
		if err := q.Create(ctx, jobs.Job{ID: id, Plugin: "probe", Handler: "watch", State: state, Payload: []byte("{}"), MaxAttempts: 1}); err != nil {
			t.Fatal(err)
		}
	}
	create("queued", "queued")
	create("paused", "paused")
	pkg := makeUnsignedBundle(t, t.TempDir(), "probe", "2.0.0")
	if _, err := m.InstallBundle(ctx, pkg, InstallOptions{AcceptUnverified: true}); err != nil {
		t.Fatal(err)
	}
	check := func(id, state, reason string) {
		t.Helper()
		j, err := q.Get(ctx, id)
		if err != nil || j.State != state || j.LastError != reason || j.Attempts != 0 {
			t.Fatalf("job %+v, %v", j, err)
		}
	}
	check("queued", "paused", jobs.HandlerUnavailable)
	check("paused", "paused", jobs.HandlerUnavailable)
	create("late", "queued")
	m.SetAccountService(&fakeAccount{})
	m.runOneJob("late")
	check("late", "paused", jobs.HandlerUnavailable)
	if j, err := q.Claim(ctx, "idle", time.Now(), time.Minute); err != nil || j != nil {
		t.Fatal("job kept spinning", j, err)
	}
	m.SetAccountService(nil)
	if err := m.Rollback(ctx, "probe"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"queued", "paused", "late"} {
		check(id, "queued", "")
	}
}

func TestNativeGetterUsesStepDeadline(t *testing.T) {
	manifest := strings.Replace(probeManifest, `"schedule:jobs"`, `"schedule:jobs","players:read"`, 1)
	root := putPlugin(t, "probe", strings.Replace(manifest, "2000", "100", 1), `
		skin.jobs.register("watch", function(){return {get done(){skin.players.list();return true}}})
	`)
	m := newJobHost(t, root, jobStore(t))
	a := &blockingJobAccount{started: make(chan struct{})}
	m.SetAccountService(a)
	// Keep the parent alive well beyond the step's 100 ms budget.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	start := time.Now()
	_, err := m.instances["probe"].jobRt.runJobStep(ctx, &jobs.Job{Handler: "watch", OwnerUID: 1, Payload: []byte("{}")})
	if !errors.Is(err, errTimeout) || ctx.Err() != nil || time.Since(start) > time.Second {
		t.Fatal(time.Since(start), err, ctx.Err())
	}
	select {
	case <-a.started:
	default:
		t.Fatal("getter did not call the account bridge")
	}
}

type blockingFilterStore struct {
	*memPlatformStore
	budget time.Duration
}

func (s *blockingFilterStore) GetPluginKV(ctx context.Context, plugin, ns, key string) (string, *time.Time, bool, error) {
	deadline, _ := ctx.Deadline()
	s.budget = time.Until(deadline)
	<-ctx.Done()
	return "", nil, false, ctx.Err()
}

func TestProfileGetterUsesStoreDeadline(t *testing.T) {
	root := putPlugin(t, "filter", `{"name":"filter","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["profiles:read","store:kv"]}`, `
	skin.hooks.onUserProfileFilter(function(){return {get SKIN(){return skin.store.kv.get("probe")}}},{timeoutMS:100})
	`)
	st := &blockingFilterStore{memPlatformStore: newMemPlatformStore()}
	m := NewHost(RuntimeConfig{Dir: root, Store: st})
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(t.Context(), "filter"); err != nil {
		t.Fatal(err)
	}
	m.ProfileFilter(t.Context(), &UserProfileFilter{})
	if st.budget <= 0 || st.budget > 100*time.Millisecond || m.instances["filter"].rt.timeouts != 1 {
		t.Fatal("store budget", st.budget)
	}
}
