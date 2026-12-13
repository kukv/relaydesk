package httpapi

import (
	"bytes"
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
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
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
	box, err := secretbox.New(bytes.Repeat([]byte{5}, 32))
	if err != nil {
		t.Fatal(err)
	}
	hooks := []appworkspace.MemberRemovedHook{appproject.NewMemberRemovalHook(db.NewProjectRepository(gdb))}
	service := func(sealer appagent.Sealer) *appagent.Service {
		return appagent.NewService(appagent.Deps{
			Agents: db.NewAgentRepository(gdb), Workspaces: wsRepo, Scoper: workspaces, Sealer: sealer, Tx: tx, Hooks: hooks,
		})
	}
	router := func(svc *appagent.Service) http.Handler {
		return NewRouter(RouterDeps{
			API:  NewHandler(HandlerDeps{Users: users, Workspaces: workspaces, Agents: svc}),
			Auth: Authenticate(tokenVerifier{}, users),
			SPA:  testSPA,
		})
	}
	// 無効なら型なしの nil を渡す(型つきの nil を interface に入れない)。
	return agentEnv{router: router(service(box)), disabled: router(service(nil)), ws: ws.ID}
}

func (e agentEnv) path(suffix string) string {
	return "/api/workspaces/" + uuid.UUID(e.ws).String() + "/agents" + suffix
}

type apiAgent struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DisplayName   string `json:"displayName"`
	Model         string `json:"model"`
	Instructions  string `json:"instructions"`
	KeyConfigured bool   `json:"keyConfigured"`
}

type apiAgentList struct {
	Enabled   bool       `json:"enabled"`
	CanManage bool       `json:"canManage"`
	Agents    []apiAgent `json:"agents"`
}

const secretKey = "sk-ant-secret-value-123"

func (e agentEnv) create(t *testing.T, token, name string) apiAgent {
	t.Helper()
	body := `{"name":"` + name + `","displayName":"Reviewer","instructions":"レビューする","apiKey":"` + secretKey + `"}`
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

func TestAgentAPI_CreateListUpdateDelete(t *testing.T) {
	e := newAgentEnv(t)
	w := request(e.router, http.MethodPost, e.path(""), "admin", `{"name":"reviewer","displayName":"Reviewer","apiKey":"`+secretKey+`"}`)
	mustStatus(t, w, http.StatusCreated, "create")
	if strings.Contains(strings.ToLower(w.Body.String()), "apikey") {
		t.Errorf("response has an apiKey: %s", w.Body.String())
	}
	a := decodeJSON[apiAgent](t, w)
	if !a.KeyConfigured || a.Name != "reviewer" || a.Model != "claude-opus-5-5" {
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
	if u := decodeJSON[apiAgent](t, w); u.DisplayName != "New Name" || u.Model != "claude-haiku-5-5" || !u.KeyConfigured || u.Instructions != "" {
		t.Errorf("updated = %+v", u)
	}

	mustStatus(t, request(e.router, http.MethodDelete, e.path("/"+a.ID), "admin", ""), http.StatusNoContent, "delete")
	if got := e.list(t, e.router, "admin"); got.Agents == nil || len(got.Agents) != 0 {
		t.Errorf("after delete = %+v", got)
	}
}

// 作成・一覧・更新のどの本文にも、送ったキーの文字列が出ない。
func TestAgentAPI_ResponseNeverContainsKey(t *testing.T) {
	e := newAgentEnv(t)
	w := request(e.router, http.MethodPost, e.path(""), "admin", `{"name":"reviewer","displayName":"R","apiKey":"`+secretKey+`"}`)
	mustStatus(t, w, http.StatusCreated, "create")
	bodies := []string{w.Body.String()}
	id := decodeJSON[apiAgent](t, w).ID
	bodies = append(bodies, request(e.router, http.MethodGet, e.path(""), "admin", "").Body.String())
	const newKey = "sk-ant-another-value-456"
	w = request(e.router, http.MethodPatch, e.path("/"+id), "admin", `{"apiKey":"`+newKey+`"}`)
	mustStatus(t, w, http.StatusOK, "update key")
	bodies = append(bodies, w.Body.String(), request(e.router, http.MethodGet, e.path(""), "admin", "").Body.String())
	for _, b := range bodies {
		if strings.Contains(b, secretKey) || strings.Contains(b, newKey) {
			t.Errorf("body leaks the key: %s", b)
		}
	}
}

func TestAgentAPI_Validation(t *testing.T) {
	e := newAgentEnv(t)
	for name, body := range map[string]string{
		"bad name":  `{"name":"Bad Name","displayName":"R","apiKey":"k"}`,
		"bad model": `{"name":"ok","displayName":"R","model":"gpt-5","apiKey":"k"}`,
		"bad key":   `{"name":"ok","displayName":"R","apiKey":"a b"}`,
	} {
		w := request(e.router, http.MethodPost, e.path(""), "admin", body)
		mustStatus(t, w, http.StatusBadRequest, name)
		if c := errorCode(t, w); c != "validation" {
			t.Errorf("%s: code = %q", name, c)
		}
	}
}

// 変更でも、モデルとキーを検証する。キーが不正でも応答の本文に送ったキーは出ない。
func TestAgentAPI_UpdateValidation(t *testing.T) {
	e := newAgentEnv(t)
	a := e.create(t, "admin", "reviewer")
	w := request(e.router, http.MethodPatch, e.path("/"+a.ID), "admin", `{"model":"gpt-5"}`)
	mustStatus(t, w, http.StatusBadRequest, "bad model")
	if c := errorCode(t, w); c != "validation" {
		t.Errorf("bad model: code = %q", c)
	}
	const badKey = "sk-ant-bad value-789"
	w = request(e.router, http.MethodPatch, e.path("/"+a.ID), "admin", `{"apiKey":"`+badKey+`"}`)
	mustStatus(t, w, http.StatusBadRequest, "bad key")
	if c := errorCode(t, w); c != "validation" {
		t.Errorf("bad key: code = %q", c)
	}
	if strings.Contains(w.Body.String(), badKey) || strings.Contains(w.Body.String(), "value-789") {
		t.Errorf("body leaks the key: %s", w.Body.String())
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
	body := `{"name":"other","displayName":"R","apiKey":"k"}`
	mustStatus(t, request(e.router, http.MethodPost, e.path(""), "member", body), http.StatusForbidden, "member create")
	mustStatus(t, request(e.router, http.MethodPatch, e.path("/"+a.ID), "member", `{"displayName":"x"}`), http.StatusForbidden, "member update")
	mustStatus(t, request(e.router, http.MethodDelete, e.path("/"+a.ID), "member", ""), http.StatusForbidden, "member delete")
	mustStatus(t, request(e.router, http.MethodGet, e.path(""), "outside", ""), http.StatusNotFound, "outside list")
	mustStatus(t, request(e.router, http.MethodPost, e.path(""), "outside", body), http.StatusNotFound, "outside create")
}

func TestAgentAPI_DuplicateName(t *testing.T) {
	e := newAgentEnv(t)
	e.create(t, "admin", "reviewer")
	w := request(e.router, http.MethodPost, e.path(""), "admin", `{"name":"reviewer","displayName":"R","apiKey":"k"}`)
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
	mustStatus(t, request(e.disabled, http.MethodPost, e.path(""), "admin", `{"name":"ok","displayName":"R","apiKey":"k"}`), http.StatusNotFound, "create")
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
