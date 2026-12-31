package plugin

import (
	"context"
	"testing"
	"time"
)

func TestEventHookMayRegisterAndCloseCancels(t *testing.T) {
	m := NewHost(RuntimeConfig{})
	defer m.Close()
	started, exited := make(chan struct{}), make(chan struct{})
	if err := m.Bus().OnUserLifecycle(func(ctx context.Context, e UserLifecycleEvent) error {
		if err := m.Bus().OnUserLifecycle(func(context.Context, UserLifecycleEvent) error { return nil }, HostOptions{}); err != nil {
			return err
		}
		close(started)
		<-ctx.Done()
		close(exited)
		return nil
	}, HostOptions{TimeoutMS: 1000}); err != nil {
		t.Fatal(err)
	}
	m.EmitUserLifecycle(t.Context(), UserLifecycleEvent{})
	select {
	case <-started:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("registration blocked by event dispatch")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("callback did not receive shutdown")
	}
}

func TestLateFilterEditsAreDiscarded(t *testing.T) {
	m := NewHost(RuntimeConfig{})
	defer m.Close()
	release, exited := make(chan struct{}), make(chan struct{})
	err := m.Bus().OnUserProfileFilter(func(ctx context.Context, p *UserProfileFilter) error {
		<-ctx.Done()
		<-release
		p.TexturesURL["SKIN"] = "stale"
		p.PlayerName = "late"
		close(exited)
		return nil
	}, HostOptions{TimeoutMS: 10})
	if err != nil {
		t.Fatal(err)
	}
	p := UserProfileFilter{PlayerName: "name", TexturesURL: map[string]string{"SKIN": "initial"}}
	m.ProfileFilter(t.Context(), &p)
	close(release)
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("callback did not observe timeout")
	}
	if p.PlayerName != "name" || p.TexturesURL["SKIN"] != "initial" {
		t.Fatal("timed out callback modified published data")
	}
}

func TestPluginChangesArePerNameAndCancellable(t *testing.T) {
	m := NewHost(RuntimeConfig{})
	defer m.Close()
	release, err := m.beginChange(t.Context(), "busy")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.beginChange(ctx, "busy"); err != context.Canceled {
		t.Fatal(err)
	}
	free, err := m.beginChange(t.Context(), "other")
	if err != nil {
		t.Fatal(err)
	}
	free()
}
