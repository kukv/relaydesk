package appproject

import (
	"context"
	"fmt"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// MemberRemovalHook はワークスペースから外れた人・消したエージェントを、そのワークスペースのすべてのプロジェクトの
// 参加者からも外す。
// appworkspace.MemberRemovedHook を満たし、外す操作と同じトランザクションの中で呼ばれる。Service ではなく
// Repository だけに依存し、構築の循環を避ける。
type MemberRemovalHook struct {
	repo Repository
}

func NewMemberRemovalHook(repo Repository) MemberRemovalHook {
	return MemberRemovalHook{repo: repo}
}

// MemberRemoved は、外れる人がどれかのプロジェクトのオーナーなら ErrConflict を返して外す操作ごと取り消す
// (非公開プロジェクトはワークスペース管理者にも見えないので、管理できる人がいなくなる。先にオーナーを移す)。
// そうでなければ人の参加者から外す。エージェントはオーナーにならないので、エージェントの参加者から外すだけ。
func (h MemberRemovalHook) MemberRemoved(ctx context.Context, ws workspace.ID, who principal.Principal) error {
	if who.Kind.IsAgent() {
		return h.repo.RemoveAgentParticipant(ctx, ws, who.ID)
	}
	uid := user.ID(who.ID)
	owns, err := h.repo.OwnedBy(ctx, ws, uid)
	if err != nil {
		return err
	}
	if owns {
		return fmt.Errorf("%w: the member owns a project; transfer the ownership first", domain.ErrConflict)
	}
	return h.repo.RemoveUserParticipant(ctx, ws, uid)
}

// TeamDeletionHook は削除するチームを、そのワークスペースのすべてのプロジェクトの参加チームから外す。
// appteam.TeamDeletedHook を満たし、削除と同じトランザクションの中で呼ばれる。
type TeamDeletionHook struct {
	repo Repository
}

func NewTeamDeletionHook(repo Repository) TeamDeletionHook {
	return TeamDeletionHook{repo: repo}
}

func (h TeamDeletionHook) TeamDeleted(ctx context.Context, ws workspace.ID, id team.ID) error {
	return h.repo.RemoveTeamParticipant(ctx, ws, id)
}
