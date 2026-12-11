package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// taskEnv は実 DB と実 Service で組んだルータと、次の利用者・プロジェクト・タスクを持つ。トークンは利用者の subject と同じ。
//
// ワークスペース A のメンバー: owner(member。pub と priv のオーナー)、adminNP(admin。priv に参加していない)、
// memberNP(member。priv に参加していない)、viewer(Viewer)。ワークスペース B のメンバーは adminB と memberNP(member)。
// pub は公開、priv は非公開(参加者はオーナーだけ)。pubTask と privTask はそれぞれのタスク。
// B には公開プロジェクト pubB と、そのステータス・ラベル・マイルストーン・タスク・チームがある(別のワークスペースの参照)。
// unused は A の共通のプロジェクトの定義で、pub で選択していない。
type taskEnv struct {
	router            http.Handler
	wsA, wsB          workspace.ID
	pub, priv         project.Project
	pubTask, privTask task.Task
	adminB, memberNP  user.User
	foreignStatus     status.ID
	foreignLabel      label.ID
	foreignMilestone  project.MilestoneID
	foreignTask       task.Task
	foreignTeam       team.ID
	unused            property.ID
}

func newTaskEnv(t *testing.T) taskEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	labelRepo := db.NewLabelRepository(gdb)
	propertyRepo := db.NewPropertyRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	tx := db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo)},
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo)}, time.Now)
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx,
		[]appteam.TeamDeletedHook{appproject.NewTeamDeletionHook(projectRepo), apptask.NewTeamDeletionHook(taskRepo)})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, tx)
	statuses := appstatus.NewService(statusRepo, workspaces, wsRepo, tx)
	labels := applabel.NewService(labelRepo, workspaces, wsRepo, tx)
	properties := appproperty.NewService(propertyRepo, workspaces, wsRepo, projects, projectRepo, tx)
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Tx: tx, Now: time.Now,
	})

	u := map[string]user.User{}
	for _, sub := range []string{"owner", "adminNP", "memberNP", "viewer", "adminB"} {
		u[sub] = dbUser(t, userRepo, sub, sub == "adminNP" || sub == "adminB")
	}
	n, _ := workspace.NewName("A")
	wsA, err := workspaces.Create(ctx, u["adminNP"].ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	for sub, role := range map[string]access.WorkspaceRole{"owner": access.RoleMember, "memberNP": access.RoleMember, "viewer": access.RoleViewer} {
		if wsA, err = wsA.AddMember(workspace.Member{Principal: u[sub].ID.Principal(), DisplayName: u[sub].Profile.DisplayName, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
	if err := wsRepo.Save(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	n, _ = workspace.NewName("B")
	wsB, err := workspaces.Create(ctx, u["adminB"].ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if wsB, err = wsB.AddMember(workspace.Member{Principal: u["memberNP"].ID.Principal(), DisplayName: u["memberNP"].Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, wsB); err != nil {
		t.Fatal(err)
	}
	e := taskEnv{wsA: wsA.ID, wsB: wsB.ID, adminB: u["adminB"], memberNP: u["memberNP"]}

	newProject := func(actor user.ID, ws workspace.ID, key string, vis project.Visibility) project.Project {
		k, _ := project.NewKey(key)
		pn, _ := project.NewName(key)
		v, err := projects.Create(ctx, actor, ws, k, pn, project.Description{}, calendar.Period{}, vis)
		if err != nil {
			t.Fatal(err)
		}
		return v.Project
	}
	newTask := func(actor user.ID, ws workspace.ID, p project.Project, raw string) task.Task {
		title, _ := task.NewTitle(raw)
		v, err := tasks.Create(ctx, actor, ws, p.ID, apptask.NewTask{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return v.Task
	}
	e.pub = newProject(u["owner"].ID, e.wsA, "PUB", project.VisibilityPublic)
	e.priv = newProject(u["owner"].ID, e.wsA, "PRIV", project.VisibilityPrivate)
	e.pubTask = newTask(u["owner"].ID, e.wsA, e.pub, "公開のタスク")
	e.privTask = newTask(u["owner"].ID, e.wsA, e.priv, "非公開のタスク")

	pubB := newProject(e.adminB.ID, e.wsB, "PUBB", project.VisibilityPublic)
	e.foreignTask = newTask(e.adminB.ID, e.wsB, pubB, "B のタスク")
	sts, err := statuses.List(ctx, e.adminB.ID, e.wsB)
	if err != nil {
		t.Fatal(err)
	}
	e.foreignStatus = sts[1].ID
	ln, _ := label.NewName("B")
	c, _ := color.New("#123456")
	l, err := labels.Create(ctx, e.adminB.ID, e.wsB, ln, c)
	if err != nil {
		t.Fatal(err)
	}
	e.foreignLabel = l.ID
	mn, _ := project.NewName("B")
	m, err := projects.CreateMilestone(ctx, e.adminB.ID, e.wsB, pubB.ID, mn, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	e.foreignMilestone = m.ID
	tn, _ := team.NewName("B")
	tm, err := teams.Create(ctx, e.adminB.ID, e.wsB, tn)
	if err != nil {
		t.Fatal(err)
	}
	e.foreignTeam = tm.ID
	pn, _ := property.NewName("未使用")
	d, err := properties.CreateShared(ctx, u["adminNP"].ID, e.wsA, pn, property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.unused = d.ID

	e.router = NewRouter(RouterDeps{
		API:  NewHandler(HandlerDeps{Users: users, Admins: users, Workspaces: workspaces, Teams: teams, Statuses: statuses, Labels: labels, Projects: projects, Properties: properties, Tasks: tasks}),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	})
	return e
}

type apiTask struct {
	ID        string  `json:"id"`
	Key       string  `json:"key"`
	Title     string  `json:"title"`
	StatusID  string  `json:"statusId"`
	StartDate *string `json:"startDate"`
	DueDate   *string `json:"dueDate"`
	UpdatedAt string  `json:"updatedAt"`
}

func tasksBase(ws workspace.ID, p project.ID) string {
	return projectPath(ws, p) + "/tasks"
}

func taskPath(ws workspace.ID, id task.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/tasks/" + id.String()
}

func decodeTask(t *testing.T, w *httptest.ResponseRecorder) apiTask {
	t.Helper()
	var v apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

func errorMessage(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return body.Message
}

// taskRequests はタスク 1 件に対する 6 経路を、本文を正しい形にして並べる。
func taskRequests(ws workspace.ID, p project.ID, id task.ID) []projectReq {
	tp := taskPath(ws, id)
	return []projectReq{
		{http.MethodGet, tasksBase(ws, p), ""},
		{http.MethodPost, tasksBase(ws, p), `{"title":"x"}`},
		{http.MethodGet, tp, ""},
		{http.MethodPatch, tp, `{"title":"x"}`},
		{http.MethodDelete, tp, ""},
		{http.MethodGet, tp + "/activities", ""},
	}
}

// 非公開プロジェクトの参加者でないメンバー(ワークスペース管理者を含む)には、一覧・作成・取得・更新・削除・履歴の
// 6 経路すべてが、存在しないプロジェクト・タスクと同じ 404 になる。何も変わらない。
func TestTaskAPI_PrivateHidden(t *testing.T) {
	e := newTaskEnv(t)
	hidden := taskRequests(e.wsA, e.priv.ID, e.privTask.ID)
	unknown := taskRequests(e.wsA, project.NewID(), task.NewID())
	for _, who := range []string{"adminNP", "memberNP"} {
		for i, r := range hidden {
			w := request(e.router, r.method, r.path, who, r.body)
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s %s %s: got %d %s, want 404", who, r.method, r.path, w.Code, w.Body.String())
			}
			u := unknown[i]
			if wu := request(e.router, u.method, u.path, who, u.body); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s %s: hidden %d %s vs unknown %d %s", who, r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
			}
		}
	}
	w := request(e.router, http.MethodGet, tasksBase(e.wsA, e.priv.ID), "owner", "")
	var list []apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Title != "非公開のタスク" {
		t.Errorf("tasks after: %d %s", w.Code, w.Body.String())
	}
}

// 別のワークスペースのタスクの ID は、どの経路でも存在しないタスクと同じ 404 になる(B のメンバーから A のタスク、
// A のメンバーから B のタスク)。
func TestTaskAPI_OtherWorkspaceGets404(t *testing.T) {
	e := newTaskEnv(t)
	byID := func(ws workspace.ID, id task.ID) []projectReq {
		return taskRequests(ws, project.NewID(), id)[2:]
	}
	for _, c := range []struct {
		who     string
		ws      workspace.ID
		foreign task.ID
	}{
		{"owner", e.wsA, e.foreignTask.ID},
		{"adminB", e.wsB, e.pubTask.ID},
		{"adminB", e.wsA, e.pubTask.ID},
	} {
		unknown := byID(c.ws, task.NewID())
		for i, r := range byID(c.ws, c.foreign) {
			w := request(e.router, r.method, r.path, c.who, r.body)
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s %s %s: got %d %s, want 404", c.who, r.method, r.path, w.Code, w.Body.String())
			}
			u := unknown[i]
			if wu := request(e.router, u.method, u.path, c.who, u.body); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s %s: foreign %d %s vs unknown %d %s", c.who, r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
			}
		}
	}
	if w := request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusOK || decodeTask(t, w).Title != "公開のタスク" {
		t.Errorf("task after: %d %s", w.Code, w.Body.String())
	}
}

// PATCH の本文で、別のワークスペースのもの・見えないもの・使っていないものを指定すると、すべて 400 で、
// message が存在しない ID のときと同じになる。タスクは変わらない。
func TestTaskAPI_ForeignReferencesAreValidation(t *testing.T) {
	e := newTaskEnv(t)
	tp := taskPath(e.wsA, e.pubTask.ID)
	before := request(e.router, http.MethodGet, tp, "memberNP", "").Body.String()
	random := uuid.NewString()
	cases := []struct {
		name, foreign, unknown string
	}{
		{"status", `{"statusId":"` + uuid.UUID(e.foreignStatus).String() + `"}`, `{"statusId":"` + random + `"}`},
		{"label", `{"labelIds":["` + e.foreignLabel.String() + `"]}`, `{"labelIds":["` + random + `"]}`},
		{"milestone", `{"milestoneId":"` + e.foreignMilestone.String() + `"}`, `{"milestoneId":"` + random + `"}`},
		{"parent in another workspace", `{"parentId":"` + e.foreignTask.ID.String() + `"}`, `{"parentId":"` + random + `"}`},
		{"parent in a hidden project", `{"parentId":"` + e.privTask.ID.String() + `"}`, `{"parentId":"` + random + `"}`},
		{"team assignee", `{"assignees":[{"kind":"team","id":"` + e.foreignTeam.String() + `"}]}`, `{"assignees":[{"kind":"team","id":"` + random + `"}]}`},
		{"user of another workspace", `{"assignees":[{"kind":"user","id":"` + uuid.UUID(e.adminB.ID).String() + `"}]}`, `{"assignees":[{"kind":"user","id":"` + random + `"}]}`},
		{"unused property", `{"properties":[{"propertyId":"` + e.unused.String() + `","value":"x"}]}`, `{"properties":[{"propertyId":"` + random + `","value":"x"}]}`},
	}
	for _, c := range cases {
		w := request(e.router, http.MethodPatch, tp, "memberNP", c.foreign)
		if w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
			t.Errorf("%s: got %d %s, want 400", c.name, w.Code, w.Body.String())
			continue
		}
		wu := request(e.router, http.MethodPatch, tp, "memberNP", c.unknown)
		if wu.Code != http.StatusBadRequest || errorMessage(t, wu) != errorMessage(t, w) {
			t.Errorf("%s: foreign %q vs unknown %d %s", c.name, errorMessage(t, w), wu.Code, wu.Body.String())
		}
	}
	if after := request(e.router, http.MethodGet, tp, "memberNP", "").Body.String(); after != before {
		t.Errorf("task changed:\nbefore %s\nafter  %s", before, after)
	}
}

// {"dueDate": null} は期限だけを消し(開始日は残る)、{} は何も変えない。
func TestTaskAPI_PatchNullClears(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner", `{"title":"期限つき","startDate":"2026-12-01","dueDate":"2026-12-24"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	created := decodeTask(t, w)
	if created.Key != "PUB-2" || created.DueDate == nil || *created.DueDate != "2026-12-24" {
		t.Fatalf("created = %+v", created)
	}
	id, _ := task.ParseID(created.ID)
	tp := taskPath(e.wsA, id)

	w = request(e.router, http.MethodPatch, tp, "owner", `{"dueDate":null}`)
	got := decodeTask(t, w)
	if w.Code != http.StatusOK || got.DueDate != nil || got.StartDate == nil || *got.StartDate != "2026-12-01" {
		t.Fatalf("after null: %d %s", w.Code, w.Body.String())
	}

	before := request(e.router, http.MethodGet, tp, "owner", "").Body.String()
	if w := request(e.router, http.MethodPatch, tp, "owner", `{}`); w.Code != http.StatusOK || w.Body.String() != before {
		t.Errorf("empty patch changed the task:\nbefore %s\nafter  %d %s", before, w.Code, w.Body.String())
	}

	w = request(e.router, http.MethodGet, tp+"/activities", "owner", "")
	var acts []struct {
		Kind    string `json:"kind"`
		Changes []struct {
			Field string          `json:"field"`
			From  json.RawMessage `json:"from"`
			To    json.RawMessage `json:"to"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &acts); err != nil || len(acts) != 2 {
		t.Fatalf("activities: %d %s", w.Code, w.Body.String())
	}
	if c := acts[1].Changes; acts[1].Kind != "updated" || len(c) != 1 || c[0].Field != "due_date" || string(c[0].From) != `"2026-12-24"` || string(c[0].To) != "null" {
		t.Errorf("activities = %s", w.Body.String())
	}
}

// ワークスペースの Viewer は公開プロジェクトのタスクを読めるが、変えられない。
func TestTaskAPI_ViewerForbidden(t *testing.T) {
	e := newTaskEnv(t)
	tp := taskPath(e.wsA, e.pubTask.ID)
	if w := request(e.router, http.MethodPatch, tp, "viewer", `{"title":"x"}`); w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
		t.Errorf("patch: got %d %s, want 403", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodGet, tp, "viewer", ""); w.Code != http.StatusOK {
		t.Errorf("get: got %d %s, want 200", w.Code, w.Body.String())
	}
}

// 子タスクを持つタスクは削除できない(409)。子を消せば消せる。
func TestTaskAPI_DeleteWithChildren(t *testing.T) {
	e := newTaskEnv(t)
	w := request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner", `{"title":"子","parentId":"`+e.pubTask.ID.String()+`"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create child: %d %s", w.Code, w.Body.String())
	}
	child, _ := task.ParseID(decodeTask(t, w).ID)
	if w := request(e.router, http.MethodDelete, taskPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusConflict || errorCode(t, w) != "conflict" {
		t.Errorf("delete parent: got %d %s, want 409", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, taskPath(e.wsA, child), "owner", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete child: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, taskPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusNoContent {
		t.Errorf("delete parent after the child: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusNotFound {
		t.Errorf("get deleted: %d %s", w.Code, w.Body.String())
	}
}

func myTasksPath(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/my-tasks"
}

func byKeyPath(ws workspace.ID, key string) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/tasks/by-key/" + key
}

// mustStatus は w のステータスが want でなければテストを止める。
func mustStatus(t *testing.T, w *httptest.ResponseRecorder, want int, what string) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("%s: got %d %s, want %d", what, w.Code, w.Body.String(), want)
	}
}

// myTaskKeys はマイタスクのキーを順に返す。
func myTaskKeys(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	var list []apiTask
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	keys := make([]string, 0, len(list))
	for _, v := range list {
		keys = append(keys, v.Key)
	}
	return keys
}

// マイタスクは、本人かそのチームが担当のタスクのうち、見られるプロジェクトのものだけを返す。非公開プロジェクトの
// 参加者から外れると、担当のままでもそのタスクは出ない。別のワークスペースの担当は出ない。各要素は ID で引いたときと
// 同じ形。
func TestMyTasks_ExcludesHiddenProjects(t *testing.T) {
	e := newTaskEnv(t)
	me := uuid.UUID(e.memberNP.ID).String()
	privParticipant := projectPath(e.wsA, e.priv.ID) + "/participants/user/" + me
	assignTo := func(ws workspace.ID, id task.ID, who, kind, assignee string) {
		t.Helper()
		w := request(e.router, http.MethodPatch, taskPath(ws, id), who, `{"assignees":[{"kind":"`+kind+`","id":"`+assignee+`"}]}`)
		mustStatus(t, w, http.StatusOK, "assign "+id.String())
	}

	mustStatus(t, request(e.router, http.MethodPut, privParticipant, "owner", ""), http.StatusOK, "add participant")
	assignTo(e.wsA, e.privTask.ID, "owner", "user", me)
	w := request(e.router, http.MethodGet, myTasksPath(e.wsA), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "my tasks as a participant")
	if got := myTaskKeys(t, w); !slices.Equal(got, []string{"PRIV-1"}) {
		t.Fatalf("my tasks as a participant = %v", got)
	}

	w = request(e.router, http.MethodPost, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/teams", "adminNP", `{"name":"開発"}`)
	mustStatus(t, w, http.StatusCreated, "create team")
	var tm struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tm); err != nil {
		t.Fatal(err)
	}
	w = request(e.router, http.MethodPut, "/api/workspaces/"+uuid.UUID(e.wsA).String()+"/teams/"+tm.ID+"/members/"+me, "adminNP", `{"role":"member"}`)
	mustStatus(t, w, http.StatusOK, "add team member")
	w = request(e.router, http.MethodPost, tasksBase(e.wsA, e.pub.ID), "owner", `{"title":"チームの担当"}`)
	mustStatus(t, w, http.StatusCreated, "create team task")
	teamTask, _ := task.ParseID(decodeTask(t, w).ID)
	assignTo(e.wsA, teamTask, "owner", "team", tm.ID)
	assignTo(e.wsB, e.foreignTask.ID, "adminB", "user", me)

	mustStatus(t, request(e.router, http.MethodDelete, privParticipant, "owner", ""), http.StatusNoContent, "remove participant")

	w = request(e.router, http.MethodGet, myTasksPath(e.wsA), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "my tasks in A")
	if got := myTaskKeys(t, w); !slices.Equal(got, []string{"PUB-2"}) {
		t.Errorf("my tasks in A = %v, want [PUB-2]", got)
	}
	var list []json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("my tasks in A: %s", w.Body.String())
	}
	if byID := request(e.router, http.MethodGet, taskPath(e.wsA, teamTask), "memberNP", ""); strings.TrimSpace(byID.Body.String()) != string(list[0]) {
		t.Errorf("my task differs from GET by id:\nmy-tasks %s\nby id    %s", list[0], byID.Body.String())
	}

	w = request(e.router, http.MethodGet, myTasksPath(e.wsB), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "my tasks in B")
	if got := myTaskKeys(t, w); !slices.Equal(got, []string{"PUBB-1"}) {
		t.Errorf("my tasks in B = %v, want [PUBB-1]", got)
	}
	if w := request(e.router, http.MethodGet, myTasksPath(e.wsA), "adminB", ""); w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
		t.Errorf("non-member: got %d %s, want 404", w.Code, w.Body.String())
	}
}

// 非公開プロジェクトの参加者でないメンバー(ワークスペース管理者を含む)がそのキーを引くと、存在しないキー
// (番号が無い・プロジェクトのキーが無い)と同じ 404 になる。見られる人には ID で引いたときと同じタスクを返す。
func TestByKey_PrivateHidden(t *testing.T) {
	e := newTaskEnv(t)
	for _, c := range []struct{ who, key string }{{"owner", "PRIV-1"}, {"memberNP", "PUB-1"}, {"viewer", "PUB-1"}} {
		id := e.pubTask.ID
		if c.key == "PRIV-1" {
			id = e.privTask.ID
		}
		w := request(e.router, http.MethodGet, byKeyPath(e.wsA, c.key), c.who, "")
		mustStatus(t, w, http.StatusOK, c.who+" "+c.key)
		if byID := request(e.router, http.MethodGet, taskPath(e.wsA, id), c.who, ""); byID.Body.String() != w.Body.String() {
			t.Errorf("%s %s: by key %s vs by id %s", c.who, c.key, w.Body.String(), byID.Body.String())
		}
	}
	for _, who := range []string{"adminNP", "memberNP"} {
		w := request(e.router, http.MethodGet, byKeyPath(e.wsA, "PRIV-1"), who, "")
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s PRIV-1: got %d %s, want 404", who, w.Code, w.Body.String())
		}
		for _, unknown := range []string{"PRIV-99", "PUB-99", "NOPE-1"} {
			if wu := request(e.router, http.MethodGet, byKeyPath(e.wsA, unknown), who, ""); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s: hidden %d %s vs %s %d %s", who, w.Code, w.Body.String(), unknown, wu.Code, wu.Body.String())
			}
		}
	}
}

// ワークスペースのメンバーでない人がキーを引く・別のワークスペースのプロジェクトのキーを引くと、存在しないキーと
// 同じ 404 になる。
func TestByKey_NonMember(t *testing.T) {
	e := newTaskEnv(t)
	for _, c := range []struct {
		who string
		ws  workspace.ID
		key string
	}{
		{"adminB", e.wsA, "PUB-1"},
		{"owner", e.wsA, "PUBB-1"},
		{"owner", e.wsB, "PUBB-1"},
	} {
		w := request(e.router, http.MethodGet, byKeyPath(c.ws, c.key), c.who, "")
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404", c.who, c.key, w.Code, w.Body.String())
		}
		if wu := request(e.router, http.MethodGet, byKeyPath(c.ws, "NOPE-1"), c.who, ""); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s %s: %d %s vs unknown %d %s", c.who, c.key, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	if w := request(e.router, http.MethodGet, byKeyPath(e.wsB, "PUBB-1"), "adminB", ""); w.Code != http.StatusOK || decodeTask(t, w).Title != "B のタスク" {
		t.Errorf("adminB PUBB-1: %d %s", w.Code, w.Body.String())
	}
}

// 形の正しくないキーは 400。
func TestByKey_Malformed(t *testing.T) {
	e := newTaskEnv(t)
	for _, key := range []string{"tm-1", "PUB-01", "PUB1"} {
		if w := request(e.router, http.MethodGet, byKeyPath(e.wsA, key), "owner", ""); w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
			t.Errorf("%s: got %d %s, want 400", key, w.Code, w.Body.String())
		}
	}
}
