package agentrun

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

const (
	minQuestionOptions = 2
	maxQuestionOptions = 5
	maxOptionLength    = 80
)

// ReplyWait は run が返事を待っている質問。ToolUseID の道具の結果は、返事が来たときに返す。
type ReplyWait struct {
	StepSeq   int
	ToolUseID string
	CommentID comment.ID
	Since     time.Time
}

// Question は run がタスクに書いた質問。Options が空なら自由に答える質問。Subtasks が空なら、ただの質問で、あれば子タスクへ
// 分ける提案。ApprovedTasks は承認でできた子タスク(番号順)で、空なら未承認。
type Question struct {
	RunID         ID
	AgentID       agent.ID
	CommentID     comment.ID
	Options       []string
	Subtasks      []ProposedSubtask
	ApprovedBy    user.ID
	ApprovedTasks []task.ID
}

// IsProposal は質問が子タスクへ分ける提案であることを表す。
func (q Question) IsProposal() bool { return len(q.Subtasks) > 0 }

// NewQuestionOptions は選択肢 raw の前後の空白を除いて確かめる。無ければ(nil か空)空を返す。あるなら 2〜5 個で、
// 1 つが 1〜80 文字の 1 行、重複なし、メンションの書式を含まない。違えば ErrValidation。
func NewQuestionOptions(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) < minQuestionOptions || len(raw) > maxQuestionOptions {
		return nil, fmt.Errorf("%w: 選択肢は %d〜%d 個にしてください", domain.ErrValidation, minQuestionOptions, maxQuestionOptions)
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, o := range raw {
		o = strings.TrimSpace(o)
		switch {
		case o == "":
			return nil, fmt.Errorf("%w: 選択肢が空です", domain.ErrValidation)
		case utf8.RuneCountInString(o) > maxOptionLength:
			return nil, fmt.Errorf("%w: 選択肢は %d 文字までです", domain.ErrValidation, maxOptionLength)
		case strings.ContainsAny(o, "\r\n"):
			return nil, fmt.Errorf("%w: 選択肢は 1 行にしてください", domain.ErrValidation)
		case len(mention.Parse(o)) > 0:
			return nil, fmt.Errorf("%w: 選択肢にメンションは書けません", domain.ErrValidation)
		case seen[o]:
			return nil, fmt.Errorf("%w: 選択肢が重複しています", domain.ErrValidation)
		}
		seen[o] = true
		out = append(out, o)
	}
	return out, nil
}

// WaitForReply は run を確認待ちにして、待ち先 w を持たせる。実行中以外は ErrConflict。
func (r Run) WaitForReply(w ReplyWait) (Run, error) {
	if !r.State.IsRunning() {
		return Run{}, fmt.Errorf("%w: agent run is not running", domain.ErrConflict)
	}
	r.State = StateWaitingReply
	r.ReplyWait = w
	return r, nil
}

// ResumeFromReply は確認待ちを終えて run を実行中に戻し、待ち先を消す。待った時間(now - Since。時計が戻っても減らさない)
// は Waited に足す。確認待ち以外は ErrConflict。
func (r Run) ResumeFromReply(now time.Time) (Run, error) {
	if !r.State.IsWaitingReply() {
		return Run{}, fmt.Errorf("%w: agent run is not waiting for a reply", domain.ErrConflict)
	}
	r.State = StateRunning
	r.Waited += max(0, now.Sub(r.ReplyWait.Since))
	r.ReplyWait = ReplyWait{}
	return r, nil
}

// AwaitsReplyTo は run が確認待ちで、待っている質問がコメント id であることを表す。
func (r Run) AwaitsReplyTo(id comment.ID) bool {
	return r.State.IsWaitingReply() && r.ReplyWait.CommentID == id
}
