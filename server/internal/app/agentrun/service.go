package appagentrun

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
}

// ProjectScoper はプロジェクトのスコープを作る(appproject.Service が満たす)。メンバーでない・プロジェクトが無い・
// 見られないのいずれも ErrNotFound。
type ProjectScoper interface {
	ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
	// LockedProjectScope はワークスペースの行を FOR SHARE で押さえてから ProjectScope を作る。
	LockedProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
}

// TaskLocator はタスクの所属を引き、行を押さえる(タスクの Repository が満たす)。
type TaskLocator interface {
	// Locate はタスクの所属プロジェクトを返す。見られるプロジェクトのタスクでなければ ErrNotFound。
	Locate(ctx context.Context, scope access.WorkspaceScope, id task.ID) (project.ID, error)
	// FindShared はトランザクションの中でタスクの行を FOR SHARE で押さえてから読む。
	FindShared(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error)
}

// SubtaskCreator はエージェントとして子タスクをまとめて作る(apptask.Service が満たす)。
type SubtaskCreator interface {
	CreateSubtasksAsAgent(ctx context.Context, ra agentrun.Run, approver user.ID, subs []agentrun.ProposedSubtask) ([]apptask.TaskView, error)
}

// AgentPoster はエージェントとしてコメントを書く(appcomment.Service が満たす)。
type AgentPoster interface {
	PostAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body) (appcomment.CommentRecord, error)
}

// ServiceDeps は Service が使うもの。
type ServiceDeps struct {
	Repo     Repository
	Scopes   Scoper
	Projects ProjectScoper
	Tasks    TaskLocator
	Subtasks SubtaskCreator
	Comments AgentPoster
	Tx       app.TxRunner
	Events   app.Publisher
	Now      func() time.Time
	// Agents と ReviewerApps は、自動レビューの設定を変えるときに、レビュー役にするエージェントとレビュー用の App を確かめる。
	Agents       AgentFinder
	ReviewerApps ReviewerApps
	// Locks は自動レビューの設定を変えるときに、ワークスペースの行を FOR SHARE で押さえる。
	Locks WorkspaceLocker
}

// Service は HTTP から run を見る・中止する・子タスクの提案を承認する・エージェントの設定を読み書きするユースケース。
type Service struct {
	repo     Repository
	scopes   Scoper
	projects ProjectScoper
	tasks    TaskLocator
	subtasks SubtaskCreator
	comments AgentPoster
	tx       app.TxRunner
	events   app.Publisher
	now      func() time.Time

	agents       AgentFinder
	reviewerApps ReviewerApps
	locks        WorkspaceLocker
}

func NewService(d ServiceDeps) *Service {
	return &Service{
		repo: d.Repo, scopes: d.Scopes, projects: d.Projects, tasks: d.Tasks, subtasks: d.Subtasks, comments: d.Comments,
		tx: d.Tx, events: d.Events, now: d.Now, agents: d.Agents, reviewerApps: d.ReviewerApps, locks: d.Locks,
	}
}

// List はタスク t の run を新しい順に返す。見られないプロジェクトのタスクは ErrNotFound。
func (s *Service) List(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID) ([]RunRecord, error) {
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
	return s.repo.ListForTask(ctx, ps, t)
}

// Cancel は run を canceled_by_user で中止にする。run のタスクを書ける人だけができる。run が別のワークスペースの
// もの・タスクが無い・見られないプロジェクトのタスクは ErrNotFound、終わっていれば ErrConflict。ロック順は、
// ワークスペース(FOR SHARE)→ タスク(FOR SHARE)→ run(FOR UPDATE)。
func (s *Service) Cancel(ctx context.Context, actor user.ID, ws workspace.ID, id agentrun.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		r, err := s.repo.FindInScope(ctx, scope, id)
		if err != nil {
			return err
		}
		pid, err := s.tasks.Locate(ctx, scope, r.TaskID)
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
		if _, err := s.tasks.FindShared(ctx, ps, r.TaskID); err != nil {
			return err
		}
		if r, err = s.repo.FindForUpdate(ctx, id); err != nil {
			return err
		}
		if r, err = r.End(agentrun.ReasonCanceledByUser, s.now()); err != nil {
			return err
		}
		if err := s.repo.Save(ctx, r); err != nil {
			return err
		}
		s.events.Publish(ctx, app.AgentRunChanged{WorkspaceID: r.WorkspaceID, ProjectID: pid, TaskID: r.TaskID, RunID: r.ID})
		return nil
	})
}

// SettingsView はワークスペースのエージェントの設定と今月(UTC の暦月)の使用量(重み付き)と、変えられるか(admin か)。
type SettingsView struct {
	Settings     agentrun.Settings
	MonthlyUsage int64
	CanManage    bool
}

// Settings はワークスペースのエージェントの設定と今月の使用量を返す。メンバーなら誰でも読める。
func (s *Service) Settings(ctx context.Context, actor user.ID, ws workspace.ID) (SettingsView, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return SettingsView{}, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return SettingsView{}, err
	}
	return s.view(ctx, scope)
}

// UsageView は 1 か月のトークンの使用量の集計。Budget は今の設定の月の予算で、過去の月の当時の予算ではない(Current のときだけ比べられる)。
type UsageView struct {
	Month   time.Time
	Current bool
	Budget  agentrun.MonthlyTokenBudget
	Report  agentrun.UsageReport
}

// Usage は月 month(agentrun.UsageMonth。ゼロ値は今月)のトークンの使用量を集計して返す。メンバーなら誰でも読めるが、
// 見られないプロジェクトのタスクは名前を出さない(agentrun.UsageReport の OtherTasks に入る)。
func (s *Service) Usage(ctx context.Context, actor user.ID, ws workspace.ID, month time.Time) (UsageView, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return UsageView{}, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return UsageView{}, err
	}
	current := agentrun.UsageMonth(s.now())
	if month.IsZero() {
		month = current
	}
	set, err := s.repo.Settings(ctx, ws)
	if err != nil {
		return UsageView{}, err
	}
	entries, err := s.repo.UsageEntries(ctx, scope, month)
	if err != nil {
		return UsageView{}, err
	}
	return UsageView{Month: month, Current: month.Equal(current), Budget: set.MonthlyTokenBudget, Report: agentrun.NewUsageReport(entries)}, nil
}

// UpdateSettings はエージェントの設定(run ごとのトークンの上限・同時実行数・月の予算)を変える(admin のみ)。
func (s *Service) UpdateSettings(ctx context.Context, actor user.ID, ws workspace.ID, set agentrun.Settings) (SettingsView, error) {
	var v SettingsView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		if err := s.repo.SaveSettings(ctx, scope, set); err != nil {
			return err
		}
		v, err = s.view(ctx, scope)
		return err
	})
	if err != nil {
		return SettingsView{}, err
	}
	return v, nil
}

// view は scope のワークスペースの設定と今月の使用量を読む。
func (s *Service) view(ctx context.Context, scope access.WorkspaceScope) (SettingsView, error) {
	ws := workspace.ID(scope.WorkspaceID())
	set, err := s.repo.Settings(ctx, ws)
	if err != nil {
		return SettingsView{}, err
	}
	used, err := s.repo.MonthlyUsage(ctx, ws, agentrun.UsageMonth(s.now()))
	if err != nil {
		return SettingsView{}, err
	}
	return SettingsView{Settings: set, MonthlyUsage: used, CanManage: scope.Role().Can(access.PermWorkspaceConfigure)}, nil
}
