package app_test

import (
	"context"
	"slices"
	"testing"

	"github.com/kukv/relaydesk/server/internal/app"
)

func TestAfterCommit_OutsideTxRunsNow(t *testing.T) {
	called := 0
	app.AfterCommit(context.Background(), func() { called++ })
	if called != 1 {
		t.Fatalf("called = %d, want 1", called)
	}
}

func TestAfterCommit_DeferredUntilRun(t *testing.T) {
	ctx, run := app.WithAfterCommit(context.Background())
	var got []int
	app.AfterCommit(ctx, func() { got = append(got, 1) })
	app.AfterCommit(ctx, func() { got = append(got, 2) })
	if len(got) != 0 {
		t.Fatalf("called before run: %v", got)
	}
	run()
	if !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("got = %v, want [1 2]", got)
	}
}
