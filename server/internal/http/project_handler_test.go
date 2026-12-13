package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// projectEnv は実 DB と実 Service で組んだルータと、次の利用者・チーム・プロジェクトを持つ。トークンは利用者の
// subject(dbUser の第 2 引数)と同じ。
//
// ワークスペース A のメンバー:
//   - owner: member。private・privV・pub のオーナー
//   - adminNP: admin。どの非公開プロジェクトにも参加していない
//   - adminP: admin。privV の人の参加者。チーム dev と other を作ったので両方に入っている
//   - memberNP: member。チーム other に入っていて、どの非公開プロジェクトにも参加していない
//   - teamMember: member。参加チーム dev に入っている
//   - memberPub: member。どのプロジェクトにも参加していない
//   - viewerP: Viewer。privV の人の参加者
//   - viewerPub: Viewer。どのプロジェクトにも参加していない
//   - viewerOwner: Viewer。privVO のオーナー
//
// ワークスペース B のメンバーは adminB だけ。outside はどこにも属さない。
// private は dev を参加チームに持つ非公開、privV は viewerP と adminP を参加者に持つ非公開、privVO は viewerOwner が
// オーナーの非公開、pub は公開。
type projectEnv struct {
	router                      http.Handler
	wsA, wsB                    workspace.ID
	dev                         team.Team
	private, privV, privVO, pub project.Project
	// 以下は SSE のテストが自前のルータを組むために使う。
	deps       RouterDeps
	users      map[string]user.User
	workspaces *appworkspace.Service
	projects   *appproject.Service
	agentRepo  *db.AgentRepository
}

func newProjectEnv(t *testing.T) projectEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	tx := db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx, nil,
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo)}, time.Now, &apptest.Recorder{})
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx,
		[]appteam.TeamDeletedHook{appproject.NewTeamDeletionHook(projectRepo)})
	agentRepo := db.NewAgentRepository(gdb)
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, agentRepo, tx, &apptest.Recorder{})
	properties := appproperty.NewService(db.NewPropertyRepository(gdb), workspaces, wsRepo, projects, projectRepo, tx, &apptest.Recorder{})

	u := map[string]user.User{}
	for _, sub := range []string{"owner", "adminNP", "adminP", "memberNP", "teamMember", "memberPub", "viewerP", "viewerPub", "viewerOwner", "adminB", "outside"} {
		u[sub] = dbUser(t, userRepo, sub, sub == "adminNP" || sub == "adminB" || sub == "outside")
	}
	n, _ := workspace.NewName("A")
	wsA, err := workspaces.Create(ctx, u["adminNP"].ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	for sub, role := range map[string]access.WorkspaceRole{
		"owner": access.RoleMember, "adminP": access.RoleAdmin, "memberNP": access.RoleMember, "teamMember": access.RoleMember,
		"memberPub": access.RoleMember, "viewerP": access.RoleViewer, "viewerPub": access.RoleViewer, "viewerOwner": access.RoleViewer,
	} {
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
	e := projectEnv{wsA: wsA.ID, wsB: wsB.ID}

	newTeam := func(raw, member string) team.Team {
		tn, _ := team.NewName(raw)
		// 作成者はチームの管理者として入るので、非公開プロジェクトに見える adminP に作らせる。
		tm, err := teams.Create(ctx, u["adminP"].ID, e.wsA, tn)
		if err != nil {
			t.Fatal(err)
		}
		if tm, err = teams.PutMember(ctx, u["adminP"].ID, e.wsA, tm.ID, u[member].ID, access.TeamRoleMember); err != nil {
			t.Fatal(err)
		}
		return tm
	}
	e.dev = newTeam("dev", "teamMember")
	newTeam("other", "memberNP")

	newProject := func(key string, vis project.Visibility, participants ...project.Participant) project.Project {
		k, _ := project.NewKey(key)
		pn, _ := project.NewName(key)
		v, err := projects.Create(ctx, u["owner"].ID, e.wsA, k, pn, project.Description{}, calendar.Period{}, vis)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range participants {
			if v, err = projects.AddParticipant(ctx, u["owner"].ID, e.wsA, v.Project.ID, x); err != nil {
				t.Fatal(err)
			}
		}
		return v.Project
	}
	userPart := func(sub string) project.Participant {
		return project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(u[sub].ID)}
	}
	e.private = newProject("PRIV", project.VisibilityPrivate, project.Participant{Kind: project.ParticipantTeam, ID: uuid.UUID(e.dev.ID)})
	e.privV = newProject("PRIVV", project.VisibilityPrivate, userPart("viewerP"), userPart("adminP"))
	e.privVO = newProject("PRIVVO", project.VisibilityPrivate)
	if _, err := projects.TransferOwner(ctx, u["owner"].ID, e.wsA, e.privVO.ID, u["viewerOwner"].ID); err != nil {
		t.Fatal(err)
	}
	if err := projects.RemoveParticipant(ctx, u["owner"].ID, e.wsA, e.privVO.ID, userPart("owner")); err != nil {
		t.Fatal(err)
	}
	e.pub = newProject("PUB", project.VisibilityPublic)

	e.deps = RouterDeps{
		API:  NewHandler(HandlerDeps{Users: users, Admins: users, Workspaces: workspaces, Teams: teams, Projects: projects, Properties: properties}),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	}
	e.router = NewRouter(e.deps)
	e.users, e.workspaces, e.projects, e.agentRepo = u, workspaces, projects, agentRepo
	return e
}

// エージェントを非公開プロジェクトの参加者に足せ、外せる。ワークスペースにないエージェントは 400(unknown agent)。
func TestProjectAPI_PutAgentParticipant(t *testing.T) {
	e := newProjectEnv(t)
	n, _ := agent.NewName("coder")
	d, _ := user.NewDisplayName("Coder")
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: e.wsA, Name: n, DisplayName: d, Model: agent.DefaultModel, KeyConfigured: true}
	if err := e.agentRepo.Create(context.Background(), a, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	pp := projectPath(e.wsA, e.private.ID) + "/participants/agent/"

	w := request(e.router, http.MethodPut, pp+uuid.UUID(a.ID).String(), "owner", "")
	var got apiProject
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("put agent: %d %s", w.Code, w.Body.String())
	}
	found := false
	for _, x := range got.Participants {
		found = found || (x.Kind == "agent" && x.ID == uuid.UUID(a.ID).String())
	}
	if !found {
		t.Errorf("participants = %+v, want the agent", got.Participants)
	}

	w = request(e.router, http.MethodPut, pp+uuid.NewString(), "owner", "")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "unknown agent") {
		t.Errorf("unknown agent: %d %s", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodDelete, pp+uuid.UUID(a.ID).String(), "owner", "")
	if w.Code != http.StatusNoContent {
		t.Errorf("delete agent: %d %s", w.Code, w.Body.String())
	}
}

type apiProject struct {
	ID           string `json:"id"`
	Key          string `json:"key"`
	Name         string `json:"name"`
	Visibility   string `json:"visibility"`
	Archived     bool   `json:"archived"`
	OwnerID      string `json:"ownerId"`
	MyRole       string `json:"myRole"`
	StartDate    string `json:"startDate"`
	EndDate      string `json:"endDate"`
	Participants []struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	} `json:"participants"`
	Context *string `json:"context"`
}

func projectsBase(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/projects"
}

func projectPath(ws workspace.ID, id project.ID) string {
	return projectsBase(ws) + "/" + id.String()
}

func listProjects(t *testing.T, router http.Handler, ws workspace.ID, token string) []apiProject {
	t.Helper()
	w := request(router, http.MethodGet, projectsBase(ws), token, "")
	var list []apiProject
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("list as %s: %d %s, %v", token, w.Code, w.Body.String(), err)
	}
	return list
}

func findListed(list []apiProject, id project.ID) (apiProject, bool) {
	for _, p := range list {
		if p.ID == id.String() {
			return p, true
		}
	}
	return apiProject{}, false
}

type projectReq struct{ method, path, body string }

// projectRequests はプロジェクト 1 件に対する経路を、本文を正しい形にして並べる(400 で先に弾かれないように)。
// remove は DELETE で外す参加者のパス("user/<id>" など)。
func projectRequests(ws workspace.ID, id project.ID, someone user.ID, remove string) []projectReq {
	pp := projectPath(ws, id)
	return []projectReq{
		{http.MethodGet, pp, ""},
		{http.MethodPatch, pp, `{"name":"x","description":"","status":"in_progress","visibility":"public"}`},
		{http.MethodPut, pp + "/owner", `{"userId":"` + someone.String() + `"}`},
		{http.MethodPost, pp + "/archive", ""},
		{http.MethodPost, pp + "/unarchive", ""},
		{http.MethodPut, pp + "/participants/user/" + someone.String(), ""},
		{http.MethodDelete, pp + "/participants/" + remove, ""},
		{http.MethodGet, pp + "/context", ""},
		{http.MethodPut, pp + "/context", `{"context":"x"}`},
	}
}

func TestProjectAPI_NonMemberGets404(t *testing.T) {
	e := newProjectEnv(t)
	someone := user.NewID()
	existing := append([]projectReq{
		{http.MethodGet, projectsBase(e.wsA), ""},
		{http.MethodPost, projectsBase(e.wsA), `{"key":"NEW","name":"x","visibility":"public"}`},
	}, projectRequests(e.wsA, e.pub.ID, someone, "user/"+someone.String())...)
	unknownWS := workspace.NewID()
	unknown := append([]projectReq{
		{http.MethodGet, projectsBase(unknownWS), ""},
		{http.MethodPost, projectsBase(unknownWS), `{"key":"NEW","name":"x","visibility":"public"}`},
	}, projectRequests(unknownWS, e.pub.ID, someone, "user/"+someone.String())...)
	for i, r := range existing {
		w := request(e.router, r.method, r.path, "outside", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404 not_found", r.method, r.path, w.Code, w.Body.String())
		}
		// 存在しないワークスペースと区別できない。
		u := unknown[i]
		wu := request(e.router, u.method, u.path, "outside", u.body)
		if wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s: existing %d %s vs unknown %d %s", r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	// 非メンバーの操作は何も変えていない。
	if got := listProjects(t, e.router, e.wsA, "owner"); len(got) != 3 {
		t.Errorf("projects after: %+v", got)
	}
}

// 参加者でないワークスペース管理者には、非公開プロジェクトが一覧に出ず、詳細・変更・参加者・コンテキストの全経路で
// 存在しないプロジェクトと同じ 404 になる。何も変わらない。
func TestProjectAPI_PrivateHiddenFromNonParticipant(t *testing.T) {
	e := newProjectEnv(t)
	if _, ok := findListed(listProjects(t, e.router, e.wsA, "adminNP"), e.private.ID); ok {
		t.Error("private project listed for a non-participant admin")
	}
	someone := user.NewID()
	// DELETE は実際の参加チーム dev を外そうとする(見えていれば通ってしまう操作で確かめる)。
	removeDev := "team/" + e.dev.ID.String()
	hidden := projectRequests(e.wsA, e.private.ID, someone, removeDev)
	unknown := projectRequests(e.wsA, project.NewID(), someone, removeDev)
	for i, r := range hidden {
		w := request(e.router, r.method, r.path, "adminNP", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404 not_found", r.method, r.path, w.Code, w.Body.String())
		}
		u := unknown[i]
		wu := request(e.router, u.method, u.path, "adminNP", u.body)
		if wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s: hidden %d %s vs unknown %d %s", r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	got := getProject(t, e.router, projectPath(e.wsA, e.private.ID), "owner")
	if got.Name != "PRIV" || got.Visibility != "private" || len(got.Participants) != 2 {
		t.Errorf("private project changed: %+v", got)
	}
}

func getProject(t *testing.T, router http.Handler, path, token string) apiProject {
	t.Helper()
	w := request(router, http.MethodGet, path, token, "")
	var got apiProject
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET %s as %s: %d %s, %v", path, token, w.Code, w.Body.String(), err)
	}
	return got
}

// 見られるが権限が足りない participant の変更は 403。
func TestProjectAPI_ParticipantCannotManage(t *testing.T) {
	e := newProjectEnv(t)
	// DELETE は participant が別の参加者(オーナー)を外そうとする。
	for _, r := range projectRequests(e.wsA, e.pub.ID, user.NewID(), "user/"+e.pub.Owner.String()) {
		if r.method == http.MethodGet {
			continue
		}
		w := request(e.router, r.method, r.path, "memberPub", r.body)
		if w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
			t.Errorf("%s %s: got %d %s, want 403", r.method, r.path, w.Code, w.Body.String())
		}
	}
}

// 公開プロジェクトでは、参加者でない member の実効ロールは participant。一覧にコンテキストは含めない。
func TestProjectAPI_ListMyRole(t *testing.T) {
	e := newProjectEnv(t)
	list := listProjects(t, e.router, e.wsA, "memberPub")
	if len(list) != 1 || list[0].ID != e.pub.ID.String() || list[0].MyRole != "participant" || list[0].Context != nil {
		t.Errorf("list = %+v", list)
	}
}

// TestRoleFor(domain)の各行と同じ状況を実 DB で作り、「一覧に出る ⇔ 詳細が 200」と実効ロールが domain の
// 期待どおりであることを確かめる。SQL の visibleProjectIDs と domain の RoleFor のずれを捕まえる。
// エージェントの行は、エージェントが API を呼べないので含めない。
func TestProjectAPI_VisibilityConsistent(t *testing.T) {
	e := newProjectEnv(t)
	tests := []struct {
		name  string
		token string
		ws    workspace.ID
		p     project.Project
		want  string // 空なら見えない
	}{
		{"非公開で参加者でない ws 管理者", "adminNP", e.wsA, e.private, ""},
		{"非公開で参加者でない member", "memberNP", e.wsA, e.private, ""},
		{"非公開でチーム経由の参加者", "teamMember", e.wsA, e.private, "participant"},
		{"公開で参加者でない member", "memberPub", e.wsA, e.pub, "participant"},
		{"公開での ws 管理者", "adminNP", e.wsA, e.pub, "owner"},
		{"非公開で参加している ws Viewer", "viewerP", e.wsA, e.privV, "viewer"},
		{"公開での ws Viewer", "viewerPub", e.wsA, e.pub, "viewer"},
		{"オーナー", "owner", e.wsA, e.private, "owner"},
		{"別のワークスペースのスコープ", "adminB", e.wsB, e.pub, ""},
		{"ws Viewer のオーナー", "viewerOwner", e.wsA, e.privVO, "owner"},
		{"非公開で参加している ws 管理者", "adminP", e.wsA, e.privV, "owner"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listed, inList := findListed(listProjects(t, e.router, tt.ws, tt.token), tt.p.ID)
			w := request(e.router, http.MethodGet, projectPath(tt.ws, tt.p.ID), tt.token, "")
			if inList != (w.Code == http.StatusOK) {
				t.Fatalf("listed = %v but detail = %d %s", inList, w.Code, w.Body.String())
			}
			if tt.want == "" {
				if inList || w.Code != http.StatusNotFound {
					t.Errorf("want hidden: listed = %v, detail = %d", inList, w.Code)
				}
				return
			}
			var detail apiProject
			if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
				t.Fatal(err)
			}
			if listed.MyRole != tt.want || detail.MyRole != tt.want {
				t.Errorf("myRole: list %q, detail %q, want %q", listed.MyRole, detail.MyRole, tt.want)
			}
		})
	}
}

// 作成・期間・参加者の追加と削除・コンテキストがレスポンスの形どおりに通り、エラーが正しいステータスになる。
func TestProjectAPI_Lifecycle(t *testing.T) {
	e := newProjectEnv(t)
	w := request(e.router, http.MethodPost, projectsBase(e.wsA), "memberPub",
		`{"key":"NEW","name":"新規","visibility":"private","startDate":"2026-12-01","endDate":"2026-12-31"}`)
	var created apiProject
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if created.Key != "NEW" || created.MyRole != "owner" || created.StartDate != "2026-12-01" || created.EndDate != "2026-12-31" || len(created.Participants) != 1 {
		t.Errorf("created = %+v", created)
	}
	pp := projectsBase(e.wsA) + "/" + created.ID

	cases := []struct {
		name, method, path, token, body string
		status                          int
		code                            string
	}{
		{"同じキー", http.MethodPost, projectsBase(e.wsA), "memberPub", `{"key":"NEW","name":"x","visibility":"public"}`, http.StatusConflict, "conflict"},
		{"不正なキー", http.MethodPost, projectsBase(e.wsA), "memberPub", `{"key":"new","name":"x","visibility":"public"}`, http.StatusBadRequest, "validation"},
		{"開始が終了より後", http.MethodPost, projectsBase(e.wsA), "memberPub", `{"key":"NEW2","name":"x","visibility":"public","startDate":"2026-12-31","endDate":"2026-12-01"}`, http.StatusBadRequest, "validation"},
		{"Viewer は作れない", http.MethodPost, projectsBase(e.wsA), "viewerPub", `{"key":"NEW3","name":"x","visibility":"public"}`, http.StatusForbidden, "forbidden"},
		{"不明な種類", http.MethodPut, pp + "/participants/robot/" + uuid.NewString(), "memberPub", "", http.StatusBadRequest, "validation"},
		{"ワークスペースにないエージェント", http.MethodPut, pp + "/participants/agent/" + uuid.NewString(), "memberPub", "", http.StatusBadRequest, "validation"},
		{"ワークスペースにないチーム", http.MethodPut, pp + "/participants/team/" + uuid.NewString(), "memberPub", "", http.StatusBadRequest, "validation"},
		{"メンバーでない人", http.MethodPut, pp + "/participants/user/" + uuid.NewString(), "memberPub", "", http.StatusBadRequest, "validation"},
		{"メンバーでない人にオーナーを移す", http.MethodPut, pp + "/owner", "memberPub", `{"userId":"` + uuid.NewString() + `"}`, http.StatusBadRequest, "validation"},
		{"参加者でない人を外す", http.MethodDelete, pp + "/participants/user/" + uuid.NewString(), "memberPub", "", http.StatusNotFound, "not_found"},
		{"オーナーを外す", http.MethodDelete, pp + "/participants/user/" + created.OwnerID, "memberPub", "", http.StatusConflict, "conflict"},
	}
	for _, c := range cases {
		w := request(e.router, c.method, c.path, c.token, c.body)
		if w.Code != c.status || errorCode(t, w) != c.code {
			t.Errorf("%s: got %d %s, want %d %s", c.name, w.Code, w.Body.String(), c.status, c.code)
		}
	}

	// 本文で渡す ID の不在は、ほかの本文の ID と同じ「unknown <種類>」で返す。
	w = request(e.router, http.MethodPut, pp+"/owner", "memberPub", `{"userId":"`+uuid.NewString()+`"}`)
	if !strings.Contains(w.Body.String(), "unknown user") {
		t.Errorf("transfer to non-member: %d %s", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodPut, pp+"/participants/team/"+e.dev.ID.String(), "memberPub", "")
	var got apiProject
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || len(got.Participants) != 2 {
		t.Fatalf("add team: %d %s", w.Code, w.Body.String())
	}
	if l := listProjects(t, e.router, e.wsA, "teamMember"); len(l) != 3 {
		t.Errorf("team member should see private and new: %+v", l)
	}
	w = request(e.router, http.MethodPut, pp+"/context", "memberPub", `{"context":"# 方針"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("put context: %d %s", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodGet, pp+"/context", "teamMember", "")
	var pc struct {
		Context string `json:"context"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pc); err != nil || w.Code != http.StatusOK || pc.Context != "# 方針" {
		t.Errorf("get context: %d %s", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodDelete, pp+"/participants/team/"+e.dev.ID.String(), "memberPub", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("remove team: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodGet, pp, "teamMember", ""); w.Code != http.StatusNotFound {
		t.Errorf("after removing the team: %d", w.Code)
	}
}

// アーカイブしても一覧には残り(archived で見分ける)、PATCH で名前を変えても外れない。解除で戻る。
func TestProjectAPI_Archive(t *testing.T) {
	e := newProjectEnv(t)
	pp := projectPath(e.wsA, e.pub.ID)
	post := func(action string) apiProject {
		t.Helper()
		w := request(e.router, http.MethodPost, pp+"/"+action, "owner", "")
		var got apiProject
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s, %v", action, w.Code, w.Body.String(), err)
		}
		return got
	}
	if got := post("archive"); !got.Archived {
		t.Errorf("archive: %+v", got)
	}
	if got := post("archive"); !got.Archived {
		t.Errorf("archive twice: %+v", got)
	}
	if p, ok := findListed(listProjects(t, e.router, e.wsA, "owner"), e.pub.ID); !ok || !p.Archived {
		t.Errorf("listed = %+v, %v", p, ok)
	}
	w := request(e.router, http.MethodPatch, pp, "owner", `{"name":"改名","description":"","status":"in_progress","visibility":"public"}`)
	var patched apiProject
	if err := json.Unmarshal(w.Body.Bytes(), &patched); err != nil || w.Code != http.StatusOK || patched.Name != "改名" || !patched.Archived {
		t.Errorf("patch: %d %s", w.Code, w.Body.String())
	}
	if got := post("unarchive"); got.Archived {
		t.Errorf("unarchive: %+v", got)
	}
	if p, ok := findListed(listProjects(t, e.router, e.wsA, "owner"), e.pub.ID); !ok || p.Archived {
		t.Errorf("listed after unarchive = %+v, %v", p, ok)
	}
	// オーナーでない参加者は 403、見えない人は 404。
	for _, action := range []string{"archive", "unarchive"} {
		if w := request(e.router, http.MethodPost, pp+"/"+action, "memberPub", ""); w.Code != http.StatusForbidden {
			t.Errorf("%s as participant: %d", action, w.Code)
		}
		if w := request(e.router, http.MethodPost, projectPath(e.wsA, e.private.ID)+"/"+action, "memberNP", ""); w.Code != http.StatusNotFound {
			t.Errorf("%s as invisible: %d", action, w.Code)
		}
	}
}

type apiMilestone struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	StartDate   string `json:"startDate"`
	DueDate     string `json:"dueDate"`
	Status      string `json:"status"`
}

func milestonesBase(ws workspace.ID, p project.ID) string {
	return projectPath(ws, p) + "/milestones"
}

func createMilestone(t *testing.T, e projectEnv, p project.ID, token, body string) apiMilestone {
	t.Helper()
	w := request(e.router, http.MethodPost, milestonesBase(e.wsA, p), token, body)
	var m apiMilestone
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create milestone as %s: %d %s, %v", token, w.Code, w.Body.String(), err)
	}
	return m
}

func listMilestones(t *testing.T, e projectEnv, p project.ID, token string) []apiMilestone {
	t.Helper()
	w := request(e.router, http.MethodGet, milestonesBase(e.wsA, p), token, "")
	var list []apiMilestone
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("list milestones as %s: %d %s, %v", token, w.Code, w.Body.String(), err)
	}
	return list
}

// 参加者でないメンバーには、非公開プロジェクトのマイルストーンが一覧・作成・変更・削除の 4 経路で、
// 存在しないプロジェクトと同じ 404 になる。何も変わらない。
func TestMilestoneAPI_PrivateHidden(t *testing.T) {
	e := newProjectEnv(t)
	m := createMilestone(t, e, e.private.ID, "owner", `{"name":"v1","dueDate":"2026-12-31"}`)
	reqs := func(p project.ID) []projectReq {
		base := milestonesBase(e.wsA, p)
		return []projectReq{
			{http.MethodGet, base, ""},
			{http.MethodPost, base, `{"name":"x"}`},
			{http.MethodPatch, base + "/" + m.ID, `{"name":"x","description":"","status":"done"}`},
			{http.MethodDelete, base + "/" + m.ID, ""},
		}
	}
	hidden, unknown := reqs(e.private.ID), reqs(project.NewID())
	for _, token := range []string{"adminNP", "memberNP"} {
		for i, r := range hidden {
			w := request(e.router, r.method, r.path, token, r.body)
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s %s %s: got %d %s, want 404 not_found", token, r.method, r.path, w.Code, w.Body.String())
			}
			u := unknown[i]
			wu := request(e.router, u.method, u.path, token, u.body)
			if wu.Code != w.Code || wu.Body.String() != w.Body.String() {
				t.Errorf("%s: hidden %d %s vs unknown %d %s", r.method, w.Code, w.Body.String(), wu.Code, wu.Body.String())
			}
		}
	}
	got := listMilestones(t, e, e.private.ID, "owner")
	if len(got) != 1 || got[0].Name != "v1" || got[0].Status != "not_started" {
		t.Errorf("milestones changed: %+v", got)
	}
}

// プロジェクト P の経路で Q のマイルストーンの ID を指しても 404 で、Q のものは変わらない。
func TestMilestoneAPI_OtherProjectMilestone(t *testing.T) {
	e := newProjectEnv(t)
	q := createMilestone(t, e, e.private.ID, "owner", `{"name":"q-milestone"}`)
	path := milestonesBase(e.wsA, e.pub.ID) + "/" + q.ID
	for _, r := range []projectReq{
		{http.MethodPatch, path, `{"name":"hijacked","description":"","status":"done"}`},
		{http.MethodDelete, path, ""},
	} {
		w := request(e.router, r.method, r.path, "owner", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404 not_found", r.method, r.path, w.Code, w.Body.String())
		}
	}
	got := listMilestones(t, e, e.private.ID, "owner")
	if len(got) != 1 || got[0].ID != q.ID || got[0].Name != "q-milestone" || got[0].Status != "not_started" {
		t.Errorf("Q's milestone changed: %+v", got)
	}
	if got := listMilestones(t, e, e.pub.ID, "owner"); len(got) != 0 {
		t.Errorf("P's milestones: %+v", got)
	}
}

// 作成・期限順の一覧・変更・削除がレスポンスの形どおりに通り、Viewer は読めるが書けない。
func TestMilestoneAPI_Lifecycle(t *testing.T) {
	e := newProjectEnv(t)
	none := createMilestone(t, e, e.pub.ID, "memberPub", `{"name":"no due"}`)
	late := createMilestone(t, e, e.pub.ID, "memberPub", `{"name":"late","description":"d","startDate":"2026-12-01","dueDate":"2027-03-31"}`)
	early := createMilestone(t, e, e.pub.ID, "memberPub", `{"name":"early","dueDate":"2026-12-31"}`)
	if late.Description != "d" || late.StartDate != "2026-12-01" || late.DueDate != "2027-03-31" || late.Status != "not_started" {
		t.Errorf("late = %+v", late)
	}
	order := func(list []apiMilestone) []string {
		ids := make([]string, 0, len(list))
		for _, m := range list {
			ids = append(ids, m.ID)
		}
		return ids
	}
	want := []string{early.ID, late.ID, none.ID}
	got := order(listMilestones(t, e, e.pub.ID, "viewerPub"))
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("order = %v, want %v", got, want)
	}

	path := milestonesBase(e.wsA, e.pub.ID) + "/" + none.ID
	cases := []struct {
		name, method, path, token, body string
		status                          int
		code                            string
	}{
		{"Viewer は作れない", http.MethodPost, milestonesBase(e.wsA, e.pub.ID), "viewerPub", `{"name":"x"}`, http.StatusForbidden, "forbidden"},
		{"Viewer は変えられない", http.MethodPatch, path, "viewerPub", `{"name":"x","description":"","status":"done"}`, http.StatusForbidden, "forbidden"},
		{"Viewer は消せない", http.MethodDelete, path, "viewerPub", "", http.StatusForbidden, "forbidden"},
		{"名前が空", http.MethodPost, milestonesBase(e.wsA, e.pub.ID), "memberPub", `{"name":" "}`, http.StatusBadRequest, "validation"},
		{"開始が期限より後", http.MethodPost, milestonesBase(e.wsA, e.pub.ID), "memberPub", `{"name":"x","startDate":"2026-12-31","dueDate":"2026-12-01"}`, http.StatusBadRequest, "validation"},
		{"不明な状態", http.MethodPatch, path, "memberPub", `{"name":"x","description":"","status":"in_review"}`, http.StatusBadRequest, "validation"},
		{"無いマイルストーン", http.MethodDelete, milestonesBase(e.wsA, e.pub.ID) + "/" + uuid.NewString(), "memberPub", "", http.StatusNotFound, "not_found"},
	}
	for _, c := range cases {
		w := request(e.router, c.method, c.path, c.token, c.body)
		if w.Code != c.status || errorCode(t, w) != c.code {
			t.Errorf("%s: got %d %s, want %d %s", c.name, w.Code, w.Body.String(), c.status, c.code)
		}
	}

	w := request(e.router, http.MethodPatch, path, "memberPub", `{"name":"renamed","description":"x","dueDate":"2026-12-15","status":"in_progress"}`)
	var patched apiMilestone
	if err := json.Unmarshal(w.Body.Bytes(), &patched); err != nil || w.Code != http.StatusOK ||
		patched.ID != none.ID || patched.Name != "renamed" || patched.DueDate != "2026-12-15" || patched.Status != "in_progress" {
		t.Fatalf("patch: %d %s", w.Code, w.Body.String())
	}
	if got := order(listMilestones(t, e, e.pub.ID, "memberPub")); got[0] != none.ID || got[1] != early.ID || got[2] != late.ID {
		t.Errorf("order after patch = %v", got)
	}
	if w := request(e.router, http.MethodDelete, path, "memberPub", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if got := listMilestones(t, e, e.pub.ID, "memberPub"); len(got) != 2 {
		t.Errorf("after delete: %+v", got)
	}
}

// 非公開プロジェクトのメンション候補は、参加者でないメンバーとワークスペース管理者には 404。参加者には、そのプロジェクトを
// 見られる人(参加チーム dev のメンバーを含む)と参加チームだけを名前順に返す。
func TestMentionCandidatesAPI_PrivateProjectIs404ForNonParticipant(t *testing.T) {
	e := newProjectEnv(t)
	path := projectPath(e.wsA, e.private.ID) + "/mention-candidates"
	for _, token := range []string{"memberNP", "adminNP", "outside"} {
		if w := request(e.router, http.MethodGet, path, token, ""); w.Code != http.StatusNotFound {
			t.Errorf("as %s: %d %s, want 404", token, w.Code, w.Body.String())
		}
	}
	w := request(e.router, http.MethodGet, path, "teamMember", "")
	if w.Code != http.StatusOK {
		t.Fatalf("as teamMember: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Members []struct {
			Principal struct {
				ID string `json:"id"`
			} `json:"principal"`
		} `json:"members"`
		Teams []struct {
			ID string `json:"id"`
		} `json:"teams"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	members := []string{}
	for _, m := range got.Members {
		members = append(members, m.Principal.ID)
	}
	// 表示名は subject と同じなので、名前順は adminP < owner < teamMember。
	want := []string{uuid.UUID(e.users["adminP"].ID).String(), uuid.UUID(e.users["owner"].ID).String(), uuid.UUID(e.users["teamMember"].ID).String()}
	if strings.Join(members, ",") != strings.Join(want, ",") {
		t.Errorf("members = %v, want %v", members, want)
	}
	if len(got.Teams) != 1 || got.Teams[0].ID != e.dev.ID.String() {
		t.Errorf("teams = %+v", got.Teams)
	}
}
