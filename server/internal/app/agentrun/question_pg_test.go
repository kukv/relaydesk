package appagentrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func askQuestion(id, question string, options ...string) appagentrun.ToolCall {
	in, _ := json.Marshal(map[string]any{"question": question, "options": options})
	return appagentrun.ToolCall{ID: id, Name: "ask_question", Input: in}
}

// beforeTools は本物の道具を動かす前に before を呼び、動かした道具の名前を残す。
type beforeTools struct {
	*appagentrun.Tools
	before func(call appagentrun.ToolCall)
	ran    []string
}

func (b *beforeTools) Run(ctx context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
	b.ran = append(b.ran, call.Name)
	if b.before != nil {
		b.before(call)
	}
	return b.Tools.Run(ctx, r, call)
}

// newTeam は e のワークスペースにチームを作る。
func (e *execEnv) newTeam(t *testing.T, name string) team.ID {
	t.Helper()
	ctx := context.Background()
	scope, err := e.workspaces.Scope(ctx, e.owner.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	n, err := team.NewName(name)
	if err != nil {
		t.Fatal(err)
	}
	tm, err := team.Create(scope, n)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.NewTeamRepository(e.gdb).Create(ctx, tm); err != nil {
		t.Fatal(err)
	}
	return tm.ID
}

// assign は owner として tk の担当者を as にする。
func (e *execEnv) assign(t *testing.T, tk task.Task, as ...task.Assignee) {
	t.Helper()
	_, err := e.tasks.Update(context.Background(), e.owner.ID, e.ws, tk.ID, apptask.Patch{Fields: apptask.Fields{Assignees: as, SetAssignees: true}})
	if err != nil {
		t.Fatal(err)
	}
}

func (e *execEnv) taskView(t *testing.T, tk task.Task) apptask.TaskView {
	t.Helper()
	v, err := e.tasks.Get(context.Background(), e.owner.ID, e.ws, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// questionCount は保存された質問の数。
func (e *execEnv) questionCount(t *testing.T) int64 {
	t.Helper()
	var n int64
	if err := e.gdb.Table("agent_run_questions").Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// ask_question を呼ぶと、依頼者と担当者宛ての質問をコメントに書いて run を確認待ちにし、作業場所を消して止まる。残りの道具は
// 動かさず、もう一度 Run を呼んでも進まない。
func TestAskQuestion_ParksRun(t *testing.T) {
	logs := captureLogs(t)
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	devs := e.newTeam(t, "開発")
	e.assign(t, tk, task.Assignee{Kind: task.AssigneeTeam, ID: uuid.UUID(devs)})
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	removedInState := agentrun.State("")
	sb := &fakeSandbox{onRemove: func(id agentrun.ID) { removedInState = e.run(t, id).State }}
	e.sandbox = sb
	var before apptask.TaskView
	tools := &beforeTools{Tools: e.tools, before: func(appagentrun.ToolCall) { before = e.taskView(t, tk) }}
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, askQuestion("tu1", "どちらにしますか?", "空にする", "断る"), readTask("tu2"))}}}
	x := e.executor(p, tools)

	// 2 回目の Run は、LLM を呼ばず、質問も増やさない。
	for range 2 {
		if err := x.Run(ctx, id); err != nil {
			t.Fatal(err)
		}
	}

	if n := len(p.Calls()); n != 1 {
		t.Errorf("calls = %d, want 1", n)
	}
	if want := []string{"ask_question"}; !slices.Equal(tools.ran, want) {
		t.Errorf("tools run = %v, want %v", tools.ran, want)
	}
	want := []string{e.mentionAlice() + "<@team:" + uuid.UUID(devs).String() + "> どちらにしますか?"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Fatalf("comments = %q, want %q", got, want)
	}
	r := e.run(t, id)
	if !r.State.IsWaitingReply() || r.ReplyWait.StepSeq != 1 || r.ReplyWait.ToolUseID != "tu1" || !r.ReplyWait.Since.Equal(e.clock.Now()) {
		t.Errorf("run = %+v, want waiting_reply for tu1", r)
	}
	if r.SandboxLosses != 0 {
		t.Errorf("sandbox losses = %d, want 0", r.SandboxLosses)
	}
	recsPage, err := e.comments.List(ctx, e.owner.ID, e.ws, tk.ID, appcomment.PageRequest{})
	recs := recsPage.Items
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || r.ReplyWait.CommentID != recs[0].Comment.ID {
		t.Errorf("waiting comment = %v, want the question", r.ReplyWait.CommentID)
	}
	q, err := e.runs.QuestionByComment(ctx, e.ws, r.ReplyWait.CommentID)
	if err != nil {
		t.Fatal(err)
	}
	if q.RunID != id || q.AgentID != e.agent.ID || !slices.Equal(q.Options, []string{"空にする", "断る"}) {
		t.Errorf("question = %+v", q)
	}
	if n := e.questionCount(t); n != 1 {
		t.Errorf("questions = %d, want 1", n)
	}
	if res := e.toolResults(t, id, 1); len(res) != 0 {
		t.Errorf("tool results = %+v, want none until the reply", res)
	}
	if got := sb.Removed(); !slices.Equal(got, []agentrun.ID{id}) {
		t.Errorf("removed = %v, want the run's sandbox once", got)
	}
	if !removedInState.IsWaitingReply() {
		t.Errorf("state at the removal = %s, want waiting_reply (after the commit)", removedInState)
	}
	if got := e.taskView(t, tk).Task.StatusID; got != before.Task.StatusID {
		t.Errorf("status = %v, want %v", got, before.Task.StatusID)
	}
	if out := logs.String(); strings.Contains(out, "agent run stopped") {
		t.Errorf("logs = %q, want no failure for the question", out)
	}
	// 依頼者には、メンションではなく質問の通知が 1 件だけ届く。
	var kinds []string
	err = e.gdb.Table("notifications").Where("recipient_id = ? AND comment_id = ?", uuid.UUID(e.alice.ID), uuid.UUID(r.ReplyWait.CommentID)).
		Pluck("kind", &kinds).Error
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(kinds, []string{"agent_question"}) {
		t.Errorf("notifications = %v, want agent_question", kinds)
	}
}

// 依頼者が担当者でもあれば 1 度だけメンションし、エージェントの担当者はメンションしない。
func TestAskQuestion_AddresseesDeduplicated(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.assign(t, tk,
		task.Assignee{Kind: task.AssigneeAgent, ID: uuid.UUID(e.agent.ID)},
		task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.alice.ID)})
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, askQuestion("tu1", "どちらにしますか?"))}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got, want := e.agentComments(t, tk), []string{e.mentionAlice() + "どちらにしますか?"}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// 質問の前に追加の依頼が届いていたら、質問を出さずに、その依頼を次の手で渡す。
func TestAskQuestion_PendingInputWins(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	sb := &fakeSandbox{}
	e.sandbox = sb
	var atNextCall agentrun.State
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, askQuestion("tu1", "どちらにしますか?"))},
		{reply: endTurn(2, "直しました"), before: func() {
			atNextCall = e.run(t, id).State
			if got := sb.Removed(); len(got) != 0 {
				t.Errorf("removed = %v, want the sandbox kept", got)
			}
		}},
	}}
	tools := &beforeTools{Tools: e.tools, before: func(appagentrun.ToolCall) { e.appendInput(t, tk, "空にしてください") }}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if !atNextCall.IsRunning() {
		t.Errorf("state at the next call = %s, want running", atNextCall)
	}
	if got, want := e.agentComments(t, tk), []string{e.mentionAlice() + "直しました"}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if n := e.questionCount(t); n != 0 {
		t.Errorf("questions = %d, want 0", n)
	}
	const text = "追加の依頼が届いたので、質問を出しませんでした。続けて渡す依頼を読んで、まだ要るなら聞き直してください。"
	if res := e.toolResults(t, id, 1); len(res) != 1 || !res[0].IsError || res[0].Content != text {
		t.Errorf("tool results = %+v, want the error result", res)
	}
	calls := p.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	if last := string(calls[1].Messages[2]); !strings.Contains(last, "空にしてください") || !strings.Contains(last, text) {
		t.Errorf("last message = %s, want the request with the result", last)
	}
}

// メンションを足してコメントの上限を超える質問は書かず、is_error の結果にして続ける。
func TestAskQuestion_TooLong(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, askQuestion("tu1", strings.Repeat("あ", comment.MaxBodyLength)))},
		{reply: endTurn(2, "直しました")},
	}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got, want := e.agentComments(t, tk), []string{e.mentionAlice() + "直しました"}; !slices.Equal(got, want) {
		t.Errorf("comments = %d, want only the end comment", len(got))
	}
	if res := e.toolResults(t, id, 1); len(res) != 1 || !res[0].IsError || !strings.Contains(res[0].Content, "must be at most 20000 characters") {
		t.Errorf("tool results = %+v, want 1 error result of the length", res)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// 確認待ちに入ると push の権利を手放し、同じタスクの別の run が取れる。
func TestAskQuestion_ReleasesPush(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	name, _ := agent.NewName("other")
	dn, _ := user.NewDisplayName("Other")
	other := agent.Agent{ID: agent.NewID(), WorkspaceID: e.ws, Name: name, DisplayName: dn, Model: agent.DefaultModel}
	if err := e.agentRepo.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	claim := func(id agentrun.ID) error {
		return e.tx.InTx(ctx, func(ctx context.Context) error {
			if _, err := e.runs.FindForUpdate(ctx, id); err != nil {
				return err
			}
			return e.runs.ClaimPush(ctx, tk.ID, id)
		})
	}
	var otherID agentrun.ID
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		otherID, _, err = e.runs.CreateOrAppend(ctx, agentrun.New(tk, other, e.alice.ID, agentrun.DefaultTokenLimit(), agentrun.Override{}), "x", e.alice.ID, agentrun.SourceComment)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, askQuestion("tu1", "どちらにしますか?")), before: func() {
		if err := claim(id); err != nil {
			t.Error(err)
		}
		if err := claim(otherID); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("claim while running: err = %v, want ErrConflict", err)
		}
	}}}}

	if err := e.executor(p, e.tools).Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := claim(otherID); err != nil {
		t.Errorf("claim while the first run waits: %v", err)
	}
}

// 質問の前に中止された run は、コメントも質問も残さない。
func TestAskQuestion_CanceledRun(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, askQuestion("tu1", "どちらにしますか?"))}}}
	tools := &beforeTools{Tools: e.tools, before: func(appagentrun.ToolCall) { e.cancelRun(t, id) }}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got := e.agentComments(t, tk); len(got) != 0 {
		t.Errorf("comments = %q, want none", got)
	}
	if n := e.questionCount(t); n != 0 {
		t.Errorf("questions = %d, want 0", n)
	}
	if r := e.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonCanceledByUser {
		t.Errorf("run = %+v, want canceled by the user", r)
	}
}

// 質問の前にタスクが消されたら、run を task_unavailable で中止にする。
func TestAskQuestion_TaskDeleted(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, askQuestion("tu1", "どちらにしますか?"))}}}
	tools := &beforeTools{Tools: e.tools, before: func(appagentrun.ToolCall) {
		if err := e.tasks.Delete(context.Background(), e.owner.ID, e.ws, tk.ID); err != nil {
			t.Error(err)
		}
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if res := e.toolResults(t, id, 1); len(res) != 0 {
		t.Errorf("tool results = %+v, want none", res)
	}
	if r := e.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonTaskUnavailable {
		t.Errorf("run = %+v, want canceled by task_unavailable", r)
	}
}
