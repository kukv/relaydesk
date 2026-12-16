// Package appagent はワークスペースのエージェントを作る・変える・消すユースケース。
package appagent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Deps は Service が使うもの。Enabled はサーバで Anthropic の WIF が設定されているか(config.AnthropicConfig.Enabled)で、
// false なら一覧は Enabled: false、それ以外の操作は ErrNotFound になる。Hooks はエージェントを消したときに、メンバーを
// 外したときと同じトランザクションの中で呼ぶ。Workspaces は削除でワークスペースの行を押さえるのに使う。Runs は
// エージェントを消したときに、同じトランザクションの中で実行中の run を中止にする(nil なら中止にしない)。中止にした run ごとに Events で合図を出す(nil なら出さない)。
// 合図はタスクの今のプロジェクトへ出し、Tasks で可視性で絞らずに引く(タスクが無ければ出さない。nil なら run を
// 立てたときのプロジェクトへ出す)。
type Deps struct {
	Agents     Repository
	Workspaces WorkspaceLocker
	Scoper     Scoper
	Enabled    bool
	Tx         app.TxRunner
	Hooks      []appworkspace.MemberRemovedHook
	Runs       RunCanceler
	Tasks      TaskLocator
	Events     app.Publisher
	Now        func() time.Time
}

type Service struct {
	agents     Repository
	workspaces WorkspaceLocker
	scopes     Scoper
	enabled    bool
	tx         app.TxRunner
	hooks      []appworkspace.MemberRemovedHook
	runs       RunCanceler
	tasks      TaskLocator
	events     app.Publisher
	now        func() time.Time
}

func NewService(d Deps) *Service {
	return &Service{
		agents: d.Agents, workspaces: d.Workspaces, scopes: d.Scoper, enabled: d.Enabled, tx: d.Tx, hooks: slices.Clone(d.Hooks),
		runs: d.Runs, tasks: d.Tasks, events: d.Events, now: d.Now,
	}
}

// ListView はワークスペースのエージェントの一覧。
type ListView struct {
	Enabled, CanManage bool
	Agents             []agent.Agent
}

// CreateInput はエージェントを作る入力。Model・Effort が空なら既定のモデル・effort にする。
type CreateInput struct {
	Name, DisplayName, Model, Effort, Instructions string
}

// UpdateInput はエージェントを変える入力。nil の項目は変えない。
type UpdateInput struct {
	DisplayName, Model, Effort, Instructions *string
}

// List はワークスペースのエージェントを返す(メンバーなら誰でも)。無効なら空の一覧を返す。
func (s *Service) List(ctx context.Context, actor user.ID, ws workspace.ID) (ListView, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return ListView{}, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return ListView{}, err
	}
	if !s.enabled {
		return ListView{Agents: []agent.Agent{}}, nil
	}
	agents, err := s.agents.List(ctx, ws)
	if err != nil {
		return ListView{}, err
	}
	return ListView{Enabled: true, CanManage: scope.Role().Can(access.PermWorkspaceConfigure), Agents: agents}, nil
}

// Create はエージェントを作り、役割 member でワークスペースのメンバーにする。
func (s *Service) Create(ctx context.Context, actor user.ID, ws workspace.ID, in CreateInput) (agent.Agent, error) {
	if err := s.requireEnabled(); err != nil {
		return agent.Agent{}, err
	}
	a, err := newAgent(ws, in)
	if err != nil {
		return agent.Agent{}, err
	}
	var created agent.Agent
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireManage(ctx, actor, ws); err != nil {
			return err
		}
		if err := s.agents.Create(ctx, a); err != nil {
			return err
		}
		created, err = s.agents.Find(ctx, ws, a.ID)
		return err
	})
	if err != nil {
		return agent.Agent{}, err
	}
	return created, nil
}

func newAgent(ws workspace.ID, in CreateInput) (agent.Agent, error) {
	name, err := agent.NewName(in.Name)
	if err != nil {
		return agent.Agent{}, err
	}
	display, err := user.NewDisplayName(in.DisplayName)
	if err != nil {
		return agent.Agent{}, err
	}
	model := agent.DefaultModel
	if in.Model != "" {
		if model, err = agent.ParseModel(in.Model); err != nil {
			return agent.Agent{}, err
		}
	}
	effort := agent.DefaultEffort
	if in.Effort != "" {
		if effort, err = agent.ParseEffort(in.Effort); err != nil {
			return agent.Agent{}, err
		}
	}
	instructions, err := agent.NewInstructions(in.Instructions)
	if err != nil {
		return agent.Agent{}, err
	}
	return agent.Agent{
		ID: agent.NewID(), WorkspaceID: ws, Name: name, DisplayName: display, Model: model, Effort: effort, Instructions: instructions,
	}, nil
}

// Update はエージェントの表示名・モデル・effort・指示文のうち、渡したものを変える。名前は変えない。
func (s *Service) Update(ctx context.Context, actor user.ID, ws workspace.ID, id agent.ID, in UpdateInput) (agent.Agent, error) {
	if err := s.requireEnabled(); err != nil {
		return agent.Agent{}, err
	}
	var updated agent.Agent
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireManage(ctx, actor, ws); err != nil {
			return err
		}
		a, err := s.agents.Find(ctx, ws, id)
		if err != nil {
			return err
		}
		if a, err = applyUpdate(a, in); err != nil {
			return err
		}
		if err := s.agents.Update(ctx, a); err != nil {
			return err
		}
		updated = a
		return nil
	})
	if err != nil {
		return agent.Agent{}, err
	}
	return updated, nil
}

func applyUpdate(a agent.Agent, in UpdateInput) (agent.Agent, error) {
	var err error
	if in.DisplayName != nil {
		if a.DisplayName, err = user.NewDisplayName(*in.DisplayName); err != nil {
			return agent.Agent{}, err
		}
	}
	if in.Model != nil {
		if a.Model, err = agent.ParseModel(*in.Model); err != nil {
			return agent.Agent{}, err
		}
	}
	if in.Effort != nil {
		if a.Effort, err = agent.ParseEffort(*in.Effort); err != nil {
			return agent.Agent{}, err
		}
	}
	if in.Instructions != nil {
		if a.Instructions, err = agent.NewInstructions(*in.Instructions); err != nil {
			return agent.Agent{}, err
		}
	}
	return a, nil
}

// Delete はエージェントを消し、ワークスペースのメンバーから外す。同じトランザクションでフックを呼び
// (最後の管理者の判定は人だけが対象なので通さない)、フックの後にエージェントの実行中の run を agent_deleted で
// 中止にする。ロック順はメンバーの削除と同じで、ワークスペースの行を FOR UPDATE で押さえてからフックを呼び、run の
// 行は最後に押さえる。プロジェクトを変える操作(FOR SHARE)と直列になり、参加者を読んだ後の保存が、消した
// エージェントの参加者の行を書き戻さない。
func (s *Service) Delete(ctx context.Context, actor user.ID, ws workspace.ID, id agent.ID) error {
	if err := s.requireEnabled(); err != nil {
		return err
	}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if _, err := s.workspaces.FindForUpdate(ctx, scope); err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		if err := s.agents.Delete(ctx, ws, id); err != nil {
			return err
		}
		who := agent.Agent{ID: id}.Principal()
		for _, h := range s.hooks {
			if err := h.MemberRemoved(ctx, ws, who); err != nil {
				return err
			}
		}
		return s.cancelRuns(ctx, ws, id)
	})
}

// cancelRuns はエージェント id がワークスペースのレビュー役なら「なし」に戻し、実行中の run を中止にし、run ごとに AgentRunChanged を出す。トランザクションの中で呼ぶ。
// 合図はタスクの今のプロジェクトへ出す(タスクが移されていても届くよう)。可視性で絞らずに今のプロジェクトを引き(配信先は
// 合図を受けた側が、そのプロジェクトを読める人に絞る)、タスクが無ければ(ErrNotFound)出さない。
func (s *Service) cancelRuns(ctx context.Context, ws workspace.ID, id agent.ID) error {
	if s.runs == nil {
		return nil
	}
	// 消したエージェントがワークスペースのレビュー役なら「なし」に戻す(合図を出さない構成でも戻す)。
	if err := s.runs.ClearReviewer(ctx, ws, id); err != nil {
		return err
	}
	canceled, err := s.runs.CancelActiveForAgent(ctx, ws, id, s.now())
	if err != nil {
		return err
	}
	if s.events == nil {
		return nil
	}
	for _, r := range canceled {
		pid := r.ProjectID
		if s.tasks != nil {
			cur, err := s.tasks.CurrentProject(ctx, r.WorkspaceID, r.TaskID)
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			pid = cur
		}
		s.events.Publish(ctx, app.AgentRunChanged{WorkspaceID: r.WorkspaceID, ProjectID: pid, TaskID: r.TaskID, RunID: r.ID})
	}
	return nil
}

func (s *Service) requireEnabled() error {
	if !s.enabled {
		return fmt.Errorf("%w: agents are not configured", domain.ErrNotFound)
	}
	return nil
}

// requireManage はスコープを作り、ワークスペースを設定する権限を確かめる。メンバーでなければ ErrNotFound。
func (s *Service) requireManage(ctx context.Context, actor user.ID, ws workspace.ID) error {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return err
	}
	return scope.Require(access.PermWorkspaceConfigure)
}
