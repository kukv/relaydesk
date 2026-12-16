package appagentrun

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
)

const toolProposeSubtasks = "propose_subtasks"

// pendingInputProposalText は、追加の依頼が届いていて提案を出さなかった propose_subtasks の結果の文。
const pendingInputProposalText = "追加の依頼が届いたので、提案を出しませんでした。続けて渡す依頼を読んで、まだ要るなら提案し直してください。"

// proposalOnChildText は、子タスクの上で提案した propose_subtasks の結果の文(子タスクは 1 段だけ)。
const proposalOnChildText = "このタスクは子タスクなので、これ以上は分けられません。この子タスクの分だけを実装してください。"

// proposalReplyText は、返事で再開した propose_subtasks の結果の文。返事は承認ではない(承認はボタンだけ)。
const proposalReplyText = "提案は承認されていません。続けて渡す返事を読んでください。分け方を直すなら propose_subtasks で出し直してください。承認だけの返事なら、承認はボタンでしかできないことを reason に書いて、同じ提案を出し直してください。分けずに実装するよう頼まれたら従ってください。作業場所は消えているので、コードを扱うなら clone_repository からやり直してください。"

func proposeSubtasksSpec() ToolSpec {
	return ToolSpec{
		Name:        toolProposeSubtasks,
		Description: "依頼されたタスクを子タスクに分ける案を、依頼者と担当者にコメントで出して、承認か返信を待つ。この道具は子タスクを作らない(人が承認したときにできる)。返事が来るまで止まり、続きから動く。宛先のメンションは自動で付く。子タスクの上では使えない。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"reason": map[string]any{"type": "string", "description": "分ける理由(Markdown。空にできない。メンションは書けない。番号つきの一覧・コードブロック・HTML は書かない)"},
				"subtasks": map[string]any{
					"type":        "array",
					"description": "子タスク。着手する順に 2〜10 個",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"title": map[string]any{"type": "string", "description": "タイトル。1〜200 文字の 1 行。メンションは書けない"},
							"body":  map[string]any{"type": "string", "description": "本文(Markdown)。1〜10,000 文字。それだけを読んで着手できるように書く。メンションは書けない"},
							"after": map[string]any{
								"type": "array", "items": map[string]any{"type": "integer"},
								"description": "先に終える子タスクの番号(1 から)。自分より小さい番号だけで、重複なし。無ければ省く",
							},
						},
						"required":             []string{"title", "body"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"reason", "subtasks"},
			"additionalProperties": false,
		},
		EditOnly: true,
	}
}

type proposeSubtasksInput struct {
	Reason   string `json:"reason"`
	Subtasks []struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		After []int  `json:"after"`
	} `json:"subtasks"`
}

// proposeSubtasks は入力を確かめて、提案の *ReplyWaitRequest を返す。使えない入力ならそのエラーを返す。
func proposeSubtasks(input json.RawMessage) error {
	var in proposeSubtasksInput
	if err := decodeInput(input, &in); err != nil {
		return err
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return toolInputError{msg: "reason が要ります"}
	}
	if len(mention.Parse(reason)) > 0 {
		return toolInputError{msg: "reason にメンションは書けません"}
	}
	raw := make([]agentrun.ProposedSubtaskInput, 0, len(in.Subtasks))
	for _, s := range in.Subtasks {
		raw = append(raw, agentrun.ProposedSubtaskInput{Title: s.Title, Body: s.Body, After: s.After})
	}
	subs, err := agentrun.NewProposedSubtasks(raw)
	if err != nil {
		return err
	}
	return &ReplyWaitRequest{Question: proposalText(reason, subs), Subtasks: subs}
}

// proposalText は提案のコメントの本文(宛先を除く)。説明 reason の後に、子タスク subs を番号付きの一覧にする。
func proposalText(reason string, subs []agentrun.ProposedSubtask) string {
	var b strings.Builder
	b.WriteString(reason)
	b.WriteString("\n")
	for i, s := range subs {
		fmt.Fprintf(&b, "\n%d. %s", i+1, escapeMarkdown(s.Title.String()))
		if len(s.After) > 0 {
			after := make([]string, 0, len(s.After))
			for _, n := range s.After {
				after = append(after, strconv.Itoa(n))
			}
			fmt.Fprintf(&b, "(%s の後)", strings.Join(after, "、"))
		}
	}
	return b.String()
}

// markdownPunctuation は Markdown で前に \ を付けて打ち消せる文字(ASCII の記号のすべて)。
var markdownPunctuation = regexp.MustCompile(`[!-/:-@\[-\x60{-~]`)

// escapeMarkdown は 1 行の文 s が、Markdown でも書いたままの文として出るようにする。
func escapeMarkdown(s string) string {
	return markdownPunctuation.ReplaceAllString(s, `\$0`)
}
