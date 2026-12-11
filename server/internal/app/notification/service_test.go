package appnotification_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/label/labeltest"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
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
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type serviceEnv struct {
	svc                     *appnotification.Service
	owner, viewer, outsider user.User
	ws                      workspace.ID
	pub, priv               task.Task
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

// newServiceEnv は owner(ワークスペース管理者。両方のプロジェクトのオーナー)と viewer(Viewer)がいるワークスペースに、
// 公開プロジェクトのタスク pub と非公開プロジェクトのタスク priv を作る。outsider はメンバーでない。
func newServiceEnv(t *testing.T) serviceEnv {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	teams := teamtest.NewTeams()
	projectRepo := projecttest.NewProjects(teams)
	statuses := statustest.NewStatuses()
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(),
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statuses)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teams, wsRepo.Tx(), &apptest.Recorder{})
	taskRepo := tasktest.NewTasks(projectRepo, time.Now)
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teams, Statuses: statuses, Labels: labeltest.NewLabels(), Properties: propertytest.NewProperties(), Tx: wsRepo.Tx(),
		Now: time.Now, Events: &apptest.Recorder{}, Notifier: notificationtest.Noop{},
	})
	e := serviceEnv{
		svc: appnotification.NewService(appnotification.Deps{
			Repo: notificationtest.NewRepository(), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: wsRepo.Tx(),
		}),
		owner:    seedUser(t, users, "Owner", true),
		viewer:   seedUser(t, users, "Viewer", false),
		outsider: seedUser(t, users, "Outsider", false),
	}
	name, _ := workspace.NewName("開発")
	ws, err := workspaces.Create(ctx, e.owner.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: e.viewer.ID.Principal(), DisplayName: e.viewer.Profile.DisplayName, Role: access.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	newTask := func(key string, vis project.Visibility) task.Task {
		k, _ := project.NewKey(key)
		pn, _ := project.NewName(key)
		v, err := projects.Create(ctx, e.owner.ID, e.ws, k, pn, project.Description{}, calendar.Period{}, vis)
		if err != nil {
			t.Fatal(err)
		}
		title, _ := task.NewTitle("タスク")
		tv, err := tasks.Create(ctx, e.owner.ID, e.ws, v.Project.ID, apptask.NewTask{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return tv.Task
	}
	e.pub = newTask("PUB", project.VisibilityPublic)
	e.priv = newTask("PRIV", project.VisibilityPrivate)
	return e
}

// 見られる人は Viewer でも購読と解除ができる(PermProjectRead だけで足りる)。
func TestSubscription_ViewerCanSubscribe(t *testing.T) {
	ctx := context.Background()
	e := newServiceEnv(t)
	if err := e.svc.Subscribe(ctx, e.viewer.ID, e.ws, e.pub.ID); err != nil {
		t.Fatal(err)
	}
	if on, err := e.svc.Subscription(ctx, e.viewer.ID, e.ws, e.pub.ID); err != nil || !on {
		t.Fatalf("after subscribe: %v, %v", on, err)
	}
	// 2 回目の購読も、購読していないときの解除もエラーにしない。
	if err := e.svc.Subscribe(ctx, e.viewer.ID, e.ws, e.pub.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := e.svc.Unsubscribe(ctx, e.viewer.ID, e.ws, e.pub.ID); err != nil {
			t.Fatal(err)
		}
	}
	if on, err := e.svc.Subscription(ctx, e.viewer.ID, e.ws, e.pub.ID); err != nil || on {
		t.Fatalf("after unsubscribe: %v, %v", on, err)
	}
}

// 見られないプロジェクトのタスクとメンバーでない人には、購読の参照・購読・解除のどれも ErrNotFound。
func TestSubscription_HiddenIsNotFound(t *testing.T) {
	ctx := context.Background()
	e := newServiceEnv(t)
	cases := []struct {
		name  string
		actor user.ID
		id    task.ID
	}{
		{"非公開の非参加者", e.viewer.ID, e.priv.ID},
		{"非メンバー", e.outsider.ID, e.pub.ID},
	}
	for _, c := range cases {
		if _, err := e.svc.Subscription(ctx, c.actor, e.ws, c.id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: get %v", c.name, err)
		}
		if err := e.svc.Subscribe(ctx, c.actor, e.ws, c.id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: subscribe %v", c.name, err)
		}
		if err := e.svc.Unsubscribe(ctx, c.actor, e.ws, c.id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: unsubscribe %v", c.name, err)
		}
	}
}
