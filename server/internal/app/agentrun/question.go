package appagentrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

const toolAskQuestion = "ask_question"

// pendingInputText は、追加の依頼が届いていて質問を出さなかった ask_question の結果の文。
const pendingInputText = "追加の依頼が届いたので、質問を出しませんでした。続けて渡す依頼を読んで、まだ要るなら聞き直してください。"

// replyArrivedText は、返事で再開した ask_question の結果の文。返事そのものは依頼として続けて渡す。
const replyArrivedText = "返事が届きました。続けて渡します。作業場所は消えているので、コードを扱うなら clone_repository(PR を直しているなら checkout_pull_request)からやり直してください。"

// ReplyWaitRequest は ask_question か propose_subtasks が返事を待つと決めたこと。Tools.Run がエラーとして返し、Executor が
// 質問をコメントに書いて run を確認待ちにする(道具の結果は、返事が来たときに保存する)。Options は確かめた選択肢で、無ければ空。
// Subtasks は提案する子タスクで、空ならただの質問。提案では Question に組み立てた本文を入れる。
type ReplyWaitRequest struct {
	Question string
	Options  []string
	Subtasks []agentrun.ProposedSubtask
}

func (r *ReplyWaitRequest) Error() string {
	return "agent run: wait for a reply to the question"
}

func (r *ReplyWaitRequest) isProposal() bool { return len(r.Subtasks) > 0 }

func askQuestionSpec() ToolSpec {
	return ToolSpec{
		Name:        toolAskQuestion,
		Description: "依頼者と担当者に、タスクのコメントで質問して返事を待つ。返事が来るまで止まり、続きから動く。依頼者や担当者にしか決められないことだけを、1 回にまとめて聞く。宛先のメンションは自動で付く。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"question": map[string]any{"type": "string", "description": "質問の本文(Markdown。空にできない)"},
				"options": map[string]any{
					"type": "array", "items": map[string]any{"type": "string"},
					"description": "返事の選択肢。省くと自由に答える質問になる。付けるなら 2〜5 個で、1 つは 1〜80 文字の 1 行。重複とメンションは書けない",
				},
			},
			"required":             []string{"question"},
			"additionalProperties": false,
		},
	}
}

type askQuestionInput struct {
	Question *string  `json:"question"`
	Options  []string `json:"options"`
}

// askQuestion は入力を確かめて *ReplyWaitRequest を返す。使えない入力ならそのエラーを返す。
func askQuestion(input json.RawMessage) error {
	var in askQuestionInput
	if err := decodeInput(input, &in); err != nil {
		return err
	}
	if in.Question == nil || strings.TrimSpace(*in.Question) == "" {
		return toolInputError{msg: "question が要ります"}
	}
	options, err := agentrun.NewQuestionOptions(in.Options)
	if err != nil {
		return err
	}
	return &ReplyWaitRequest{Question: *in.Question, Options: options}
}

// waitForReply は質問(か提案)req をエージェントのコメントとして書き、run を道具 call(手 seq)の確認待ちにして、push の権利を
// 手放す。1 つのトランザクションで、コメントを書いてから run を FOR UPDATE で押さえ(ロック順)、実行中でなければ巻き戻して
// errHalt を返す。コミットした後に作業場所を消してから errWaitingReply を返す(道具の結果は、返事が来たときに保存する)。
// まだ渡していない追加の依頼があるとき(待つ間に置き去りにしないため)と、コメントを書けないときは、巻き戻して is_error の
// 結果を保存し、nil を返して run を続ける。子タスクの上での提案も同じ。エージェントがタスクを見られなければ ErrTaskUnavailable。
func (e *Executor) waitForReply(ctx context.Context, r agentrun.Run, seq int, call ToolCall, req *ReplyWaitRequest) error {
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		id, err := e.postQuestion(ctx, r, req)
		if err != nil {
			return err
		}
		cur, err := e.repo.FindForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if !cur.State.IsRunning() {
			return errHalt
		}
		pending, err := e.repo.PendingInputs(ctx, r.ID)
		if err != nil {
			return err
		}
		if len(pending) > 0 {
			if req.isProposal() {
				return toolInputError{msg: pendingInputProposalText}
			}
			return toolInputError{msg: pendingInputText}
		}
		q := agentrun.Question{RunID: r.ID, AgentID: r.AgentID, CommentID: id, Options: req.Options, Subtasks: req.Subtasks}
		if err := e.repo.SaveQuestion(ctx, q); err != nil {
			return err
		}
		cur, err = cur.WaitForReply(agentrun.ReplyWait{StepSeq: seq, ToolUseID: call.ID, CommentID: id, Since: e.now()})
		if err != nil {
			return err
		}
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		if err := e.repo.ReleasePush(ctx, r.TaskID, r.ID); err != nil {
			return err
		}
		return e.changed(ctx, cur)
	})
	var rejected toolInputError
	if errors.As(err, &rejected) {
		return e.tx.InTx(ctx, func(ctx context.Context) error {
			return e.saveToolResult(ctx, r.ID, seq, toolError(r.ID, call, rejected.msg))
		})
	}
	if err != nil {
		return err
	}
	// この goroutine で消し終えてから戻る。すぐに返事が来ても、再開した run が立て直す作業場所と重ならない。
	e.removeSandbox(ctx, r.ID)
	return errWaitingReply
}

// postQuestion は質問 req を、宛先のメンションを先頭に付けてエージェントのコメントとして書き、その ID を返す。
// エージェントがタスクを見られなければ ErrTaskUnavailable、子タスクの上での提案と、ほかのドメインエラー(長すぎる・
// 書けないなど)は toolInputError。トランザクションの中で呼ぶ。
func (e *Executor) postQuestion(ctx context.Context, r agentrun.Run, req *ReplyWaitRequest) (comment.ID, error) {
	v, _, err := e.tasks.ReadAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return comment.ID{}, questionFailure(err)
	}
	if req.isProposal() && v.Task.HasParent {
		return comment.ID{}, toolInputError{msg: proposalOnChildText}
	}
	to := questionAddressees(r.Requester, v.Task.Assignees)
	body, err := questionBody(to, req.Question)
	if err != nil {
		return comment.ID{}, questionFailure(err)
	}
	rec, err := e.comments.PostQuestionAsAgent(ctx, r, r.TaskID, body, to)
	if err != nil {
		return comment.ID{}, questionFailure(err)
	}
	return rec.Comment.ID, nil
}

// questionFailure は質問を書けなかったエラー err を、ErrNotFound なら ErrTaskUnavailable、ほかのドメインエラーなら
// toolInputError にする。それ以外(DB など)はそのまま返す(run は running のまま次の回に動かし直す)。
func questionFailure(err error) error {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return ErrTaskUnavailable
	case errors.Is(err, domain.ErrValidation), errors.Is(err, domain.ErrForbidden), errors.Is(err, domain.ErrConflict):
		return toolInputError{msg: "失敗しました: " + err.Error()}
	}
	return err
}

// questionAddressees は質問の宛先を、依頼者、担当者の人とチームの順に、重複を除いて返す。エージェントの担当者は含めない。
func questionAddressees(requester user.ID, assignees []task.Assignee) []mention.Mention {
	to := []mention.Mention{{Kind: mention.KindUser, ID: uuid.UUID(requester)}}
	for _, a := range assignees {
		m := mention.Mention{Kind: mention.Kind(a.Kind), ID: a.ID}
		if !m.Kind.IsAgent() && !slices.Contains(to, m) {
			to = append(to, m)
		}
	}
	return to
}

// questionBody は宛先 to のメンションと質問を空白でつないだコメントの本文。
func questionBody(to []mention.Mention, question string) (comment.Body, error) {
	var b strings.Builder
	for _, m := range to {
		fmt.Fprintf(&b, "<@%s:%s> ", m.Kind, m.ID)
	}
	b.WriteString(question)
	return comment.NewBody(b.String())
}
