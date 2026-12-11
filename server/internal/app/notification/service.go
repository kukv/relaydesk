package appnotification

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Deps は Service が使う Repository と、他のコンテキストの読み取り。
type Deps struct {
	Repo     Repository
	Scopes   Scoper
	Projects ProjectScoper
	Tasks    TaskLocator
	Tx       app.TxRunner
}

// Service はタスクの購読を本人が見る・変えるユースケース。タスクを見られる人(PermProjectRead)なら誰でも使え、
// 見られないプロジェクトのタスクは ErrNotFound。
type Service struct {
	repo     Repository
	scopes   Scoper
	projects ProjectScoper
	tasks    TaskLocator
	tx       app.TxRunner
}

func NewService(d Deps) *Service {
	return &Service{repo: d.Repo, scopes: d.Scopes, projects: d.Projects, tasks: d.Tasks, tx: d.Tx}
}

// Subscription は行為者がタスク id を購読しているかを返す。
func (s *Service) Subscription(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (bool, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return false, err
	}
	pid, err := s.tasks.Locate(ctx, scope, id)
	if err != nil {
		return false, err
	}
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return false, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return false, err
	}
	return s.repo.IsSubscribed(ctx, ps, id, actor)
}

// Subscribe は行為者をタスク id の購読者にする。既に購読していても成功する。
func (s *Service) Subscribe(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.lockTask(ctx, actor, ws, id); err != nil {
			return err
		}
		return s.repo.Subscribe(ctx, ws, id, []user.ID{actor})
	})
}

// Unsubscribe は行為者のタスク id の購読を外す。購読していなくても成功する。
func (s *Service) Unsubscribe(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.lockTask(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		return s.repo.Unsubscribe(ctx, ps, id, actor)
	})
}

// lockTask はワークスペース(FOR SHARE)→ タスク id(FOR SHARE)の順に押さえ、タスクの ProjectScope を返す。
// トランザクションの中で呼ぶ。タスクの行を押さえるのは、削除・移動と直列にして、消えたタスクに購読を残さないため。
func (s *Service) lockTask(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (access.ProjectScope, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return access.ProjectScope{}, err
	}
	pid, err := s.tasks.Locate(ctx, scope, id)
	if err != nil {
		return access.ProjectScope{}, err
	}
	ps, err := s.projects.LockedProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return access.ProjectScope{}, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return access.ProjectScope{}, err
	}
	if _, err := s.tasks.FindShared(ctx, ps, id); err != nil {
		return access.ProjectScope{}, err
	}
	return ps, nil
}
