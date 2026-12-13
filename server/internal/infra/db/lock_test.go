package db_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

func TestLeader_OnlyOneRuns(t *testing.T) {
	gdb := dbtest.New(t)
	const key int64 = 0x7465737420

	var mu sync.Mutex
	calls := map[string]int{}
	record := func(name string) func(context.Context) {
		return func(context.Context) {
			mu.Lock()
			defer mu.Unlock()
			calls[name]++
		}
	}
	snapshot := func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		out := make(map[string]int, len(calls))
		for k, v := range calls {
			out[k] = v
		}
		return out
	}

	ctxA, stopA := context.WithCancel(context.Background())
	ctxB, stopB := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer stopB()
	defer stopA()
	run := func(ctx context.Context, name string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			db.NewLeader(gdb, key).Run(ctx, 20*time.Millisecond, record(name))
		}()
	}
	run(ctxA, "a")
	run(ctxB, "b")

	waitFor := func(cond func(map[string]int) bool) map[string]int {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if s := snapshot(); cond(s) {
				return s
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("condition not met in 10s: %v", snapshot())
		return nil
	}

	waitFor(func(s map[string]int) bool { return s["a"]+s["b"] >= 3 })
	time.Sleep(300 * time.Millisecond)
	s := snapshot()
	if s["a"] > 0 && s["b"] > 0 {
		t.Fatalf("both leaders ran work: %v", s)
	}
	active, standby, stopActive := "a", "b", stopA
	if s["b"] > 0 {
		active, standby, stopActive = "b", "a", stopB
	}

	stopActive()
	waitFor(func(s map[string]int) bool { return s[standby] > 0 })
	if got := snapshot()[standby]; got == 0 {
		t.Fatalf("%s did not take over from %s", standby, active)
	}
}

// ロックの接続が壊れてリーダーでなくなると、work に渡した ctx が取り消される(リーダーの間だけ生きる)。
func TestLeader_WorkContextEndsWithLeadership(t *testing.T) {
	gdb := dbtest.New(t)
	const key int64 = 0x7465737421

	got := make(chan context.Context, 1)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	defer func() { stop(); <-done }()
	go func() {
		defer close(done)
		db.NewLeader(gdb, key).Run(ctx, 20*time.Millisecond, func(ctx context.Context) {
			select {
			case got <- ctx:
			default:
			}
		})
	}()

	var workCtx context.Context
	select {
	case workCtx = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("work was not called in 10s")
	}

	// ロックを持つ接続を切る(bigint のキーは classid が上位 32 ビット、objid が下位 32 ビット、objsubid が 1)。
	var terminated bool
	if err := gdb.Raw(`SELECT pg_terminate_backend(pid) FROM pg_locks
		WHERE locktype = 'advisory' AND objsubid = 1 AND ((classid::bigint << 32) | objid::bigint) = ?`, key).
		Scan(&terminated).Error; err != nil {
		t.Fatal(err)
	}
	if !terminated {
		t.Fatal("lock connection not found")
	}

	select {
	case <-workCtx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("work ctx was not canceled after losing leadership")
	}
	if ctx.Err() != nil {
		t.Fatal("worker ctx should still be alive")
	}
}
