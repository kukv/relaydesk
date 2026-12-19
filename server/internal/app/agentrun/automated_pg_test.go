package appagentrun_test

import (
	"context"
	"fmt"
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

// handedBackNote は人に戻したときの終わりのコメントの末尾の文。
const handedBackNote = "自動の修正を終えて、このタスクを人に戻しました。続けるときは、エージェントをメンションしてください。"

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

// 自動化の run が始めた流れでは、流れを終える終わりのコメントで、依頼者のサービスアカウントをメンションしない。
func TestEnd_AutomatedFlowMentionsNobody(t *testing.T) {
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
	if f = e.flow(t, f.ID); !f.Phase.IsEnded() {
		t.Fatalf("flow = %+v, want ended", f)
	}
	got := e.commentsOf(t, tk, e.reviewer)
	if len(got) != 1 || len(mention.Parse(got[0])) != 0 || strings.HasPrefix(got[0], "<@") {
		t.Errorf("comments = %q, want one without a mention", got)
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

// 自動化の run が始めた流れを見回りが止めるとき、流れを終えるコメントで依頼者のサービスアカウントをメンションしない。
func TestWatch_AutomatedFlowEndMentionsNobody(t *testing.T) {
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
	if got := e.commentsOf(t, tk, e.agent); len(got) != 1 || !strings.HasPrefix(got[0], agentGoneText) {
		t.Errorf("comments = %q, want %q without a mention", got, agentGoneText)
	}
}

// 自動化の run が始めた流れの中の run が完了以外で終わるとき、終わりのコメントで依頼者のサービスアカウントをメンションしない。
func TestEnd_AutomatedFlowRunFailureMentionsNobody(t *testing.T) {
	e := newFlowEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	trigger := e.queueAutomated(t, tk, sa)
	e.cancelRun(t, trigger)
	f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
	f.Trigger, f.Requester = trigger, sa
	id, _ := e.flowRun(t, tk, f, nil)
	p := &fakeProvider{script: []scripted{{err: appagentrun.ErrUnauthorized}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); r.EndReason != agentrun.ReasonAuthFailed {
		t.Fatalf("run = %+v, want auth_failed", r)
	}
	got := e.commentsOf(t, tk, e.reviewer)
	if len(got) != 1 || strings.HasPrefix(got[0], "<@") || !strings.HasPrefix(got[0], "Anthropic への認証に失敗したため") {
		t.Errorf("comments = %q, want one without a mention", got)
	}
}
