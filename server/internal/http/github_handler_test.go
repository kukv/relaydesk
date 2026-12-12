package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

const githubWebURL = "https://github.example"

// githubEnv は実 DB と実 Service で組んだ、GitHub 連携が有効なルータと無効なルータを持つ。ワークスペース A の
// 管理者 admin とメンバー member、ワークスペース B の管理者 adminB、どこにも属さない outside がいる。GitHub の API は偽物で、
// 利用者がアクセスできるインストールは 7(acct-b)と 8(acct-a)。
type githubEnv struct {
	router, disabled http.Handler
	// apps は App ごとの連携も有効なルータ。GitHub の Manifest の変換は偽物で、code "good" にだけ App を返す。
	apps          http.Handler
	repo          *db.GitHubRepository
	workspaces    *appworkspace.Service
	admin, member user.User
	wsA, wsB      workspace.ID
	// pub は member が参加者の公開プロジェクト、priv は member が見られない非公開プロジェクト(どちらもワークスペース A)。
	pub, priv project.Project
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

	projects := appproject.NewService(db.NewProjectRepository(gdb), workspaces, wsRepo, db.NewTeamRepository(gdb), tx, &apptest.Recorder{})
	newProject := func(key string, vis project.Visibility) project.Project {
		k, _ := project.NewKey(key)
		pn, _ := project.NewName(key)
		v, err := projects.Create(ctx, admin.ID, wsA.ID, k, pn, project.Description{}, calendar.Period{}, vis)
		if err != nil {
			t.Fatal(err)
		}
		return v.Project
	}
	pub, priv := newProject("PUB", project.VisibilityPublic), newProject("PRIV", project.VisibilityPrivate)
	if _, err := projects.AddParticipant(ctx, admin.ID, wsA.ID, pub.ID, project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(member.ID)}); err != nil {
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
	box, err := secretbox.New(bytes.Repeat([]byte{5}, 32))
	if err != nil {
		t.Fatal(err)
	}
	fakeApps := &githubtest.Apps{
		Code: "good",
		App: github.App{
			AppID: 42, Slug: "your-app", Name: "your-app", HTMLURL: githubWebURL + "/apps/your-app", ClientID: "Iv1.x",
			Owner: github.Account{ID: 9, Login: "your-org", Type: github.AccountOrganization},
		},
		Secrets: appgithub.AppSecrets{ClientSecret: "client-secret", PrivateKey: "-----BEGIN RSA PRIVATE KEY-----\nx\n-----END RSA PRIVATE KEY-----\n", WebhookSecret: "hook-secret"},
		API:     api,
	}
	router := func(cfg appgithub.Settings, api appgithub.API, withApps bool) http.Handler {
		d := appgithub.Deps{
			Repo: repo, API: api, Scopes: workspaces, Projects: projects, Tx: tx, Events: &apptest.Recorder{}, Config: cfg, Now: time.Now,
		}
		if withApps {
			d.Apps, d.Sealer = fakeApps, box
		}
		svc := appgithub.NewService(d)
		return NewRouter(RouterDeps{
			API:  NewHandler(HandlerDeps{Users: users, Workspaces: workspaces, GitHub: svc}),
			Auth: Authenticate(tokenVerifier{}, users),
			SPA:  testSPA,
		})
	}
	return githubEnv{
		router:   router(appgithub.Settings{Enabled: true, WebURL: githubWebURL, Slug: "relay", ClientID: "cid"}, api, false),
		disabled: router(appgithub.Settings{}, nil, false),
		apps: router(appgithub.Settings{
			Enabled: true, WebURL: githubWebURL, Slug: "relay", ClientID: "cid", PublicURL: "https://relaydesk.example",
		}, api, true),
		repo: repo, workspaces: workspaces, admin: admin, member: member, wsA: wsA.ID, wsB: wsB.ID, pub: pub, priv: priv,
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

type apiProjectRepositories struct {
	CanEdit      bool `json:"canEdit"`
	Repositories []struct {
		Repository struct {
			ID       int64  `json:"id"`
			FullName string `json:"fullName"`
		} `json:"repository"`
		IsDefault bool `json:"isDefault"`
	} `json:"repositories"`
}

func (e githubEnv) repositoriesPath(p project.Project) string {
	return projectPath(e.wsA, p.ID) + "/repositories"
}

// bindRepos はワークスペース A にインストール 8(リポジトリ 80・81)を、ワークスペース B にインストール 9(リポジトリ 90)を結ぶ。
func (e githubEnv) bindRepos(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	in := github.Installation{ID: 8, WorkspaceID: e.wsA, Account: "acct-a", AccountType: github.AccountUser}
	if err := e.repo.BindInstallation(ctx, in, []github.Repository{{ID: 81, FullName: "acct-a/y", Private: true}, {ID: 80, FullName: "acct-a/x"}}); err != nil {
		t.Fatal(err)
	}
	in = github.Installation{ID: 9, WorkspaceID: e.wsB, Account: "acct-b", AccountType: github.AccountUser}
	if err := e.repo.BindInstallation(ctx, in, []github.Repository{{ID: 90, FullName: "acct-b/z"}}); err != nil {
		t.Fatal(err)
	}
}

func TestProjectRepositoriesAPI_Set(t *testing.T) {
	e := newGitHubEnv(t)
	e.bindRepos(t)
	w := request(e.router, http.MethodGet, githubPath(e.wsA)+"/repositories", "member", "")
	mustStatus(t, w, http.StatusOK, "workspace repositories")
	if rs := decodeJSON[[]struct {
		ID       int64  `json:"id"`
		FullName string `json:"fullName"`
		Private  bool   `json:"private"`
	}](t, w); len(rs) != 2 || rs[0].ID != 80 || rs[1].ID != 81 || !rs[1].Private {
		t.Errorf("workspace repositories = %+v", rs)
	}
	mustStatus(t, request(e.router, http.MethodGet, githubPath(e.wsA)+"/repositories", "outside", ""), http.StatusNotFound, "non-member")
	mustStatus(t, request(e.disabled, http.MethodGet, githubPath(e.wsA)+"/repositories", "admin", ""), http.StatusNotFound, "disabled")

	path := e.repositoriesPath(e.pub)
	w = request(e.router, http.MethodGet, path, "member", "")
	mustStatus(t, w, http.StatusOK, "initial")
	if got := decodeJSON[apiProjectRepositories](t, w); got.CanEdit || got.Repositories == nil || len(got.Repositories) != 0 {
		t.Errorf("initial = %+v", got)
	}
	w = request(e.router, http.MethodPut, path, "admin", `{"repositories":[{"id":80,"isDefault":false},{"id":81,"isDefault":true}]}`)
	mustStatus(t, w, http.StatusOK, "set")
	if got := decodeJSON[apiProjectRepositories](t, w); !got.CanEdit || len(got.Repositories) != 2 || got.Repositories[0].Repository.ID != 80 || !got.Repositories[1].IsDefault {
		t.Errorf("set = %+v", got)
	}
	for token, canEdit := range map[string]bool{"admin": true, "member": false} {
		w = request(e.router, http.MethodGet, path, token, "")
		mustStatus(t, w, http.StatusOK, "read as "+token)
		if got := decodeJSON[apiProjectRepositories](t, w); got.CanEdit != canEdit || len(got.Repositories) != 2 {
			t.Errorf("%s read = %+v", token, got)
		}
	}
	for name, body := range map[string]string{
		"no default": `{"repositories":[{"id":80,"isDefault":false}]}`,
		"duplicate":  `{"repositories":[{"id":80,"isDefault":true},{"id":80,"isDefault":false}]}`,
	} {
		mustStatus(t, request(e.router, http.MethodPut, path, "admin", body), http.StatusBadRequest, name)
	}
	mustStatus(t, request(e.disabled, http.MethodPut, path, "admin", `{"repositories":[]}`), http.StatusNotFound, "disabled")
	mustStatus(t, request(e.router, http.MethodPut, path, "admin", `{"repositories":[]}`), http.StatusOK, "clear")
	if got := decodeJSON[apiProjectRepositories](t, request(e.router, http.MethodGet, path, "admin", "")); len(got.Repositories) != 0 {
		t.Errorf("after clear = %+v", got)
	}
}

func TestProjectRepositoriesAPI_ParticipantForbidden(t *testing.T) {
	e := newGitHubEnv(t)
	e.bindRepos(t)
	mustStatus(t, request(e.router, http.MethodPut, e.repositoriesPath(e.pub), "member", `{"repositories":[{"id":80,"isDefault":true}]}`), http.StatusForbidden, "participant")
	if got := decodeJSON[apiProjectRepositories](t, request(e.router, http.MethodGet, e.repositoriesPath(e.pub), "admin", "")); len(got.Repositories) != 0 {
		t.Errorf("forbidden write changed repositories: %+v", got)
	}
}

func TestProjectRepositoriesAPI_OtherWorkspaceRepo(t *testing.T) {
	e := newGitHubEnv(t)
	e.bindRepos(t)
	path := e.repositoriesPath(e.pub)
	mustStatus(t, request(e.router, http.MethodPut, path, "admin", `{"repositories":[{"id":80,"isDefault":true},{"id":90,"isDefault":false}]}`), http.StatusBadRequest, "repo of workspace B")
	mustStatus(t, request(e.router, http.MethodPut, path, "admin", `{"repositories":[{"id":12345,"isDefault":true}]}`), http.StatusBadRequest, "unknown repo")
	if got := decodeJSON[apiProjectRepositories](t, request(e.router, http.MethodGet, path, "admin", "")); len(got.Repositories) != 0 {
		t.Errorf("rejected write changed repositories: %+v", got)
	}
}

func TestProjectRepositoriesAPI_PrivateProjectHidden(t *testing.T) {
	e := newGitHubEnv(t)
	e.bindRepos(t)
	path := e.repositoriesPath(e.priv)
	mustStatus(t, request(e.router, http.MethodPut, path, "admin", `{"repositories":[{"id":80,"isDefault":true}]}`), http.StatusOK, "admin sets")
	mustStatus(t, request(e.router, http.MethodGet, path, "member", ""), http.StatusNotFound, "get as non-participant")
	mustStatus(t, request(e.router, http.MethodPut, path, "member", `{"repositories":[]}`), http.StatusNotFound, "put as non-participant")
	mustStatus(t, request(e.router, http.MethodGet, path, "outside", ""), http.StatusNotFound, "get as non-member")
}

// ---- タスクのプルリクエスト

// prObs はリポジトリ 80(acct-a/x)の番号 n のプルリクエストの観測。
func prObs(n int, title string, state github.PRState, draft bool) github.PullRequestObservation {
	return github.PullRequestObservation{
		Repository: 80, Number: n, Title: title, HeadRef: "fix", HeadSHA: fmt.Sprintf("sha%d", n),
		URL: fmt.Sprintf("%s/acct-a/x/pull/%d", githubWebURL, n), State: state, Draft: draft,
		UpdatedAt: time.Now().UTC().Truncate(time.Second),
	}
}

// bindGitHub はワークスペース A にインストール 8(リポジトリ 80 = acct-a/x)を結び、リポジトリ 80 を公開プロジェクト pub に
// 紐づける。GitHub の API は PR 5(open)・6(draft)・7(merged)を返す。
func (e taskEnv) bindGitHub(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	in := github.Installation{ID: 8, WorkspaceID: e.wsA, Account: "acct-a", AccountType: github.AccountUser}
	repo := github.Repository{ID: 80, Installation: 8, WorkspaceID: e.wsA, FullName: "acct-a/x", URL: githubWebURL + "/acct-a/x"}
	if err := e.gh.BindInstallation(ctx, in, []github.Repository{repo}); err != nil {
		t.Fatal(err)
	}
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(e.wsA), e.adminB.ID.Principal(), access.RoleAdmin), uuid.UUID(e.pub.ID), access.ProjectRoleOwner)
	if err := e.gh.SetProjectRepositories(ctx, ps, []appgithub.ProjectRepository{{Repository: repo, Default: true}}); err != nil {
		t.Fatal(err)
	}
	e.githubAPI.Pulls = map[int]github.PullRequestObservation{
		5: prObs(5, "直す", github.PRStateOpen, false),
		6: prObs(6, "下書き", github.PRStateOpen, true),
		7: prObs(7, "済み", github.PRStateMerged, false),
	}
}

func taskPRPath(ws workspace.ID, id task.ID) string {
	return taskPath(ws, id) + "/pull-requests"
}

func prURLBody(n int) string {
	return fmt.Sprintf(`{"url":"%s/acct-a/x/pull/%d"}`, githubWebURL, n)
}

// ingestEdited は、リポジトリ 80 の PR n のタイトルが title に編集された配信を取り込む。
func (e taskEnv) ingestEdited(t *testing.T, n int, title string, at time.Time) {
	t.Helper()
	ctx := context.Background()
	payload := fmt.Sprintf(`{"action":"edited","pull_request":{"number":%d,"title":%q,"body":null,"state":"open","draft":false,`+
		`"merged_at":null,"updated_at":%q,"html_url":"%s/acct-a/x/pull/%d","head":{"ref":"fix","sha":"s%d"}},"repository":{"id":80}}`,
		n, title, at.UTC().Format(time.RFC3339), githubWebURL, n, n)
	id := uuid.NewString()
	if _, err := e.gh.InsertDelivery(ctx, appgithub.Delivery{ID: id, Event: "pull_request", Payload: []byte(payload), ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if n, err := e.ingestor.Drain(ctx); err != nil || n != 1 {
		t.Fatalf("drain = %d, %v", n, err)
	}
}

type apiPullRequest struct {
	ID         string `json:"id"`
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	State      string `json:"state"`
	Review     string `json:"review"`
	CI         string `json:"ci"`
	UpdatedAt  string `json:"updatedAt"`
}

func (e taskEnv) taskPRs(t *testing.T, id task.ID, token string) []apiPullRequest {
	t.Helper()
	w := request(e.router, http.MethodGet, taskPRPath(e.wsA, id), token, "")
	mustStatus(t, w, http.StatusOK, "task pull requests as "+token)
	return decodeJSON[[]apiPullRequest](t, w)
}

// 非公開プロジェクトの参加者でないメンバーには、タスクの PR の一覧・紐づけ・外しも、タスクそのものも、存在しない
// タスクと同じ 404 になる。
func TestTaskPullRequestsAPI_PrivateProjectHidden(t *testing.T) {
	e := newTaskEnv(t)
	e.bindGitHub(t)
	w := request(e.router, http.MethodPost, taskPRPath(e.wsA, e.privTask.ID), "owner", prURLBody(5))
	mustStatus(t, w, http.StatusCreated, "owner links")
	pr := decodeJSON[apiPullRequest](t, w)
	if got := e.taskPRs(t, e.privTask.ID, "owner"); len(got) != 1 || got[0].ID != pr.ID {
		t.Fatalf("owner reads = %+v", got)
	}
	hidden, unknown := e.privTask.ID, task.NewID()
	for _, r := range []struct{ method, suffix, body string }{
		{http.MethodGet, "/pull-requests", ""},
		{http.MethodPost, "/pull-requests", prURLBody(6)},
		{http.MethodDelete, "/pull-requests/" + pr.ID, ""},
		{http.MethodGet, "", ""},
	} {
		w := request(e.router, r.method, taskPath(e.wsA, hidden)+r.suffix, "memberNP", r.body)
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s, want 404", r.method, r.suffix, w.Code, w.Body.String())
		}
		if wu := request(e.router, r.method, taskPath(e.wsA, unknown)+r.suffix, "memberNP", r.body); wu.Code != w.Code || wu.Body.String() != w.Body.String() {
			t.Errorf("%s %s: hidden %d %s vs unknown %d %s", r.method, r.suffix, w.Code, w.Body.String(), wu.Code, wu.Body.String())
		}
	}
	if got := e.taskPRs(t, e.privTask.ID, "owner"); len(got) != 1 {
		t.Errorf("after hidden requests = %+v", got)
	}
}

// 連携が無効なら、タスクの PR の一覧・紐づけ・外しは 404。
func TestTaskPullRequestsAPI_Disabled(t *testing.T) {
	e := newGitHubEnv(t)
	base := "/api/workspaces/" + uuid.UUID(e.wsA).String() + "/tasks/" + task.NewID().String() + "/pull-requests"
	mustStatus(t, request(e.disabled, http.MethodGet, base, "admin", ""), http.StatusNotFound, "list")
	mustStatus(t, request(e.disabled, http.MethodPost, base, "admin", `{"url":"https://github.example/acct-a/x/pull/1"}`), http.StatusNotFound, "link")
	mustStatus(t, request(e.disabled, http.MethodDelete, base+"/"+uuid.NewString(), "admin", ""), http.StatusNotFound, "unlink")
}

// 公開と非公開のタスクに同じ PR が紐づいていても、PR の応答に他のタスクの ID・キーは無い。
func TestTaskPullRequestsAPI_NoOtherTasksInResponse(t *testing.T) {
	e := newTaskEnv(t)
	e.bindGitHub(t)
	for _, id := range []task.ID{e.pubTask.ID, e.privTask.ID} {
		mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, id), "owner", prURLBody(5)), http.StatusCreated, "link")
	}
	mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, e.pubTask.ID), "owner", prURLBody(6)), http.StatusCreated, "link draft")
	w := request(e.router, http.MethodGet, taskPRPath(e.wsA, e.pubTask.ID), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "member reads")
	for _, leak := range []string{e.privTask.ID.String(), "PRIV-1", e.pubTask.ID.String(), "PUB-1"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("response contains %q: %s", leak, w.Body.String())
		}
	}
	got := decodeJSON[[]apiPullRequest](t, w)
	if len(got) != 2 {
		t.Fatalf("pull requests = %+v", got)
	}
	if p := got[0]; p.Repository != "acct-a/x" || p.Number != 5 || p.Title != "直す" || p.URL != githubWebURL+"/acct-a/x/pull/5" ||
		p.State != "open" || p.Review != "none" || p.CI != "none" || p.UpdatedAt == "" {
		t.Errorf("pr 5 = %+v", p)
	}
	if p := got[1]; p.Number != 6 || p.State != "draft" {
		t.Errorf("pr 6 = %+v", p)
	}
}

// 手で外した後に edited の配信を取り込んでも一覧に戻らない。手で付け直すと戻る。Viewer は外せない(403)。
func TestTaskPullRequestsAPI_UnlinkThenEditedStaysUnlinked(t *testing.T) {
	e := newTaskEnv(t)
	e.bindGitHub(t)
	now := time.Now()
	e.ingestEdited(t, 9, "PUB-1 を直す", now)
	got := e.taskPRs(t, e.pubTask.ID, "owner")
	if len(got) != 1 || got[0].Number != 9 {
		t.Fatalf("auto linked = %+v", got)
	}
	path := taskPRPath(e.wsA, e.pubTask.ID) + "/" + got[0].ID
	mustStatus(t, request(e.router, http.MethodDelete, path, "viewer", ""), http.StatusForbidden, "viewer unlinks")
	mustStatus(t, request(e.router, http.MethodDelete, path, "owner", ""), http.StatusNoContent, "unlink")
	mustStatus(t, request(e.router, http.MethodDelete, path, "owner", ""), http.StatusNotFound, "unlink twice")

	e.ingestEdited(t, 9, "PUB-1 をちゃんと直す", now.Add(time.Minute))
	if got := e.taskPRs(t, e.pubTask.ID, "owner"); len(got) != 0 {
		t.Fatalf("relinked by edited = %+v", got)
	}

	body := fmt.Sprintf(`{"url":"%s/acct-a/x/pull/9"}`, githubWebURL)
	mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, e.pubTask.ID), "viewer", body), http.StatusForbidden, "viewer links")
	mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, e.pubTask.ID), "owner", body), http.StatusCreated, "relink")
	mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, e.pubTask.ID), "owner", body), http.StatusOK, "relink again")
	if got := e.taskPRs(t, e.pubTask.ID, "owner"); len(got) != 1 || got[0].Title != "PUB-1 をちゃんと直す" {
		t.Errorf("after relink = %+v", got)
	}
	if e.githubAPI.Calls != 0 {
		t.Errorf("stored PR read from the API: calls = %d", e.githubAPI.Calls)
	}
}

type apiTaskPRCounts struct {
	ID           string `json:"id"`
	PullRequests struct {
		Open, Draft, Merged, Closed int
	} `json:"pullRequests"`
}

// タスクの一覧・詳細の pullRequests は、紐づいた PR を状態ごとに数える(紐づいていなければ 0)。
func TestTaskAPI_PullRequestCounts(t *testing.T) {
	e := newTaskEnv(t)
	e.bindGitHub(t)
	for _, n := range []int{5, 6, 7} {
		mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, e.pubTask.ID), "owner", prURLBody(n)), http.StatusCreated, "link")
	}
	want := func(t *testing.T, what string, c apiTaskPRCounts, open, draft, merged int) {
		t.Helper()
		if p := c.PullRequests; p.Open != open || p.Draft != draft || p.Merged != merged || p.Closed != 0 {
			t.Errorf("%s: %+v", what, c)
		}
	}
	w := request(e.router, http.MethodGet, tasksBase(e.wsA, e.pub.ID), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "list")
	if list := decodeJSON[[]apiTaskPRCounts](t, w); len(list) != 1 {
		t.Fatalf("list = %s", w.Body.String())
	} else {
		want(t, "list", list[0], 1, 1, 1)
	}
	w = request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "detail")
	want(t, "detail", decodeJSON[apiTaskPRCounts](t, w), 1, 1, 1)
	w = request(e.router, http.MethodGet, taskPath(e.wsA, e.privTask.ID), "owner", "")
	mustStatus(t, w, http.StatusOK, "unlinked detail")
	if !strings.Contains(w.Body.String(), `"pullRequests":{"closed":0,"draft":0,"merged":0,"open":0}`) {
		t.Errorf("unlinked task = %s", w.Body.String())
	}
}

type apiActivityPR struct {
	Kind  string `json:"kind"`
	Actor struct {
		Kind string `json:"kind"`
	} `json:"actor"`
	PullRequest *struct {
		Repository string `json:"repository"`
		Number     int    `json:"number"`
		URL        string `json:"url"`
	} `json:"pullRequest"`
}

// 自動の紐づけの履歴は行為者が github で、手で外した履歴は行為者が人。どちらも PR の名前・番号・URL を持つ。
func TestActivityAPI_PullRequestLinked(t *testing.T) {
	e := newTaskEnv(t)
	e.bindGitHub(t)
	e.ingestEdited(t, 9, "PUB-1 を直す", time.Now())
	prs := e.taskPRs(t, e.pubTask.ID, "owner")
	if len(prs) != 1 {
		t.Fatalf("auto linked = %+v", prs)
	}
	mustStatus(t, request(e.router, http.MethodDelete, taskPRPath(e.wsA, e.pubTask.ID)+"/"+prs[0].ID, "owner", ""), http.StatusNoContent, "unlink")

	w := request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID)+"/activities", "memberNP", "")
	mustStatus(t, w, http.StatusOK, "activities")
	acts := decodeJSON[[]apiActivityPR](t, w)
	if len(acts) < 3 {
		t.Fatalf("activities = %s", w.Body.String())
	}
	linked, unlinked := acts[len(acts)-2], acts[len(acts)-1]
	wantPR := func(a apiActivityPR) bool {
		return a.PullRequest != nil && a.PullRequest.Repository == "acct-a/x" && a.PullRequest.Number == 9 && a.PullRequest.URL == githubWebURL+"/acct-a/x/pull/9"
	}
	if linked.Kind != "pull_request_linked" || linked.Actor.Kind != "github" || !wantPR(linked) {
		t.Errorf("linked = %+v", linked)
	}
	if unlinked.Kind != "pull_request_unlinked" || unlinked.Actor.Kind != "user" || !wantPR(unlinked) {
		t.Errorf("unlinked = %+v", unlinked)
	}
	if acts[0].PullRequest != nil {
		t.Errorf("created has pullRequest: %+v", acts[0])
	}
}

// secretWords は App の応答に出てはいけない語(秘密の項目名と値の一部)。
var secretWords = []string{"secret", "private", "pem", "BEGIN"}

func mustNoSecrets(t *testing.T, w *httptest.ResponseRecorder, what string) {
	t.Helper()
	body := strings.ToLower(w.Body.String())
	for _, word := range secretWords {
		if strings.Contains(body, strings.ToLower(word)) {
			t.Errorf("%s: response contains %q: %s", what, word, w.Body.String())
		}
	}
}

// startManifest は token の利用者で wsA の Manifest を始め、state を返す。
func (e githubEnv) startManifest(t *testing.T, token string) string {
	t.Helper()
	w := request(e.apps, http.MethodPost, githubPath(e.wsA)+"/app-manifest", token, `{"accountType":"Organization","organization":"your-org","name":"relaydesk-your-org"}`)
	mustStatus(t, w, http.StatusOK, "start manifest as "+token)
	mustNoSecrets(t, w, "start manifest")
	res := decodeJSON[struct {
		URL      string `json:"url"`
		Manifest string `json:"manifest"`
	}](t, w)
	if !strings.HasPrefix(res.URL, githubWebURL+"/organizations/your-org/settings/apps/new?state=") || !strings.Contains(res.Manifest, `"redirect_url":"https://relaydesk.example/github/app-created"`) {
		t.Fatalf("manifest = %+v", res)
	}
	return res.URL[strings.Index(res.URL, "state=")+len("state="):]
}

func convertBody(state string) string {
	return fmt.Sprintf(`{"code":"good","state":%q}`, state)
}

func TestGitHubAppManifest_HTTP(t *testing.T) {
	e := newGitHubEnv(t)
	ctx := context.Background()
	start := githubPath(e.wsA) + "/app-manifest"
	const conversions = "/api/github/app-manifests/conversions"
	valid := `{"accountType":"Organization","organization":"your-org","name":"relaydesk-your-org"}`

	mustStatus(t, request(e.apps, http.MethodPost, start, "member", valid), http.StatusForbidden, "start as member")
	mustStatus(t, request(e.apps, http.MethodPost, start, "outside", valid), http.StatusNotFound, "start as non-member")
	mustStatus(t, request(e.router, http.MethodPost, start, "admin", valid), http.StatusNotFound, "start without app integration")
	mustStatus(t, request(e.apps, http.MethodPost, start, "admin", `{"accountType":"Organization","name":"x"}`), http.StatusBadRequest, "start without organization")
	mustStatus(t, request(e.apps, http.MethodPost, start, "admin", `{"accountType":"Robot","name":"x"}`), http.StatusBadRequest, "start with unknown account type")

	// 始めた後に管理者でなくなったら 403。
	if _, err := e.workspaces.ChangeRole(ctx, e.admin.ID, e.wsA, e.member.ID.Principal(), access.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	memberState := e.startManifest(t, "member")
	if _, err := e.workspaces.ChangeRole(ctx, e.admin.ID, e.wsA, e.member.ID.Principal(), access.RoleMember); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, request(e.apps, http.MethodPost, conversions, "member", convertBody(memberState)), http.StatusForbidden, "convert after demotion")

	state, second := e.startManifest(t, "admin"), e.startManifest(t, "admin")
	mustStatus(t, request(e.apps, http.MethodPost, conversions, "adminB", convertBody(state)), http.StatusBadRequest, "convert another user's state")
	mustStatus(t, request(e.apps, http.MethodPost, conversions, "admin", `{"code":"bad","state":"`+state+`"}`), http.StatusBadRequest, "convert a rejected code")
	w := request(e.apps, http.MethodPost, conversions, "admin", convertBody(state))
	mustStatus(t, w, http.StatusOK, "convert")
	mustNoSecrets(t, w, "convert")
	if got := decodeJSON[struct {
		WorkspaceID string `json:"workspaceId"`
	}](t, w).WorkspaceID; got != uuid.UUID(e.wsA).String() {
		t.Errorf("workspaceId = %q", got)
	}
	_, sealed, err := e.repo.FindApp(ctx, e.wsA)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"BEGIN", "hook-secret", "client-secret"} {
		if bytes.Contains(sealed, []byte(word)) {
			t.Errorf("stored secrets contain %q in plain text", word)
		}
	}
	mustStatus(t, request(e.apps, http.MethodPost, conversions, "admin", convertBody(state)), http.StatusBadRequest, "convert twice")
	w = request(e.apps, http.MethodPost, conversions, "admin", convertBody(second))
	if w.Code != http.StatusConflict || errorCode(t, w) != "conflict" {
		t.Errorf("convert when registered: got %d %s, want 409", w.Code, w.Body.String())
	}
	mustStatus(t, request(e.apps, http.MethodPost, start, "admin", valid), http.StatusConflict, "start when registered")

	w = request(e.apps, http.MethodGet, githubPath(e.wsA), "member", "")
	mustStatus(t, w, http.StatusOK, "integration")
	mustNoSecrets(t, w, "integration")
	got := decodeJSON[struct {
		Enabled bool `json:"enabled"`
		App     *struct {
			Name, Slug, URL, Owner, OwnerType, InstallURL string
		} `json:"app"`
	}](t, w)
	if !got.Enabled || got.App == nil || got.App.Slug != "your-app" || got.App.Owner != "your-org" || got.App.OwnerType != "Organization" ||
		got.App.InstallURL != githubWebURL+"/apps/your-app/installations/new" || got.App.URL != githubWebURL+"/apps/your-app" {
		t.Errorf("integration = %+v", got.App)
	}
	if w := request(e.apps, http.MethodGet, githubPath(e.wsB), "adminB", ""); strings.Contains(w.Body.String(), `"app"`) {
		t.Errorf("other workspace has an app: %s", w.Body.String())
	}

	del := githubPath(e.wsA) + "/app"
	mustStatus(t, request(e.apps, http.MethodDelete, del, "member", ""), http.StatusForbidden, "delete as member")
	mustStatus(t, request(e.apps, http.MethodDelete, del, "outside", ""), http.StatusNotFound, "delete as non-member")
	mustStatus(t, request(e.apps, http.MethodDelete, githubPath(e.wsB)+"/app", "adminB", ""), http.StatusNotFound, "delete without app")
	mustStatus(t, request(e.apps, http.MethodDelete, del, "admin", ""), http.StatusNoContent, "delete")
	if w := request(e.apps, http.MethodGet, githubPath(e.wsA), "admin", ""); strings.Contains(w.Body.String(), `"app"`) {
		t.Errorf("app remains after delete: %s", w.Body.String())
	}
}
