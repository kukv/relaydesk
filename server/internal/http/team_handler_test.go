package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// teamEnv は実 DB と実 Service で組んだルータと、ワークスペース A(admin と member)・B(adminB)、
// A のチーム teamA(admin が管理者、member が一般メンバー)・B のチーム teamB(adminB)を持つ。
// outside はどこにも属さない。
type teamEnv struct {
	router                         http.Handler
	wsA, wsB                       workspace.ID
	teamA, teamB                   team.Team
	admin, member, adminB, outside user.User
	workspaces                     *appworkspace.Service
}

func newTeamEnv(t *testing.T) teamEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	tx := db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx, nil,
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo)}, time.Now, &apptest.Recorder{})
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx, nil)

	e := teamEnv{
		admin:   dbUser(t, userRepo, "admin", true),
		member:  dbUser(t, userRepo, "member", false),
		adminB:  dbUser(t, userRepo, "adminB", true),
		outside: dbUser(t, userRepo, "outside", true),
	}
	e.workspaces = workspaces
	n, _ := workspace.NewName("A")
	wsA, err := workspaces.Create(ctx, e.admin.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	wsA, err = wsA.AddMember(workspace.Member{Principal: e.member.ID.Principal(), DisplayName: e.member.Profile.DisplayName, Role: access.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	n, _ = workspace.NewName("B")
	wsB, err := workspaces.Create(ctx, e.adminB.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.wsA, e.wsB = wsA.ID, wsB.ID

	tn, _ := team.NewName("開発")
	if e.teamA, err = teams.Create(ctx, e.admin.ID, e.wsA, tn); err != nil {
		t.Fatal(err)
	}
	if e.teamA, err = teams.PutMember(ctx, e.admin.ID, e.wsA, e.teamA.ID, e.member.ID, access.TeamRoleMember); err != nil {
		t.Fatal(err)
	}
	if e.teamB, err = teams.Create(ctx, e.adminB.ID, e.wsB, tn); err != nil {
		t.Fatal(err)
	}
	e.router = NewRouter(RouterDeps{
		API:  NewHandler(HandlerDeps{Users: users, Admins: users, Workspaces: workspaces, Teams: teams}),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	})
	return e
}

type apiTeam struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Members []struct {
		UserID      string `json:"userId"`
		DisplayName string `json:"displayName"`
		Role        string `json:"role"`
	} `json:"members"`
}

func teamsBase(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/teams"
}

func teamPath(ws workspace.ID, id team.ID) string {
	return teamsBase(ws) + "/" + uuid.UUID(id).String()
}

func getTeam(t *testing.T, router http.Handler, path, token string) apiTeam {
	t.Helper()
	w := request(router, http.MethodGet, path, token, "")
	var got apiTeam
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s, %v", path, w.Code, w.Body.String(), err)
	}
	return got
}

type teamReq struct{ method, path, body string }

// teamRequests は 7 つの経路を、本文を正しい形にして並べる(400 で先に弾かれないように)。
func teamRequests(ws workspace.ID, id team.ID, target user.ID) []teamReq {
	tp := teamPath(ws, id)
	mp := tp + "/members/" + target.String()
	return []teamReq{
		{http.MethodGet, teamsBase(ws), ""},
		{http.MethodPost, teamsBase(ws), `{"name":"x"}`},
		{http.MethodGet, tp, ""},
		{http.MethodPatch, tp, `{"name":"x"}`},
		{http.MethodDelete, tp, ""},
		{http.MethodPut, mp, `{"role":"admin"}`},
		{http.MethodDelete, mp, ""},
	}
}

// サービスアカウントはワークスペースのメンバーでもチームに入れられず、403 になる。
func TestTeamAPI_PutServiceAccountForbidden(t *testing.T) {
	e := newTeamEnv(t)
	sa, err := e.workspaces.EnsureServiceAccount(context.Background(), e.wsA)
	if err != nil {
		t.Fatal(err)
	}
	path := teamPath(e.wsA, e.teamA.ID) + "/members/" + sa.String()
	mustStatus(t, request(e.router, http.MethodPut, path, "admin", `{"role":"member"}`), http.StatusForbidden, "put service account")
	got := getTeam(t, e.router, teamPath(e.wsA, e.teamA.ID), "admin")
	for _, m := range got.Members {
		if m.UserID == sa.String() {
			t.Errorf("members = %+v, want without the service account", got.Members)
		}
	}
}

func TestTeamAPI_NonMemberGets404(t *testing.T) {
	e := newTeamEnv(t)
	existing := teamRequests(e.wsA, e.teamA.ID, e.member.ID)
	unknown := teamRequests(workspace.NewID(), e.teamA.ID, e.member.ID)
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
	w := request(e.router, http.MethodGet, teamsBase(e.wsA), "admin", "")
	var list []apiTeam
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Name != "開発" || len(list[0].Members) != 2 {
		t.Fatalf("teams after: %d %s, %v", w.Code, w.Body.String(), err)
	}
}

// A の admin が A のパスで B のチームを操作しても 404 で、B のチームは変わらない。
func TestTeamAPI_OtherWorkspaceTeam(t *testing.T) {
	e := newTeamEnv(t)
	before := getTeam(t, e.router, teamPath(e.wsB, e.teamB.ID), "adminB")

	tp := teamPath(e.wsA, e.teamB.ID)
	reqs := []teamReq{
		{http.MethodGet, tp, ""},
		{http.MethodPatch, tp, `{"name":"乗っ取り"}`},
		{http.MethodDelete, tp, ""},
		// 追加する相手は A のメンバーにして、404 がチームの絞り込みから来るようにする。
		{http.MethodPut, tp + "/members/" + e.member.ID.String(), `{"role":"admin"}`},
		{http.MethodDelete, tp + "/members/" + e.adminB.ID.String(), ""},
	}
	for _, r := range reqs {
		w := request(e.router, r.method, r.path, "admin", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404 not_found", r.method, r.path, w.Code, w.Body.String())
		}
	}

	after := getTeam(t, e.router, teamPath(e.wsB, e.teamB.ID), "adminB")
	if after.Name != before.Name || !slices.Equal(after.Members, before.Members) {
		t.Errorf("B's team changed: before %+v, after %+v", before, after)
	}
	if w := request(e.router, http.MethodGet, teamsBase(e.wsA), "admin", ""); w.Code != http.StatusOK {
		t.Fatalf("list A: %d", w.Code)
	} else {
		var list []apiTeam
		_ = json.Unmarshal(w.Body.Bytes(), &list)
		for _, x := range list {
			if x.ID == uuid.UUID(e.teamB.ID).String() {
				t.Errorf("B's team listed in A: %+v", list)
			}
		}
	}
}

// 作成・メンバーの追加・名前の変更・脱退・削除がレスポンスの形どおりに通り、エラーが正しいステータスになる。
func TestTeamAPI_Lifecycle(t *testing.T) {
	e := newTeamEnv(t)
	w := request(e.router, http.MethodPost, teamsBase(e.wsA), "admin", `{"name":"  運用  "}`)
	var created apiTeam
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated || created.Name != "運用" ||
		len(created.Members) != 1 || created.Members[0].UserID != e.admin.ID.String() ||
		created.Members[0].DisplayName != "admin" || created.Members[0].Role != "admin" {
		t.Fatalf("create: %d %s, %v", w.Code, w.Body.String(), err)
	}
	if w := request(e.router, http.MethodPost, teamsBase(e.wsA), "admin", `{"name":"運用"}`); w.Code != http.StatusConflict || errorCode(t, w) != "conflict" {
		t.Errorf("duplicate name: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, teamsBase(e.wsA), "member", `{"name":"x"}`); w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
		t.Errorf("create by member: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, teamsBase(e.wsA), "admin", `{"name":" "}`); w.Code != http.StatusBadRequest {
		t.Errorf("blank name: %d %s", w.Code, w.Body.String())
	}

	id, _ := team.ParseID(created.ID)
	tp := teamPath(e.wsA, id)
	w = request(e.router, http.MethodPut, tp+"/members/"+e.member.ID.String(), "admin", `{"role":"admin"}`)
	var put apiTeam
	if err := json.Unmarshal(w.Body.Bytes(), &put); err != nil || w.Code != http.StatusOK || len(put.Members) != 2 ||
		put.Members[1].DisplayName != "member" || put.Members[1].Role != "admin" {
		t.Fatalf("put member: %d %s, %v", w.Code, w.Body.String(), err)
	}
	if w := request(e.router, http.MethodPut, tp+"/members/"+e.outside.ID.String(), "admin", `{"role":"member"}`); w.Code != http.StatusBadRequest {
		t.Errorf("non workspace member: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPut, tp+"/members/"+e.member.ID.String(), "admin", `{"role":"owner"}`); w.Code != http.StatusBadRequest {
		t.Errorf("invalid role: %d %s", w.Code, w.Body.String())
	}
	// チームの管理者(ワークスペースでは member)は名前を変えられるが、削除はできない。
	if w := request(e.router, http.MethodPatch, tp, "member", `{"name":"開発"}`); w.Code != http.StatusConflict {
		t.Errorf("rename to duplicate: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPatch, tp, "member", `{"name":"運用2"}`); w.Code != http.StatusOK {
		t.Errorf("rename by team admin: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, tp, "member", ""); w.Code != http.StatusForbidden {
		t.Errorf("delete by team admin: %d %s", w.Code, w.Body.String())
	}
	// 本人の脱退。
	if w := request(e.router, http.MethodDelete, tp+"/members/"+e.member.ID.String(), "member", ""); w.Code != http.StatusNoContent {
		t.Errorf("leave: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, tp, "admin", ""); w.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodGet, tp, "admin", ""); w.Code != http.StatusNotFound {
		t.Errorf("after delete: %d %s", w.Code, w.Body.String())
	}
}
