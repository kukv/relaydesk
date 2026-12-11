// Package appstatus はワークスペースのステータスのユースケース。読み書きはすべてワークスペースのスコープを通す。
package appstatus

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/status"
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

// List はワークスペースのステータスを並び順に返す。
func (s *Service) List(ctx context.Context, actor user.ID, ws workspace.ID) ([]status.Status, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return nil, err
	}
	set, err := s.repo.LoadSet(ctx, scope)
	if err != nil {
		return nil, err
	}
	return set.Statuses, nil
}

// Create はステータスを末尾に足す。
func (s *Service) Create(ctx context.Context, actor user.ID, ws workspace.ID, name status.Name, c color.Color, cat status.Category, duplicate bool) (status.Status, error) {
	var added status.Status
	err := s.mutate(ctx, actor, ws, func(scope access.WorkspaceScope, set status.Set) (status.Set, error) {
		set, st, err := set.Add(scope, name, c, cat, duplicate)
		added = st
		return set, err
	})
	if err != nil {
		return status.Status{}, err
	}
	return added, nil
}

// Update はステータスの名前・色・重複扱いの印を変える。
func (s *Service) Update(ctx context.Context, actor user.ID, ws workspace.ID, id status.ID, name status.Name, c color.Color, duplicate bool) (status.Status, error) {
	var saved status.Set
	err := s.mutate(ctx, actor, ws, func(scope access.WorkspaceScope, set status.Set) (status.Set, error) {
		set, err := set.Update(scope, id, name, c, duplicate)
		saved = set
		return set, err
	})
	if err != nil {
		return status.Status{}, err
	}
	st, _ := saved.Find(id)
	return st, nil
}

// Delete はステータスを消す。タスクが使っていれば ErrConflict。
func (s *Service) Delete(ctx context.Context, actor user.ID, ws workspace.ID, id status.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, set, err := s.lockedSet(ctx, actor, ws)
		if err != nil {
			return err
		}
		// 権限・存在(と分類の最後の 1 つ)を先に集約で確かめ、権限の無い人や無い ID のためにタスクの表を読まない。
		if _, err := set.Remove(scope, id, false); err != nil {
			return err
		}
		inUse, err := s.repo.InUse(ctx, scope, id)
		if err != nil {
			return err
		}
		set, err = set.Remove(scope, id, inUse)
		if err != nil {
			return err
		}
		return s.repo.SaveSet(ctx, scope, set)
	})
}

// Reorder はステータスを ids の順に並べ替え、並べ替えた一覧を返す。
func (s *Service) Reorder(ctx context.Context, actor user.ID, ws workspace.ID, ids []status.ID) ([]status.Status, error) {
	var saved status.Set
	err := s.mutate(ctx, actor, ws, func(scope access.WorkspaceScope, set status.Set) (status.Set, error) {
		set, err := set.Reorder(scope, ids)
		saved = set
		return set, err
	})
	if err != nil {
		return nil, err
	}
	return saved.Statuses, nil
}

// mutate はロックしたステータスの集合に change を適用して保存する。
func (s *Service) mutate(ctx context.Context, actor user.ID, ws workspace.ID,
	change func(access.WorkspaceScope, status.Set) (status.Set, error),
) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, set, err := s.lockedSet(ctx, actor, ws)
		if err != nil {
			return err
		}
		set, err = change(scope, set)
		if err != nil {
			return err
		}
		return s.repo.SaveSet(ctx, scope, set)
	})
}

// lockedSet はワークスペースの行を FOR SHARE で押さえてスコープを作り、ステータスの行をすべてロックして読む。
// ロックの順はワークスペース → ステータスで、メンバーを外す操作(ワークスペースの行を FOR UPDATE)と直列になる。
// ワークスペースが無ければ ErrNotFound で、非メンバーと区別しない。トランザクションの中で呼ぶ。
func (s *Service) lockedSet(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, status.Set, error) {
	if err := s.locks.LockWorkspaceShared(ctx, ws); err != nil {
		return access.WorkspaceScope{}, status.Set{}, err
	}
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return access.WorkspaceScope{}, status.Set{}, err
	}
	set, err := s.repo.LoadSetForUpdate(ctx, scope)
	if err != nil {
		return access.WorkspaceScope{}, status.Set{}, err
	}
	return scope, set, nil
}

// Seeder は新しいワークスペースに既定のステータスを入れる。appworkspace.WorkspaceCreatedHook を満たし、
// ワークスペースを作る操作と同じトランザクションの中で呼ばれる。
type Seeder struct {
	repo Repository
}

func NewSeeder(repo Repository) Seeder {
	return Seeder{repo: repo}
}

func (h Seeder) WorkspaceCreated(ctx context.Context, ws workspace.ID) error {
	return h.repo.InsertDefaults(ctx, status.Defaults(ws))
}
