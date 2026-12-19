// Package appteam はチームのユースケース。読み書きはすべてワークスペースのスコープを通す。
package appteam

import (
	"context"
	"errors"
	"slices"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type Service struct {
	repo      Repository
	scopes    Scoper
	members   MembershipChecker
	tx        app.TxRunner
	onDeleted []TeamDeletedHook
}

func NewService(repo Repository, scopes Scoper, members MembershipChecker, tx app.TxRunner, onDeleted []TeamDeletedHook) *Service {
	return &Service{repo: repo, scopes: scopes, members: members, tx: tx, onDeleted: slices.Clone(onDeleted)}
}

// Create はチームを作り、表示名を埋めて読み直したものを返す。
func (s *Service) Create(ctx context.Context, actor user.ID, ws workspace.ID, name team.Name) (team.Team, error) {
	var created team.Team
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		t, err := team.Create(scope, name)
		if err != nil {
			return err
		}
		if err := s.repo.Create(ctx, t); err != nil {
			return err
		}
		created, err = s.repo.Find(ctx, scope, t.ID)
		return err
	})
	if err != nil {
		return team.Team{}, err
	}
	return created, nil
}

// List はワークスペースのチームを返す。
func (s *Service) List(ctx context.Context, actor user.ID, ws workspace.ID) ([]team.Team, error) {
	scope, err := s.readScope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	return s.repo.List(ctx, scope)
}

// Get はチームをメンバーごと返す。
func (s *Service) Get(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID) (team.Team, error) {
	scope, err := s.readScope(ctx, actor, ws)
	if err != nil {
		return team.Team{}, err
	}
	return s.repo.Find(ctx, scope, id)
}

// Rename はチームの名前を変える。
func (s *Service) Rename(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID, name team.Name) (team.Team, error) {
	return s.mutate(ctx, actor, ws, id, func(scope access.WorkspaceScope, t team.Team) (team.Team, error) {
		return t.Rename(scope, name)
	})
}

// PutMember は uid をチームに入れる(すでにメンバーならロールを変える)。uid がワークスペースのメンバーでなければ
// ErrValidation(権限の判定の後)、ワークスペースのサービスアカウントなら ErrForbidden。
func (s *Service) PutMember(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID, uid user.ID, role access.TeamRole) (team.Team, error) {
	var saved team.Team
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		wsMember, err := s.isWorkspaceMember(ctx, workspace.ID(scope.WorkspaceID()), uid)
		if err != nil {
			return err
		}
		sa, err := s.isServiceAccount(ctx, scope, uid)
		if err != nil {
			return err
		}
		saved, err = s.apply(ctx, scope, id, func(scope access.WorkspaceScope, t team.Team) (team.Team, error) {
			if err := team.RequireManualMember(sa); err != nil {
				return team.Team{}, err
			}
			return t.PutMember(scope, wsMember, uid, role)
		})
		return err
	})
	if err != nil {
		return team.Team{}, err
	}
	return saved, nil
}

// RemoveMember は uid をチームから外す(本人なら脱退)。
func (s *Service) RemoveMember(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID, uid user.ID) error {
	_, err := s.mutate(ctx, actor, ws, id, func(scope access.WorkspaceScope, t team.Team) (team.Team, error) {
		return t.RemoveMember(scope, uid)
	})
	return err
}

// Delete はチームを消す。PermTeamManageAny が要る。同じトランザクションで、チームの行を消す前にフックを呼ぶ
// (プロジェクトの参加チームから外す、など)。
func (s *Service) Delete(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		t, err := s.repo.FindForUpdate(ctx, scope, id)
		if err != nil {
			return err
		}
		if err := t.CanDelete(scope); err != nil {
			return err
		}
		for _, h := range s.onDeleted {
			if err := h.TeamDeleted(ctx, t.WorkspaceID, id); err != nil {
				return err
			}
		}
		return s.repo.Delete(ctx, scope, id)
	})
}

// lockedScope はワークスペースの行を FOR SHARE でロックしてからスコープを作る。チームを変える操作はすべて
// トランザクションの中でここを最初に通す。ロックの順はワークスペースの行 → チームの行で、メンバーを外す操作
// (ワークスペースの行を FOR UPDATE → フックでチームのメンバーを消す)と揃う。外す操作と直列になるので、
// 外す前に読んだ所属やメンバーの集合で保存して、外された人をチームに残す・戻すことがない。
// ワークスペースが無ければ ErrNotFound で、非メンバーと区別しない。
func (s *Service) lockedScope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	if err := s.members.LockWorkspaceShared(ctx, ws); err != nil {
		return access.WorkspaceScope{}, err
	}
	return s.scopes.Scope(ctx, actor, ws)
}

// readScope はスコープを作り、ワークスペースを読む権限を確かめる。
func (s *Service) readScope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return access.WorkspaceScope{}, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return access.WorkspaceScope{}, err
	}
	return scope, nil
}

// isWorkspaceMember は uid がワークスペースのメンバーかを返す。ErrNotFound だけを false にし、他のエラーは返す。
func (s *Service) isWorkspaceMember(ctx context.Context, ws workspace.ID, uid user.ID) (bool, error) {
	_, err := s.members.FindMembership(ctx, ws, uid.Principal())
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, domain.ErrNotFound):
		return false, nil
	default:
		return false, err
	}
}

// isServiceAccount は uid がスコープのワークスペースのサービスアカウントかを返す。メンバーでなければ false。
func (s *Service) isServiceAccount(ctx context.Context, scope access.WorkspaceScope, uid user.ID) (bool, error) {
	w, err := s.members.Find(ctx, scope)
	if err != nil {
		return false, err
	}
	m, ok := w.MemberOf(uid.Principal())
	return ok && m.IsServiceAccount(), nil
}

// mutate はワークスペースの行をロックしてスコープを作り、apply でチームを変えて保存する。
func (s *Service) mutate(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID,
	change func(access.WorkspaceScope, team.Team) (team.Team, error),
) (team.Team, error) {
	var saved team.Team
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		saved, err = s.apply(ctx, scope, id, change)
		return err
	})
	if err != nil {
		return team.Team{}, err
	}
	return saved, nil
}

// apply はチームの行をスコープのワークスペースで絞ってロックして読み、change を適用して保存する。
// 返すのは表示名を埋めて読み直したもの。トランザクションの中で呼ぶ。
func (s *Service) apply(ctx context.Context, scope access.WorkspaceScope, id team.ID,
	change func(access.WorkspaceScope, team.Team) (team.Team, error),
) (team.Team, error) {
	t, err := s.repo.FindForUpdate(ctx, scope, id)
	if err != nil {
		return team.Team{}, err
	}
	t, err = change(scope, t)
	if err != nil {
		return team.Team{}, err
	}
	if err := s.repo.Save(ctx, scope, t); err != nil {
		return team.Team{}, err
	}
	return s.repo.Find(ctx, scope, id)
}

// MemberRemovalHook はワークスペースから外れた人を、そのワークスペースのすべてのチームからも外す。
// appworkspace.MemberRemovedHook を満たし、外す操作と同じトランザクションの中で呼ばれる。
type MemberRemovalHook struct {
	repo Repository
}

func NewMemberRemovalHook(repo Repository) MemberRemovalHook {
	return MemberRemovalHook{repo: repo}
}

// MemberRemoved は人なら RemoveUserFromAll を呼ぶ。チームのメンバーは人だけなので、エージェントは何もしない。
func (h MemberRemovalHook) MemberRemoved(ctx context.Context, ws workspace.ID, who principal.Principal) error {
	if !who.Kind.IsUser() {
		return nil
	}
	return h.repo.RemoveUserFromAll(ctx, ws, user.ID(who.ID))
}
