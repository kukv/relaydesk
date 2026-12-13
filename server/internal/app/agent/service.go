// Package appagent はワークスペースのエージェントを作る・変える・消すユースケース。API キーは封をして保存し、
// 利用者には返さない。
package appagent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Deps は Service が使うもの。Sealer は暗号化の鍵が無ければ nil で、そのとき一覧は Enabled: false、それ以外の操作は
// ErrNotFound になる。Hooks はエージェントを消したときに、メンバーを外したときと同じトランザクションの中で呼ぶ。
// Workspaces は削除でワークスペースの行を押さえるのに使う。Runs はエージェントを消したときに、同じトランザクションの
// 中で実行中の run を中止にする(nil なら中止にしない)。中止にした run ごとに Events で合図を出す(nil なら出さない)。
// 合図はタスクの今のプロジェクトへ出し、Tasks で消した人のスコープから引く(nil か引けなければ run を立てたときの
// プロジェクトへ出す)。
type Deps struct {
	Agents     Repository
	Workspaces WorkspaceLocker
	Scoper     Scoper
	Sealer     Sealer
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
	sealer     Sealer
	tx         app.TxRunner
	hooks      []appworkspace.MemberRemovedHook
	runs       RunCanceler
	tasks      TaskLocator
	events     app.Publisher
	now        func() time.Time
}

func NewService(d Deps) *Service {
	return &Service{
		agents: d.Agents, workspaces: d.Workspaces, scopes: d.Scoper, sealer: d.Sealer, tx: d.Tx, hooks: slices.Clone(d.Hooks),
		runs: d.Runs, tasks: d.Tasks, events: d.Events, now: d.Now,
	}
}

// ListView はワークスペースのエージェントの一覧。キーは含まない。
type ListView struct {
	Enabled, CanManage bool
	Agents             []agent.Agent
}

// CreateInput はエージェントを作る入力。Model が空なら既定のモデルにする。
type CreateInput struct {
	Name, DisplayName, Model, Instructions, APIKey string
}

// UpdateInput はエージェントを変える入力。nil の項目は変えない。
type UpdateInput struct {
	DisplayName, Model, Instructions, APIKey *string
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
	if s.sealer == nil {
		return ListView{Agents: []agent.Agent{}}, nil
	}
	agents, err := s.agents.List(ctx, ws)
	if err != nil {
		return ListView{}, err
	}
	return ListView{Enabled: true, CanManage: scope.Role().Can(access.PermWorkspaceConfigure), Agents: agents}, nil
}

// Create はエージェントを作り、役割 member でワークスペースのメンバーにする。キーはエージェントの ID を AAD にして封じる。
func (s *Service) Create(ctx context.Context, actor user.ID, ws workspace.ID, in CreateInput) (agent.Agent, error) {
	if err := s.requireEnabled(); err != nil {
		return agent.Agent{}, err
	}
	a, key, err := newAgent(ws, in)
	if err != nil {
		return agent.Agent{}, err
	}
	sealed, err := s.seal(a.ID, key)
	if err != nil {
		return agent.Agent{}, err
	}
	var created agent.Agent
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireManage(ctx, actor, ws); err != nil {
			return err
		}
		if err := s.agents.Create(ctx, a, sealed); err != nil {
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

func newAgent(ws workspace.ID, in CreateInput) (agent.Agent, string, error) {
	name, err := agent.NewName(in.Name)
	if err != nil {
		return agent.Agent{}, "", err
	}
	display, err := user.NewDisplayName(in.DisplayName)
	if err != nil {
		return agent.Agent{}, "", err
	}
	model := agent.DefaultModel
	if in.Model != "" {
		if model, err = agent.ParseModel(in.Model); err != nil {
			return agent.Agent{}, "", err
		}
	}
	instructions, err := agent.NewInstructions(in.Instructions)
	if err != nil {
		return agent.Agent{}, "", err
	}
	key, err := agent.NewAPIKey(in.APIKey)
	if err != nil {
		return agent.Agent{}, "", err
	}
	return agent.Agent{
		ID: agent.NewID(), WorkspaceID: ws, Name: name, DisplayName: display, Model: model, Instructions: instructions, KeyConfigured: true,
	}, key, nil
}

// Update はエージェントの表示名・モデル・指示文・キーのうち、渡したものを変える。名前は変えない。
func (s *Service) Update(ctx context.Context, actor user.ID, ws workspace.ID, id agent.ID, in UpdateInput) (agent.Agent, error) {
	if err := s.requireEnabled(); err != nil {
		return agent.Agent{}, err
	}
	var sealed []byte
	if in.APIKey != nil {
		key, err := agent.NewAPIKey(*in.APIKey)
		if err != nil {
			return agent.Agent{}, err
		}
		if sealed, err = s.seal(id, key); err != nil {
			return agent.Agent{}, err
		}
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
		if err := s.agents.Update(ctx, a, sealed); err != nil {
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
		return s.cancelRuns(ctx, scope, ws, id)
	})
}

// cancelRuns はエージェント id の実行中の run を中止にし、run ごとに AgentRunChanged を出す。トランザクションの中で呼ぶ。
// 合図はタスクの今のプロジェクトへ出す(タスクが移されていても届くよう)。消した人のスコープ scope で今のプロジェクトを
// 引き、見られなければ(ErrNotFound)run を立てたときのプロジェクトへ出す。
func (s *Service) cancelRuns(ctx context.Context, scope access.WorkspaceScope, ws workspace.ID, id agent.ID) error {
	if s.runs == nil {
		return nil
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
			cur, err := s.tasks.Locate(ctx, scope, r.TaskID)
			switch {
			case err == nil:
				pid = cur
			case !errors.Is(err, domain.ErrNotFound):
				return err
			}
		}
		s.events.Publish(ctx, app.AgentRunChanged{WorkspaceID: r.WorkspaceID, ProjectID: pid, TaskID: r.TaskID, RunID: r.ID})
	}
	return nil
}

// APIKey はエージェントの API キーを開いて返す。権限を見ない内部用(worker が使う)で、HTTP には出さない。
// エラーの文にキーを入れない。エージェントが無効・無い・キーの封を開けないときは ErrNotFound(開けないキーは使える
// キーが無いのと同じに扱う)。DB の失敗はそのまま返す。
func (s *Service) APIKey(ctx context.Context, ws workspace.ID, id agent.ID) (string, error) {
	if err := s.requireEnabled(); err != nil {
		return "", err
	}
	sealed, err := s.agents.SealedKey(ctx, ws, id)
	if err != nil {
		return "", err
	}
	aad := uuid.UUID(id)
	plain, err := s.sealer.Open(sealed, aad[:])
	if err != nil {
		return "", fmt.Errorf("%w: open agent %s api key: %w", domain.ErrNotFound, id, err)
	}
	return string(plain), nil
}

func (s *Service) requireEnabled() error {
	if s.sealer == nil {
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

// seal はキーをエージェントの ID を AAD にして封じる。エラーの文にキーを入れない。
func (s *Service) seal(id agent.ID, key string) ([]byte, error) {
	aad := uuid.UUID(id)
	sealed, err := s.sealer.Seal([]byte(key), aad[:])
	if err != nil {
		return nil, fmt.Errorf("seal agent api key: %w", err)
	}
	return sealed, nil
}
