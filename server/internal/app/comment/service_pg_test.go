package appcomment_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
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

// エージェントとしてコメントを書くと、書き手はエージェントで、本文でメンションした人に mentioned の通知が届く(通知の
// 行為者はエージェントで、依頼者の代わり)。一覧にも出る。非公開プロジェクトのタスクで参加者でなければ ErrNotFound。
func TestService_PostAsAgent(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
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
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: ws.ID, Name: an, DisplayName: ad, Model: agent.DefaultModel, KeyConfigured: true}
	if err := agentRepo.Create(ctx, a, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	ra := agentrun.New(tk, a, owner.ID, agentrun.DefaultTokenLimit())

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
}
