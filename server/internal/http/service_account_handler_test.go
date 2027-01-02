package httpapi

import (
	"context"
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
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// saEnv は実 DB と実 Service で組んだルータ。ワークスペース ws の管理者 admin とメンバー member、どこにも属さない
// outside がいて、自動化のサービスアカウントが用意済み。
type saEnv struct {
	router     http.Handler
	ws         workspace.ID
	automation string
}

func newSAEnv(t *testing.T) saEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo, wsRepo, tx := db.NewUserRepository(gdb), db.NewWorkspaceRepository(gdb), db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx, nil, nil, time.Now, &apptest.Recorder{})
	admin, member := dbUser(t, userRepo, "admin", true), dbUser(t, userRepo, "member", false)
	dbUser(t, userRepo, "outside", false)
	n, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, admin.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.AddMember(ctx, ws.ID, workspace.Member{Principal: member.ID.Principal(), DisplayName: member.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	automation, err := workspaces.EnsureServiceAccount(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(RouterDeps{
		API:  NewHandler(HandlerDeps{Users: users, Workspaces: workspaces}),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	})
	return saEnv{router: router, ws: ws.ID, automation: automation.String()}
}

func (e saEnv) path(suffix string) string {
	return "/api/workspaces/" + uuid.UUID(e.ws).String() + "/service-accounts" + suffix
}

type apiServiceAccount struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Deleted     bool   `json:"deleted"`
}

func (e saEnv) create(t *testing.T, body string) apiServiceAccount {
	t.Helper()
	w := request(e.router, http.MethodPost, e.path(""), "admin", body)
	mustStatus(t, w, http.StatusCreated, "create")
	return decodeJSON[apiServiceAccount](t, w)
}

func (e saEnv) list(t *testing.T) []apiServiceAccount {
	t.Helper()
	w := request(e.router, http.MethodGet, e.path(""), "member", "")
	mustStatus(t, w, http.StatusOK, "list")
	return decodeJSON[[]apiServiceAccount](t, w)
}

func TestServiceAccountAPI_CRUD(t *testing.T) {
	e := newSAEnv(t)
	if got := e.list(t); got == nil || len(got) != 0 {
		t.Errorf("initial list = %+v, want []", got)
	}
	a := e.create(t, `{"name":" 脆弱性検知 ","description":"CVE"}`)
	if a.Name != "脆弱性検知" || a.Description != "CVE" || a.Deleted {
		t.Errorf("created = %+v", a)
	}
	if got := e.list(t); len(got) != 1 || got[0] != a {
		t.Errorf("list = %+v", got)
	}

	w := request(e.router, http.MethodPatch, e.path("/"+a.ID), "admin", `{"description":""}`)
	mustStatus(t, w, http.StatusOK, "update")
	if u := decodeJSON[apiServiceAccount](t, w); u.Name != a.Name || u.Description != "" {
		t.Errorf("updated = %+v", u)
	}

	mustStatus(t, request(e.router, http.MethodDelete, e.path("/"+a.ID), "admin", ""), http.StatusNoContent, "delete")
	if got := e.list(t); len(got) != 1 || !got[0].Deleted || got[0].Name != a.Name {
		t.Errorf("list after delete = %+v", got)
	}
}

func TestServiceAccountAPI_Errors(t *testing.T) {
	e := newSAEnv(t)
	a := e.create(t, `{"name":"A"}`)
	one := e.path("/" + a.ID)
	unknown := e.path("/" + uuid.NewString())
	long := strings.Repeat("あ", 501)

	for _, tt := range []struct {
		label, method, path, token, body string
		want                             int
	}{
		{"blank name", http.MethodPost, e.path(""), "admin", `{"name":"  "}`, http.StatusBadRequest},
		{"long description", http.MethodPost, e.path(""), "admin", `{"name":"B","description":"` + long + `"}`, http.StatusBadRequest},
		{"duplicate", http.MethodPost, e.path(""), "admin", `{"name":"A"}`, http.StatusConflict},
		{"member creates", http.MethodPost, e.path(""), "member", `{"name":"B"}`, http.StatusForbidden},
		{"outsider lists", http.MethodGet, e.path(""), "outside", "", http.StatusNotFound},
		{"update blank name", http.MethodPatch, one, "admin", `{"name":""}`, http.StatusBadRequest},
		{"update long description", http.MethodPatch, one, "admin", `{"description":"` + long + `"}`, http.StatusBadRequest},
		{"member updates", http.MethodPatch, one, "member", `{"name":"B"}`, http.StatusForbidden},
		{"update unknown", http.MethodPatch, unknown, "admin", `{"name":"B"}`, http.StatusNotFound},
		{"member deletes", http.MethodDelete, one, "member", "", http.StatusForbidden},
		{"delete unknown", http.MethodDelete, unknown, "admin", "", http.StatusNotFound},
		{"delete automation", http.MethodDelete, e.path("/" + e.automation), "admin", "", http.StatusForbidden},
	} {
		mustStatus(t, request(e.router, tt.method, tt.path, tt.token, tt.body), tt.want, tt.label)
	}
}

func TestMemberAPI_AutomationFlag(t *testing.T) {
	e := newSAEnv(t)
	a := e.create(t, `{"name":"A"}`)
	w := request(e.router, http.MethodGet, "/api/workspaces/"+uuid.UUID(e.ws).String()+"/members", "member", "")
	mustStatus(t, w, http.StatusOK, "members")
	type member struct {
		Principal struct {
			ID string `json:"id"`
		} `json:"principal"`
		ServiceAccount bool `json:"serviceAccount"`
		Automation     bool `json:"automation"`
	}
	got := map[string][2]bool{}
	for _, m := range decodeJSON[[]member](t, w) {
		got[m.Principal.ID] = [2]bool{m.ServiceAccount, m.Automation}
	}
	if len(got) != 4 || got[a.ID] != [2]bool{true, false} || got[e.automation] != [2]bool{true, true} {
		t.Errorf("serviceAccount/automation = %+v", got)
	}
}
