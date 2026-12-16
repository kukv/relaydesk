package appagentrun_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

type svcEnv struct {
	*execEnv
	svc    *appagentrun.Service
	deps   appagentrun.ServiceDeps
	events *apptest.Recorder
	viewer user.User
	apps   *fakeReviewerApps
}

func newSvcEnv(t *testing.T) *svcEnv {
	t.Helper()
	ctx := context.Background()
	e := newExecEnv(t)
	events := &apptest.Recorder{}
	s := &svcEnv{execEnv: e, events: events, viewer: saveExecUser(t, db.NewUserRepository(e.gdb), "viewer"), apps: &fakeReviewerApps{registered: true}}
	s.deps = appagentrun.ServiceDeps{
		Repo: e.runs, Scopes: e.workspaces, Projects: e.projects, Tasks: db.NewTaskRepository(e.gdb),
		Subtasks: e.replyTasks, Comments: e.replyComments, Tx: e.tx, Events: events, Now: time.Now,
		Agents: e.agentRepo, ReviewerApps: s.apps, Locks: db.NewWorkspaceRepository(e.gdb),
	}
	s.svc = appagentrun.NewService(s.deps)
	wsRepo := db.NewWorkspaceRepository(e.gdb)
	ws, err := wsRepo.Find(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleAdmin))
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: s.viewer.ID.Principal(), DisplayName: s.viewer.Profile.DisplayName, Role: access.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestService_Cancel(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	tk := s.newTask(t, "PUB", project.VisibilityPublic)

	// 書けるメンバーは中止できる。run は canceled_by_user で終わり、合図が出る。
	id := s.queue(t, tk, agentrun.DefaultTokenLimit())
	if err := s.svc.Cancel(ctx, s.alice.ID, s.ws, id); err != nil {
		t.Fatalf("cancel = %v", err)
	}
	r := s.run(t, id)
	if !r.State.IsCanceled() || r.EndReason != agentrun.ReasonCanceledByUser || r.EndedAt.IsZero() {
		t.Errorf("run = %+v", r)
	}
	got := s.events.Events()
	if len(got) != 1 || got[0] != (app.AgentRunChanged{WorkspaceID: s.ws, ProjectID: tk.ProjectID, TaskID: tk.ID, RunID: id}) {
		t.Errorf("events = %+v", got)
	}

	// 終わった run は 409。
	if err := s.svc.Cancel(ctx, s.alice.ID, s.ws, id); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("ended = %v, want ErrConflict", err)
	}

	// ビューアは 403。run は変わらない。
	id2 := s.queue(t, tk, agentrun.DefaultTokenLimit())
	if err := s.svc.Cancel(ctx, s.viewer.ID, s.ws, id2); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer = %v, want ErrForbidden", err)
	}
	if !s.run(t, id2).State.IsActive() {
		t.Error("run changed by a viewer")
	}

	// 存在しない run・別のワークスペースの run の ID は 404。
	if err := s.svc.Cancel(ctx, s.alice.ID, s.ws, agentrun.NewID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown = %v, want ErrNotFound", err)
	}
	wn, _ := workspace.NewName("B")
	other, err := s.workspaces.Create(ctx, s.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.svc.Cancel(ctx, s.owner.ID, other.ID, id2); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace = %v, want ErrNotFound", err)
	}
	if !s.run(t, id2).State.IsActive() {
		t.Error("run changed through another workspace")
	}

	// 非公開プロジェクトの非参加者は 404(run の存在を教えない)。
	priv := s.newTask(t, "PRV", project.VisibilityPrivate)
	id3 := s.queue(t, priv, agentrun.DefaultTokenLimit())
	if err := s.svc.Cancel(ctx, s.alice.ID, s.ws, id3); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("invisible = %v, want ErrNotFound", err)
	}
	if !s.run(t, id3).State.IsActive() {
		t.Error("invisible run changed")
	}
	if err := s.svc.Cancel(ctx, s.owner.ID, s.ws, id3); err != nil {
		t.Errorf("owner of private = %v", err)
	}
}

// 確認待ちの run も中止できる。待ち先は消え、その質問へのメンションなしの返信では再開も依頼の追加もしない。
func TestService_Cancel_WaitingReply(t *testing.T) {
	s := newSvcEnv(t)
	tk := s.newTask(t, "PUB", project.VisibilityPublic)
	id, q := s.parkAsking(t, tk)

	if err := s.svc.Cancel(context.Background(), s.alice.ID, s.ws, id); err != nil {
		t.Fatal(err)
	}
	if r := s.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonCanceledByUser || r.ReplyWait != (agentrun.ReplyWait{}) {
		t.Errorf("run = %+v, want canceled by the user with no ReplyWait", r)
	}

	s.reply(t, s.owner, tk, q, "進めてください")
	if r := s.run(t, id); !r.State.IsCanceled() {
		t.Errorf("state after reply = %s, want canceled", r.State)
	}
	if runs, inputs := s.runCount(t, tk), s.inputCount(t, id); runs != 1 || inputs != 1 {
		t.Errorf("runs = %d, inputs = %d, want 1 and 1 (the reply adds neither)", runs, inputs)
	}
}

// タスクを別のプロジェクトへ移した後の中止の合図は、run を立てたときではなくタスクの今のプロジェクトへ送る。
func TestService_Cancel_EventsToCurrentProject(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	tk := s.newTask(t, "SRC", project.VisibilityPublic)
	dest := s.newTask(t, "DST", project.VisibilityPublic)
	id := s.queue(t, tk, agentrun.DefaultTokenLimit())
	if _, err := s.tasks.Move(ctx, s.owner.ID, s.ws, tk.ID, dest.ProjectID); err != nil {
		t.Fatal(err)
	}
	if err := s.svc.Cancel(ctx, s.alice.ID, s.ws, id); err != nil {
		t.Fatal(err)
	}
	got := s.events.Events()
	if len(got) != 1 || got[0] != (app.AgentRunChanged{WorkspaceID: s.ws, ProjectID: dest.ProjectID, TaskID: tk.ID, RunID: id}) {
		t.Errorf("events = %+v, want project %v", got, dest.ProjectID)
	}
}

func TestService_List(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	tk := s.newTask(t, "PUB", project.VisibilityPublic)
	first := s.queue(t, tk, agentrun.DefaultTokenLimit())
	s.cancelRun(t, first)
	second := s.queue(t, tk, agentrun.DefaultTokenLimit())
	res := agentrun.ToolResult{RunID: first, StepSeq: 1, ToolUseID: "toolu_1", Tool: "read_task", Content: "秘密の中身", Summary: "タスクを読んだ"}
	if err := s.runs.SaveToolResult(ctx, res); err != nil {
		t.Fatal(err)
	}

	recs, err := s.svc.List(ctx, s.viewer.ID, s.ws, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].Run.ID != second || recs[1].Run.ID != first {
		t.Fatalf("records = %+v", recs)
	}
	if len(recs[1].Steps) != 1 || recs[1].Steps[0].Summary != "タスクを読んだ" || recs[1].Steps[0].Content != "" {
		t.Errorf("steps = %+v", recs[1].Steps)
	}

	priv := s.newTask(t, "PRV", project.VisibilityPrivate)
	s.queue(t, priv, agentrun.DefaultTokenLimit())
	if _, err := s.svc.List(ctx, s.alice.ID, s.ws, priv.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("invisible = %v, want ErrNotFound", err)
	}
}

func TestService_Settings(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)

	v, err := s.svc.Settings(ctx, s.alice.ID, s.ws)
	if err != nil || v.Settings != agentrun.DefaultSettings() || v.MonthlyUsage != 0 || v.CanManage {
		t.Fatalf("member settings = %+v, %v", v, err)
	}
	if v, err = s.svc.Settings(ctx, s.owner.ID, s.ws); err != nil || !v.CanManage {
		t.Errorf("admin canManage = %+v, %v", v, err)
	}

	l, _ := agentrun.NewTokenLimit(500_000)
	c, _ := agentrun.NewMaxConcurrentRuns(3)
	b, _ := agentrun.NewMonthlyTokenBudget(5_000_000)
	want := agentrun.Settings{RunTokenLimit: l, MaxConcurrentRuns: c, MonthlyTokenBudget: b, MaxReviewLines: agentrun.DefaultMaxReviewLines()}
	if _, err := s.svc.UpdateSettings(ctx, s.alice.ID, s.ws, want); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member update = %v, want ErrForbidden", err)
	}
	got, err := s.svc.UpdateSettings(ctx, s.owner.ID, s.ws, want)
	if err != nil || got.Settings != want || !got.CanManage {
		t.Fatalf("admin update = %+v, %v", got, err)
	}

	// 今月(UTC の暦月)の使用量だけを返す。先月の分は数えない。
	month := agentrun.UsageMonth(time.Now())
	for _, m := range []time.Time{month, month.AddDate(0, -1, 0)} {
		if err := s.runs.AddMonthlyUsage(ctx, s.ws, m, agentrun.Usage{Input: 1_234}); err != nil {
			t.Fatal(err)
		}
	}
	if v, err = s.svc.Settings(ctx, s.alice.ID, s.ws); err != nil || v.Settings != want || v.MonthlyUsage != 1_234 {
		t.Errorf("after update = %+v, %v", v, err)
	}

	// ワークスペースのメンバーでない人は 404。
	stranger := saveExecUser(t, db.NewUserRepository(s.gdb), "stranger")
	if _, err := s.svc.Settings(ctx, stranger.ID, s.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("stranger = %v, want ErrNotFound", err)
	}
}
