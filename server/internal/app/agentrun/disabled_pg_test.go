package appagentrun_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

const (
	flowRequesterGoneText = "依頼した人がこのタスクを編集できなくなったため、作業を止めました。"
	droppedInputText      = "この間に届いた依頼や返信のうち、書いた人がこのタスクを編集できなくなったものは渡しません。その内容を推測して作業しないでください。"
	pendingRequestText    = "続けて届いた依頼には対応していません。必要なら、もう一度エージェントをメンションしてください。"
)

// disable は利用者 u を無効にする(メンバーのまま)。
func (e *execEnv) disable(t *testing.T, u user.User) {
	t.Helper()
	d, err := u.Disable(user.NewID(), 1, time.Now())
	if err != nil {
		t.Error(err)
		return
	}
	if err := db.NewUserRepository(e.gdb).Save(context.Background(), d); err != nil {
		t.Error(err)
	}
}

// mustLoseRequester は run id が requester_lost_access で失敗し、エージェントのコメントが want だけなことを確かめる。
func (e *execEnv) mustLoseRequester(t *testing.T, id agentrun.ID, want string) {
	t.Helper()
	r := e.run(t, id)
	if !r.State.IsFailed() || r.EndReason != agentrun.ReasonRequesterLostAccess {
		t.Errorf("run = %+v, want failed by requester_lost_access", r)
	}
	tk, err := e.tasks.Get(context.Background(), e.owner.ID, e.ws, r.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.agentComments(t, tk.Task); !slices.Equal(got, []string{e.mentionAlice() + want}) {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// 待機の間に依頼者が無効になったら、ワークスペースのメンバーのままでも、モデルを呼ばずに requester_lost_access で失敗する。
func TestExecutor_DisabledRequester(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	e.disable(t, e.alice)
	p := &fakeProvider{}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	e.mustLoseRequester(t, id, "依頼した人がこのタスクを編集できなくなったため、作業しませんでした。")
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
}

// 実行中に依頼者が無効になったら、保存した応答の道具を動かさずに失敗する。
func TestExecutor_DisabledRequesterMidRun(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, postComment("tu1", "途中のコメント")), before: func() { e.disable(t, e.alice) }}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	e.mustLoseRequester(t, id, "依頼した人がこのタスクを編集できなくなったため、作業を止めました。")
}

// LLM の呼び出しの間に依頼者が無効になったら、応答を待たずに watcher が呼び出しを取り消して失敗する。
func TestExecutor_DisabledRequesterDuringCall(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{wait: true, before: func() { e.disable(t, e.alice) }}}}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.executor(p, e.tools).Run(ctx, id); err != nil {
		t.Fatalf("the call was not canceled: %v", err)
	}
	e.mustLoseRequester(t, id, "依頼した人がこのタスクを編集できなくなったため、作業を止めました。")
	if n := len(p.Calls()); n != 1 {
		t.Errorf("calls = %d, want 1", n)
	}
}

// 確認待ちの run を再開させた返信の書き手が、渡す前に無効になったら、返信の本文をモデルに渡さず、渡さなかったことだけを
// 伝える。有効な依頼者の run は続く。
func TestReply_DisabledAuthor(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id, q := e.parkAsking(t, tk)
	e.reply(t, e.owner, tk, q, "空にしてください")
	e.disable(t, e.owner)

	p := &fakeProvider{script: []scripted{{reply: endTurn(2, "終えます")}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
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
	if !slices.Equal(turn.Texts, []string{droppedInputText}) || len(turn.Results) != 1 {
		t.Errorf("turn = %+v, want the answer without the reply", turn)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("run = %+v, want completed", r)
	}
}

// 最後の応答の間に足された依頼の書き手が無効なら、その依頼でモデルを呼び直さず、最後の応答のまま完了する。
func TestExecutor_DisabledAuthorDoesNotContinue(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました"), before: func() {
		e.post(t, e.owner, tk, mentionAgent(e.agent)+"テストも足してください")
		e.disable(t, e.owner)
	}}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("run = %+v, want completed", r)
	}
	if n := len(p.Calls()); n != 1 {
		t.Errorf("calls = %d, want 1", n)
	}
	if got := e.pendingSources(t, id); len(got) != 0 {
		t.Errorf("pending inputs = %v, want none", got)
	}
	if got, want := e.agentComments(t, tk), []string{e.mentionAlice() + "直しました"}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// 始める前に足された依頼の書き手が無効なら、依頼者の依頼だけを渡して始める。
func TestExecutor_DisabledAuthorBeforeStart(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	e.post(t, e.owner, tk, mentionAgent(e.agent)+"テストも足してください")
	e.disable(t, e.owner)

	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました")}}}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got := firstPrompt(p); !strings.Contains(got, "直してください") || strings.Contains(got, "テストも足してください") {
		t.Errorf("prompt = %s, want only the requester's request", got)
	}
}

// 流れの依頼者が無効になったら、待っている流れは次の run を立てず、GitHub も読まずに、理由を 1 件書いて終わる。
func TestWatch_DisabledRequester(t *testing.T) {
	for _, phase := range []agentrun.FlowPhase{agentrun.PhaseWaitingCI, agentrun.PhaseWaitingReview, agentrun.PhaseWaitingFix} {
		t.Run(string(phase), func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.privateTask(t)
			e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
			id := e.saveFlow(t, e.newFlow(tk, phase, 1))
			e.disable(t, e.alice)

			e.watchFlows()
			e.mustEnd(t, id, agentrun.EndRequesterLostAccess)
			e.watchFlows()
			e.mustComment(t, tk, e.agent, flowRequesterGoneText)
			if n := e.runCount(t, tk); n != 0 {
				t.Errorf("runs = %d, want 0", n)
			}
			if n := e.gh.Calls + e.gh.appCalls; n != 0 {
				t.Errorf("github calls = %d, want 0", n)
			}
		})
	}
}

// automatedFlow は、自動修正をオンにした公開プロジェクトのタスクに、自動化の run が始めた段階 phase の流れを作る。
func (e *flowEnv) automatedFlow(t *testing.T, phase agentrun.FlowPhase) (task.Task, agentrun.ReviewFlowID) {
	t.Helper()
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	trigger := e.queueAutomated(t, tk, sa)
	e.cancelRun(t, trigger)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	f := e.newFlow(tk, phase, 1)
	f.Trigger, f.Requester = trigger, sa
	return tk, e.saveFlow(t, f)
}

// 自動化の run が始めた流れを待つ間に、サービスアカウントが参加していない非公開プロジェクトへタスクが移されたら、流れを
// 終えるが、人に戻した印を付けず(付けると、オンに戻しても直さなくなる)、連絡先もメンションしない。
func TestWatch_AutomatedRequesterLostAccess(t *testing.T) {
	for _, phase := range []agentrun.FlowPhase{agentrun.PhaseWaitingCI, agentrun.PhaseWaitingReview} {
		t.Run(string(phase), func(t *testing.T) {
			e := newFlowEnv(t)
			tk, id := e.automatedFlow(t, phase)
			dest := e.privateTask(t)
			if _, err := e.tasks.Move(context.Background(), e.owner.ID, e.ws, tk.ID, dest.ProjectID); err != nil {
				t.Fatal(err)
			}

			e.watchFlows()
			e.mustEnd(t, id, agentrun.EndRequesterLostAccess)
			if got := e.task(t, tk.ID); got.IsHandedBack() || hasUserAssignee(got, e.owner.ID) {
				t.Errorf("task = %+v, want not handed back", got)
			}
			want := []string{"自動修正の設定がオフになったか、自動化がこのタスクを編集できなくなったため、作業を止めました。"}
			if got := e.commentsOf(t, tk, e.agent); !slices.Equal(got, want) {
				t.Errorf("comments = %q, want %q", got, want)
			}
		})
	}
}

// 自動修正の設定は、流れを始めたときではなく、タスクの今のプロジェクトのものを見る(立てる run と同じ)。
func TestWatch_AutomatedFlowUsesCurrentProject(t *testing.T) {
	e := newFlowEnv(t)
	tk, id := e.automatedFlow(t, agentrun.PhaseWaitingReview)
	e.disableAutofix(t, tk)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	e.enableAutofix(t, dest, e.owner.ID)
	if _, err := e.tasks.Move(context.Background(), e.owner.ID, e.ws, tk.ID, dest.ProjectID); err != nil {
		t.Fatal(err)
	}

	e.watchFlows()
	if r := e.run(t, e.mustPhase(t, id, agentrun.PhaseReviewing).Run); r.ProjectID != dest.ProjectID {
		t.Errorf("project = %v, want %v", r.ProjectID, dest.ProjectID)
	}
}

// 依頼者が無効の確認待ちの run に別の人が依頼すると、run は再開してすぐ終わる。終わりのコメントで、依頼した有効な人に
// 頼み直しが要ることを 1 回だけ知らせる(無効な人の依頼には触れない)。
func TestReply_DisabledRequesterTellsAuthors(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id, q := e.parkAsking(t, tk)
	e.post(t, e.alice, tk, mentionAgent(e.agent)+"急いでください")
	e.reply(t, e.owner, tk, q, "空にしてください")
	e.post(t, e.owner, tk, mentionAgent(e.agent)+"テストも足してください")
	e.disable(t, e.alice)

	p := &fakeProvider{}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	want := e.mentionAlice() + "依頼した人がこのタスクを編集できなくなったため、作業を止めました。\n\n" + mentionUser(e.owner.ID) + pendingRequestText
	if got := e.agentComments(t, tk); len(got) != 2 || got[1] != want {
		t.Errorf("comments = %q, want the last %q", got, want)
	}
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
}
