package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/testcontainers/testcontainers-go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	domainagent "github.com/kukv/relaydesk/server/internal/domain/agent"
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
	w := newWorker(gdb, eventbus.NewRelay(bus, nil), stream, objects, nil)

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
	w := newWorker(gdb, events, nil, objects, &workerGitHub{
		Apps: &githubtest.Apps{API: &githubtest.API{}}, Sealer: box, WebURL: "https://github.example", PublicURL: "https://relaydesk.example",
	})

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

// autofixWorld は、自動修正をオンにしたプロジェクト(連絡先は owner、直すのは bot)の作業リポジトリに、CI が落ちた
// Renovate の PR #42(head は sha-1)を保存し、その依頼 req を積んだ worker の世界(実 DB。GitHub の API は偽物)。
// reg は App の登録(配信を受けるのに使う)。
type autofixWorld struct {
	gdb      *gorm.DB
	w        *worker
	api      *githubtest.API
	gh       *db.GitHubRepository
	reg      github.AppRegistrationID
	objects  appattachment.Storage
	ghConfig *workerGitHub
	owner    user.User
	ws       workspace.ID
	project  project.Project
	bot      domainagent.Agent
	sa       user.ID
	pr       github.PullRequest
	req      github.AutomationRequest
	// autofix は設定の Service、input はオンにした設定の入力(オフにした後にオンに戻すため)。
	autofix *appproject.AutofixService
	input   appproject.AutofixInput
}

func newAutofixWorld(t *testing.T) autofixWorld {
	t.Helper()
	a := newAutofixBase(t)
	now := time.Now().UTC().Truncate(time.Second)
	a.pr = github.PullRequest{
		ID: github.NewPullRequestID(), WorkspaceID: a.ws, Repository: 10, RepositoryName: "your-org/app", Number: 42, Title: "chore(deps): update foo",
		HeadRef: "renovate/foo", HeadSHA: "sha-1", URL: "https://github.example/your-org/app/pull/42", State: github.PRStateOpen,
		Author: github.Author{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true}, UpdatedAt: now, Review: github.ReviewNone,
	}
	if err := a.gh.SavePullRequest(context.Background(), a.pr); err != nil {
		t.Fatal(err)
	}
	a.req = github.NewAutomationRequest(a.ws, github.AutomationRenovateCIFix, a.pr.ID, "sha-1", now, now.Add(-github.FixSettleInterval))
	if err := a.gh.EnqueueAutomation(context.Background(), a.req); err != nil {
		t.Fatal(err)
	}
	return a
}

// newAutofixBase は autofixWorld の、PR と依頼をまだ保存していない世界(App とインストールは記録済み)。
func newAutofixBase(t *testing.T) autofixWorld {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	objects, err := storage.NewS3(config.StorageConfig{Endpoint: "http://localhost:1", PublicEndpoint: "http://localhost:1", Region: "x", Bucket: "x"})
	if err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	api := &githubtest.API{
		Heads: map[int]github.PullRequestHead{42: {Number: 42, State: github.PRStateOpen, HeadSHA: "sha-1", AuthorID: github.RenovateBotID}},
		CheckRunsOf: map[string][]github.CheckRun{
			"sha-1":  {{ID: 7, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"}},
			"main-1": {{ID: 8, Name: "test", Status: "completed", Conclusion: "success", App: "github-actions"}},
		},
		JobsOf: map[int64]github.Job{7: {ID: 7, Steps: 3}},
		Git: &githubtest.Git{
			Repos:    map[string]github.RepoInfo{"your-org/app": {ID: 10, FullName: "your-org/app", DefaultBranch: "main"}},
			Branches: map[string]github.BranchInfo{"your-org/app:main": {Name: "main", HeadSHA: "main-1"}},
		},
	}
	ghConfig := &workerGitHub{
		Apps: &githubtest.Apps{API: api}, Sealer: box, WebURL: "https://github.example", PublicURL: "https://relaydesk.example",
	}
	w := newWorker(gdb, &apptest.Recorder{}, nil, objects, ghConfig)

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
	k, _ := project.NewKey("TM")
	pn, _ := project.NewName("TM")
	pv, err := w.projects.Create(ctx, owner.ID, ws.ID, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	p := pv.Project
	agentRepo := db.NewAgentRepository(gdb)
	an, _ := domainagent.NewName("fixer")
	ad, _ := user.NewDisplayName("Fixer")
	bot := domainagent.Agent{ID: domainagent.NewID(), WorkspaceID: ws.ID, Name: an, DisplayName: ad, Model: domainagent.DefaultModel}
	if err := agentRepo.Create(ctx, bot); err != nil {
		t.Fatal(err)
	}
	ps, err := w.projects.ProjectScope(ctx, owner.ID, ws.ID, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	workRepos := db.NewWorkRepoRepository(gdb)
	wr := project.WorkRepository{ID: project.NewWorkRepositoryID(), ProjectID: p.ID, GitHubRepositoryID: 10, FullName: "your-org/app", InstallationID: 1, Description: "app"}
	if err := workRepos.Create(ctx, ps, wr); err != nil {
		t.Fatal(err)
	}
	tx := db.Tx{DB: gdb}
	autofix := appproject.NewAutofixService(w.projects, db.NewAutofixRepository(gdb), workRepos, w.workspaces, agentRepo, tx)
	input := appproject.AutofixInput{Enabled: true, WorkRepo: wr.ID, Agent: bot.ID, Contact: owner.ID}
	if _, err := autofix.Update(ctx, owner.ID, ws.ID, p.ID, input); err != nil {
		t.Fatal(err)
	}
	sa, err := w.workspaces.ServiceAccount(ctx, ws.ID)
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
	if err := gh.SaveInstallation(ctx, github.Installation{ID: 1, WorkspaceID: ws.ID, Registration: reg, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}); err != nil {
		t.Fatal(err)
	}
	return autofixWorld{
		gdb: gdb, w: w, api: api, gh: gh, reg: reg, objects: objects, ghConfig: ghConfig, owner: owner, ws: ws.ID, project: p, bot: bot, sa: sa,
		autofix: autofix, input: input,
	}
}

// flush は worker の自動修正の依頼の処理を 2 回動かす(2 回目で何も増えないことも確かめられる)。
func (a autofixWorld) flush(t *testing.T) {
	t.Helper()
	for range 2 {
		if err := a.w.autofix.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

// deliverRenovateFailure は、キーの無い Renovate の PR #42(head は sha-1)の opened と、sha-1 の check_suite の失敗を
// Webhook の配信として受信の箱に入れ、worker の取り込みで処理させる。取り込みが保存した PR と、積んだただ 1 件の依頼を返す。
// 依頼は、すぐに処理されるよう、積んだ時刻を github.FixSettleInterval だけ前にずらす。
func (a autofixWorld) deliverRenovateFailure(t *testing.T) (github.PullRequest, github.AutomationRequest) {
	t.Helper()
	ctx := context.Background()
	// 落ちた時刻は、自動修正をオンにした時刻より後でなければ依頼を積まない(秒で切らない)。
	now := time.Now().UTC()
	repo := map[string]any{"id": 10, "full_name": "your-org/app"}
	installation := map[string]any{"id": 1}
	payloads := []struct {
		id, event string
		body      map[string]any
	}{
		{"d-pr", "pull_request", map[string]any{
			"action": "opened", "repository": repo, "installation": installation,
			"pull_request": map[string]any{
				"number": 42, "title": "chore(deps): update foo", "body": "Renovate の説明", "state": "open", "draft": false,
				"merged_at": nil, "created_at": now, "updated_at": now, "html_url": "https://github.example/your-org/app/pull/42",
				"user": map[string]any{"id": github.RenovateBotID, "login": "renovate[bot]", "type": "Bot"},
				"head": map[string]any{"ref": "renovate/foo", "sha": "sha-1"},
			},
		}},
		{"d-suite", "check_suite", map[string]any{
			"action": "completed", "repository": repo, "installation": installation,
			"check_suite": map[string]any{"id": 100, "head_sha": "sha-1", "status": "completed", "conclusion": "failure", "updated_at": now},
		}},
	}
	for _, d := range payloads {
		raw, err := json.Marshal(d.body)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.gh.InsertDelivery(ctx, appgithub.Delivery{
			ID: d.id, Event: d.event, Registration: a.reg, Workspace: a.ws, Payload: raw, ReceivedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := a.w.ingestor.Drain(ctx); err != nil || n != 2 {
		t.Fatalf("drained = %d, %v, want 2", n, err)
	}
	prs, err := a.gh.PullRequestsWithHead(ctx, a.ws, 10, "sha-1")
	if err != nil || len(prs) != 1 || prs[0].Number != 42 || prs[0].Author.ID != github.RenovateBotID {
		t.Fatalf("stored pull requests = %+v, %v", prs, err)
	}
	reqs, err := a.gh.ReadyAutomation(ctx, time.Now(), 10)
	if err != nil || len(reqs) != 1 || !reqs[0].Kind.IsRenovateCIFix() || reqs[0].PullRequest != prs[0].ID || reqs[0].HeadSHA != "sha-1" {
		t.Fatalf("requests = %+v, %v", reqs, err)
	}
	if err := a.gdb.Exec(`UPDATE automation_requests SET created_at = ? WHERE id = ?`,
		reqs[0].CreatedAt.Add(-github.FixSettleInterval), uuid.UUID(reqs[0].ID)).Error; err != nil {
		t.Fatal(err)
	}
	return prs[0], reqs[0]
}

// 通し(実 DB。GitHub の API は偽物): 自動修正をオンにしたプロジェクトの作業リポジトリに、キーの無い Renovate の PR と、その
// head の check_suite の失敗が Webhook で届く。取り込みが PR を保存して依頼を積み、依頼の処理が GitHub で、実際に動いて
// 落ちた Actions のジョブと、main の同じチェックが通っていることを確かめると、サービスアカウントが作ったタスクに PR が人の
// 紐づけ(閉じる種類)で付き、サービスアカウントを依頼者にした自動化の run が立ち、依頼は済みになる。もう一度処理しても
// 何も増えない。
func TestWorker_AutofixEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB を使う")
	}
	ctx := context.Background()
	a := newAutofixBase(t)
	gdb, w, gh, owner, ws, p, bot, sa := a.gdb, a.w, a.gh, a.owner, a.ws, a.project, a.bot, a.sa
	pr, req := a.deliverRenovateFailure(t)
	a.flush(t)
	got, err := gh.FindAutomationForUpdate(ctx, req.ID)
	if err != nil || !got.State.IsDone() {
		t.Fatalf("request = %+v, %v", got, err)
	}
	linked, err := gh.LinkedTaskIDs(ctx, pr.ID)
	if err != nil || len(linked) != 1 || linked[0].Kind != github.LinkCloses || !linked[0].Manual || linked[0].Project != p.ID {
		t.Fatalf("linked = %+v, %v", linked, err)
	}
	v, err := w.tasks.Get(ctx, owner.ID, ws, linked[0].Task)
	if err != nil || v.Task.CreatedBy != sa.Principal() || v.Task.Title.String() != "Renovate の CI を直す: chore(deps): update foo" ||
		v.Task.Body.String() != pr.URL {
		t.Errorf("task = %+v, %v", v.Task, err)
	}
	list, err := w.tasks.ListByProject(ctx, owner.ID, ws, p.ID, apptask.PageRequest{})
	if err != nil || len(list.Items) != 1 {
		t.Errorf("tasks = %d, %v, want 1", len(list.Items), err)
	}
	var runs []struct {
		RequesterID uuid.UUID
		AgentID     uuid.UUID
		Automated   bool
		Mode        string
		Source      string
	}
	if err := gdb.Raw(`SELECT r.requester_id, r.agent_id, r.automated, r.mode, i.source FROM agent_runs r
		JOIN agent_run_inputs i ON i.run_id = r.id WHERE r.task_id = ?`, uuid.UUID(linked[0].Task)).Scan(&runs).Error; err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].RequesterID != uuid.UUID(sa) || runs[0].AgentID != uuid.UUID(bot.ID) || !runs[0].Automated ||
		runs[0].Mode != "edit" || runs[0].Source != "automation" {
		t.Errorf("runs = %+v", runs)
	}
}

// 通し: 落ちた check run の Actions のジョブが動き出していない(ステップも割り当てたランナーも無い)なら、Webhook で届いた
// 失敗の依頼は積まれても見送られ、タスク・紐づけ・run は作らない。
func TestWorker_AutofixSkipsJobThatNeverStarted(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB を使う")
	}
	ctx := context.Background()
	a := newAutofixBase(t)
	a.api.JobsOf[7] = github.Job{ID: 7}
	pr, req := a.deliverRenovateFailure(t)
	a.flush(t)
	got, err := a.gh.FindAutomationForUpdate(ctx, req.ID)
	if err != nil || !got.State.IsSkipped() || got.Reason != "実際に動いて落ちたチェックが無い" {
		t.Fatalf("request = %+v, %v, want skipped as never started", got, err)
	}
	linked, err := a.gh.LinkedTaskIDs(ctx, pr.ID)
	if err != nil || len(linked) != 0 {
		t.Errorf("linked = %+v, %v, want none", linked, err)
	}
	list, err := a.w.tasks.ListByProject(ctx, a.owner.ID, a.ws, a.project.ID, apptask.PageRequest{})
	if err != nil || len(list.Items) != 0 {
		t.Errorf("tasks = %d, %v, want 0", len(list.Items), err)
	}
	var runs int64
	if err := a.gdb.Table("agent_runs").Count(&runs).Error; err != nil || runs != 0 {
		t.Errorf("runs = %d, %v, want 0", runs, err)
	}
}
