// Package appworkspace はワークスペースとメンバーのユースケース。ワークスペース内の読み書きのスコープ(Scope)を作る。
package appworkspace

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type Service struct {
	repo      Repository
	users     appuser.Repository
	tx        app.TxRunner
	onRemoved []MemberRemovedHook
}

func NewService(repo Repository, users appuser.Repository, tx app.TxRunner, onRemoved []MemberRemovedHook) *Service {
	return &Service{repo: repo, users: users, tx: tx, onRemoved: slices.Clone(onRemoved)}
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

// Create はワークスペースを作る。actor はセッションの値を信用せず保存先から読み直し、システム管理者でなければ ErrForbidden。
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
		for _, h := range s.onRemoved {
			if err := h.MemberRemoved(ctx, ws, target); err != nil {
				return err
			}
		}
		return nil
	})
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
