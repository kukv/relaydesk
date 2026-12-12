package appgithub

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// RepositoryChoice はプロジェクトに紐づけるリポジトリの選び方(domain の github.RepositoryChoice)。
type RepositoryChoice = github.RepositoryChoice

// WorkspaceRepositories はワークスペースで見えるリポジトリを返す(メンバーなら誰でも)。連携が無効なら ErrNotFound。
func (s *Service) WorkspaceRepositories(ctx context.Context, actor user.ID, ws workspace.ID) ([]github.Repository, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, err
	}
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return nil, err
	}
	return s.repo.WorkspaceRepositories(ctx, scope)
}

// ProjectRepositories はプロジェクトに紐づけたリポジトリと、呼び出した人が変えられるか(PermProjectManage)を返す
// (プロジェクトを見られる人)。連携が無効なら ErrNotFound。
func (s *Service) ProjectRepositories(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID) ([]ProjectRepository, bool, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, false, err
	}
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return nil, false, err
	}
	rs, err := s.repo.ProjectRepositories(ctx, ps)
	if err != nil {
		return nil, false, err
	}
	return rs, ps.Role().Can(access.PermProjectManage), nil
}

// SetProjectRepositories はプロジェクトに紐づけるリポジトリを in に入れ替える(PermProjectManage)。空なら紐づけを
// すべて外す。選び方は domain の ValidateProjectRepositories で、そのワークスペースのリポジトリに照らして確かめる。
func (s *Service) SetProjectRepositories(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, in []RepositoryChoice) ([]ProjectRepository, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, err
	}
	var out []ProjectRepository
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.projects.LockedProjectScope(ctx, actor, ws, pid)
		if err != nil {
			return err
		}
		if err := ps.Require(access.PermProjectManage); err != nil {
			return err
		}
		available, err := s.repo.WorkspaceRepositories(ctx, ps.Workspace())
		if err != nil {
			return err
		}
		if err := github.ValidateProjectRepositories(in, available); err != nil {
			return err
		}
		byID := make(map[github.RepositoryID]github.Repository, len(available))
		for _, r := range available {
			byID[r.ID] = r
		}
		rs := make([]ProjectRepository, 0, len(in))
		for _, c := range in {
			rs = append(rs, ProjectRepository{Repository: byID[c.ID], Default: c.Default})
		}
		if err := s.repo.SetProjectRepositories(ctx, ps, rs); err != nil {
			return err
		}
		out, err = s.repo.ProjectRepositories(ctx, ps)
		return err
	})
	return out, err
}
