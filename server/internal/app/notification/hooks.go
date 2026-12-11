package appnotification

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// MemberRemovalHook はワークスペースから外れた人の、そのワークスペースでの購読と通知を消す。
// appworkspace.MemberRemovedHook を満たし、外す操作と同じトランザクションの中で呼ばれる。
type MemberRemovalHook struct {
	repo Repository
}

func NewMemberRemovalHook(repo Repository) MemberRemovalHook {
	return MemberRemovalHook{repo: repo}
}

// MemberRemoved は人なら購読と通知を消す。通知と購読は人だけが持つので、エージェントは何もしない。
func (h MemberRemovalHook) MemberRemoved(ctx context.Context, ws workspace.ID, who principal.Principal) error {
	if !who.Kind.IsUser() {
		return nil
	}
	return h.repo.RemoveUser(ctx, ws, user.ID(who.ID))
}
