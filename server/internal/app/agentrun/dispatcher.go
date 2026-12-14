package appagentrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// AgentFinder はワークスペースのエージェントを読む(infra/db の AgentRepository が満たす)。無ければ domain.ErrNotFound。
//
// 読み取りのスコープの例外: 生のワークスペース ID を受ける。Dispatcher が、メンションを書いた人の ProjectScope の
// ワークスペース(タスクのワークスペース)のエージェントだけを引くのに使う。別のワークスペースのエージェントの ID は
// 無いものとして扱う。worker の Executor も、run のワークスペースの run のエージェント(指示文に入れる名前と役割)を
// 読むのに使う(worker は主体を持たずにスコープを作れない)。読んだ値を利用者に返さない。
type AgentFinder interface {
	Find(ctx context.Context, ws workspace.ID, id agent.ID) (agent.Agent, error)
}

// ProjectReader はプロジェクトを読む(appproject.Repository が満たす)。
type ProjectReader interface {
	Find(ctx context.Context, scope access.WorkspaceScope, id project.ID) (project.Project, error)
}

// DispatcherDeps は Dispatcher が使うもの。
type DispatcherDeps struct {
	Repo     Repository
	Agents   AgentFinder
	Projects ProjectReader
	Events   app.Publisher
}

// Dispatcher はタスクの本文・コメントのエージェントのメンションから run を立てる(実行中の run があれば依頼を足す)。
// apptask・appcomment が、書き込みと同じトランザクションの中で呼ぶ。
type Dispatcher struct {
	repo     Repository
	agents   AgentFinder
	projects ProjectReader
	events   app.Publisher
}

func NewDispatcher(d DispatcherDeps) *Dispatcher {
	return &Dispatcher{repo: d.Repo, agents: d.Agents, projects: d.Projects, events: d.Events}
}

// Mentioned は人 by がタスク t の本文・コメント(出どころ src、本文 body)で書いたメンション ms のうち、エージェントの
// メンションごとに、run を立てるか実行中の run に依頼を足す。人でない行為者(ルール・エージェント・GitHub)なら
// 何もしない。エージェントが無い(別のワークスペースのものを含む)・エージェントがプロジェクトを見られないなら、
// そのメンションは飛ばす。呼び出し元が ps で PermTaskWrite を確かめた後、同じトランザクションの中で呼ぶ。
// overrides はエージェントごとのこの依頼だけの指定で、新しく立てる run にだけ使う(メンションの無いエージェントの
// 指定は使わない)。nil なら指定なし。実行中の run があるエージェントに指定があれば、run の値は変えられないので
// 黙って依頼を足さずに ErrConflict を返す(呼び出し元のトランザクションが巻き戻り、コメントも作らない)。
//
// ロック順: run の行はタスク・コメントの後に押さえる。複数のエージェントは ID の昇順に CreateOrAppend を呼ぶ。
// 別の順でメンションした 2 つの書き込みが、互いの run の行(同じタスク・エージェントの実行中の run の一意)を
// 逆の順に待ってデッドロックしないため。
func (d *Dispatcher) Mentioned(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, ms []mention.Mention, src agentrun.Source, body string, overrides map[agent.ID]agentrun.Override) error {
	if !by.Kind.IsUser() {
		return nil
	}
	ids := agentIDs(ms)
	if len(ids) == 0 {
		return nil
	}
	p, err := d.projects.Find(ctx, ps.Workspace(), t.ProjectID)
	if err != nil {
		return err
	}
	settings, err := d.repo.Settings(ctx, t.WorkspaceID)
	if err != nil {
		return err
	}
	requester := user.ID(by.Principal.ID)
	for _, id := range ids {
		a, err := d.agents.Find(ctx, t.WorkspaceID, id)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if !p.VisibleTo(a.Principal(), nil) {
			continue
		}
		o := overrides[a.ID]
		runID, created, err := d.repo.CreateOrAppend(ctx, agentrun.New(t, a, requester, settings.RunTokenLimit, o), body, requester, src)
		if err != nil {
			return err
		}
		if !created && o.Given() {
			return fmt.Errorf("%w: エージェント %s には実行中の run があるので、この依頼だけのモデル・effort・モードは指定できません",
				domain.ErrConflict, a.Name)
		}
		d.events.Publish(ctx, app.AgentRunChanged{WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID, TaskID: t.ID, RunID: runID})
	}
	return nil
}

// agentIDs はメンションのうちエージェントの ID を、重複を除いて ID のバイト順の昇順に返す。
func agentIDs(ms []mention.Mention) []agent.ID {
	var ids []agent.ID
	for _, m := range ms {
		if m.Kind.IsAgent() && !slices.Contains(ids, agent.ID(m.ID)) {
			ids = append(ids, agent.ID(m.ID))
		}
	}
	slices.SortFunc(ids, func(a, b agent.ID) int {
		x, y := uuid.UUID(a), uuid.UUID(b)
		return bytes.Compare(x[:], y[:])
	})
	return ids
}
