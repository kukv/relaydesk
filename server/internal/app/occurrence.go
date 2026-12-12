package app

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// OccurrenceRecorder は出来事を送信箱に書く。取りこぼさないよう、変更と同じトランザクションの中で呼ぶ
// (app.AfterCommit には載せない)。
type OccurrenceRecorder interface {
	Record(ctx context.Context, o occurrence.Occurrence) error
}

// PullRequestCounter はタスクに紐づいたプルリクエストを状態ごとに数える(appgithub.Repository が満たす)。出来事の
// 写しに入れるため、出来事を書くのと同じトランザクションの中で呼ぶ。
type PullRequestCounter interface {
	// CountForTask はスコープのプロジェクトのタスク id に紐づいたプルリクエストを状態ごとに数える。
	CountForTask(ctx context.Context, ps access.ProjectScope, id task.ID) (github.PullRequestCounts, error)
}

type chainDepthKey struct{}

// WithChainDepth は、これから起こす変更の出来事の段数 depth を ctx に載せる。ルールが変更するときに、処理中の
// 出来事の段数 +1 を載せる。
func WithChainDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, chainDepthKey{}, depth)
}

// ChainDepth は ctx に載った出来事の段数を返す。載っていなければ(人・GitHub 連携の変更)0。
func ChainDepth(ctx context.Context) int {
	d, _ := ctx.Value(chainDepthKey{}).(int)
	return d
}
