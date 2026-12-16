package appagentrun

import (
	"context"
	"errors"
	"log/slog"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// Sweeper は終わった run と確認待ちの run の作業場所を消す掃除。Executor が消し損ねたもの(消すのに失敗した・消す前に worker が
// 止まった・別の台で中止された)を拾う。worker の agentRunLeader を持つ台が、始めたときと 5 分ごとに呼ぶ。
type Sweeper struct {
	sandbox Sandbox
	runs    Repository
}

func NewSweeper(s Sandbox, runs Repository) *Sweeper {
	return &Sweeper{sandbox: s, runs: runs}
}

// Sweep は作業場所のうち、run が終わっているか確認待ちか見つからないものを消す。ほかの run(待機・実行中・CI 待ち)の作業場所は
// 残す。失敗はログだけにして、次の回に任せる。
//
// 確認待ちの run は返事で実行中に戻るので、run を読んでから消すまでの間に再開しうる。再開した run が立て直した作業場所を
// 消さないよう、worker の 1 回の処理の中で run を拾う(Loop.Tick)前に、同じ goroutine で呼ぶ。ただしこれで防ぎきれるわけではない。
// 確認待ちにしたばかりの goroutine が、返事がすぐ届いたためにそのまま run を続ける場合だけは隙間が残る。これは許容する。
func (w *Sweeper) Sweep(ctx context.Context) {
	ids, err := w.sandbox.List(ctx)
	if err != nil {
		slog.Warn("agent run: sandbox list failed", "error", err.Error())
		return
	}
	for _, id := range ids {
		r, err := w.runs.Find(ctx, id)
		switch {
		case errors.Is(err, domain.ErrNotFound):
		case err != nil:
			slog.Warn("agent run: sandbox sweep failed", "run", id.String(), "error", err.Error())
			continue
		case !r.State.IsEnded() && !r.State.IsWaitingReply():
			continue
		}
		if err := w.sandbox.Remove(ctx, id); err != nil {
			slog.Warn("agent run: sandbox remove failed", "run", id.String(), "error", err.Error())
		}
	}
}
