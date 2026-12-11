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
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// workspaceEnv は実 DB と実 Service で組んだルータと、ワークスペース A・その admin / member・
// どこにも属さない登録済みの利用者を持つ。トークンの文字列がそのまま subject になる。
// Service の時計は now を返すので、テストから進められる。
type workspaceEnv struct {
	router                 http.Handler
	userRepo               *db.UserRepository
	workspaces             *appworkspace.Service
	now                    *time.Time
	wsA                    workspace.Workspace
	admin, member, outside user.User
}

func dbUser(t *testing.T, repo *db.UserRepository, sub string, admin bool) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject(sub)
	n, _ := user.NewDisplayName(sub)
	u := user.Register(s, user.Profile{DisplayName: n})
	if admin {
		u = u.GrantSystemAdmin()
	}
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func newWorkspaceEnv(t *testing.T) workspaceEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	tx := db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx, nil, nil, func() time.Time { return now }, &apptest.Recorder{})

	e := workspaceEnv{
		userRepo:   userRepo,
		workspaces: workspaces,
		now:        &now,
		admin:      dbUser(t, userRepo, "admin", true),
		member:     dbUser(t, userRepo, "member", false),
		outside:    dbUser(t, userRepo, "outside", true),
	}
	name, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, e.admin.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	ws, err = ws.AddMember(workspace.Member{Principal: e.member.ID.Principal(), DisplayName: e.member.Profile.DisplayName, Role: access.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.wsA = ws
	e.router = NewRouter(RouterDeps{
		API:  NewHandler(HandlerDeps{Users: users, Admins: users, Workspaces: workspaces}),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	})
	return e
}

func TestWorkspaceAPI_NonMemberGets404(t *testing.T) {
	e := newWorkspaceEnv(t)
	type req struct{ method, path, body string }
	requestsFor := func(ws string) []req {
		base := "/api/workspaces/" + ws
		target := base + "/members/" + e.member.ID.String()
		return []req{
			{http.MethodGet, base, ""},
			{http.MethodPatch, base, `{"name":"x","description":""}`},
			{http.MethodGet, base + "/members", ""},
			{http.MethodPatch, target, `{"role":"admin"}`},
			{http.MethodDelete, target, ""},
		}
	}
	existing := requestsFor(uuid.UUID(e.wsA.ID).String())
	unknown := requestsFor(uuid.NewString())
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
	w := request(e.router, http.MethodGet, "/api/workspaces/"+uuid.UUID(e.wsA.ID).String()+"/members", "admin", "")
	var members []struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &members); err != nil || len(members) != 2 {
		t.Fatalf("members after: %d %s, %v", w.Code, w.Body.String(), err)
	}
}

func TestWorkspaceAPI_ListOnlyMine(t *testing.T) {
	e := newWorkspaceEnv(t)
	w := request(e.router, http.MethodGet, "/api/workspaces", "outside", "")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("outside: got %d %s, want 200 []", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodGet, "/api/workspaces", "member", "")
	var list []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].ID != uuid.UUID(e.wsA.ID).String() {
		t.Errorf("member: got %d %s, %v", w.Code, w.Body.String(), err)
	}
}

func TestWorkspaceAPI_MemberForbidden(t *testing.T) {
	e := newWorkspaceEnv(t)
	path := "/api/workspaces/" + uuid.UUID(e.wsA.ID).String()
	w := request(e.router, http.MethodPatch, path, "member", `{"name":"x","description":""}`)
	if w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
		t.Errorf("got %d %s, want 403 forbidden", w.Code, w.Body.String())
	}
}

// 作成・取得・メンバー一覧・ロール変更・脱退がレスポンスの形どおりに通る。
func TestWorkspaceAPI_Lifecycle(t *testing.T) {
	e := newWorkspaceEnv(t)
	w := request(e.router, http.MethodPost, "/api/workspaces", "admin", `{"name":"  運用  "}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: got %d %s", w.Code, w.Body.String())
	}
	var created struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Name != "運用" {
		t.Fatalf("create: %s, %v", w.Body.String(), err)
	}
	if w := request(e.router, http.MethodPost, "/api/workspaces", "member", `{"name":"x"}`); w.Code != http.StatusForbidden {
		t.Errorf("create by non system admin: got %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodPost, "/api/workspaces", "admin", `{"name":" "}`); w.Code != http.StatusBadRequest {
		t.Errorf("blank name: got %d %s", w.Code, w.Body.String())
	}

	base := "/api/workspaces/" + uuid.UUID(e.wsA.ID).String()
	target := base + "/members/" + e.member.ID.String()
	w = request(e.router, http.MethodPatch, target, "admin", `{"role":"admin"}`)
	var m struct {
		Principal struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		} `json:"principal"`
		DisplayName string `json:"displayName"`
		Role        string `json:"role"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != http.StatusOK ||
		m.Principal.Kind != "user" || m.Principal.ID != e.member.ID.String() || m.DisplayName != "member" || m.Role != "admin" {
		t.Fatalf("change role: got %d %s, %v", w.Code, w.Body.String(), err)
	}
	if w := request(e.router, http.MethodPatch, target, "admin", `{"role":"viewer"}`); w.Code != http.StatusBadRequest {
		t.Errorf("viewer: got %d %s", w.Code, w.Body.String())
	}

	// admin が 2 人になったので admin は脱退できる。残る 1 人は脱退できない。
	self := base + "/members/" + e.admin.ID.String()
	if w := request(e.router, http.MethodDelete, self, "admin", ""); w.Code != http.StatusNoContent {
		t.Fatalf("leave: got %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, target, "member", ""); w.Code != http.StatusConflict || errorCode(t, w) != "conflict" {
		t.Errorf("last admin leave: got %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodGet, base, "admin", ""); w.Code != http.StatusNotFound {
		t.Errorf("after leaving: got %d %s, want 404", w.Code, w.Body.String())
	}
}
