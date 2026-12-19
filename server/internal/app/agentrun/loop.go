package appagentrun

import (
	"context"
	"log/slog"
	"sync"

	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

// runner は Loop が進める run を拾って動かすもの(Executor が満たす。テストではフェイクにする)。
type runner interface {
	Ready(ctx context.Context, limit, maxPods int) ([]agentrun.ID, error)
	Run(ctx context.Context, id agentrun.ID) error
}

// Loop は agent のリーダーの 1 台で、進める run を拾い、run ごとの goroutine で Executor に進めさせる。
// 同時に動かすのは max まで。同じ run を二重に動かさない。作業場所の Pod の枠(maxPods。クラスタ全体)が埋まっていれば、
// 待機の run を拾わない。
type Loop struct {
	exec    runner
	max     int
	maxPods int

	mu      sync.Mutex
	running map[agentrun.ID]struct{}
	wg      sync.WaitGroup
}

func NewLoop(e *Executor, maxRuns, maxPods int) *Loop {
	return newLoop(e, maxRuns, maxPods)
}

func newLoop(r runner, maxRuns, maxPods int) *Loop {
	return &Loop{exec: r, max: maxRuns, maxPods: maxPods, running: map[agentrun.ID]struct{}{}}
}

// Tick は進める run を max 件まで拾い、動いていないものを goroutine で動かす(動いている数が max を超えない範囲で)。
// goroutine は ctx で動くので、ctx にリーダーの ctx を渡せば、リーダーでなくなったときに止まる(run は running の
// まま残り、次のリーダーが保存した手から続ける)。
func (l *Loop) Tick(ctx context.Context) {
	ids, err := l.exec.Ready(ctx, l.max, l.maxPods)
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
		l.running[id] = struct{}{}
		l.wg.Go(func() {
			defer l.done(id)
			// エラーは Executor が記録する。run は running のまま残り、次の Tick で拾い直す。
			_ = l.exec.Run(ctx, id)
		})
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
