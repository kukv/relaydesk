package apptask

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// TeamDeletionHook は削除するチームを、そのワークスペースのすべてのタスクの担当者から外す(履歴には残さない)。
// appteam.TeamDeletedHook を満たし、削除と同じトランザクションの中で呼ばれる。Service ではなく Repository だけに
// 依存し、構築の循環を避ける。ロック順がプロジェクト → タスクなので、appproject.TeamDeletionHook の後に置く。
type TeamDeletionHook struct {
	repo Repository
}

func NewTeamDeletionHook(repo Repository) TeamDeletionHook {
	return TeamDeletionHook{repo: repo}
}

func (h TeamDeletionHook) TeamDeleted(ctx context.Context, ws workspace.ID, id team.ID) error {
	return h.repo.RemoveTeamAssignee(ctx, ws, id)
}
