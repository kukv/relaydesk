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
// domain.ErrConflict を返す。封をした API キーだけを扱い、平文は持たない。
//
// 読み取りのスコープの例外: どのメソッドも access.WorkspaceScope ではなく生のワークスペース ID を受け、その
// ワークスペースの行だけを対象にする。Create・Update・Delete・Find・List は、Service がそのワークスペースの Scope を
// 作って権限を確かめた後(更新系は同じトランザクションの中)だけ呼ぶ。Find は appagentrun.Dispatcher(AgentFinder)も、
// メンションを書いた人の ProjectScope のワークスペースで呼ぶ。SealedKey は worker が主体を持たずに
// キーを読むため(Service.APIKey)で、スコープを作れない。
type Repository interface {
	// Create は agents の行と、役割 member の workspace_members の行を足す。トランザクションの中で呼ぶ。
	Create(ctx context.Context, a agent.Agent, sealedKey []byte) error
	// Update は表示名・モデル・指示文を上書きする。sealedKey が nil ならキーを変えない。
	Update(ctx context.Context, a agent.Agent, sealedKey []byte) error
	// Delete は agents の行とメンバーの行を消す。トランザクションの中で呼ぶ。
	Delete(ctx context.Context, ws workspace.ID, id agent.ID) error
	Find(ctx context.Context, ws workspace.ID, id agent.ID) (agent.Agent, error)
	// List はワークスペースのエージェントを作成順に返す。無ければ空のスライス。
	List(ctx context.Context, ws workspace.ID) ([]agent.Agent, error)
	// SealedKey は封をした API キーを返す。
	SealedKey(ctx context.Context, ws workspace.ID, id agent.ID) ([]byte, error)
}

// RunCanceler はエージェントの実行中の run を中止にする(infra/db の AgentRunRepository が満たす)。
type RunCanceler interface {
	// CancelActiveForAgent はワークスペース ws のエージェント a の実行中(待機・実行中)の run を agent_deleted で
	// 中止にし、中止にした run を返す。トランザクションの中で呼ぶ。
	CancelActiveForAgent(ctx context.Context, ws workspace.ID, a agent.ID, now time.Time) ([]agentrun.Run, error)
}

// TaskLocator はタスクの今の所属プロジェクトを引く(infra/db の TaskRepository が満たす)。
type TaskLocator interface {
	// Locate はタスクの所属プロジェクトを返す。scope で見られるプロジェクトのタスクでなければ ErrNotFound。
	Locate(ctx context.Context, scope access.WorkspaceScope, id task.ID) (project.ID, error)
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

// Sealer は秘密を封じる・開ける(infra/secretbox の Box が満たす)。aad は開けるときにも同じ値が要る。
type Sealer interface {
	Seal(plain, aad []byte) ([]byte, error)
	Open(sealed, aad []byte) ([]byte, error)
}
