package appagentrun_test

import (
	"context"
	"sync"
	"testing"
	"time"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

// fakeRuns は Ready で ready を返し、Run では ctx が終わるまで止まる(動いている数と回数を数える)。
type fakeRuns struct {
	ready []agentrun.ID
	mu    sync.Mutex
	calls map[agentrun.ID]int
	live  int
}

func (f *fakeRuns) Ready(_ context.Context, limit, _ int) ([]agentrun.ID, error) {
	if len(f.ready) > limit {
		return f.ready[:limit], nil
	}
	return f.ready, nil
}

func (f *fakeRuns) Run(ctx context.Context, id agentrun.ID) error {
	f.mu.Lock()
	f.calls[id]++
	f.live++
	f.mu.Unlock()
	<-ctx.Done()
	f.mu.Lock()
	f.live--
	f.mu.Unlock()
	return ctx.Err()
}

func (f *fakeRuns) snapshot() (map[agentrun.ID]int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[agentrun.ID]int, len(f.calls))
	for k, v := range f.calls {
		out[k] = v
	}
	return out, f.live
}

func TestLoop_Tick(t *testing.T) {
	ids := []agentrun.ID{agentrun.NewID(), agentrun.NewID(), agentrun.NewID()}
	f := &fakeRuns{ready: ids, calls: map[agentrun.ID]int{}}
	l := appagentrun.NewLoopFor(f, 2, 3)
	ctx, cancel := context.WithCancel(context.Background())

	waitLive := func(n int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, live := f.snapshot(); live == n {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		_, live := f.snapshot()
		t.Fatalf("live = %d, want %d", live, n)
	}

	l.Tick(ctx)
	waitLive(2)
	l.Tick(ctx)
	time.Sleep(50 * time.Millisecond)

	calls, live := f.snapshot()
	if live != 2 {
		t.Errorf("live = %d, want 2 (max)", live)
	}
	for _, id := range ids[:2] {
		if calls[id] != 1 {
			t.Errorf("run %s called %d times, want 1", id, calls[id])
		}
	}
	if calls[ids[2]] != 0 {
		t.Errorf("run beyond max was started")
	}

	cancel()
	done := make(chan struct{})
	go func() { l.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after ctx was canceled")
	}
	if _, live := f.snapshot(); live != 0 {
		t.Errorf("live = %d after Wait, want 0", live)
	}
}
