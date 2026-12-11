package apptask_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/label/labeltest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/app/project/projecttest"
	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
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
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type env struct {
	svc          *apptask.Service
	properties   *appproperty.Service
	statuses     *statustest.Statuses
	admin, owner user.User
	ws           workspace.ID
	p            project.Project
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

// newEnv は admin(ワークスペース管理者)と owner(member)がいる、既定のステータス入りのワークスペースと、owner が
// オーナーの公開プロジェクト p を作る。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	teams := teamtest.NewTeams()
	projectRepo := projecttest.NewProjects(teams)
	statuses := statustest.NewStatuses()
	propertyRepo := propertytest.NewProperties()
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(),
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statuses)}, nil, time.Now)
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teams, wsRepo.Tx())
	e := env{
		svc: apptask.NewService(apptask.Deps{
			Repo: tasktest.NewTasks(projectRepo, time.Now), Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
			Teams: teams, Statuses: statuses, Labels: labeltest.NewLabels(), Properties: propertyRepo, Tx: wsRepo.Tx(), Now: time.Now,
		}),
		properties: appproperty.NewService(propertyRepo, workspaces, wsRepo, projects, projectRepo, wsRepo.Tx()),
		statuses:   statuses,
		admin:      seedUser(t, users, "Admin", true),
		owner:      seedUser(t, users, "Owner", false),
	}
	name, _ := workspace.NewName("開発")
	ws, err := workspaces.Create(ctx, e.admin.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: e.owner.ID.Principal(), DisplayName: e.owner.Profile.DisplayName, Role: access.RoleMember}); err != nil {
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
	return e
}

func (e env) create(t *testing.T, raw string) apptask.TaskView {
	t.Helper()
	title, _ := task.NewTitle(raw)
	v, err := e.svc.Create(context.Background(), e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (e env) updated(t *testing.T, id task.ID) []activity.Entry {
	t.Helper()
	list, err := e.svc.Activities(context.Background(), e.owner.ID, e.ws, id)
	if err != nil {
		t.Fatal(err)
	}
	out := []activity.Entry{}
	for _, a := range list {
		if a.Kind.IsUpdated() {
			out = append(out, a)
		}
	}
	return out
}

// タイトルとステータスを変えると、履歴が 1 行増え、変更は 2 つで、行為者は操作した人。
func TestUpdate_WritesActivity(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "最初")
	set, _ := e.statuses.LoadSet(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin))
	inProgress := set.DefaultOf(status.CategoryInProgress)
	title, _ := task.NewTitle("改名")
	got, err := e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{
		Title: title, SetTitle: true,
		Fields: apptask.Fields{Status: inProgress.ID, SetStatus: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Task.Title.String() != "改名" || got.Task.StatusID != inProgress.ID || got.Key.String() != "TM-1" {
		t.Errorf("view = %+v", got)
	}
	list := e.updated(t, v.Task.ID)
	if len(list) != 1 {
		t.Fatalf("updated entries = %+v", list)
	}
	a := list[0]
	if len(a.Changes) != 2 || a.Changes[0].Field != activity.FieldTitle || a.Changes[1].Field != activity.FieldStatus {
		t.Errorf("changes = %+v", a.Changes)
	}
	if !a.Actor.Kind.IsUser() || a.Actor.Principal != e.owner.ID.Principal() {
		t.Errorf("actor = %+v", a.Actor)
	}
}

// 値の変わらない更新は履歴を足さない。
func TestUpdate_NoChangeNoActivity(t *testing.T) {
	e := newEnv(t)
	v := e.create(t, "同じ")
	title, _ := task.NewTitle("同じ")
	if _, err := e.svc.Update(context.Background(), e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Title: title, SetTitle: true}); err != nil {
		t.Fatal(err)
	}
	if list := e.updated(t, v.Task.ID); len(list) != 0 {
		t.Errorf("updated entries = %+v", list)
	}
}

// プロジェクトでの選択を外したプロパティの値は表示に出ず、選択し直すと元の値が出る。
func TestGet_HidesUnselectedProperty(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	pn, _ := property.NewName("メモ")
	d, err := e.properties.CreateShared(ctx, e.admin.ID, e.ws, pn, property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	selectProps := func(ids ...property.ID) {
		t.Helper()
		if _, err := e.properties.SetSelection(ctx, e.owner.ID, e.ws, e.p.ID, ids); err != nil {
			t.Fatal(err)
		}
	}
	props := func(id task.ID) []apptask.VisibleProperty {
		t.Helper()
		v, err := e.svc.Get(ctx, e.owner.ID, e.ws, id)
		if err != nil {
			t.Fatal(err)
		}
		return v.Properties
	}
	selectProps(d.ID)
	v := e.create(t, "値あり")
	_, err = e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Fields: apptask.Fields{
		Properties: map[property.ID]apptask.PropertyInput{d.ID: {Raw: json.RawMessage(`"覚え書き"`)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := props(v.Task.ID); len(got) != 1 || string(got[0].Value.JSON()) != `"覚え書き"` {
		t.Fatalf("selected: %+v", got)
	}

	selectProps()
	if got := props(v.Task.ID); len(got) != 0 {
		t.Errorf("unselected property is shown: %+v", got)
	}

	selectProps(d.ID)
	if got := props(v.Task.ID); len(got) != 1 || got[0].Definition.ID != d.ID || string(got[0].Value.JSON()) != `"覚え書き"` {
		t.Errorf("reselected: %+v", got)
	}
}

// マイタスクは本人が担当のタスクだけを返し、キーで引いたタスクは ID で引いたときと同じ表示になる。
func TestMyTasksAndGetByKey(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.create(t, "担当なし")
	mine := e.create(t, "自分の担当")
	_, err := e.svc.Update(ctx, e.owner.ID, e.ws, mine.Task.ID, apptask.Patch{Fields: apptask.Fields{
		Assignees: []task.Assignee{{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}}, SetAssignees: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	list, err := e.svc.MyTasks(ctx, e.owner.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Task.ID != mine.Task.ID || list[0].Key.String() != "TM-2" {
		t.Errorf("my tasks = %+v", list)
	}
	if list, err := e.svc.MyTasks(ctx, e.admin.ID, e.ws); err != nil || len(list) != 0 {
		t.Errorf("admin's my tasks = %+v, %v", list, err)
	}

	key, _ := task.ParseKey("TM-2")
	got, err := e.svc.GetByKey(ctx, e.admin.ID, e.ws, key)
	if err != nil {
		t.Fatal(err)
	}
	byID, err := e.svc.Get(ctx, e.admin.ID, e.ws, mine.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Task.ID != byID.Task.ID || got.Key != byID.Key || len(task.Diff(got.Task, byID.Task)) != 0 {
		t.Errorf("by key = %+v, by id = %+v", got, byID)
	}
	missing, _ := task.ParseKey("TM-9")
	if _, err := e.svc.GetByKey(ctx, e.admin.ID, e.ws, missing); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing key: got %v, want ErrNotFound", err)
	}
}
