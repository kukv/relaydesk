package main

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/testcontainers/testcontainers-go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
	"github.com/kukv/relaydesk/server/internal/infra/eventbus"
	"github.com/kukv/relaydesk/server/internal/infra/sandbox"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
	"github.com/kukv/relaydesk/server/internal/infra/storage"
)

// compose.yml の nats と同じイメージ。
const natsImage = "nats:2.15.3-alpine@sha256:558394a23dd3c36f2d3a64b51865fd09908010e80a542cea5e75c2af543ed62a"

// worker の配線(送信箱の中継・Consume・Handle)を実 DB と実 NATS で起こし、人の Update で親を Cancel にすると、
// 子が Cancel になり、SSE の合図(relaydesk.events)に子の task.changed が届く。
func TestWorker_EndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB と実 NATS を使う")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	gdb := dbtest.New(t)
	ctr, err := tcnats.Run(ctx, natsImage, testcontainers.WithCmd("-DV", "-js"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })
	url, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bus, err := eventbus.Open(url)
	if err != nil {
		t.Fatal(err)
	}
	defer closeEventBus(bus)
	stream, err := eventbus.OpenOccurrenceStream(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	objects, err := storage.NewS3(config.StorageConfig{Endpoint: "http://localhost:1", PublicEndpoint: "http://localhost:1", Region: "x", Bucket: "x"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := newWorker(gdb, eventbus.NewRelay(bus, nil), stream, objects, nil, config.AnthropicConfig{}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 準備: 既定のルールが入ったワークスペースに、親と子を作る。
	userRepo := db.NewUserRepository(gdb)
	s, _ := user.NewAuthSubject("sub-owner")
	n, _ := user.NewDisplayName("owner")
	owner := user.Register(s, user.Profile{DisplayName: n}).GrantSystemAdmin()
	if err := userRepo.Save(ctx, owner); err != nil {
		t.Fatal(err)
	}
	wn, _ := workspace.NewName("A")
	ws, err := w.workspaces.Create(ctx, owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	k, _ := project.NewKey("TM")
	pn, _ := project.NewName("TM")
	pv, err := w.projects.Create(ctx, owner.ID, ws.ID, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	newTask := func(raw string, parent task.ID, hasParent bool) task.Task {
		title, _ := task.NewTitle(raw)
		v, err := w.tasks.Create(ctx, owner.ID, ws.ID, pv.Project.ID, apptask.NewTask{Title: title, Parent: parent, HasParent: hasParent})
		if err != nil {
			t.Fatal(err)
		}
		return v.Task
	}
	parent := newTask("親", task.ID{}, false)
	child := newTask("子", parent.ID, true)
	set, err := db.NewStatusRepository(gdb).LoadSet(ctx, access.GrantWorkspace(uuid.UUID(ws.ID), owner.ID.Principal(), access.RoleAdmin))
	if err != nil {
		t.Fatal(err)
	}
	var canceled status.Status
	for _, st := range set.Statuses {
		if st.Name.String() == "Cancel" {
			canceled = st
		}
	}

	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	sub, err := nc.SubscribeSync(eventbus.Topic)
	if err != nil {
		t.Fatal(err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}

	wctx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- w.run(wctx) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("worker: %v", err)
		}
	}()

	patch := apptask.Patch{}
	patch.Status, patch.SetStatus = canceled.ID, true
	if _, err := w.tasks.Update(ctx, owner.ID, ws.ID, parent.ID, patch); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		v, err := w.tasks.Get(ctx, owner.ID, ws.ID, child.ID)
		if err != nil {
			t.Fatal(err)
		}
		if v.Task.StatusID == canceled.ID {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child was not canceled within 10s")
		}
		time.Sleep(100 * time.Millisecond)
	}
	for {
		msg, err := sub.NextMsg(time.Until(deadline))
		if err != nil {
			t.Fatalf("no task.changed for the child: %v", err)
		}
		var ev struct {
			Type string    `json:"type"`
			Task uuid.UUID `json:"task"`
		}
		if err := json.Unmarshal(msg.Data, &ev); err == nil && ev.Type == "task.changed" && ev.Task == uuid.UUID(child.ID) {
			break
		}
	}
}

// GitHub が有効な worker は、取り込みのループで受信の箱の配信を処理済みにする(実 DB。NATS は使わない)。App の持ち主の
// installation の created を取り込むと、インストールが記録される。
func TestWorker_IngestsDeliveries(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB を使う")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	gdb := dbtest.New(t)
	objects, err := storage.NewS3(config.StorageConfig{Endpoint: "http://localhost:1", PublicEndpoint: "http://localhost:1", Region: "x", Bucket: "x"})
	if err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	events := &apptest.Recorder{}
	w, err := newWorker(gdb, events, nil, objects, &workerGitHub{
		Apps: &githubtest.Apps{API: &githubtest.API{}}, Sealer: box, WebURL: "https://github.example", PublicURL: "https://relaydesk.example",
	}, config.AnthropicConfig{}, nil)
	if err != nil {
		t.Fatal(err)
	}

	s, _ := user.NewAuthSubject("sub-owner")
	n, _ := user.NewDisplayName("owner")
	owner := user.Register(s, user.Profile{DisplayName: n}).GrantSystemAdmin()
	if err := db.NewUserRepository(gdb).Save(ctx, owner); err != nil {
		t.Fatal(err)
	}
	wn, _ := workspace.NewName("A")
	ws, err := w.workspaces.Create(ctx, owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	gh := db.NewGitHubRepository(gdb)
	reg, err := github.NewAppRegistrationID()
	if err != nil {
		t.Fatal(err)
	}
	aad := uuid.UUID(reg)
	sealed, err := box.Seal([]byte(`{"private_key":"k","webhook_secret":"w"}`), aad[:])
	if err != nil {
		t.Fatal(err)
	}
	a := github.App{Registration: reg, WorkspaceID: ws.ID, AppID: 1, Slug: "your-app", Purpose: github.PurposeImplementer, Owner: github.Account{ID: 9, Login: "your-org", Type: github.AccountOrganization}}
	if err := gh.SaveApp(ctx, a, owner.ID, sealed); err != nil {
		t.Fatal(err)
	}
	payload := `{"action":"created","installation":{"id":1,"account":{"id":9,"login":"your-org","type":"Organization"}}}`
	if _, err := gh.InsertDelivery(ctx, appgithub.Delivery{
		ID: "d1", Event: "installation", Registration: reg, Workspace: ws.ID, Payload: []byte(payload), ReceivedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	wctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.ingest(wctx); close(done) }()
	defer func() { stop(); <-done }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		var processed bool
		if err := gdb.Raw("SELECT processed_at IS NOT NULL FROM github_deliveries WHERE id = ?", "d1").Scan(&processed).Error; err != nil {
			t.Fatal(err)
		}
		if processed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delivery was not processed within 10s")
		}
		time.Sleep(100 * time.Millisecond)
	}
	in, err := gh.FindInstallation(ctx, reg, 1)
	if err != nil || in.WorkspaceID != ws.ID || in.Account != "your-org" {
		t.Errorf("installation = %+v, %v", in, err)
	}
	// GitHub 連携が有効なら、ポーリングも配線する。
	if w.poller == nil {
		t.Error("poller is not wired while the GitHub integration is enabled")
	}
}

// run のループは WIF の設定(ルール ID と組織 ID)があるときだけ作る。あるのにトークンのファイルのパスが無ければ、
// ANTHROPIC_IDENTITY_TOKEN_FILE を名指しするエラーで起動を止める。
func TestAgentRunsEnabled(t *testing.T) {
	full := config.AnthropicConfig{
		FederationRuleID: "fdrl_example", OrganizationID: "org-example", IdentityTokenFile: "/var/run/example/token",
	}
	t.Run("disabled", func(t *testing.T) {
		if ok, err := agentRunsEnabled(config.AnthropicConfig{}); ok || err != nil {
			t.Errorf("agentRunsEnabled = %v, %v, want false, nil", ok, err)
		}
	})
	t.Run("enabled", func(t *testing.T) {
		if ok, err := agentRunsEnabled(full); !ok || err != nil {
			t.Errorf("agentRunsEnabled = %v, %v, want true, nil", ok, err)
		}
	})
	t.Run("no token file", func(t *testing.T) {
		cfg := full
		cfg.IdentityTokenFile = ""
		ok, err := agentRunsEnabled(cfg)
		if ok || err == nil || !strings.Contains(err.Error(), "ANTHROPIC_IDENTITY_TOKEN_FILE") {
			t.Errorf("agentRunsEnabled = %v, %v, want an error naming ANTHROPIC_IDENTITY_TOKEN_FILE", ok, err)
		}
	})
}

// testAnthropic はエージェントの run を進める WIF の設定(作るだけで、トークンのファイルは読まない)。
var testAnthropic = config.AnthropicConfig{
	FederationRuleID: "fdrl_example", OrganizationID: "org-example", IdentityTokenFile: "/var/run/example/token",
}

// testGitHub は worker の GitHub 連携の設定(App は呼ばない)。
func testGitHub(t *testing.T) *workerGitHub {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &workerGitHub{
		Apps: &githubtest.Apps{API: &githubtest.API{}}, Sealer: box, WebURL: "https://github.example", PublicURL: "https://relaydesk.example",
	}
}

func toolNames(w *worker) []string {
	var names []string
	for _, s := range w.agentTools.Specs() {
		names = append(names, s.Name)
	}
	return names
}

// SANDBOX_NAMESPACE が無ければ、エージェントの道具はタスクとコメントの 5 つだけで、作業場所の掃除もしない。
func TestWorker_SandboxDisabledWithoutNamespace(t *testing.T) {
	w, err := newWorker(nil, &apptest.Recorder{}, nil, nil, testGitHub(t), testAnthropic, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(w); len(got) != 5 {
		t.Errorf("tools = %v, want the 5 task and comment tools", got)
	}
	if w.sweeper != nil {
		t.Error("sweeper is wired without a sandbox")
	}
}

// 作業場所があれば、コードの道具(clone・push・PR の作成など)を渡し、作業場所の掃除も配線する。
func TestWorker_SandboxEnabled(t *testing.T) {
	sb := &workerSandbox{
		Sandbox: sandbox.New(fake.NewClientset(), &rest.Config{}, "relaydesk-sandbox"), DefaultImage: "registry.example/sandbox:1",
	}
	w, err := newWorker(nil, &apptest.Recorder{}, nil, nil, testGitHub(t), testAnthropic, sb)
	if err != nil {
		t.Fatal(err)
	}
	got := toolNames(w)
	for _, name := range []string{"clone_repository", "push_branch", "create_pull_request"} {
		if !slices.Contains(got, name) {
			t.Errorf("tools = %v, want %s", got, name)
		}
	}
	if w.sweeper == nil {
		t.Error("sweeper is not wired with a sandbox")
	}
}

// 作業場所の道具は GitHub の App で clone・push するので、GitHub 連携が無いのに作業場所があれば起動を止める。
func TestWorker_SandboxRequiresGitHub(t *testing.T) {
	sb := &workerSandbox{Sandbox: sandbox.New(fake.NewClientset(), &rest.Config{}, "relaydesk-sandbox"), DefaultImage: "x"}
	_, err := newWorker(nil, &apptest.Recorder{}, nil, nil, nil, testAnthropic, sb)
	if err == nil || !strings.Contains(err.Error(), "SANDBOX_NAMESPACE") {
		t.Errorf("err = %v, want an error naming SANDBOX_NAMESPACE", err)
	}
}

// recordingWatcher は見回りの呼び出しを、呼ばれた順に残す。
type recordingWatcher struct{ calls []string }

func (r *recordingWatcher) WatchCI(context.Context)    { r.calls = append(r.calls, "ci") }
func (r *recordingWatcher) WatchFlows(context.Context) { r.calls = append(r.calls, "flows") }

// run のループは、リーダーになった最初の回に CI 待ちの run・レビューの流れの順に見回り、30 秒たつまではまた見回らない。
func TestWorker_AgentRunTickWatches(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB を使う")
	}
	w, err := newWorker(dbtest.New(t), &apptest.Recorder{}, nil, nil, testGitHub(t), testAnthropic, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w.watcher == nil {
		t.Fatal("watcher is not wired")
	}
	rec := &recordingWatcher{}
	w.watcher = rec
	tick := w.agentRunTick()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tick(ctx)
	tick(ctx)
	if want := []string{"ci", "flows"}; !slices.Equal(rec.calls, want) {
		t.Errorf("calls = %v, want %v", rec.calls, want)
	}
	next, cancelNext := context.WithCancel(context.Background())
	defer cancelNext()
	tick(next)
	if want := []string{"ci", "flows", "ci", "flows"}; !slices.Equal(rec.calls, want) {
		t.Errorf("after a new lease: calls = %v, want %v", rec.calls, want)
	}
}
