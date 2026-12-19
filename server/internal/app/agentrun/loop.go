package appagentrun

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

// runner は Loop が進める run を拾って動かすもの(Executor が満たす。テストではフェイクにする)。
type runner interface {
	Ready(ctx context.Context, limit, maxPods int) ([]agentrun.ID, error)
	Run(ctx context.Context, id agentrun.ID) error
	Abandon(ctx context.Context, id agentrun.ID) error
}

const (
	// maxRunFailures は run を終えるまでに続けて失敗してよい回数。手の保存が恒久的に失敗する run が、有償の LLM の
	// 呼び出しを際限なく繰り返さないため。
	maxRunFailures = 5
	// failureWindow は失敗を続けたものと数える間。最後の失敗からこれを過ぎた失敗は 1 から数え直す(長い run の中の
	// まれな一時的な失敗を積み上げないため)。終え直す印(abandon)の付いた記録は数え直さない。
	failureWindow = 30 * time.Minute
)

// backoff は n 回続けて失敗した run を拾い直すまでの間(1 秒から倍にし、1 分まで)。
func backoff(n int) time.Duration {
	return min(time.Second<<(n-1), time.Minute)
}

// runFailures は run が続けて失敗した回数と、最後に失敗した時刻。abandon なら、終えようとして(Abandon)失敗した
// ので、次に拾ったときは Run を呼ばずに終え直す。
type runFailures struct {
	n       int
	last    time.Time
	abandon bool
}

// waiting は now がまだバックオフの間か。
func (f runFailures) waiting(now time.Time) bool {
	return now.Before(f.last.Add(backoff(f.n)))
}

// Loop は agent のリーダーの 1 台で、進める run を拾い、run ごとの goroutine で Executor に進めさせる。
// 同時に動かすのは max まで。同じ run を二重に動かさない。作業場所の Pod の枠(maxPods。クラスタ全体)が埋まっていれば、
// 待機の run を拾わない。失敗した run は backoff の間を空けてから拾い直し、maxRunFailures 回続けて失敗したら
// internal_error で終える(終えるのに失敗したら、Run を呼ばずにバックオフの後に終え直す。終え直す印は時間で消さない)。
// 失敗の数は手元(メモリ)にだけ持ち、リーダーの期間(Tick に渡る ctx)が変わったら消す(再起動や別の台がリーダーに
// なれば数え直してよい。リーダーを取り直したときは、その間に別の台が run を進めたかもしれないので、古い期間の記録を
// 使わない)。
type Loop struct {
	exec    runner
	max     int
	maxPods int
	now     func() time.Time

	mu       sync.Mutex
	running  map[agentrun.ID]struct{}
	failures map[agentrun.ID]runFailures
	// lease は失敗の記録を付けたリーダーの期間の ctx。
	lease context.Context
	wg    sync.WaitGroup
}

func NewLoop(e *Executor, maxRuns, maxPods int) *Loop {
	return newLoop(e, maxRuns, maxPods, time.Now)
}

func newLoop(r runner, maxRuns, maxPods int, now func() time.Time) *Loop {
	return &Loop{
		exec: r, max: maxRuns, maxPods: maxPods, now: now,
		running: map[agentrun.ID]struct{}{}, failures: map[agentrun.ID]runFailures{},
	}
}

// Tick は進める run を max 件まで拾い、動いていないものを goroutine で動かす(動いている数が max を超えない範囲で)。
// 失敗した run は、バックオフが過ぎるまで飛ばす(max の枠も取らない。Ready からはバックオフ中の数だけ多く受け取り、
// ほかに拾える run を減らさない)。
// goroutine は ctx で動くので、ctx にリーダーの ctx を渡せば、リーダーでなくなったときに止まる(run は running の
// まま残り、次のリーダーが保存した手から続ける)。ctx が前の Tick と違えば、新しいリーダーの期間として失敗の記録を消す
// (前の期間の goroutine は ctx が終わっているので、消した後に記録を書かない)。
func (l *Loop) Tick(ctx context.Context) {
	now := l.now()
	l.mu.Lock()
	if ctx != l.lease {
		l.lease = ctx
		clear(l.failures)
	}
	waiting := 0
	for id, f := range l.failures {
		switch {
		case !f.abandon && now.Sub(f.last) > failureWindow:
			// 数え直す失敗の記録は消す(拾われずに終わった run の記録を残し続けない)。終え直す印の付いた記録は、
			// 消すと次に拾ったときに有償の Run から数え直すので残す。
			delete(l.failures, id)
		case f.waiting(now):
			waiting++
		}
	}
	l.mu.Unlock()
	ids, err := l.exec.Ready(ctx, l.max+waiting, l.maxPods)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("list ready agent runs", "error", err)
		}
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range ids {
		if len(l.running) >= l.max {
			return
		}
		if _, ok := l.running[id]; ok {
			continue
		}
		f, failed := l.failures[id]
		if failed && f.waiting(now) {
			continue
		}
		l.running[id] = struct{}{}
		abandon := failed && f.abandon
		l.wg.Go(func() { l.run(ctx, id, abandon) })
	}
}

// run は run id を Executor に進めさせ、失敗を数える(エラーは Executor が記録する)。maxRunFailures 回続けて
// 失敗したか、前に終えるのに失敗した run(abandon)なら、Run を呼ばずに Abandon で終える。
func (l *Loop) run(ctx context.Context, id agentrun.ID, abandon bool) {
	defer l.done(id)
	if !abandon {
		if !l.record(ctx, id, l.exec.Run(ctx, id)) {
			return
		}
		slog.Warn("agent run: abandoning after repeated failures", "run", id.String(), "failures", maxRunFailures)
	}
	l.abandon(ctx, id)
}

// record は Run の結果 err を数える。成功なら数を消し、ctx が終わって戻ったのは数えない。続けた失敗が
// maxRunFailures 回になったら true を返す。
func (l *Loop) record(ctx context.Context, id agentrun.ID, err error) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case err == nil:
		delete(l.failures, id)
	case ctx.Err() != nil:
	default:
		now := l.now()
		f := l.failures[id]
		if now.Sub(f.last) > failureWindow {
			f.n = 0
		}
		f = runFailures{n: f.n + 1, last: now}
		l.failures[id] = f
		return f.n >= maxRunFailures
	}
	return false
}

// abandon は run id を Abandon で終える。成功したら数を消す。失敗したらログに出し、終え直す印を付けて
// バックオフの後に拾い直す(Run は呼ばない)。ctx が終わって戻ったら(リーダーでなくなった)印を付けない(次の期間の
// 記録を消した後に、古い期間の印を書かないため)。
func (l *Loop) abandon(ctx context.Context, id agentrun.ID) {
	err := l.exec.Abandon(ctx, id)
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case err == nil:
		delete(l.failures, id)
	case ctx.Err() != nil:
	default:
		slog.Error("agent run: abandon failed", "run", id.String(), "error", err.Error())
		l.failures[id] = runFailures{n: maxRunFailures, last: l.now(), abandon: true}
	}
}

func (l *Loop) done(id agentrun.ID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.running, id)
}

// Wait は動いている goroutine がすべて終わるまで待つ。
func (l *Loop) Wait() {
	l.wg.Wait()
}
