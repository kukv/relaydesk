package appagentrun_test

import (
	"context"
	"errors"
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

func (f *fakeRuns) Abandon(context.Context, agentrun.ID) error { return nil }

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
	l := appagentrun.NewLoopFor(f, 2, 3, time.Now)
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

var errFlaky = errors.New("flaky")

// flakyRuns は 1 つの run を Ready で返し(Abandon に成功した後は返さない)、Run では results を順に返す(尽きたら
// errFlaky)。ctx が終わっていれば ctx のエラーを返す。during があれば、Run が戻る前に呼ぶ。Abandon は abandonErrs を
// 順に返す(尽きたら成功)。onAbandon があれば、Abandon が戻る前に呼ぶ。Run と Abandon の回数を数える。
type flakyRuns struct {
	id          agentrun.ID
	during      func()
	onAbandon   func()
	mu          sync.Mutex
	results     []error
	abandonErrs []error
	runs        int
	abandon     int
	abandoned   bool
}

func (f *flakyRuns) Ready(context.Context, int, int) ([]agentrun.ID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.abandoned {
		return nil, nil
	}
	return []agentrun.ID{f.id}, nil
}

func (f *flakyRuns) Run(ctx context.Context, _ agentrun.ID) error {
	if f.during != nil {
		f.during()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs++
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(f.results) == 0 {
		return errFlaky
	}
	err := f.results[0]
	f.results = f.results[1:]
	return err
}

func (f *flakyRuns) Abandon(context.Context, agentrun.ID) error {
	if f.onAbandon != nil {
		f.onAbandon()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.abandon++
	if len(f.abandonErrs) > 0 {
		err := f.abandonErrs[0]
		f.abandonErrs = f.abandonErrs[1:]
		return err
	}
	f.abandoned = true
	return nil
}

func (f *flakyRuns) counts() (runs, abandon int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs, f.abandon
}

// loopEnv は flakyRuns と時計で組んだ Loop。
type loopEnv struct {
	f     *flakyRuns
	clock *clock
	l     *appagentrun.Loop
}

func newLoopEnv(results ...error) *loopEnv {
	f := &flakyRuns{id: agentrun.NewID(), results: results}
	c := &clock{now: time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)}
	return &loopEnv{f: f, clock: c, l: appagentrun.NewLoopFor(f, 4, 4, c.Now)}
}

// tick は Tick を 1 回回し、動かした goroutine が終わるまで待つ。
func (e *loopEnv) tick(ctx context.Context) {
	e.l.Tick(ctx)
	e.l.Wait()
}

// runUntil は 1 分ずつ時計を進めて(バックオフの上限。数え直す間より短い)Tick を回し、Run が n 回になるまで進める。
func (e *loopEnv) runUntil(ctx context.Context, t *testing.T, n int) {
	t.Helper()
	for range 100 {
		if runs, _ := e.f.counts(); runs >= n {
			return
		}
		e.tick(ctx)
		e.clock.Advance(time.Minute)
	}
	runs, _ := e.f.counts()
	t.Fatalf("runs = %d, want %d", runs, n)
}

// 失敗した run は、バックオフ(1 秒から倍に)が過ぎるまで拾い直さない。
func TestLoop_BackoffAfterFailure(t *testing.T) {
	e := newLoopEnv()
	ctx := context.Background()

	for range 10 {
		e.tick(ctx)
	}
	if runs, _ := e.f.counts(); runs != 1 {
		t.Fatalf("runs = %d, want 1 (no retry before the backoff)", runs)
	}
	e.clock.Advance(time.Second)
	e.tick(ctx)
	if runs, _ := e.f.counts(); runs != 2 {
		t.Fatalf("runs = %d after 1s, want 2", runs)
	}
	e.clock.Advance(time.Second)
	e.tick(ctx)
	if runs, _ := e.f.counts(); runs != 2 {
		t.Fatalf("runs = %d 1s after the 2nd failure, want 2 (the backoff is 2s)", runs)
	}
	e.clock.Advance(time.Second)
	e.tick(ctx)
	if runs, _ := e.f.counts(); runs != 3 {
		t.Fatalf("runs = %d 2s after the 2nd failure, want 3", runs)
	}
}

// 5 回続けて失敗したら、Abandon で run を終え、もう Run を呼ばない。
func TestLoop_AbandonAfterMaxFailures(t *testing.T) {
	e := newLoopEnv()
	ctx := context.Background()

	e.runUntil(ctx, t, 4)
	if _, abandon := e.f.counts(); abandon != 0 {
		t.Fatalf("abandon = %d after 4 failures, want 0", abandon)
	}
	e.runUntil(ctx, t, 5)
	if _, abandon := e.f.counts(); abandon != 1 {
		t.Fatalf("abandon = %d after 5 failures, want 1", abandon)
	}
	for range 10 {
		e.tick(ctx)
		e.clock.Advance(time.Minute)
	}
	if runs, abandon := e.f.counts(); runs != 5 || abandon != 1 {
		t.Errorf("runs = %d, abandon = %d after the abandon, want 5 and 1", runs, abandon)
	}
}

// Abandon に失敗したら、Run を呼び直さずに、バックオフの後に Abandon を試し直す。
func TestLoop_AbandonRetriedWithoutRun(t *testing.T) {
	e := newLoopEnv()
	e.f.abandonErrs = []error{errFlaky}
	ctx := context.Background()

	e.runUntil(ctx, t, 4)
	e.tick(ctx)
	if runs, abandon := e.f.counts(); runs != 5 || abandon != 1 {
		t.Fatalf("runs = %d, abandon = %d after 5 failures, want 5 and 1", runs, abandon)
	}
	e.tick(ctx)
	if runs, abandon := e.f.counts(); runs != 5 || abandon != 1 {
		t.Fatalf("runs = %d, abandon = %d right after the failed abandon, want 5 and 1 (wait for the backoff)", runs, abandon)
	}
	for range 10 {
		e.clock.Advance(time.Minute)
		e.tick(ctx)
	}
	if runs, abandon := e.f.counts(); runs != 5 || abandon != 2 {
		t.Errorf("runs = %d, abandon = %d, want 5 and 2 (retry the abandon, not the run)", runs, abandon)
	}
}

// 終え直す印の付いた失敗の記録は、30 分を過ぎても消さない(消すと、次に拾ったときに有償の Run から数え直す)。
func TestLoop_AbandonMarkSurvivesWindow(t *testing.T) {
	e := newLoopEnv()
	e.f.abandonErrs = []error{errFlaky}
	ctx := context.Background()

	e.runUntil(ctx, t, 4)
	e.tick(ctx)
	if runs, abandon := e.f.counts(); runs != 5 || abandon != 1 {
		t.Fatalf("runs = %d, abandon = %d after 5 failures, want 5 and 1", runs, abandon)
	}
	e.clock.Advance(31 * time.Minute)
	e.tick(ctx)
	if runs, abandon := e.f.counts(); runs != 5 || abandon != 2 {
		t.Errorf("runs = %d, abandon = %d after 31 minutes, want 5 and 2 (retry the abandon, not the run)", runs, abandon)
	}
}

// リーダーの期間(Tick に渡る ctx)が変わったら、失敗の記録を消す。前の期間に終え直す印が付いた run でも、取り直した
// 後は Run から数え直す(その間に別の台が run を正常に進めたかもしれない)。
func TestLoop_NewLeaseClearsFailures(t *testing.T) {
	e := newLoopEnv()
	e.f.abandonErrs = []error{errFlaky}
	ctx := context.Background()

	e.runUntil(ctx, t, 4)
	e.tick(ctx)
	if runs, abandon := e.f.counts(); runs != 5 || abandon != 1 || !e.l.AbandonMarked(e.f.id) {
		t.Fatalf("runs = %d, abandon = %d, marked = %v after 5 failures, want 5, 1 and marked", runs, abandon, e.l.AbandonMarked(e.f.id))
	}
	next, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.clock.Advance(time.Minute)
	e.tick(next)
	if runs, abandon := e.f.counts(); runs != 6 || abandon != 1 {
		t.Errorf("runs = %d, abandon = %d in a new lease, want 6 and 1 (run again, not abandon)", runs, abandon)
	}
}

// リーダーでなくなって(ctx が終わって)Abandon が戻ったら、終え直す印を付けない(次の期間の記録を消した後に、古い
// 期間の印を書かない)。
func TestLoop_AbandonAfterLeaseLostNotMarked(t *testing.T) {
	e := newLoopEnv()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.f.abandonErrs = []error{context.Canceled}
	e.f.onAbandon = cancel

	e.runUntil(ctx, t, 4)
	e.tick(ctx)
	if runs, abandon := e.f.counts(); runs != 5 || abandon != 1 {
		t.Fatalf("runs = %d, abandon = %d after 5 failures, want 5 and 1", runs, abandon)
	}
	if e.l.AbandonMarked(e.f.id) {
		t.Error("abandon mark set after the lease was lost")
	}
}

// pickRuns は Ready で ready を limit 件まで返し、Run では fail の run だけ失敗する(ほかは成功)。Run の回数を数える。
type pickRuns struct {
	ready []agentrun.ID
	fail  agentrun.ID
	mu    sync.Mutex
	calls map[agentrun.ID]int
}

func (f *pickRuns) Ready(_ context.Context, limit, _ int) ([]agentrun.ID, error) {
	return f.ready[:min(limit, len(f.ready))], nil
}

func (f *pickRuns) Run(_ context.Context, id agentrun.ID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[id]++
	if id == f.fail {
		return errFlaky
	}
	return nil
}

func (f *pickRuns) Abandon(context.Context, agentrun.ID) error { return nil }

// バックオフ中の run は Ready で受け取る数を減らさない(失敗した run が先に並んでいても、ほかの run を同じ Tick で拾う)。
func TestLoop_BackoffDoesNotNarrowReady(t *testing.T) {
	failing, other := agentrun.NewID(), agentrun.NewID()
	f := &pickRuns{ready: []agentrun.ID{failing, other}, fail: failing, calls: map[agentrun.ID]int{}}
	c := &clock{now: time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)}
	l := appagentrun.NewLoopFor(f, 1, 4, c.Now)
	ctx := context.Background()

	l.Tick(ctx)
	l.Wait()
	l.Tick(ctx)
	l.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls[failing] != 1 || f.calls[other] != 1 {
		t.Errorf("calls = %v, want the failing run once and the other run picked while it backs off", f.calls)
	}
}

// 成功すれば失敗の数を消す(4 回失敗 → 成功 → 4 回失敗では終えず、その次の失敗で終える)。
func TestLoop_SuccessResetsFailures(t *testing.T) {
	e := newLoopEnv(errFlaky, errFlaky, errFlaky, errFlaky, nil)
	ctx := context.Background()

	e.runUntil(ctx, t, 9)
	if _, abandon := e.f.counts(); abandon != 0 {
		t.Fatalf("abandon = %d after 4 failures, a success and 4 failures, want 0", abandon)
	}
	e.runUntil(ctx, t, 10)
	if _, abandon := e.f.counts(); abandon != 1 {
		t.Errorf("abandon = %d after the 5th failure in a row, want 1", abandon)
	}
}

// 最後の失敗から 30 分を過ぎた失敗は 1 から数え直す。
func TestLoop_FailureWindowResets(t *testing.T) {
	e := newLoopEnv()
	ctx := context.Background()

	e.runUntil(ctx, t, 4)
	e.clock.Advance(31 * time.Minute)
	e.runUntil(ctx, t, 8)
	if _, abandon := e.f.counts(); abandon != 0 {
		t.Fatalf("abandon = %d after 4 failures, 31 minutes and 4 failures, want 0", abandon)
	}
	e.runUntil(ctx, t, 9)
	if _, abandon := e.f.counts(); abandon != 1 {
		t.Errorf("abandon = %d after the 5th failure within the window, want 1", abandon)
	}
}

// 長く動いた後の失敗も、前の失敗から 30 分を過ぎていれば 1 から数え直す(長い run のまれな失敗を積み上げない)。
func TestLoop_FailureAfterLongRunResets(t *testing.T) {
	e := newLoopEnv()
	e.f.during = func() { e.clock.Advance(31 * time.Minute) }
	ctx := context.Background()

	e.runUntil(ctx, t, 6)
	if _, abandon := e.f.counts(); abandon != 0 {
		t.Errorf("abandon = %d after 6 failures 31 minutes apart, want 0", abandon)
	}
}

// ctx が終わって Run が戻ったのは失敗に数えない(リーダーでなくなっただけ。バックオフもしない)。
func TestLoop_ContextCancelNotCounted(t *testing.T) {
	e := newLoopEnv()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for range 10 {
		e.tick(ctx)
	}
	if runs, abandon := e.f.counts(); runs != 10 || abandon != 0 {
		t.Errorf("runs = %d, abandon = %d, want 10 and 0", runs, abandon)
	}
}
