package appagentrun

import (
	"context"
	"errors"
	"fmt"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ReviewerApps はワークスペースにレビュー用の App が登録されているかを返す(appgithub.Service が満たす)。メンバーのスコープで
// 権限を確かめた後のワークスペースで呼ぶ。
type ReviewerApps interface {
	HasReviewerApp(ctx context.Context, ws workspace.ID) (bool, error)
}

// WorkspaceLocker はワークスペースの行を FOR SHARE で押さえる(infra/db の WorkspaceRepository が満たす)。
type WorkspaceLocker interface {
	// LockWorkspaceShared はトランザクションの中でワークスペースの行を FOR SHARE で読む。無ければ ErrNotFound。
	LockWorkspaceShared(ctx context.Context, ws workspace.ID) error
}

// ReviewSettingsView は自動レビューの設定と、レビュー用の App の登録の有無と、変えられるか(admin か)。
type ReviewSettingsView struct {
	Settings              agentrun.Settings
	ReviewerAppRegistered bool
	CanManage             bool
}

// ReviewSettings は自動レビューの設定を返す。メンバーなら誰でも読める。
func (s *Service) ReviewSettings(ctx context.Context, actor user.ID, ws workspace.ID) (ReviewSettingsView, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return ReviewSettingsView{}, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return ReviewSettingsView{}, err
	}
	return s.reviewView(ctx, scope)
}

// UpdateReviewSettings はレビュー役(ゼロ値は「なし」)と行数の上限を変える(admin のみ)。今と違うレビュー役は、同じ
// ワークスペースのエージェントで、レビュー用の App がある間だけ選べる(違えば ErrValidation)。「なし」にすることと、今の
// レビュー役のまま(「なし」のままを含む)上限だけを変えることは、App が無くてもできる。ロック順は、ワークスペース(FOR SHARE)から。
func (s *Service) UpdateReviewSettings(ctx context.Context, actor user.ID, ws workspace.ID, reviewer agent.ID, lines agentrun.MaxReviewLines) (ReviewSettingsView, error) {
	var v ReviewSettingsView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		// ワークスペースの行を FOR SHARE で押さえてから始める。エージェントを消す操作(FOR UPDATE)と直列になるので、確かめた
		// エージェントが、保存の前に消えてレビュー役に残ることが無い。
		if err := s.locks.LockWorkspaceShared(ctx, ws); err != nil {
			return err
		}
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		current, err := s.repo.Settings(ctx, ws)
		if err != nil {
			return err
		}
		// 今のレビュー役のままなら、確かめ直さない(App が消えた後も、上限だけを変えられる)。
		if reviewer != (agent.ID{}) && reviewer != current.Reviewer {
			if err := s.requireReviewer(ctx, ws, reviewer); err != nil {
				return err
			}
		}
		if err := s.repo.SaveReviewSettings(ctx, scope, reviewer, lines); err != nil {
			return err
		}
		v, err = s.reviewView(ctx, scope)
		return err
	})
	if err != nil {
		return ReviewSettingsView{}, err
	}
	return v, nil
}

// requireReviewer はエージェント id が ws のエージェントで、ws にレビュー用の App があることを確かめる。本文で参照する ID の
// 不在・別のワークスペースは、404 にせず ErrValidation。
func (s *Service) requireReviewer(ctx context.Context, ws workspace.ID, id agent.ID) error {
	if _, err := s.agents.Find(ctx, ws, id); errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: unknown agent", domain.ErrValidation)
	} else if err != nil {
		return err
	}
	registered, err := s.reviewerApps.HasReviewerApp(ctx, ws)
	if err != nil {
		return err
	}
	if !registered {
		return fmt.Errorf("%w: レビュー用の GitHub App が無いので、レビュー役を選べません。先に GitHub 連携でレビュー用の App を作ってください", domain.ErrValidation)
	}
	return nil
}

func (s *Service) reviewView(ctx context.Context, scope access.WorkspaceScope) (ReviewSettingsView, error) {
	ws := workspace.ID(scope.WorkspaceID())
	set, err := s.repo.Settings(ctx, ws)
	if err != nil {
		return ReviewSettingsView{}, err
	}
	registered, err := s.reviewerApps.HasReviewerApp(ctx, ws)
	if err != nil {
		return ReviewSettingsView{}, err
	}
	return ReviewSettingsView{Settings: set, ReviewerAppRegistered: registered, CanManage: scope.Role().Can(access.PermWorkspaceConfigure)}, nil
}

// ReviewFlows はタスク t の自動レビューの流れを、終わったものも含め新しい順に返す。見られないプロジェクトのタスクは ErrNotFound。
func (s *Service) ReviewFlows(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID) ([]agentrun.ReviewFlow, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	pid, err := s.tasks.Locate(ctx, scope, t)
	if err != nil {
		return nil, err
	}
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.repo.FlowsForTask(ctx, ps, t)
}

// CancelReviewFlow は run を立てる前の待ち(waiting_ci・waiting_review・waiting_fix)にある流れを、canceled_by_user で
// やめる。タスクを書ける人だけができて、コメントは付けない。見られない・別のワークスペースの流れは ErrNotFound、待っていない
// 流れは ErrConflict。ロック順は、ワークスペース(FOR SHARE)→ プロジェクト → タスク(FOR SHARE)→ 流れ(FOR UPDATE)。待っている
// 流れには動いている run が無いので、コメントと run は押さえない。
func (s *Service) CancelReviewFlow(ctx context.Context, actor user.ID, ws workspace.ID, id agentrun.ReviewFlowID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		f, err := s.repo.FlowInScope(ctx, scope, id)
		if err != nil {
			return err
		}
		pid, err := s.tasks.Locate(ctx, scope, f.TaskID)
		if err != nil {
			return err
		}
		ps, err := s.projects.LockedProjectScope(ctx, actor, ws, pid)
		if err != nil {
			return err
		}
		if err := ps.Require(access.PermTaskWrite); err != nil {
			return err
		}
		if _, err := s.tasks.FindShared(ctx, ps, f.TaskID); err != nil {
			return err
		}
		if f, err = s.repo.FlowForUpdate(ctx, id); err != nil {
			return err
		}
		if f, err = f.CancelByUser(); err != nil {
			return err
		}
		if err := s.repo.SaveFlow(ctx, f); err != nil {
			return err
		}
		s.events.Publish(ctx, app.AgentRunChanged{WorkspaceID: f.WorkspaceID, ProjectID: pid, TaskID: f.TaskID, RunID: flowSignalRun(f)})
		return nil
	})
}

// flowSignalRun は流れ f の変化の合図に添える run の ID。今動いている run、無ければ直前に終わった run、どちらも無ければ
// 流れを始めた run。
func flowSignalRun(f agentrun.ReviewFlow) agentrun.ID {
	switch {
	case f.Run != (agentrun.ID{}):
		return f.Run
	case f.LastRun != (agentrun.ID{}):
		return f.LastRun
	}
	return f.Trigger
}
