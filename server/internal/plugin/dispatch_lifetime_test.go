package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestRetainedVMResultsAreSnapshots(t *testing.T) {
	const manifest = `{"name":"probe","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["auth:guards","profiles:read","http:routes"],"routes":[{"method":"GET","path":"/read","tier":"public"}]}`
	root := putPlugin(t, "probe", manifest, `
	let shared, bytes=new Uint8Array(128)
	function update(obj, value) {
		if (!shared) shared=obj
		shared.message=shared.SKIN=value
		shared.allow=false
		bytes.fill(Number(value))
		return shared
	}
	skin.route("GET","/read",function(req){
		let result=update(req.query,req.query.id)
		return {status:201,body:{map:result,bytes:bytes,headers:req.headers}}
	})
	skin.guards.on("auth.join.check",function(e){return update(e,e.playerName)},{onError:"deny"})
	skin.hooks.onUserProfileFilter(function(p){return update(p.textures,p.playerName)})
	`)
	m := NewHost(RuntimeConfig{Dir: root, Store: newMemPlatformStore(), AuthTimeout: 3 * time.Second, HookTimeout: 3 * time.Second, RouteTimeout: 3 * time.Second})
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(t.Context(), "probe"); err != nil {
		t.Fatal(err)
	}
	handler := m.Handler()
	read := func(id string) []byte {
		req := httptest.NewRequest("GET", "/api/plugins/probe/read?id="+id, nil)
		req.Header.Set("X-Request-ID", id)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 201 {
			t.Errorf("status %d", w.Code)
		}
		return w.Body.Bytes()
	}
	check := func(data []byte, n int) {
		var got struct {
			Map, Headers map[string]any
			Bytes        []byte
		}
		id := fmt.Sprint(n)
		if err := json.Unmarshal(data, &got); err != nil || got.Map["message"] != id || got.Headers["x-request-id"] != id || len(got.Bytes) != 128 {
			t.Errorf("wrong response for %d: %s", n, data)
			return
		}
		for _, v := range got.Bytes {
			if v != byte(n) {
				t.Errorf("torn typed array: %d != %d", v, n)
				return
			}
		}
	}
	// Retain the raw result across another call before reading it.
	rt := m.instances["probe"].rt
	call := func(id string) []byte {
		_, data := rt.callRoute(t.Context(), rt.routes[0], map[string]any{"query": map[string]any{"id": id}, "headers": map[string]string{"x-request-id": id}}, nil)
		return data
	}
	first := call("1")
	call("2")
	check(first, 1)
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			for j := range 30 {
				n := worker*30 + j + 1
				id := fmt.Sprint(n)
				check(read(id), n)
				err := m.CheckGuard(t.Context(), "auth.join.check", EventPayload{PlayerName: id})
				var ge *GuardError
				if !errors.As(err, &ge) || ge.Message != id {
					t.Errorf("guard %s: %v", id, err)
				}
				p := UserProfileFilter{PlayerName: id}
				m.ProfileFilter(t.Context(), &p)
				if p.TexturesURL["SKIN"] != id {
					t.Errorf("filter %s: %v", id, p.TexturesURL)
				}
			}
		})
	}
	wg.Wait()
}

type guardedActivationStore struct {
	*memPlatformStore
	barrier func() error
}

func (s *guardedActivationStore) WithPluginActivation(ctx context.Context, fn func(context.Context) error) error {
	if s.barrier != nil {
		if err := s.barrier(); err != nil {
			return err
		}
	}
	return s.memPlatformStore.WithPluginActivation(ctx, fn)
}

func TestGuardPolicyDuringManagedSwap(t *testing.T) {
	for _, mode := range []string{"upgrade", "rollback", "reject", "restoreFailure"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			st := &guardedActivationStore{memPlatformStore: newMemPlatformStore()}
			m := NewHost(RuntimeConfig{Dir: t.TempDir(), Store: st})
			defer m.Close()
			pack := func(version string) string {
				path := filepath.Join(t.TempDir(), "guard.zip")
				writeZip(t, path, map[string]string{"plugin.json": fmt.Sprintf(`{"name":"policy","version":"%s","hookApi":2,"entrypoint":"index.js","permissions":["auth:guards"]}`, version),
					"index.js": `for (let kind of ["user.registration.check","auth.login.check","auth.join.check","player.rename.check"]) skin.guards.on(kind,function(){return false},{onError:"deny"})
				skin.guards.on("profile.update.check",function(){return true},{onError:"allow"})`})
				return path
			}
			install := func(path string) error {
				_, err := m.InstallBundle(ctx, path, InstallOptions{AcceptUnverified: true, Consent: true})
				return err
			}
			if err := install(pack("1.0.0")); err != nil {
				t.Fatal(err)
			}
			if err := m.Enable(ctx, "policy"); err != nil {
				t.Fatal(err)
			}
			second := pack("2.0.0")
			if mode == "rollback" {
				if err := install(second); err != nil {
					t.Fatal(err)
				}
			}
			entered, proceed := make(chan struct{}), make(chan error)
			stop := make(chan struct{})
			defer close(stop)
			st.barrier = func() error {
				select {
				case entered <- struct{}{}:
				case <-stop:
					return context.Canceled
				}
				select {
				case err := <-proceed:
					return err
				case <-stop:
					return context.Canceled
				}
			}
			done := make(chan error, 1)
			go func() {
				if mode == "rollback" {
					done <- m.Rollback(ctx, "policy")
				} else {
					done <- install(second)
				}
			}()
			check := func(code string) {
				t.Helper()
				for _, kind := range []string{"user.registration.check", "auth.login.check", "auth.join.check", "player.rename.check"} {
					err := m.CheckGuard(ctx, kind, EventPayload{})
					var ge *GuardError
					if !errors.As(err, &ge) || ge.Code != code {
						t.Fatalf("%s: %v", kind, err)
					}
				}
				if err := m.CheckGuard(ctx, "profile.update.check", EventPayload{}); err != nil {
					t.Fatal(err)
				}
			}
			await := func() {
				t.Helper()
				select {
				case <-entered:
				case err := <-done:
					t.Fatal("unexpected completion", err)
				case <-time.After(5 * time.Second):
					t.Fatal("no activation")
				}
				check("plugin.guard_unavailable")
				if err := m.SetGuardsBypassed(ctx, true); err != nil {
					t.Fatal(err)
				}
				if err := m.CheckGuard(ctx, "auth.join.check", EventPayload{}); err != nil {
					t.Fatal(err)
				}
				if err := m.SetGuardsBypassed(ctx, false); err != nil {
					t.Fatal(err)
				}
			}
			await()
			reject := mode == "reject" || mode == "restoreFailure"
			if reject {
				proceed <- errors.New("candidate rejected")
				await()
			}
			if mode == "restoreFailure" {
				proceed <- errors.New("restore rejected")
			} else {
				proceed <- nil
			}
			if err := <-done; (err != nil) != reject {
				t.Fatal(err)
			}
			st.barrier = nil
			if mode == "restoreFailure" {
				check("plugin.guard_unavailable")
			} else {
				check("plugin.guard_denied")
			}
			if err := m.Disable(ctx, "policy"); err != nil {
				t.Fatal(err)
			}
			if err := m.CheckGuard(ctx, "auth.join.check", EventPayload{}); err != nil {
				t.Fatal("explicit disable", err)
			}
		})
	}
}

func TestShutdownJoinsLateGoHooks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewHost(RuntimeConfig{})
		release := make(chan struct{})
		canceled := make(chan struct{}, 2)
		hook := func(ctx context.Context) error { <-ctx.Done(); canceled <- struct{}{}; <-release; return nil }
		if err := m.Bus().OnUserLifecycle(func(ctx context.Context, _ UserLifecycleEvent) error { return hook(ctx) }, HostOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := m.Bus().OnUserProfileFilter(func(ctx context.Context, _ *UserProfileFilter) error { return hook(ctx) }, HostOptions{}); err != nil {
			t.Fatal(err)
		}
		m.EmitUserLifecycle(t.Context(), UserLifecycleEvent{})
		go m.ProfileFilter(t.Context(), &UserProfileFilter{})
		synctest.Wait()
		done := make(chan struct{})
		go func() { defer close(done); m.Close() }()
		synctest.Wait()
		if len(canceled) != 2 {
			t.Fatal("shutdown did not cancel all hooks")
		}
		select {
		case <-done:
			t.Fatal("returned before callback cleanup")
		default:
		}
		close(release)
		<-done
		m.ProfileFilter(t.Context(), &UserProfileFilter{})
		if len(canceled) != 2 {
			t.Fatal("admitted hook after shutdown")
		}
	})
}
