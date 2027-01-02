package appworkspace

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ServiceAccountUpdate はサービスアカウントを変える入力。nil の項目は変えない。
type ServiceAccountUpdate struct {
	Name        *user.DisplayName
	Description *workspace.ServiceAccountDescription
}

// ListServiceAccounts は手で作ったサービスアカウントを作成順に返す(メンバーなら誰でも)。過去の名前を出せるように
// 削除済みも含む。自動化は含まない。
func (s *Service) ListServiceAccounts(ctx context.Context, actor user.ID, ws workspace.ID) ([]workspace.ServiceAccount, error) {
	scope, err := s.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return nil, err
	}
	return s.repo.ListServiceAccounts(ctx, scope)
}

// CreateServiceAccount はサービスアカウントを作り、member としてワークスペースに入れる。
func (s *Service) CreateServiceAccount(ctx context.Context, actor user.ID, ws workspace.ID, name user.DisplayName, desc workspace.ServiceAccountDescription) (workspace.ServiceAccount, error) {
	u := user.RegisterNamedServiceAccount(name)
	a := workspace.ServiceAccount{ID: u.ID, WorkspaceID: ws, Name: name, Description: desc}
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.mutate(ctx, actor, ws, func(scope access.WorkspaceScope, w workspace.Workspace) (workspace.Workspace, error) {
			return w.AddServiceAccount(scope, u)
		}); err != nil {
			return err
		}
		if err := s.users.Save(ctx, u); err != nil {
			return err
		}
		return s.repo.CreateServiceAccount(ctx, a)
	})
	if err != nil {
		return workspace.ServiceAccount{}, err
	}
	return a, nil
}

// UpdateServiceAccount はサービスアカウントの名前・説明のうち、渡したものを変える。
func (s *Service) UpdateServiceAccount(ctx context.Context, actor user.ID, ws workspace.ID, id user.ID, in ServiceAccountUpdate) (workspace.ServiceAccount, error) {
	var saved workspace.ServiceAccount
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		// 名前を渡さないときも、今の名前で通して権限と対象を確かめる。
		a, err := s.changeServiceAccount(ctx, actor, ws, id, func(scope access.WorkspaceScope, w workspace.Workspace) (workspace.Workspace, error) {
			m, _ := w.MemberOf(id.Principal())
			name := m.DisplayName
			if in.Name != nil {
				name = *in.Name
			}
			return w.RenameServiceAccount(scope, id, name)
		})
		if err != nil {
			return err
		}
		if in.Name != nil {
			u, err := s.users.FindByID(ctx, id)
			if err != nil {
				return err
			}
			if err := s.users.Save(ctx, u.Rename(*in.Name)); err != nil {
				return err
			}
			a.Name = *in.Name
		}
		if in.Description != nil {
			a = a.Describe(*in.Description)
		}
		if err := s.repo.SaveServiceAccount(ctx, a); err != nil {
			return err
		}
		saved = a
		return nil
	})
	if err != nil {
		return workspace.ServiceAccount{}, err
	}
	return saved, nil
}

// DeleteServiceAccount はサービスアカウントをワークスペースから外し、削除済みにする。同じトランザクションで
// RemoveMember と同じフックを呼ぶ。利用者の行は、過去のタスクや履歴が指すので残す。
func (s *Service) DeleteServiceAccount(ctx context.Context, actor user.ID, ws workspace.ID, id user.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		a, err := s.changeServiceAccount(ctx, actor, ws, id, func(scope access.WorkspaceScope, w workspace.Workspace) (workspace.Workspace, error) {
			return w.RemoveServiceAccount(scope, id)
		})
		if err != nil {
			return err
		}
		if err := s.repo.SaveServiceAccount(ctx, a.Delete(s.now())); err != nil {
			return err
		}
		return s.memberRemoved(ctx, ws, id.Principal())
	})
}

// changeServiceAccount は change を適用して保存し(mutate)、サービスアカウント id を読んで返す。トランザクションの中で呼ぶ。
func (s *Service) changeServiceAccount(ctx context.Context, actor user.ID, ws workspace.ID, id user.ID,
	change func(access.WorkspaceScope, workspace.Workspace) (workspace.Workspace, error),
) (workspace.ServiceAccount, error) {
	scope, err := s.Scope(ctx, actor, ws)
	if err != nil {
		return workspace.ServiceAccount{}, err
	}
	if _, err := s.mutate(ctx, actor, ws, change); err != nil {
		return workspace.ServiceAccount{}, err
	}
	return s.repo.FindServiceAccount(ctx, scope, id)
}
