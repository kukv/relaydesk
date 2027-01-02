// Package appworkspace はワークスペースとメンバーのユースケース。ワークスペース内の読み書きのスコープ(Scope)を作る。
package appworkspace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type Service struct {
	repo      Repository
	users     appuser.Repository
	tx        app.TxRunner
	onCreated []WorkspaceCreatedHook
	onRemoved []MemberRemovedHook
	now       func() time.Time
	events    app.Publisher
}

func NewService(repo Repository, users appuser.Repository, tx app.TxRunner, onCreated []WorkspaceCreatedHook, onRemoved []MemberRemovedHook, now func() time.Time, events app.Publisher) *Service {
	return &Service{repo: repo, users: users, tx: tx, onCreated: slices.Clone(onCreated), onRemoved: slices.Clone(onRemoved), now: now, events: events}
}

// Scope は actor がワークスペース ws で操作するためのスコープを返す。メンバーでなければ、ワークスペースが
// 存在するかどうかを漏らさないよう ErrNotFound を返す。ワークスペース内の読み書きはすべてここを通す。
func (s *Service) Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	who := actor.Principal()
	role, err := s.repo.FindMembership(ctx, ws, who)
	if err != nil {
		return access.WorkspaceScope{}, err
	}
	return access.GrantWorkspace(uuid.UUID(ws), who, role), nil
}

// AgentScope はエージェント a がワークスペース ws で操作するためのスコープを返す。a が ws のメンバー(ws の
// エージェント)でなければ ErrNotFound。agent の appagentrun.Executor と、提案を承認する appagentrun.Service.ApproveProposal が、
// apptask・appcomment の *AsAgent を通してエージェントとしてタスクを読み書きするためと、agent の appagentrun.Tools が
// ステータスを読むためだけに使う。
func (s *Service) AgentScope(ctx context.Context, ws workspace.ID, a agent.ID) (access.WorkspaceScope, error) {
	who := agent.Agent{ID: a}.Principal()
	role, err := s.repo.FindMembership(ctx, ws, who)
	if err != nil {
		return access.WorkspaceScope{}, err
	}
	return access.GrantWorkspace(uuid.UUID(ws), who, role), nil
}

// Create はワークスペースを作る。actor はセッションの値を信用せず保存先から読み直し、システム管理者でなければ ErrForbidden。
// 同じトランザクションでフックを呼ぶ(既定のステータスを入れる、など)。
func (s *Service) Create(ctx context.Context, actor user.ID, name workspace.Name, desc workspace.Description) (workspace.Workspace, error) {
	var created workspace.Workspace
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		u, err := s.users.FindByID(ctx, actor)
		if err != nil {
			return err
		}
		ws, err := workspace.Create(u, name, desc)
		if err != nil {
			return err
		}
		if err := s.repo.Create(ctx, ws); err != nil {
			return err
		}
		for _, h := range s.onCreated {
			if err := h.WorkspaceCreated(ctx, ws.ID); err != nil {
				return err
			}
		}
		created = ws
		return nil
	})
	if err != nil {
		return workspace.Workspace{}, err
	}
	return created, nil
}

// ListMine は actor がメンバーであるワークスペースを返す。
func (s *Service) ListMine(ctx context.Context, actor user.ID) ([]workspace.Workspace, error) {
	return s.repo.ListByPrincipal(ctx, actor.Principal())
}

// Get はワークスペースをメンバーごと返す。
func (s *Service) Get(ctx context.Context, actor user.ID, ws workspace.ID) (workspace.Workspace, error) {
	scope, err := s.Scope(ctx, actor, ws)
	if err != nil {
		return workspace.Workspace{}, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return workspace.Workspace{}, err
	}
	return s.repo.Find(ctx, scope)
}

// Update はワークスペースの名前と説明を変える。
func (s *Service) Update(ctx context.Context, actor user.ID, ws workspace.ID, name workspace.Name, desc workspace.Description) (workspace.Workspace, error) {
	return s.mutate(ctx, actor, ws, func(scope access.WorkspaceScope, w workspace.Workspace) (workspace.Workspace, error) {
		return w.Update(scope, name, desc)
	})
}

// ChangeRole は target のロールを変える。
func (s *Service) ChangeRole(ctx context.Context, actor user.ID, ws workspace.ID, target principal.Principal, role access.WorkspaceRole) (workspace.Workspace, error) {
	return s.mutate(ctx, actor, ws, func(scope access.WorkspaceScope, w workspace.Workspace) (workspace.Workspace, error) {
		return w.ChangeRole(scope, target, role)
	})
}

// RemoveMember は target をワークスペースから外す(本人なら脱退)。同じトランザクションでフックを呼ぶ。
func (s *Service) RemoveMember(ctx context.Context, actor user.ID, ws workspace.ID, target principal.Principal) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.mutate(ctx, actor, ws, func(scope access.WorkspaceScope, w workspace.Workspace) (workspace.Workspace, error) {
			return w.RemoveMember(scope, target)
		}); err != nil {
			return err
		}
		return s.memberRemoved(ctx, ws, target)
	})
}

// memberRemoved は who が外れたことをフックと合図で伝える。外した同じトランザクションの中で呼ぶ。
func (s *Service) memberRemoved(ctx context.Context, ws workspace.ID, who principal.Principal) error {
	for _, h := range s.onRemoved {
		if err := h.MemberRemoved(ctx, ws, who); err != nil {
			return err
		}
	}
	s.events.Publish(ctx, app.MembershipRevoked{WorkspaceID: ws, Principal: who})
	return nil
}

// EnsureServiceAccount はワークスペース ws の自動化のサービスアカウントを用意して ID を返す。無ければ作り、member として
// ワークスペースに入れる。何度呼んでも同じ利用者で、メンバーは 1 つ。スコープを受けないので、呼び出し元が権限を
// 確かめた同じトランザクションの中で呼ぶ。ロックはワークスペース(FOR SHARE)だけを取る。
// サービスアカウントの sub を人の利用者が持っていれば ErrConflict(その人をメンバーにしない)。
// 同じワークスペースで初めての用意が同時に来ても、後の方は先の方のコミットを待って同じ利用者を使う。
func (s *Service) EnsureServiceAccount(ctx context.Context, ws workspace.ID) (user.ID, error) {
	var id user.ID
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		// メンバーの全体を書き直す操作(FOR UPDATE)と直列にし、足した行を古い集約の保存で消させない。
		if err := s.repo.LockWorkspaceShared(ctx, ws); err != nil {
			return err
		}
		u := user.RegisterServiceAccount(uuid.UUID(ws))
		created, err := s.users.CreateIfSubjectAbsent(ctx, u)
		if err != nil {
			return err
		}
		if !created {
			// すでにいる(同時の用意が先に足した場合も含む)ので、その利用者を使う。
			if u, err = s.users.FindBySubject(ctx, u.Subject); err != nil {
				return err
			}
			if !u.IsServiceAccount() {
				return fmt.Errorf("%w: service account subject is taken by a user", domain.ErrConflict)
			}
		}
		if err := s.repo.AddMember(ctx, ws, workspace.Member{
			Principal: u.ID.Principal(), DisplayName: u.Profile.DisplayName, Role: access.RoleMember, ServiceAccount: true, Automation: true,
		}); err != nil {
			return err
		}
		id = u.ID
		return nil
	})
	if err != nil {
		return user.ID{}, err
	}
	return id, nil
}

// ServiceAccount はワークスペース ws の自動化のサービスアカウントの ID を返す。まだ用意していなければ ErrNotFound(作らない)。
// スコープを受けず権限を確かめないので、呼び出し元が権限を確かめた後か、主体を持たない worker の中で呼ぶ。
func (s *Service) ServiceAccount(ctx context.Context, ws workspace.ID) (user.ID, error) {
	u, err := s.users.FindBySubject(ctx, user.ServiceAccountSubject(uuid.UUID(ws)))
	if err != nil {
		return user.ID{}, err
	}
	if !u.IsServiceAccount() {
		// サービスアカウントの sub を人が持っている(EnsureServiceAccount は ErrConflict にする)。サービスアカウントは無い。
		return user.ID{}, fmt.Errorf("%w: service account", domain.ErrNotFound)
	}
	return u.ID, nil
}

// mutate はスコープを作り、ワークスペースの行をロックして読み直してから change を適用して保存する。
// 権限と最後の admin の判定はロックした集約の上で行うので、同時の降格・削除で admin が 0 人にならない。
func (s *Service) mutate(ctx context.Context, actor user.ID, ws workspace.ID,
	change func(access.WorkspaceScope, workspace.Workspace) (workspace.Workspace, error),
) (workspace.Workspace, error) {
	var saved workspace.Workspace
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		w, err := s.repo.FindForUpdate(ctx, scope)
		if err != nil {
			return err
		}
		w, err = change(scope, w)
		if err != nil {
			return err
		}
		if err := s.repo.Save(ctx, w); err != nil {
			return err
		}
		saved = w
		return nil
	})
	if err != nil {
		return workspace.Workspace{}, err
	}
	return saved, nil
}

// InvitationEntry は管理者向けの招待の一覧の 1 件。Expired は未処理のまま期限が切れたことを表し、
// Service の時計で判定する。
type InvitationEntry struct {
	Invitation workspace.Invitation
	Expired    bool
}

// Invite は email 宛ての招待を発行する。ワークスペースの行をロックしてから相手の状態を読むので、
// 同時の招待・承認と食い違わない。
func (s *Service) Invite(ctx context.Context, actor user.ID, ws workspace.ID, email user.Email) (workspace.Invitation, error) {
	var created workspace.Invitation
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		w, err := s.repo.FindForUpdate(ctx, scope)
		if err != nil {
			return err
		}
		st, err := s.inviteeState(ctx, w, email)
		if err != nil {
			return err
		}
		inv, err := w.Invite(scope, email, st, s.now())
		if err != nil {
			return err
		}
		if err := s.repo.CreateInvitation(ctx, inv); err != nil {
			return err
		}
		created = inv
		return nil
	})
	if err != nil {
		return workspace.Invitation{}, err
	}
	return created, nil
}

// inviteeState は email の持ち主がすでにメンバーか、未処理の招待があるかを読む。
func (s *Service) inviteeState(ctx context.Context, w workspace.Workspace, email user.Email) (workspace.InviteeState, error) {
	var st workspace.InviteeState
	u, err := s.users.FindByVerifiedEmail(ctx, email)
	switch {
	case err == nil:
		_, st.IsMember = w.MemberOf(u.ID.Principal())
	case !errors.Is(err, domain.ErrNotFound):
		return workspace.InviteeState{}, err
	}
	pending, err := s.repo.HasPendingInvitation(ctx, w.ID, email)
	if err != nil {
		return workspace.InviteeState{}, err
	}
	st.HasPending = pending
	return st, nil
}

// ListInvitations はワークスペースの招待を返す。PermMemberManage が要る。
func (s *Service) ListInvitations(ctx context.Context, actor user.ID, ws workspace.ID) ([]InvitationEntry, error) {
	scope, err := s.manageScope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	list, err := s.repo.ListInvitations(ctx, scope)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]InvitationEntry, 0, len(list))
	for _, inv := range list {
		out = append(out, InvitationEntry{Invitation: inv, Expired: inv.PendingExpired(now)})
	}
	return out, nil
}

// ResendInvitation は招待の期限を延ばす。招待の行だけをロックする。
func (s *Service) ResendInvitation(ctx context.Context, actor user.ID, ws workspace.ID, id workspace.InvitationID) (workspace.Invitation, error) {
	return s.mutateInvitation(ctx, actor, ws, id, func(scope access.WorkspaceScope, inv workspace.Invitation) (workspace.Invitation, error) {
		return inv.Resend(scope, s.now())
	})
}

// RevokeInvitation は招待を取り消す。招待の行をロックするので、同時の承認とどちらか一方だけが成功する。
func (s *Service) RevokeInvitation(ctx context.Context, actor user.ID, ws workspace.ID, id workspace.InvitationID) error {
	_, err := s.mutateInvitation(ctx, actor, ws, id, func(scope access.WorkspaceScope, inv workspace.Invitation) (workspace.Invitation, error) {
		return inv.Revoke(scope)
	})
	return err
}

// MyInvitations は actor の確認済みのメールアドレス宛ての、期限内の未処理の招待を返す。
// 確認済みのメールアドレスが無ければ空のスライス。
func (s *Service) MyInvitations(ctx context.Context, actor user.ID) ([]InvitationWithWorkspace, error) {
	u, err := s.users.FindByID(ctx, actor)
	if err != nil {
		return nil, err
	}
	email, ok := u.Profile.VerifiedEmail()
	if !ok {
		return []InvitationWithWorkspace{}, nil
	}
	list, err := s.repo.ListPendingInvitationsFor(ctx, email)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]InvitationWithWorkspace, 0, len(list))
	for _, x := range list {
		if !x.Invitation.IsExpired(now) {
			out = append(out, x)
		}
	}
	return out, nil
}

// AcceptInvitation は actor が招待を承認し、member としてワークスペースに加わる。
// ロックは招待の行 → ワークスペースの行の順に取る。すでにメンバーなら ErrConflict で、招待は未処理のまま残る。
func (s *Service) AcceptInvitation(ctx context.Context, actor user.ID, id workspace.InvitationID) (workspace.Workspace, error) {
	var joined workspace.Workspace
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		inv, u, err := s.respond(ctx, actor, id, workspace.Invitation.Accept)
		if err != nil {
			return err
		}
		w, err := s.repo.FindByIDForUpdate(ctx, inv.WorkspaceID)
		if err != nil {
			return err
		}
		w, err = w.AddMember(workspace.Member{Principal: u.ID.Principal(), DisplayName: u.Profile.DisplayName, Role: access.RoleMember})
		if err != nil {
			return err
		}
		if err := s.repo.Save(ctx, w); err != nil {
			return err
		}
		if err := s.repo.SaveInvitation(ctx, inv); err != nil {
			return err
		}
		joined = w
		return nil
	})
	if err != nil {
		return workspace.Workspace{}, err
	}
	return joined, nil
}

// DeclineInvitation は actor が招待を辞退する。
func (s *Service) DeclineInvitation(ctx context.Context, actor user.ID, id workspace.InvitationID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		inv, _, err := s.respond(ctx, actor, id, workspace.Invitation.Decline)
		if err != nil {
			return err
		}
		return s.repo.SaveInvitation(ctx, inv)
	})
}

// respond は招待の行をロックして読み、actor を保存先から読み直して(確認済みのメールアドレスを最新にして)
// answer を適用する。トランザクションの中で呼ぶ。
func (s *Service) respond(ctx context.Context, actor user.ID, id workspace.InvitationID,
	answer func(workspace.Invitation, user.User, time.Time) (workspace.Invitation, error),
) (workspace.Invitation, user.User, error) {
	inv, err := s.repo.FindInvitationForInviteeForUpdate(ctx, id)
	if err != nil {
		return workspace.Invitation{}, user.User{}, err
	}
	u, err := s.users.FindByID(ctx, actor)
	if err != nil {
		return workspace.Invitation{}, user.User{}, err
	}
	inv, err = answer(inv, u, s.now())
	if err != nil {
		return workspace.Invitation{}, user.User{}, err
	}
	return inv, u, nil
}

// manageScope はスコープを作り、招待を管理する権限があるかを招待を読む前に確かめる
// (メンバーだが権限の無い人には、招待の有無に関わらず ErrForbidden を返す)。
func (s *Service) manageScope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	scope, err := s.Scope(ctx, actor, ws)
	if err != nil {
		return access.WorkspaceScope{}, err
	}
	if err := scope.Require(access.PermMemberManage); err != nil {
		return access.WorkspaceScope{}, err
	}
	return scope, nil
}

// mutateInvitation は scope のワークスペースの招待の行をロックして読み、change を適用して保存する。
func (s *Service) mutateInvitation(ctx context.Context, actor user.ID, ws workspace.ID, id workspace.InvitationID,
	change func(access.WorkspaceScope, workspace.Invitation) (workspace.Invitation, error),
) (workspace.Invitation, error) {
	var saved workspace.Invitation
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.manageScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		inv, err := s.repo.FindInvitationForUpdate(ctx, scope, id)
		if err != nil {
			return err
		}
		inv, err = change(scope, inv)
		if err != nil {
			return err
		}
		if err := s.repo.SaveInvitation(ctx, inv); err != nil {
			return err
		}
		saved = inv
		return nil
	})
	if err != nil {
		return workspace.Invitation{}, err
	}
	return saved, nil
}
