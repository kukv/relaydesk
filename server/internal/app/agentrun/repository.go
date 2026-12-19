// Package appagentrun はエージェントの実行(run)のユースケース。
package appagentrun

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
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
	// Origin は run の最初の依頼の出どころから決めた、run の始まり。
	Origin agentrun.Origin
	// Reviewed は run がレビューを書いたこと。そのとき MustFix と Optional は、書いたレビューの指摘の数(PR をまたいだ合計)。
	Reviewed          bool
	MustFix, Optional int
	Steps             []StepRecord
	// Questions は run がタスクに書いた質問を、書いた順に並べたもの。無ければ空。
	Questions []agentrun.Question
}

// AgentPullRequest は run が出した PR の記録。
type AgentPullRequest struct {
	RunID        agentrun.ID
	AgentID      agent.ID
	RepositoryID int64
	FullName     string
	Number       int
}

// Repository は run の永続化(infra/db の AgentRunRepository が満たす)。不在は domain.ErrNotFound、一意の重複は
// domain.ErrConflict を返す。
//
// 読み取りのスコープの例外: ListForTask・UsageEntries・SaveSettings・FlowsForTask・FlowInScope・SaveReviewSettings 以外のメソッドは、スコープではなく生の
// run の ID(やワークスペース ID)を受ける。CreateOrAppend は Dispatcher が、メンションを書いた人の ProjectScope で
// タスク・コメントを書いたのと同じトランザクションの中だけで呼ぶ(run は書き込みの元のタスクのワークスペースを持つ)。
// FindForUpdate・Find・Save・Ready・Steps・AppendStep・ToolResults・SaveToolResult・PendingInputs・ConsumeInputs・
// Settings・MonthlyUsage・AddMonthlyUsage は agent の Executor が呼ぶ。agent は主体を持たずにスコープを作れないため。
// WaitingCI は agent の Executor.WatchCI が呼ぶ(同じ理由)。Executor は Find を、終わりのコメントの宛て先を決めるのに、
// 終える自動化の run の今の行(最後の CI 待ちの結果)と、レビューの流れを始めた run(自動化の run か)を読むのにも呼ぶ。
// ほかに呼ぶのは次だけ。agent の Sweeper は Find を、作業場所の run が終わったか確認待ちかを見るのに呼ぶ。agent の Tools は
// FindForUpdate・Save を、clone_repository で run が扱うインストールを決めるのと、push_branch がブランチの先頭を動かした後に
// run の最後の CI 待ちの結果を消す(Run.Pushed。SaveBranch と同じトランザクションで run の行を先に押さえる)のに呼び、
// FindForUpdate を、push_branch で run のインストールを確かめて ClaimPush の前に run の行を押さえるのに呼び、Find を、create_pull_request で run の
// インストールを確かめるのと、wait_for_ci で run の今のインストールを読むのに呼ぶ。Dispatcher は
// Settings を、メンションを書いた人の ProjectScope でタスク・コメントを書いたのと同じトランザクションの中で、そのタスクのワークスペースで呼ぶ
// (StartAutomation は、worker の自動修正の処理がサービスアカウントのスコープでタスクを用意したのと同じトランザクションの中で呼ぶ)。
// Dispatcher は同じトランザクションの中で、FindForUpdate を、質問の run と依頼を足した run を押さえて今の状態を読むのに、Save・
// SaveToolResult を、確認待ちの run を再開するのに呼び、Save は、消すタスクの確認待ちの run を中止にするのにも呼ぶ。
// Service.Cancel は FindForUpdate・Save を、run のタスクの
// ProjectScope で PermTaskWrite を確かめ、タスクを FOR SHARE で押さえた後に呼ぶ。Service.ApproveProposal も FindForUpdate・
// Save を、同じに確かめて子タスクを作った(タスクは FOR UPDATE で押さえた)後に呼ぶ。Service.Settings・UpdateSettings は
// Settings・MonthlyUsage を、メンバーのスコープで権限を確かめた後に、そのスコープのワークスペースで呼ぶ。
// Service.Usage も Settings を、同じに確かめた後に呼ぶ。
// FindInScope はワークスペースのスコープを受けるが、プロジェクトの可視性では絞らない。Service の Cancel と ApproveProposal だけが呼び、
// run のタスクの ProjectScope で見られるかを確かめ直す。
// ClaimPush・Branches・SaveBranch は agent の Executor と Tools だけが、run のタスクと run の ID で呼ぶ(agent は
// 主体を持たずにスコープを作れないため)。
// SaveQuestion・ReleasePush は、agent の Executor だけが、質問をコメントに書いて run を確認待ちにするトランザクションの中で
// 呼ぶ。AppendInput は Dispatcher.Commented だけが、appcomment.Service.Create が権限を確かめてコメントを書いたのと同じ
// トランザクションの中で呼ぶ。QuestionByComment は Dispatcher が、人の ProjectScope で権限を確かめてタスク・コメントを
// 書いたのと同じトランザクションの中で、返信先の質問(Commented)と、再開する run が待っている質問(Commented・Mentioned。run の
// ワークスペースと待ち先のコメントで引く)を読むのに呼び、ほかに Service.ApproveProposal だけが、承認する人の権限(タスクの編集)を
// 確かめた後に、承認する提案を読むのに呼ぶ。LockWaitingReply は Dispatcher.TaskDeleted だけが、apptask.Service.Delete が権限を
// 確かめてタスクを FOR UPDATE で押さえた同じトランザクションの中で呼ぶ。
// ApproveQuestion は、Service.ApproveProposal だけが、承認する人の権限(タスクの編集)を確かめて子タスクを作った
// 同じトランザクションの中で呼ぶ。
// CancelActiveForAgent はエージェントを消す appagent.Service.Delete が、権限を確かめた同じトランザクションの中で
// 呼ぶフックだけが使う。どれも読んだ値(設定と今月の使用量を除く)を利用者に返さない。
//
// 自動のレビューの流れ(ReviewFlow)と、run が出した PR・書いたレビューを扱うメソッドも、生の ID を受ける。呼ぶのは次だけ。
// agent の Tools は SaveRunReview・RunReviews・FindFlow を submit_review で、SavePullRequest を create_pull_request で、run の ID で
// 呼ぶ(FindFlow は押さえずに読み、submit_review が run の流れを読むのに使う)。
// agent の Executor は CreateFlow・ActiveFlowsForTask・PullRequestsByRun・FlowForUpdate・SaveFlow・RunReviews を、流れを
// 始める・進める・終えるトランザクションの中で呼び(Branches も、修正の run が push したかと、実装の run が直した既存の PR を
// 見るのに呼ぶ。自動化の run を終える文を決めるときにも、同じ読み取りで流れに回るかを確かめる)、トランザクションの外では、
// PullRequestsByTask・CutBranches・PushedPullRequestBranches(と、PR を出した・直した run を読む Find)を、人の頼んだレビューで
// 見る PR を決めるのに、
// FindFlow・RunReviews・Branches・Settings を、流れの中の run の終わりのコメントの文を決めるのに呼ぶ。流れの見回り(Executor.WatchFlows)では、
// トランザクションの外で ActiveFlows を、終わっていない流れを読むのに、ReviewsByFlow を、次の run の依頼の文に前のレビューを入れるのに、
// Find を、流れの今の run が終わったかと、最後に動いた run のエージェントと、流れを始めた run(自動化の run か)を見るのに、
// Settings を、レビュー役と上限を読むのに、
// HasActiveRun を、次のエージェントが塞がっているかを見るのに(押さえずに読むので、立てられるかは CreateRun が決める)呼び、
// トランザクションの中で FlowForUpdate・SaveFlow・CreateRun を呼ぶ(CreateRun は次の run を立てるときだけ)。CreateRun は
// Dispatcher.StartAutomation も、worker の自動修正の処理がサービスアカウントのスコープでタスクを用意した同じトランザクションの
// 中で、自動化の run を立てるのに呼ぶ。
// どれも agent が主体を持たずにスコープを作れないため。ClearReviewer は、エージェントを消す appagent.Service.Delete が
// 権限を確かめた同じトランザクションの中で動かすフックだけが呼ぶ。HTTP の Service は FlowsForTask を run のタスクの
// ProjectScope で、FlowInScope をメンバーの WorkspaceScope で、SaveReviewSettings をメンバーの WorkspaceScope で権限を確かめた後に
// 呼ぶ(スコープを受けるので、別のワークスペースの流れは ErrNotFound)。Service.CancelReviewFlow は、FlowInScope で流れを見つけ、
// 流れのタスクの ProjectScope で PermTaskWrite を確かめ、タスクを FOR SHARE で押さえた後に、FlowForUpdate・SaveFlow を呼ぶ。
// Service.ReviewSettings・UpdateReviewSettings は Settings を、メンバーのスコープで権限を確かめた後に、そのワークスペースで呼ぶ。
type Repository interface {
	// CreateOrAppend は、同じタスク・同じエージェントの実行中(待機・実行中・CI 待ち・確認待ち)の run が無ければ r を足し、依頼を
	// seq 0 で足して (r.ID, true) を返す。あれば、その行を FOR UPDATE で押さえて依頼を次の seq で足し
	// (既存の ID, false) を返す。押さえた行が終わっていたら足し直し、3 回で決まらなければ ErrConflict。
	// トランザクションの中で呼ぶ。
	CreateOrAppend(ctx context.Context, r agentrun.Run, body string, author user.ID, src agentrun.Source) (agentrun.ID, bool, error)
	// FindForUpdate は run の行を FOR UPDATE で読む。トランザクションの中で呼ぶ。
	FindForUpdate(ctx context.Context, id agentrun.ID) (agentrun.Run, error)
	Find(ctx context.Context, id agentrun.ID) (agentrun.Run, error)
	// Save は状態・終わりの理由・使用量・始めた時刻・終えた時刻・インストール・サンドボックスの消えた回数・CI の待ち先・
	// CI の失敗の回数・確認待ちの待ち先・返事を待った時間・レビューの流れ(Run.Flow。ゼロ値は流れの外)を上書きする。
	Save(ctx context.Context, r agentrun.Run) error
	// Ready は待機・実行中の run を limit 件まで返す。ワークスペースごとに実行中を先、次に作成順で順位を付け、そのワーク
	// スペースの同時実行数の内のものだけを、実行中を先 → 順位 → 作成順で返す(ワークスペースの間で公平に拾う)。CI 待ちの
	// run は返さず、同時実行数にも数えない。待機の run は、作業場所の Pod の枠 maxPods(クラスタ全体)から Pod を持ちうる
	// run(実行中と CI 待ち)の数を引いた残りの数までだけ返す(同じ順で先のものから)。実行中の run は枠に関わらず返す。
	Ready(ctx context.Context, limit, maxPods int) ([]agentrun.ID, error)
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
	// FindInScope は scope のワークスペースの run を読む。プロジェクトの可視性では絞らないので、呼び出し元(Service の Cancel と
	// ApproveProposal)が run のタスクの ProjectScope で見られるかを確かめ直す。
	FindInScope(ctx context.Context, scope access.WorkspaceScope, id agentrun.ID) (agentrun.Run, error)
	// Settings はワークスペースのエージェントの設定を返す。設定が無ければ既定の値。
	Settings(ctx context.Context, ws workspace.ID) (agentrun.Settings, error)
	// SaveSettings は scope のワークスペースのエージェントの設定を保存する。レビュー役と行数の上限(SaveReviewSettings の対象)は
	// 変えない。
	SaveSettings(ctx context.Context, scope access.WorkspaceScope, s agentrun.Settings) error
	// MonthlyUsage はワークスペースの月 month(agentrun.UsageMonth)のトークンの使用量(重み付き)を返す。無ければ 0。
	MonthlyUsage(ctx context.Context, ws workspace.ID, month time.Time) (int64, error)
	// AddMonthlyUsage はワークスペースの月 month(agentrun.UsageMonth)の使用量に u の重み付きの値を足す。
	AddMonthlyUsage(ctx context.Context, ws workspace.ID, month time.Time, u agentrun.Usage) error
	// UsageEntries は scope のワークスペースの run が月 month(agentrun.UsageMonth)に使った量を、エージェントとタスクの組ごとに
	// 返す。使っていない組は返さない。scope の行為者が見られないプロジェクトのタスクと消したタスク、消したエージェントはゼロ値にする。
	UsageEntries(ctx context.Context, scope access.WorkspaceScope, month time.Time) ([]agentrun.UsageEntry, error)
	// ClaimPush はタスク taskID で push する権利を run id に取る(タスクで push する run は 1 つ)。権利が無ければ取り、
	// 同じ run が持っていれば何もしない。別の run が持っていれば、その run が終わっていれば奪い、終わっていなければ
	// ErrConflict(トランザクションは中断しない)。トランザクションの中で、run の行を押さえた後に呼ぶ。押さえるのは権利の
	// 行だけで、タスクと別の run の行は押さえない。
	ClaimPush(ctx context.Context, taskID task.ID, id agentrun.ID) error
	// Branches は run が push したブランチをリポジトリの ID 順に返す。無ければ空のスライス。
	Branches(ctx context.Context, id agentrun.ID) ([]agentrun.Branch, error)
	// SaveBranch は run とリポジトリのブランチを足すか上書きする。
	SaveBranch(ctx context.Context, b agentrun.Branch) error
	// SaveQuestion は run がタスクに書いた質問を足す。workspace_id は run の行から埋める。run が無ければ ErrNotFound、
	// 同じコメントの質問があれば ErrConflict(トランザクションは中断しない)。
	SaveQuestion(ctx context.Context, q agentrun.Question) error
	// QuestionByComment はワークスペース ws のコメント id の質問を返す。無ければ ErrNotFound。
	QuestionByComment(ctx context.Context, ws workspace.ID, id comment.ID) (agentrun.Question, error)
	// ApproveQuestion はコメント id の質問に、承認した人 by とできた子タスク tasks(番号順)を記録する。質問が無ければ ErrNotFound。
	ApproveQuestion(ctx context.Context, id comment.ID, by user.ID, tasks []task.ID) error
	// AppendInput は run id の依頼を次の seq で足す。トランザクションの中で、run の行(FOR UPDATE)を押さえた後に呼ぶ。
	AppendInput(ctx context.Context, id agentrun.ID, body string, author user.ID, src agentrun.Source) error
	// LockWaitingReply はタスク taskID の確認待ちの run を、エージェントの ID 順に FOR UPDATE で押さえて返す。
	// トランザクションの中で呼ぶ。無ければ空のスライス。
	LockWaitingReply(ctx context.Context, taskID task.ID) ([]agentrun.Run, error)
	// ReleasePush はタスク taskID の push の権利を、run id が持っていれば手放す。別の run が持っていれば何もしない。
	ReleasePush(ctx context.Context, taskID task.ID, id agentrun.ID) error

	// SavePullRequest は run が出した PR を記録する。ワークスペースの中で同じリポジトリ・番号の記録がまだ無いときだけ足し、
	// あれば何もしない(先に出した run を残す)。トランザクションを中断させない。
	SavePullRequest(ctx context.Context, run agentrun.Run, repo int64, fullName string, number int) error
	// PullRequestsByRun は run が出した PR を、リポジトリの ID・番号の順に返す。無ければ空のスライス。
	PullRequestsByRun(ctx context.Context, id agentrun.ID) ([]AgentPullRequest, error)
	// PullRequestsByTask はワークスペース ws のタスク t の run が出した PR を、リポジトリの ID・番号の順に返す。
	PullRequestsByTask(ctx context.Context, ws workspace.ID, t task.ID) ([]AgentPullRequest, error)
	// CutBranches はワークスペース ws のタスク t の run が切ったブランチ(Branch.PullRequest が 0 のもの。既存の PR のブランチは
	// 除く)を、新しい run から(同じ run ではリポジトリの ID 順に)返す。PR の記録が無かった版より前の PR を見分けるのに使う。
	CutBranches(ctx context.Context, ws workspace.ID, t task.ID) ([]agentrun.Branch, error)
	// PushedPullRequestBranches はワークスペース ws のタスク t の run が push した既存の PR のブランチ(Branch.PullRequest が
	// 0 でなく、PushedByRun のもの。checkout しただけのものは除く)を、新しい run から(同じ run ではリポジトリの ID 順に)返す。
	// 自動化の run が直した Renovate の PR を、人の頼んだレビューで見るのに使う(人の依頼の run の分は Executor が除く)。
	PushedPullRequestBranches(ctx context.Context, ws workspace.ID, t task.ID) ([]agentrun.Branch, error)

	// SaveRunReview は run が PR に書いたレビューを足す。同じ run・リポジトリ・番号があれば上書きする。
	SaveRunReview(ctx context.Context, r agentrun.RunReview) error
	// RunReviews は run が書いたレビューを、リポジトリの ID・番号の順に返す。無ければ空のスライス。
	RunReviews(ctx context.Context, id agentrun.ID) ([]agentrun.RunReview, error)
	// ReviewsByFlow は流れ id の run が書いたレビューを、run の古い順(同じ run ではリポジトリの ID・番号の順)に返す。無ければ
	// 空のスライス。
	ReviewsByFlow(ctx context.Context, id agentrun.ReviewFlowID) ([]agentrun.RunReview, error)

	// CreateFlow は流れを足す。同じ Trigger の流れがあれば ErrConflict(トランザクションは中断しない)。
	CreateFlow(ctx context.Context, f agentrun.ReviewFlow) error
	// FlowForUpdate は流れの行を FOR UPDATE で読む。トランザクションの中で、run の行の後に呼ぶ。無ければ ErrNotFound。
	FlowForUpdate(ctx context.Context, id agentrun.ReviewFlowID) (agentrun.ReviewFlow, error)
	// FindFlow は流れを押さえずに読む。agent の Tools(submit_review)と Executor(終わりのコメントの文)が、トランザクションの外で
	// run の流れを読むのに使う。
	FindFlow(ctx context.Context, id agentrun.ReviewFlowID) (agentrun.ReviewFlow, error)
	// SaveFlow は流れの変わりうる列(段階・回・今の run・直前の run・CI を待ち始めた時刻・終わりの理由・PR の一覧)を上書きする。
	SaveFlow(ctx context.Context, f agentrun.ReviewFlow) error
	// ActiveFlows は終わっていない流れを作成順に返す。全ワークスペースが対象。
	ActiveFlows(ctx context.Context) ([]agentrun.ReviewFlow, error)
	// ActiveFlowsForTask はタスク t の終わっていない流れを、ID 順に FOR UPDATE で押さえて返す。トランザクションの中で呼ぶ。
	ActiveFlowsForTask(ctx context.Context, t task.ID) ([]agentrun.ReviewFlow, error)
	// FlowsForTask は ps のワークスペースのタスク t の流れを、終わったものも含め新しい順に返す。
	FlowsForTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]agentrun.ReviewFlow, error)
	// FlowInScope は scope のワークスペースの流れを読む。別のワークスペースの流れは ErrNotFound。
	FlowInScope(ctx context.Context, scope access.WorkspaceScope, id agentrun.ReviewFlowID) (agentrun.ReviewFlow, error)

	// CreateRun は同じタスク・同じエージェントの終わっていない run が無いときだけ r を足し、依頼を seq 0 で足して true を返す。
	// あれば何もせず false(CreateOrAppend と違い、依頼を足さない)。トランザクションを中断させない。
	CreateRun(ctx context.Context, r agentrun.Run, body string, author user.ID, src agentrun.Source) (bool, error)
	// HasActiveRun はタスク t でエージェント a の終わっていない run があるかを、押さえずに読む。
	HasActiveRun(ctx context.Context, t task.ID, a agent.ID) (bool, error)
	// SaveReviewSettings は scope のワークスペースのレビュー役と行数の上限だけを保存する。設定の行が無ければ、ほかの値は
	// 既定で足す。
	SaveReviewSettings(ctx context.Context, scope access.WorkspaceScope, reviewer agent.ID, lines agentrun.MaxReviewLines) error
	// ClearReviewer はワークスペース ws のレビュー役が a のときだけ「なし」にする。
	ClearReviewer(ctx context.Context, ws workspace.ID, a agent.ID) error
}
