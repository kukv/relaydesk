package appagentrun

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

// Provider は LLM を 1 回呼ぶ口(infra/anthropicapi の Provider が満たす)。履歴のメッセージは
// Provider の作る JSON のまま持ち回り、app はその中身を解釈しない。
type Provider interface {
	// Next は履歴を送り、モデルの次の手を返す。ctx を取り消したときは ctx.Err() を返す。
	// それ以外の失敗は ErrUnauthorized・ErrTransient・ErrRejected のどれかで包む。
	// 応答が始まった後の失敗と取り消しでも課金されるので、エラーのときも、それまでに受け取った使用量(出力は見積りを
	// 含む)を Reply.Usage に入れて返す。応答が始まる前の失敗ならゼロ値。
	Next(ctx context.Context, c Call) (Reply, error)
	// UserTurn は人の側の手(テキストと、ツールの結果)の JSON を作る。テキストはツールの結果の後に置く。
	UserTurn(texts []string, results []ToolOutput) (json.RawMessage, error)
	// MaxOutputTokens は 1 回の呼び出しの出力の上限(トークン)。次の呼び出しの使用量の見積りに使う。
	MaxOutputTokens() int64
	// CompactionTrigger は、サーバ側の compaction が走る入力のトークン数(閾値)。compaction が無ければ 0。
	// 次の呼び出しの使用量の見積りに使う。
	CompactionTrigger() int64
}

// Call は 1 回の呼び出しに渡すもの。
type Call struct {
	Model  agent.Model
	Effort agent.Effort
	System string
	Tools  []ToolSpec
	// Messages は UserTurn と Reply.Message が作った JSON を、古い順に並べたもの。
	Messages []json.RawMessage
}

// ToolSpec はモデルに渡す道具の定義。InputSchema は JSON Schema(type は object)。EditOnly の道具は
// Edit の run でだけ使える。
type ToolSpec struct {
	Name        string
	Description string
	InputSchema map[string]any
	EditOnly    bool
}

// ToolsFor は run r に渡す道具を、specs の順のまま返す。Review なら reviewTools だけ。ほかのモードには
// submit_review を渡さず、Explore なら EditOnly の道具も除く。自動化の run には、確認待ちになる道具(ask_question・
// propose_subtasks)を渡さない(人に聞く代わりに、終えて人に戻す)。
func ToolsFor(r agentrun.Run, specs []ToolSpec) []ToolSpec {
	mode := r.Mode
	out := make([]ToolSpec, 0, len(specs))
	for _, s := range specs {
		usable := s.Name != toolSubmitReview && (!mode.IsExplore() || !s.EditOnly)
		if mode.IsReview() {
			usable = slices.Contains(reviewTools, s.Name)
		}
		if r.IsAutomated() && (s.Name == toolAskQuestion || s.Name == toolProposeSubtasks) {
			usable = false
		}
		if usable {
			out = append(out, s)
		}
	}
	return out
}

// ToolOutput は道具を動かした結果。ToolUseID は ToolCall.ID。
type ToolOutput struct {
	ToolUseID string
	Content   string
	IsError   bool
}

// ToolCall はモデルが求めた道具の呼び出し。Input は道具の入力の JSON。
type ToolCall struct {
	ID    string
	Name  string
	Input json.RawMessage
}

// Stop はモデルが応答を止めた理由。
type Stop string

const (
	StopEndTurn   Stop = "end_turn"
	StopToolUse   Stop = "tool_use"
	StopMaxTokens Stop = "max_tokens"
	StopRefusal   Stop = "refusal"
	// StopOther は上のどれでもない理由(stop_sequence など。3-A2 では起きない想定)。
	StopOther Stop = "other"
)

func (s Stop) IsEndTurn() bool   { return s == StopEndTurn }
func (s Stop) IsToolUse() bool   { return s == StopToolUse }
func (s Stop) IsMaxTokens() bool { return s == StopMaxTokens }
func (s Stop) IsRefusal() bool   { return s == StopRefusal }

// Reply はモデルの 1 つの応答。
type Reply struct {
	// Message は応答をそのまま履歴に戻せる形の JSON。次の Call.Messages に入れる。
	Message   json.RawMessage
	Stop      Stop
	ToolCalls []ToolCall
	// Text は応答のテキストのブロックをつないだもの。
	Text string
	// RefusalCategory は断られたときの分類(stop_details.category)。無ければ空。
	RefusalCategory string
	// Usage は応答の使用量(compaction などサーバ側の反復を含む合計)。
	Usage agentrun.Usage
	// Context は最後の message の反復の使用量(compaction の反復を除く)。次の呼び出しが送り直す文脈の大きさ。
	Context agentrun.Usage
	// Compacted は、応答に要約の入った compaction のブロックがあること。プロバイダはそれより前の手を使わないので、
	// 次からはこの応答から後だけを送る。
	Compacted bool
}

var (
	// ErrUnauthorized は Anthropic への認証に失敗した(トークンの交換を断られた・トークンのファイルを読めない・401)。
	ErrUnauthorized = errors.New("llm: unauthorized")
	// ErrTransient は呼び直せば通りうる失敗(429・5xx・接続の失敗)。
	ErrTransient = errors.New("llm: transient failure")
	// ErrRejected は要求が受け付けられなかった(401・429 以外の 4xx)か、履歴を要求・応答の形にできなかった。
	ErrRejected = errors.New("llm: rejected")
)
