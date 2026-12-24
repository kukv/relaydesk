package apptask_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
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
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type env struct {
	svc          *apptask.Service
	deps         apptask.Deps
	wsRepo       *workspacetest.Workspaces
	projects     *appproject.Service
	properties   *appproperty.Service
	statuses     *statustest.Statuses
	labels       *labeltest.Labels
	rec          *apptest.Recorder
	occ          *apptest.Occurrences
	prs          *apptest.PullRequests
	notes        *actorNotifier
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
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statuses)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teams, projecttest.NoAgents{}, wsRepo.Tx(), &apptest.Recorder{})
	rec := &apptest.Recorder{}
	occ := &apptest.Occurrences{}
	prs := &apptest.PullRequests{}
	notes := &actorNotifier{}
	labels := labeltest.NewLabels()
	e := env{
		labels: labels,
		rec:    rec,
		occ:    occ,
		prs:    prs,
		notes:  notes,
		deps: apptask.Deps{
			Repo: tasktest.NewTasks(projectRepo, time.Now), Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
			Teams: teams, Statuses: statuses, Labels: labels, Properties: propertyRepo, Tx: wsRepo.Tx(), Now: time.Now, Events: rec, Notifier: notes, Attachments: attachmenttest.NoopCleaner{},
			Occurrences: occ, PullRequests: prs,
		},
		wsRepo:     wsRepo,
		projects:   projects,
		properties: appproperty.NewService(propertyRepo, workspaces, wsRepo, projects, projectRepo, wsRepo.Tx(), &apptest.Recorder{}),
		statuses:   statuses,
		admin:      seedUser(t, users, "Admin", true),
		owner:      seedUser(t, users, "Owner", false),
	}
	e.svc = apptask.NewService(e.deps)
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

// actorNotifier は Notifier に渡された行為者を、呼ばれた順に記録する。created は TaskCreated に渡されたタスク。
type actorNotifier struct {
	by      []activity.Actor
	created []task.Task
}

func (n *actorNotifier) TaskCreated(_ context.Context, _ access.ProjectScope, by activity.Actor, t task.Task) error {
	n.by = append(n.by, by)
	n.created = append(n.created, t)
	return nil
}

func (n *actorNotifier) TaskUpdated(_ context.Context, _ access.ProjectScope, by activity.Actor, _, _ task.Task) error {
	n.by = append(n.by, by)
	return nil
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
	listPage, err := e.svc.Activities(context.Background(), e.owner.ID, e.ws, id, apptask.ActivityPageRequest{})
	list := listPage.Items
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

// kindOf は記録した出来事のうち、is が真のものを記録した順に返す。
func (e env) kindOf(is func(occurrence.Kind) bool) []occurrence.Occurrence {
	out := []occurrence.Occurrence{}
	for _, o := range e.occ.All() {
		if is(o.Kind) {
			out = append(out, o)
		}
	}
	return out
}

// タスクを作ると、作った人による task_created の出来事が 1 件記録される。写しは作ったタスクの値。
func TestService_Create_RecordsOccurrence(t *testing.T) {
	e := newEnv(t)
	v := e.create(t, "作る")
	got := e.kindOf(occurrence.Kind.IsTaskCreated)
	if len(got) != 1 || len(e.occ.All()) != 1 {
		t.Fatalf("occurrences = %+v", e.occ.All())
	}
	o := got[0]
	if o.WorkspaceID != e.ws || o.ProjectID != e.p.ID || o.TaskID != v.Task.ID || o.Snapshot.Status != v.Task.StatusID || o.Snapshot.HasParent {
		t.Errorf("occurrence = %+v", o)
	}
	if !o.Actor.Kind.IsUser() || o.Actor.Principal != e.owner.ID.Principal() || o.Depth != 0 {
		t.Errorf("actor = %+v, depth = %d", o.Actor, o.Depth)
	}
}

// タスクの作成・変更の出来事の写しは、そのときタスクに紐づいた PR の数を持つ。
func TestService_OccurrenceCarriesPullRequestCounts(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.prs.Counts = github.PullRequestCounts{Open: 1, Merged: 2}
	v := e.create(t, "数える")
	renamed, _ := task.NewTitle("数え直す")
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Title: renamed, SetTitle: true}); err != nil {
		t.Fatal(err)
	}
	all := e.occ.All()
	if len(all) != 2 {
		t.Fatalf("occurrences = %+v", all)
	}
	for _, o := range all {
		if o.Snapshot.PullRequests != e.prs.Counts {
			t.Errorf("%s snapshot pull requests = %+v, want %+v", o.Kind, o.Snapshot.PullRequests, e.prs.Counts)
		}
	}
}

// 変わった Update は task_updated の出来事を 1 件記録し、変わらない Update は記録しない。
func TestService_Update_RecordsOccurrence(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "変える")
	set, _ := e.statuses.LoadSet(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin))
	inProgress := set.DefaultOf(status.CategoryInProgress)
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Fields: apptask.Fields{Status: inProgress.ID, SetStatus: true}}); err != nil {
		t.Fatal(err)
	}
	got := e.kindOf(occurrence.Kind.IsTaskUpdated)
	if len(got) != 1 {
		t.Fatalf("updated occurrences = %+v", got)
	}
	o := got[0]
	if _, ok := o.Changed(activity.FieldStatus); !ok || o.TaskID != v.Task.ID || o.Snapshot.Status != inProgress.ID {
		t.Errorf("occurrence = %+v", o)
	}
	if !o.Actor.Kind.IsUser() || o.Actor.Principal != e.owner.ID.Principal() || o.Depth != 0 {
		t.Errorf("actor = %+v, depth = %d", o.Actor, o.Depth)
	}

	title := v.Task.Title
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Title: title, SetTitle: true}); err != nil {
		t.Fatal(err)
	}
	if got := e.kindOf(occurrence.Kind.IsTaskUpdated); len(got) != 1 {
		t.Fatalf("no-change update recorded: %+v", got)
	}
}

// text のプロパティの値を入れた・消した変更の出来事は、変わったことだけを残して前後の値を落とし、写しの値はハッシュにする。
func TestService_Update_OccurrenceDropsTextValues(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	pn, _ := property.NewName("メモ")
	d, err := e.properties.CreateShared(ctx, e.admin.ID, e.ws, pn, property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.properties.SetSelection(ctx, e.owner.ID, e.ws, e.p.ID, []property.ID{d.ID}); err != nil {
		t.Fatal(err)
	}
	v := e.create(t, "値を入れる")
	for _, in := range []apptask.PropertyInput{{Raw: json.RawMessage(`"覚え書き"`)}, {Clear: true}} {
		if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Fields: apptask.Fields{
			Properties: map[property.ID]apptask.PropertyInput{d.ID: in},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	got := e.kindOf(occurrence.Kind.IsTaskUpdated)
	if len(got) != 2 {
		t.Fatalf("updated occurrences = %+v", got)
	}
	for i, o := range got {
		c, ok := o.Changed(activity.PropertyField(uuid.UUID(d.ID)))
		if !ok || string(c.From) != "null" || string(c.To) != "null" {
			t.Errorf("%d: property change = %+v, %v; want null → null", i, c, ok)
		}
	}
	if pv, ok := got[0].Snapshot.Properties[d.ID]; !ok || !pv.IsHashed() {
		t.Errorf("snapshot value = %s (hashed %v), %v", pv.JSON(), pv.IsHashed(), ok)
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

// 条件で探すと、見られるプロジェクトのタスクのうち条件に合うものだけを番号順に返す。アーカイブしたプロジェクトの
// タスクは出ない。メンバーでない人は ErrNotFound。
func TestFind(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.create(t, "期限なし")
	dated := e.create(t, "期限あり")
	due, _ := calendar.ParseDate("2026-12-20")
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, dated.Task.ID, apptask.Patch{Fields: apptask.Fields{
		Due: due, HasDue: true, SetDue: true,
	}}); err != nil {
		t.Fatal(err)
	}
	keys := func(vs []apptask.SummaryView) []string {
		out := []string{}
		for _, v := range vs {
			out = append(out, v.Key.String())
		}
		return out
	}

	all, err := e.svc.Find(ctx, e.owner.ID, e.ws, task.NewFilter(nil, nil, nil, task.DueCondition{}), apptask.PageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(all.Items); !slices.Equal(got, []string{"TM-1", "TM-2"}) {
		t.Errorf("all = %v", got)
	}
	got, err := e.svc.Find(ctx, e.owner.ID, e.ws, task.NewFilter(nil, nil, nil, task.NoDue()), apptask.PageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(keys(got.Items), []string{"TM-1"}) {
		t.Errorf("no due = %v", keys(got.Items))
	}

	if _, err := e.projects.Archive(ctx, e.owner.ID, e.ws, e.p.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Find(ctx, e.owner.ID, e.ws, task.Filter{}, apptask.PageRequest{}); err != nil || len(got.Items) != 0 {
		t.Errorf("archived project = %v, %v", keys(got.Items), err)
	}
	if _, err := e.svc.Find(ctx, user.ID(uuid.New()), e.ws, task.Filter{}, apptask.PageRequest{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("outsider: err = %v, want ErrNotFound", err)
	}
}

// 条件で探すと、1 回に調べるのは 1,000 件まで。そこまでに合うものが無くても、続きのカーソルを返して先を読める。
// 途中のバッチに合うものが無くても読み進める。
func TestFind_ScanLimit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	early, _ := calendar.ParseDate("2026-12-20")
	late, _ := calendar.ParseDate("2026-12-31")
	title, _ := task.NewTitle("x")
	for n := 1; n <= 1001; n++ {
		in := apptask.NewTask{Title: title}
		switch n {
		case 201:
			in.Fields = apptask.Fields{Due: early, HasDue: true, SetDue: true}
		case 1001:
			in.Fields = apptask.Fields{Due: late, HasDue: true, SetDue: true}
		}
		if _, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.p.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	find := func(due calendar.Date, after task.Cursor) ([]string, task.Cursor) {
		t.Helper()
		cond, err := task.DueBetween(due, true, due, true)
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.svc.Find(ctx, e.owner.ID, e.ws, task.NewFilter(nil, nil, nil, cond), apptask.PageRequest{After: after})
		if err != nil {
			t.Fatal(err)
		}
		keys := []string{}
		for _, v := range got.Items {
			keys = append(keys, v.Key.String())
		}
		return keys, got.Next
	}

	// 101 件目より後にだけ合うものがある。
	keys, next := find(early, task.Cursor{})
	if !slices.Equal(keys, []string{"TM-201"}) || next.Number().Int() != 1000 {
		t.Errorf("early = %v, next after %d", keys, next.Number().Int())
	}
	keys, next = find(late, task.Cursor{})
	if len(keys) != 0 || next.IsZero() {
		t.Fatalf("late page 1 = %v, next %q, want empty with cursor", keys, next)
	}
	if keys, last := find(late, next); !slices.Equal(keys, []string{"TM-1001"}) || !last.IsZero() {
		t.Errorf("late page 2 = %v, next %q", keys, last)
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
	list, err := e.svc.MyTasks(ctx, e.owner.ID, e.ws, apptask.PageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Task.ID != mine.Task.ID || list.Items[0].Key.String() != "TM-2" {
		t.Errorf("my tasks = %+v", list)
	}
	if list, err := e.svc.MyTasks(ctx, e.admin.ID, e.ws, apptask.PageRequest{}); err != nil || len(list.Items) != 0 {
		t.Errorf("admin's my tasks = %+v, %v", list, err)
	}

	// アーカイブしたプロジェクトのタスクは出ず、解除すれば戻る
	if _, err := e.projects.Archive(ctx, e.owner.ID, e.ws, e.p.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := e.svc.MyTasks(ctx, e.owner.ID, e.ws, apptask.PageRequest{}); err != nil || len(list.Items) != 0 {
		t.Errorf("my tasks of archived project = %+v, %v", list, err)
	}
	if _, err := e.projects.Unarchive(ctx, e.owner.ID, e.ws, e.p.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := e.svc.MyTasks(ctx, e.owner.ID, e.ws, apptask.PageRequest{}); err != nil || len(list.Items) != 1 {
		t.Errorf("my tasks after unarchive = %+v, %v", list, err)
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

// relationEntries はタスクの履歴のうち、関連の追加・削除の行を返す。
func (e env) relationEntries(t *testing.T, id task.ID) []activity.Entry {
	t.Helper()
	listPage, err := e.svc.Activities(context.Background(), e.owner.ID, e.ws, id, apptask.ActivityPageRequest{})
	list := listPage.Items
	if err != nil {
		t.Fatal(err)
	}
	out := []activity.Entry{}
	for _, a := range list {
		if a.Kind.IsRelationAdded() || a.Kind.IsRelationRemoved() {
			out = append(out, a)
		}
	}
	return out
}

// 関連を足すと両方のタスクから見え、両方の履歴に相手の ID を持つ relation_added が残る。外すと relation_removed が残る。
func TestAddRemoveRelation_RecordsBothTasks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a, b := e.create(t, "A").Task, e.create(t, "B").Task
	r, err := e.svc.AddRelation(ctx, e.owner.ID, e.ws, a.ID, b.ID, task.RelationBlocks)
	if err != nil {
		t.Fatal(err)
	}
	if r.From != a.ID || r.To != b.ID {
		t.Fatalf("relation = %+v", r)
	}
	for _, c := range []struct{ id, other task.ID }{{a.ID, b.ID}, {b.ID, a.ID}} {
		rels, err := e.svc.Relations(ctx, e.owner.ID, e.ws, c.id)
		if err != nil || len(rels) != 1 || rels[0].ID != r.ID {
			t.Errorf("relations of %s = %+v, %v", c.id, rels, err)
		}
		got := e.relationEntries(t, c.id)
		if len(got) != 1 || !got[0].Kind.IsRelationAdded() || got[0].RelatedTaskID != uuid.UUID(c.other) {
			t.Errorf("entries of %s = %+v", c.id, got)
		}
	}
	if err := e.svc.RemoveRelation(ctx, e.owner.ID, e.ws, b.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, other task.ID }{{a.ID, b.ID}, {b.ID, a.ID}} {
		got := e.relationEntries(t, c.id)
		if len(got) != 2 || !got[1].Kind.IsRelationRemoved() || got[1].RelatedTaskID != uuid.UUID(c.other) {
			t.Errorf("entries of %s after remove = %+v", c.id, got)
		}
	}
	if err := e.svc.RemoveRelation(ctx, e.owner.ID, e.ws, a.ID, r.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("remove twice: err = %v, want ErrNotFound", err)
	}
}

// 重複扱いのステータスは重複元が要り、重複元はそのステータスと一緒にしか指定できない。新しい親とも同時に指定できない。
// 正しく指定すると、ステータスが変わり、重複元への duplicate の関連ができる。
func TestUpdate_DuplicateOf(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	x, orig, parent := e.create(t, "重複").Task, e.create(t, "元").Task, e.create(t, "親").Task
	set, _ := e.statuses.LoadSet(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin))
	var dup status.Status
	for _, s := range set.Statuses {
		if s.Duplicate {
			dup = s
		}
	}
	for name, p := range map[string]apptask.Patch{
		"status only":      {Fields: apptask.Fields{Status: dup.ID, SetStatus: true}},
		"duplicateOf only": {DuplicateOf: orig.ID, HasDuplicateOf: true},
		"with parent": {
			DuplicateOf: orig.ID, HasDuplicateOf: true, Parent: parent.ID, HasParent: true, SetParent: true,
			Fields: apptask.Fields{Status: dup.ID, SetStatus: true},
		},
	} {
		if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, x.ID, p); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}
	got, err := e.svc.Update(ctx, e.owner.ID, e.ws, x.ID, apptask.Patch{
		DuplicateOf: orig.ID, HasDuplicateOf: true, Fields: apptask.Fields{Status: dup.ID, SetStatus: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Task.StatusID != dup.ID {
		t.Errorf("status = %s, want %s", got.Task.StatusID, dup.ID)
	}
	rels, err := e.svc.Relations(ctx, e.owner.ID, e.ws, orig.ID)
	if err != nil || len(rels) != 1 || rels[0].From != x.ID || !rels[0].Kind.IsDuplicate() {
		t.Errorf("relations of the original = %+v, %v", rels, err)
	}
	if got := e.relationEntries(t, orig.ID); len(got) != 1 || got[0].RelatedTaskID != uuid.UUID(x.ID) {
		t.Errorf("entries of the original = %+v", got)
	}
}

// 移したタスクは旧キーで引ける。見えない移し先への移動は ErrNotFound。
func TestMove_OldKeyResolves(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	x := e.create(t, "移す")
	key, _ := project.NewKey("MV")
	name, _ := project.NewName("MV")
	mv, err := e.projects.Create(ctx, e.owner.ID, e.ws, key, name, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	key, _ = project.NewKey("PV")
	pv, err := e.projects.Create(ctx, e.admin.ID, e.ws, key, name, project.Description{}, calendar.Period{}, project.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Move(ctx, e.owner.ID, e.ws, x.Task.ID, pv.Project.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("move to a hidden project: got %v, want ErrNotFound", err)
	}
	v, err := e.svc.Move(ctx, e.owner.ID, e.ws, x.Task.ID, mv.Project.ID)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := task.ParseKey("TM-1")
	got, err := e.svc.GetByKey(ctx, e.owner.ID, e.ws, old)
	if err != nil {
		t.Fatal(err)
	}
	if got.Task.ID != x.Task.ID || got.Key != v.Key || v.Key.String() != "MV-1" {
		t.Errorf("TM-1 resolved to %s, moved to %s", got.Key.String(), v.Key.String())
	}
}

// 出したイベントを、events[from:] の分だけ返す。
func (e env) eventsSince(from int) []app.Event {
	return e.rec.Events()[from:]
}

func TestCreate_PublishesTaskChanged(t *testing.T) {
	e := newEnv(t)
	v := e.create(t, "作る")
	want := []app.Event{app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: v.Task.ID}}
	if got := e.eventsSince(0); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

// 変わらない更新と、権限が無くて失敗した操作は、何も出さない。
func TestUpdate_NoChange_PublishesNothing(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "そのまま")
	n := len(e.rec.Events())
	title := v.Task.Title
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Title: title, SetTitle: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(ctx, user.ID(uuid.New()), e.ws, v.Task.ID, apptask.Patch{Title: title, SetTitle: true}); err == nil {
		t.Fatal("update by an outsider succeeded")
	}
	if got := e.eventsSince(n); len(got) != 0 {
		t.Errorf("events = %+v, want none", got)
	}
}

func TestUpdate_Change_PublishesTaskChanged(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "変える")
	n := len(e.rec.Events())
	title, _ := task.NewTitle("変えた")
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Title: title, SetTitle: true}); err != nil {
		t.Fatal(err)
	}
	want := []app.Event{app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: v.Task.ID}}
	if got := e.eventsSince(n); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

func TestDelete_PublishesTaskRemoved(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "消す")
	n := len(e.rec.Events())
	if err := e.svc.Delete(ctx, user.ID(uuid.New()), e.ws, v.Task.ID); err == nil {
		t.Fatal("delete by an outsider succeeded")
	}
	if got := e.eventsSince(n); len(got) != 0 {
		t.Fatalf("events after a failed delete = %+v, want none", got)
	}
	if err := e.svc.Delete(ctx, e.owner.ID, e.ws, v.Task.ID); err != nil {
		t.Fatal(err)
	}
	want := []app.Event{app.TaskRemoved{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: v.Task.ID}}
	if got := e.eventsSince(n); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

// 移すと、移したタスクごと(子も)に、移し元の TaskRemoved と移し先の TaskChanged が出る。
func TestMove_PublishesRemovedFromSourceAndChangedInTarget(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	parent := e.create(t, "親").Task
	title, _ := task.NewTitle("子")
	child, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title, Parent: parent.ID, HasParent: true})
	if err != nil {
		t.Fatal(err)
	}
	key, _ := project.NewKey("MV")
	name, _ := project.NewName("MV")
	mv, err := e.projects.Create(ctx, e.owner.ID, e.ws, key, name, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	n := len(e.rec.Events())
	if _, err := e.svc.Move(ctx, user.ID(uuid.New()), e.ws, parent.ID, mv.Project.ID); err == nil {
		t.Fatal("move by an outsider succeeded")
	}
	if got := e.eventsSince(n); len(got) != 0 {
		t.Fatalf("events after a failed move = %+v, want none", got)
	}
	if _, err := e.svc.Move(ctx, e.owner.ID, e.ws, parent.ID, mv.Project.ID); err != nil {
		t.Fatal(err)
	}
	want := []app.Event{
		app.TaskRemoved{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: parent.ID},
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: mv.Project.ID, TaskID: parent.ID},
		app.TaskRemoved{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: child.Task.ID},
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: mv.Project.ID, TaskID: child.Task.ID},
	}
	if got := e.eventsSince(n); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

// 別のプロジェクトのタスクとの関連は、それぞれのプロジェクトで TaskChanged を出す。外すときも同じ。
func TestAddRelation_PublishesBothTasks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a := e.create(t, "A").Task
	key, _ := project.NewKey("MV")
	name, _ := project.NewName("MV")
	mv, err := e.projects.Create(ctx, e.owner.ID, e.ws, key, name, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	title, _ := task.NewTitle("B")
	b, err := e.svc.Create(ctx, e.owner.ID, e.ws, mv.Project.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	n := len(e.rec.Events())
	if _, err := e.svc.AddRelation(ctx, user.ID(uuid.New()), e.ws, a.ID, b.Task.ID, task.RelationBlocks); err == nil {
		t.Fatal("add relation by an outsider succeeded")
	}
	if got := e.eventsSince(n); len(got) != 0 {
		t.Fatalf("events after a failed add = %+v, want none", got)
	}
	r, err := e.svc.AddRelation(ctx, e.owner.ID, e.ws, a.ID, b.Task.ID, task.RelationBlocks)
	if err != nil {
		t.Fatal(err)
	}
	want := []app.Event{
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: a.ID},
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: mv.Project.ID, TaskID: b.Task.ID},
	}
	if got := e.eventsSince(n); !reflect.DeepEqual(got, want) {
		t.Errorf("events after add = %+v, want %+v", got, want)
	}
	n = len(e.rec.Events())
	if err := e.svc.RemoveRelation(ctx, e.owner.ID, e.ws, b.Task.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	want = []app.Event{
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: mv.Project.ID, TaskID: b.Task.ID},
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: a.ID},
	}
	if got := e.eventsSince(n); !reflect.DeepEqual(got, want) {
		t.Errorf("events after remove = %+v, want %+v", got, want)
	}
}

// 重複元を指定した更新は、重複扱いにしたタスクと重複元の両方を出す。
func TestUpdate_DuplicateOf_PublishesBothTasks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	x, orig := e.create(t, "重複").Task, e.create(t, "元").Task
	set, _ := e.statuses.LoadSet(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin))
	var dup status.Status
	for _, s := range set.Statuses {
		if s.Duplicate {
			dup = s
		}
	}
	n := len(e.rec.Events())
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, x.ID, apptask.Patch{
		DuplicateOf: orig.ID, HasDuplicateOf: true, Fields: apptask.Fields{Status: dup.ID, SetStatus: true},
	}); err != nil {
		t.Fatal(err)
	}
	want := []app.Event{
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: x.ID},
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: orig.ID},
	}
	if got := e.eventsSince(n); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

// setStatus は status を st にする Patch を作る build。呼ばれた今のタスクを got に入れる。
func setStatus(st status.ID, got *task.Task) func(task.Task) (apptask.Patch, bool, error) {
	return func(cur task.Task) (apptask.Patch, bool, error) {
		*got = cur
		return apptask.Patch{Fields: apptask.Fields{Status: st, SetStatus: true}}, true, nil
	}
}

// ルールとしてステータスを変えると保存され、履歴・通知の行為者はルール。ルールが起こした変更なので出来事は書かない
// (ルールの変更でルールを動かさない)。同じ値・build が ok=false・消えたタスク・別のプロジェクトのタスクは (false, nil) で、
// 何も書かない。
func TestService_ApplyAutomation(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "自動")
	set, _ := e.statuses.LoadSet(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin))
	inProgress := set.DefaultOf(status.CategoryInProgress)
	by := activity.ByRule(uuid.New())

	var seen task.Task
	changed, err := e.svc.ApplyAutomation(ctx, e.ws, e.p.ID, by, v.Task.ID, setStatus(inProgress.ID, &seen))
	if err != nil || !changed {
		t.Fatalf("ApplyAutomation = %v, %v", changed, err)
	}
	if seen.ID != v.Task.ID || seen.StatusID != v.Task.StatusID {
		t.Errorf("build に渡したタスク = %+v", seen)
	}
	got, err := e.svc.Get(ctx, e.owner.ID, e.ws, v.Task.ID)
	if err != nil || got.Task.StatusID != inProgress.ID {
		t.Fatalf("saved = %+v, %v", got.Task, err)
	}
	if list := e.updated(t, v.Task.ID); len(list) != 1 || list[0].Actor != by {
		t.Errorf("updated entries = %+v", list)
	}
	if occ := e.kindOf(occurrence.Kind.IsTaskUpdated); len(occ) != 0 {
		t.Errorf("occurrences = %+v, want none", occ)
	}
	if n := len(e.notes.by); n == 0 || e.notes.by[n-1] != by {
		t.Errorf("notifier actors = %+v", e.notes.by)
	}

	other, err := e.projects.Create(ctx, e.owner.ID, e.ws, mustKey(t, "OT"), mustName(t, "OT"), project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	events, entries, occs := len(e.rec.Events()), len(e.updated(t, v.Task.ID)), len(e.occ.All())
	noop := []struct {
		name  string
		pid   project.ID
		id    task.ID
		build func(task.Task) (apptask.Patch, bool, error)
	}{
		{"同じ値", e.p.ID, v.Task.ID, setStatus(inProgress.ID, &seen)},
		{"ok=false", e.p.ID, v.Task.ID, func(task.Task) (apptask.Patch, bool, error) { return apptask.Patch{}, false, nil }},
		{"消えたタスク", e.p.ID, task.NewID(), func(task.Task) (apptask.Patch, bool, error) {
			t.Error("build を呼んだ")
			return apptask.Patch{}, false, nil
		}},
		{"別のプロジェクト", other.Project.ID, v.Task.ID, func(task.Task) (apptask.Patch, bool, error) {
			t.Error("build を呼んだ")
			return apptask.Patch{}, false, nil
		}},
	}
	for _, tt := range noop {
		changed, err := e.svc.ApplyAutomation(ctx, e.ws, tt.pid, by, tt.id, tt.build)
		if err != nil || changed {
			t.Errorf("%s: ApplyAutomation = %v, %v, want (false, nil)", tt.name, changed, err)
		}
	}
	if len(e.rec.Events()) != events || len(e.updated(t, v.Task.ID)) != entries || len(e.occ.All()) != occs {
		t.Errorf("何も変えないときに書いた: events %d→%d, entries %d→%d, occurrences %d→%d",
			events, len(e.rec.Events()), entries, len(e.updated(t, v.Task.ID)), occs, len(e.occ.All()))
	}

	// 重複元の指定と親の変更は受けない。
	parent := e.create(t, "親")
	for name, p := range map[string]apptask.Patch{
		"重複元": {DuplicateOf: parent.Task.ID, HasDuplicateOf: true},
		"親":   {Parent: parent.Task.ID, HasParent: true, SetParent: true},
	} {
		_, err := e.svc.ApplyAutomation(ctx, e.ws, e.p.ID, by, v.Task.ID, func(task.Task) (apptask.Patch, bool, error) { return p, true, nil })
		if !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}
}

// 共通化した後も、人の Update の履歴・通知・出来事の行為者は人のまま。
func TestService_Update_StillByUser(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "人")
	title, _ := task.NewTitle("人が変えた")
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Title: title, SetTitle: true}); err != nil {
		t.Fatal(err)
	}
	me := activity.ByPrincipal(e.owner.ID.Principal())
	if list := e.updated(t, v.Task.ID); len(list) != 1 || list[0].Actor != me {
		t.Errorf("updated entries = %+v", list)
	}
	if occ := e.kindOf(occurrence.Kind.IsTaskUpdated); len(occ) != 1 || occ[0].Actor != me || occ[0].Depth != 0 {
		t.Errorf("occurrences = %+v", occ)
	}
	if n := len(e.notes.by); n != 2 || e.notes.by[0] != me || e.notes.by[1] != me {
		t.Errorf("notifier actors = %+v, want created and updated by the owner", e.notes.by)
	}
}

// ChildIDs は子タスクの ID を昇順に返す。
func TestService_ChildIDs(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	parent := e.create(t, "親")
	want := []task.ID{}
	for _, raw := range []string{"子1", "子2"} {
		title, _ := task.NewTitle(raw)
		c, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title, Parent: parent.Task.ID, HasParent: true})
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, c.Task.ID)
	}
	e.create(t, "無関係")
	slices.SortFunc(want, func(a, b task.ID) int { return slices.Compare(a[:], b[:]) })
	ps, err := e.projects.AutomationScope(ctx, e.ws, e.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.ChildIDs(ctx, ps, parent.Task.ID, 10)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("ChildIDs = %v, %v, want %v", got, err, want)
	}
	if got, err := e.svc.ChildIDs(ctx, ps, want[0], 10); err != nil || len(got) != 0 {
		t.Errorf("子の無いタスク: %v, %v", got, err)
	}
}

func mustKey(t *testing.T, raw string) project.Key {
	t.Helper()
	k, err := project.NewKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func mustName(t *testing.T, raw string) project.Name {
	t.Helper()
	n, err := project.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// PR の出来事は、自動化のスコープでタスクを読み、紐づいた PR の数を写しに入れて送信箱に書く(行為者は GitHub、段数 0)。
func TestService_RecordPullRequestOccurrence(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "PR")
	e.prs.Counts = github.PullRequestCounts{Merged: 1, Open: 1}
	err := e.svc.RecordPullRequestOccurrence(ctx, e.ws, e.p.ID, v.Task.ID, occurrence.KindPullRequestReviewed, occurrence.ReviewApproved)
	if err != nil {
		t.Fatal(err)
	}
	got := e.kindOf(occurrence.Kind.IsPullRequestReviewed)
	if len(got) != 1 {
		t.Fatalf("occurrences = %+v", got)
	}
	o := got[0]
	if o.TaskID != v.Task.ID || o.ProjectID != e.p.ID || o.Review != occurrence.ReviewApproved || o.Actor != activity.ByGitHub() ||
		o.Depth != 0 || o.Snapshot.PullRequests != e.prs.Counts || o.Snapshot.Status != v.Task.StatusID {
		t.Errorf("occurrence = %+v", o)
	}
}

// タスクが無い・別のプロジェクトにあるときは何もしない。
func TestService_RecordPullRequestOccurrence_TaskGone(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "消す")
	if err := e.svc.Delete(ctx, e.owner.ID, e.ws, v.Task.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordPullRequestOccurrence(ctx, e.ws, e.p.ID, v.Task.ID, occurrence.KindPullRequestMerged, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordPullRequestOccurrence(ctx, e.ws, project.ID(uuid.New()), task.ID(uuid.New()), occurrence.KindPullRequestMerged, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.kindOf(occurrence.Kind.IsPullRequestMerged); len(got) != 0 {
		t.Errorf("occurrences = %+v", got)
	}
}

// FindForPullRequest は、ワークスペースのどのプロジェクトのタスクも、プロジェクトの今のキーと番号で探す。無いキー・
// 無い番号・移す前の旧 ID・別のワークスペースでは見つからない。
func TestService_FindForPullRequest(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	moved := e.create(t, "1")
	v := e.create(t, "2")
	key := func(raw string) task.Key {
		k, err := task.ParseKey(raw)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	got, ok, err := e.svc.FindForPullRequest(ctx, e.ws, key("TM-2"))
	if err != nil || !ok || got.Task != v.Task.ID || got.Project != e.p.ID {
		t.Errorf("TM-2 = %+v, %v, %v; want %v in %v", got, ok, err, v.Task.ID, e.p.ID)
	}
	pk, _ := project.NewKey("MV")
	pn, _ := project.NewName("MV")
	mv, err := e.projects.Create(ctx, e.owner.ID, e.ws, pk, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Move(ctx, e.owner.ID, e.ws, moved.Task.ID, mv.Project.ID); err != nil {
		t.Fatal(err)
	}
	got, ok, err = e.svc.FindForPullRequest(ctx, e.ws, key("MV-1"))
	if err != nil || !ok || got.Task != moved.Task.ID || got.Project != mv.Project.ID {
		t.Errorf("MV-1 = %+v, %v, %v; want %v in %v", got, ok, err, moved.Task.ID, mv.Project.ID)
	}
	for _, raw := range []string{"TM-1", "TM-3", "XX-2"} {
		if _, ok, err := e.svc.FindForPullRequest(ctx, e.ws, key(raw)); err != nil || ok {
			t.Errorf("%s = %v, %v; want not found", raw, ok, err)
		}
	}
	if _, ok, err := e.svc.FindForPullRequest(ctx, workspace.ID(uuid.New()), key("TM-2")); err != nil || ok {
		t.Errorf("another workspace = %v, %v; want not found", ok, err)
	}
}

// RecordPullRequestLink は紐づけ・外しの履歴を足し、タスクの SSE の合図を出す。
func TestService_RecordPullRequestLink(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "PR")
	ps, err := e.projects.ProjectScope(ctx, e.owner.ID, e.ws, e.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	ref := activity.PullRequestRef{Repository: "acct/x", Number: 7, URL: "https://github.example/acct/x/pull/7"}
	before := len(e.rec.Events())
	if err := e.svc.RecordPullRequestLink(ctx, ps, activity.ByGitHub(), v.Task.ID, ref, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordPullRequestLink(ctx, ps, activity.ByPrincipal(e.owner.ID.Principal()), v.Task.ID, ref, false); err != nil {
		t.Fatal(err)
	}
	listPage, err := e.svc.Activities(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.ActivityPageRequest{})
	list := listPage.Items
	if err != nil {
		t.Fatal(err)
	}
	var kinds []activity.EntryKind
	for _, a := range list {
		if a.Kind.IsPullRequestLinked() || a.Kind.IsPullRequestUnlinked() {
			kinds = append(kinds, a.Kind)
			if a.PullRequest != ref {
				t.Errorf("ref = %+v", a.PullRequest)
			}
		}
	}
	if !slices.Equal(kinds, []activity.EntryKind{activity.EntryPullRequestLinked, activity.EntryPullRequestUnlinked}) {
		t.Errorf("kinds = %v", kinds)
	}
	if got := len(e.rec.Events()) - before; got != 2 {
		t.Errorf("events = %d, want 2", got)
	}
}

// adminScope はテストで fake を直接触るための、ワークスペース管理者のスコープ。
func (e env) adminScope() access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)
}

// newLabel はワークスペースのラベルを fake に直接作る。
func (e env) newLabel(t *testing.T, raw string) label.Label {
	t.Helper()
	n, _ := label.NewName(raw)
	c, _ := color.New("#123456")
	l, err := label.Create(e.adminScope(), n, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.labels.Create(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	return l
}

// clone は owner として複製する。
func (e env) clone(t *testing.T, id task.ID) apptask.TaskView {
	t.Helper()
	v, err := e.svc.Clone(context.Background(), e.owner.ID, e.ws, id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// 複製はタイトル・本文・ラベル・担当者・マイルストーンを写し、ステータスは既定の未着手、期間は写さず、番号は新しく取る。
func TestClone_CopiesDraftFields(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	set, _ := e.statuses.LoadSet(ctx, e.adminScope())
	done := set.DefaultOf(status.CategoryDone)
	l := e.newLabel(t, "bug")
	mn, _ := project.NewName("M1")
	m, err := e.projects.CreateMilestone(ctx, e.owner.ID, e.ws, e.p.ID, mn, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	src := e.create(t, "元")
	body, _ := task.NewBody("本文")
	start, _ := calendar.ParseDate("2026-12-01")
	owner := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}
	src, err = e.svc.Update(ctx, e.owner.ID, e.ws, src.Task.ID, apptask.Patch{Body: body, SetBody: true, Fields: apptask.Fields{
		Status: done.ID, SetStatus: true,
		Start: start, HasStart: true, SetStart: true,
		Labels: []label.ID{l.ID}, SetLabels: true,
		Assignees: []task.Assignee{owner}, SetAssignees: true,
		Milestone: m.ID, HasMilestone: true, SetMilestone: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := e.clone(t, src.Task.ID).Task
	if got.ID == src.Task.ID || got.Number == src.Task.Number || got.ProjectID != e.p.ID {
		t.Errorf("id/number/project = %v %v %v", got.ID, got.Number, got.ProjectID)
	}
	if got.Title != src.Task.Title || got.Body != src.Task.Body {
		t.Errorf("title/body = %q %q", got.Title, got.Body)
	}
	if !slices.Equal(got.Labels, []label.ID{l.ID}) || !slices.Equal(got.Assignees, []task.Assignee{owner}) {
		t.Errorf("labels/assignees = %v %v", got.Labels, got.Assignees)
	}
	if !got.HasMilestone || got.MilestoneID != m.ID {
		t.Errorf("milestone = %v %v", got.HasMilestone, got.MilestoneID)
	}
	if got.StatusID != set.DefaultOf(status.CategoryNotStarted).ID {
		t.Errorf("status = %v, want the default not started", got.StatusID)
	}
	if got.Period != (calendar.Period{}) {
		t.Errorf("period = %+v, want zero", got.Period)
	}
	if got.CreatedBy != e.owner.ID.Principal() {
		t.Errorf("created by = %+v", got.CreatedBy)
	}
}

// 選択を外したプロパティの値も、保存済みの値として複製に写る。
func TestClone_CopiesDeselectedProperty(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	pn, _ := property.NewName("メモ")
	d, err := e.properties.CreateShared(ctx, e.admin.ID, e.ws, pn, property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.properties.SetSelection(ctx, e.owner.ID, e.ws, e.p.ID, []property.ID{d.ID}); err != nil {
		t.Fatal(err)
	}
	src := e.create(t, "元")
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, src.Task.ID, apptask.Patch{Fields: apptask.Fields{
		Properties: map[property.ID]apptask.PropertyInput{d.ID: {Raw: json.RawMessage(`"覚え書き"`)}},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.properties.SetSelection(ctx, e.owner.ID, e.ws, e.p.ID, []property.ID{}); err != nil {
		t.Fatal(err)
	}
	got := e.clone(t, src.Task.ID).Task
	if v, ok := got.Properties[d.ID]; !ok || string(v.JSON()) != `"覚え書き"` {
		t.Errorf("properties = %+v", got.Properties)
	}
}

// 別のプロジェクトへ移したタスクは、元のプロジェクト専用のプロパティの値を持ち続ける。それも複製に写る。
func TestClone_MovedTaskKeepsOldProjectOnlyProperty(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	pn, _ := property.NewName("見積もり")
	d, err := e.properties.CreateForProject(ctx, e.owner.ID, e.ws, e.p.ID, pn, property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	src := e.create(t, "元")
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, src.Task.ID, apptask.Patch{Fields: apptask.Fields{
		Properties: map[property.ID]apptask.PropertyInput{d.ID: {Raw: json.RawMessage(`"3 日"`)}},
	}}); err != nil {
		t.Fatal(err)
	}
	key, _ := project.NewKey("MV")
	name, _ := project.NewName("MV")
	mv, err := e.projects.Create(ctx, e.owner.ID, e.ws, key, name, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Move(ctx, e.owner.ID, e.ws, src.Task.ID, mv.Project.ID); err != nil {
		t.Fatal(err)
	}
	got := e.clone(t, src.Task.ID).Task
	if v, ok := got.Properties[d.ID]; !ok || string(v.JSON()) != `"3 日"` {
		t.Errorf("properties = %+v", got.Properties)
	}
}

// 複製から元への cloned の関連が 1 件でき、両方の履歴に relation_added が 1 行ずつ残る。複製の履歴の先頭は created。
func TestClone_RelationAndActivities(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	src := e.create(t, "元").Task
	c := e.clone(t, src.ID).Task
	rels, err := e.svc.Relations(ctx, e.owner.ID, e.ws, c.ID)
	if err != nil || len(rels) != 1 || rels[0].From != c.ID || rels[0].To != src.ID || !rels[0].Kind.IsCloned() {
		t.Fatalf("relations = %+v, %v", rels, err)
	}
	for _, x := range []struct{ id, other task.ID }{{c.ID, src.ID}, {src.ID, c.ID}} {
		got := e.relationEntries(t, x.id)
		if len(got) != 1 || !got[0].Kind.IsRelationAdded() || got[0].RelatedTaskID != uuid.UUID(x.other) {
			t.Errorf("entries of %s = %+v", x.id, got)
		}
	}
	listPage, err := e.svc.Activities(ctx, e.owner.ID, e.ws, c.ID, apptask.ActivityPageRequest{})
	list := listPage.Items
	if err != nil || len(list) == 0 || !list[0].Kind.IsCreated() {
		t.Errorf("activities of the clone = %+v, %v", list, err)
	}
}

// 子タスクの複製は同じ親の子になる。
func TestClone_Child(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	parent := e.create(t, "親").Task
	title, _ := task.NewTitle("子")
	child, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title, Parent: parent.ID, HasParent: true})
	if err != nil {
		t.Fatal(err)
	}
	got := e.clone(t, child.Task.ID).Task
	if !got.HasParent || got.ParentID != parent.ID {
		t.Errorf("parent = %v %v, want %v", got.HasParent, got.ParentID, parent.ID)
	}
}

// 子を持つ親を複製しても、子は写らない。
func TestClone_ParentWithChildrenCopiesNoChildren(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	parent := e.create(t, "親").Task
	title, _ := task.NewTitle("子")
	if _, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title, Parent: parent.ID, HasParent: true}); err != nil {
		t.Fatal(err)
	}
	c := e.clone(t, parent.ID).Task
	ps, err := e.projects.AutomationScope(ctx, e.ws, e.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.ChildIDs(ctx, ps, c.ID, 10); err != nil || len(got) != 0 {
		t.Errorf("children of the clone = %v, %v", got, err)
	}
}

// 複製は、複製と元の両方の TaskChanged を出す。
func TestClone_PublishesBothTasks(t *testing.T) {
	e := newEnv(t)
	src := e.create(t, "元").Task
	n := len(e.rec.Events())
	c := e.clone(t, src.ID).Task
	want := []app.Event{
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: c.ID},
		app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: src.ID},
	}
	if got := e.eventsSince(n); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

// 複製は作成と同じく、担当者付きの複製を Notifier の TaskCreated に渡し(担当者への assigned はここから作られる)、
// task_created の出来事を記録する。
func TestClone_NotifiesAssignees(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	src := e.create(t, "元")
	owner := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, src.Task.ID, apptask.Patch{Fields: apptask.Fields{
		Assignees: []task.Assignee{owner}, SetAssignees: true,
	}}); err != nil {
		t.Fatal(err)
	}
	c := e.clone(t, src.Task.ID).Task
	last := e.notes.created[len(e.notes.created)-1]
	if last.ID != c.ID || !slices.Equal(last.Assignees, []task.Assignee{owner}) {
		t.Errorf("TaskCreated got %+v, want the clone with the owner assigned", last)
	}
	if by := e.notes.by[len(e.notes.by)-1]; by.Principal != e.owner.ID.Principal() {
		t.Errorf("notifier actor = %+v", by)
	}
	created := e.kindOf(occurrence.Kind.IsTaskCreated)
	if len(created) != 2 || created[1].TaskID != c.ID {
		t.Errorf("task_created occurrences = %+v", created)
	}
}

// 書く権限の無い人は複製できず、何も出さない。
func TestClone_RequiresWrite(t *testing.T) {
	e := newEnv(t)
	src := e.create(t, "元").Task
	n := len(e.rec.Events())
	if _, err := e.svc.Clone(context.Background(), user.ID(uuid.New()), e.ws, src.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("outsider: err = %v, want ErrNotFound", err)
	}
	if got := e.eventsSince(n); len(got) != 0 {
		t.Errorf("events = %+v, want none", got)
	}
}

// 人に戻すと、連絡先が担当者に加わって人に戻した印が付き、行為者の履歴が 1 行増える。もう担当者なら印だけを保存し、
// 履歴は足さない。書けない人(閲覧者でない非メンバー)は ErrNotFound。
func TestHandBack_AssignsContactAndMarks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v := e.create(t, "直す")
	if err := e.svc.HandBack(ctx, e.owner.ID, e.ws, v.Task.ID, e.admin.ID); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Get(ctx, e.owner.ID, e.ws, v.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	contact := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.admin.ID)}
	if !got.Task.IsHandedBack() || !slices.Equal(got.Task.Assignees, []task.Assignee{contact}) {
		t.Errorf("task = %v %v", got.Task.IsHandedBack(), got.Task.Assignees)
	}
	list := e.updated(t, v.Task.ID)
	if len(list) != 1 || list[0].Actor.Principal != e.owner.ID.Principal() || list[0].Changes[0].Field != activity.FieldAssignees {
		t.Errorf("updated entries = %+v", list)
	}

	again := e.create(t, "もう一つ")
	title, _ := task.NewTitle("もう一つ")
	if _, err := e.svc.Update(ctx, e.owner.ID, e.ws, again.Task.ID, apptask.Patch{
		Title: title, SetTitle: true, Fields: apptask.Fields{Assignees: []task.Assignee{contact}, SetAssignees: true},
	}); err != nil {
		t.Fatal(err)
	}
	before := len(e.updated(t, again.Task.ID))
	if err := e.svc.HandBack(ctx, e.owner.ID, e.ws, again.Task.ID, e.admin.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Get(ctx, e.owner.ID, e.ws, again.Task.ID); err != nil || !got.Task.IsHandedBack() {
		t.Errorf("already assigned: handed back = %v, %v", got.Task.IsHandedBack(), err)
	}
	if after := len(e.updated(t, again.Task.ID)); after != before {
		t.Errorf("updated entries %d -> %d, want no new entry", before, after)
	}
	if err := e.svc.HandBack(ctx, user.ID(uuid.New()), e.ws, v.Task.ID, e.admin.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("stranger err = %v, want ErrNotFound", err)
	}
}

// サービスアカウントは API で担当者にできない(作成も更新も unknown assignee の ErrValidation)。人のメンバーは担当者にできる。
// サービスアカウントは人に戻すときの連絡先にはならないので、HandBack は変わらない。
func TestAssignees_RejectServiceAccount(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	sa := user.NewID()
	if err := e.wsRepo.AddMember(ctx, e.ws, workspace.Member{Principal: sa.Principal(), Role: access.RoleMember, ServiceAccount: true}); err != nil {
		t.Fatal(err)
	}
	saAssignee := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(sa)}
	title, _ := task.NewTitle("直す")
	_, err := e.svc.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{
		Title: title, Fields: apptask.Fields{Assignees: []task.Assignee{saAssignee}, SetAssignees: true},
	})
	if !errors.Is(err, domain.ErrValidation) {
		t.Errorf("create err = %v, want ErrValidation", err)
	}
	v := e.create(t, "直す")
	_, err = e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Fields: apptask.Fields{Assignees: []task.Assignee{saAssignee}, SetAssignees: true}})
	if !errors.Is(err, domain.ErrValidation) {
		t.Errorf("update err = %v, want ErrValidation", err)
	}
	owner := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}
	got, err := e.svc.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Fields: apptask.Fields{Assignees: []task.Assignee{owner}, SetAssignees: true}})
	if err != nil || !slices.Equal(got.Task.Assignees, []task.Assignee{owner}) {
		t.Errorf("assign a person = %v, %v", got.Task.Assignees, err)
	}
	if err := e.svc.HandBack(ctx, e.owner.ID, e.ws, v.Task.ID, e.admin.ID); err != nil {
		t.Errorf("hand back = %v", err)
	}
}
