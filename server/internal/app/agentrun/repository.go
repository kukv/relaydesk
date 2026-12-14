// Package appagentrun はエージェントの実行(run)のユースケース。
package appagentrun

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// StepRecord はタイムラインに出すツールの結果 1 件。At は結果を保存した時刻。
type StepRecord struct {
	agentrun.ToolResult
	At time.Time
}

// RunRecord はタイムラインに出す run の記録。Steps はツールの結果の要約だけで、Content は空。
type RunRecord struct {
	Run       agentrun.Run
	CreatedAt time.Time
	Steps     []StepRecord
}

// Repository は run の永続化(infra/db の AgentRunRepository が満たす)。不在は domain.ErrNotFound、一意の重複は
// domain.ErrConflict を返す。
//
// 読み取りのスコープの例外: ListForTask・SaveSettings 以外のメソッドは、スコープではなく生の
// run の ID(やワークスペース ID)を受ける。CreateOrAppend は Dispatcher が、メンションを書いた人の ProjectScope で
// タスク・コメントを書いたのと同じトランザクションの中だけで呼ぶ(run は書き込みの元のタスクのワークスペースを持つ)。
// FindForUpdate・Find・Save・Ready・Steps・AppendStep・ToolResults・SaveToolResult・PendingInputs・ConsumeInputs・
// Settings・MonthlyUsage・AddMonthlyUsage は worker の Executor が呼ぶ。worker は主体を持たずにスコープを作れないため。
// WaitingCI は worker の Executor.WatchCI が呼ぶ(同じ理由)。
// ほかに呼ぶのは次だけ。worker の Sweeper は Find を、作業場所の run が終わったかを見るのに呼ぶ。worker の Tools は
// FindForUpdate・Save を、clone_repository で run が扱うインストールを決めるのに呼び、FindForUpdate を、push_branch で
// run のインストールを確かめて ClaimPush の前に run の行を押さえるのに呼び、Find を、create_pull_request で run の
// インストールを確かめるのと、wait_for_ci で run の今のインストールを読むのに呼ぶ。Dispatcher は
// Settings を、メンションを書いた人の ProjectScope でタスク・コメントを書いたのと同じトランザクションの中で、そのタスクのワークスペースで呼ぶ。Service.Cancel は FindForUpdate・Save を、run のタスクの
// ProjectScope で PermTaskWrite を確かめ、タスクを FOR SHARE で押さえた後に呼ぶ。Service.Settings・UpdateSettings は
// Settings・MonthlyUsage を、メンバーのスコープで権限を確かめた後に、そのスコープのワークスペースで呼ぶ。
// FindInScope はワークスペースのスコープを受けるが、プロジェクトの可視性では絞らない。Service.Cancel だけが呼び、
// run のタスクの ProjectScope で見られるかを確かめ直す。
// ClaimPush・Branches・SaveBranch は worker の Executor と Tools だけが、run のタスクと run の ID で呼ぶ(worker は
// 主体を持たずにスコープを作れないため)。
// CancelActiveForAgent はエージェントを消す appagent.Service.Delete が、権限を確かめた同じトランザクションの中で
// 呼ぶフックだけが使う。どれも読んだ値(設定と今月の使用量を除く)を利用者に返さない。
type Repository interface {
	// CreateOrAppend は、同じタスク・同じエージェントの実行中(待機・実行中・CI 待ち)の run が無ければ r を足し、依頼を
	// seq 0 で足して (r.ID, true) を返す。あれば、その行を FOR UPDATE で押さえて依頼を次の seq で足し
	// (既存の ID, false) を返す。押さえた行が終わっていたら足し直し、3 回で決まらなければ ErrConflict。
	// トランザクションの中で呼ぶ。
	CreateOrAppend(ctx context.Context, r agentrun.Run, body string, author user.ID, src agentrun.Source) (agentrun.ID, bool, error)
	// FindForUpdate は run の行を FOR UPDATE で読む。トランザクションの中で呼ぶ。
	FindForUpdate(ctx context.Context, id agentrun.ID) (agentrun.Run, error)
	Find(ctx context.Context, id agentrun.ID) (agentrun.Run, error)
	// Save は状態・終わりの理由・使用量・始めた時刻・終えた時刻・インストール・サンドボックスの消えた回数・CI の待ち先・
	// CI の失敗の回数を上書きする。
	Save(ctx context.Context, r agentrun.Run) error
	// Ready は待機・実行中の run を limit 件まで返す。ワークスペースごとに実行中を先、次に作成順で順位を付け、そのワーク
	// スペースの同時実行数の内のものだけを、実行中を先 → 順位 → 作成順で返す(ワークスペースの間で公平に拾う)。CI 待ちの
	// run は返さず、同時実行数にも数えない。
	Ready(ctx context.Context, limit int) ([]agentrun.ID, error)
	// WaitingCI は CI 待ちの run を、待ち始めた順(CIWait.Since。同じなら ID 順)に返す。無ければ空のスライス。
	WaitingCI(ctx context.Context) ([]agentrun.Run, error)
	// Steps は run の手を seq 順に返す。要約の入った compaction の手(Step.Compacted)があれば、最後のその手から後だけを
	// 返す(プロバイダはそれより前の手を使わないので、読まず送らない)。
	Steps(ctx context.Context, id agentrun.ID) ([]agentrun.Step, error)
	// AppendStep は手を足す。同じ seq があれば ErrConflict(トランザクションは中断しない)。
	AppendStep(ctx context.Context, s agentrun.Step) error
	// ToolResults は手 stepSeq のツールの結果を返す。
	ToolResults(ctx context.Context, id agentrun.ID, stepSeq int) ([]agentrun.ToolResult, error)
	// SaveToolResult はツールの結果を足す。同じ (run, 手, tool_use_id) があれば ErrConflict(トランザクションは中断しない)。
	SaveToolResult(ctx context.Context, x agentrun.ToolResult) error
	// PendingInputs はまだ手に入れていない依頼を seq 順に返す。
	PendingInputs(ctx context.Context, id agentrun.ID) ([]agentrun.Input, error)
	// ConsumeInputs は seq が upTo 以下のまだ入れていない依頼を、手 stepSeq に入れたものとして記録する。
	ConsumeInputs(ctx context.Context, id agentrun.ID, upTo int, stepSeq int) error
	// CancelActiveForAgent はワークスペース ws のエージェント a の実行中の run を agent_deleted で中止にし、中止にした
	// run を返す。トランザクションの中で呼ぶ。1 つのエージェントの run を run の ID 昇順に FOR UPDATE で押さえる
	// (呼び出し元がワークスペースの行を FOR UPDATE で押さえて直列にする)。
	CancelActiveForAgent(ctx context.Context, ws workspace.ID, a agent.ID, now time.Time) ([]agentrun.Run, error)
	// ListForTask は ps のワークスペースのタスク t の run を新しい順に返す。無ければ空のスライス。
	ListForTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]RunRecord, error)
	// FindInScope は scope のワークスペースの run を読む。プロジェクトの可視性では絞らないので、呼び出し元(Service.Cancel)
	// が run のタスクの ProjectScope で見られるかを確かめ直す。
	FindInScope(ctx context.Context, scope access.WorkspaceScope, id agentrun.ID) (agentrun.Run, error)
	// Settings はワークスペースのエージェントの設定を返す。設定が無ければ既定の値。
	Settings(ctx context.Context, ws workspace.ID) (agentrun.Settings, error)
	// SaveSettings は scope のワークスペースのエージェントの設定を保存する。
	SaveSettings(ctx context.Context, scope access.WorkspaceScope, s agentrun.Settings) error
	// MonthlyUsage はワークスペースの月 month(agentrun.UsageMonth)のトークンの使用量(重み付き)を返す。無ければ 0。
	MonthlyUsage(ctx context.Context, ws workspace.ID, month time.Time) (int64, error)
	// AddMonthlyUsage はワークスペースの月 month(agentrun.UsageMonth)の使用量に u の重み付きの値を足す。
	AddMonthlyUsage(ctx context.Context, ws workspace.ID, month time.Time, u agentrun.Usage) error
	// ClaimPush はタスク taskID で push する権利を run id に取る(タスクで push する run は 1 つ)。権利が無ければ取り、
	// 同じ run が持っていれば何もしない。別の run が持っていれば、その run が終わっていれば奪い、終わっていなければ
	// ErrConflict(トランザクションは中断しない)。トランザクションの中で、run の行を押さえた後に呼ぶ。押さえるのは権利の
	// 行だけで、タスクと別の run の行は押さえない。
	ClaimPush(ctx context.Context, taskID task.ID, id agentrun.ID) error
	// Branches は run が push したブランチをリポジトリの ID 順に返す。無ければ空のスライス。
	Branches(ctx context.Context, id agentrun.ID) ([]agentrun.Branch, error)
	// SaveBranch は run とリポジトリのブランチを足すか上書きする。
	SaveBranch(ctx context.Context, b agentrun.Branch) error
}
