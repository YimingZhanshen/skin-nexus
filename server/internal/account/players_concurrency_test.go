package account

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

func TestGateRenameSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	svc, calls := newUnionSyncService(t)
	uid, err := svc.Store.CreateUser(ctx, "owner@example.test", "owner", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	pid, uuid, err := svc.Store.CreatePlayer(ctx, uid, "Before")
	if err != nil {
		t.Fatal(err)
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	var checked string
	var events, audits []string
	svc.CheckGuard = func(ctx context.Context, kind string, p plugin.EventPayload) error {
		if kind != "player.rename.check" {
			return errors.New("unexpected guard")
		}
		old := p.Data["oldName"].(string)
		if old == "Frozen" {
			return errors.New("renaming frozen player denied")
		}
		if p.PlayerName == "Later" {
			checked = old
			close(entered)
			select {
			case <-resume:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	svc.EmitEvent = func(_ context.Context, kind string, p plugin.EventPayload) {
		events = append(events, kind+" "+p.Data["oldName"].(string)+" "+p.PlayerName)
	}
	svc.Audit = func(_ context.Context, _ int64, action string, d map[string]any) {
		audits = append(audits, action+" "+d["oldName"].(string)+" "+d["name"].(string))
	}
	done := make(chan *Error, 1)
	go func() { _, _, e := svc.RenamePlayer(ctx, uid, pid, "Later", CallMeta{}); done <- e }()
	select {
	case <-entered:
	case e := <-done:
		t.Fatal("guard skipped", e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, changed, e := svc.RenamePlayer(ctx, uid, pid, "Frozen", CallMeta{}); e != nil || !changed {
		t.Fatal(e)
	}
	if _, changed, e := svc.RenamePlayer(ctx, uid, pid, "Later", CallMeta{}); e == nil || e.Code != CodeForbidden || changed {
		t.Fatal("control allowed", e)
	}
	close(resume)
	e := <-done
	if checked != "Before" || e == nil || !errors.Is(e, store.ErrPlayerNameChanged) || e.Status() != http.StatusConflict {
		t.Fatal(checked, e)
	}
	p, err := svc.Store.PlayerByID(ctx, pid)
	if err != nil || p.Name != "Frozen" || p.UUID != uuid {
		t.Fatal(p, err)
	}
	if !slices.Equal(events, []string{"player.renamed Before Frozen"}) ||
		!slices.Equal(audits, []string{"player_rename_self Before Frozen"}) ||
		!slices.Equal(*calls, []string{"rename " + uuid + " Frozen"}) {
		t.Fatal(events, audits, *calls)
	}
}

// Delay the first producer after COMMIT and before queue admission. The
// second SQL mutation must still finish, but its callback must wait.
func TestRenamePublicationFollowsCommit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	svc, _ := newUnionSyncService(t)
	uid, err := svc.Store.CreateUser(ctx, "sequence@example.test", "owner", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	pid, _, err := svc.Store.CreatePlayer(ctx, uid, "Before")
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	submitted := make(chan string, 2)
	svc.UnionRename = func(ctx context.Context, _, name string) {
		if name == "First" {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
		}
		submitted <- name
	}
	done := make(chan *Error, 2)
	rename := func(name string) {
		_, _, e := svc.RenamePlayer(ctx, uid, pid, name, CallMeta{})
		done <- e
	}
	go rename("First")
	select {
	case <-entered:
	case e := <-done:
		t.Fatal("missed callback", e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go rename("Second")
	for {
		p, err := svc.Store.PlayerByID(ctx, pid)
		if err != nil {
			t.Fatal(err)
		}
		if p.Name == "Second" {
			break
		}
		select {
		case e := <-done:
			t.Fatal("unexpected completion", e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if len(submitted) != 0 {
		t.Fatal("callback overtook earlier commit")
	}
	close(release)
	for range 2 {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	if len(submitted) != 2 || <-submitted != "First" || <-submitted != "Second" {
		t.Fatal("wrong callback order")
	}
}

func TestReviewRenameRemap(t *testing.T) {
	for _, again := range []bool{false, true} {
		name := "during guard"
		if again {
			name = "also after commit"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			svc, calls := newUnionSyncService(t)
			uid, err := svc.Store.CreateUser(ctx, "rename@example.test", "owner", "x", 2, "")
			if err != nil {
				t.Fatal(err)
			}
			pid, old, err := svc.Store.CreatePlayer(ctx, uid, "Before")
			if err != nil {
				t.Fatal(err)
			}
			entered, resume := make(chan struct{}), make(chan struct{})
			next, later := strings.Repeat("a", 32), strings.Repeat("b", 32)
			svc.CheckGuard = func(ctx context.Context, kind string, p plugin.EventPayload) error {
				if kind != "player.rename.check" || p.Data["oldName"] != "Before" {
					return errors.New("unexpected guard")
				}
				close(entered)
				select {
				case <-resume:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			// A second writer after COMMIT must not alter this response either.
			if again {
				svc.EmitEvent = func(ctx context.Context, _ string, _ plugin.EventPayload) {
					if err := svc.Store.ConvergeUUID(ctx, next, later); err != nil {
						t.Error(err)
					}
				}
			}
			done := make(chan struct{})
			var view PlayerView
			var changed bool
			var e *Error
			go func() {
				defer close(done)
				view, changed, e = svc.RenamePlayer(ctx, uid, pid, "After", CallMeta{})
			}()
			select {
			case <-entered:
			case <-done:
				t.Fatal("guard skipped", e)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			err = svc.Store.ConvergeUUID(ctx, old, next)
			close(resume)
			<-done
			if err != nil || e != nil || !changed || view.UUID != next || view.Name != "After" {
				t.Fatal(err, e, changed, view)
			}
			if len(*calls) != 1 || (*calls)[0] != "rename "+next+" After" {
				t.Fatal("wrong Union identity", *calls)
			}
			want := next
			if again {
				want = later
			}
			if p, err := svc.Store.PlayerByID(ctx, pid); err != nil || p.UUID != want || p.Name != "After" {
				t.Fatal(p, err)
			}
		})
	}
}

func TestReviewPlayerLimit(t *testing.T) {
	for _, mode := range []string{"per user", "site fallback", "limit changed under lock"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			svc, _ := newUnionSyncService(t)
			limit := 1
			if mode == "site fallback" {
				limit = 0
				svc.MaxChars = 1
			}
			if mode == "limit changed under lock" {
				limit = 2
			}
			uid, err := svc.Store.CreateUser(ctx, "limit@example.test", "limited", "x", limit, "")
			if err != nil {
				t.Fatal(err)
			}
			// BEGIN IMMEDIATE holds back both writers. WAL readers can still
			// complete name validation and any pre-transaction checks.
			db := svc.Store.DB()
			gate, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Rollback()
			if limit == 2 {
				if _, err := gate.ExecContext(ctx, "UPDATE users SET player_limit=1 WHERE id=?", uid); err != nil {
					t.Fatal(err)
				}
			}
			sent := make(chan string, 2)
			svc.UnionCreate = func(_ context.Context, uuid, name string) { sent <- uuid }
			type result struct {
				view    PlayerView
				created bool
				err     *Error
			}
			done := make(chan result, 2)
			for _, name := range []string{"First", "Second"} {
				go func() {
					p, created, e := svc.CreatePlayer(ctx, uid, name, CallMeta{})
					done <- result{p, created, e}
				}()
			}
			for db.Stats().InUse < 3 {
				select {
				case got := <-done:
					t.Fatalf("write bypassed barrier: %+v", got)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(time.Millisecond):
				}
			}
			if err := gate.Commit(); err != nil {
				t.Fatal(err)
			}
			a, b := <-done, <-done
			if !a.created {
				a, b = b, a
			}
			if !a.created || a.err != nil || b.created || b.err == nil || b.err.Code != CodeLimit {
				t.Fatal(a.created, a.err, b.created, b.err)
			}
			players, err := svc.Store.PlayersByUID(ctx, uid)
			if err != nil || len(players) != 1 || players[0].UUID != a.view.UUID || len(sent) != 1 || <-sent != a.view.UUID {
				t.Fatal("wrong committed players or publications", players, err)
			}
			if limit != 0 {
				if _, _, err := svc.Store.CreatePlayer(ctx, uid, "Direct"); !errors.Is(err, store.ErrPlayerLimit) {
					t.Fatal("store bypassed quota", err)
				}
			}
		})
	}
}
