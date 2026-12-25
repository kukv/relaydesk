package appagentrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	replyArrivedText    = "返事が届きました。続けて渡します。作業場所は消えているので、コードを扱うなら clone_repository(PR を直しているなら checkout_pull_request)からやり直してください。"
	replyArrivedSummary = "返事が届いた"
)

// countingDispatcher は Commented が呼ばれた回数を数える。デッドロックは InTx が再試行で隠すので、回数で見つける。
type countingDispatcher struct {
	*appagentrun.Dispatcher
	commented atomic.Int64
}

func (d *countingDispatcher) Commented(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment, o map[agent.ID]agentrun.Override) error {
	d.commented.Add(1)
	return d.Dispatcher.Commented(ctx, ps, by, t, c, o)
}

func mentionAgent(a agent.Agent) string {
	return "<@agent:" + uuid.UUID(a.ID).String() + "> "
}

func commentBody(t *testing.T, raw string) comment.Body {
	t.Helper()
	b, err := comment.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newAgent は e のワークスペースに e.agent とは別のエージェントを作る。
func (e *execEnv) newAgent(t *testing.T, name string) agent.Agent {
	t.Helper()
	n, _ := agent.NewName(name)
	dn, _ := user.NewDisplayName(name)
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: e.ws, Name: n, DisplayName: dn, Model: agent.DefaultModel}
	if err := e.agentRepo.Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	return a
}

// queueFor は alice の依頼で tk にエージェント a の run を立てる。
func (e *execEnv) queueFor(t *testing.T, tk task.Task, a agent.Agent) agentrun.ID {
	t.Helper()
	var id agentrun.ID
	err := e.tx.InTx(context.Background(), func(ctx context.Context) error {
		var err error
		id, _, err = e.runs.CreateOrAppend(ctx, agentrun.New(tk, a, e.alice.ID, agentrun.DefaultTokenLimit(), agentrun.Override{}),
			mentionAgent(a)+"直してください", e.alice.ID, agentrun.SourceComment)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// ask は run id を進め、calls の応答で確認待ちに入れて、待っている質問のコメントの ID を返す。
func (e *execEnv) ask(t *testing.T, id agentrun.ID, calls ...appagentrun.ToolCall) comment.ID {
	t.Helper()
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, calls...)}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, id)
	if !r.State.IsWaitingReply() {
		t.Fatalf("state = %s, want waiting_reply", r.State)
	}
	return r.ReplyWait.CommentID
}

// parkAsking は tk に e.agent の run を立て、1 つ質問させて、run と質問のコメントの ID を返す。
func (e *execEnv) parkAsking(t *testing.T, tk task.Task) (agentrun.ID, comment.ID) {
	t.Helper()
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	return id, e.ask(t, id, askQuestion("tu1", "どちらにしますか?"))
}

// post は by が tk に根のコメントを書き、その ID を返す。
func (e *execEnv) post(t *testing.T, by user.User, tk task.Task, raw string) comment.ID {
	t.Helper()
	rec, err := e.replyComments.Create(context.Background(), by.ID, e.ws, tk.ID, comment.ID{}, false, commentBody(t, raw), nil)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Comment.ID
}

// reply は by が tk のコメント parent に返信する。
func (e *execEnv) reply(t *testing.T, by user.User, tk task.Task, parent comment.ID, raw string) {
	t.Helper()
	if _, err := e.replyComments.Create(context.Background(), by.ID, e.ws, tk.ID, parent, true, commentBody(t, raw), nil); err != nil {
		t.Fatal(err)
	}
}

// pendingSources は run のまだ渡していない依頼の出どころを順に返す。
func (e *execEnv) pendingSources(t *testing.T, id agentrun.ID) []agentrun.Source {
	t.Helper()
	in, err := e.runs.PendingInputs(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out []agentrun.Source
	for _, x := range in {
		out = append(out, x.Source)
	}
	return out
}

// mustBeResumed は run が実行中に戻り、手 seq の質問 toolUseID の結果が 1 つ保存され、依頼が sources だけたまっていることを確かめる。
func (e *execEnv) mustBeResumed(t *testing.T, id agentrun.ID, seq int, toolUseID string, sources ...agentrun.Source) {
	t.Helper()
	if r := e.run(t, id); !r.State.IsRunning() || r.ReplyWait != (agentrun.ReplyWait{}) {
		t.Errorf("run = %+v, want running", r)
	}
	want := agentrun.ToolResult{
		RunID: id, StepSeq: seq, ToolUseID: toolUseID, Tool: "ask_question", Content: replyArrivedText, Summary: replyArrivedSummary,
	}
	if got := e.toolResults(t, id, seq); !slices.Equal(got, []agentrun.ToolResult{want}) {
		t.Errorf("tool results = %+v, want %+v", got, want)
	}
	if got := e.pendingSources(t, id); !slices.Equal(got, sources) {
		t.Errorf("pending inputs = %v, want %v", got, sources)
	}
}

// mustStillWait は run が確認待ちのままで、道具の結果も依頼も増えていないことを確かめる。
func (e *execEnv) mustStillWait(t *testing.T, id agentrun.ID) {
	t.Helper()
	r := e.run(t, id)
	if !r.State.IsWaitingReply() {
		t.Errorf("state = %s, want waiting_reply", r.State)
	}
	if got := e.toolResults(t, id, 1); len(got) != 0 {
		t.Errorf("tool results = %+v, want none", got)
	}
	if got := e.pendingSources(t, id); len(got) != 0 {
		t.Errorf("pending inputs = %v, want none", got)
	}
}

// runCount はタスク tk の run の数を返す(seedTrigger が足した run は数えない)。
func (e *execEnv) runCount(t *testing.T, tk task.Task) int64 {
	t.Helper()
	var n int64
	seeded := append([]uuid.UUID{uuid.Nil}, e.triggers...)
	if err := e.gdb.Table("agent_runs").Where("task_id = ? AND id NOT IN ?", uuid.UUID(tk.ID), seeded).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// inputCount は run の依頼(渡したものも含む)の数を返す。
func (e *execEnv) inputCount(t *testing.T, id agentrun.ID) int64 {
	t.Helper()
	var n int64
	if err := e.gdb.Table("agent_run_inputs").Where("run_id = ?", uuid.UUID(id)).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// race は a と b を同時に走らせ、両方の結果を返す。
func race(a, b func() error) (error, error) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	var errA, errB error
	wg.Go(func() { <-start; errA = a() })
	wg.Go(func() { <-start; errB = b() })
	close(start)
	wg.Wait()
	return errA, errB
}

// 依頼者でない人がメンションなしで質問に返信すると、run は実行中に戻る。同じ応答の残りの道具を動かしてから、質問の結果と
// 返信の本文を次の手で送る。
func TestReply_ResumesRun(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	q := e.ask(t, id, askQuestion("tu1", "どちらにしますか?"), readTask("tu2"))
	before := len(e.runEvents())

	e.reply(t, e.owner, tk, q, "空にしてください")

	e.mustBeResumed(t, id, 1, "tu1", agentrun.SourceReply)
	if got := e.runEvents()[before:]; !slices.Equal(got, []project.ID{tk.ProjectID}) {
		t.Errorf("events = %v, want 1 to the task's project", got)
	}
	tools := &beforeTools{Tools: e.tools}
	p := &fakeProvider{script: []scripted{{reply: endTurn(2, "直しました")}}}
	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tools.ran, []string{"read_task"}) {
		t.Errorf("tools run = %v, want only the rest of the turn", tools.ran)
	}
	calls := p.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	var turn struct {
		Texts   []string                 `json:"texts"`
		Results []appagentrun.ToolOutput `json:"results"`
	}
	if err := json.Unmarshal(calls[0].Messages[2], &turn); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ownerが質問に返信しました。\n\n---\n空にしてください\n---"}; !slices.Equal(turn.Texts, want) {
		t.Errorf("texts = %q, want %q", turn.Texts, want)
	}
	if len(turn.Results) != 2 || turn.Results[0] != (appagentrun.ToolOutput{ToolUseID: "tu1", Content: replyArrivedText}) || turn.Results[1].ToolUseID != "tu2" {
		t.Errorf("results = %+v, want the answer and read_task", turn.Results)
	}
	if r := e.run(t, id); !r.State.IsCompleted() || r.Requester != e.alice.ID {
		t.Errorf("run = %+v, want completed for alice", r)
	}
}

// 待った時間は 2 時間の上限に数えない。
func TestReply_AfterThreeHours(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id, q := e.parkAsking(t, tk)
	e.clock.Advance(3 * time.Hour)

	e.reply(t, e.owner, tk, q, "空にしてください")

	if r := e.run(t, id); r.Waited != 3*time.Hour {
		t.Errorf("waited = %s, want 3h", r.Waited)
	}
	if err := e.executor(&fakeProvider{script: []scripted{{reply: endTurn(2, "直しました")}}}, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("run = %+v, want completed", r)
	}
}

// 質問への返信でなくても、待っているエージェントへのメンションで再開する。
func TestReply_MentionElsewhereResumes(t *testing.T) {
	t.Run("別のスレッド", func(t *testing.T) {
		e := newExecEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		id, _ := e.parkAsking(t, tk)
		other := e.post(t, e.owner, tk, "別の話")
		e.reply(t, e.owner, tk, other, mentionAgent(e.agent)+"空にしてください")
		e.mustBeResumed(t, id, 1, "tu1", agentrun.SourceComment)
		if n := e.runCount(t, tk); n != 1 {
			t.Errorf("runs = %d, want 1", n)
		}
	})
	t.Run("タスクの本文", func(t *testing.T) {
		e := newExecEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		id, _ := e.parkAsking(t, tk)
		body, err := task.NewBody(mentionAgent(e.agent) + "空にしてください")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.replyTasks.Update(context.Background(), e.owner.ID, e.ws, tk.ID, apptask.Patch{Body: body, SetBody: true}); err != nil {
			t.Fatal(err)
		}
		e.mustBeResumed(t, id, 1, "tu1", agentrun.SourceTaskBody)
		if n := e.runCount(t, tk); n != 1 {
			t.Errorf("runs = %d, want 1", n)
		}
	})
}

// 返信が待っているエージェントのメンションを含んでも、依頼は 1 件だけ足す。
func TestReply_WithMentionAddsOneInput(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id, q := e.parkAsking(t, tk)
	e.reply(t, e.owner, tk, q, mentionAgent(e.agent)+"空にしてください")
	e.mustBeResumed(t, id, 1, "tu1", agentrun.SourceReply)
}

// 2 人が同時に返信しても、質問の結果は 1 つで、依頼は 2 件になる。
func TestReply_TwoReplies(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id, q := e.parkAsking(t, tk)
	create := func(by user.User, raw string) func() error {
		body := commentBody(t, raw)
		return func() error {
			_, err := e.replyComments.Create(context.Background(), by.ID, e.ws, tk.ID, q, true, body, nil)
			return err
		}
	}
	errA, errB := race(create(e.owner, "空にしてください"), create(e.alice, "断ってください"))
	if errA != nil || errB != nil {
		t.Fatalf("owner = %v, alice = %v", errA, errB)
	}
	e.mustBeResumed(t, id, 1, "tu1", agentrun.SourceReply, agentrun.SourceReply)
}

// 再開した後の前の質問への返信は、実行中なら依頼を足すだけで、次の質問を待っていれば再開する。
func TestReply_AfterResume(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id, first := e.parkAsking(t, tk)
	e.reply(t, e.owner, tk, first, "空にしてください")
	e.reply(t, e.owner, tk, first, "やはり断ってください")
	e.mustBeResumed(t, id, 1, "tu1", agentrun.SourceReply, agentrun.SourceReply)

	if second := e.ask(t, id, askQuestion("tu2", "文言はどうしますか?")); second == first {
		t.Fatal("the second question reused the first comment")
	}
	e.reply(t, e.owner, tk, first, "文言は任せます")
	e.mustBeResumed(t, id, 3, "tu2", agentrun.SourceReply)
}

func TestReply_DoesNotResume(t *testing.T) {
	ctx := context.Background()
	t.Run("確認待ち", func(t *testing.T) {
		e := newExecEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		otherTask := e.newTask(t, "OT", project.VisibilityPublic)
		id, q := e.parkAsking(t, tk)
		text := commentBody(t, mentionAgent(e.agent)+"進めてください")

		rule := uuid.New()
		if ok, err := e.replyComments.PostAutomation(ctx, e.ws, tk.ProjectID, rule, tk.ID, text); err != nil || !ok {
			t.Fatalf("rule comment = %v, %v", ok, err)
		}
		e.mustStillWait(t, id)

		other := e.newAgent(t, "other")
		ra := agentrun.New(tk, other, e.alice.ID, agentrun.DefaultTokenLimit(), agentrun.Override{})
		if _, err := e.replyComments.PostAsAgent(ctx, ra, tk.ID, text); err != nil {
			t.Fatal(err)
		}
		e.mustStillWait(t, id)

		e.reply(t, e.owner, tk, e.post(t, e.owner, tk, "別の話"), "進めてください")
		e.mustStillWait(t, id)

		// ここからは Service を通すと作れない組み合わせなので、Dispatcher を直接呼ぶ。
		byAgent, err := ra.Actor()
		if err != nil {
			t.Fatal(err)
		}
		human := activity.ByPrincipal(e.owner.ID.Principal())
		foreign := tk
		foreign.WorkspaceID = workspace.ID(uuid.New())
		for name, x := range map[string]struct {
			by activity.Actor
			t  task.Task
		}{
			"ルールの返信":       {activity.ByRule(rule), tk},
			"エージェントの返信":    {byAgent, tk},
			"別のタスクの返信":     {human, otherTask},
			"別のワークスペースの返信": {human, foreign},
		} {
			c := comment.Comment{
				ID: comment.NewID(), WorkspaceID: x.t.WorkspaceID, TaskID: x.t.ID, ParentID: q, HasParent: true,
				Author: e.owner.ID.Principal(), Body: commentBody(t, "進めてください"),
			}
			ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(x.t.WorkspaceID), e.owner.ID.Principal(), access.RoleMember), uuid.UUID(x.t.ProjectID), access.ProjectRoleParticipant)
			err := e.tx.InTx(ctx, func(ctx context.Context) error { return e.dispatcher.Commented(ctx, ps, x.by, x.t, c, nil) })
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			e.mustStillWait(t, id)
			if t.Failed() {
				t.Fatalf("%s で変わった", name)
			}
		}
	})
	t.Run("終わった run", func(t *testing.T) {
		e := newExecEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		id, q := e.parkAsking(t, tk)
		e.cancelRun(t, id)

		e.reply(t, e.owner, tk, q, "空にしてください")
		if runs, inputs := e.runCount(t, tk), e.inputCount(t, id); runs != 1 || inputs != 1 {
			t.Errorf("runs = %d, inputs = %d, want 1 and 1", runs, inputs)
		}

		e.reply(t, e.owner, tk, q, mentionAgent(e.agent)+"空にしてください")
		if runs, inputs := e.runCount(t, tk), e.inputCount(t, id); runs != 2 || inputs != 1 {
			t.Errorf("runs = %d, inputs = %d, want a new run and 1 input in the ended one", runs, inputs)
		}
		if r := e.run(t, id); !r.State.IsCanceled() {
			t.Errorf("state = %s, want canceled", r.State)
		}
		ready, err := e.runs.Ready(ctx, 10, 100)
		if err != nil || len(ready) != 1 {
			t.Fatalf("ready = %v, %v, want the new run", ready, err)
		}
		if got := e.pendingSources(t, ready[0]); !slices.Equal(got, []agentrun.Source{agentrun.SourceComment}) {
			t.Errorf("inputs of the new run = %v, want the mention", got)
		}
	})
}

// 動いている run は設定を変えられないので、指定つきのメンションは ErrConflict で断り、コメントも残さない。メンションの無い
// エージェントの指定は使わないので、返信は通る。
func TestReply_OverrideRejected(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id, q := e.parkAsking(t, tk)
	o := map[agent.ID]agentrun.Override{e.agent.ID: {Model: agent.ModelHaiku55}}
	body := commentBody(t, mentionAgent(e.agent)+"空にしてください")

	for _, hasParent := range []bool{true, false} {
		parent := q
		if !hasParent {
			parent = comment.ID{}
		}
		if _, err := e.replyComments.Create(ctx, e.owner.ID, e.ws, tk.ID, parent, hasParent, body, o); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("hasParent=%v: err = %v, want ErrConflict", hasParent, err)
		}
		e.mustStillWait(t, id)
		recsPage, err := e.comments.List(ctx, e.owner.ID, e.ws, tk.ID, appcomment.PageRequest{})
		recs := recsPage.Items
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) != 1 {
			t.Errorf("hasParent=%v: comments = %d, want only the question", hasParent, len(recs))
		}
	}

	if _, err := e.replyComments.Create(ctx, e.owner.ID, e.ws, tk.ID, q, true, commentBody(t, "空にしてください"), o); err != nil {
		t.Fatal(err)
	}
	e.mustBeResumed(t, id, 1, "tu1", agentrun.SourceReply)
}

// 2 つの run が待っていて、互いの質問に相手のメンションつきで同時に返信しても、run の行をエージェントの ID の昇順に
// 押さえるので待ち合わない。
func TestReply_CrossMentionsDoNotDeadlock(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	other := e.newAgent(t, "other")
	runA, runB := e.queue(t, tk, agentrun.DefaultTokenLimit()), e.queueFor(t, tk, other)
	create := func(by user.User, parent comment.ID, raw string) func() error {
		body := commentBody(t, raw)
		return func() error {
			_, err := e.replyComments.Create(context.Background(), by.ID, e.ws, tk.ID, parent, true, body, nil)
			return err
		}
	}
	for i := range 20 {
		qA, qB := e.ask(t, runA, askQuestion("tu1", "A の質問")), e.ask(t, runB, askQuestion("tu1", "B の質問"))
		before := e.dispatcher.commented.Load()
		errA, errB := race(
			create(e.owner, qA, mentionAgent(other)+"進めてください"),
			create(e.alice, qB, mentionAgent(e.agent)+"進めてください"),
		)
		if errA != nil || errB != nil {
			t.Fatalf("round %d: A = %v, B = %v", i, errA, errB)
		}
		if n := e.dispatcher.commented.Load() - before; n != 2 {
			t.Fatalf("round %d: Commented ran %d times, want 2 (a deadlock was retried)", i, n)
		}
		for _, id := range []agentrun.ID{runA, runB} {
			if r := e.run(t, id); !r.State.IsRunning() {
				t.Fatalf("round %d: state = %s, want running", i, r.State)
			}
			if got := e.pendingSources(t, id); len(got) != 2 {
				t.Fatalf("round %d: pending inputs = %v, want 2", i, got)
			}
		}
	}
}

// 待つ間にタスクを別のプロジェクトへ移しても再開し、合図は移した先のプロジェクトへ出る。
func TestReply_AfterTaskMoved(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	id, q := e.parkAsking(t, tk)
	if _, err := e.replyTasks.Move(context.Background(), e.owner.ID, e.ws, tk.ID, dest.ProjectID); err != nil {
		t.Fatal(err)
	}
	before := len(e.runEvents())

	e.reply(t, e.owner, tk, q, "空にしてください")

	e.mustBeResumed(t, id, 1, "tu1", agentrun.SourceReply)
	if got := e.runEvents()[before:]; !slices.Equal(got, []project.ID{dest.ProjectID}) {
		t.Errorf("events = %v, want 1 to the destination %v", got, dest.ProjectID)
	}
}

// 待つ間に依頼者が編集できなくなっていれば、ほかの人の返信で再開した run は、残りの道具を動かさずに理由を書いて終わる。
func TestReply_RequesterLostAccess(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id, q := e.parkAsking(t, tk)
	e.demote(t)
	e.reply(t, e.owner, tk, q, "空にしてください")

	p := &fakeProvider{}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonRequesterLostAccess {
		t.Errorf("run = %+v, want failed by requester_lost_access", r)
	}
	want := []string{
		e.mentionAlice() + "どちらにしますか?",
		e.mentionAlice() + "依頼した人がこのタスクを編集できなくなったため、作業を止めました。\n\n" + mentionUser(e.owner.ID) + pendingRequestText,
	}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
}

// removableSandbox は Sandbox の約束どおり、Remove した後の Exec を(消失ではなく)作業場所が無いものとして断る。
type removableSandbox struct {
	*gitSandbox
	alive bool
}

func (s *removableSandbox) Ensure(ctx context.Context, id agentrun.ID, image string) error {
	s.alive = true
	return s.gitSandbox.Ensure(ctx, id, image)
}

func (s *removableSandbox) Exec(ctx context.Context, id agentrun.ID, cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
	if !s.alive {
		return appagentrun.ExecResult{}, appagentrun.ErrNoSandbox
	}
	return s.gitSandbox.Exec(ctx, id, cmd)
}

func (s *removableSandbox) Fetch(ctx context.Context, id agentrun.ID, cmd appagentrun.FetchCommand) (appagentrun.ExecResult, error) {
	if !s.alive {
		return appagentrun.ExecResult{}, appagentrun.ErrNoSandbox
	}
	return s.gitSandbox.Fetch(ctx, id, cmd)
}

func (s *removableSandbox) Remove(context.Context, agentrun.ID) error {
	s.alive = false
	return nil
}

// 待ちに入るときに消した作業場所は、再開の後に clone で立て直せて、消えた回数に数えない。
func TestReply_SandboxRecreated(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	w := newGitWorld()
	base := w.commit(nil, map[string]*gitFile{"README.md": w.file("hello\n")}, "init\n")
	gh := &pushGitHub{
		world:    w,
		repos:    map[string]github.RepoInfo{"acme/api": {ID: 101, FullName: "acme/api", DefaultBranch: "main"}},
		branches: map[string]github.BranchInfo{"main": {Name: "main", HeadSHA: base, Classic: true}},
	}
	sb := &removableSandbox{gitSandbox: &gitSandbox{world: w, gh: gh, head: base, tracking: map[string]string{}}}
	sb.override = func(a []string) (appagentrun.ExecResult, bool) {
		if a[0] == "test" {
			return appagentrun.ExecResult{ExitCode: 1}, true // まだ clone していない
		}
		return appagentrun.ExecResult{}, a[0] == "git" && a[1] == "clone"
	}
	e.sandbox = sb
	tools := appagentrun.NewTools(appagentrun.ToolsDeps{
		Tasks: e.tasks, Comments: e.comments, Statuses: e.statuses, Scopes: e.workspaces, Names: e.names,
		Sandbox: sb, GitHub: gh, WorkRepos: fakeWorkRepos{{GitHubRepositoryID: 101, FullName: "acme/api", InstallationID: 42}},
		Runs: e.runs, DefaultImage: defaultImage, Tx: e.tx, TaskKeys: e.tasks,
	})
	clone := func(id string) appagentrun.ToolCall {
		return appagentrun.ToolCall{ID: id, Name: "clone_repository", Input: json.RawMessage(`{"repository":"acme/api"}`)}
	}
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, clone("tu1"))},
		{reply: toolUse(2, askQuestion("tu2", "どちらにしますか?"))},
		{reply: toolUse(3, runCommand("tu3"))},
		{reply: toolUse(4, clone("tu4"))},
		{reply: endTurn(5, "直しました")},
	}}
	x := e.executor(p, tools)
	if err := x.Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if sb.alive || len(sb.ensured) != 1 {
		t.Fatalf("alive = %v, ensured = %v, want the sandbox removed while waiting", sb.alive, sb.ensured)
	}
	e.reply(t, e.owner, tk, e.run(t, id).ReplyWait.CommentID, "空にしてください")
	if err := x.Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	if got := e.toolResults(t, id, 5); len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, "作業場所がまだありません") {
		t.Errorf("run_command result = %+v, want no sandbox", got)
	}
	if got := e.toolResults(t, id, 7); len(got) != 1 || got[0].IsError || len(sb.ensured) != 2 {
		t.Errorf("clone result = %+v, ensured = %v, want the sandbox recreated", got, sb.ensured)
	}
	if r := e.run(t, id); !r.State.IsCompleted() || r.SandboxLosses != 0 {
		t.Errorf("run = %+v, want completed without a sandbox loss", r)
	}
}
