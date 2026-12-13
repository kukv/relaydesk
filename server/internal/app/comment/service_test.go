package appcomment_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	"github.com/kukv/relaydesk/server/internal/app/comment/commenttest"
	"github.com/kukv/relaydesk/server/internal/app/label/labeltest"
	"github.com/kukv/relaydesk/server/internal/app/notification/notificationtest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/app/project/projecttest"
	"github.com/kukv/relaydesk/server/internal/app/property/propertytest"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	"github.com/kukv/relaydesk/server/internal/app/status/statustest"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/app/task/tasktest"
	"github.com/kukv/relaydesk/server/internal/app/team/teamtest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type env struct {
	svc          *appcomment.Service
	rec          *apptest.Recorder
	occ          *apptest.Occurrences
	prs          *apptest.PullRequests
	owner, other user.User
	ws           workspace.ID
	p            project.Project
	t            task.Task
}

func seedUser(t *testing.T, users *usertest.Users, name string, admin bool) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n})
	if admin {
		u = u.GrantSystemAdmin()
	}
	if err := users.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

// newEnv は owner(ワークスペース管理者)と other(member)がいるワークスペースに、owner がオーナーの公開プロジェクト p
// と、そのタスク t を作る。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	teams := teamtest.NewTeams()
	projectRepo := projecttest.NewProjects(teams)
	statuses := statustest.NewStatuses()
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(),
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statuses)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teams, projecttest.NoAgents{}, wsRepo.Tx(), &apptest.Recorder{})
	taskRepo := tasktest.NewTasks(projectRepo, time.Now)
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teams, Statuses: statuses, Labels: labeltest.NewLabels(), Properties: propertytest.NewProperties(), Tx: wsRepo.Tx(), Now: time.Now, Events: &apptest.Recorder{}, Notifier: notificationtest.Noop{}, Attachments: attachmenttest.NoopCleaner{},
		Occurrences: &apptest.Occurrences{}, PullRequests: &apptest.PullRequests{},
	})
	rec := &apptest.Recorder{}
	occ := &apptest.Occurrences{}
	prs := &apptest.PullRequests{}
	e := env{
		rec: rec,
		occ: occ,
		prs: prs,
		svc: appcomment.NewService(appcomment.Deps{
			Repo: commenttest.NewComments(taskRepo, time.Now), Scopes: workspaces, Projects: projects, Tasks: taskRepo,
			Tx: wsRepo.Tx(), Events: rec, Now: time.Now, Notifier: notificationtest.Noop{}, Occurrences: occ, PullRequests: prs,
		}),
		owner: seedUser(t, users, "Owner", true),
		other: seedUser(t, users, "Other", false),
	}
	name, _ := workspace.NewName("開発")
	ws, err := workspaces.Create(ctx, e.owner.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: e.other.ID.Principal(), DisplayName: e.other.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	key, _ := project.NewKey("TM")
	pn, _ := project.NewName("TM")
	v, err := projects.Create(ctx, e.owner.ID, e.ws, key, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	e.p = v.Project
	title, _ := task.NewTitle("タスク")
	tv, err := tasks.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	e.t = tv.Task
	return e
}

func body(t *testing.T, raw string) comment.Body {
	t.Helper()
	b, err := comment.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// コメントを書く・直す・消すと、それぞれ CommentChanged が 1 つ出る。
func TestCreate_PublishesCommentChanged(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	rec, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.t.ID, comment.ID{}, false, body(t, "こんにちは"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Comment.Author != e.owner.ID.Principal() || rec.Comment.TaskID != e.t.ID || rec.CreatedAt.IsZero() {
		t.Errorf("created = %+v", rec)
	}
	if _, err := e.svc.Edit(ctx, e.owner.ID, e.ws, rec.Comment.ID, body(t, "こんばんは")); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(ctx, e.owner.ID, e.ws, rec.Comment.ID); err != nil {
		t.Fatal(err)
	}
	want := app.CommentChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: e.t.ID, CommentID: rec.Comment.ID}
	got := e.rec.Events()
	if len(got) != 3 {
		t.Fatalf("events = %+v", got)
	}
	for _, ev := range got {
		if ev != want {
			t.Errorf("event = %#v, want %#v", ev, want)
		}
	}
}

// コメントを書くと(返信も)、書いた人による comment_added の出来事が 1 件ずつ記録される。直す・消すは記録しない。
func TestCommentService_Create_RecordsOccurrence(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	root, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.t.ID, comment.ID{}, false, body(t, "親"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Create(app.WithChainDepth(ctx, 1), e.other.ID, e.ws, e.t.ID, root.Comment.ID, true, body(t, "返信"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Edit(ctx, e.owner.ID, e.ws, root.Comment.ID, body(t, "直した")); err != nil {
		t.Fatal(err)
	}
	got := e.occ.All()
	if len(got) != 2 {
		t.Fatalf("occurrences = %+v", got)
	}
	for i, who := range []user.User{e.owner, e.other} {
		o := got[i]
		if !o.Kind.IsCommentAdded() || o.WorkspaceID != e.ws || o.ProjectID != e.p.ID || o.TaskID != e.t.ID || o.Snapshot.Status != e.t.StatusID {
			t.Errorf("occurrence[%d] = %+v", i, o)
		}
		if !o.Actor.Kind.IsUser() || o.Actor.Principal != who.ID.Principal() || o.Depth != i {
			t.Errorf("occurrence[%d] actor = %+v, depth = %d", i, o.Actor, o.Depth)
		}
	}
}

// コメント(人・ルール)の出来事の写しは、そのときタスクに紐づいた PR の数を持つ。
func TestService_OccurrenceCarriesPullRequestCounts(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.prs.Counts = github.PullRequestCounts{Draft: 1, Closed: 1}
	if _, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.t.ID, comment.ID{}, false, body(t, "人"), nil); err != nil {
		t.Fatal(err)
	}
	if posted, err := e.svc.PostAutomation(ctx, e.ws, e.p.ID, uuid.New(), e.t.ID, body(t, "ルール")); err != nil || !posted {
		t.Fatalf("PostAutomation = %v, %v", posted, err)
	}
	got := e.occ.All()
	if len(got) != 2 {
		t.Fatalf("occurrences = %+v", got)
	}
	for i, o := range got {
		if o.Snapshot.PullRequests != e.prs.Counts {
			t.Errorf("occurrence[%d] pull requests = %+v, want %+v", i, o.Snapshot.PullRequests, e.prs.Counts)
		}
	}
}

// 本人でない人はコメントを直せず消せない(ErrForbidden)。イベントも出ない。
func TestEdit_ByOtherIsForbidden(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	rec, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.t.ID, comment.ID{}, false, body(t, "本人のコメント"), nil)
	if err != nil {
		t.Fatal(err)
	}
	before := len(e.rec.Events())
	if _, err := e.svc.Edit(ctx, e.other.ID, e.ws, rec.Comment.ID, body(t, "書き換え")); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("edit: got %v, want ErrForbidden", err)
	}
	if err := e.svc.Delete(ctx, e.other.ID, e.ws, rec.Comment.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("delete: got %v, want ErrForbidden", err)
	}
	if len(e.rec.Events()) != before {
		t.Errorf("events = %+v", e.rec.Events())
	}
	list, err := e.svc.List(ctx, e.other.ID, e.ws, e.t.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Comment.Body.String() != "本人のコメント" {
		t.Errorf("list = %+v", list)
	}
}

// ルールとしてコメントを書くと、作者がルールのコメントが残り、出来事(行為者はルール、段数は ctx の段数)と
// CommentChanged が出る。人はそのコメントを編集・削除できない。消えたタスクには書かず (false, nil)。
func TestService_PostAutomation(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	rule := uuid.New()
	posted, err := e.svc.PostAutomation(app.WithChainDepth(ctx, 2), e.ws, e.p.ID, rule, e.t.ID, body(t, "自動のコメント"))
	if err != nil || !posted {
		t.Fatalf("PostAutomation = %v, %v", posted, err)
	}
	list, err := e.svc.List(ctx, e.owner.ID, e.ws, e.t.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	c := list[0].Comment
	if !c.ByRule() || c.Rule != rule || c.Body.String() != "自動のコメント" {
		t.Errorf("comment = %+v", c)
	}
	occ := e.occ.All()
	if len(occ) != 1 || !occ[0].Kind.IsCommentAdded() || occ[0].Actor != activity.ByRule(rule) || occ[0].Depth != 2 {
		t.Errorf("occurrences = %+v", occ)
	}
	if ev := e.rec.Events(); len(ev) != 1 {
		t.Errorf("events = %+v", ev)
	} else if cc, ok := ev[0].(app.CommentChanged); !ok || cc.CommentID != c.ID {
		t.Errorf("event = %#v", ev[0])
	}
	if _, err := e.svc.Edit(ctx, e.owner.ID, e.ws, c.ID, body(t, "直す")); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Edit: err = %v, want ErrForbidden", err)
	}
	if err := e.svc.Delete(ctx, e.owner.ID, e.ws, c.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Delete: err = %v, want ErrForbidden", err)
	}

	if posted, err := e.svc.PostAutomation(ctx, e.ws, e.p.ID, rule, task.NewID(), body(t, "無い")); err != nil || posted {
		t.Errorf("消えたタスク: PostAutomation = %v, %v, want (false, nil)", posted, err)
	}
	if len(e.occ.All()) != 1 || len(e.rec.Events()) != 1 {
		t.Errorf("消えたタスクに書いた: occurrences %d, events %d", len(e.occ.All()), len(e.rec.Events()))
	}
}
