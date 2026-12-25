// Package agentrun はエージェントの実行(run)を表す。タスクで人がエージェントをメンションすると run が立ち、
// 会話は手(Step)の列として追記だけで保存する。メンションが無くても run が立つのは、人の依頼で始まったレビューの流れ
// (ReviewFlow)の続きをサーバーが動かすときだけ。
package agentrun

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	minTokenLimit     = 100_000
	maxTokenLimit     = 100_000_000
	defaultTokenLimit = 2_000_000

	minConcurrentRuns     = 1
	maxConcurrentRuns     = 4
	defaultConcurrentRuns = 2

	minMonthlyTokenBudget     = 1_000_000
	maxMonthlyTokenBudget     = 10_000_000_000
	defaultMonthlyTokenBudget = 20_000_000

	minMaxReviewLines     = 1
	maxMaxReviewLines     = 100_000
	defaultMaxReviewLines = 1_000

	// MaxDuration は run が動ける時間の上限。始めた時刻から数える。
	MaxDuration = 2 * time.Hour
)

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid agent run id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// State は run の状態。queued → running → completed / failed / canceled。running からは CI 待ち(waiting_ci)と
// 確認待ち(waiting_reply)にも入り、結果が出るか返事が来ると running に戻る。
type State string

const (
	StateQueued    State = "queued"
	StateRunning   State = "running"
	StateWaitingCI State = "waiting_ci"
	// StateWaitingReply は run が質問して、人の返事を待っている。待っている間は時間の上限に数えない。
	StateWaitingReply State = "waiting_reply"
	StateCompleted    State = "completed"
	StateFailed       State = "failed"
	StateCanceled     State = "canceled"
)

func ParseState(raw string) (State, error) {
	switch s := State(raw); s {
	case StateQueued, StateRunning, StateWaitingCI, StateWaitingReply, StateCompleted, StateFailed, StateCanceled:
		return s, nil
	}
	return "", fmt.Errorf("%w: invalid agent run state %q", domain.ErrValidation, raw)
}

func (s State) IsQueued() bool    { return s == StateQueued }
func (s State) IsRunning() bool   { return s == StateRunning }
func (s State) IsWaitingCI() bool { return s == StateWaitingCI }

func (s State) IsWaitingReply() bool { return s == StateWaitingReply }
func (s State) IsCompleted() bool    { return s == StateCompleted }
func (s State) IsFailed() bool       { return s == StateFailed }
func (s State) IsCanceled() bool     { return s == StateCanceled }

// IsActive は run がまだ終わっていない(待機・実行中・CI 待ち・確認待ち)ことを表す。
func (s State) IsActive() bool {
	return s.IsQueued() || s.IsRunning() || s.IsWaitingCI() || s.IsWaitingReply()
}

// IsEnded は run が終わった(完了・失敗・中止)ことを表す。
func (s State) IsEnded() bool { return s.IsCompleted() || s.IsFailed() || s.IsCanceled() }

// EndReason は run が終わった理由。
type EndReason string

const (
	ReasonCompleted  EndReason = "completed"
	ReasonTokenLimit EndReason = "token_limit"
	ReasonTimeLimit  EndReason = "time_limit"
	ReasonAuthFailed EndReason = "auth_failed"
	// ReasonAPIKeyInvalid と ReasonAPIKeyMissing はエージェントごとの API キーで動いていたころの理由。新しくは付けないが、
	// 終わった run の記録を読むために残す。
	ReasonAPIKeyInvalid       EndReason = "api_key_invalid"
	ReasonAPIKeyMissing       EndReason = "api_key_missing"
	ReasonRefusal             EndReason = "refusal"
	ReasonMaxTokens           EndReason = "max_tokens"
	ReasonProviderError       EndReason = "provider_error"
	ReasonRequesterLostAccess EndReason = "requester_lost_access"
	ReasonCanceledByUser      EndReason = "canceled_by_user"
	ReasonAgentDeleted        EndReason = "agent_deleted"
	ReasonTaskUnavailable     EndReason = "task_unavailable"
	ReasonBudgetExhausted     EndReason = "budget_exhausted"
	// ReasonSandboxLost は作業場所(サンドボックス)が 2 回消えたこと。失敗にして、タスクへコメントする。
	ReasonSandboxLost EndReason = "sandbox_lost"
	// ReasonInternalError は run を進める処理が panic したこと。同じ手をやり直すと同じ panic を繰り返すので、失敗にして
	// タスクへコメントする。
	ReasonInternalError EndReason = "internal_error"
	// ReasonBlocked は前提のタスクが終わっていないので着手しなかったこと。中止にして、残っている前提をタスクへコメントする。
	ReasonBlocked EndReason = "blocked"
	// ReasonReviewUnavailable は見る PR か、レビュー用の App が無くて、レビューを始められなかったこと。中止にして、
	// わけをタスクへコメントする。
	ReasonReviewUnavailable EndReason = "review_unavailable"
	// ReasonTaskMoved は、run を立てた後にタスクが別のプロジェクトへ移されたこと(Run.LeftProject)。中止にして、わけをタスクへ
	// コメントする。API の応答の enum には無い(http が task_unavailable で返す)。
	ReasonTaskMoved EndReason = "task_moved"
)

func ParseEndReason(raw string) (EndReason, error) {
	switch r := EndReason(raw); r {
	case ReasonCompleted, ReasonTokenLimit, ReasonTimeLimit, ReasonAuthFailed, ReasonAPIKeyInvalid, ReasonAPIKeyMissing,
		ReasonRefusal, ReasonMaxTokens, ReasonProviderError, ReasonRequesterLostAccess,
		ReasonCanceledByUser, ReasonAgentDeleted, ReasonTaskUnavailable, ReasonBudgetExhausted, ReasonSandboxLost,
		ReasonInternalError, ReasonBlocked, ReasonReviewUnavailable, ReasonTaskMoved:
		return r, nil
	}
	return "", fmt.Errorf("%w: invalid agent run end reason %q", domain.ErrValidation, raw)
}

func (r EndReason) IsCompleted() bool { return r == ReasonCompleted }

// IsRequesterLostAccess は依頼者がタスクを書けなくなって止めたこと(自動化の run では、設定をオフにしたことも)を表す。
func (r EndReason) IsRequesterLostAccess() bool { return r == ReasonRequesterLostAccess }

// IsTaskMoved はタスクが別のプロジェクトへ移されて止めたことを表す。
func (r EndReason) IsTaskMoved() bool { return r == ReasonTaskMoved }

// IsCanceledByUser は人が run を止めたことを表す。
func (r EndReason) IsCanceledByUser() bool { return r == ReasonCanceledByUser }

// IsCancellation は理由が中止(canceled の状態で終わるもの)であることを表す。
func (r EndReason) IsCancellation() bool {
	return r == ReasonCanceledByUser || r == ReasonAgentDeleted || r == ReasonTaskUnavailable || r == ReasonBlocked ||
		r == ReasonReviewUnavailable || r == ReasonTaskMoved
}

// Comments は終わるときにエージェントがタスクへコメントすることを表す。中止はコメントしないが、blocked だけは、
// 着手しなかったわけを依頼者に伝えるために
// コメントする。review_unavailable も、レビューを始められなかったわけを伝えるためにコメントする。task_moved も、頼み直しが
// 要ることを伝えるためにコメントする。
func (r EndReason) Comments() bool {
	return !r.IsCancellation() || r == ReasonBlocked || r == ReasonReviewUnavailable || r == ReasonTaskMoved
}

// Usage はトークンの使用量。
type Usage struct {
	Input      int64
	CacheWrite int64
	CacheRead  int64
	Output     int64
}

func (u Usage) Add(o Usage) Usage {
	return Usage{
		Input:      u.Input + o.Input,
		CacheWrite: u.CacheWrite + o.CacheWrite,
		CacheRead:  u.CacheRead + o.CacheRead,
		Output:     u.Output + o.Output,
	}
}

// Weighted は上限と比べる数え方の値。入力 + キャッシュの書き込み + 出力 + キャッシュの読み取り / 10(切り捨て)。
func (u Usage) Weighted() int64 {
	return u.Input + u.CacheWrite + u.Output + u.CacheRead/10
}

// TokenLimit は run ごとのトークンの上限。100,000〜100,000,000。
type TokenLimit struct {
	v int64
}

func NewTokenLimit(n int64) (TokenLimit, error) {
	if n < minTokenLimit || n > maxTokenLimit {
		return TokenLimit{}, fmt.Errorf("%w: token limit must be %d-%d", domain.ErrValidation, minTokenLimit, maxTokenLimit)
	}
	return TokenLimit{v: n}, nil
}

func DefaultTokenLimit() TokenLimit {
	return TokenLimit{v: defaultTokenLimit}
}

func (l TokenLimit) Int64() int64 { return l.v }

// MaxConcurrentRuns はワークスペースごとに同時に動かす run の数の上限。1〜4。
type MaxConcurrentRuns struct {
	v int
}

func NewMaxConcurrentRuns(n int) (MaxConcurrentRuns, error) {
	if n < minConcurrentRuns || n > maxConcurrentRuns {
		return MaxConcurrentRuns{}, fmt.Errorf("%w: max concurrent runs must be %d-%d", domain.ErrValidation, minConcurrentRuns, maxConcurrentRuns)
	}
	return MaxConcurrentRuns{v: n}, nil
}

func DefaultMaxConcurrentRuns() MaxConcurrentRuns {
	return MaxConcurrentRuns{v: defaultConcurrentRuns}
}

func (m MaxConcurrentRuns) Int() int { return m.v }

// MonthlyTokenBudget はワークスペースの月(UTC の暦月)ごとのトークンの予算。1,000,000〜10,000,000,000。数え方は
// run の上限と同じ Usage.Weighted。
type MonthlyTokenBudget struct {
	v int64
}

func NewMonthlyTokenBudget(n int64) (MonthlyTokenBudget, error) {
	if n < minMonthlyTokenBudget || n > maxMonthlyTokenBudget {
		return MonthlyTokenBudget{}, fmt.Errorf("%w: monthly token budget must be %d-%d", domain.ErrValidation, minMonthlyTokenBudget, maxMonthlyTokenBudget)
	}
	return MonthlyTokenBudget{v: n}, nil
}

func DefaultMonthlyTokenBudget() MonthlyTokenBudget {
	return MonthlyTokenBudget{v: defaultMonthlyTokenBudget}
}

func (b MonthlyTokenBudget) Int64() int64 { return b.v }

// Exhausted は今月の使用量 used に次の呼び出しの見積り estimate を足すと予算を超えることを表す。
func (b MonthlyTokenBudget) Exhausted(used, estimate int64) bool {
	return used+estimate > b.v
}

// MaxReviewLines は自動のレビューが見る PR の変更行数(additions + deletions)の上限。1〜100,000。上限ちょうどは見る。
type MaxReviewLines struct {
	v int
}

func NewMaxReviewLines(n int) (MaxReviewLines, error) {
	if n < minMaxReviewLines || n > maxMaxReviewLines {
		return MaxReviewLines{}, fmt.Errorf("%w: max review lines must be %d-%d", domain.ErrValidation, minMaxReviewLines, maxMaxReviewLines)
	}
	return MaxReviewLines{v: n}, nil
}

func DefaultMaxReviewLines() MaxReviewLines {
	return MaxReviewLines{v: defaultMaxReviewLines}
}

func (m MaxReviewLines) Int() int { return m.v }

// Exceeded は変更行数 lines が上限を超える(lines > 上限)ことを表す。
func (m MaxReviewLines) Exceeded(lines int) bool { return lines > m.v }

// Settings はワークスペースごとのエージェントの run の設定。Reviewer は自動のレビューをするエージェント(ゼロ値は
// なし)。MaxReviewLines のゼロ値はすべての PR が上限を超えるので、DefaultSettings で既定を入れる。
type Settings struct {
	RunTokenLimit      TokenLimit
	MaxConcurrentRuns  MaxConcurrentRuns
	MonthlyTokenBudget MonthlyTokenBudget
	Reviewer           agent.ID
	MaxReviewLines     MaxReviewLines
}

// DefaultSettings は設定の無いワークスペースの値。
func DefaultSettings() Settings {
	return Settings{
		RunTokenLimit: DefaultTokenLimit(), MaxConcurrentRuns: DefaultMaxConcurrentRuns(), MonthlyTokenBudget: DefaultMonthlyTokenBudget(),
		MaxReviewLines: DefaultMaxReviewLines(),
	}
}

// UsageMonth は t を含む UTC の暦月の月初(月の使用量を数える単位)を返す。
func UsageMonth(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// NextCallEstimate は次の LLM の呼び出しで使いうるトークンの見積り。直前の assistant の手の文脈(Step.Context。
// 次の呼び出しはそれを送り直す)の Weighted に出力の上限 maxOutput を足す。文脈の入力(入力 + キャッシュの書き込み +
// キャッシュの読み取り)に maxOutput を足すと compaction の閾値 compactAt に達するなら、compaction の反復が
// その入力をキャッシュ無しで読む分も足す。compactAt が 0 以下なら compaction は無いものとする。
// 文脈の記録の無い前の手は、手の使用量(Usage)を文脈とみなす。assistant の手が無ければ(最初の呼び出し)出力の上限だけ。
func NextCallEstimate(steps []Step, maxOutput, compactAt int64) int64 {
	for i := len(steps) - 1; i >= 0; i-- {
		if !steps[i].Kind.IsAssistant() {
			continue
		}
		ctx := steps[i].Context
		if ctx == (Usage{}) {
			ctx = steps[i].Usage
		}
		est := ctx.Weighted() + maxOutput
		if input := ctx.Input + ctx.CacheWrite + ctx.CacheRead; compactAt > 0 && input+maxOutput >= compactAt {
			est += input
		}
		return est
	}
	return maxOutput
}

// Source は依頼の出どころ。
type Source string

const (
	SourceTaskBody Source = "task_body"
	SourceComment  Source = "comment"
	// SourceReply は確認待ちの質問への返事。
	SourceReply Source = "reply"
	// SourceReviewRequest はサーバーが頼むレビュー(自動の流れ)。
	SourceReviewRequest Source = "review_request"
	// SourceReviewFindings はレビューの指摘を直す依頼。
	SourceReviewFindings Source = "review_findings"
	// SourceAutomation は自動化(Renovate の CI の失敗の自動修正)がサービスアカウントとして頼んだ依頼。
	SourceAutomation Source = "automation"
)

func ParseSource(raw string) (Source, error) {
	switch s := Source(raw); s {
	case SourceTaskBody, SourceComment, SourceReply, SourceReviewRequest, SourceReviewFindings, SourceAutomation:
		return s, nil
	}
	return "", fmt.Errorf("%w: invalid agent run source %q", domain.ErrValidation, raw)
}

func (s Source) IsTaskBody() bool { return s == SourceTaskBody }
func (s Source) IsComment() bool  { return s == SourceComment }
func (s Source) IsReply() bool    { return s == SourceReply }

func (s Source) IsReviewRequest() bool  { return s == SourceReviewRequest }
func (s Source) IsReviewFindings() bool { return s == SourceReviewFindings }
func (s Source) IsAutomation() bool     { return s == SourceAutomation }

// Origin は run が何から始まったか。run の最初の依頼の Source から決める。
type Origin string

const (
	// OriginMention は人の依頼(メンション・タスクの本文・返事。人が頼んだレビューも)。
	OriginMention Origin = "mention"
	// OriginAutoReview はサーバーが頼んだ自動レビュー。
	OriginAutoReview Origin = "auto_review"
	// OriginReviewFindings はレビューの指摘を直す依頼。
	OriginReviewFindings Origin = "review_findings"
	// OriginAutomation は自動化(Renovate の CI の失敗の自動修正)の依頼。
	OriginAutomation Origin = "automation"
)

// Origin は最初の依頼の出どころ s から、run が何から始まったかを返す。
func (s Source) Origin() Origin {
	switch s {
	case SourceReviewRequest:
		return OriginAutoReview
	case SourceReviewFindings:
		return OriginReviewFindings
	case SourceAutomation:
		return OriginAutomation
	}
	return OriginMention
}

// Input は run への依頼。Body はメンションの書式のままの本文。
type Input struct {
	RunID  ID
	Seq    int
	Author user.ID
	Source Source
	Body   string
}

// StepKind は手の種類。prompt と tool_results は人の側、assistant はモデルの応答。
type StepKind string

const (
	StepPrompt      StepKind = "prompt"
	StepAssistant   StepKind = "assistant"
	StepToolResults StepKind = "tool_results"
)

func ParseStepKind(raw string) (StepKind, error) {
	switch k := StepKind(raw); k {
	case StepPrompt, StepAssistant, StepToolResults:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid agent run step kind %q", domain.ErrValidation, raw)
}

func (k StepKind) IsPrompt() bool      { return k == StepPrompt }
func (k StepKind) IsAssistant() bool   { return k == StepAssistant }
func (k StepKind) IsToolResults() bool { return k == StepToolResults }

// Step は会話の 1 手。Content は不透明な JSON で、人の側の手は Anthropic の形のまま、assistant の手は Executor が
// Anthropic の形の応答に止まった理由と道具の呼び出しを添えて包んだもの。追記だけで書き換えない。
type Step struct {
	RunID   ID
	Seq     int
	Kind    StepKind
	Content json.RawMessage
	Usage   Usage
	// Context は assistant の手の最後の message の反復の使用量(compaction の反復を除く)。次の呼び出しが送り直す
	// 文脈の大きさで、NextCallEstimate が使う。記録の無い前の手ではゼロ値。
	Context Usage
	// Compacted は assistant の手の応答に、要約の入った compaction のブロックがあること。プロバイダはそれより前の手を
	// 使わないので、run の手はこの手から後だけを読み、送る。
	Compacted bool
}

// ToolResult はツールの呼び出し 1 回の結果。Summary はタイムラインに出す短い要約。
type ToolResult struct {
	RunID     ID
	StepSeq   int
	ToolUseID string
	Tool      string
	IsError   bool
	Content   string
	Summary   string
}

// Mode は run の動き方。edit はタスクを書き換えられ、explore は読むだけ、review は PR を読んでレビューを書く。
type Mode string

const (
	ModeEdit    Mode = "edit"
	ModeExplore Mode = "explore"
	ModeReview  Mode = "review"
)

func ParseMode(raw string) (Mode, error) {
	switch m := Mode(raw); m {
	case ModeEdit, ModeExplore, ModeReview:
		return m, nil
	}
	return "", fmt.Errorf("%w: invalid agent run mode %q", domain.ErrValidation, raw)
}

func (m Mode) IsEdit() bool    { return m == ModeEdit }
func (m Mode) IsExplore() bool { return m == ModeExplore }
func (m Mode) IsReview() bool  { return m == ModeReview }

// Override はメンションごとの上書き。ゼロ値の項目は「指定なし」で、エージェントの値(モードは edit)を使う。
type Override struct {
	Model  agent.Model
	Effort agent.Effort
	Mode   Mode
}

// Given は、どれかの項目を指定したことを表す(ゼロ値は指定なし)。
func (o Override) Given() bool { return o != Override{} }

// maxSandboxLosses は run を失敗にする、サンドボックスの消えた回数。
const maxSandboxLosses = 2

// Branch は run がリポジトリに push したブランチ。1 つの run はリポジトリごとに 1 つのブランチを持つ。
type Branch struct {
	RunID        ID
	RepositoryID int64
	FullName     string
	Name         string

	// PullRequest は既存の PR のブランチに push するときの PR の番号。0 は run が切ったブランチ。
	PullRequest int
	// ExpectedHead は checkout(か前回の push)で分かっているブランチの先頭のコミット。push の前に GitHub の先頭と突き合わせる。
	ExpectedHead string
	// HeadMoves は作業中に PR のブランチの先頭が変わっていた回数(run が切ったブランチでは数えない)。取り直すと残り、push に
	// 成功すると 0 に戻る。
	HeadMoves int
	// PushedByRun は run がこのブランチに push したこと(checkout しただけでは付かない)。既存の PR のブランチなら、run が
	// 直した PR として自動レビューの候補と作者の確かめに使う。
	PushedByRun bool
}

// Run はエージェントの 1 回の実行。ProjectID は立てたときのプロジェクトで、run が扱うリポジトリと
// 自動修正の設定をここから引く。タスクが別のプロジェクトへ移されたら run を止める(LeftProject)ので、変えない。
// Model・Effort・Mode は始めたときの値で、途中でエージェントの設定が変わっても変えない。
// InstallationID は run が扱う GitHub のインストール(0 は未定)で、最初の clone で決まる。SandboxLosses は
// サンドボックスが消えた回数。
type Run struct {
	ID          ID
	WorkspaceID workspace.ID
	ProjectID   project.ID
	TaskID      task.ID
	AgentID     agent.ID
	Requester   user.ID
	Model       agent.Model
	Effort      agent.Effort
	Mode        Mode
	State       State
	EndReason   EndReason
	Usage       Usage
	TokenLimit  TokenLimit
	StartedAt   time.Time
	EndedAt     time.Time

	InstallationID int64
	SandboxLosses  int

	// CIWait は CI 待ちの間(State が waiting_ci)の待ち先。それ以外はゼロ値。CIFailures は CI が失敗した回数。
	CIWait     CIWait
	CIFailures int
	// LastCI は最後の CI 待ちの結果。まだ待っていないか、待った後に push したら空。
	LastCI CIOutcome

	// ReplyWait は確認待ちの間(State が waiting_reply)の待ち先。それ以外はゼロ値。Waited は返事を待った時間の合計で、
	// 時間の上限(MaxDuration)に数えない。
	ReplyWait ReplyWait
	Waited    time.Duration

	// Flow は run が属するレビューの流れ(ゼロ値は流れの外)。
	Flow ReviewFlowID

	// Automated は自動化(サービスアカウントが依頼者)が立てた run の印。立てたときに決まり、変えない。
	Automated bool
}

// IsAutomated は自動化が立てた run かを返す。
func (r Run) IsAutomated() bool { return r.Automated }

// LeftProject は、タスクの今のプロジェクト cur が run を立てたときのものと違うかを返す。依頼者の権限はタスクの今の
// プロジェクトで、リポジトリは立てたときのプロジェクトで決まるので、違えば run を続けない。
func (r Run) LeftProject(cur project.ID) bool { return r.ProjectID != cur }

// NeedsHuman は、終わった自動化の run のタスクを人に戻すかを返す。完了して、最後の CI 待ちが通ったときは戻さない
// (CI の修正を使い切った・直せないと判断した・CI を待たずに終えたときは、エージェントが説明して completed で終わる)。
// レビューの流れの中の run(レビューの run と指摘を直す run)は、完了以外で終わったときだけ戻す(完了したときは、流れの
// 終わり方で決める。ReviewFlow.NeedsHuman)。
// 依頼者が書けなくなった(設定をオフにした・サービスアカウントを外した)ときも戻さない(人が自動の修正を止めたので、
// 人に戻した印を付けると、オンに戻しても直さなくなる)。タスクが別のプロジェクトへ移されたときも戻さない(人が動かした
// タスクで、連絡先は元のプロジェクトの設定のもの)。人の依頼の run は false。
func (r Run) NeedsHuman() bool {
	if !r.IsAutomated() || r.EndReason.IsRequesterLostAccess() || r.EndReason.IsTaskMoved() {
		return false
	}
	if r.InFlow() || r.Mode.IsReview() {
		return !r.EndReason.IsCompleted()
	}
	return !r.EndReason.IsCompleted() || !r.LastCI.IsPassed()
}

// InFlow は run がレビューの流れの中にあることを表す。
func (r Run) InFlow() bool { return r.Flow != ReviewFlowID{} }

// New は t に対する a の run を待機の状態で作る。
// o の指定がある項目はそれを使い、無ければエージェントの値(モードは edit)になる。
func New(t task.Task, a agent.Agent, requester user.ID, limit TokenLimit, o Override) Run {
	model, effort, mode := o.Model, o.Effort, o.Mode
	if model == "" {
		model = a.Model
	}
	if effort == "" {
		effort = a.Effort
	}
	if mode == "" {
		mode = ModeEdit
	}
	return Run{
		ID:          NewID(),
		WorkspaceID: t.WorkspaceID,
		ProjectID:   t.ProjectID,
		TaskID:      t.ID,
		AgentID:     a.ID,
		Requester:   requester,
		Model:       model,
		Effort:      effort,
		Mode:        mode,
		State:       StateQueued,
		TokenLimit:  limit,
	}
}

// NewAutomated は自動化が立てる、t に対する a の run を待機の状態で作る。依頼者 requester はサービスアカウントで、
// モデル・effort はエージェントの値、モードは edit。
func NewAutomated(t task.Task, a agent.Agent, requester user.ID, limit TokenLimit) Run {
	r := New(t, a, requester, limit, Override{Mode: ModeEdit})
	r.Automated = true
	return r
}

// Start は run を実行中にする。待機以外は ErrConflict。
func (r Run) Start(now time.Time) (Run, error) {
	if !r.State.IsQueued() {
		return Run{}, fmt.Errorf("%w: agent run is not queued", domain.ErrConflict)
	}
	r.State = StateRunning
	r.StartedAt = now
	return r, nil
}

// Record は使用量を足す。
func (r Run) Record(u Usage) Run {
	r.Usage = r.Usage.Add(u)
	return r
}

// OverLimit は使用量がトークンの上限を超えたことを表す。
func (r Run) OverLimit() bool {
	return r.Usage.Weighted() > r.TokenLimit.Int64()
}

// WouldExceedLimit は使用量に次の呼び出しの見積り estimate を足すとトークンの上限を超えることを表す。
func (r Run) WouldExceedLimit(estimate int64) bool {
	return r.Usage.Weighted()+estimate > r.TokenLimit.Int64()
}

// Overdue は始めてから、返事を待った時間(Waited)を除いて MaxDuration が過ぎたことを表す。始めていなければ false。
// 確認待ちの間は人を待っているので、いつまでも false。CI 待ちは数える。
func (r Run) Overdue(now time.Time) bool {
	if r.StartedAt.IsZero() || r.State.IsWaitingReply() {
		return false
	}
	return !now.Before(r.StartedAt.Add(MaxDuration + r.Waited))
}

// End は run を終える。終わっていれば ErrConflict。completed は完了、中止の理由は中止、ほかは失敗になる。CI 待ちの待ち先は
// 消す(CIWait は CI 待ちの間だけ、ReplyWait は確認待ちの間だけ持つ)。
func (r Run) End(reason EndReason, now time.Time) (Run, error) {
	if !r.State.IsActive() {
		return Run{}, fmt.Errorf("%w: agent run already ended", domain.ErrConflict)
	}
	switch {
	case reason.IsCompleted():
		r.State = StateCompleted
	case reason.IsCancellation():
		r.State = StateCanceled
	default:
		r.State = StateFailed
	}
	r.EndReason = reason
	r.EndedAt = now
	r.CIWait = CIWait{}
	r.ReplyWait = ReplyWait{}
	return r, nil
}

// BindInstallation は run が扱うインストールを id に決める。決まっていれば同じ id だけを通し、違えば ErrValidation
// (1 つの run が扱えるインストールは 1 つ)。
func (r Run) BindInstallation(id int64) (Run, error) {
	if r.InstallationID != 0 && r.InstallationID != id {
		return Run{}, fmt.Errorf("%w: この run は別の組織のリポジトリを扱っています", domain.ErrValidation)
	}
	r.InstallationID = id
	return r, nil
}

// LoseSandbox はサンドボックスの消えた回数を 1 足す。2 回目なら true(run を sandbox_lost で失敗にする)。
func (r Run) LoseSandbox() (Run, bool) {
	r.SandboxLosses++
	return r, r.SandboxLost()
}

// SandboxLost はサンドボックスが 2 回消えたこと(run を sandbox_lost で失敗にする)を表す。
func (r Run) SandboxLost() bool {
	return r.SandboxLosses >= maxSandboxLosses
}

// Actor は run による変更の行為者を返す。エージェントが依頼者の代わりに行った変更になる。
func (r Run) Actor() (activity.Actor, error) {
	return r.ActorFor(r.Requester)
}

// ActorFor は run による変更の行為者を、エージェントが u の代わりに行った変更として返す。
func (r Run) ActorFor(u user.ID) (activity.Actor, error) {
	agentPrincipal := agent.Agent{ID: r.AgentID}.Principal()
	return activity.ByAgent(agentPrincipal, u.Principal())
}
