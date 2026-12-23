package appcomment_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/kukv/relaydesk/server/internal/app"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	"github.com/kukv/relaydesk/server/internal/app/notification/notificationtest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

func savePGUser(t *testing.T, repo *db.UserRepository, name string) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n}).GrantSystemAdmin()
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

// sqlRecorder は実行した SQL を控える。
type sqlRecorder struct {
	logger.Interface
	sqls *[]string
}

func (r sqlRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	*r.sqls = append(*r.sqls, sql)
}

// エージェントとしてコメントを書くと、書き手はエージェントで、本文でメンションした人に mentioned の通知が届く(通知の
// 行為者はエージェントで、依頼者の代わり)。一覧にも出る。非公開プロジェクトのタスクで参加者でなければ ErrNotFound。
func TestService_PostAsAgent(t *testing.T) {
	ctx := context.Background()
	// 投稿・編集の読み直しが全件を読まないことを確かめるため、実行した SQL を控える。
	var sqls []string
	gdb := dbtest.New(t).Session(&gorm.Session{Logger: sqlRecorder{Interface: logger.Discard, sqls: &sqls}})
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	agentRepo := db.NewAgentRepository(gdb)
	notificationRepo := db.NewNotificationRepository(gdb)
	tx := db.Tx{DB: gdb}
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, agentRepo, tx, &apptest.Recorder{})
	notifier := appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: notificationRepo, Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: &apptest.Recorder{}, Now: time.Now,
	})
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: db.NewLabelRepository(gdb), Properties: db.NewPropertyRepository(gdb),
		Tx: tx, Now: time.Now, Events: &apptest.Recorder{}, Notifier: notifier, Attachments: attachmenttest.NoopCleaner{},
		Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
	})
	rec := &apptest.Recorder{}
	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx,
		Events: rec, Notifier: notifier, Now: time.Now, Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
	})

	owner := savePGUser(t, userRepo, "owner")
	alice := savePGUser(t, userRepo, "alice")
	wn, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: alice.ID.Principal(), DisplayName: alice.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	newTask := func(key string, vis project.Visibility) task.Task {
		k, _ := project.NewKey(key)
		pn, _ := project.NewName(key)
		v, err := projects.Create(ctx, owner.ID, ws.ID, k, pn, project.Description{}, calendar.Period{}, vis)
		if err != nil {
			t.Fatal(err)
		}
		title, _ := task.NewTitle("タスク")
		tv, err := tasks.Create(ctx, owner.ID, ws.ID, v.Project.ID, apptask.NewTask{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return tv.Task
	}
	tk := newTask("TM", project.VisibilityPublic)
	an, _ := agent.NewName("coder")
	ad, _ := user.NewDisplayName("Coder")
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: ws.ID, Name: an, DisplayName: ad, Model: agent.DefaultModel}
	if err := agentRepo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	ra := agentrun.New(tk, a, owner.ID, agentrun.DefaultTokenLimit(), agentrun.Override{})

	got, err := comments.PostAsAgent(ctx, ra, tk.ID, body(t, "<@user:"+uuid.UUID(alice.ID).String()+"> 見てください"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Comment.Author != a.Principal() || got.Comment.HasParent || got.CreatedAt.IsZero() {
		t.Errorf("comment = %+v", got)
	}
	var n int64
	err = gdb.Table("notifications").Where(
		"recipient_id = ? AND task_id = ? AND comment_id = ? AND kind = ? AND actor_kind = ? AND actor_principal_id = ? AND on_behalf_id = ?",
		uuid.UUID(alice.ID), uuid.UUID(tk.ID), uuid.UUID(got.Comment.ID), "mentioned", "agent", uuid.UUID(a.ID), uuid.UUID(owner.ID),
	).Count(&n).Error
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("mentioned notifications by the agent = %d, want 1", n)
	}
	if len(rec.Events()) != 1 {
		t.Errorf("events = %v, want 1 CommentChanged", rec.Events())
	}
	list, err := comments.ListAsAgent(ctx, ra, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Comment.ID != got.Comment.ID {
		t.Errorf("list = %+v", list)
	}

	hidden := newTask("PR", project.VisibilityPrivate)
	if _, err := comments.PostAsAgent(ctx, ra, hidden.ID, body(t, "x")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("post to a hidden task: err = %v, want ErrNotFound", err)
	}
	if _, err := comments.ListAsAgent(ctx, ra, hidden.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("list a hidden task: err = %v, want ErrNotFound", err)
	}

	// 投稿と編集は、書いた 1 件だけを読み直す(タスクのコメントを全件読まない)。
	sqls = nil
	mine, err := comments.Create(ctx, owner.ID, ws.ID, tk.ID, comment.ID{}, false, body(t, "本人"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := comments.Edit(ctx, owner.ID, ws.ID, mine.Comment.ID, body(t, "直した")); err != nil {
		t.Fatal(err)
	}
	if _, err := comments.PostAsAgent(ctx, ra, tk.ID, body(t, "返事")); err != nil {
		t.Fatal(err)
	}
	reads := 0
	for _, sql := range sqls {
		if !strings.HasPrefix(sql, "SELECT") || !strings.Contains(sql, `FROM "comments"`) {
			continue
		}
		reads++
		if !strings.Contains(sql, "comments.id = ") {
			t.Errorf("comments are read without an id condition: %s", sql)
		}
	}
	if reads == 0 {
		t.Error("no comment reads recorded")
	}
}

// 流れの途中のコメントは PostAsAgent と同じに保存され、SSE の合図と出来事も出るが、購読している依頼者にも、ほかの誰にも
// 通知が作られない。同じ相手への PostAsAgent は通知を作る。
func TestPostProgressAsAgent(t *testing.T) {
	ctx := context.Background()
	e := newMentionEnv(t)
	wsRepo, teamRepo, projectRepo := db.NewWorkspaceRepository(e.gdb), db.NewTeamRepository(e.gdb), db.NewProjectRepository(e.gdb)
	notificationRepo, tx := db.NewNotificationRepository(e.gdb), db.Tx{DB: e.gdb}
	rec, occurrences := &apptest.Recorder{}, &apptest.Occurrences{}
	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(e.gdb), Scopes: e.workspaces,
		Projects: appproject.NewService(projectRepo, e.workspaces, wsRepo, teamRepo, e.agents, tx, &apptest.Recorder{}),
		Tasks:    db.NewTaskRepository(e.gdb), Tx: tx, Events: rec,
		Notifier: appnotification.NewNotifier(appnotification.NotifierDeps{
			Repo: notificationRepo, Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: &apptest.Recorder{}, Now: time.Now,
		}),
		Occurrences: occurrences, PullRequests: db.NewGitHubRepository(e.gdb), Now: time.Now,
	})
	a := e.newAgent(t, e.ws, "coder")
	if err := notificationRepo.Subscribe(ctx, e.ws, e.tk.ID, []user.ID{e.alice.ID, e.owner.ID}); err != nil {
		t.Fatal(err)
	}
	ra := agentrun.New(e.tk, a, e.alice.ID, agentrun.DefaultTokenLimit(), agentrun.Override{})
	notified := func() int64 {
		t.Helper()
		var n int64
		if err := e.gdb.Table("notifications").Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}

	got, err := comments.PostProgressAsAgent(ctx, ra, e.tk.ID, body(t, "直すべき指摘が 1 件あります"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Comment.Author != a.Principal() || got.CreatedAt.IsZero() {
		t.Errorf("comment = %+v", got)
	}
	if list, err := comments.ListAsAgent(ctx, ra, e.tk.ID); err != nil || len(list) != 1 || list[0].Comment.ID != got.Comment.ID {
		t.Errorf("list = %+v, %v", list, err)
	}
	if len(rec.Events()) != 1 || len(occurrences.All()) != 1 {
		t.Errorf("events = %v, occurrences = %v, want 1 each", rec.Events(), occurrences.All())
	}
	if n := notified(); n != 0 {
		t.Errorf("notifications = %d, want 0", n)
	}

	if _, err := comments.PostAsAgent(ctx, ra, e.tk.ID, body(t, "終わりました")); err != nil {
		t.Fatal(err)
	}
	if n := notified(); n == 0 {
		t.Error("PostAsAgent notified nobody, want the subscribers notified")
	}
}

// mentionEnv は本物の appagentrun.Dispatcher をつないだコメントの Service と、owner・alice(どちらも member)の
// ワークスペースの公開プロジェクトのタスク tk。
type mentionEnv struct {
	gdb        *gorm.DB
	comments   *appcomment.Service
	workspaces *appworkspace.Service
	agents     *db.AgentRepository
	rec        *apptest.Recorder
	owner      user.User
	alice      user.User
	ws         workspace.ID
	tk         task.Task
}

func newMentionEnv(t *testing.T) mentionEnv {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	agentRepo := db.NewAgentRepository(gdb)
	tx := db.Tx{DB: gdb}
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, agentRepo, tx, &apptest.Recorder{})
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: db.NewLabelRepository(gdb), Properties: db.NewPropertyRepository(gdb),
		Tx: tx, Now: time.Now, Events: &apptest.Recorder{}, Notifier: notificationtest.Noop{}, Attachments: attachmenttest.NoopCleaner{},
		Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
	})
	rec := &apptest.Recorder{}
	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx,
		Events: rec, Notifier: notificationtest.Noop{}, Now: time.Now, Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
		Agents: appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
			Repo: db.NewAgentRunRepository(gdb), Agents: agentRepo, Projects: projectRepo, Events: rec, Now: time.Now,
		}),
	})
	e := mentionEnv{gdb: gdb, comments: comments, workspaces: workspaces, agents: agentRepo, rec: rec}
	e.owner = savePGUser(t, userRepo, "owner")
	e.alice = savePGUser(t, userRepo, "alice")
	wn, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, e.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: e.alice.ID.Principal(), DisplayName: e.alice.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	k, _ := project.NewKey("TM")
	pn, _ := project.NewName("TM")
	v, err := projects.Create(ctx, e.owner.ID, e.ws, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	title, _ := task.NewTitle("タスク")
	tv, err := tasks.Create(ctx, e.owner.ID, e.ws, v.Project.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	e.tk = tv.Task
	return e
}

func (e mentionEnv) newAgent(t *testing.T, ws workspace.ID, name string) agent.Agent {
	t.Helper()
	n, _ := agent.NewName(name)
	d, _ := user.NewDisplayName(name)
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: ws, Name: n, DisplayName: d, Model: agent.DefaultModel}
	if err := e.agents.Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	return a
}

func mentionOf(as ...agent.Agent) string {
	s := ""
	for _, a := range as {
		s += "<@agent:" + uuid.UUID(a.ID).String() + "> "
	}
	return s
}

// runs はタスク tk のエージェント a の run の ID と、run ごとの依頼の件数を返す。
func (e mentionEnv) runs(t *testing.T, a agent.Agent) map[uuid.UUID]int64 {
	t.Helper()
	var ids []uuid.UUID
	if err := e.gdb.Table("agent_runs").Where("task_id = ? AND agent_id = ?", uuid.UUID(e.tk.ID), uuid.UUID(a.ID)).Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	out := map[uuid.UUID]int64{}
	for _, id := range ids {
		var n int64
		if err := e.gdb.Table("agent_run_inputs").Where("run_id = ?", id).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		out[id] = n
	}
	return out
}

// コメントでエージェントをメンションすると run が 1 つ待機で立つ。同じエージェントを別のコメントでもう一度
// メンションしても run は 1 つのままで依頼が 2 件になる。別のワークスペースのエージェントの UUID では立たない。
func TestService_CommentMentionsAgent(t *testing.T) {
	ctx := context.Background()
	e := newMentionEnv(t)
	a := e.newAgent(t, e.ws, "coder")

	if _, err := e.comments.Create(ctx, e.owner.ID, e.ws, e.tk.ID, comment.ID{}, false, body(t, mentionOf(a)+"直して"), nil); err != nil {
		t.Fatal(err)
	}
	runs := e.runs(t, a)
	if len(runs) != 1 {
		t.Fatalf("runs = %v, want 1", runs)
	}
	var state string
	if err := e.gdb.Table("agent_runs").Select("state").Where("agent_id = ?", uuid.UUID(a.ID)).Scan(&state).Error; err != nil {
		t.Fatal(err)
	}
	if state != string(agentrun.StateQueued) {
		t.Errorf("state = %q, want queued", state)
	}
	if _, err := e.comments.Create(ctx, e.alice.ID, e.ws, e.tk.ID, comment.ID{}, false, body(t, mentionOf(a)+"こちらも"), nil); err != nil {
		t.Fatal(err)
	}
	runs = e.runs(t, a)
	if len(runs) != 1 {
		t.Fatalf("runs after second mention = %v, want 1", runs)
	}
	var runID uuid.UUID
	for id, n := range runs {
		runID = id
		if n != 2 {
			t.Errorf("inputs = %d, want 2", n)
		}
	}
	// 依頼を足したときの合図も、立てた run の ID を運ぶ(Dispatcher が作りかけた新しい run の ID ではない)。
	changed := 0
	for _, ev := range e.rec.Events() {
		if rc, ok := ev.(app.AgentRunChanged); ok && rc.TaskID == e.tk.ID {
			changed++
			if uuid.UUID(rc.RunID) != runID {
				t.Errorf("AgentRunChanged.RunID = %v, want %v", rc.RunID, runID)
			}
		}
	}
	if changed != 2 {
		t.Errorf("AgentRunChanged = %d, want 2", changed)
	}

	// 別のワークスペースのエージェント。
	other, err := e.workspaces.Create(ctx, e.owner.ID, mustWSName(t, "B"), workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	foreign := e.newAgent(t, other.ID, "foreign")
	if _, err := e.comments.Create(ctx, e.owner.ID, e.ws, e.tk.ID, comment.ID{}, false, body(t, mentionOf(foreign)+"x"), nil); err != nil {
		t.Fatal(err)
	}
	if runs := e.runs(t, foreign); len(runs) != 0 {
		t.Errorf("runs of a foreign agent = %v, want none", runs)
	}
}

func mustWSName(t *testing.T, raw string) workspace.Name {
	t.Helper()
	n, err := workspace.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// 2 人が同時に別のコメントで同じエージェントをメンションしても、どちらのコメントも作れて、run は 1 つ(依頼は 2 件)。
func TestService_CommentMentionsAgentConcurrently(t *testing.T) {
	ctx := context.Background()
	e := newMentionEnv(t)
	for i := range 5 {
		a := e.newAgent(t, e.ws, fmt.Sprintf("coder%d", i))
		errA, errB := race(
			func() error {
				_, err := e.comments.Create(ctx, e.owner.ID, e.ws, e.tk.ID, comment.ID{}, false, body(t, mentionOf(a)+"owner"), nil)
				return err
			},
			func() error {
				_, err := e.comments.Create(ctx, e.alice.ID, e.ws, e.tk.ID, comment.ID{}, false, body(t, mentionOf(a)+"alice"), nil)
				return err
			},
		)
		if errA != nil || errB != nil {
			t.Fatalf("owner = %v, alice = %v", errA, errB)
		}
		runs := e.runs(t, a)
		if len(runs) != 1 {
			t.Fatalf("runs = %v, want 1", runs)
		}
		for _, n := range runs {
			if n != 2 {
				t.Errorf("inputs = %d, want 2", n)
			}
		}
	}
}

// 2 人が同時に、2 つのエージェントを逆の順でメンションしても([A, B] と [B, A])、どちらのコメントも作れる
// (Dispatcher がエージェントの ID の昇順に run の行を押さえるので、互いを待ち合ってデッドロックしない)。
func TestService_CommentMentionsAgentsInOppositeOrder(t *testing.T) {
	ctx := context.Background()
	e := newMentionEnv(t)
	for i := range 5 {
		a := e.newAgent(t, e.ws, fmt.Sprintf("alpha%d", i))
		b := e.newAgent(t, e.ws, fmt.Sprintf("beta%d", i))
		errA, errB := race(
			func() error {
				_, err := e.comments.Create(ctx, e.owner.ID, e.ws, e.tk.ID, comment.ID{}, false, body(t, mentionOf(a, b)), nil)
				return err
			},
			func() error {
				_, err := e.comments.Create(ctx, e.alice.ID, e.ws, e.tk.ID, comment.ID{}, false, body(t, mentionOf(b, a)), nil)
				return err
			},
		)
		if errA != nil || errB != nil {
			t.Fatalf("[A,B] = %v, [B,A] = %v", errA, errB)
		}
		for _, x := range []agent.Agent{a, b} {
			if runs := e.runs(t, x); len(runs) != 1 {
				t.Errorf("runs of %s = %v, want 1", x.Name, runs)
			}
		}
	}
}

// race は a と b を同時に走らせ、両方の結果を返す。
func race(a, b func() error) (error, error) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	var errA, errB error
	wg.Add(2)
	go func() { defer wg.Done(); <-start; errA = a() }()
	go func() { defer wg.Done(); <-start; errB = b() }()
	close(start)
	wg.Wait()
	return errA, errB
}
