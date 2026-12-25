package appagentrun_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// subtask は by が parent の子タスクを作る。
func (e *execEnv) subtask(t *testing.T, by user.User, parent task.Task, title string) task.Task {
	t.Helper()
	tt, err := task.NewTitle(title)
	if err != nil {
		t.Fatal(err)
	}
	v, err := e.tasks.Create(context.Background(), by.ID, e.ws, parent.ProjectID, apptask.NewTask{Title: tt, Parent: parent.ID, HasParent: true})
	if err != nil {
		t.Fatal(err)
	}
	return v.Task
}

// block は blocker が blocked をブロックする関連を足す。
func (e *execEnv) block(t *testing.T, blocker, blocked task.Task) task.Relation {
	t.Helper()
	r, err := e.tasks.AddRelation(context.Background(), e.owner.ID, e.ws, blocker.ID, blocked.ID, task.RelationBlocks)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// setCategory は tk のステータスを分類 c の既定のものにし、そのステータスを返す。
func (e *execEnv) setCategory(t *testing.T, tk task.Task, c status.Category) status.Status {
	t.Helper()
	ctx := context.Background()
	scope, err := e.workspaces.Scope(ctx, e.owner.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	set, err := e.statuses.LoadSet(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	st := set.DefaultOf(c)
	if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, apptask.Patch{Fields: apptask.Fields{Status: st.ID, SetStatus: true}}); err != nil {
		t.Fatal(err)
	}
	return st
}

// mustBeBlocked は run id を進め、モデルを呼ばずに blocked の中止で終わることを確かめる。
func (e *execEnv) mustBeBlocked(t *testing.T, id agentrun.ID) {
	t.Helper()
	p := &fakeProvider{}
	tools := &beforeTools{Tools: e.tools}
	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonBlocked {
		t.Errorf("run = %+v, want canceled by blocked", r)
	}
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
	// 作業場所は道具だけが立てる。
	if len(tools.ran) != 0 {
		t.Errorf("tools run = %v, want none", tools.ran)
	}
	if got := e.steps(t, id); len(got) != 0 {
		t.Errorf("steps = %d, want 0", len(got))
	}
}

// mustComplete は run id を進め、モデルが 1 回呼ばれて完了することを確かめる。
func (e *execEnv) mustComplete(t *testing.T, id agentrun.ID) {
	t.Helper()
	p := &fakeProvider{script: []scripted{{reply: endTurn(9, "直しました")}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("run = %+v, want completed", r)
	}
	if n := len(p.Calls()); n != 1 {
		t.Errorf("calls = %d, want 1", n)
	}
}

// 前提が終わっていない子タスクには着手せず、残っている前提を 1 回だけコメントして中止で終える。
func TestExecutor_Blocked(t *testing.T) {
	e := newExecEnv(t)
	parent := e.newTask(t, "TM", project.VisibilityPublic)
	blocker := e.subtask(t, e.owner, parent, "API に項目を足す")
	child := e.subtask(t, e.owner, parent, "画面に出す")
	st := e.setCategory(t, blocker, status.CategoryNotStarted)
	e.block(t, blocker, child)
	before := e.taskView(t, child).Task
	id := e.queue(t, child, agentrun.DefaultTokenLimit())
	if got := e.appendInput(t, child, "急ぎでお願いします"); got != id {
		t.Fatalf("appended to %v, want %v", got, id)
	}

	e.mustBeBlocked(t, id)

	if n := e.monthlyUsage(t); n != 0 {
		t.Errorf("monthly usage = %d, want 0", n)
	}
	if after := e.taskView(t, child).Task; after.StatusID != before.StatusID || !slices.Equal(after.Assignees, before.Assignees) {
		t.Errorf("task = %+v, want the status and the assignees unchanged from %+v", after, before)
	}
	want := []string{e.mentionAlice() + "前提のタスクが終わっていないので、着手していません。\n\n" +
		"- " + e.taskView(t, blocker).Key.String() + " API に項目を足す(" + st.Name.String() + ")\n\n" +
		"すべて完了したら、もう一度メンションしてください。\n" +
		"質問や調査だけなら、Explore モードで頼めます。"}
	if got := e.agentComments(t, child); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// ほかのプロジェクトの前提は(エージェントに見えても)件数だけを出す。キャンセルされた前提があれば、見直すよう書き足す。
func TestExecutor_BlockedOthersAndCanceled(t *testing.T) {
	e := newExecEnv(t)
	parent := e.newTask(t, "TM", project.VisibilityPublic)
	canceled := e.subtask(t, e.owner, parent, "やめた前提")
	child := e.subtask(t, e.owner, parent, "画面に出す")
	st := e.setCategory(t, canceled, status.CategoryCanceled)
	other := e.newTask(t, "OTHER", project.VisibilityPublic)
	e.block(t, canceled, child)
	e.block(t, other, child)

	e.mustBeBlocked(t, e.queue(t, child, agentrun.DefaultTokenLimit()))

	want := []string{e.mentionAlice() + "前提のタスクが終わっていないので、着手していません。\n\n" +
		"- " + e.taskView(t, canceled).Key.String() + " やめた前提(" + st.Name.String() + ")\n" +
		"- ほかのプロジェクトのタスク 1 件\n\n" +
		"すべて完了したら、もう一度メンションしてください。キャンセルされた前提は、関連を外すか見直してください。\n" +
		"質問や調査だけなら、Explore モードで頼めます。"}
	got := e.agentComments(t, child)
	if !slices.Equal(got, want) {
		t.Fatalf("comments = %q, want %q", got, want)
	}
	if v := e.taskView(t, other); strings.Contains(got[0], v.Key.String()) || strings.Contains(got[0], v.Task.Title.String()) {
		t.Errorf("comment = %q, want neither the key nor the title of the other project's task", got[0])
	}
}

// 前提のタイトルとステータスの名前は書いたままの文として出し、メンションや装飾にしない。
func TestExecutor_BlockedEscapesTitle(t *testing.T) {
	e := newExecEnv(t)
	parent := e.newTask(t, "TM", project.VisibilityPublic)
	owner := uuid.UUID(e.owner.ID).String()
	blocker := e.subtask(t, e.alice, parent, "List<T> <@user:"+owner+">")
	// 作った人は購読者になりコメントの通知が届くので、owner ではなく alice が作る。
	child := e.subtask(t, e.alice, parent, "画面に出す")
	st := e.setCategory(t, blocker, status.CategoryNotStarted)
	if err := e.gdb.Table("statuses").Where("id = ?", uuid.UUID(st.ID)).Update("name", "*Todo*").Error; err != nil {
		t.Fatal(err)
	}
	e.block(t, blocker, child)

	e.mustBeBlocked(t, e.queue(t, child, agentrun.DefaultTokenLimit()))

	got := e.agentComments(t, child)
	if len(got) != 1 {
		t.Fatalf("comments = %q, want 1", got)
	}
	line := "- " + e.taskView(t, blocker).Key.String() + ` List\<T\> \<\@user\:` + strings.ReplaceAll(owner, "-", `\-`) + `\>(\*Todo\*)` + "\n"
	if !strings.Contains(got[0], line) {
		t.Errorf("comment = %q, want the line %q", got[0], line)
	}
	if ms, want := mention.Parse(got[0]), []mention.Mention{{Kind: mention.KindUser, ID: uuid.UUID(e.alice.ID)}}; !slices.Equal(ms, want) {
		t.Errorf("mentions = %v, want only alice", ms)
	}
	var n int64
	if err := e.gdb.Table("notifications").Where("recipient_id = ?", uuid.UUID(e.owner.ID)).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("notifications to owner = %d, want 0", n)
	}
}

// 予算を使い切っていても、前提が残っていることを先に伝える。
func TestExecutor_BlockedBeforeBudget(t *testing.T) {
	e := newExecEnv(t)
	parent := e.newTask(t, "TM", project.VisibilityPublic)
	blocker, child := e.subtask(t, e.owner, parent, "前提"), e.subtask(t, e.owner, parent, "画面に出す")
	e.block(t, blocker, child)
	e.setBudget(t, 1_000_000, 1_000_000)

	e.mustBeBlocked(t, e.queue(t, child, agentrun.DefaultTokenLimit()))
}

// Explore は書き込まないので、前提が残っていても動く。
func TestExecutor_BlockedExplore(t *testing.T) {
	e := newExecEnv(t)
	parent := e.newTask(t, "TM", project.VisibilityPublic)
	blocker, child := e.subtask(t, e.owner, parent, "前提"), e.subtask(t, e.owner, parent, "画面に出す")
	e.block(t, blocker, child)

	e.mustComplete(t, e.queueWith(t, child, agentrun.DefaultTokenLimit(), agentrun.Override{Mode: agentrun.ModeExplore}))
}

// 前提が無くなれば、頼み直した run は着手する。
func TestExecutor_BlockedThenReleased(t *testing.T) {
	t.Run("互いのブロックの片方を外す", func(t *testing.T) {
		e := newExecEnv(t)
		parent := e.newTask(t, "TM", project.VisibilityPublic)
		a, b := e.subtask(t, e.owner, parent, "A"), e.subtask(t, e.owner, parent, "B")
		e.block(t, a, b)
		rel := e.block(t, b, a)
		e.mustBeBlocked(t, e.queue(t, a, agentrun.DefaultTokenLimit()))
		e.mustBeBlocked(t, e.queue(t, b, agentrun.DefaultTokenLimit()))

		if err := e.tasks.RemoveRelation(context.Background(), e.owner.ID, e.ws, a.ID, rel.ID); err != nil {
			t.Fatal(err)
		}
		e.mustComplete(t, e.queue(t, a, agentrun.DefaultTokenLimit()))
	})
	t.Run("前提を完了にする", func(t *testing.T) {
		e := newExecEnv(t)
		parent := e.newTask(t, "TM", project.VisibilityPublic)
		blocker, child := e.subtask(t, e.owner, parent, "前提"), e.subtask(t, e.owner, parent, "画面に出す")
		e.block(t, blocker, child)
		e.mustBeBlocked(t, e.queue(t, child, agentrun.DefaultTokenLimit()))

		e.setCategory(t, blocker, status.CategoryDone)
		e.mustComplete(t, e.queue(t, child, agentrun.DefaultTokenLimit()))
	})
}

// 前提を見るのは始めるときだけ。動き始めた run は、後から前提が足されても止めない。
func TestExecutor_BlockerAddedMidRun(t *testing.T) {
	t.Run("実行中", func(t *testing.T) {
		e := newExecEnv(t)
		parent := e.newTask(t, "TM", project.VisibilityPublic)
		blocker, child := e.subtask(t, e.owner, parent, "前提"), e.subtask(t, e.owner, parent, "画面に出す")
		id := e.queue(t, child, agentrun.DefaultTokenLimit())
		p := &fakeProvider{script: []scripted{
			{reply: toolUse(1, readTask("tu1")), before: func() { e.block(t, blocker, child) }},
			{reply: endTurn(2, "直しました")},
		}}
		if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if r := e.run(t, id); !r.State.IsCompleted() {
			t.Errorf("run = %+v, want completed", r)
		}
	})
	t.Run("確認待ち", func(t *testing.T) {
		e := newExecEnv(t)
		parent := e.newTask(t, "TM", project.VisibilityPublic)
		blocker, child := e.subtask(t, e.owner, parent, "前提"), e.subtask(t, e.owner, parent, "画面に出す")
		id, question := e.parkAsking(t, child)
		e.block(t, blocker, child)
		e.reply(t, e.alice, child, question, "空にしてください")

		e.mustComplete(t, id)
	})
}

// 待機の間にエージェントが非公開プロジェクトから外されていたら、前提を読めないことをエラーにせず task_unavailable で終える。
func TestExecutor_BlockedCheckTaskUnavailable(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	parent := e.newTask(t, "PR", project.VisibilityPrivate)
	for _, x := range []project.Participant{e.aliceParticipant(), e.agentParticipant()} {
		if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, parent.ProjectID, x); err != nil {
			t.Fatal(err)
		}
	}
	blocker, child := e.subtask(t, e.owner, parent, "前提"), e.subtask(t, e.owner, parent, "画面に出す")
	e.block(t, blocker, child)
	id := e.queue(t, child, agentrun.DefaultTokenLimit())
	if err := e.projects.RemoveParticipant(ctx, e.owner.ID, e.ws, parent.ProjectID, e.agentParticipant()); err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{}

	if err := e.executor(p, e.tools).Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonTaskUnavailable {
		t.Errorf("run = %+v, want canceled by task_unavailable", r)
	}
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
	if got := e.agentComments(t, child); len(got) != 0 {
		t.Errorf("comments = %q, want none", got)
	}
}
