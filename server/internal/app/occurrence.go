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
