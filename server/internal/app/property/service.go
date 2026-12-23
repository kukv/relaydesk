// Package appproperty はカスタムプロパティの定義と、プロジェクトでの選択のユースケース。共通の定義はワークスペースの
// スコープ、専用の定義と選択はプロジェクトのスコープ(appproject.Service が作る)を通す。
package appproperty

import (
	"context"
	"errors"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type Service struct {
	repo        Repository
	scopes      Scoper
	locks       WorkspaceLocker
	projects    ProjectScoper
	projectRows ProjectLocker
	tx          app.TxRunner
	events      app.Publisher
}

func NewService(repo Repository, scopes Scoper, locks WorkspaceLocker, projects ProjectScoper, projectRows ProjectLocker, tx app.TxRunner, events app.Publisher) *Service {
	return &Service{repo: repo, scopes: scopes, locks: locks, projects: projects, projectRows: projectRows, tx: tx, events: events}
}

// ListShared はワークスペースの共通の定義を(アーカイブ済みを含めて)並び順に返す。
func (s *Service) ListShared(ctx context.Context, actor user.ID, ws workspace.ID) ([]property.Definition, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return nil, err
	}
	return s.repo.ListShared(ctx, scope)
}

// CreateShared は共通の定義を末尾に作る。同名の共通の定義があれば ErrConflict、件数が上限なら ErrValidation
// (権限の無い人には先に ErrForbidden)。
func (s *Service) CreateShared(ctx context.Context, actor user.ID, ws workspace.ID, name property.Name, typ property.Type,
	options []property.OptionInput,
) (property.Definition, error) {
	var created property.Definition
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		d, err := property.CreateShared(scope, name, typ, options)
		if err != nil {
			return err
		}
		existing, err := s.repo.ListShared(ctx, scope)
		if err != nil {
			return err
		}
		if err := property.CheckSharedCount(len(existing)); err != nil {
			return err
		}
		created, err = s.repo.Create(ctx, d)
		return err
	})
	if err != nil {
		return property.Definition{}, err
	}
	return created, nil
}

// UpdateShared は共通の定義の名前・選択肢・アーカイブを変える。専用の定義の ID なら ErrNotFound。
func (s *Service) UpdateShared(ctx context.Context, actor user.ID, ws workspace.ID, id property.ID, name property.Name,
	options []property.OptionInput, archived bool,
) (property.Definition, error) {
	var saved property.Definition
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		d, err := s.repo.FindSharedForUpdate(ctx, scope, id)
		if err != nil {
			return err
		}
		if saved, err = d.UpdateShared(scope, name, options, archived); err != nil {
			return err
		}
		return s.repo.Save(ctx, scope, saved)
	})
	if err != nil {
		return property.Definition{}, err
	}
	return saved, nil
}

// ReorderShared は共通の定義を ids の順に並べ替え、並べ替えた一覧を返す。
func (s *Service) ReorderShared(ctx context.Context, actor user.ID, ws workspace.ID, ids []property.ID) ([]property.Definition, error) {
	var saved []property.Definition
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		defs, err := s.repo.ListSharedForUpdate(ctx, scope)
		if err != nil {
			return err
		}
		if saved, err = property.ReorderShared(scope, defs, ids); err != nil {
			return err
		}
		for _, d := range saved {
			if err := s.repo.Save(ctx, scope, d); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// ListForProject は共通の定義(選択済みかを付けたもの)と、そのプロジェクトの専用の定義を返す。
func (s *Service) ListForProject(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) ([]ProjectProperty, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, id)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.repo.ListForProject(ctx, ps)
}

// CreateForProject はプロジェクトの専用の定義を末尾に作る。同じプロジェクトに同名の専用の定義があれば ErrConflict、
// 件数が上限なら ErrValidation(権限の無い人には先に ErrForbidden)。
func (s *Service) CreateForProject(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, name property.Name,
	typ property.Type, options []property.OptionInput,
) (property.Definition, error) {
	var created property.Definition
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.projects.LockedProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		d, err := property.CreateForProject(ps, name, typ, options)
		if err != nil {
			return err
		}
		existing, err := s.repo.ListForProject(ctx, ps)
		if err != nil {
			return err
		}
		own := 0
		for _, pp := range existing {
			if pp.Definition.ProjectOnly {
				own++
			}
		}
		if err := property.CheckProjectCount(own); err != nil {
			return err
		}
		if created, err = s.repo.Create(ctx, d); err != nil {
			return err
		}
		s.events.Publish(ctx, app.ProjectChanged{WorkspaceID: ws, ProjectID: id})
		return nil
	})
	if err != nil {
		return property.Definition{}, err
	}
	return created, nil
}

// UpdateInProject はプロジェクトの専用の定義を変える。共通の定義・別のプロジェクトの専用の定義の ID なら ErrNotFound。
// ロック順はカタログ(プロパティ定義)→ プロジェクトなので、プロジェクトの行は押さえず、定義のロックを待つ間に
// 非公開にされた・ロールが変わったときのために、ロックした後の状態で ProjectScope を作り直す。
func (s *Service) UpdateInProject(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, pid property.ID,
	name property.Name, options []property.OptionInput, archived bool,
) (property.Definition, error) {
	var saved property.Definition
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.projects.LockedProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		d, err := s.repo.FindProjectForUpdate(ctx, first, pid)
		if err != nil {
			return err
		}
		ps, err := s.projects.ProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if saved, err = d.UpdateInProject(ps, name, options, archived); err != nil {
			return err
		}
		if err := s.repo.Save(ctx, ps.Workspace(), saved); err != nil {
			return err
		}
		s.events.Publish(ctx, app.ProjectChanged{WorkspaceID: ws, ProjectID: id})
		return nil
	})
	if err != nil {
		return property.Definition{}, err
	}
	return saved, nil
}

// ReorderInProject はプロジェクトの専用の定義を ids の順に並べ替え、変えた後のプロジェクトから見た一覧を返す。
// ロックの順と権限の判定は UpdateInProject と同じ(定義を押さえた後の状態で ProjectScope を作り直す)。
func (s *Service) ReorderInProject(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, ids []property.ID) ([]ProjectProperty, error) {
	var list []ProjectProperty
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.projects.LockedProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		defs, err := s.repo.ListProjectForUpdate(ctx, first)
		if err != nil {
			return err
		}
		ps, err := s.projects.ProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		saved, err := property.ReorderInProject(ps, defs, ids)
		if err != nil {
			return err
		}
		for _, d := range saved {
			if err := s.repo.Save(ctx, ps.Workspace(), d); err != nil {
				return err
			}
		}
		s.events.Publish(ctx, app.ProjectChanged{WorkspaceID: ws, ProjectID: id})
		list, err = s.repo.ListForProject(ctx, ps)
		return err
	})
	if err != nil {
		return nil, err
	}
	return list, nil
}

// SetSelection はプロジェクトで使う共通の定義を ids にし、変えた後の一覧を返す。ロック順はワークスペース(FOR SHARE)
// → 定義(FOR SHARE)→ プロジェクト(FOR UPDATE)。プロジェクトの行を押さえて選択の変更どうしを直列にし、押さえた後の
// 状態で ProjectScope を作り直してから権限を判定する。
func (s *Service) SetSelection(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, ids []property.ID) ([]ProjectProperty, error) {
	var list []ProjectProperty
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.projects.LockedProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		// 無い ID の ErrValidation はここで返さず、権限を判定した後に Select が unknown property で返す
		// (権限の無い人には本文の ID の検証結果を見せない)。
		defs, err := s.repo.FindSharedDefinitions(ctx, first.Workspace(), ids)
		if err != nil && !errors.Is(err, domain.ErrValidation) {
			return err
		}
		if _, err := s.projectRows.FindForUpdate(ctx, first); err != nil {
			return err
		}
		ps, err := s.projects.ProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		selected, err := property.Select(ps, defs, ids)
		if err != nil {
			return err
		}
		if err := s.repo.SaveSelection(ctx, ps, selected); err != nil {
			return err
		}
		s.events.Publish(ctx, app.ProjectChanged{WorkspaceID: ws, ProjectID: id})
		list, err = s.repo.ListForProject(ctx, ps)
		return err
	})
	if err != nil {
		return nil, err
	}
	return list, nil
}

// lockedScope はワークスペースの行を FOR SHARE でロックしてからスコープを作る。共通の定義を変える操作はすべて
// トランザクションの中でここを最初に通す(ロックの順はワークスペース → プロパティ定義)。
// ワークスペースが無ければ ErrNotFound で、非メンバーと区別しない。
func (s *Service) lockedScope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	if err := s.locks.LockWorkspaceShared(ctx, ws); err != nil {
		return access.WorkspaceScope{}, err
	}
	return s.scopes.Scope(ctx, actor, ws)
}
