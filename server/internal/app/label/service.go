// Package applabel はワークスペースのラベルのユースケース。読み書きはすべてワークスペースのスコープを通す。
package applabel

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type Service struct {
	repo   Repository
	scopes Scoper
	locks  WorkspaceLocker
	tx     app.TxRunner
}

func NewService(repo Repository, scopes Scoper, locks WorkspaceLocker, tx app.TxRunner) *Service {
	return &Service{repo: repo, scopes: scopes, locks: locks, tx: tx}
}

// List はワークスペースのラベルを名前順に返す。
func (s *Service) List(ctx context.Context, actor user.ID, ws workspace.ID) ([]label.Label, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return nil, err
	}
	return s.repo.List(ctx, scope)
}

// Create はラベルを作る。同名があれば ErrConflict、件数が上限なら ErrValidation(権限の無い人には先に ErrForbidden)。
func (s *Service) Create(ctx context.Context, actor user.ID, ws workspace.ID, name label.Name, c color.Color) (label.Label, error) {
	var created label.Label
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		l, err := label.Create(scope, name, c)
		if err != nil {
			return err
		}
		existing, err := s.repo.List(ctx, scope)
		if err != nil {
			return err
		}
		if err := label.CheckCount(len(existing)); err != nil {
			return err
		}
		created = l
		return s.repo.Create(ctx, l)
	})
	if err != nil {
		return label.Label{}, err
	}
	return created, nil
}

// Update はラベルの名前と色を変える。同名が他にあれば ErrConflict。
func (s *Service) Update(ctx context.Context, actor user.ID, ws workspace.ID, id label.ID, name label.Name, c color.Color) (label.Label, error) {
	var saved label.Label
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		l, err := s.repo.FindForUpdate(ctx, scope, id)
		if err != nil {
			return err
		}
		saved, err = l.Update(scope, name, c)
		if err != nil {
			return err
		}
		return s.repo.Save(ctx, scope, saved)
	})
	if err != nil {
		return label.Label{}, err
	}
	return saved, nil
}

// Delete はラベルを消す。付いていたタスクからも外れる。
func (s *Service) Delete(ctx context.Context, actor user.ID, ws workspace.ID, id label.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		l, err := s.repo.FindForUpdate(ctx, scope, id)
		if err != nil {
			return err
		}
		if err := l.CanDelete(scope); err != nil {
			return err
		}
		return s.repo.Delete(ctx, scope, id)
	})
}

// lockedScope はワークスペースの行を FOR SHARE でロックしてからスコープを作る。ラベルを変える操作はすべて
// トランザクションの中でここを最初に通す(ロックの順はワークスペース → ラベル)。
// ワークスペースが無ければ ErrNotFound で、非メンバーと区別しない。
func (s *Service) lockedScope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	if err := s.locks.LockWorkspaceShared(ctx, ws); err != nil {
		return access.WorkspaceScope{}, err
	}
	return s.scopes.Scope(ctx, actor, ws)
}
