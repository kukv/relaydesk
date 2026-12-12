package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

const githubWebURL = "https://github.example"

// githubEnv は実 DB と実 Service で組んだ、GitHub 連携が有効なルータと無効なルータを持つ。ワークスペース A の
// 管理者 admin とメンバー member、ワークスペース B の管理者 adminB、どこにも属さない outside がいる。GitHub の API は偽物で、
// 利用者がアクセスできるインストールは 7(acct-b)と 8(acct-a)。
type githubEnv struct {
	router, disabled http.Handler
	repo             *db.GitHubRepository
	wsA, wsB         workspace.ID
}

func newGitHubEnv(t *testing.T) githubEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	tx := db.Tx{DB: gdb}
	users := appuser.NewService(userRepo, tx, nil)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx, nil, nil, time.Now, &apptest.Recorder{})
	admin, member, adminB := dbUser(t, userRepo, "admin", true), dbUser(t, userRepo, "member", false), dbUser(t, userRepo, "adminB", true)
	dbUser(t, userRepo, "outside", false)
	n, _ := workspace.NewName("A")
	wsA, err := workspaces.Create(ctx, admin.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if wsA, err = wsA.AddMember(workspace.Member{Principal: member.ID.Principal(), DisplayName: member.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	n, _ = workspace.NewName("B")
	wsB, err := workspaces.Create(ctx, adminB.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}

	repo := db.NewGitHubRepository(gdb)
	in7 := github.Installation{ID: 7, Account: "acct-b", AccountType: github.AccountOrganization}
	in8 := github.Installation{ID: 8, Account: "acct-a", AccountType: github.AccountUser}
	api := &githubtest.API{
		Code: "good", User: []github.Installation{in7, in8},
		Installs: map[github.InstallationID]github.Installation{7: in7, 8: in8},
		Repos:    map[github.InstallationID][]github.Repository{8: {{ID: 80, Installation: 8, FullName: "acct-a/x", URL: githubWebURL + "/acct-a/x"}}},
	}
	router := func(cfg appgithub.Settings, api appgithub.API) http.Handler {
		svc := appgithub.NewService(appgithub.Deps{
			Repo: repo, API: api, Scopes: workspaces, Tx: tx, Events: &apptest.Recorder{}, Config: cfg, Now: time.Now,
		})
		return NewRouter(RouterDeps{
			API:  NewHandler(HandlerDeps{Users: users, Workspaces: workspaces, GitHub: svc}),
			Auth: Authenticate(tokenVerifier{}, users),
			SPA:  testSPA,
		})
	}
	return githubEnv{
		router:   router(appgithub.Settings{Enabled: true, WebURL: githubWebURL, Slug: "relay", ClientID: "cid"}, api),
		disabled: router(appgithub.Settings{}, nil),
		repo:     repo, wsA: wsA.ID, wsB: wsB.ID,
	}
}

func githubPath(ws workspace.ID) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/github"
}

func decodeJSON[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

type apiGitHubIntegration struct {
	Enabled       bool `json:"enabled"`
	CanManage     bool `json:"canManage"`
	Installations []struct {
		ID              int64  `json:"id"`
		Account         string `json:"account"`
		AccountType     string `json:"accountType"`
		RepositoryCount int    `json:"repositoryCount"`
	} `json:"installations"`
}

func (e githubEnv) integration(t *testing.T, r http.Handler, token string) apiGitHubIntegration {
	t.Helper()
	w := request(r, http.MethodGet, githubPath(e.wsA), token, "")
	mustStatus(t, w, http.StatusOK, "integration as "+token)
	return decodeJSON[apiGitHubIntegration](t, w)
}

func TestGitHubAPI_Integration(t *testing.T) {
	e := newGitHubEnv(t)
	in := github.Installation{ID: 8, WorkspaceID: e.wsA, Account: "acct-a", AccountType: github.AccountUser}
	if err := e.repo.BindInstallation(context.Background(), in, []github.Repository{{ID: 80, FullName: "acct-a/x"}}); err != nil {
		t.Fatal(err)
	}
	got := e.integration(t, e.router, "member")
	if !got.Enabled || got.CanManage || len(got.Installations) != 1 {
		t.Fatalf("member = %+v", got)
	}
	if i := got.Installations[0]; i.ID != 8 || i.Account != "acct-a" || i.AccountType != "User" || i.RepositoryCount != 1 {
		t.Errorf("installation = %+v", i)
	}
	if got := e.integration(t, e.router, "admin"); !got.CanManage {
		t.Errorf("admin = %+v", got)
	}
	if got := e.integration(t, e.disabled, "admin"); got.Enabled || got.CanManage || got.Installations == nil || len(got.Installations) != 0 {
		t.Errorf("disabled = %+v", got)
	}
	for _, r := range []http.Handler{e.router, e.disabled} {
		w := request(r, http.MethodGet, githubPath(e.wsA), "outside", "")
		mustStatus(t, w, http.StatusNotFound, "non-member")
	}
}

func TestGitHubAPI_StartInstall(t *testing.T) {
	e := newGitHubEnv(t)
	for _, kind := range []string{"install", "connect"} {
		path := githubPath(e.wsA) + "/" + kind
		mustStatus(t, request(e.router, http.MethodPost, path, "member", ""), http.StatusForbidden, kind+" as member")
		mustStatus(t, request(e.router, http.MethodPost, path, "outside", ""), http.StatusNotFound, kind+" as non-member")
		mustStatus(t, request(e.disabled, http.MethodPost, path, "admin", ""), http.StatusNotFound, kind+" disabled")
	}
	w := request(e.router, http.MethodPost, githubPath(e.wsA)+"/install", "admin", "")
	mustStatus(t, w, http.StatusOK, "install")
	if got := decodeJSON[struct{ URL string }](t, w).URL; got != githubWebURL+"/apps/relay/installations/new" {
		t.Errorf("install url = %q", got)
	}
	w = request(e.router, http.MethodPost, githubPath(e.wsA)+"/connect", "admin", "")
	mustStatus(t, w, http.StatusOK, "connect")
	if got := decodeJSON[struct{ URL string }](t, w).URL; !strings.HasPrefix(got, githubWebURL+"/login/oauth/authorize?client_id=") {
		t.Errorf("connect url = %q", got)
	}
}

type apiOAuthResult struct {
	WorkspaceID string `json:"workspaceId"`
	Candidates  []struct {
		ID             int64 `json:"id"`
		BoundHere      bool  `json:"boundHere"`
		BoundElsewhere bool  `json:"boundElsewhere"`
	} `json:"candidates"`
}

// 別のワークスペースに結ばれたインストールは 409 で、その試行は intent を消さない(同じ intent で別の候補を結べる)。
// intent の無い利用者は 400、候補に無い ID は 403、連携が無効なら 404。
func TestGitHubAPI_CompleteInstall_Conflict(t *testing.T) {
	e := newGitHubEnv(t)
	ctx := context.Background()
	if err := e.repo.BindInstallation(ctx, github.Installation{ID: 7, WorkspaceID: e.wsB, Account: "acct-b", AccountType: github.AccountOrganization}, nil); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, request(e.router, http.MethodPost, "/api/github/oauth", "admin", `{"code":"good"}`), http.StatusBadRequest, "oauth without intent")
	mustStatus(t, request(e.router, http.MethodPost, githubPath(e.wsA)+"/install", "admin", ""), http.StatusOK, "install")

	w := request(e.router, http.MethodPost, "/api/github/oauth", "admin", `{"code":"good"}`)
	mustStatus(t, w, http.StatusOK, "oauth")
	res := decodeJSON[apiOAuthResult](t, w)
	if res.WorkspaceID != uuid.UUID(e.wsA).String() || len(res.Candidates) != 2 {
		t.Fatalf("oauth = %+v", res)
	}
	if c := res.Candidates[0]; c.ID != 7 || c.BoundHere || !c.BoundElsewhere {
		t.Errorf("candidate 7 = %+v", c)
	}
	if c := res.Candidates[1]; c.ID != 8 || c.BoundHere || c.BoundElsewhere {
		t.Errorf("candidate 8 = %+v", c)
	}

	mustStatus(t, request(e.router, http.MethodPost, "/api/github/installations", "member", `{"installationId":8}`), http.StatusBadRequest, "no intent")
	mustStatus(t, request(e.router, http.MethodPost, "/api/github/installations", "admin", `{"installationId":99}`), http.StatusForbidden, "not a candidate")
	mustStatus(t, request(e.disabled, http.MethodPost, "/api/github/installations", "admin", `{"installationId":8}`), http.StatusNotFound, "disabled")
	w = request(e.router, http.MethodPost, "/api/github/installations", "admin", `{"installationId":7}`)
	if w.Code != http.StatusConflict || errorCode(t, w) != "conflict" {
		t.Fatalf("bound elsewhere: got %d %s, want 409", w.Code, w.Body.String())
	}
	if ws, err := e.repo.InstallationWorkspaces(ctx, []github.InstallationID{7}); err != nil || ws[7] != e.wsB {
		t.Errorf("installation 7 moved: %v, %v", ws, err)
	}

	w = request(e.router, http.MethodPost, "/api/github/installations", "admin", `{"installationId":8}`)
	mustStatus(t, w, http.StatusOK, "bind 8")
	if got := decodeJSON[struct{ WorkspaceID string }](t, w).WorkspaceID; got != uuid.UUID(e.wsA).String() {
		t.Errorf("workspaceId = %q", got)
	}
	if got := e.integration(t, e.router, "admin"); len(got.Installations) != 1 || got.Installations[0].ID != 8 || got.Installations[0].RepositoryCount != 1 {
		t.Errorf("integration = %+v", got)
	}
	mustStatus(t, request(e.router, http.MethodPost, "/api/github/installations", "admin", `{"installationId":8}`), http.StatusBadRequest, "intent reused")
}

// 不正・期限切れの code は 400 で、intent は残る(正しい code でやり直せる)。
func TestGitHubAPI_OAuthBadCode(t *testing.T) {
	e := newGitHubEnv(t)
	mustStatus(t, request(e.router, http.MethodPost, githubPath(e.wsA)+"/install", "admin", ""), http.StatusOK, "install")
	w := request(e.router, http.MethodPost, "/api/github/oauth", "admin", `{"code":"bad"}`)
	if w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
		t.Fatalf("bad code: got %d %s, want 400 validation", w.Code, w.Body.String())
	}
	w = request(e.router, http.MethodPost, "/api/github/oauth", "admin", `{"code":"good"}`)
	mustStatus(t, w, http.StatusOK, "retry with a good code")
	if res := decodeJSON[apiOAuthResult](t, w); len(res.Candidates) != 2 {
		t.Errorf("oauth = %+v", res)
	}
}
