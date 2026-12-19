package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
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
// 管理者 admin とメンバー member と閲覧者 viewer、ワークスペース B の管理者 adminB、どこにも属さない outside がいる。GitHub の
// Manifest の変換は偽物で、code "good" にだけ App(持ち主は your-org、ID 9)を返す。App の API も偽物(api)。
type githubEnv struct {
	router, disabled http.Handler
	svc              *appgithub.Service
	api              *githubtest.API
	apps             *githubtest.Apps
	box              *secretbox.Box
	repo             *db.GitHubRepository
	agents           *db.AgentRepository
	workspaces       *appworkspace.Service
	projects         *appproject.Service
	admin, member    user.User
	wsA, wsB         workspace.ID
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
	viewer := dbUser(t, userRepo, "viewer", false)
	n, _ := workspace.NewName("A")
	wsA, err := workspaces.Create(ctx, admin.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if wsA, err = wsA.AddMember(workspace.Member{Principal: member.ID.Principal(), DisplayName: member.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if wsA, err = wsA.AddMember(workspace.Member{Principal: viewer.ID.Principal(), DisplayName: viewer.Profile.DisplayName, Role: access.RoleViewer}); err != nil {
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

	agentRepo := db.NewAgentRepository(gdb)
	projects := appproject.NewService(db.NewProjectRepository(gdb), workspaces, wsRepo, db.NewTeamRepository(gdb), agentRepo, tx, &apptest.Recorder{})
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
	api := &githubtest.API{}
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
	service := func(enabled bool) *appgithub.Service {
		d := appgithub.Deps{
			Repo: repo, Scopes: workspaces, Projects: projects, Tx: tx, Events: &apptest.Recorder{}, Now: time.Now,
			Config: appgithub.Settings{WebURL: githubWebURL, PublicURL: "https://relaydesk.example"},
		}
		if enabled {
			d.Apps, d.Sealer = fakeApps, box
		}
		return appgithub.NewService(d)
	}
	workRepoRepo := db.NewWorkRepoRepository(gdb)
	autofixRepo := db.NewAutofixRepository(gdb)
	router := func(svc *appgithub.Service) http.Handler {
		return NewRouter(RouterDeps{
			API: NewHandler(HandlerDeps{
				Users: users, Workspaces: workspaces, GitHub: svc,
				WorkRepos: appproject.NewWorkRepoService(projects, workRepoRepo, svc, tx),
				Autofix:   appproject.NewAutofixService(projects, autofixRepo, workRepoRepo, workspaces, agentRepo, tx),
			}),
			Auth:          Authenticate(tokenVerifier{}, users),
			GitHubWebhook: NewGitHubWebhook(svc, repo, time.Now),
			SPA:           testSPA,
		})
	}
	svc := service(true)
	return githubEnv{
		router: router(svc), disabled: router(service(false)), svc: svc, api: api, apps: fakeApps, box: box,
		repo: repo, agents: agentRepo, workspaces: workspaces, projects: projects, admin: admin, member: member, wsA: wsA.ID, wsB: wsB.ID, pub: pub, priv: priv,
	}
}

// seedApp は ws に App(持ち主は ID 9 の your-org)を置き、返す。秘密は Service と同じ形で box で封じる。
func seedApp(t *testing.T, repo *db.GitHubRepository, box *secretbox.Box, ws workspace.ID, by user.ID) github.App {
	t.Helper()
	return seedAppOf(t, repo, box, ws, by, 9)
}

// seedAppOf は seedApp と同じだが、持ち主の ID を owner にする。
func seedAppOf(t *testing.T, repo *db.GitHubRepository, box *secretbox.Box, ws workspace.ID, by user.ID, owner int64) github.App {
	t.Helper()
	reg, err := github.NewAppRegistrationID()
	if err != nil {
		t.Fatal(err)
	}
	a := github.App{
		Registration: reg, WorkspaceID: ws, AppID: 42, Slug: "your-app", Name: "your-app", HTMLURL: githubWebURL + "/apps/your-app",
		Owner: github.Account{ID: owner, Login: "your-org", Type: github.AccountOrganization}, Purpose: github.PurposeImplementer,
	}
	aad := uuid.UUID(reg)
	sealed, err := box.Seal([]byte(`{"client_secret":"c","private_key":"k","webhook_secret":"hook-secret"}`), aad[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveApp(context.Background(), a, by, sealed); err != nil {
		t.Fatal(err)
	}
	return a
}

// install は App a のインストール id(アカウント account)を記録する。
func install(t *testing.T, repo *db.GitHubRepository, a github.App, id int64, account string) {
	t.Helper()
	ctx := context.Background()
	in := github.Installation{
		ID: github.InstallationID(id), WorkspaceID: a.WorkspaceID, Registration: a.Registration, AccountID: a.Owner.ID,
		Account: account, AccountType: github.AccountUser,
	}
	if err := repo.SaveInstallation(ctx, in); err != nil {
		t.Fatal(err)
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
		ID          int64  `json:"id"`
		Account     string `json:"account"`
		AccountType string `json:"accountType"`
	} `json:"installations"`
}

func (e githubEnv) integration(t *testing.T, r http.Handler, token string) apiGitHubIntegration {
	t.Helper()
	w := request(r, http.MethodGet, githubPath(e.wsA), token, "")
	mustStatus(t, w, http.StatusOK, "integration as "+token)
	return decodeJSON[apiGitHubIntegration](t, w)
}

// 連携の様子は、GitHub から取り直した App の持ち主のインストールだけを返す。
func TestGitHubAPI_Integration(t *testing.T) {
	e := newGitHubEnv(t)
	seedApp(t, e.repo, e.box, e.wsA, e.admin.ID)
	e.api.AppInstalls = []github.Installation{
		{ID: 8, AccountID: 9, Account: "acct-a", AccountType: github.AccountUser},
		{ID: 7, AccountID: 10, Account: "stranger", AccountType: github.AccountOrganization},
	}
	got := e.integration(t, e.router, "member")
	if !got.Enabled || got.CanManage || len(got.Installations) != 1 {
		t.Fatalf("member = %+v", got)
	}
	if i := got.Installations[0]; i.ID != 8 || i.Account != "acct-a" || i.AccountType != "User" {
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

// レビューを読む App は管理者だけが足し引きでき、足したものは連携の様子に出る。
func TestGitHubAPI_ReviewApps(t *testing.T) {
	e := newGitHubEnv(t)
	install(t, e.repo, seedApp(t, e.repo, e.box, e.wsA, e.admin.ID), 8, "your-org")
	// 連携の様子の読み取りがインストールを GitHub のものに入れ替えるので、同じものを返す。
	e.api.AppInstalls = []github.Installation{{ID: 8, AccountID: 9, Account: "your-org", AccountType: github.AccountUser}}
	e.api.Bots = map[string]github.ReviewApp{"coderabbitai": {UserID: 136622811, Slug: "coderabbitai"}}
	path := githubPath(e.wsA) + "/review-apps"
	one := path + "/136622811"
	const body, added = `{"slug":"coderabbitai"}`, `{"userId":136622811,"slug":"coderabbitai"}`
	wantApps := func(want string) {
		t.Helper()
		w := request(e.router, http.MethodGet, githubPath(e.wsA), "member", "")
		mustStatus(t, w, http.StatusOK, "integration")
		got := decodeJSON[struct {
			ReviewApps json.RawMessage `json:"reviewApps"`
		}](t, w)
		if !sameJSON(t, string(got.ReviewApps), want) {
			t.Errorf("reviewApps = %s, want %s", got.ReviewApps, want)
		}
	}

	wantApps(`[]`)
	mustStatus(t, request(e.router, http.MethodPost, path, "member", body), http.StatusForbidden, "add as member")
	mustStatus(t, request(e.router, http.MethodPost, path, "outside", body), http.StatusNotFound, "add as non-member")
	mustStatus(t, request(e.router, http.MethodPost, path, "admin", `{"slug":"unknown"}`), http.StatusBadRequest, "add an unknown app")
	w := request(e.router, http.MethodPost, path, "admin", body)
	mustStatus(t, w, http.StatusCreated, "add")
	if !sameJSON(t, w.Body.String(), added) {
		t.Errorf("added = %s, want %s", w.Body.String(), added)
	}
	wantApps(`[` + added + `]`)
	w = request(e.router, http.MethodPost, path, "admin", body)
	if w.Code != http.StatusConflict || errorCode(t, w) != "conflict" {
		t.Errorf("add twice: got %d %s, want 409", w.Code, w.Body.String())
	}

	mustStatus(t, request(e.router, http.MethodDelete, one, "member", ""), http.StatusForbidden, "remove as member")
	mustStatus(t, request(e.router, http.MethodDelete, githubPath(e.wsB)+"/review-apps/136622811", "adminB", ""), http.StatusNotFound, "remove from another workspace")
	wantApps(`[` + added + `]`)
	mustStatus(t, request(e.router, http.MethodDelete, one, "admin", ""), http.StatusNoContent, "remove")
	wantApps(`[]`)
	mustStatus(t, request(e.router, http.MethodDelete, one, "admin", ""), http.StatusNotFound, "remove twice")
}

func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()
	var a, b any
	if err := json.Unmarshal([]byte(got), &a); err != nil {
		t.Fatalf("body %q: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(a, b)
}

// ---- タスクのプルリクエスト

// prObs はリポジトリ 80(acct-a/x)の番号 n のプルリクエストの観測。
func prObs(n int, title string, state github.PRState, draft bool) github.PullRequestObservation {
	return github.PullRequestObservation{
		Repository: 80, RepositoryName: "acct-a/x", Number: n, Title: title, HeadRef: "fix", HeadSHA: fmt.Sprintf("sha%d", n),
		URL: fmt.Sprintf("%s/acct-a/x/pull/%d", githubWebURL, n), State: state, Draft: draft,
		UpdatedAt: time.Now().UTC().Truncate(time.Second),
	}
}

// bindGitHub はワークスペース A に App とアカウント acct-a のインストール 8 を置く。GitHub の API はリポジトリ 80
// (acct-a/x)の PR 5(open)・6(draft)・7(merged)を返す。
func (e taskEnv) bindGitHub(t *testing.T) {
	t.Helper()
	*e.githubApp = seedApp(t, e.gh, e.githubBox, e.wsA, e.adminB.ID)
	install(t, e.gh, *e.githubApp, 8, "acct-a")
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
		`"merged_at":null,"updated_at":%q,"html_url":"%s/acct-a/x/pull/%d","head":{"ref":"fix","sha":"s%d"}},"repository":{"id":80,"full_name":"acct-a/x"},`+
		`"installation":{"id":8}}`,
		n, title, at.UTC().Format(time.RFC3339), githubWebURL, n, n)
	id := uuid.NewString()
	d := appgithub.Delivery{
		ID: id, Event: "pull_request", Registration: e.githubApp.Registration, Workspace: e.wsA, Payload: []byte(payload), ReceivedAt: time.Now(),
	}
	if _, err := e.gh.InsertDelivery(ctx, d); err != nil {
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
	Kind       string `json:"kind"`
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
		p.State != "open" || p.Review != "none" || p.CI != "none" || p.UpdatedAt == "" || p.Kind != "closes" {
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

	e.githubAPI.Pulls[9] = prObs(9, "PUB-1 をちゃんと直す", github.PRStateOpen, false)
	body := fmt.Sprintf(`{"url":"%s/acct-a/x/pull/9"}`, githubWebURL)
	mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, e.pubTask.ID), "viewer", body), http.StatusForbidden, "viewer links")
	mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, e.pubTask.ID), "owner", body), http.StatusCreated, "relink")
	mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, e.pubTask.ID), "owner", body), http.StatusOK, "relink again")
	if got := e.taskPRs(t, e.pubTask.ID, "owner"); len(got) != 1 || got[0].Title != "PUB-1 をちゃんと直す" {
		t.Errorf("after relink = %+v", got)
	}
	// 手動の紐づけは、保存済みの PR でも API から読む(リポジトリの ID を知るため)。読むのは書ける人の 2 回だけ。
	if e.githubAPI.Calls != 2 {
		t.Errorf("api calls = %d, want 2", e.githubAPI.Calls)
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
	w := request(e.router, http.MethodPost, githubPath(e.wsA)+"/app-manifest", token, `{"accountType":"Organization","organization":"your-org","name":"relaydesk-your-org"}`)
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

	mustStatus(t, request(e.router, http.MethodPost, start, "member", valid), http.StatusForbidden, "start as member")
	mustStatus(t, request(e.router, http.MethodPost, start, "outside", valid), http.StatusNotFound, "start as non-member")
	mustStatus(t, request(e.disabled, http.MethodPost, start, "admin", valid), http.StatusNotFound, "start without app integration")
	mustStatus(t, request(e.router, http.MethodPost, start, "admin", `{"accountType":"Organization","name":"x"}`), http.StatusBadRequest, "start without organization")
	mustStatus(t, request(e.router, http.MethodPost, start, "admin", `{"accountType":"Robot","name":"x"}`), http.StatusBadRequest, "start with unknown account type")

	// 始めた後に管理者でなくなったら 403。
	if _, err := e.workspaces.ChangeRole(ctx, e.admin.ID, e.wsA, e.member.ID.Principal(), access.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	memberState := e.startManifest(t, "member")
	if _, err := e.workspaces.ChangeRole(ctx, e.admin.ID, e.wsA, e.member.ID.Principal(), access.RoleMember); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, request(e.router, http.MethodPost, conversions, "member", convertBody(memberState)), http.StatusForbidden, "convert after demotion")

	state, second := e.startManifest(t, "admin"), e.startManifest(t, "admin")
	mustStatus(t, request(e.router, http.MethodPost, conversions, "adminB", convertBody(state)), http.StatusBadRequest, "convert another user's state")
	mustStatus(t, request(e.router, http.MethodPost, conversions, "admin", `{"code":"bad","state":"`+state+`"}`), http.StatusBadRequest, "convert a rejected code")
	w := request(e.router, http.MethodPost, conversions, "admin", convertBody(state))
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
	mustStatus(t, request(e.router, http.MethodPost, conversions, "admin", convertBody(state)), http.StatusBadRequest, "convert twice")
	w = request(e.router, http.MethodPost, conversions, "admin", convertBody(second))
	if w.Code != http.StatusConflict || errorCode(t, w) != "conflict" {
		t.Errorf("convert when registered: got %d %s, want 409", w.Code, w.Body.String())
	}
	mustStatus(t, request(e.router, http.MethodPost, start, "admin", valid), http.StatusConflict, "start when registered")

	w = request(e.router, http.MethodGet, githubPath(e.wsA), "member", "")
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
	if w := request(e.router, http.MethodGet, githubPath(e.wsB), "adminB", ""); strings.Contains(w.Body.String(), `"app"`) {
		t.Errorf("other workspace has an app: %s", w.Body.String())
	}

	del := githubPath(e.wsA) + "/app"
	mustStatus(t, request(e.router, http.MethodDelete, del, "member", ""), http.StatusForbidden, "delete as member")
	mustStatus(t, request(e.router, http.MethodDelete, del, "outside", ""), http.StatusNotFound, "delete as non-member")
	mustStatus(t, request(e.router, http.MethodDelete, githubPath(e.wsB)+"/app", "adminB", ""), http.StatusNotFound, "delete without app")
	mustStatus(t, request(e.router, http.MethodDelete, del, "admin", ""), http.StatusNoContent, "delete")
	if w := request(e.router, http.MethodGet, githubPath(e.wsA), "admin", ""); strings.Contains(w.Body.String(), `"app"`) {
		t.Errorf("app remains after delete: %s", w.Body.String())
	}
}

// レビュー用の App を、開始 → GitHub からの戻り → 取得 → 削除と通す。どの応答にも秘密は無い。
func TestGitHubAPI_ReviewerApp(t *testing.T) {
	e := newGitHubEnv(t)
	start, del := githubPath(e.wsA)+"/reviewer-app-manifest", githubPath(e.wsA)+"/reviewer-app"
	const body = `{"name":"relaydesk-reviewer"}`
	type integration struct {
		App, ReviewerApp *struct {
			Name, Slug, URL, Owner, OwnerType, InstallURL string
		}
		Installations, ReviewerInstallations []struct{ ID int64 }
		ReviewerAppOwnerMismatch             *bool
	}
	get := func(r http.Handler) integration {
		t.Helper()
		w := request(r, http.MethodGet, githubPath(e.wsA), "member", "")
		mustStatus(t, w, http.StatusOK, "integration")
		mustNoSecrets(t, w, "integration")
		if !strings.Contains(w.Body.String(), `"reviewerInstallations":[`) {
			t.Errorf("reviewerInstallations is not an array: %s", w.Body.String())
		}
		got := decodeJSON[integration](t, w)
		if got.ReviewerAppOwnerMismatch == nil {
			t.Fatalf("no reviewerAppOwnerMismatch: %s", w.Body.String())
		}
		return got
	}

	mustStatus(t, request(e.router, http.MethodPost, start, "admin", body), http.StatusBadRequest, "start without implementer")
	seedApp(t, e.repo, e.box, e.wsA, e.admin.ID)
	if got := get(e.router); got.App == nil || got.ReviewerApp != nil {
		t.Errorf("before = %+v", got)
	}
	get(e.disabled)
	mustStatus(t, request(e.router, http.MethodPost, start, "member", body), http.StatusForbidden, "start as member")
	mustStatus(t, request(e.router, http.MethodPost, start, "outside", body), http.StatusNotFound, "start as non-member")
	mustStatus(t, request(e.disabled, http.MethodPost, start, "admin", body), http.StatusNotFound, "start without app integration")
	w := request(e.router, http.MethodPost, start, "admin", body)
	mustStatus(t, w, http.StatusOK, "start")
	mustNoSecrets(t, w, "start")
	started := decodeJSON[struct{ URL, Manifest string }](t, w)
	prefix := githubWebURL + "/organizations/your-org/settings/apps/new?state="
	if !strings.HasPrefix(started.URL, prefix) || !strings.Contains(started.Manifest, `"active":false`) {
		t.Fatalf("started = %+v", started)
	}

	e.apps.App.AppID, e.apps.App.Slug = 43, "your-reviewer"
	e.apps.Secrets.WebhookSecret = ""
	w = request(e.router, http.MethodPost, "/api/github/app-manifests/conversions", "admin", convertBody(strings.TrimPrefix(started.URL, prefix)))
	mustStatus(t, w, http.StatusOK, "convert")
	mustNoSecrets(t, w, "convert")
	mustStatus(t, request(e.router, http.MethodPost, start, "admin", body), http.StatusConflict, "start when registered")

	e.api.AppInstalls = []github.Installation{{ID: 7, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}}
	e.apps.ReviewerAPI = &githubtest.API{AppInstalls: []github.Installation{{ID: 8, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}}}
	got := get(e.router)
	if got.App == nil || got.App.Slug != "your-app" || got.ReviewerApp == nil || got.ReviewerApp.Slug != "your-reviewer" ||
		got.ReviewerApp.Owner != "your-org" || got.ReviewerApp.InstallURL != githubWebURL+"/apps/your-reviewer/installations/new" {
		t.Errorf("apps = %+v, %+v", got.App, got.ReviewerApp)
	}
	if len(got.ReviewerInstallations) != 1 || got.ReviewerInstallations[0].ID != 8 {
		t.Errorf("reviewer installations = %+v, want only 8", got.ReviewerInstallations)
	}
	if *got.ReviewerAppOwnerMismatch {
		t.Error("same owner: reviewerAppOwnerMismatch = true")
	}

	// 実装用だけを消すと、レビュー用とそのインストールだけが返る。違う持ち主で登録し直すと、持ち主が違うことを返す。
	mustStatus(t, request(e.router, http.MethodDelete, githubPath(e.wsA)+"/app", "admin", ""), http.StatusNoContent, "delete implementer")
	got = get(e.router)
	if got.App != nil || len(got.Installations) != 0 || got.ReviewerApp == nil || got.ReviewerApp.Slug != "your-reviewer" ||
		len(got.ReviewerInstallations) != 1 || got.ReviewerInstallations[0].ID != 8 || *got.ReviewerAppOwnerMismatch {
		t.Errorf("without implementer = %+v", got)
	}
	seedAppOf(t, e.repo, e.box, e.wsA, e.admin.ID, 10)
	if got := get(e.router); got.App == nil || got.ReviewerApp == nil || !*got.ReviewerAppOwnerMismatch {
		t.Errorf("another owner = %+v, mismatch = %v, want true", got, *got.ReviewerAppOwnerMismatch)
	}

	mustStatus(t, request(e.router, http.MethodDelete, del, "member", ""), http.StatusForbidden, "delete as member")
	mustStatus(t, request(e.router, http.MethodDelete, del, "outside", ""), http.StatusNotFound, "delete as non-member")
	mustStatus(t, request(e.router, http.MethodDelete, githubPath(e.wsB)+"/reviewer-app", "adminB", ""), http.StatusNotFound, "delete from another workspace")
	mustStatus(t, request(e.router, http.MethodDelete, del, "admin", ""), http.StatusNoContent, "delete")
	if got := get(e.router); got.App == nil || got.ReviewerApp != nil || len(got.ReviewerInstallations) != 0 {
		t.Errorf("after delete = %+v", got)
	}
	mustStatus(t, request(e.router, http.MethodDelete, del, "admin", ""), http.StatusNotFound, "delete twice")
}

// inspectAs は、次の Inspect が App ID appID・スラッグ slug・持ち主の ID owner の App と、用途 purpose に足りる権限を返す
// ようにする。権限は Manifest が求めるものから作る。
func (e githubEnv) inspectAs(t *testing.T, appID int64, slug string, owner int64, purpose github.AppPurpose) {
	t.Helper()
	m := github.NewManifest("", github.AppRegistrationID{}, "")
	if purpose.IsReviewer() {
		m = github.NewReviewerManifest("", github.AppRegistrationID{}, "")
	}
	b, err := json.Marshal(m.DefaultPermissions)
	if err != nil {
		t.Fatal(err)
	}
	perms := map[string]string{}
	if err := json.Unmarshal(b, &perms); err != nil {
		t.Fatal(err)
	}
	e.apps.Inspected = github.App{
		AppID: appID, Slug: slug, Name: slug, HTMLURL: githubWebURL + "/apps/" + slug, ClientID: "Iv1.inspected",
		Owner: github.Account{ID: owner, Login: "your-org", Type: github.AccountOrganization},
	}
	e.apps.Grants = github.AppGrants{Permissions: perms, Events: append([]string{}, m.DefaultEvents...)}
}

type apiRegisteredApp struct {
	Slug, InstallURL string
}

func existingBody(t *testing.T, appID int64, key string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"appId": appID, "privateKey": key})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const pemKey = "-----BEGIN RSA PRIVATE KEY-----\nNEWKEY\n-----END RSA PRIVATE KEY-----\n"

// 既存の App は管理者だけが App ID と秘密鍵で登録できる。登録すると連携の様子に出て、2 回目は 409。
func TestGitHubAPI_RegisterExistingApp(t *testing.T) {
	e := newGitHubEnv(t)
	path := githubPath(e.wsA) + "/app"
	e.inspectAs(t, 123, "existing-app", 9, github.PurposeImplementer)
	body := existingBody(t, 123, pemKey)

	mustStatus(t, request(e.router, http.MethodPost, path, "member", body), http.StatusForbidden, "register as member")
	mustStatus(t, request(e.router, http.MethodPost, path, "outside", body), http.StatusNotFound, "register as non-member")
	mustStatus(t, request(e.disabled, http.MethodPost, path, "admin", body), http.StatusNotFound, "register without app integration")
	mustStatus(t, request(e.router, http.MethodPost, path, "admin", existingBody(t, 0, pemKey)), http.StatusBadRequest, "appId 0")
	mustStatus(t, request(e.router, http.MethodPost, path, "admin", existingBody(t, 123, "")), http.StatusBadRequest, "empty key")
	mustStatus(t, request(e.router, http.MethodPost, path, "admin", existingBody(t, 999, pemKey)), http.StatusBadRequest, "app id mismatch")

	w := request(e.router, http.MethodPost, path, "admin", body)
	mustStatus(t, w, http.StatusCreated, "register")
	mustNoSecrets(t, w, "register")
	got := decodeJSON[apiRegisteredApp](t, w)
	if got.Slug != "existing-app" || got.InstallURL != githubWebURL+"/apps/existing-app/installations/new" {
		t.Errorf("registered = %+v", got)
	}
	w = request(e.router, http.MethodGet, githubPath(e.wsA), "member", "")
	mustStatus(t, w, http.StatusOK, "integration")
	if !strings.Contains(w.Body.String(), `"slug":"existing-app"`) {
		t.Errorf("integration has no registered app: %s", w.Body.String())
	}
	mustStatus(t, request(e.router, http.MethodPost, path, "admin", body), http.StatusConflict, "register twice")
}

// レビュー用の既存の App は、ワークスペースの App があって初めて登録できる。
func TestGitHubAPI_RegisterExistingReviewerApp(t *testing.T) {
	e := newGitHubEnv(t)
	path := githubPath(e.wsA) + "/reviewer-app"
	e.inspectAs(t, 124, "existing-reviewer", 9, github.PurposeReviewer)
	body := existingBody(t, 124, pemKey)

	mustStatus(t, request(e.router, http.MethodPost, path, "admin", body), http.StatusBadRequest, "register without implementer")
	seedApp(t, e.repo, e.box, e.wsA, e.admin.ID)
	mustStatus(t, request(e.router, http.MethodPost, path, "member", body), http.StatusForbidden, "register as member")
	w := request(e.router, http.MethodPost, path, "admin", body)
	mustStatus(t, w, http.StatusCreated, "register")
	mustNoSecrets(t, w, "register")
	if got := decodeJSON[apiRegisteredApp](t, w); got.Slug != "existing-reviewer" {
		t.Errorf("registered = %+v", got)
	}
	mustStatus(t, request(e.router, http.MethodPost, path, "admin", body), http.StatusConflict, "register twice")
}

// 秘密鍵の入れ替えは管理者だけができ、登録が無ければ 404。
func TestGitHubAPI_RotatePrivateKey(t *testing.T) {
	e := newGitHubEnv(t)
	impl, rev := githubPath(e.wsA)+"/app/private-key", githubPath(e.wsA)+"/reviewer-app/private-key"
	body := `{"privateKey":` + strconv.Quote(pemKey) + `}`

	mustStatus(t, request(e.router, http.MethodPut, impl, "admin", body), http.StatusNotFound, "rotate without app")
	mustStatus(t, request(e.router, http.MethodPut, rev, "admin", body), http.StatusNotFound, "rotate reviewer without app")

	seedApp(t, e.repo, e.box, e.wsA, e.admin.ID)
	e.inspectAs(t, 42, "renamed-app", 9, github.PurposeImplementer)
	mustStatus(t, request(e.router, http.MethodPut, impl, "member", body), http.StatusForbidden, "rotate as member")
	mustStatus(t, request(e.router, http.MethodPut, impl, "outside", body), http.StatusNotFound, "rotate as non-member")
	mustStatus(t, request(e.router, http.MethodPut, impl, "admin", `{"privateKey":""}`), http.StatusBadRequest, "empty key")
	w := request(e.router, http.MethodPut, impl, "admin", body)
	mustStatus(t, w, http.StatusOK, "rotate")
	mustNoSecrets(t, w, "rotate")
	if got := decodeJSON[apiRegisteredApp](t, w); got.Slug != "renamed-app" {
		t.Errorf("rotated = %+v", got)
	}
	mustStatus(t, request(e.router, http.MethodPut, rev, "admin", body), http.StatusNotFound, "rotate reviewer still without app")
}

// 登録した App の Webhook の secret で署名した配信を、その App の URL で受ける(実 DB と実 Service)。再送は 1 行のまま。
// 別の secret の署名と、消した登録の URL と、連携が無効な Service(どの登録も無い)は 401。
func TestGitHubWebhook_RegisteredApp(t *testing.T) {
	e := newGitHubEnv(t)
	ctx := context.Background()
	a := seedApp(t, e.repo, e.box, e.wsA, e.admin.ID)
	body := []byte(`{"action":"opened"}`)
	post := func(r http.Handler, path, secret string) int {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("X-GitHub-Event", "pull_request")
		req.Header.Set("X-GitHub-Delivery", "d-1")
		req.Header.Set("X-Hub-Signature-256", sign(secret, body))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	path := "/webhooks/github/" + a.Registration.String()
	for range 2 {
		if code := post(e.router, path, "hook-secret"); code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202", code)
		}
	}
	ds, err := e.repo.ReadyDeliveries(ctx, time.Now().Add(time.Minute), 10)
	if err != nil || len(ds) != 1 || ds[0].ID != a.Registration.String()+":d-1" || ds[0].Registration != a.Registration || ds[0].Workspace != e.wsA {
		t.Fatalf("deliveries = %+v, %v", ds, err)
	}
	if code := post(e.router, path, "other"); code != http.StatusUnauthorized {
		t.Errorf("wrong secret: status = %d, want 401", code)
	}
	if code := post(e.disabled, path, "hook-secret"); code != http.StatusUnauthorized {
		t.Errorf("disabled service: status = %d, want 401", code)
	}
	if err := e.svc.DeleteApp(ctx, e.admin.ID, e.wsA); err != nil {
		t.Fatal(err)
	}
	if code := post(e.router, path, "hook-secret"); code != http.StatusUnauthorized {
		t.Errorf("deleted registration: status = %d, want 401", code)
	}
}

// 本文の Refs で紐づいたプルリクエストは kind が refs、手で紐づけたものは closes で返る。
func TestTaskPullRequestsAPI_Kind(t *testing.T) {
	e := newTaskEnv(t)
	e.bindGitHub(t)
	payload := fmt.Sprintf(`{"action":"opened","pull_request":{"number":9,"title":"関係","body":"Refs PUB-1","state":"open","draft":false,`+
		`"merged_at":null,"updated_at":%q,"html_url":"%s/acct-a/x/pull/9","head":{"ref":"fix","sha":"s9"}},"repository":{"id":80,"full_name":"acct-a/x"},`+
		`"installation":{"id":8}}`, time.Now().UTC().Format(time.RFC3339), githubWebURL)
	d := appgithub.Delivery{
		ID: uuid.NewString(), Event: "pull_request", Registration: e.githubApp.Registration, Workspace: e.wsA, Payload: []byte(payload), ReceivedAt: time.Now(),
	}
	if _, err := e.gh.InsertDelivery(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if n, err := e.ingestor.Drain(context.Background()); err != nil || n != 1 {
		t.Fatalf("drain = %d, %v", n, err)
	}
	mustStatus(t, request(e.router, http.MethodPost, taskPRPath(e.wsA, e.pubTask.ID), "owner", prURLBody(5)), http.StatusCreated, "link")
	got := e.taskPRs(t, e.pubTask.ID, "owner")
	kinds := map[int]string{}
	for _, p := range got {
		kinds[p.Number] = p.Kind
	}
	if len(got) != 2 || kinds[9] != "refs" || kinds[5] != "closes" {
		t.Errorf("kinds = %v (%+v)", kinds, got)
	}
}
