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
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// statusEnv は実 DB と実 Service で組んだルータと、ワークスペース A(admin と member)・B(adminB)を持つ。
// ワークスペースは既定のステータスを入れるフック付きで作る。outside はどこにも属さない。
type statusEnv struct {
	router                         http.Handler
	wsA, wsB                       workspace.ID
	admin, member, adminB, outside user.User
}

func newStatusEnv(t *testing.T) statusEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	tx := db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo)}, nil, time.Now, &apptest.Recorder{})
	statuses := appstatus.NewService(statusRepo, workspaces, wsRepo, tx)

	e := statusEnv{
		admin:   dbUser(t, userRepo, "admin", true),
		member:  dbUser(t, userRepo, "member", false),
		adminB:  dbUser(t, userRepo, "adminB", true),
		outside: dbUser(t, userRepo, "outside", true),
	}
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
	e.router = NewRouter(RouterDeps{
		API:  NewHandler(HandlerDeps{Users: users, Admins: users, Workspaces: workspaces, Statuses: statuses}),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	})
	return e
}

type apiStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	Category  string `json:"category"`
	Duplicate bool   `json:"duplicate"`
	Position  int    `json:"position"`
}

func statusesBase(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/statuses"
}

func listStatuses(t *testing.T, router http.Handler, ws workspace.ID, token string) []apiStatus {
	t.Helper()
	w := request(router, http.MethodGet, statusesBase(ws), token, "")
	var got []apiStatus
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET statuses: %d %s, %v", w.Code, w.Body.String(), err)
	}
	return got
}

func TestStatusAPI_SeededOnCreate(t *testing.T) {
	e := newStatusEnv(t)
	w := request(e.router, http.MethodPost, "/api/workspaces", "admin", `{"name":"新規","description":""}`)
	var ws struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ws); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create workspace: %d %s, %v", w.Code, w.Body.String(), err)
	}
	id, _ := workspace.ParseID(ws.ID)
	got := listStatuses(t, e.router, id, "admin")
	want := []apiStatus{
		{Name: "Backlog", Color: "#94a3b8", Category: "backlog"},
		{Name: "ToDo", Color: "#64748b", Category: "not_started"},
		{Name: "In Progress", Color: "#ca8a04", Category: "in_progress"},
		{Name: "On Hold", Color: "#9333ea", Category: "on_hold"},
		{Name: "In Review", Color: "#16a34a", Category: "in_review"},
		{Name: "Done", Color: "#2563eb", Category: "done"},
		{Name: "Cancel", Color: "#9ca3af", Category: "canceled"},
		{Name: "Duplicate", Color: "#9ca3af", Category: "canceled", Duplicate: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d statuses: %+v", len(got), got)
	}
	for i := range want {
		want[i].ID, want[i].Position = got[i].ID, i
		if got[i] != want[i] {
			t.Errorf("[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

type statusReq struct{ method, path, body string }

// statusRequests は 5 つの経路を、本文を正しい形にして並べる(400 で先に弾かれないように)。
func statusRequests(ws workspace.ID, id string) []statusReq {
	base := statusesBase(ws)
	return []statusReq{
		{http.MethodGet, base, ""},
		{http.MethodPost, base, `{"name":"x","color":"#000000","category":"done"}`},
		{http.MethodPatch, base + "/" + id, `{"name":"x","color":"#000000","duplicate":false}`},
		{http.MethodDelete, base + "/" + id, ""},
		{http.MethodPut, base + "/order", `{"ids":["` + id + `"]}`},
	}
}

func TestStatusAPI_NonMemberGets404(t *testing.T) {
	e := newStatusEnv(t)
	before := listStatuses(t, e.router, e.wsA, "admin")
	id := before[1].ID
	existing := statusRequests(e.wsA, id)
	unknown := statusRequests(workspace.NewID(), id)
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
	if after := listStatuses(t, e.router, e.wsA, "admin"); !slices.Equal(after, before) {
		t.Errorf("statuses changed: %+v", after)
	}
}

// A の admin が A のパスで B のステータスを変える・消しても 404 で、B のステータスは変わらない。
func TestStatusAPI_OtherWorkspaceStatus(t *testing.T) {
	e := newStatusEnv(t)
	beforeB := listStatuses(t, e.router, e.wsB, "adminB")
	beforeA := listStatuses(t, e.router, e.wsA, "admin")
	target := statusesBase(e.wsA) + "/" + beforeB[1].ID
	for _, r := range []statusReq{
		{http.MethodPatch, target, `{"name":"乗っ取り","color":"#000000","duplicate":false}`},
		{http.MethodDelete, target, ""},
	} {
		w := request(e.router, r.method, r.path, "admin", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404 not_found", r.method, r.path, w.Code, w.Body.String())
		}
	}
	if after := listStatuses(t, e.router, e.wsB, "adminB"); !slices.Equal(after, beforeB) {
		t.Errorf("B's statuses changed: %+v", after)
	}
	if after := listStatuses(t, e.router, e.wsA, "admin"); !slices.Equal(after, beforeA) {
		t.Errorf("A's statuses changed: %+v", after)
	}
}

// 作成・変更・並べ替え・削除がレスポンスの形どおりに通り、エラーが正しいステータスになる。
func TestStatusAPI_Lifecycle(t *testing.T) {
	e := newStatusEnv(t)
	base := statusesBase(e.wsA)
	w := request(e.router, http.MethodPost, base, "admin", `{"name":" 保留 ","color":"#ABCDEF","category":"in_progress"}`)
	var created apiStatus
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated ||
		created.Name != "保留" || created.Color != "#abcdef" || created.Category != "in_progress" || created.Duplicate || created.Position != 8 {
		t.Fatalf("create: %d %s, %v", w.Code, w.Body.String(), err)
	}
	for name, tc := range map[string]struct {
		token, body string
		code        int
	}{
		"duplicate name":       {"admin", `{"name":"保留","color":"#000000","category":"done"}`, http.StatusConflict},
		"by member":            {"member", `{"name":"x","color":"#000000","category":"done"}`, http.StatusForbidden},
		"bad color":            {"admin", `{"name":"x","color":"red","category":"done"}`, http.StatusBadRequest},
		"bad category":         {"admin", `{"name":"x","color":"#000000","category":"todo"}`, http.StatusBadRequest},
		"duplicate not cancel": {"admin", `{"name":"x","color":"#000000","category":"done","duplicate":true}`, http.StatusBadRequest},
	} {
		if w := request(e.router, http.MethodPost, base, tc.token, tc.body); w.Code != tc.code {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body.String(), tc.code)
		}
	}

	w = request(e.router, http.MethodPatch, base+"/"+created.ID, "admin", `{"name":"待ち","color":"#000000","duplicate":false}`)
	var updated apiStatus
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil || w.Code != http.StatusOK || updated.Name != "待ち" || updated.Category != "in_progress" {
		t.Fatalf("update: %d %s, %v", w.Code, w.Body.String(), err)
	}

	list := listStatuses(t, e.router, e.wsA, "member")
	ids := []string{created.ID}
	for _, s := range list[:len(list)-1] {
		ids = append(ids, s.ID)
	}
	body, _ := json.Marshal(map[string][]string{"ids": ids})
	w = request(e.router, http.MethodPut, base+"/order", "admin", string(body))
	var reordered []apiStatus
	if err := json.Unmarshal(w.Body.Bytes(), &reordered); err != nil || w.Code != http.StatusOK || reordered[0].ID != created.ID || reordered[0].Position != 0 {
		t.Fatalf("reorder: %d %s, %v", w.Code, w.Body.String(), err)
	}
	if w := request(e.router, http.MethodPut, base+"/order", "admin", `{"ids":["`+created.ID+`"]}`); w.Code != http.StatusBadRequest {
		t.Errorf("partial reorder: %d %s", w.Code, w.Body.String())
	}

	// In Review は in_review の最後の 1 つなので消せない。
	if w := request(e.router, http.MethodDelete, base+"/"+list[4].ID, "admin", ""); w.Code != http.StatusConflict {
		t.Errorf("delete last of category: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, base+"/"+created.ID, "admin", ""); w.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", w.Code, w.Body.String())
	}
	if got := listStatuses(t, e.router, e.wsA, "admin"); len(got) != 8 || got[0].Name != "Backlog" || got[0].Position != 0 {
		t.Errorf("after delete: %+v", got)
	}
}
