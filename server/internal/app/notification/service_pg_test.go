package appnotification_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// pgEnv は実 DB で各サービスを main.go と同じフックと Notifier で配線したもの。ワークスペースには owner(管理者。
// 公開プロジェクト p のオーナー)と alice・bob(member)がいる。
type pgEnv struct {
	gdb        *gorm.DB
	tx         db.Tx
	rec        *apptest.Recorder
	workspaces *appworkspace.Service
	tasks      *apptask.Service
	comments   *appcomment.Service
	projects   *appproject.Service
	owner      user.User
	alice      user.User
	bob        user.User
	ws         workspace.ID
	p          project.Project
}

func savePGUser(t *testing.T, repo *db.UserRepository, name string, admin bool) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n})
	if admin {
		u = u.GrantSystemAdmin()
	}
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func newPGEnv(t *testing.T) pgEnv {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	notificationRepo := db.NewNotificationRepository(gdb)
	e := pgEnv{gdb: gdb, tx: db.Tx{DB: gdb}, rec: &apptest.Recorder{}}
	e.workspaces = appworkspace.NewService(wsRepo, userRepo, e.tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo)},
		[]appworkspace.MemberRemovedHook{
			appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo),
			appnotification.NewMemberRemovalHook(notificationRepo),
		}, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, e.workspaces, wsRepo, teamRepo, db.NewAgentRepository(gdb), e.tx, &apptest.Recorder{})
	e.projects = projects
	notifier := appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: notificationRepo, Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: e.rec, Now: time.Now,
	})
	e.tasks = apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: e.workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: db.NewLabelRepository(gdb), Properties: db.NewPropertyRepository(gdb),
		Tx: e.tx, Now: time.Now, Events: &apptest.Recorder{}, Notifier: notifier, Attachments: attachmenttest.NoopCleaner{},
		Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
	})
	e.comments = appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: e.workspaces, Projects: projects, Tasks: taskRepo, Tx: e.tx,
		Events: &apptest.Recorder{}, Notifier: notifier, Now: time.Now, Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
	})

	e.owner = savePGUser(t, userRepo, "owner", true)
	e.alice = savePGUser(t, userRepo, "alice", false)
	e.bob = savePGUser(t, userRepo, "bob", false)
	wn, _ := workspace.NewName("A")
	ws, err := e.workspaces.Create(ctx, e.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	for _, u := range []user.User{e.alice, e.bob} {
		if ws, err = ws.AddMember(workspace.Member{Principal: u.ID.Principal(), DisplayName: u.Profile.DisplayName, Role: access.RoleMember}); err != nil {
			t.Fatal(err)
		}
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	k, _ := project.NewKey("TM")
	pn, _ := project.NewName("TM")
	v, err := projects.Create(ctx, e.owner.ID, e.ws, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	e.p = v.Project
	return e
}

// create は owner として、担当者 as のタスクを作る。
func (e pgEnv) create(t *testing.T, raw string, as ...user.ID) task.Task {
	t.Helper()
	title, _ := task.NewTitle(raw)
	in := apptask.NewTask{Title: title}
	for _, u := range as {
		in.Assignees = append(in.Assignees, task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(u)})
	}
	in.SetAssignees = len(as) > 0
	v, err := e.tasks.Create(context.Background(), e.owner.ID, e.ws, e.p.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	return v.Task
}

// count は表 table の、条件 where に合う行の数を返す。
func (e pgEnv) count(t *testing.T, table, where string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := e.gdb.Table(table).Where(where, args...).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func assignAlice(e pgEnv) apptask.Patch {
	return apptask.Patch{Fields: apptask.Fields{
		Assignees: []task.Assignee{{Kind: task.AssigneeUser, ID: uuid.UUID(e.alice.ID)}}, SetAssignees: true,
	}}
}

// 通知はタスクの変更と同じトランザクションで書く。トランザクションが失敗すれば、通知も購読もイベントも残らない。
func TestNotifier_CommitsWithTask(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tk := e.create(t, "割り当てる")
	failed := errors.New("後で失敗する")

	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, assignAlice(e)); err != nil {
			return err
		}
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatalf("err = %v", err)
	}
	if n := e.count(t, "notifications", "1 = 1"); n != 0 {
		t.Errorf("notifications after rollback = %d, want 0", n)
	}
	if n := e.count(t, "task_subscriptions", "user_id = ?", uuid.UUID(e.alice.ID)); n != 0 {
		t.Errorf("alice's subscriptions after rollback = %d, want 0", n)
	}
	if got := e.rec.Events(); len(got) != 0 {
		t.Errorf("events after rollback = %v", got)
	}

	if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, assignAlice(e)); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, "notifications", "recipient_id = ? AND task_id = ? AND kind = ?", uuid.UUID(e.alice.ID), uuid.UUID(tk.ID), "assigned"); n != 1 {
		t.Errorf("notifications after commit = %d, want 1", n)
	}
	want := app.NotificationChanged{WorkspaceID: e.ws, Recipient: e.alice.ID}
	if got := e.rec.Events(); len(got) != 1 || got[0] != want {
		t.Errorf("events = %v, want %v", got, want)
	}
}

// タスクを消すと、そのタスクの通知と購読も消える。ほかのタスクのものは残る。
func TestDeleteTask_RemovesNotificationsAndSubscriptions(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	// 作成者が自分も担当にすると、同じ人を 1 度の購読に 2 回渡す。
	gone := e.create(t, "消す", e.alice.ID, e.owner.ID)
	kept := e.create(t, "残す", e.alice.ID)
	if n := e.count(t, "task_subscriptions", "task_id = ?", uuid.UUID(gone.ID)); n != 2 {
		t.Fatalf("subscriptions of the task = %d, want owner and alice", n)
	}

	if err := e.tasks.Delete(ctx, e.owner.ID, e.ws, gone.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"notifications", "task_subscriptions"} {
		if n := e.count(t, table, "task_id = ?", uuid.UUID(gone.ID)); n != 0 {
			t.Errorf("%s of the deleted task = %d, want 0", table, n)
		}
		if n := e.count(t, table, "task_id = ?", uuid.UUID(kept.ID)); n == 0 {
			t.Errorf("%s of the other task were removed", table)
		}
	}
}

// ワークスペースから外れた人の購読と通知は消える。ほかの人の購読は残る。
func TestRemoveMember_RemovesSubscriptionsAndNotifications(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tk := e.create(t, "割り当て済み", e.alice.ID)
	if n := e.count(t, "notifications", "recipient_id = ?", uuid.UUID(e.alice.ID)); n != 1 {
		t.Fatalf("alice's notifications before = %d, want 1", n)
	}

	if err := e.workspaces.RemoveMember(ctx, e.owner.ID, e.ws, e.alice.ID.Principal()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, "notifications", "recipient_id = ?", uuid.UUID(e.alice.ID)); n != 0 {
		t.Errorf("alice's notifications = %d, want 0", n)
	}
	if n := e.count(t, "task_subscriptions", "user_id = ?", uuid.UUID(e.alice.ID)); n != 0 {
		t.Errorf("alice's subscriptions = %d, want 0", n)
	}
	if n := e.count(t, "task_subscriptions", "user_id = ? AND task_id = ?", uuid.UUID(e.owner.ID), uuid.UUID(tk.ID)); n != 1 {
		t.Errorf("owner's subscription = %d, want 1", n)
	}
}

func mentionOf(u user.User) string { return "<@user:" + uuid.UUID(u.ID).String() + "> " }

// コメントを書くとメンションされた人に通知が届いて購読になり、編集では足されたメンションの相手にだけ届く。削除では
// 何も届かない。
func TestNotifier_CommentPostedAndEdited(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tk := e.create(t, "話し合う")
	b, _ := comment.NewBody(mentionOf(e.alice) + "見てください")
	rec, err := e.comments.Create(ctx, e.owner.ID, e.ws, tk.ID, comment.ID{}, false, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	cid := uuid.UUID(rec.Comment.ID)
	if n := e.count(t, "notifications", "recipient_id = ? AND kind = ? AND comment_id = ?", uuid.UUID(e.alice.ID), "mentioned", cid); n != 1 {
		t.Errorf("alice's mentioned = %d, want 1", n)
	}
	if n := e.count(t, "task_subscriptions", "task_id = ? AND user_id = ?", uuid.UUID(tk.ID), uuid.UUID(e.alice.ID)); n != 1 {
		t.Errorf("alice's subscription = %d, want 1", n)
	}

	b, _ = comment.NewBody(mentionOf(e.alice) + mentionOf(e.bob) + "見てください")
	if _, err := e.comments.Edit(ctx, e.owner.ID, e.ws, rec.Comment.ID, b); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, "notifications", "1 = 1"); n != 2 {
		t.Errorf("notifications after edit = %d, want 2", n)
	}
	if n := e.count(t, "notifications", "recipient_id = ? AND kind = ? AND comment_id = ?", uuid.UUID(e.bob.ID), "mentioned", cid); n != 1 {
		t.Errorf("bob's mentioned = %d, want 1", n)
	}

	if err := e.comments.Delete(ctx, e.owner.ID, e.ws, rec.Comment.ID); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, "notifications", "1 = 1"); n != 2 {
		t.Errorf("notifications after delete = %d, want 2", n)
	}
}

// 非公開のプロジェクトでも、ルールのコメントと担当者の追加は通知を作る。行為者はルールで、ルールの変更は本人
// (タスクを作った owner)にも届く。
func TestNotifier_RuleActorOnPrivateProject(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	k, _ := project.NewKey("PRIV")
	pn, _ := project.NewName("PRIV")
	priv, err := e.projects.Create(ctx, e.owner.ID, e.ws, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	title, _ := task.NewTitle("非公開")
	v, err := e.tasks.Create(ctx, e.owner.ID, e.ws, priv.Project.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	rule := uuid.New()
	b, _ := comment.NewBody("自動のコメント")
	err = e.tx.InTx(ctx, func(ctx context.Context) error {
		posted, err := e.comments.PostAutomation(ctx, e.ws, priv.Project.ID, rule, v.Task.ID, b)
		if err == nil && !posted {
			t.Error("posted = false")
		}
		if err != nil {
			return err
		}
		_, err = e.tasks.ApplyAutomation(ctx, e.ws, priv.Project.ID, activity.ByRule(rule), v.Task.ID, func(task.Task) (apptask.Patch, bool, error) {
			return apptask.Patch{Fields: apptask.Fields{
				Assignees: []task.Assignee{{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}}, SetAssignees: true,
			}}, true, nil
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"commented", "assigned"} {
		if n := e.count(t, "notifications", "recipient_id = ? AND kind = ? AND actor_kind = ? AND rule_id = ?", uuid.UUID(e.owner.ID), kind, "rule", rule); n != 1 {
			t.Errorf("owner's %s by the rule = %d, want 1", kind, n)
		}
	}
}
