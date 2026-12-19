package appagentrun_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

const (
	// handedBackNote は人に戻したときの終わりのコメントの末尾の文。
	handedBackNote = "自動の修正を終えて、このタスクを人に戻しました。続けるときは、エージェントをメンションしてください。"
	// reviewedNote は自動化の run が始めた流れのレビューが通ったときの終わりのコメントの末尾の文。
	reviewedNote = "自動の修正とレビューが済みました。マージするかは人が決めてください。"
	// tooLargeNote は自動化の run が始めた流れで、PR が大きすぎてレビューしなかったときの終わりのコメントの末尾の文。
	tooLargeNote = "自動の修正では CI が通りましたが、変更が自動レビューの上限を超えたので、レビューしていません。今の PR の CI を確かめてから、レビューとマージは人がしてください。"
	// mergeNote は自動化の run が CI を通して完了したのに、自動のレビューに回らないときの終わりのコメントの末尾の文。
	mergeNote = "自動の修正で CI が通りました。自動のレビューはしていないので、レビューとマージは人がしてください。"
)

// mentionUser は本文の先頭に付く利用者 u のメンション。
func mentionUser(u user.ID) string {
	return "<@user:" + uuid.UUID(u).String() + "> "
}

// enableAutofix は tk のプロジェクトで自動修正をオンにし(直すのは e.agent、連絡先は contact)、サービスアカウントを返す。
func (e *execEnv) enableAutofix(t *testing.T, tk task.Task, contact user.ID) user.ID {
	t.Helper()
	ctx := context.Background()
	ps, err := e.projects.ProjectScope(ctx, e.owner.ID, e.ws, tk.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	w := project.WorkRepository{
		ID: project.NewWorkRepositoryID(), ProjectID: tk.ProjectID, GitHubRepositoryID: 10, FullName: "your-org/app", InstallationID: 1, Description: "app",
	}
	if err := db.NewWorkRepoRepository(e.gdb).Create(ctx, ps, w); err != nil {
		t.Fatal(err)
	}
	in := appproject.AutofixInput{Enabled: true, WorkRepo: w.ID, Agent: e.agent.ID, Contact: contact}
	if _, err := e.autofix.Update(ctx, e.owner.ID, e.ws, tk.ProjectID, in); err != nil {
		t.Fatal(err)
	}
	sa, err := e.workspaces.ServiceAccount(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	return sa
}

// disableAutofix は tk のプロジェクトの自動修正をオフにする。
func (e *execEnv) disableAutofix(t *testing.T, tk task.Task) {
	t.Helper()
	if _, err := e.autofix.Update(context.Background(), e.owner.ID, e.ws, tk.ProjectID, appproject.AutofixInput{}); err != nil {
		t.Error(err)
	}
}

// queueAutomated はサービスアカウント sa の依頼で tk に e.agent の自動化の run を立てる。
func (e *execEnv) queueAutomated(t *testing.T, tk task.Task, sa user.ID) agentrun.ID {
	t.Helper()
	r := agentrun.NewAutomated(tk, e.agent, sa, agentrun.DefaultTokenLimit())
	created, err := e.runs.CreateRun(context.Background(), r, "PR #42 の CI が落ちたので、PR を checkout して直してください。", sa, agentrun.SourceAutomation)
	if err != nil || !created {
		t.Fatalf("create = %v, %v", created, err)
	}
	return r.ID
}

// setLastCI は run id の最後の CI 待ちの結果を o にする(CI 待ちを経たことにする)。
func (e *execEnv) setLastCI(t *testing.T, id agentrun.ID, o agentrun.CIOutcome, failures int) {
	t.Helper()
	if err := e.gdb.Table("agent_runs").Where("id = ?", uuid.UUID(id)).
		Updates(map[string]any{"last_ci": string(o), "ci_failures": failures}).Error; err != nil {
		t.Fatal(err)
	}
}

// resumedFromCI は実行中の run id を、CI 待ちにしてから結果 o で戻したことにする(Run の WaitForCI・ResumeFromCI と
// Repository の Save を通す)。
func (e *flowEnv) resumedFromCI(t *testing.T, id agentrun.ID, o agentrun.CIOutcome) {
	t.Helper()
	e.edit(t, id, func(r agentrun.Run) (agentrun.Run, error) {
		r, err := r.WaitForCI(agentrun.CIWait{SHA: "sha", Since: e.clock.Now()})
		if err != nil {
			return r, err
		}
		return r.ResumeFromCI(o)
	})
}

// disablingSettings は自動修正の設定を autofix から読み、calls 回目にオンを読んだ後に設定をオフにする(手の初めの確かめから
// 終えるまでの間に、設定がオフにされたことにする)。
type disablingSettings struct {
	*appproject.AutofixService
	calls   int
	seen    *int
	disable func()
}

func (d disablingSettings) AutofixEnabled(ctx context.Context, ws workspace.ID, p project.ID) (bool, error) {
	ok, err := d.AutofixService.AutofixEnabled(ctx, ws, p)
	if *d.seen++; *d.seen == d.calls {
		d.disable()
	}
	return ok, err
}

func (e *execEnv) task(t *testing.T, id task.ID) task.Task {
	t.Helper()
	v, err := e.tasks.Get(context.Background(), e.owner.ID, e.ws, id)
	if err != nil {
		t.Fatal(err)
	}
	return v.Task
}

func hasUserAssignee(tk task.Task, u user.ID) bool {
	for _, a := range tk.Assignees {
		if a.Kind.IsUser() && a.ID == uuid.UUID(u) {
			return true
		}
	}
	return false
}

// 自動化の run のモデルが ask_question・propose_subtasks を呼んでも動かさず、「使えない道具」の is_error の結果にする
// (確認待ちにしない)。
func TestExecutor_AutomatedRejectsQuestion(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	id := e.queueAutomated(t, tk, sa)
	ask := appagentrun.ToolCall{ID: "toolu_q", Name: "ask_question", Input: []byte(`{"question":"どうしますか"}`)}
	propose := appagentrun.ToolCall{ID: "toolu_p", Name: "propose_subtasks", Input: []byte(`{"subtasks":[{"title":"a","body":"b"}]}`)}
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, ask, propose)}, {reply: endTurn(2, "終えました")}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Fatalf("run = %+v, want completed", r)
	}
	results, err := e.runs.ToolResults(context.Background(), id, 1)
	if err != nil || len(results) != 2 {
		t.Fatalf("results = %+v, %v", results, err)
	}
	for _, x := range results {
		if !x.IsError || !strings.Contains(x.Content, "使えない道具") {
			t.Errorf("result = %+v, want the unavailable tool error", x)
		}
	}
	for _, name := range toolNames(p.Calls()[0].Tools) {
		if name == "ask_question" || name == "propose_subtasks" {
			t.Errorf("tools passed to the model include %s", name)
		}
	}
}

// 自動化の run は、手の途中でプロジェクトの設定がオフになったら、次の手で requester_lost_access で終える(公開の
// プロジェクトではサービスアカウントは書けるままなので、設定そのものを見る)。人が止めたので人に戻さない(印・担当者・
// メンションを付けない)。
func TestExecutor_AutomationStopsWhenSettingDisabled(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	id := e.queueAutomated(t, tk, sa)
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, readTask("toolu_1")), before: func() { e.disableAutofix(t, tk) }}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, id)
	if !r.State.IsFailed() || r.EndReason != agentrun.ReasonRequesterLostAccess {
		t.Fatalf("run = %+v, want requester_lost_access", r)
	}
	if results, err := e.runs.ToolResults(context.Background(), id, 1); err != nil || len(results) != 0 {
		t.Errorf("results = %+v, %v, want the tool not run", results, err)
	}
	if got := e.task(t, tk.ID); got.IsHandedBack() || hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want not handed back", got)
	}
	want := "自動修正の設定がオフになったか、自動化がこのタスクを編集できなくなったため、作業を止めました。"
	if got := e.agentComments(t, tk); len(got) != 1 || got[0] != want {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// 自動化の run が CI の修正を使い切って completed で終えると、連絡先の人をメンションした終わりのコメントを書き、連絡先を
// 担当者に足して、人に戻した印を付ける。サービスアカウントはメンションしない。自動のレビューは始めない。
func TestExecutor_HandBackMentionsContact(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	id := e.queueAutomated(t, tk, sa)
	e.finish(t, id, "CI の修正を 3 回試しましたが、通りませんでした。", func() {
		e.opened(t, id, flowRepo, flowName, 7)
		e.resumedFromCI(t, id, agentrun.CIFailed)
	})

	e.mustCompleted(t, id)
	got := e.task(t, tk.ID)
	if !got.IsHandedBack() || !hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want handed back to the contact", got)
	}
	comments := e.agentComments(t, tk)
	if len(comments) != 1 {
		t.Fatalf("comments = %q, want 1", comments)
	}
	want := "<@user:" + uuid.UUID(e.owner.ID).String() + "> CI の修正を 3 回試しましたが、通りませんでした。\n\n" + handedBackNote
	if comments[0] != want {
		t.Errorf("comment = %q, want %q", comments[0], want)
	}
	if fs := e.flows(t, tk); len(fs) != 0 {
		t.Errorf("flows = %+v, want none for a handed back task", fs)
	}
}

// 人に戻す時点で連絡先がタスクを書けなければ、誰もメンションせずに人に戻した印だけを付ける。
func TestExecutor_HandBackWithoutContact(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.alice.ID)
	id := e.queueAutomated(t, tk, sa)
	e.demote(t)
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直せませんでした。")}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	got := e.task(t, tk.ID)
	if !got.IsHandedBack() || hasUserAssignee(got, e.alice.ID) {
		t.Errorf("task = %+v, want marked without the contact", got)
	}
	comments := e.agentComments(t, tk)
	if len(comments) != 1 || comments[0] != "直せませんでした。\n\n"+handedBackNote || len(mention.Parse(comments[0])) != 0 {
		t.Errorf("comments = %q, want no mention", comments)
	}
}

// 自動化の run が、最後の CI 待ちが通ってから completed で終えると、人に戻さず、誰もメンションせずに、自動のレビューに回す。
func TestExecutor_AutomatedSuccessStartsReview(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	id := e.queueAutomated(t, tk, sa)
	e.setLastCI(t, id, agentrun.CIPassed, 1)
	e.finish(t, id, "CI が通りました。", func() { e.opened(t, id, flowRepo, flowName, 7) })

	e.mustCompleted(t, id)
	if got := e.task(t, tk.ID); got.IsHandedBack() || hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want not handed back", got)
	}
	if comments := e.agentComments(t, tk); len(comments) != 1 || comments[0] != "CI が通りました。" {
		t.Errorf("comments = %q, want no mention", comments)
	}
	fs := e.flows(t, tk)
	if len(fs) != 1 || fs[0].Trigger != id || fs[0].Requester != sa {
		t.Errorf("flows = %+v, want 1 started by the run", fs)
	}
}

// 自動化の run が始めた流れのレビューが通って終わると、流れを終える終わりのコメントで連絡先を 1 回メンションしてマージを
// 任せる(依頼者のサービスアカウントはメンションせず、タスクは人に戻さない)。
func TestEnd_AutomatedFlowCleanMentionsContact(t *testing.T) {
	e := newFlowEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	trigger := e.queueAutomated(t, tk, sa)
	e.cancelRun(t, trigger)
	f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
	f.Trigger, f.Requester = trigger, sa
	id, f := e.flowRun(t, tk, f, nil)
	e.finish(t, id, "見ました", func() { e.reviewed(t, id, 7, optional("a")) })

	e.mustCompleted(t, id)
	if f = e.flow(t, f.ID); !f.End.IsClean() {
		t.Fatalf("flow = %+v, want clean", f)
	}
	got := e.commentsOf(t, tk, e.reviewer)
	want := []mention.Mention{{Kind: mention.KindUser, ID: uuid.UUID(e.owner.ID)}}
	if len(got) != 1 || !strings.HasPrefix(got[0], mentionUser(e.owner.ID)) || !strings.HasSuffix(got[0], "\n\n"+reviewedNote) ||
		!slices.Equal(mention.Parse(got[0]), want) {
		t.Errorf("comments = %q, want one mentioning only the contact with %q", got, reviewedNote)
	}
	if got := e.task(t, tk.ID); got.IsHandedBack() || hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want not handed back", got)
	}
}

// 自動化の run が始めた流れで、2 回目のレビューでも直すべき指摘が残ると、タスクを連絡先に戻す(メンション・担当者・印)。
func TestEnd_AutomatedFlowFindingsLeftHandsBack(t *testing.T) {
	e := newFlowEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	trigger := e.queueAutomated(t, tk, sa)
	e.cancelRun(t, trigger)
	f := e.newFlow(tk, agentrun.PhaseWaitingReview, 2)
	f.Trigger, f.Requester = trigger, sa
	id, f := e.flowRun(t, tk, f, nil)
	e.finish(t, id, "まだ落ちます", func() { e.reviewed(t, id, 7, must("a")) })

	e.mustCompleted(t, id)
	if f = e.flow(t, f.ID); !f.End.IsFindingsLeft() {
		t.Fatalf("flow = %+v, want findings_left", f)
	}
	got := e.commentsOf(t, tk, e.reviewer)
	if len(got) != 1 || !strings.HasPrefix(got[0], mentionUser(e.owner.ID)) || !strings.HasSuffix(got[0], "\n\n"+handedBackNote) {
		t.Errorf("comments = %q, want one mentioning the contact with %q", got, handedBackNote)
	}
	if got := e.task(t, tk.ID); !got.IsHandedBack() || !hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want handed back to the contact", got)
	}
}

// 文を決めた後、run を押さえるまでの間に最後の CI 待ちの結果が消えたら(push)、終わりのコメントごと巻き戻し、読み直した run で
// 決め直して人に戻す。
func TestEnd_HandBackChangedWhileEnding(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	id := e.queueAutomated(t, tk, sa)
	e.setLastCI(t, id, agentrun.CIPassed, 1)
	posts := 0
	e.poster = changingPoster{Service: e.comments, change: func() {
		if posts++; posts == 1 {
			e.setLastCI(t, id, "", 1)
		}
	}}
	e.finish(t, id, "直しました。", func() { e.opened(t, id, flowRepo, flowName, 7) })

	e.mustCompleted(t, id)
	if posts != 2 {
		t.Errorf("posts = %d, want 2", posts)
	}
	want := "<@user:" + uuid.UUID(e.owner.ID).String() + "> 直しました。\n\n" + handedBackNote
	if got := e.agentComments(t, tk); len(got) != 1 || got[0] != want {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if got := e.task(t, tk.ID); !got.IsHandedBack() || !hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want handed back to the contact", got)
	}
	if fs := e.flows(t, tk); len(fs) != 0 {
		t.Errorf("flows = %+v, want none", fs)
	}
}

// 最後の手の初めの確かめの後(終えるまでの間)に設定がオフにされた自動化の run は、CI を通さずに completed で終えても人に
// 戻さない(印・担当者・メンション・「人に戻しました」を付けない)。
func TestExecutor_DisabledWhileEndingIsNotHandedBack(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	id := e.queueAutomated(t, tk, sa)
	// 1 回目は始めるとき、2 回目は LLM を呼ぶ手、3 回目が終える手の初めの確かめ。
	e.settings = disablingSettings{AutofixService: e.autofix, calls: 3, seen: new(int), disable: func() { e.disableAutofix(t, tk) }}
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直せませんでした。")}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Fatalf("run = %+v, want completed", r)
	}
	if got := e.task(t, tk.ID); got.IsHandedBack() || hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want not handed back", got)
	}
	if got := e.agentComments(t, tk); len(got) != 1 || got[0] != "直せませんでした。" {
		t.Errorf("comments = %q, want no mention and no hand back note", got)
	}
}

// 人に戻すときにエージェントがタスクを書けず戻せなければ、終わりのコメントに連絡先のメンションも「人に戻しました」も書かない。
func TestExecutor_HandBackSkippedWritesPlainComment(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	id := e.queueAutomated(t, tk, sa)
	e.starter = refusingHandBack{Service: e.tasks}
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直せませんでした。")}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Fatalf("run = %+v, want completed", r)
	}
	if got := e.task(t, tk.ID); got.IsHandedBack() {
		t.Errorf("task = %+v, want not handed back", got)
	}
	if got := e.agentComments(t, tk); len(got) != 1 || got[0] != "直せませんでした。" {
		t.Errorf("comments = %q, want no mention and no hand back note", got)
	}
}

// refusingHandBack はタスクの側の操作を tasks に任せ、人に戻すのだけを ErrForbidden で断る(エージェントが書けない)。
type refusingHandBack struct {
	*apptask.Service
}

func (refusingHandBack) HandBackAsAgent(context.Context, agentrun.Run, task.ID, user.ID) error {
	return fmt.Errorf("%w: cannot write", domain.ErrForbidden)
}

// 自動化の run が始めた流れを見回りが止めるとき(レビュー役が居なくなった)、タスクを連絡先に戻す。
func TestWatch_AutomatedFlowStopHandsBack(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	trigger := e.queueAutomated(t, tk, sa)
	e.cancelRun(t, trigger)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	f := e.newFlow(tk, agentrun.PhaseWaitingCI, 1)
	f.Trigger, f.Requester = trigger, sa
	id := e.saveFlow(t, f)
	e.setReviewer(t, agent.ID{})
	e.watchFlows()
	e.mustEnd(t, id, agentrun.EndAgentGone)
	want := mentionUser(e.owner.ID) + agentGoneText + "\n\n" + handedBackNote
	if got := e.commentsOf(t, tk, e.agent); len(got) != 1 || got[0] != want {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if got := e.task(t, tk.ID); !got.IsHandedBack() || !hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want handed back to the contact", got)
	}
}

// 設定をオフにした後に、自動化の run が始めた流れを見回りが止めても、人に戻さず、誰もメンションしない。
func TestWatch_AutomatedFlowStopAfterDisabled(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	trigger := e.queueAutomated(t, tk, sa)
	e.cancelRun(t, trigger)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	f := e.newFlow(tk, agentrun.PhaseWaitingCI, 1)
	f.Trigger, f.Requester = trigger, sa
	id := e.saveFlow(t, f)
	e.disableAutofix(t, tk)
	e.setReviewer(t, agent.ID{})
	e.watchFlows()
	e.mustEnd(t, id, agentrun.EndAgentGone)
	if got := e.commentsOf(t, tk, e.agent); len(got) != 1 || got[0] != agentGoneText {
		t.Errorf("comments = %q, want %q without a mention", got, agentGoneText)
	}
	if got := e.task(t, tk.ID); got.IsHandedBack() {
		t.Errorf("task = %+v, want not handed back", got)
	}
}

// 自動化の run が始めた流れが解決しないまま終わるときに、エージェントがタスクを書けず人に戻せなければ、流れは終え、終わりの
// コメントには連絡先のメンションも「人に戻しました」も書かない(run の完了と見回りの両方)。
func TestAutomatedFlowHandBackRefused(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, e *flowEnv, f agentrun.ReviewFlow, tk task.Task) []string{
		"run の完了": func(t *testing.T, e *flowEnv, f agentrun.ReviewFlow, tk task.Task) []string {
			f.Phase, f.Round = agentrun.PhaseWaitingReview, 2
			id, f := e.flowRun(t, tk, f, nil)
			e.finish(t, id, "まだ落ちます", func() { e.reviewed(t, id, 7, must("a")) })
			e.mustEnd(t, f.ID, agentrun.EndFindingsLeft)
			return e.commentsOf(t, tk, e.reviewer)
		},
		"見回り": func(t *testing.T, e *flowEnv, f agentrun.ReviewFlow, tk task.Task) []string {
			id := e.saveFlow(t, f)
			e.setReviewer(t, agent.ID{})
			e.watchFlows()
			e.mustEnd(t, id, agentrun.EndAgentGone)
			return e.commentsOf(t, tk, e.agent)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			sa := e.enableAutofix(t, tk, e.owner.ID)
			trigger := e.queueAutomated(t, tk, sa)
			e.cancelRun(t, trigger)
			e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
			e.starter = refusingHandBack{Service: e.tasks}
			f := e.newFlow(tk, agentrun.PhaseWaitingCI, 1)
			f.Trigger, f.Requester = trigger, sa
			got := end(t, e, f, tk)
			if len(got) != 1 || len(mention.Parse(got[0])) != 0 || strings.Contains(got[0], handedBackNote) {
				t.Errorf("comments = %q, want one without a mention or the hand back note", got)
			}
			if got := e.task(t, tk.ID); got.IsHandedBack() {
				t.Errorf("task = %+v, want not handed back", got)
			}
		})
	}
}

// 自動化の run が始めた流れが解決しないまま終わるときに、連絡先がタスクを書けなければ、メンションせずに人に戻した印だけ付ける。
func TestWatch_AutomatedFlowStopWithoutContact(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.alice.ID)
	trigger := e.queueAutomated(t, tk, sa)
	e.cancelRun(t, trigger)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	f := e.newFlow(tk, agentrun.PhaseWaitingCI, 1)
	f.Trigger, f.Requester = trigger, sa
	id := e.saveFlow(t, f)
	e.demote(t)
	e.setReviewer(t, agent.ID{})
	e.watchFlows()
	e.mustEnd(t, id, agentrun.EndAgentGone)
	want := agentGoneText + "\n\n" + handedBackNote
	if got := e.commentsOf(t, tk, e.agent); len(got) != 1 || got[0] != want {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if got := e.task(t, tk.ID); !got.IsHandedBack() || hasUserAssignee(got, e.alice.ID) {
		t.Errorf("task = %+v, want marked without the contact", got)
	}
}

// 自動化の run が始めた流れで、PR が自動レビューの上限より大きくてレビューせずに終わると、レビューなしで解決したものとして
// 連絡先に 1 回だけ知らせる(担当者と印は付けない)。
func TestWatch_AutomatedFlowTooLargeNotifiesContact(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	trigger := e.queueAutomated(t, tk, sa)
	e.cancelRun(t, trigger)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, func(h *github.PullRequestHead) { h.Additions = 5000 })
	f := e.newFlow(tk, agentrun.PhaseWaitingCI, 1)
	f.Trigger, f.Requester = trigger, sa
	id := e.saveFlow(t, f)
	e.watchFlows()
	if got := e.mustEnd(t, id, agentrun.EndNoPullRequest); drop(got, 7) != agentrun.DropTooLarge {
		t.Fatalf("flow = %+v, want #7 dropped as too large", got)
	}
	got := e.commentsOf(t, tk, e.agent)
	want := []mention.Mention{{Kind: mention.KindUser, ID: uuid.UUID(e.owner.ID)}}
	if len(got) != 1 || !strings.HasPrefix(got[0], mentionUser(e.owner.ID)) || !strings.HasSuffix(got[0], "\n\n"+tooLargeNote) ||
		!slices.Equal(mention.Parse(got[0]), want) {
		t.Errorf("comments = %q, want one to the contact with %q", got, tooLargeNote)
	}
	if got := e.task(t, tk.ID); got.IsHandedBack() || hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want not handed back", got)
	}
}

// 自動化の run が CI を通して完了したのに自動のレビューの流れに回らない(レビュー役が決まっていない・実装役と同じ)と、終わりの
// コメントで連絡先に成功を 1 回だけ知らせる(担当者と印は付けない)。流れに回るなら、ここでは知らせない。
func TestExecutor_AutomatedSuccessWithoutFlowNotifiesContact(t *testing.T) {
	for name, tt := range map[string]struct {
		reviewer func(e *flowEnv) agent.ID
		flow     bool
	}{
		"レビュー役が未設定": {reviewer: func(*flowEnv) agent.ID { return agent.ID{} }},
		"レビュー役が実装役": {reviewer: func(e *flowEnv) agent.ID { return e.agent.ID }},
		"流れに回る":     {reviewer: func(e *flowEnv) agent.ID { return e.reviewer.ID }, flow: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, tt.reviewer(e))
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			sa := e.enableAutofix(t, tk, e.owner.ID)
			e.renovatePR(t, tk, 42, "renovate/x")
			id := e.queueAutomated(t, tk, sa)
			e.setLastCI(t, id, agentrun.CIPassed, 1)
			e.finish(t, id, "直しました。", func() { e.prBranch(t, id, 42, "renovate/x", true) })

			e.mustCompleted(t, id)
			want := mentionUser(e.owner.ID) + "直しました。\n\n" + mergeNote
			if tt.flow {
				want = "直しました。"
			}
			if got := e.agentComments(t, tk); len(got) != 1 || got[0] != want {
				t.Errorf("comments = %q, want %q", got, want)
			}
			if fs := e.flows(t, tk); (len(fs) == 1) != tt.flow {
				t.Errorf("flows = %+v, want started %v", fs, tt.flow)
			}
			if got := e.task(t, tk.ID); got.IsHandedBack() || hasUserAssignee(got, e.owner.ID) {
				t.Errorf("task = %+v, want not handed back", got)
			}
		})
	}
}

// 文を決めた後、run を押さえるまでの間にレビュー役が設定されて流れに回るようになったら、成功を知らせる文ごと巻き戻し、決め
// 直して流れに回す(連絡先には知らせない)。
func TestEnd_NotifyChangedWhileEnding(t *testing.T) {
	e := newFlowEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	e.renovatePR(t, tk, 42, "renovate/x")
	id := e.queueAutomated(t, tk, sa)
	e.setLastCI(t, id, agentrun.CIPassed, 1)
	posts := 0
	e.poster = changingPoster{Service: e.comments, change: func() {
		if posts++; posts == 1 {
			e.setReviewer(t, e.reviewer.ID)
		}
	}}
	e.finish(t, id, "直しました。", func() { e.prBranch(t, id, 42, "renovate/x", true) })

	e.mustCompleted(t, id)
	if posts != 2 {
		t.Errorf("posts = %d, want 2", posts)
	}
	if got := e.agentComments(t, tk); len(got) != 1 || got[0] != "直しました。" {
		t.Errorf("comments = %q, want one without the notice", got)
	}
	if fs := e.flows(t, tk); len(fs) != 1 || fs[0].Trigger != id {
		t.Errorf("flows = %+v, want 1 started by the run", fs)
	}
}

// 設定がオフになった後に CI を通して完了した自動化の run は、流れに回らなくても誰にも知らせない。
func TestExecutor_AutomatedSuccessAfterDisabledNotifiesNobody(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	id := e.queueAutomated(t, tk, sa)
	e.setLastCI(t, id, agentrun.CIPassed, 1)
	// 1 回目は始めるとき、2 回目は LLM を呼ぶ手、3 回目が終える手の初めの確かめ。その後の成功の知らせではオフを読む。
	e.settings = disablingSettings{AutofixService: e.autofix, calls: 3, seen: new(int), disable: func() { e.disableAutofix(t, tk) }}
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました。")}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Fatalf("run = %+v, want completed", r)
	}
	if got := e.agentComments(t, tk); len(got) != 1 || got[0] != "直しました。" {
		t.Errorf("comments = %q, want no mention and no note", got)
	}
}

// 自動化の run が始めた流れの中の run は自動化の run になり、完了以外で終わると、終わりのコメントで連絡先をメンションして
// タスクを人に戻す。見回りはその後に流れを終えるが、もう一度は戻さない。
func TestEnd_AutomatedFlowRunFailureHandsBack(t *testing.T) {
	e := newFlowEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	trigger := e.queueAutomated(t, tk, sa)
	e.cancelRun(t, trigger)
	f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
	f.Trigger, f.Requester = trigger, sa
	id, f := e.flowRun(t, tk, f, nil)
	if r := e.run(t, id); !r.IsAutomated() || r.Requester != sa {
		t.Fatalf("run = %+v, want an automated run of the service account", r)
	}
	p := &fakeProvider{script: []scripted{{err: appagentrun.ErrUnauthorized}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); r.EndReason != agentrun.ReasonAuthFailed {
		t.Fatalf("run = %+v, want auth_failed", r)
	}
	e.watchFlows()
	e.mustEnd(t, f.ID, agentrun.EndRunEnded)
	got := e.commentsOf(t, tk, e.reviewer)
	if len(got) != 1 || !strings.HasPrefix(got[0], mentionUser(e.owner.ID)+"Anthropic への認証に失敗したため") || !strings.HasSuffix(got[0], handedBackNote) {
		t.Errorf("comments = %q, want one mentioning the contact", got)
	}
	if others := e.commentsOf(t, tk, e.agent); len(others) != 0 {
		t.Errorf("implementer comments = %q, want none", others)
	}
	if got := e.task(t, tk.ID); !got.IsHandedBack() || !hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want handed back to the contact", got)
	}
}

// 自動化の run が Renovate の PR を直して CI が通ると、その PR を自動レビューに回す(流れの PR に、run が push した印を付ける)。
func TestStartAutoFlow_IncludesPushedRenovatePR(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	e.renovatePR(t, tk, 42, "renovate/x")
	id := e.queueAutomated(t, tk, sa)
	e.setLastCI(t, id, agentrun.CIPassed, 1)
	e.finish(t, id, "直しました。", func() { e.prBranch(t, id, 42, "renovate/x", true) })

	e.mustCompleted(t, id)
	fs := e.flows(t, tk)
	if len(fs) != 1 || fs[0].Trigger != id {
		t.Fatalf("flows = %+v, want 1 started by the run", fs)
	}
	want := []agentrun.FlowPR{{RepositoryID: flowRepo, InstallationID: implementerInstallation, FullName: flowName, Number: 42, PushedByRun: true}}
	if !slices.Equal(fs[0].PRs, want) {
		t.Errorf("prs = %+v, want %+v", fs[0].PRs, want)
	}
}

// 自動化の run が出した PR と、run が直した Renovate の PR があれば、両方を見る(リポジトリごとに 1 つ)。
func TestStartAutoFlow_OpenedAndPushed(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	e.renovatePR(t, tk, 42, "renovate/x")
	id := e.queueAutomated(t, tk, sa)
	e.setLastCI(t, id, agentrun.CIPassed, 1)
	e.finish(t, id, "直しました。", func() {
		e.prBranch(t, id, 42, "renovate/x", true)
		e.opened(t, id, 102, "octo/web", 3)
	})

	fs := e.flows(t, tk)
	if len(fs) != 1 {
		t.Fatalf("flows = %+v, want 1", fs)
	}
	want := []agentrun.FlowPR{
		{RepositoryID: flowRepo, InstallationID: implementerInstallation, FullName: flowName, Number: 42, PushedByRun: true},
		{RepositoryID: 102, InstallationID: implementerInstallation, FullName: "octo/web", Number: 3},
	}
	if !slices.Equal(fs[0].PRs, want) {
		t.Errorf("prs = %+v, want %+v", fs[0].PRs, want)
	}
}

// 人の依頼の run が Renovate の PR を直しても、その PR は自動レビューに回さない(自動修正を使わないプロジェクトは、この入口の
// 前と同じに振る舞う)。同じ run が出した PR だけを見る。
func TestStartAutoFlow_HumanRunSkipsPushed(t *testing.T) {
	for name, tt := range map[string]struct {
		opened bool
		want   []agentrun.FlowPR
	}{
		"直しただけ":      {},
		"出した PR もある": {opened: true, want: []agentrun.FlowPR{{RepositoryID: 102, InstallationID: implementerInstallation, FullName: "octo/web", Number: 3}}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			e.renovatePR(t, tk, 42, "renovate/x")
			id := e.queue(t, tk, agentrun.DefaultTokenLimit())
			e.finish(t, id, "直しました。", func() {
				e.prBranch(t, id, 42, "renovate/x", true)
				if tt.opened {
					e.opened(t, id, 102, "octo/web", 3)
				}
			})

			e.mustCompleted(t, id)
			fs := e.flows(t, tk)
			if tt.want == nil {
				if len(fs) != 0 {
					t.Errorf("flows = %+v, want none", fs)
				}
				return
			}
			if len(fs) != 1 || !slices.Equal(fs[0].PRs, tt.want) {
				t.Errorf("flows = %+v, want 1 with %+v", fs, tt.want)
			}
		})
	}
}

// checkout しただけの PR・人が出した PR・閉じた PR・紐づけを外した PR は、run が push していても自動レビューに回さない。
func TestStartAutoFlow_SkipsCheckedOutOnly(t *testing.T) {
	for name, tt := range map[string]struct {
		pushed bool
		author []int64
		closed bool
		unlink bool
	}{
		"checkout だけ": {},
		"人が出した PR":    {pushed: true, author: []int64{1}},
		"作者の分からない PR": {pushed: true, author: []int64{0}},
		"閉じた PR":      {pushed: true, closed: true},
		"紐づいていない PR":  {pushed: true, unlink: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			sa := e.enableAutofix(t, tk, e.owner.ID)
			switch {
			case tt.unlink:
				e.gh.Heads[42] = github.PullRequestHead{Number: 42, State: github.PRStateOpen, AuthorID: github.RenovateBotID}
			case tt.closed:
				e.link(t, tk, flowRepo, flowName, 42, "renovate/x", github.PRStateClosed, func(h *github.PullRequestHead) { h.AuthorID = github.RenovateBotID })
			default:
				e.renovatePR(t, tk, 42, "renovate/x", tt.author...)
			}
			id := e.queueAutomated(t, tk, sa)
			e.setLastCI(t, id, agentrun.CIPassed, 1)
			e.finish(t, id, "直しました。", func() { e.prBranch(t, id, 42, "renovate/x", tt.pushed) })

			e.mustCompleted(t, id)
			if fs := e.flows(t, tk); len(fs) != 0 {
				t.Errorf("flows = %+v, want none", fs)
			}
		})
	}
}

// 自動化の run が Renovate の PR を直すと、レビュー・修正・確認の run も自動化の run として進み(質問の道具を持たない)、
// レビューが通れば連絡先を 1 回だけメンションしてマージを任せる。指摘が残れば、タスクを連絡先に戻す。
func TestWatch_AutomatedRenovateCycle(t *testing.T) {
	for name, tt := range map[string]struct {
		second []agentrun.Finding
		note   string
		back   bool
	}{
		"レビューが通る": {note: reviewedNote},
		"指摘が残る":   {second: []agentrun.Finding{must("まだ落ちます")}, note: handedBackNote, back: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			sa := e.enableAutofix(t, tk, e.owner.ID)
			e.renovatePR(t, tk, 42, "renovate/x")
			impl := e.queueAutomated(t, tk, sa)
			e.setLastCI(t, impl, agentrun.CIPassed, 1)
			e.finish(t, impl, "直しました。", func() { e.prBranch(t, impl, 42, "renovate/x", true) })
			flow := e.flows(t, tk)[0].ID

			e.ci("sha", github.CheckSuccess)
			e.watchFlows()
			e.watchFlows()
			review := e.run(t, e.mustPhase(t, flow, agentrun.PhaseReviewing).Run)
			if !review.IsAutomated() || review.Requester != sa {
				t.Errorf("review run = %+v, want automated", review)
			}
			e.finish(t, review.ID, "見ました", func() { e.reviewed(t, review.ID, 42, must("空で落ちます")) })

			e.watchFlows()
			fix := e.run(t, e.mustPhase(t, flow, agentrun.PhaseFixing).Run)
			if !fix.IsAutomated() || !fix.Mode.IsEdit() {
				t.Errorf("fix run = %+v, want automated", fix)
			}
			p := e.finish(t, fix.ID, "直しました", func() {
				b := agentrun.Branch{RunID: fix.ID, RepositoryID: flowRepo, FullName: flowName, Name: "renovate/x", PullRequest: 42}.Pushed("new")
				if err := e.runs.SaveBranch(ctx, b); err != nil {
					t.Error(err)
				}
				e.setHead(42, func(h *github.PullRequestHead) { h.HeadSHA = "new" })
			})
			if tools := toolNames(p.Calls()[0].Tools); slices.Contains(tools, "ask_question") || slices.Contains(tools, "propose_subtasks") {
				t.Errorf("fix tools = %v, want no question tools", tools)
			}
			// CI を待たずに終えた修正の run も、流れが続くので人に戻さない。
			if got := e.task(t, tk.ID); got.IsHandedBack() {
				t.Fatalf("task = %+v, want not handed back after the fix", got)
			}

			e.ci("new", github.CheckSuccess)
			e.watchFlows()
			e.watchFlows()
			second := e.mustPhase(t, flow, agentrun.PhaseReviewing).Run
			e.finish(t, second, "見直しました", func() { e.reviewed(t, second, 42, tt.second...) })
			if f := e.flow(t, flow); !f.Phase.IsEnded() {
				t.Fatalf("flow = %+v, want ended", f)
			}

			var mentioned []string
			for _, s := range append(e.agentComments(t, tk), e.commentsOf(t, tk, e.reviewer)...) {
				if len(mention.Parse(s)) > 0 {
					mentioned = append(mentioned, s)
				}
			}
			if len(mentioned) != 1 || !strings.HasPrefix(mentioned[0], mentionUser(e.owner.ID)) || !strings.HasSuffix(mentioned[0], tt.note) {
				t.Errorf("mentioned comments = %q, want 1 to the contact with %q", mentioned, tt.note)
			}
			if got := e.task(t, tk.ID); got.IsHandedBack() != tt.back || hasUserAssignee(got, e.owner.ID) != tt.back {
				t.Errorf("task = %+v, want handed back %v", got, tt.back)
			}
			// 流れの run の依頼はサービスアカウントが書くので、人が引き取ったことにはならない。
			if taken, err := e.runs.TakenOverByHuman(ctx, tk.ID); err != nil || taken {
				t.Errorf("taken over = %v, %v, want false", taken, err)
			}
		})
	}
}
