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
	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// labelEnv は実 DB と実 Service で組んだルータと、ワークスペース A(admin と member)・B(adminB)を持つ。
// outside はどこにも属さない。
type labelEnv struct {
	router                         http.Handler
	wsA, wsB                       workspace.ID
	admin, member, adminB, outside user.User
}

func newLabelEnv(t *testing.T) labelEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	tx := db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx, nil, nil, time.Now, &apptest.Recorder{})
	labels := applabel.NewService(db.NewLabelRepository(gdb), workspaces, wsRepo, tx)

	e := labelEnv{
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
		API:  NewHandler(HandlerDeps{Users: users, Admins: users, Workspaces: workspaces, Labels: labels}),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	})
	return e
}

type apiLabel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

func labelsBase(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/labels"
}

func listLabels(t *testing.T, router http.Handler, ws workspace.ID, token string) []apiLabel {
	t.Helper()
	w := request(router, http.MethodGet, labelsBase(ws), token, "")
	var got []apiLabel
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET labels: %d %s, %v", w.Code, w.Body.String(), err)
	}
	return got
}

func createLabel(t *testing.T, router http.Handler, ws workspace.ID, token, body string) apiLabel {
	t.Helper()
	w := request(router, http.MethodPost, labelsBase(ws), token, body)
	var got apiLabel
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("POST label: %d %s, %v", w.Code, w.Body.String(), err)
	}
	return got
}

func labelRequests(ws workspace.ID, id string) []statusReq {
	base := labelsBase(ws)
	body := `{"name":"x","color":"#000000"}`
	return []statusReq{
		{http.MethodGet, base, ""},
		{http.MethodPost, base, body},
		{http.MethodPatch, base + "/" + id, body},
		{http.MethodDelete, base + "/" + id, ""},
	}
}

func TestLabelAPI_NonMemberGets404(t *testing.T) {
	e := newLabelEnv(t)
	l := createLabel(t, e.router, e.wsA, "admin", `{"name":"バグ","color":"#ff0000"}`)
	before := listLabels(t, e.router, e.wsA, "admin")
	existing := labelRequests(e.wsA, l.ID)
	unknown := labelRequests(workspace.NewID(), l.ID)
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
	if after := listLabels(t, e.router, e.wsA, "admin"); !slices.Equal(after, before) {
		t.Errorf("labels changed: %+v", after)
	}
}

// A の admin が A のパスで B のラベルを変える・消しても 404 で、B のラベルは変わらない。
func TestLabelAPI_OtherWorkspaceLabel(t *testing.T) {
	e := newLabelEnv(t)
	inB := createLabel(t, e.router, e.wsB, "adminB", `{"name":"B のラベル","color":"#00ff00"}`)
	beforeB := listLabels(t, e.router, e.wsB, "adminB")
	target := labelsBase(e.wsA) + "/" + inB.ID
	for _, r := range []statusReq{
		{http.MethodPatch, target, `{"name":"乗っ取り","color":"#000000"}`},
		{http.MethodDelete, target, ""},
	} {
		w := request(e.router, r.method, r.path, "admin", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404 not_found", r.method, r.path, w.Code, w.Body.String())
		}
	}
	if after := listLabels(t, e.router, e.wsB, "adminB"); !slices.Equal(after, beforeB) {
		t.Errorf("B's labels changed: %+v", after)
	}
}

// 作成・変更・削除がレスポンスの形どおりに通り、エラーが正しいステータスになる。
func TestLabelAPI_Lifecycle(t *testing.T) {
	e := newLabelEnv(t)
	base := labelsBase(e.wsA)
	created := createLabel(t, e.router, e.wsA, "admin", `{"name":" バグ ","color":"#ABCDEF"}`)
	if created.Name != "バグ" || created.Color != "#abcdef" {
		t.Fatalf("created = %+v", created)
	}
	for name, tc := range map[string]struct {
		method, path, token, body string
		code                      int
	}{
		"duplicate name":   {http.MethodPost, base, "admin", `{"name":"バグ","color":"#000000"}`, http.StatusConflict},
		"by member":        {http.MethodPost, base, "member", `{"name":"x","color":"#000000"}`, http.StatusForbidden},
		"patch by member":  {http.MethodPatch, base + "/" + created.ID, "member", `{"name":"x","color":"#000000"}`, http.StatusForbidden},
		"delete by member": {http.MethodDelete, base + "/" + created.ID, "member", "", http.StatusForbidden},
		"bad color":        {http.MethodPost, base, "admin", `{"name":"x","color":"red"}`, http.StatusBadRequest},
		"empty name":       {http.MethodPost, base, "admin", `{"name":"  ","color":"#000000"}`, http.StatusBadRequest},
	} {
		if w := request(e.router, tc.method, tc.path, tc.token, tc.body); w.Code != tc.code {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body.String(), tc.code)
		}
	}
	other := createLabel(t, e.router, e.wsA, "admin", `{"name":"機能","color":"#000000"}`)
	if w := request(e.router, http.MethodPatch, base+"/"+other.ID, "admin", `{"name":"バグ","color":"#000000"}`); w.Code != http.StatusConflict {
		t.Errorf("rename to existing: %d %s", w.Code, w.Body.String())
	}

	w := request(e.router, http.MethodPatch, base+"/"+created.ID, "admin", `{"name":"不具合","color":"#000000"}`)
	var updated apiLabel
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil || w.Code != http.StatusOK || updated.ID != created.ID || updated.Name != "不具合" {
		t.Fatalf("update: %d %s, %v", w.Code, w.Body.String(), err)
	}
	if got := listLabels(t, e.router, e.wsA, "member"); len(got) != 2 {
		t.Errorf("list by member: %+v", got)
	}
	if w := request(e.router, http.MethodDelete, base+"/"+created.ID, "admin", ""); w.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, base+"/"+created.ID, "admin", ""); w.Code != http.StatusNotFound {
		t.Errorf("delete again: %d %s", w.Code, w.Body.String())
	}
	if got := listLabels(t, e.router, e.wsA, "admin"); len(got) != 1 || got[0].Name != "機能" {
		t.Errorf("after delete: %+v", got)
	}
}
