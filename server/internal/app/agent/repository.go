package appagent

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repository はエージェントの永続化(infra/db の AgentRepository が満たす)。不在は domain.ErrNotFound、名前の重複は
// domain.ErrConflict を返す。
//
// 読み取りのスコープの例外: どのメソッドも access.WorkspaceScope ではなく生のワークスペース ID を受け、その
// ワークスペースの行だけを対象にする。Create・Update・Delete・Find・List は、Service がそのワークスペースの Scope を
// 作って権限を確かめた後(更新系は同じトランザクションの中)だけ呼ぶ。Find は appagentrun.Dispatcher(AgentFinder)も、
// メンションを書いた人の ProjectScope のワークスペースで呼ぶ。
type Repository interface {
	// Create は agents の行と、役割 member の workspace_members の行を足す。トランザクションの中で呼ぶ。
	Create(ctx context.Context, a agent.Agent) error
	// Update は表示名・モデル・指示文を上書きする。
	Update(ctx context.Context, a agent.Agent) error
	// Delete は agents の行とメンバーの行を消す。トランザクションの中で呼ぶ。
	Delete(ctx context.Context, ws workspace.ID, id agent.ID) error
	Find(ctx context.Context, ws workspace.ID, id agent.ID) (agent.Agent, error)
	// List はワークスペースのエージェントを作成順に返す。無ければ空のスライス。
	List(ctx context.Context, ws workspace.ID) ([]agent.Agent, error)
}

// RunCanceler はエージェントの実行中の run を中止にし、レビュー役なら外す(infra/db の AgentRunRepository が満たす)。
type RunCanceler interface {
	// CancelActiveForAgent はワークスペース ws のエージェント a の終わっていない(待機・実行中・CI 待ち)run を
	// agent_deleted で中止にし、中止にした run を返す。トランザクションの中で呼ぶ。
	CancelActiveForAgent(ctx context.Context, ws workspace.ID, a agent.ID, now time.Time) ([]agentrun.Run, error)
	// ClearReviewer はワークスペース ws のレビュー役が a のときだけ「なし」にする。トランザクションの中で呼ぶ。
	ClearReviewer(ctx context.Context, ws workspace.ID, a agent.ID) error
}

// TaskLocator はタスクの今の所属プロジェクトを引く(infra/db の TaskRepository が満たす)。
//
// 読み取りのスコープの例外: 可視性で絞らず、生のワークスペース ID とタスクの ID で引く。エージェントを消して run を
// 中止にしたときの合図の宛先を決めるためだけに使う(配信先は合図を受けた側が、そのプロジェクトを読める人に絞る)。
type TaskLocator interface {
	// CurrentProject はワークスペース ws のタスク id の今の所属プロジェクトを返す。タスクが無ければ ErrNotFound。
	CurrentProject(ctx context.Context, ws workspace.ID, id task.ID) (project.ID, error)
}

// WorkspaceLocker はワークスペースの行を FOR UPDATE で押さえる(infra/db の WorkspaceRepository が満たす)。
// エージェントの削除は、メンバーを外す操作と同じくワークスペースの行を FOR UPDATE で押さえてからフックを呼ぶ。
type WorkspaceLocker interface {
	// FindForUpdate はトランザクションの中でワークスペースの行を FOR UPDATE で読む。
	FindForUpdate(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
}

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
}
