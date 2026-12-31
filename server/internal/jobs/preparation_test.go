package jobs

import (
	"context"
	"errors"
	"testing"
)

func TestBackgroundPreparesOnlyAdmittedTasks(t *testing.T) {
	q := NewBackground(1, 0)
	failed := errors.New("write failed")
	accepted, err := q.TryGoPrepared(t.Context(), func(context.Context) error { return failed }, func(context.Context) { t.Error("delivered failed preparation") })
	if !accepted || !errors.Is(err, failed) {
		t.Fatal(accepted, err)
	}
	q.Shutdown(t.Context())
	accepted, err = q.TryGoPrepared(t.Context(), func(context.Context) error { t.Fatal("prepared after shutdown"); return nil }, nil)
	if accepted || err != nil {
		t.Fatal(accepted, err)
	}
}
