package appagentrun_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

// fakeReviewerApps はレビュー用の App の登録の有無を持つ ReviewerApps のフェイク。
type fakeReviewerApps struct{ registered bool }

func (f *fakeReviewerApps) HasReviewerApp(context.Context, workspace.ID) (bool, error) {
	return f.registered, nil
}

func lines(t *testing.T, n int) agentrun.MaxReviewLines {
	t.Helper()
	l, err := agentrun.NewMaxReviewLines(n)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// 設定はメンバーなら誰でも読め、変えられるのは管理者だけ。権限の確かめは、メンバーでなければ 404、権限が無ければ 403、
// そのあとに入力を確かめる(権限の無い人に入力の誤りを教えない)。
func TestReviewSettings_Permissions(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)

	v, err := s.svc.ReviewSettings(ctx, s.alice.ID, s.ws)
	if err != nil || v.Settings.Reviewer != (agent.ID{}) || v.Settings.MaxReviewLines != agentrun.DefaultMaxReviewLines() || !v.ReviewerAppRegistered || v.CanManage {
		t.Fatalf("member read = %+v, %v", v, err)
	}
	if v, err = s.svc.ReviewSettings(ctx, s.owner.ID, s.ws); err != nil || !v.CanManage {
		t.Errorf("admin read = %+v, %v", v, err)
	}
	stranger := saveExecUser(t, db.NewUserRepository(s.gdb), "stranger")
	if _, err := s.svc.ReviewSettings(ctx, stranger.ID, s.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("stranger read = %v, want ErrNotFound", err)
	}
	if _, err := s.svc.UpdateReviewSettings(ctx, stranger.ID, s.ws, agent.ID{}, lines(t, 10)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("stranger update = %v, want ErrNotFound", err)
	}
	if _, err := s.svc.UpdateReviewSettings(ctx, s.alice.ID, s.ws, agent.NewID(), lines(t, 10)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member update (unknown agent) = %v, want ErrForbidden", err)
	}
	if v, _ = s.svc.ReviewSettings(ctx, s.owner.ID, s.ws); v.Settings.MaxReviewLines != agentrun.DefaultMaxReviewLines() {
		t.Errorf("settings changed by a member: %+v", v)
	}
}

// レビュー役は、同じワークスペースのエージェントで、レビュー用の App がある間だけ選べる。「なし」にすることと、
// 上限だけを変えること(レビュー役は「なし」のまま)は、App が無くてもできる。
func TestReviewSettings_Update(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	reviewer := s.newAgent(t, "reviewer")

	got, err := s.svc.UpdateReviewSettings(ctx, s.owner.ID, s.ws, reviewer.ID, lines(t, 500))
	if err != nil || got.Settings.Reviewer != reviewer.ID || got.Settings.MaxReviewLines.Int() != 500 || !got.CanManage || !got.ReviewerAppRegistered {
		t.Fatalf("update = %+v, %v", got, err)
	}
	if read, _ := s.svc.ReviewSettings(ctx, s.alice.ID, s.ws); read.Settings != got.Settings {
		t.Errorf("read after update = %+v, want %+v", read.Settings, got.Settings)
	}

	// 別のワークスペースのエージェント・存在しないエージェントは 400(404 にしない)。設定は変わらない。
	wn, _ := workspace.NewName("B")
	other, err := s.workspaces.Create(ctx, s.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	foreign := agent.Agent{ID: agent.NewID(), WorkspaceID: other.ID, Name: s.agent.Name, DisplayName: s.agent.DisplayName, Model: agent.DefaultModel}
	if err := s.agentRepo.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]agent.ID{"foreign": foreign.ID, "unknown": agent.NewID()} {
		if _, err := s.svc.UpdateReviewSettings(ctx, s.owner.ID, s.ws, id, lines(t, 700)); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s agent = %v, want ErrValidation", name, err)
		}
	}
	if read, _ := s.svc.ReviewSettings(ctx, s.owner.ID, s.ws); read.Settings != got.Settings {
		t.Errorf("settings changed by a rejected update: %+v", read.Settings)
	}

	// レビュー用の App が無いと、今と違うレビュー役を選ぶのは 400。既にレビュー役が決まっていて App が消えた後は、今と同じ
	// レビュー役のまま上限だけを変えられる。
	s.apps.registered = false
	second := s.newAgent(t, "second")
	if _, err := s.svc.UpdateReviewSettings(ctx, s.owner.ID, s.ws, second.ID, lines(t, 600)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("no app, other reviewer = %v, want ErrValidation", err)
	}
	if got, err = s.svc.UpdateReviewSettings(ctx, s.owner.ID, s.ws, reviewer.ID, lines(t, 650)); err != nil ||
		got.Settings.Reviewer != reviewer.ID || got.Settings.MaxReviewLines.Int() != 650 {
		t.Errorf("no app, keep reviewer = %+v, %v; want lines changed and reviewer kept", got, err)
	}
	if v, _ := s.svc.ReviewSettings(ctx, s.alice.ID, s.ws); v.ReviewerAppRegistered {
		t.Errorf("reviewerAppRegistered = true without an app")
	}

	// 「なし」にするのは App が無くてもできて、上限も変わる。「なし」のままの上限だけの変更も同じ。
	got, err = s.svc.UpdateReviewSettings(ctx, s.owner.ID, s.ws, agent.ID{}, lines(t, 600))
	if err != nil || got.Settings.Reviewer != (agent.ID{}) || got.Settings.MaxReviewLines.Int() != 600 || got.ReviewerAppRegistered {
		t.Fatalf("clear without app = %+v, %v", got, err)
	}
	if got, err = s.svc.UpdateReviewSettings(ctx, s.owner.ID, s.ws, agent.ID{}, lines(t, 100_000)); err != nil || got.Settings.MaxReviewLines.Int() != 100_000 {
		t.Errorf("lines only without app = %+v, %v", got, err)
	}
}

// 既存の run の設定の更新は、レビュー役と上限を変えない。
func TestReviewSettings_KeptByAgentSettingsUpdate(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	reviewer := s.newAgent(t, "reviewer")
	if _, err := s.svc.UpdateReviewSettings(ctx, s.owner.ID, s.ws, reviewer.ID, lines(t, 500)); err != nil {
		t.Fatal(err)
	}
	l, _ := agentrun.NewTokenLimit(500_000)
	c, _ := agentrun.NewMaxConcurrentRuns(3)
	b, _ := agentrun.NewMonthlyTokenBudget(5_000_000)
	if _, err := s.svc.UpdateSettings(ctx, s.owner.ID, s.ws, agentrun.Settings{RunTokenLimit: l, MaxConcurrentRuns: c, MonthlyTokenBudget: b}); err != nil {
		t.Fatal(err)
	}
	v, err := s.svc.ReviewSettings(ctx, s.alice.ID, s.ws)
	if err != nil || v.Settings.Reviewer != reviewer.ID || v.Settings.MaxReviewLines.Int() != 500 {
		t.Errorf("review settings after agent settings update = %+v, %v", v.Settings, err)
	}
}

// newReviewFlowSvc は svcEnv に、レビュー役と流れを作る道具を足す。
func newReviewFlowSvc(t *testing.T) (*svcEnv, *flowEnv) {
	t.Helper()
	s := newSvcEnv(t)
	f := &flowEnv{execEnv: s.execEnv}
	f.reviewer = s.newAgent(t, "reviewer")
	return s, f
}

// 流れの一覧は、タスクを見られる人にだけ返し、新しい順に並ぶ。見られないプロジェクトのタスクと、別のワークスペースの
// ID は 404(流れの存在を教えない)。
func TestReviewFlows_List(t *testing.T) {
	ctx := context.Background()
	s, f := newReviewFlowSvc(t)
	tk := s.newTask(t, "PUB", project.VisibilityPublic)
	first := f.newFlow(tk, agentrun.PhaseWaitingCI, 1)
	f.saveFlow(t, first)
	time.Sleep(5 * time.Millisecond)
	second := f.newFlow(tk, agentrun.PhaseWaitingCI, 1)
	f.saveFlow(t, second)

	got, err := s.svc.ReviewFlows(ctx, s.viewer.ID, s.ws, tk.ID)
	if err != nil || len(got) != 2 || got[0].ID != second.ID || got[1].ID != first.ID {
		t.Fatalf("flows = %+v, %v", got, err)
	}

	priv := s.newTask(t, "PRV", project.VisibilityPrivate)
	f.saveFlow(t, f.newFlow(priv, agentrun.PhaseWaitingCI, 1))
	if _, err := s.svc.ReviewFlows(ctx, s.alice.ID, s.ws, priv.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("invisible task = %v, want ErrNotFound", err)
	}
	if got, err := s.svc.ReviewFlows(ctx, s.owner.ID, s.ws, priv.ID); err != nil || len(got) != 1 {
		t.Errorf("owner of private = %+v, %v", got, err)
	}
	wn, _ := workspace.NewName("B")
	other, err := s.workspaces.Create(ctx, s.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.ReviewFlows(ctx, s.owner.ID, other.ID, tk.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("task of another workspace = %v, want ErrNotFound", err)
	}
}

// 待っている流れは、タスクを編集できる人がやめられる。理由は canceled_by_user で、コメントは付けず、合図はタスクの今の
// プロジェクトへ 1 つ。閲覧だけの人は 403、見られない・別のワークスペースの流れは 404、待っていない流れは 409。
func TestReviewFlows_Cancel(t *testing.T) {
	ctx := context.Background()
	s, f := newReviewFlowSvc(t)
	tk := s.newTask(t, "PUB", project.VisibilityPublic)
	waiting := f.newFlow(tk, agentrun.PhaseWaitingCI, 1)
	f.saveFlow(t, waiting)

	if err := s.svc.CancelReviewFlow(ctx, s.viewer.ID, s.ws, waiting.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer = %v, want ErrForbidden", err)
	}
	if f.flow(t, waiting.ID).Phase.IsEnded() {
		t.Fatal("flow ended by a viewer")
	}
	if err := s.svc.CancelReviewFlow(ctx, s.alice.ID, s.ws, agentrun.NewReviewFlowID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown = %v, want ErrNotFound", err)
	}
	wn, _ := workspace.NewName("B")
	other, err := s.workspaces.Create(ctx, s.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.svc.CancelReviewFlow(ctx, s.owner.ID, other.ID, waiting.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another workspace = %v, want ErrNotFound", err)
	}
	if len(s.events.Events()) != 0 {
		t.Fatalf("events before cancel = %+v", s.events.Events())
	}

	if err := s.svc.CancelReviewFlow(ctx, s.alice.ID, s.ws, waiting.ID); err != nil {
		t.Fatalf("cancel = %v", err)
	}
	got := f.mustEnd(t, waiting.ID, agentrun.EndCanceledByUser)
	if got.Run != (agentrun.ID{}) {
		t.Errorf("flow = %+v", got)
	}
	// 誰のコメントも付かない。
	if recs, err := s.comments.List(ctx, s.owner.ID, s.ws, tk.ID, appcomment.PageRequest{}); err != nil || len(recs.Items) != 0 {
		t.Errorf("comments = %+v, %v; want none", recs, err)
	}
	ev := s.events.Events()
	if len(ev) != 1 || ev[0] != (app.AgentRunChanged{WorkspaceID: s.ws, ProjectID: tk.ProjectID, TaskID: tk.ID, RunID: waiting.Trigger}) {
		t.Errorf("events = %+v", ev)
	}
	if err := s.svc.CancelReviewFlow(ctx, s.alice.ID, s.ws, waiting.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("ended = %v, want ErrConflict", err)
	}

	// レビュー中の流れは、run を止めるものなので、ここではやめられない(409)。
	reviewing := f.newFlow(tk, agentrun.PhaseWaitingReview, 1)
	id, reviewing := f.flowRun(t, tk, reviewing, nil)
	if err := s.svc.CancelReviewFlow(ctx, s.alice.ID, s.ws, reviewing.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("reviewing = %v, want ErrConflict", err)
	}
	if !f.mustPhase(t, reviewing.ID, agentrun.PhaseReviewing).Phase.IsReviewing() || !s.run(t, id).State.IsActive() {
		t.Error("reviewing flow or its run changed")
	}

	// 非公開プロジェクトの非参加者は 404。流れは変わらない。
	priv := s.newTask(t, "PRV", project.VisibilityPrivate)
	hidden := f.newFlow(priv, agentrun.PhaseWaitingCI, 1)
	f.saveFlow(t, hidden)
	if err := s.svc.CancelReviewFlow(ctx, s.alice.ID, s.ws, hidden.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("invisible = %v, want ErrNotFound", err)
	}
	if f.flow(t, hidden.ID).Phase.IsEnded() {
		t.Error("invisible flow ended")
	}
}

// タスクを移した後のやめた合図は、流れの今のプロジェクトへ送る。合図に添える run は、流れの直前の run(LastRun)。
func TestReviewFlows_CancelSignalsCurrentProject(t *testing.T) {
	ctx := context.Background()
	s, f := newReviewFlowSvc(t)
	tk := s.newTask(t, "SRC", project.VisibilityPublic)
	dest := s.newTask(t, "DST", project.VisibilityPublic)
	fl := f.newFlow(tk, agentrun.PhaseWaitingFix, 1)
	last := agentrun.NewID()
	fl.LastRun = last
	f.saveFlow(t, fl)
	if _, err := s.tasks.Move(ctx, s.owner.ID, s.ws, tk.ID, dest.ProjectID); err != nil {
		t.Fatal(err)
	}
	if err := s.svc.CancelReviewFlow(ctx, s.alice.ID, s.ws, fl.ID); err != nil {
		t.Fatal(err)
	}
	ev := s.events.Events()
	if len(ev) != 1 || ev[0] != (app.AgentRunChanged{WorkspaceID: s.ws, ProjectID: dest.ProjectID, TaskID: tk.ID, RunID: last}) {
		t.Errorf("events = %+v, want project %v and run %v", ev, dest.ProjectID, last)
	}
}

// 一覧の run は、最初の依頼の出どころ(origin)と、書いたレビューの指摘の数を持つ。レビューを書いた run だけが数を持つ。
func TestReviewOrigin_List(t *testing.T) {
	ctx := context.Background()
	s, f := newReviewFlowSvc(t)
	tk := s.newTask(t, "PUB", project.VisibilityPublic)

	mention := s.queue(t, tk, agentrun.DefaultTokenLimit()) // SourceComment
	s.cancelRun(t, mention)
	manual := f.askReview(t, tk, f.reviewer) // 人が頼んだレビュー(SourceComment)
	f.reviewed(t, manual, 7, must("a"), optional("b"), optional("c"))
	s.cancelRun(t, manual)
	fl := f.newFlow(tk, agentrun.PhaseWaitingReview, 1)
	fl.Trigger = mention
	autoReview, _ := f.flowRun(t, tk, fl, nil) // SourceReviewRequest
	f.reviewed(t, autoReview, 7, must("d"))
	f.reviewed(t, autoReview, 8, must("e"), optional("f"))
	s.cancelRun(t, autoReview)
	fl2 := f.newFlow(tk, agentrun.PhaseWaitingFix, 1)
	fl2.Trigger = manual
	findings, _ := f.flowRun(t, tk, fl2, nil) // SourceReviewFindings

	recs, err := s.svc.List(ctx, s.viewer.ID, s.ws, tk.ID)
	if err != nil || len(recs) != 4 {
		t.Fatalf("records = %+v, %v", recs, err)
	}
	type want struct {
		origin            agentrun.Origin
		reviewed          bool
		mustFix, optional int
	}
	wants := map[agentrun.ID]want{
		mention:    {agentrun.OriginMention, false, 0, 0},
		manual:     {agentrun.OriginMention, true, 1, 2},
		autoReview: {agentrun.OriginAutoReview, true, 2, 1},
		findings:   {agentrun.OriginReviewFindings, false, 0, 0},
	}
	for _, r := range recs {
		w := wants[r.Run.ID]
		if r.Origin != w.origin || r.Reviewed != w.reviewed || r.MustFix != w.mustFix || r.Optional != w.optional {
			t.Errorf("run %v = %s reviewed=%v %d/%d, want %+v", uuid.UUID(r.Run.ID), r.Origin, r.Reviewed, r.MustFix, r.Optional, w)
		}
	}
}

// racingAgents は Find の直後に、delete を別の goroutine で動かし、終わるか 500ms たつまで待つ。レビュー役を確かめた後に
// エージェントの削除がコミットされる競りを、決まった順で起こす(ロックで直列になっていれば、削除は待たされて時間切れになる)。
type racingAgents struct {
	appagentrun.AgentFinder
	delete func()
	// done は最後に始めた削除が終わると閉じる。
	done chan struct{}
}

func (r *racingAgents) Find(ctx context.Context, ws workspace.ID, id agent.ID) (agent.Agent, error) {
	a, err := r.AgentFinder.Find(ctx, ws, id)
	if err == nil && r.delete != nil {
		done := make(chan struct{})
		r.done = done
		go func() { defer close(done); r.delete() }()
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
		}
	}
	return a, err
}

// レビュー役の設定の保存と、そのエージェントの削除が競っても、消えたエージェントがレビュー役に残らない。設定の保存は
// ワークスペースの行を FOR SHARE で押さえ、削除(FOR UPDATE)と直列になる。
func TestReviewSettings_RacesWithAgentDelete(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	agents := &racingAgents{AgentFinder: s.agentRepo}
	s.deps.Agents = agents
	svc := appagentrun.NewService(s.deps)
	deleter := appagent.NewService(appagent.Deps{
		Agents: s.agentRepo, Workspaces: db.NewWorkspaceRepository(s.gdb), Scoper: s.workspaces, Enabled: true, Tx: s.tx, Runs: s.runs, Now: time.Now,
	})

	// 設定の保存が先に確かめた後に削除が来る形(削除が先なら、保存は 400)。
	victim := s.newAgent(t, "victim")
	agents.delete = func() {
		if err := deleter.Delete(ctx, s.owner.ID, s.ws, victim.ID); err != nil {
			t.Errorf("delete = %v", err)
		}
	}
	_, err := svc.UpdateReviewSettings(ctx, s.owner.ID, s.ws, victim.ID, lines(t, 500))
	if err != nil {
		t.Fatalf("update = %v", err)
	}
	agents.delete = nil
	<-agents.done // 待たされた削除が、保存のコミットの後に終わるのを待つ
	got, err := s.runs.Settings(ctx, s.ws)
	if err != nil || got.Reviewer != (agent.ID{}) {
		t.Errorf("reviewer after delete = %v, %v; want none", got.Reviewer, err)
	}
	if _, err := s.agentRepo.Find(ctx, s.ws, victim.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("victim = %v, want deleted", err)
	}

	// 削除が先に終わっていれば、保存は 400。
	gone := s.newAgent(t, "gone")
	if err := deleter.Delete(ctx, s.owner.ID, s.ws, gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateReviewSettings(ctx, s.owner.ID, s.ws, gone.ID, lines(t, 500)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("deleted agent = %v, want ErrValidation", err)
	}
}

// loseRace は FlowInScope で流れを読んだ直後に、別のトランザクションで流れを reviewing へ進める(見回りが先に進めた形)。
type loseRace struct {
	appagentrun.Repository
	advance func()
}

func (r *loseRace) FlowInScope(ctx context.Context, scope access.WorkspaceScope, id agentrun.ReviewFlowID) (agentrun.ReviewFlow, error) {
	f, err := r.Repository.FlowInScope(ctx, scope, id)
	if err == nil && r.advance != nil {
		r.advance()
	}
	return f, err
}

// やめる前に流れを FOR UPDATE で読み直し、そのときの段階を見る。先に見回りが reviewing へ進めていたら、読んだときの段階
// (待っている)でやめずに 409 にして、動いている流れを終えない。
func TestReviewFlows_CancelRereadsFlow(t *testing.T) {
	ctx := context.Background()
	s, f := newReviewFlowSvc(t)
	tk := s.newTask(t, "PUB", project.VisibilityPublic)
	fl := f.newFlow(tk, agentrun.PhaseWaitingReview, 1)
	f.saveFlow(t, fl)
	race := &loseRace{Repository: s.runs}
	race.advance = func() {
		err := s.tx.InTx(ctx, func(ctx context.Context) error {
			cur, err := s.runs.FlowForUpdate(ctx, fl.ID)
			if err != nil {
				return err
			}
			if cur, err = cur.Started(agentrun.NewID(), nil); err != nil {
				return err
			}
			return s.runs.SaveFlow(ctx, cur)
		})
		if err != nil {
			t.Error(err)
		}
	}
	s.deps.Repo = race
	svc := appagentrun.NewService(s.deps)
	if err := svc.CancelReviewFlow(ctx, s.alice.ID, s.ws, fl.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("cancel = %v, want ErrConflict", err)
	}
	f.mustPhase(t, fl.ID, agentrun.PhaseReviewing)
}
