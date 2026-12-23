package appagentrun_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

type subtaskInput struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	After []int  `json:"after,omitempty"`
}

func proposeSubtasks(id, reason string, subs ...subtaskInput) appagentrun.ToolCall {
	in, _ := json.Marshal(map[string]any{"reason": reason, "subtasks": subs})
	return appagentrun.ToolCall{ID: id, Name: "propose_subtasks", Input: in}
}

// threeSubtasks は API・画面・データの移行に分ける提案の子タスク。
func threeSubtasks() []subtaskInput {
	return []subtaskInput{
		{Title: "API に項目を足す", Body: "API の本文"},
		{Title: "画面に出す", Body: "画面の本文", After: []int{1}},
		{Title: "既存データを移す", Body: "移行の本文", After: []int{2, 1}},
	}
}

// mustHaveNoSubtasks は子タスクが 1 つもできていないことを確かめる。
func (e *execEnv) mustHaveNoSubtasks(t *testing.T) {
	t.Helper()
	var n int64
	if err := e.gdb.Table("tasks").Where("parent_id IS NOT NULL").Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("subtasks = %d, want none before the approval", n)
	}
}

// mustReject は call を出した run が、コメントも質問も残さず、次の手の時点で実行中のまま、is_error の結果を受け取ることを
// 確かめて、その結果の文を返す。before は道具を動かす前に呼ぶ(nil なら何もしない)。
func (e *execEnv) mustReject(t *testing.T, tk task.Task, call appagentrun.ToolCall, before func()) string {
	t.Helper()
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	var atNextCall agentrun.State
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, call)},
		{reply: endTurn(2, "直しました"), before: func() { atNextCall = e.run(t, id).State }},
	}}
	tools := &beforeTools{Tools: e.tools, before: func(appagentrun.ToolCall) {
		if before != nil {
			before()
		}
	}}
	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if !atNextCall.IsRunning() {
		t.Errorf("state at the next call = %s, want running", atNextCall)
	}
	if got, want := e.agentComments(t, tk), []string{e.mentionAlice() + "直しました"}; !slices.Equal(got, want) {
		t.Errorf("comments = %d, want only the end comment", len(got))
	}
	if n := e.questionCount(t); n != 0 {
		t.Errorf("questions = %d, want 0", n)
	}
	res := e.toolResults(t, id, 1)
	if len(res) != 1 || !res[0].IsError {
		t.Fatalf("tool results = %+v, want 1 error result", res)
	}
	return res[0].Content
}

// propose_subtasks を呼ぶと、説明と番号付きの子タスクをコメントに書いて run を確認待ちにする。子タスクは作らない。
func TestPropose_ParksRun(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())

	c := e.ask(t, id, proposeSubtasks("tu1", "別々にレビューできるので分けます。", threeSubtasks()...))

	want := e.mentionAlice() + "別々にレビューできるので分けます。\n\n" +
		"1. API に項目を足す\n2. 画面に出す(1 の後)\n3. 既存データを移す(1、2 の後)"
	if got := e.agentComments(t, tk); !slices.Equal(got, []string{want}) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	recsPage, err := e.comments.List(ctx, e.owner.ID, e.ws, tk.ID, appcomment.PageRequest{})
	recs := recsPage.Items
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Comment.ID != c {
		t.Errorf("waiting comment = %v, want the proposal", c)
	}
	q, err := e.runs.QuestionByComment(ctx, e.ws, c)
	if err != nil {
		t.Fatal(err)
	}
	wantSubs := []agentrun.ProposedSubtask{
		{Title: mustTitle(t, "API に項目を足す"), Body: mustBody(t, "API の本文")},
		{Title: mustTitle(t, "画面に出す"), Body: mustBody(t, "画面の本文"), After: []int{1}},
		{Title: mustTitle(t, "既存データを移す"), Body: mustBody(t, "移行の本文"), After: []int{1, 2}},
	}
	if q.RunID != id || q.AgentID != e.agent.ID || len(q.Options) != 0 || !reflect.DeepEqual(q.Subtasks, wantSubs) {
		t.Errorf("question = %+v, want the 3 subtasks", q)
	}
	e.mustHaveNoSubtasks(t)
	if res := e.toolResults(t, id, 1); len(res) != 0 {
		t.Errorf("tool results = %+v, want none until the reply", res)
	}
	var kinds []string
	err = e.gdb.Table("notifications").Where("recipient_id = ? AND comment_id = ?", uuid.UUID(e.alice.ID), uuid.UUID(c)).
		Pluck("kind", &kinds).Error
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(kinds, []string{"agent_question"}) {
		t.Errorf("notifications = %v, want agent_question", kinds)
	}
}

// タイトルはただの文として出るように Markdown の記号を打ち消してコメントに書き、記録には元のまま残す。
func TestPropose_EscapesTitles(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	titles := []string{"List<T> の foo_bar_ を直す", "[a](b) `c` *d* ~e~ |f| &amp; \\", "# 見出し", "1. 番号", "- 箇条書き"}
	escaped := []string{`List\<T\> の foo\_bar\_ を直す`, "\\[a\\]\\(b\\) \\`c\\` \\*d\\* \\~e\\~ \\|f\\| \\&amp\\; \\\\", `\# 見出し`, `1\. 番号`, `\- 箇条書き`}
	var subs []subtaskInput
	for _, title := range titles {
		subs = append(subs, subtaskInput{Title: title, Body: "本文"})
	}

	c := e.ask(t, id, proposeSubtasks("tu1", "分けます。", subs...))

	var want strings.Builder
	want.WriteString(e.mentionAlice() + "分けます。\n")
	for i, s := range escaped {
		want.WriteString("\n" + string(rune('1'+i)) + ". " + s)
	}
	if got := e.agentComments(t, tk); !slices.Equal(got, []string{want.String()}) {
		t.Errorf("comments = %q, want %q", got, want.String())
	}
	q, err := e.runs.QuestionByComment(context.Background(), e.ws, c)
	if err != nil {
		t.Fatal(err)
	}
	var saved []string
	for _, s := range q.Subtasks {
		saved = append(saved, s.Title.String())
	}
	if !slices.Equal(saved, titles) {
		t.Errorf("saved titles = %q, want %q", saved, titles)
	}
}

// 子タスクはさらに分けられないので、子タスクの run の提案は断る。質問は子タスクの上でもできる。
func TestPropose_OnChildTask(t *testing.T) {
	e := newExecEnv(t)
	parent := e.newTask(t, "TM", project.VisibilityPublic)
	v, err := e.tasks.Create(context.Background(), e.owner.ID, e.ws, parent.ProjectID,
		apptask.NewTask{Title: mustTitle(t, "子"), Parent: parent.ID, HasParent: true})
	if err != nil {
		t.Fatal(err)
	}

	got := e.mustReject(t, v.Task, proposeSubtasks("tu1", "分けます。", threeSubtasks()...), nil)

	if want := "このタスクは子タスクなので、これ以上は分けられません。この子タスクの分だけを実装してください。"; got != want {
		t.Errorf("result = %q, want %q", got, want)
	}
	e.parkAsking(t, v.Task)
}

// 組み立てた本文がコメントの上限を超える提案は書かず、is_error の結果にして続ける。
func TestPropose_TooLong(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)

	got := e.mustReject(t, tk, proposeSubtasks("tu1", strings.Repeat("あ", comment.MaxBodyLength-10), threeSubtasks()...), nil)

	if !strings.Contains(got, "must be at most 20000 characters") {
		t.Errorf("result = %q, want the length error", got)
	}
}

// 提案の前に追加の依頼が届いていたら、提案を出さずに続ける。
func TestPropose_PendingInputWins(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)

	got := e.mustReject(t, tk, proposeSubtasks("tu1", "分けます。", threeSubtasks()...), func() { e.appendInput(t, tk, "分けないでください") })

	if want := "追加の依頼が届いたので、提案を出しませんでした。続けて渡す依頼を読んで、まだ要るなら提案し直してください。"; got != want {
		t.Errorf("result = %q, want %q", got, want)
	}
}

// 提案に返信すると、承認されていないことを結果にして再開する。返信では子タスクはできない。出し直した提案だけが返事を待つ。
func TestPropose_ReplyResumes(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	first := e.ask(t, id, proposeSubtasks("tu1", "分けます。", threeSubtasks()...))

	e.reply(t, e.owner, tk, first, "OK です")

	if r := e.run(t, id); !r.State.IsRunning() {
		t.Errorf("state = %s, want running", r.State)
	}
	want := agentrun.ToolResult{
		RunID: id, StepSeq: 1, ToolUseID: "tu1", Tool: "propose_subtasks", Summary: "返事が届いた",
		Content: "提案は承認されていません。続けて渡す返事を読んでください。分け方を直すなら propose_subtasks で出し直してください。承認だけの返事なら、承認はボタンでしかできないことを reason に書いて、同じ提案を出し直してください。分けずに実装するよう頼まれたら従ってください。作業場所は消えているので、コードを扱うなら clone_repository からやり直してください。",
	}
	if got := e.toolResults(t, id, 1); !slices.Equal(got, []agentrun.ToolResult{want}) {
		t.Errorf("tool results = %+v, want %+v", got, want)
	}
	if got := e.pendingSources(t, id); !slices.Equal(got, []agentrun.Source{agentrun.SourceReply}) {
		t.Errorf("pending inputs = %v, want the reply", got)
	}
	e.mustHaveNoSubtasks(t)

	second := e.ask(t, id, proposeSubtasks("tu2", "承認はボタンでお願いします。", threeSubtasks()...))
	if r := e.run(t, id); r.AwaitsReplyTo(first) || !r.AwaitsReplyTo(second) {
		t.Errorf("waiting for %v, want only the second proposal %v", r.ReplyWait.CommentID, second)
	}
}
