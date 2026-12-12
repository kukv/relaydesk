package appgithub_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type ingestEnv struct {
	ingestor *appgithub.Ingestor
	repo     *githubtest.Repo
	tasks    *githubtest.Tasks
	events   *apptest.Recorder
	ws       workspace.ID
	project  uuid.UUID
	now      *time.Time
}

// automationScopes は AutomationScope だけを使うスコープの作り手(どのプロジェクトもある)。
type automationScopes struct{}

func (automationScopes) ProjectScope(context.Context, user.ID, workspace.ID, project.ID) (access.ProjectScope, error) {
	panic("not used")
}

func (automationScopes) LockedProjectScope(context.Context, user.ID, workspace.ID, project.ID) (access.ProjectScope, error) {
	panic("not used")
}

func (automationScopes) AutomationScope(_ context.Context, ws workspace.ID, id project.ID) (access.ProjectScope, error) {
	scope := access.GrantWorkspace(uuid.UUID(ws), user.ID(uuid.New()).Principal(), access.RoleMember)
	return access.GrantProject(scope, uuid.UUID(id), access.ProjectRoleParticipant), nil
}

// workspaceLocks はワークスペースのロックのフェイク(ロックは持たない)。
type workspaceLocks struct{}

func (workspaceLocks) LockWorkspaceShared(context.Context, workspace.ID) error { return nil }

// newIngestEnv は、ワークスペース ws に結んだインストール 1(リポジトリ 10・11)と、リポジトリ 10 を紐づけた
// プロジェクトを作る。
func newIngestEnv(t *testing.T) ingestEnv {
	t.Helper()
	ctx := context.Background()
	now := t0
	e := ingestEnv{repo: githubtest.NewRepo(), events: &apptest.Recorder{}, ws: workspace.ID(uuid.New()), project: uuid.New(), now: &now}
	e.tasks = githubtest.NewTasks(e.repo)
	in := github.Installation{ID: 1, WorkspaceID: e.ws, Account: "acct-a", AccountType: github.AccountOrganization}
	repos := []github.Repository{
		{ID: 10, FullName: "acct-a/x", URL: "https://github.example/acct-a/x"},
		{ID: 11, FullName: "acct-a/y", URL: "https://github.example/acct-a/y"},
	}
	if err := e.repo.BindInstallation(ctx, in, repos); err != nil {
		t.Fatal(err)
	}
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(e.ws), user.ID(uuid.New()).Principal(), access.RoleAdmin), e.project, access.ProjectRoleOwner)
	if err := e.repo.SetProjectRepositories(ctx, ps, []appgithub.ProjectRepository{{Repository: e.repo.Repositories(1)[0], Default: true}}); err != nil {
		t.Fatal(err)
	}
	e.ingestor = appgithub.NewIngestor(appgithub.IngestDeps{
		Repo: e.repo, Tx: e.repo.Tx(), Events: e.events, Tasks: e.tasks, Scopes: automationScopes{}, Locks: workspaceLocks{},
		WebURL: "https://github.example/", Now: func() time.Time { return *e.now },
	})
	return e
}

func (e ingestEnv) deliver(t *testing.T, id, event, payload string) {
	t.Helper()
	ok, err := e.repo.InsertDelivery(context.Background(), appgithub.Delivery{ID: id, Event: event, Payload: []byte(payload), ReceivedAt: *e.now})
	if err != nil || !ok {
		t.Fatalf("insert delivery %s: %v, %v", id, ok, err)
	}
}

func (e ingestEnv) drain(t *testing.T) int {
	t.Helper()
	n, err := e.ingestor.Drain(context.Background())
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	return n
}

func (e ingestEnv) state(t *testing.T, id string) githubtest.DeliveryState {
	t.Helper()
	for _, d := range e.repo.Deliveries() {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("delivery %s not found", id)
	return githubtest.DeliveryState{}
}

func repoIDs(rs []github.Repository) []github.RepositoryID {
	out := []github.RepositoryID{}
	for _, r := range rs {
		out = append(out, r.ID)
	}
	slices.Sort(out)
	return out
}

// 処理がいつも失敗する配信は 1s・5s・15s・60s 後に試し直し、5 回目の失敗で諦める。後の配信は待たずに処理する。
func TestIngestor_RetryThenFail(t *testing.T) {
	e := newIngestEnv(t)
	e.repo.FailInstallation = map[github.InstallationID]error{9: errors.New("boom")}
	e.deliver(t, "bad", "installation", `{"action":"deleted","installation":{"id":9}}`)
	e.deliver(t, "good", "installation_repositories",
		`{"action":"added","installation":{"id":1},"repositories_added":[{"id":12,"full_name":"acct-a/z","private":false}],"repositories_removed":[]}`)

	if n := e.drain(t); n != 1 {
		t.Errorf("first drain processed %d, want 1", n)
	}
	if e.state(t, "good").ProcessedAt.IsZero() {
		t.Error("the later delivery waited for the failing one")
	}
	for i, wait := range []time.Duration{time.Second, 5 * time.Second, 15 * time.Second, time.Minute} {
		d := e.state(t, "bad")
		if d.Attempts != i+1 || !d.NextAttemptAt.Equal(e.now.Add(wait)) || !d.FailedAt.IsZero() {
			t.Fatalf("after failure %d: attempts = %d, next = %v, failed = %v; want next = now + %v", i+1, d.Attempts, d.NextAttemptAt, d.FailedAt, wait)
		}
		*e.now = e.now.Add(wait - time.Millisecond)
		e.drain(t)
		if got := e.state(t, "bad").Attempts; got != i+1 {
			t.Fatalf("retried before the backoff: attempts = %d", got)
		}
		*e.now = e.now.Add(time.Millisecond)
		e.drain(t)
	}
	d := e.state(t, "bad")
	if d.Attempts != 5 || !d.FailedAt.Equal(*e.now) || !d.ProcessedAt.IsZero() {
		t.Fatalf("after the 5th failure: %+v, want failed at %v", d, *e.now)
	}
	*e.now = e.now.Add(24 * time.Hour)
	if n := e.drain(t); n != 0 || e.state(t, "bad").Attempts != 5 {
		t.Errorf("a failed delivery was tried again")
	}
}

// installation の deleted は、結ばれたインストールと、そのリポジトリ・プロジェクトの紐づけを消す。
func TestIngestor_InstallationDeleted(t *testing.T) {
	e := newIngestEnv(t)
	e.deliver(t, "d1", "installation", `{"action":"deleted","installation":{"id":1,"account":{"login":"acct-a","type":"Organization"}},"repositories":[{"id":10,"full_name":"acct-a/x","private":false}]}`)
	if n := e.drain(t); n != 1 {
		t.Fatalf("processed %d, want 1", n)
	}
	if _, ok := e.repo.Installation(1); ok {
		t.Error("installation remains")
	}
	if got := e.repo.Repositories(1); len(got) != 0 {
		t.Errorf("repositories remain: %v", repoIDs(got))
	}
	if got := e.repo.ProjectRepositoriesOf(e.project); len(got) != 0 {
		t.Errorf("project links remain: %v", got)
	}
	if e.state(t, "d1").ProcessedAt.IsZero() {
		t.Error("delivery not processed")
	}
}

// installation_repositories の added はリポジトリを足し(URL は Web の URL と名前から作る)、removed はリポジトリと
// プロジェクトの紐づけを消す。
func TestIngestor_RepositoriesAddedRemoved(t *testing.T) {
	e := newIngestEnv(t)
	e.deliver(t, "add", "installation_repositories",
		`{"action":"added","installation":{"id":1},"repositories_added":[{"id":12,"node_id":"x","name":"z","full_name":"acct-a/z","private":true}],"repositories_removed":[]}`)
	e.deliver(t, "rm", "installation_repositories",
		`{"action":"removed","installation":{"id":1},"repositories_added":[],"repositories_removed":[{"id":10,"full_name":"acct-a/x","private":false}]}`)
	if n := e.drain(t); n != 2 {
		t.Fatalf("processed %d, want 2", n)
	}
	got := e.repo.Repositories(1)
	if ids := repoIDs(got); !slices.Equal(ids, []github.RepositoryID{11, 12}) {
		t.Fatalf("repositories = %v, want [11 12]", ids)
	}
	added := got[slices.IndexFunc(got, func(r github.Repository) bool { return r.ID == 12 })]
	want := github.Repository{ID: 12, WorkspaceID: e.ws, Installation: 1, FullName: "acct-a/z", Private: true, URL: "https://github.example/acct-a/z"}
	if added != want {
		t.Errorf("added repository = %+v, want %+v", added, want)
	}
	if links := e.repo.ProjectRepositoriesOf(e.project); len(links) != 0 {
		t.Errorf("project link to the removed repository remains: %v", links)
	}
}

// 結ばれていないインストールの配信は何もせず処理済みにする(created でも結ばない)。suspend などの他の action と、
// 結ばれていないリポジトリのプルリクエストの配信も処理済みにする。
func TestIngestor_UnboundInstallationIgnored(t *testing.T) {
	e := newIngestEnv(t)
	e.deliver(t, "c", "installation", `{"action":"created","installation":{"id":5,"account":{"login":"acct-c","type":"User"}},"repositories":[{"id":50,"full_name":"acct-c/r","private":false}]}`)
	e.deliver(t, "a", "installation_repositories", `{"action":"added","installation":{"id":5},"repositories_added":[{"id":51,"full_name":"acct-c/s","private":false}]}`)
	e.deliver(t, "r", "installation_repositories", `{"action":"removed","installation":{"id":5},"repositories_removed":[{"id":50,"full_name":"acct-c/r","private":false}]}`)
	e.deliver(t, "d", "installation", `{"action":"deleted","installation":{"id":5}}`)
	e.deliver(t, "s", "installation", `{"action":"suspend","installation":{"id":1}}`)
	e.deliver(t, "pr", "pull_request", prEvent(prFields{Action: "opened", Repo: 50, Number: 1, Title: "TM-1", State: "open", Updated: t0}))
	e.deliver(t, "p", "poll", pollEvent(t, prFields{Repo: 50, Number: 1, Title: "TM-1", State: "open", Updated: t0}, nil, nil))
	if n := e.drain(t); n != 7 {
		t.Fatalf("processed %d, want 7", n)
	}
	if _, ok := e.repo.Installation(5); ok {
		t.Error("created bound the installation")
	}
	if got := e.repo.Repositories(5); len(got) != 0 {
		t.Errorf("repositories of the unbound installation: %v", repoIDs(got))
	}
	if _, ok := e.repo.Installation(1); !ok || len(e.repo.Repositories(1)) != 2 {
		t.Error("suspend changed the bound installation")
	}
	for _, d := range e.repo.Deliveries() {
		if d.ProcessedAt.IsZero() || !d.FailedAt.IsZero() {
			t.Errorf("delivery %s: %+v, want processed", d.ID, d)
		}
	}
}

// 読めない本文は再試行せずに失敗にし、配信 ID を記録する(本文は記録しない)。
func TestIngestor_CorruptPayload(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	e := newIngestEnv(t)
	e.deliver(t, "broken", "installation", `{"action":"deleted","installation":SECRET`)
	e.deliver(t, "noid", "installation_repositories", `{"action":"added","repositories_added":[{"id":1,"full_name":"SECRET/x"}]}`)
	e.deliver(t, "badrepo", "installation_repositories", `{"action":"removed","installation":{"id":1},"repositories_removed":[{"full_name":"SECRET/x"}]}`)
	if n := e.drain(t); n != 0 {
		t.Errorf("processed %d, want 0", n)
	}
	for _, id := range []string{"broken", "noid", "badrepo"} {
		d := e.state(t, id)
		if d.Attempts != 1 || !d.FailedAt.Equal(*e.now) {
			t.Errorf("delivery %s: attempts = %d, failed = %v; want final at the first failure", id, d.Attempts, d.FailedAt)
		}
		if !strings.Contains(logs.String(), id) {
			t.Errorf("delivery %s was not logged", id)
		}
	}
	if strings.Contains(logs.String(), "SECRET") {
		t.Errorf("payload leaked into the log: %s", logs.String())
	}
	if len(e.repo.Repositories(1)) != 2 {
		t.Error("a corrupt delivery changed repositories")
	}
}

// 掃除は、処理済み・失敗から 7 日を過ぎた配信と、失効した intent(App の登録の intent も)を消す。未処理の配信は消さない。
func TestIngestor_Purge(t *testing.T) {
	e := newIngestEnv(t)
	ctx := context.Background()
	purgeAt := t0.Add(7*24*time.Hour + time.Second)
	suspend := `{"action":"suspend","installation":{"id":1}}`
	e.deliver(t, "old", "installation", suspend)
	e.drain(t)
	*e.now = e.now.Add(3 * 24 * time.Hour)
	e.deliver(t, "recent", "installation", suspend)
	e.drain(t)
	e.deliver(t, "unprocessed", "installation", suspend)
	if err := e.repo.CreateIntent(ctx, appgithub.Intent{ID: uuid.New(), ExpiresAt: purgeAt.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	live := appgithub.Intent{ID: uuid.New(), ExpiresAt: purgeAt.Add(time.Minute)}
	if err := e.repo.CreateIntent(ctx, live); err != nil {
		t.Fatal(err)
	}
	if err := e.repo.CreateAppIntent(ctx, appgithub.AppIntent{ID: uuid.New(), ExpiresAt: purgeAt.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	liveApp := appgithub.AppIntent{ID: uuid.New(), ExpiresAt: purgeAt.Add(time.Minute)}
	if err := e.repo.CreateAppIntent(ctx, liveApp); err != nil {
		t.Fatal(err)
	}
	if err := e.ingestor.Purge(ctx, purgeAt); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range e.repo.Deliveries() {
		ids = append(ids, d.ID)
	}
	if !slices.Equal(ids, []string{"recent", "unprocessed"}) {
		t.Errorf("deliveries after purge = %v, want [recent unprocessed]", ids)
	}
	if got := e.repo.Intents(); len(got) != 1 || got[0].ID != live.ID {
		t.Errorf("intents after purge = %v, want only the live one", got)
	}
	if got := e.repo.AppIntents(); len(got) != 1 || got[0].ID != liveApp.ID {
		t.Errorf("app intents after purge = %v, want only the live one", got)
	}
}
