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
	api      *githubtest.API
	tasks    *githubtest.Tasks
	events   *apptest.Recorder
	autofix  *githubtest.Autofix
	keyLinks *githubtest.KeyLinks
	ws       workspace.ID
	reg      github.AppRegistrationID
	project  uuid.UUID
	now      *time.Time
}

// ownerAccount は取り込みのテストの App の持ち主のアカウントの ID。
const ownerAccount = 100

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

// newIngestEnv は、ワークスペース ws の App(持ち主は ownerAccount)と、その持ち主のインストール 1 を作る。タスクは
// 各テストがプロジェクト project に足す。
func newIngestEnv(t *testing.T) ingestEnv {
	t.Helper()
	ctx := context.Background()
	now := t0
	e := ingestEnv{
		repo: githubtest.NewRepo(), events: &apptest.Recorder{}, autofix: githubtest.NewAutofix(), keyLinks: githubtest.NewKeyLinks(), ws: workspace.ID(uuid.New()),
		reg: github.AppRegistrationID(uuid.New()), project: uuid.New(), now: &now,
	}
	e.api = &githubtest.API{InTx: githubtest.InTx}
	e.tasks = githubtest.NewTasks(e.repo)
	a := github.App{
		Registration: e.reg, WorkspaceID: e.ws, AppID: 1, Slug: "your-app", Purpose: github.PurposeImplementer,
		Owner: github.Account{ID: ownerAccount, Login: "acct-a", Type: github.AccountOrganization},
	}
	if err := e.repo.SaveApp(ctx, a, user.ID(uuid.New()), []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	e.repo.SeedInstallation(github.Installation{
		ID: 1, WorkspaceID: e.ws, Registration: e.reg, AccountID: ownerAccount, Account: "acct-a", AccountType: github.AccountOrganization,
	})
	e.ingestor = appgithub.NewIngestor(appgithub.IngestDeps{
		Repo: e.repo, Apps: githubtest.Resolver{Apps: e.repo, API: e.api}, Tx: e.repo.Tx(), Events: e.events, Tasks: e.tasks,
		Scopes: automationScopes{}, Locks: workspaceLocks{}, Autofix: e.autofix, KeyLinks: e.keyLinks, Now: func() time.Time { return *e.now },
		WebURL: "https://github.example",
	})
	return e
}

// deliver は App の登録の配信を 1 件入れる。
func (e ingestEnv) deliver(t *testing.T, id, event, payload string) {
	t.Helper()
	e.deliverFrom(t, e.reg, id, event, payload)
}

// deliverFrom は登録 reg の配信を 1 件入れる(ワークスペースは ws)。
func (e ingestEnv) deliverFrom(t *testing.T, reg github.AppRegistrationID, id, event, payload string) {
	t.Helper()
	ok, err := e.repo.InsertDelivery(context.Background(), appgithub.Delivery{
		ID: id, Event: event, Registration: reg, Workspace: e.ws, Payload: []byte(payload), ReceivedAt: *e.now,
	})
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

// installationEvent は installation の配信。アカウントの種類は Organization。
func installationEvent(action string, id, account int64) string {
	return mustJSON(map[string]any{
		"action":       action,
		"installation": map[string]any{"id": id, "account": map[string]any{"id": account, "login": "acct-x", "type": "Organization"}},
	})
}

// 処理がいつも失敗する配信は 1s・5s・15s・60s 後に試し直し、5 回目の失敗で諦める。後の配信は待たずに処理する。
func TestIngestor_RetryThenFail(t *testing.T) {
	e := newIngestEnv(t)
	e.repo.FailInstallation = map[github.InstallationID]error{9: errors.New("boom")}
	e.deliver(t, "bad", "installation", `{"action":"deleted","installation":{"id":9}}`)
	e.deliver(t, "good", "installation", `{"action":"suspend","installation":{"id":1}}`)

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

// installation の created・new_permissions_accepted は App の持ち主のものだけを記録し、deleted で消す(再送でも
// 失敗しない)。suspend は何もしない。
func TestIngest_InstallationEvents(t *testing.T) {
	e := newIngestEnv(t)
	e.deliver(t, "own", "installation", installationEvent("created", 5, ownerAccount))
	e.deliver(t, "other", "installation", installationEvent("created", 6, 200))
	e.deliver(t, "perm", "installation", installationEvent("new_permissions_accepted", 7, ownerAccount))
	e.deliver(t, "suspend", "installation", installationEvent("suspend", 1, ownerAccount))
	if n := e.drain(t); n != 4 {
		t.Fatalf("processed %d, want 4", n)
	}
	want := github.Installation{
		ID: 5, WorkspaceID: e.ws, Registration: e.reg, AccountID: ownerAccount, Account: "acct-x", AccountType: github.AccountOrganization,
	}
	if got, ok := e.repo.Installation(5); !ok || got != want {
		t.Errorf("created = %+v, %v; want %+v", got, ok, want)
	}
	if _, ok := e.repo.Installation(6); ok {
		t.Error("another account's installation was recorded")
	}
	if _, ok := e.repo.Installation(7); !ok {
		t.Error("new_permissions_accepted was not recorded")
	}
	if _, ok := e.repo.Installation(1); !ok {
		t.Error("suspend removed the installation")
	}

	e.deliver(t, "deleted", "installation", installationEvent("deleted", 1, ownerAccount))
	e.deliver(t, "deleted-again", "installation", installationEvent("deleted", 1, ownerAccount))
	if n := e.drain(t); n != 2 {
		t.Fatalf("processed %d, want 2", n)
	}
	if _, ok := e.repo.Installation(1); ok {
		t.Error("deleted installation remains")
	}
	if e.api.Calls != 0 {
		t.Errorf("installation events called the API %d times", e.api.Calls)
	}
}

// 記録の無いインストールの配信は、トランザクションの外で GitHub から読んで確かめる。持ち主のものなら記録して取り込み、
// 他人のもの・GitHub に無いものなら取り込まずに処理済みにする。それ以外の API の失敗は配信の失敗で、installation の
// 無い本文は取り込まない。
func TestIngest_VerifyUnknownInstallation(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.api.Installs = map[github.InstallationID]github.Installation{
		7: {ID: 7, AccountID: ownerAccount, Account: "acct-a", AccountType: github.AccountOrganization},
		8: {ID: 8, AccountID: 200, Account: "stranger", AccountType: github.AccountUser},
	}
	opened := func(installation int64, number int) string {
		return prEvent(prFields{Installation: installation, Action: "opened", Number: number, Title: "TM-1", State: "open", Updated: t1})
	}

	e.push(t, "pull_request", opened(7, 1))
	if got, ok := e.repo.Installation(7); !ok || got.Registration != e.reg || got.WorkspaceID != e.ws {
		t.Errorf("owned installation = %+v, %v", got, ok)
	}
	e.pr(t, 1)
	if e.api.CalledInTx {
		t.Error("the installation was read inside a transaction")
	}
	calls := e.api.Calls
	e.push(t, "pull_request", opened(7, 2))
	if e.api.Calls != calls {
		t.Error("a recorded installation was read again")
	}

	e.push(t, "pull_request", opened(8, 3))
	if _, ok := e.repo.Installation(8); ok {
		t.Error("another account's installation was recorded")
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 3); ok {
		t.Error("a pull request of another account's installation was stored")
	}

	// GitHub に無い(この App のインストールでない)なら、試し直さずに取り込まない。
	e.push(t, "pull_request", opened(6, 6))
	if _, ok := e.repo.Installation(6); ok {
		t.Error("an unknown installation was recorded")
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 6); ok {
		t.Error("a pull request of an unknown installation was stored")
	}

	e.api.InstallationErr = errors.New("rate limited")
	e.deliver(t, "fail", "pull_request", opened(9, 4))
	e.drain(t)
	if d := e.state(t, "fail"); d.Attempts != 1 || !d.ProcessedAt.IsZero() || !d.FailedAt.IsZero() {
		t.Errorf("API failure = %+v, want a retry", d)
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 4); ok {
		t.Error("stored a pull request after the API failure")
	}

	calls = e.api.Calls
	e.push(t, "pull_request", prEvent(prFields{Installation: -1, Action: "opened", Number: 5, Title: "TM-1", State: "open", Updated: t1}))
	if _, ok := e.repo.PullRequest(e.ws, 10, 5); ok || e.api.Calls != calls {
		t.Errorf("a delivery without installation was ingested (stored = %v, calls = %d)", ok, e.api.Calls-calls)
	}
}

// 配信のインストールを GitHub で確かめる間に登録が消えたら、インストールを書かずに処理済みにする。
func TestIngest_VerifyAppDeletedDuringCall(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.api.Installs = map[github.InstallationID]github.Installation{
		7: {ID: 7, AccountID: ownerAccount, Account: "acct-a", AccountType: github.AccountOrganization},
	}
	e.api.OnCall = func() {
		if err := e.repo.DeleteApp(context.Background(), e.ws); err != nil {
			t.Fatal(err)
		}
	}
	// 消した登録の未処理の配信は App の削除が消すので、処理済みの印は付かない。drain が失敗せずに数えることを見る。
	e.deliver(t, "d", "pull_request", prEvent(prFields{Installation: 7, Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	if n := e.drain(t); n != 1 {
		t.Fatalf("processed %d, want 1", n)
	}
	if _, ok := e.repo.Installation(7); ok {
		t.Error("recorded an installation of a deleted registration")
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 1); ok {
		t.Error("stored a pull request of a deleted registration")
	}
	if e.api.CalledInTx {
		t.Error("the installation was read inside a transaction")
	}
}

// App の登録が無い(消した)配信は、何もせずに処理済みにする。
func TestIngest_DeletedRegistration(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	gone := github.AppRegistrationID(uuid.New())
	e.deliverFrom(t, gone, "pr", "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	e.deliverFrom(t, gone, "inst", "installation", installationEvent("created", 5, ownerAccount))
	e.deliverFrom(t, gone, "del", "installation", installationEvent("deleted", 1, ownerAccount))
	// ポーリングが App の削除の後に書いた配信も取り込まない。
	e.deliverFrom(t, gone, "poll", appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1", State: "open", Updated: t1}, nil, nil))
	if n := e.drain(t); n != 4 {
		t.Fatalf("processed %d, want 4", n)
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 1); ok {
		t.Error("stored a pull request of a deleted registration")
	}
	if _, ok := e.repo.Installation(5); ok {
		t.Error("recorded an installation of a deleted registration")
	}
	if _, ok := e.repo.Installation(1); !ok {
		t.Error("a deleted registration removed another registration's installation")
	}
	if e.api.Calls != 0 {
		t.Errorf("api calls = %d", e.api.Calls)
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
	e.deliver(t, "noid", "installation", `{"action":"deleted","installation":{"account":{"login":"SECRET"}}}`)
	e.deliver(t, "badpr", "pull_request", `{"action":"opened","installation":SECRET`)
	if n := e.drain(t); n != 0 {
		t.Errorf("processed %d, want 0", n)
	}
	for _, id := range []string{"broken", "noid", "badpr"} {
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
	if _, ok := e.repo.Installation(1); !ok {
		t.Error("a corrupt delivery changed installations")
	}
}

// 掃除は、処理済み・失敗から 7 日を過ぎた配信と、失効した App の登録の intent を消す。未処理の配信は消さない。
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
	if got := e.repo.AppIntents(); len(got) != 1 || got[0].ID != liveApp.ID {
		t.Errorf("app intents after purge = %v, want only the live one", got)
	}
}

// 掃除は、済み・見送りにしてから 30 日を過ぎた自動化の依頼を消す。30 日以内のものと、待ちの依頼は消さない。
func TestIngestor_PurgeAutomation(t *testing.T) {
	e := newIngestEnv(t)
	ctx := context.Background()
	purgeAt := t0.Add(30*24*time.Hour + time.Second)
	enqueue := func(sha string) github.AutomationRequest {
		t.Helper()
		r := github.NewAutomationRequest(workspace.NewID(), github.AutomationRenovateCIFix, github.NewPullRequestID(), sha, t0, t0)
		if err := e.repo.Tx().InTx(ctx, func(ctx context.Context) error { return e.repo.EnqueueAutomation(ctx, r) }); err != nil {
			t.Fatal(err)
		}
		return r
	}
	pending, done, skipped, recent := enqueue("pending"), enqueue("done"), enqueue("skipped"), enqueue("recent")
	for _, r := range []github.AutomationRequest{done.Done(t0), skipped.Skip("見送り", t0), recent.Done(t0.Add(time.Hour))} {
		if err := e.repo.SaveAutomation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.ingestor.Purge(ctx, purgeAt); err != nil {
		t.Fatal(err)
	}
	var kept []github.AutomationRequestID
	for _, r := range e.repo.AutomationRequests() {
		kept = append(kept, r.ID)
	}
	if !slices.Equal(kept, []github.AutomationRequestID{pending.ID, recent.ID}) {
		t.Errorf("automation requests after purge = %v, want pending and recent", kept)
	}
}
