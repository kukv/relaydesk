package appagentrun_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

// installedAPI は、今の App のインストール(AppInstalls)でない ID の呼び出しを、GitHub と同じく 404 にする API。
type installedAPI struct{ *githubtest.API }

func (a installedAPI) check(installation int64) error {
	for _, in := range a.AppInstalls {
		if int64(in.ID) == installation {
			return nil
		}
	}
	return fmt.Errorf("%w: installation %d", domain.ErrNotFound, installation)
}

func (a installedAPI) Repo(ctx context.Context, installation int64, fullName string) (github.RepoInfo, error) {
	if err := a.check(installation); err != nil {
		return github.RepoInfo{}, err
	}
	return a.API.Repo(ctx, installation, fullName)
}

func (a installedAPI) ScopedToken(ctx context.Context, installation int64, scope github.TokenScope) (string, time.Time, error) {
	if err := a.check(installation); err != nil {
		return "", time.Time{}, err
	}
	return a.API.ScopedToken(ctx, installation, scope)
}

// relinkEnv は実 DB・本物の GitHub 連携と作業するリポジトリの Service・道具を配線した世界(GitHub の API と作業場所は
// フェイク)。インストール 1 の App で acme/api(ID 101)を登録している。
type relinkEnv struct {
	*execEnv
	api    *githubtest.API
	github *appgithub.Service
	repos  *appproject.WorkRepoService
	tools  *appagentrun.Tools
	task   task.Task
}

func newRelinkEnv(t *testing.T) *relinkEnv {
	t.Helper()
	e := newExecEnv(t)
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	api := &githubtest.API{}
	gh := appgithub.NewService(appgithub.Deps{
		Repo: db.NewGitHubRepository(e.gdb), Scopes: e.workspaces, Projects: e.projects, Tx: e.tx, Events: &apptest.Recorder{},
		Sealer: box, Now: time.Now,
		Apps: &githubtest.Apps{
			Code: "good", API: installedAPI{api},
			App: github.App{
				AppID: 42, Slug: "your-app", Name: "your-app", HTMLURL: "https://github.example/apps/your-app", ClientID: "Iv1.x",
				Owner: github.Account{ID: 9, Login: "acme", Type: github.AccountOrganization},
			},
			Secrets: appgithub.AppSecrets{ClientSecret: "c", PrivateKey: "k", WebhookSecret: "h"},
		},
		Config: appgithub.Settings{WebURL: "https://github.example", PublicURL: "https://relaydesk.example"},
	})
	repos := appproject.NewWorkRepoService(e.projects, db.NewWorkRepoRepository(e.gdb), gh, e.tx)
	r := &relinkEnv{execEnv: e, api: api, github: gh, repos: repos, task: e.newTask(t, "TM", project.VisibilityPublic)}
	r.tools = appagentrun.NewTools(appagentrun.ToolsDeps{
		Tasks: e.tasks, Comments: e.comments, Statuses: e.statuses, Scopes: e.workspaces, Names: e.names,
		Sandbox: &recordingSandbox{}, GitHub: gh, WorkRepos: repos, Runs: e.runs, DefaultImage: defaultImage, Tx: e.tx,
		TaskKeys: e.tasks, PullRequests: e.tasks, Repos: gh,
	})
	r.install(t, 1, github.Repository{ID: 101, FullName: "acme/api"})
	if _, err := repos.CreateWorkRepository(context.Background(), e.owner.ID, e.ws, r.task.ProjectID,
		appproject.WorkRepoInput{FullName: "acme/api", Description: "API"}); err != nil {
		t.Fatal(err)
	}
	return r
}

// install は App を登録してインストール id を入れ、repos を見えるようにして、インストールを DB に記録する。
func (e *relinkEnv) install(t *testing.T, id github.InstallationID, repos ...github.Repository) {
	t.Helper()
	ctx := context.Background()
	u, _, err := e.github.StartAppManifest(ctx, e.owner.ID, e.ws,
		appgithub.AppManifestInput{AccountType: github.AccountOrganization, Organization: "acme", Name: "relaydesk-acme"})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.github.CompleteAppManifest(ctx, e.owner.ID, "good", parsed.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
	e.api.AppInstalls = []github.Installation{{ID: id, AccountID: 9, Account: "acme", AccountType: github.AccountOrganization}}
	e.api.Repos = map[github.InstallationID][]github.Repository{id: repos}
	infos := map[string]github.RepoInfo{}
	for _, r := range repos {
		infos[r.FullName] = github.RepoInfo{ID: int64(r.ID), FullName: r.FullName, DefaultBranch: "main"}
	}
	e.api.Git = &githubtest.Git{Repos: infos}
	app, _, err := db.NewGitHubRepository(e.gdb).FindApp(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.github.SyncInstallations(ctx, app.Registration); err != nil {
		t.Fatal(err)
	}
	e.api.Calls = 0
}

// recreate は App の登録を消して作り直し、新しいインストール id に repos を見せる。
func (e *relinkEnv) recreate(t *testing.T, id github.InstallationID, repos ...github.Repository) {
	t.Helper()
	if err := e.github.DeleteApp(context.Background(), e.owner.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	e.install(t, id, repos...)
}

// clone は run id で fullName を clone する。
func (e *relinkEnv) clone(t *testing.T, id agentrun.ID, fullName string) (agentrun.ToolResult, error) {
	t.Helper()
	return e.tools.Run(context.Background(), e.run(t, id),
		appagentrun.ToolCall{ID: "tu1", Name: "clone_repository", Input: []byte(`{"repository":"` + fullName + `"}`)})
}

// registered は登録してある、ただ 1 つの作業するリポジトリを返す。
func (e *relinkEnv) registered(t *testing.T) project.WorkRepository {
	t.Helper()
	list, err := e.repos.WorkRepositoriesFor(context.Background(), e.ws, e.task.ProjectID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	return list[0]
}

// App を作り直しても、登録を今のインストールにつなぎ直して clone できる。GitHub のリポジトリの一覧を読むのは 1 回だけで、
// つなぎ直した後と、作り直していないときは読まない。
func TestRelink_AfterAppRecreated(t *testing.T) {
	e := newRelinkEnv(t)
	id := e.queue(t, e.task, agentrun.DefaultTokenLimit())
	before := len(e.api.RepositoriesRead())
	e.api.Calls = 0

	res, err := e.clone(t, id, "acme/api")
	mustSucceed(t, res, err)
	usual := e.api.Calls
	if got := len(e.api.RepositoriesRead()) - before; got != 0 || e.registered(t).InstallationID != 1 {
		t.Fatalf("今のインストールなのに %d 回読み直した: %+v", got, e.registered(t))
	}

	e.cancelRun(t, id) // 古いインストールに決まった run は、そのインストールだけを扱う。
	e.recreate(t, 2, github.Repository{ID: 101, FullName: "acme/api"})
	id = e.queue(t, e.task, agentrun.DefaultTokenLimit())
	res, err = e.clone(t, id, "acme/api")
	mustSucceed(t, res, err)
	if got := e.registered(t); got.InstallationID != 2 || got.FullName != "acme/api" || got.Description != "API" {
		t.Errorf("registered = %+v, want installation 2", got)
	}
	if got := e.run(t, id).InstallationID; got != 2 {
		t.Errorf("run installation = %d, want 2", got)
	}

	e.api.Calls = 0
	res, err = e.clone(t, id, "acme/api")
	mustSucceed(t, res, err)
	if e.api.Calls != usual {
		t.Errorf("2 回目の GitHub の呼び出し = %d 回, want %d(作り直す前と同じ)", e.api.Calls, usual)
	}
}

// 名前が変わっていてもリポジトリの ID で見つけ、今の名前で clone して登録の名前も直す。前の名前を別のリポジトリが
// 使っていても、そちらは使わない。
func TestRelink_FindsByRepositoryID(t *testing.T) {
	e := newRelinkEnv(t)
	e.recreate(t, 2, github.Repository{ID: 999, FullName: "acme/api"}, github.Repository{ID: 101, FullName: "acme/renamed"})
	id := e.queue(t, e.task, agentrun.DefaultTokenLimit())

	res, err := e.clone(t, id, "acme/api")

	mustSucceed(t, res, err)
	if !strings.Contains(res.Content, "/workspace/acme/renamed") {
		t.Errorf("content = %q, want the renamed repository", res.Content)
	}
	if got := e.registered(t); got.GitHubRepositoryID != 101 || got.InstallationID != 2 || got.FullName != "acme/renamed" {
		t.Errorf("registered = %+v, want acme/renamed on installation 2", got)
	}
}

// 今の App から見えなければ、App が入っているかを確かめるよう is_error で伝え、登録は変えない。名前が同じでも ID の違う
// リポジトリは使わない。
func TestRelink_NotVisible(t *testing.T) {
	e := newRelinkEnv(t)
	e.recreate(t, 2, github.Repository{ID: 999, FullName: "acme/api"})
	id := e.queue(t, e.task, agentrun.DefaultTokenLimit())

	res, err := e.clone(t, id, "acme/api")

	if err != nil || !res.IsError || !strings.Contains(res.Content, "GitHub 連携") || !strings.Contains(res.Content, "acme/api") {
		t.Errorf("res = %+v, err = %v, want is_error asking to check the GitHub integration", res, err)
	}
	if got := e.registered(t); got.InstallationID != 1 || got.FullName != "acme/api" {
		t.Errorf("registered = %+v, want unchanged", got)
	}
}

// GitHub の一時的な失敗は、呼び直せるよう ErrTransient のまま返し、登録は変えない。
func TestRelink_TransientFailure(t *testing.T) {
	e := newRelinkEnv(t)
	e.recreate(t, 2, github.Repository{ID: 101, FullName: "acme/api"})
	e.api.AppInstallsErr = fmt.Errorf("list app installations: %w", appgithub.ErrTransient)
	id := e.queue(t, e.task, agentrun.DefaultTokenLimit())

	if res, err := e.clone(t, id, "acme/api"); !errors.Is(err, appgithub.ErrTransient) {
		t.Errorf("res = %+v, err = %v, want ErrTransient", res, err)
	}
	if got := e.registered(t); got.InstallationID != 1 {
		t.Errorf("registered = %+v, want unchanged", got)
	}
}

// つなぎ直す間に登録が消えたら、登録されていないリポジトリとして断り、登録を作らない。
func TestRelink_DeletedWhileReading(t *testing.T) {
	e := newRelinkEnv(t)
	e.recreate(t, 2, github.Repository{ID: 101, FullName: "acme/api"})
	w := e.registered(t)
	id := e.queue(t, e.task, agentrun.DefaultTokenLimit())
	e.api.OnCall = func() {
		e.api.OnCall = nil
		if err := e.repos.DeleteWorkRepository(context.Background(), e.owner.ID, e.ws, e.task.ProjectID, w.ID); err != nil {
			t.Error(err)
		}
	}

	res, err := e.clone(t, id, "acme/api")

	if err != nil || !res.IsError || !strings.Contains(res.Content, "登録されておらず") {
		t.Errorf("res = %+v, err = %v, want the not registered error", res, err)
	}
	if list, err := e.repos.WorkRepositoriesFor(context.Background(), e.ws, e.task.ProjectID); err != nil || len(list) != 0 {
		t.Errorf("list = %+v, %v, want empty", list, err)
	}
}
