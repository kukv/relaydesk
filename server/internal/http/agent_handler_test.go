package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// agentEnv は実 DB と実 Service で組んだ、エージェントが有効なルータと無効なルータを持つ。ワークスペース ws の
// 管理者 admin とメンバー member、どこにも属さない outside がいる。
type agentEnv struct {
	router, disabled http.Handler
	ws               workspace.ID
}

func newAgentEnv(t *testing.T) agentEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	tx := db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx, nil, nil, time.Now, &apptest.Recorder{})
	admin, member := dbUser(t, userRepo, "admin", true), dbUser(t, userRepo, "member", false)
	dbUser(t, userRepo, "outside", false)
	n, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, admin.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: member.ID.Principal(), DisplayName: member.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	hooks := []appworkspace.MemberRemovedHook{appproject.NewMemberRemovalHook(db.NewProjectRepository(gdb))}
	service := func(enabled bool) *appagent.Service {
		return appagent.NewService(appagent.Deps{
			Agents: db.NewAgentRepository(gdb), Workspaces: wsRepo, Scoper: workspaces, Enabled: enabled, Tx: tx, Hooks: hooks,
		})
	}
	router := func(svc *appagent.Service) http.Handler {
		return NewRouter(RouterDeps{
			API:  NewHandler(HandlerDeps{Users: users, Workspaces: workspaces, Agents: svc}),
			Auth: Authenticate(tokenVerifier{}, users),
			SPA:  testSPA,
		})
	}
	return agentEnv{router: router(service(true)), disabled: router(service(false)), ws: ws.ID}
}

func (e agentEnv) path(suffix string) string {
	return "/api/workspaces/" + uuid.UUID(e.ws).String() + "/agents" + suffix
}

type apiAgent struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	DisplayName  string `json:"displayName"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Instructions string `json:"instructions"`
}

type apiAgentList struct {
	Enabled   bool       `json:"enabled"`
	CanManage bool       `json:"canManage"`
	Agents    []apiAgent `json:"agents"`
}

func (e agentEnv) create(t *testing.T, token, name string) apiAgent {
	t.Helper()
	body := `{"name":"` + name + `","displayName":"Reviewer","instructions":"レビューする"}`
	w := request(e.router, http.MethodPost, e.path(""), token, body)
	mustStatus(t, w, http.StatusCreated, "create")
	return decodeJSON[apiAgent](t, w)
}

func (e agentEnv) list(t *testing.T, r http.Handler, token string) apiAgentList {
	t.Helper()
	w := request(r, http.MethodGet, e.path(""), token, "")
	mustStatus(t, w, http.StatusOK, "list as "+token)
	return decodeJSON[apiAgentList](t, w)
}

// キーの無い作成の要求が通り、応答にキーの項目(apiKey・keyConfigured)は無い。
func TestAgentAPI_CreateListUpdateDelete(t *testing.T) {
	e := newAgentEnv(t)
	w := request(e.router, http.MethodPost, e.path(""), "admin", `{"name":"reviewer","displayName":"Reviewer"}`)
	mustStatus(t, w, http.StatusCreated, "create")
	if body := strings.ToLower(w.Body.String()); strings.Contains(body, "apikey") || strings.Contains(body, "keyconfigured") {
		t.Errorf("response has a key field: %s", w.Body.String())
	}
	a := decodeJSON[apiAgent](t, w)
	if a.Name != "reviewer" || a.Model != "claude-opus-5-5" {
		t.Errorf("created = %+v", a)
	}

	if got := e.list(t, e.router, "member"); !got.Enabled || got.CanManage || len(got.Agents) != 1 || got.Agents[0].ID != a.ID {
		t.Errorf("member list = %+v", got)
	}
	if got := e.list(t, e.router, "admin"); !got.CanManage {
		t.Errorf("admin list = %+v", got)
	}

	w = request(e.router, http.MethodPatch, e.path("/"+a.ID), "admin", `{"displayName":"New Name","model":"claude-haiku-5-5"}`)
	mustStatus(t, w, http.StatusOK, "update")
	if u := decodeJSON[apiAgent](t, w); u.DisplayName != "New Name" || u.Model != "claude-haiku-5-5" || u.Instructions != "" {
		t.Errorf("updated = %+v", u)
	}

	mustStatus(t, request(e.router, http.MethodDelete, e.path("/"+a.ID), "admin", ""), http.StatusNoContent, "delete")
	if got := e.list(t, e.router, "admin"); got.Agents == nil || len(got.Agents) != 0 {
		t.Errorf("after delete = %+v", got)
	}
}

// 古いクライアントが apiKey を送っても、無視して作成・変更が通る。送ったキーはどの本文にも出ない。
func TestAgentAPI_IgnoresLegacyAPIKey(t *testing.T) {
	e := newAgentEnv(t)
	const legacyKey = "sk-ant-legacy-value-123"
	w := request(e.router, http.MethodPost, e.path(""), "admin", `{"name":"reviewer","displayName":"R","apiKey":"`+legacyKey+`"}`)
	mustStatus(t, w, http.StatusCreated, "create with apiKey")
	bodies := []string{w.Body.String()}
	id := decodeJSON[apiAgent](t, w).ID
	w = request(e.router, http.MethodPatch, e.path("/"+id), "admin", `{"apiKey":"`+legacyKey+`"}`)
	mustStatus(t, w, http.StatusOK, "update with apiKey")
	bodies = append(bodies, w.Body.String(), request(e.router, http.MethodGet, e.path(""), "admin", "").Body.String())
	for _, b := range bodies {
		if strings.Contains(b, legacyKey) {
			t.Errorf("body leaks the key: %s", b)
		}
	}
}

func TestAgentAPI_Validation(t *testing.T) {
	e := newAgentEnv(t)
	for name, body := range map[string]string{
		"bad name":  `{"name":"Bad Name","displayName":"R"}`,
		"bad model": `{"name":"ok","displayName":"R","model":"gpt-5"}`,
	} {
		w := request(e.router, http.MethodPost, e.path(""), "admin", body)
		mustStatus(t, w, http.StatusBadRequest, name)
		if c := errorCode(t, w); c != "validation" {
			t.Errorf("%s: code = %q", name, c)
		}
	}
}

// 変更でも、モデルを検証する。
func TestAgentAPI_UpdateValidation(t *testing.T) {
	e := newAgentEnv(t)
	a := e.create(t, "admin", "reviewer")
	w := request(e.router, http.MethodPatch, e.path("/"+a.ID), "admin", `{"model":"gpt-5"}`)
	mustStatus(t, w, http.StatusBadRequest, "bad model")
	if c := errorCode(t, w); c != "validation" {
		t.Errorf("bad model: code = %q", c)
	}
}

// 作るときに effort を省略すると high になり、変更で low にできる。不正な effort は 400。一覧にも effort が出る。
func TestAgentEffortCreateUpdate(t *testing.T) {
	e := newAgentEnv(t)
	a := e.create(t, "admin", "reviewer")
	if a.Effort != "high" {
		t.Errorf("created effort = %q, want high", a.Effort)
	}
	w := request(e.router, http.MethodPatch, e.path("/"+a.ID), "admin", `{"effort":"low"}`)
	mustStatus(t, w, http.StatusOK, "update")
	if u := decodeJSON[apiAgent](t, w); u.Effort != "low" || u.Model != a.Model || u.DisplayName != a.DisplayName {
		t.Errorf("updated = %+v", u)
	}
	if got := e.list(t, e.router, "member"); len(got.Agents) != 1 || got.Agents[0].Effort != "low" {
		t.Errorf("list = %+v", got)
	}
	// 変更で effort を渡さなければ変えない。
	w = request(e.router, http.MethodPatch, e.path("/"+a.ID), "admin", `{"displayName":"R2"}`)
	mustStatus(t, w, http.StatusOK, "update without effort")
	if u := decodeJSON[apiAgent](t, w); u.Effort != "low" {
		t.Errorf("effort = %q, want low", u.Effort)
	}

	w = request(e.router, http.MethodPost, e.path(""), "admin", `{"name":"fast","displayName":"F","effort":"max"}`)
	mustStatus(t, w, http.StatusCreated, "create with effort")
	if c := decodeJSON[apiAgent](t, w); c.Effort != "max" {
		t.Errorf("created effort = %q, want max", c.Effort)
	}
	for what, r := range map[string]struct{ method, path, body string }{
		"create": {http.MethodPost, e.path(""), `{"name":"bad","displayName":"B","effort":"ultra"}`},
		"update": {http.MethodPatch, e.path("/" + a.ID), `{"effort":"ultra"}`},
	} {
		w := request(e.router, r.method, r.path, "admin", r.body)
		mustStatus(t, w, http.StatusBadRequest, what)
		if c := errorCode(t, w); c != "validation" {
			t.Errorf("%s: code = %q", what, c)
		}
	}
}

// 無いエージェントの変更・削除は 404。
func TestAgentAPI_UnknownAgent(t *testing.T) {
	e := newAgentEnv(t)
	id := uuid.NewString()
	mustStatus(t, request(e.router, http.MethodPatch, e.path("/"+id), "admin", `{"displayName":"x"}`), http.StatusNotFound, "update")
	mustStatus(t, request(e.router, http.MethodDelete, e.path("/"+id), "admin", ""), http.StatusNotFound, "delete")
}

func TestAgentAPI_MemberForbidden(t *testing.T) {
	e := newAgentEnv(t)
	a := e.create(t, "admin", "reviewer")
	body := `{"name":"other","displayName":"R"}`
	mustStatus(t, request(e.router, http.MethodPost, e.path(""), "member", body), http.StatusForbidden, "member create")
	mustStatus(t, request(e.router, http.MethodPatch, e.path("/"+a.ID), "member", `{"displayName":"x"}`), http.StatusForbidden, "member update")
	mustStatus(t, request(e.router, http.MethodDelete, e.path("/"+a.ID), "member", ""), http.StatusForbidden, "member delete")
	mustStatus(t, request(e.router, http.MethodGet, e.path(""), "outside", ""), http.StatusNotFound, "outside list")
	mustStatus(t, request(e.router, http.MethodPost, e.path(""), "outside", body), http.StatusNotFound, "outside create")
}

func TestAgentAPI_DuplicateName(t *testing.T) {
	e := newAgentEnv(t)
	e.create(t, "admin", "reviewer")
	w := request(e.router, http.MethodPost, e.path(""), "admin", `{"name":"reviewer","displayName":"R"}`)
	mustStatus(t, w, http.StatusConflict, "duplicate")
	if c := errorCode(t, w); c != "conflict" {
		t.Errorf("code = %q", c)
	}
}

// エージェントが無効なら、一覧は enabled: false で空、作成・変更・削除は 404。
func TestAgentAPI_Disabled(t *testing.T) {
	e := newAgentEnv(t)
	if got := e.list(t, e.disabled, "admin"); got.Enabled || got.CanManage || got.Agents == nil || len(got.Agents) != 0 {
		t.Errorf("disabled = %+v", got)
	}
	mustStatus(t, request(e.disabled, http.MethodPost, e.path(""), "admin", `{"name":"ok","displayName":"R"}`), http.StatusNotFound, "create")
	id := uuid.NewString()
	mustStatus(t, request(e.disabled, http.MethodPatch, e.path("/"+id), "admin", `{"displayName":"x"}`), http.StatusNotFound, "update")
	mustStatus(t, request(e.disabled, http.MethodDelete, e.path("/"+id), "admin", ""), http.StatusNotFound, "delete")
}

// 既存のメンバーの API は人だけを扱う。エージェントの ID を渡しても 404 で、エージェントは残る。
func TestMemberAPI_AgentIDNotFound(t *testing.T) {
	e := newAgentEnv(t)
	a := e.create(t, "admin", "reviewer")
	member := "/api/workspaces/" + uuid.UUID(e.ws).String() + "/members/" + a.ID
	mustStatus(t, request(e.router, http.MethodPatch, member, "admin", `{"role":"admin"}`), http.StatusNotFound, "patch")
	mustStatus(t, request(e.router, http.MethodDelete, member, "admin", ""), http.StatusNotFound, "delete")
	if got := e.list(t, e.router, "admin"); len(got.Agents) != 1 {
		t.Errorf("agents = %+v", got.Agents)
	}
}
