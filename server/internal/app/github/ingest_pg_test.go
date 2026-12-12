package appgithub_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// ingestPG は実 DB で、取り込みとルールの Engine を worker と同じに配線したもの。ワークスペースには既定のステータスと
// 既定のルールが入り、公開プロジェクト TM にリポジトリ 10 を紐づける。
type ingestPG struct {
	gh       *db.GitHubRepository
	outbox   *db.OutboxRepository
	ingestor *appgithub.Ingestor
	engine   *apprule.Engine
	tasks    *apptask.Service
	owner    user.User
	// 手動の紐づけ(links_test.go)が Service を組むためのもの。
	tx         db.Tx
	users      *db.UserRepository
	wsRepo     *db.WorkspaceRepository
	workspaces *appworkspace.Service
	projects   *appproject.Service
	ws         workspace.ID
	reg        github.AppRegistrationID
	p          project.Project
	set        status.Set
}

func newIngestPG(t *testing.T) ingestPG {
	t.Helper()
	if testing.Short() {
		t.Skip("実 DB を使う")
	}
	ctx := context.Background()
	gdb := dbtest.New(t)
	tx := db.Tx{DB: gdb}
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	labelRepo := db.NewLabelRepository(gdb)
	propertyRepo := db.NewPropertyRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	ruleRepo := db.NewRuleRepository(gdb)
	notificationRepo := db.NewNotificationRepository(gdb)
	e := ingestPG{gh: db.NewGitHubRepository(gdb), outbox: db.NewOutboxRepository(gdb)}
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo), apprule.NewSeeder(ruleRepo, tx)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, tx, &apptest.Recorder{})
	notifier := appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: notificationRepo, Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: &apptest.Recorder{}, Now: time.Now,
	})
	e.tasks = apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo, Teams: teamRepo,
		Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Tx: tx, Now: time.Now, Events: &apptest.Recorder{},
		Notifier: notifier, Attachments: attachmenttest.NoopCleaner{}, Occurrences: e.outbox, PullRequests: e.gh,
	})
	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx,
		Events: &apptest.Recorder{}, Now: time.Now, Notifier: notifier, Occurrences: e.outbox, PullRequests: e.gh,
	})
	e.engine = apprule.NewEngine(apprule.EngineDeps{
		Repo: ruleRepo, Tx: tx, Scopes: projects, Tasks: e.tasks, Comments: comments,
		Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Members: wsRepo, Teams: teamRepo, Now: time.Now,
	})
	e.tx, e.users, e.wsRepo, e.workspaces, e.projects = tx, userRepo, wsRepo, workspaces, projects
	e.ingestor = appgithub.NewIngestor(appgithub.IngestDeps{
		Repo: e.gh, Apps: githubtest.Resolver{Apps: e.gh, API: &githubtest.API{}}, Tx: tx, Events: &apptest.Recorder{}, Tasks: e.tasks,
		Scopes: projects, Locks: wsRepo, Now: time.Now,
	})

	s, _ := user.NewAuthSubject("sub-owner")
	n, _ := user.NewDisplayName("owner")
	e.owner = user.Register(s, user.Profile{DisplayName: n}).GrantSystemAdmin()
	if err := userRepo.Save(ctx, e.owner); err != nil {
		t.Fatal(err)
	}
	wn, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, e.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	k, _ := project.NewKey("TM")
	pn, _ := project.NewName("TM")
	v, err := projects.Create(ctx, e.owner.ID, e.ws, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	e.p = v.Project
	e.reg = github.AppRegistrationID(uuid.New())
	a := github.App{
		Registration: e.reg, WorkspaceID: e.ws, AppID: 1, Slug: "your-app",
		Owner: github.Account{ID: 100, Login: "acct-a", Type: github.AccountOrganization},
	}
	if err := e.gh.SaveApp(ctx, a, e.owner.ID, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	in := github.Installation{
		ID: 1, WorkspaceID: e.ws, Registration: e.reg, AccountID: 100, Account: "acct-a", AccountType: github.AccountOrganization,
	}
	if err := e.gh.SaveInstallation(ctx, in); err != nil {
		t.Fatal(err)
	}
	// 2-B のリポジトリの表に書く処理はもう無いので、ここで置く(Task 6 で表ごと消す)。
	repo := github.Repository{ID: 10, FullName: "acct-a/x", URL: "https://github.example/acct-a/x"}
	if err := e.gh.AddRepositories(ctx, 1, []github.Repository{repo}); err != nil {
		t.Fatal(err)
	}
	repo.WorkspaceID, repo.Installation = e.ws, 1
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleAdmin), uuid.UUID(e.p.ID), access.ProjectRoleOwner)
	if err := e.gh.SetProjectRepositories(ctx, ps, []appgithub.ProjectRepository{{Repository: repo, Default: true}}); err != nil {
		t.Fatal(err)
	}
	if e.set, err = statusRepo.LoadSet(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleAdmin)); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e ingestPG) create(t *testing.T, raw string) task.Task {
	t.Helper()
	title, _ := task.NewTitle(raw)
	v, err := e.tasks.Create(context.Background(), e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return v.Task
}

// push は配信を受信の箱に入れ、すべて取り込む。
func (e ingestPG) push(t *testing.T, event, payload string) {
	t.Helper()
	ctx := context.Background()
	seq++
	d := appgithub.Delivery{
		ID: fmt.Sprintf("pg%d", seq), Event: event, Registration: e.reg, Workspace: e.ws, Payload: []byte(payload), ReceivedAt: time.Now(),
	}
	if _, err := e.gh.InsertDelivery(ctx, d); err != nil {
		t.Fatal(err)
	}
	if n, err := e.ingestor.Drain(ctx); err != nil || n != 1 {
		t.Fatalf("drain = %d, %v", n, err)
	}
}

// next は送信箱の未送信の出来事を書いた順に読み、送信済みにして返す。
func (e ingestPG) next(t *testing.T) []occurrence.Occurrence {
	t.Helper()
	ctx := context.Background()
	msgs, err := e.outbox.Unsent(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]occurrence.Occurrence, 0, len(msgs))
	ids := make([]occurrence.ID, 0, len(msgs))
	for _, m := range msgs {
		o, err := db.DecodeOccurrence(m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		out, ids = append(out, o), append(ids, m.ID)
	}
	if err := e.outbox.MarkSent(ctx, ids, time.Now()); err != nil {
		t.Fatal(err)
	}
	return out
}

// rules は送信箱が空になるまで出来事を Engine に流し、流した出来事を返す。
func (e ingestPG) rules(t *testing.T) []occurrence.Occurrence {
	t.Helper()
	all := []occurrence.Occurrence{}
	for range 20 {
		os := e.next(t)
		if len(os) == 0 {
			return all
		}
		for _, o := range os {
			if err := e.engine.Handle(context.Background(), o); err != nil {
				t.Fatalf("Handle(%v): %v", o.Kind, err)
			}
		}
		all = append(all, os...)
	}
	t.Fatal("outbox did not drain")
	return nil
}

func (e ingestPG) category(t *testing.T, id task.ID) status.Category {
	t.Helper()
	v, err := e.tasks.Get(context.Background(), e.owner.ID, e.ws, id)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := e.set.Find(v.Task.StatusID)
	if !ok {
		t.Fatalf("unknown status %v", v.Task.StatusID)
	}
	return s.Category
}

func ofKind(os []occurrence.Occurrence, k occurrence.Kind) []occurrence.Occurrence {
	out := []occurrence.Occurrence{}
	for _, o := range os {
		if o.Kind == k {
			out = append(out, o)
		}
	}
	return out
}

func opened(number int, title string, at time.Time) string {
	return prEvent(prFields{Action: "opened", Number: number, Title: title, SHA: "s", State: "open", Updated: at})
}

func merged(number int, title string, at time.Time) string {
	return prEvent(prFields{Action: "closed", Number: number, Title: title, SHA: "s", State: "closed", Merged: true, Updated: at})
}

// 既定のルール: TM-1 の PR を作るとレビュー待ちの分類に、マージすると完了の分類になる(完了条件 1・2)。
func TestIngest_DefaultRules_OpenToReviewMergeToDone(t *testing.T) {
	e := newIngestPG(t)
	tm1 := e.create(t, "直す")
	e.rules(t)
	now := time.Now().UTC().Truncate(time.Second)

	e.push(t, "pull_request", opened(1, "TM-1 を直す", now))
	os := e.rules(t)
	if got := ofKind(os, occurrence.KindPullRequestOpened); len(got) != 1 || got[0].TaskID != tm1.ID || got[0].Snapshot.PullRequests.Open != 1 {
		t.Fatalf("opened occurrences = %+v", got)
	}
	if c := e.category(t, tm1.ID); c != status.CategoryInReview {
		t.Fatalf("after opened: %v, want in_review", c)
	}

	e.push(t, "pull_request", merged(1, "TM-1 を直す", now.Add(time.Minute)))
	e.rules(t)
	if c := e.category(t, tm1.ID); c != status.CategoryDone {
		t.Fatalf("after merged: %v, want done", c)
	}
}

// PR 2 つが TM-1 に紐づくと、1 つ目のマージでは完了にならず、2 つ目のマージで完了になる。
func TestIngest_TwoPRs_DoneOnSecondMerge(t *testing.T) {
	e := newIngestPG(t)
	tm1 := e.create(t, "直す")
	e.rules(t)
	now := time.Now().UTC().Truncate(time.Second)
	e.push(t, "pull_request", opened(1, "TM-1 a", now))
	e.push(t, "pull_request", opened(2, "TM-1 b", now))
	e.rules(t)

	e.push(t, "pull_request", merged(1, "TM-1 a", now.Add(time.Minute)))
	e.rules(t)
	if c := e.category(t, tm1.ID); c != status.CategoryInReview {
		t.Fatalf("after the first merge: %v, want in_review", c)
	}
	e.push(t, "pull_request", merged(2, "TM-1 b", now.Add(2*time.Minute)))
	e.rules(t)
	if c := e.category(t, tm1.ID); c != status.CategoryDone {
		t.Fatalf("after the second merge: %v, want done", c)
	}
}

// 同じマージを Webhook の配信と poll の配信の両方で取り込んでも、送信箱のマージの出来事は 1 つ。
func TestIngest_DuplicateMergeOneOccurrence(t *testing.T) {
	e := newIngestPG(t)
	e.create(t, "直す")
	e.rules(t)
	now := time.Now().UTC().Truncate(time.Second)
	e.push(t, "pull_request", opened(1, "TM-1", now))
	e.rules(t)
	e.push(t, "pull_request", merged(1, "TM-1", now.Add(time.Minute)))
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1", SHA: "s", State: "closed", Merged: true, Updated: now.Add(time.Minute)}, nil, nil))
	if got := ofKind(e.next(t), occurrence.KindPullRequestMerged); len(got) != 1 {
		t.Errorf("merged occurrences = %d, want 1", len(got))
	}
}

// TM-1 に紐づく PR A のマージを poll、PR B のマージを Webhook の配信として続けて入れて取り込むと、2 つ目のマージの
// 出来事の写しは 2 件ともマージ済み。
func TestIngest_TwoMergesWebhookAndPoll(t *testing.T) {
	e := newIngestPG(t)
	e.create(t, "直す")
	e.rules(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	e.push(t, "pull_request", opened(1, "TM-1 a", now))
	e.push(t, "pull_request", opened(2, "TM-1 b", now))
	e.next(t)

	payloads := []appgithub.Delivery{
		{ID: "poll:a", Event: appgithub.PollEvent, Payload: []byte(pollEvent(t, prFields{Number: 1, Title: "TM-1 a", SHA: "s", State: "closed", Merged: true, Updated: now.Add(time.Minute)}, nil, nil))},
		{ID: "hook:b", Event: "pull_request", Payload: []byte(merged(2, "TM-1 b", now.Add(time.Minute)))},
	}
	for _, d := range payloads {
		d.Registration, d.Workspace, d.ReceivedAt = e.reg, e.ws, time.Now()
		if _, err := e.gh.InsertDelivery(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.ingestor.Drain(ctx); err != nil || n != 2 {
		t.Fatalf("drain = %d, %v", n, err)
	}
	got := ofKind(e.next(t), occurrence.KindPullRequestMerged)
	if len(got) != 2 {
		t.Fatalf("merged occurrences = %+v", got)
	}
	if c := got[0].Snapshot.PullRequests; c.Merged != 1 || c.Open != 1 || c.AllMerged() {
		t.Errorf("first merge counts = %+v", c)
	}
	if c := got[1].Snapshot.PullRequests; c.Merged != 2 || !c.AllMerged() {
		t.Errorf("second merge counts = %+v, want both merged", c)
	}
}

// リポジトリを紐づけた直後のポーリングで、タイトルに TM-1 のある過去のマージ済みの PR を初めて見ても、紐づけだけで
// タスクは完了にならない。
func TestIngest_PastMergedPRDoesNotComplete(t *testing.T) {
	e := newIngestPG(t)
	tm1 := e.create(t, "直す")
	e.rules(t)
	before := e.category(t, tm1.ID)
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1", SHA: "s", State: "closed", Merged: true, Updated: time.Now().UTC()}, nil, nil))
	if got := e.rules(t); len(got) != 0 {
		t.Errorf("occurrences = %+v", got)
	}
	if c := e.category(t, tm1.ID); c != before {
		t.Errorf("category = %v, want %v", c, before)
	}
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleAdmin), uuid.UUID(e.p.ID), access.ProjectRoleOwner)
	if prs, err := e.gh.TaskPullRequests(context.Background(), ps, tm1.ID); err != nil || len(prs) != 1 || !prs[0].PullRequest.State.IsMerged() {
		t.Errorf("linked pull requests = %+v, %v", prs, err)
	}
}

// labeled が先に PR を(変化を出さずに)保存しても、後の opened で TM-1 がレビュー待ちになる。opened の再送では作成の
// 出来事を出さない(作成を知らせた印が DB に残る)。
func TestIngest_LabeledThenOpenedToReview(t *testing.T) {
	e := newIngestPG(t)
	tm1 := e.create(t, "直す")
	e.rules(t)
	now := time.Now().UTC().Truncate(time.Second)

	e.push(t, "pull_request", prEvent(prFields{Action: "labeled", Number: 1, Title: "TM-1 を直す", SHA: "s", State: "open", Updated: now}))
	if got := ofKind(e.rules(t), occurrence.KindPullRequestOpened); len(got) != 0 {
		t.Fatalf("labeled produced opened: %+v", got)
	}
	e.push(t, "pull_request", opened(1, "TM-1 を直す", now))
	if got := ofKind(e.rules(t), occurrence.KindPullRequestOpened); len(got) != 1 || got[0].TaskID != tm1.ID {
		t.Fatalf("opened occurrences = %+v", got)
	}
	if c := e.category(t, tm1.ID); c != status.CategoryInReview {
		t.Fatalf("after opened: %v, want in_review", c)
	}
	e.push(t, "pull_request", opened(1, "TM-1 を直す", now))
	if got := ofKind(e.next(t), occurrence.KindPullRequestOpened); len(got) != 0 {
		t.Errorf("redelivered opened: %+v", got)
	}
}

// リポジトリの紐づけがすべて外れていた間に作られてマージされた PR は、紐づけ直した後の最初のポーリングで初めて
// 見ても出来事を出さない(ポーリングの基準をやり直す)。タスクは完了にならない。
func TestIngest_RebindPollIsBaseline(t *testing.T) {
	e := newIngestPG(t)
	ctx := context.Background()
	tm1 := e.create(t, "直す")
	e.rules(t)
	before := e.category(t, tm1.ID)
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleAdmin), uuid.UUID(e.p.ID), access.ProjectRoleOwner)
	repo := github.Repository{ID: 10, WorkspaceID: e.ws, Installation: 1, FullName: "acct-a/x", URL: "https://github.example/acct-a/x"}

	// 取り込みは今の時刻で準備のできた配信を読むので、ポーリングの時刻は過去にする。
	now := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	api := &githubtest.API{}
	poller := appgithub.NewPoller(e.gh, api, func() time.Time { return now })
	if err := poller.Poll(ctx); err != nil { // 基準線(PR なし)
		t.Fatal(err)
	}
	if err := e.gh.SetProjectRepositories(ctx, ps, nil); err != nil {
		t.Fatal(err)
	}
	// 外れていた間に作られてマージされた PR
	api.Recent = map[github.RepositoryID][]github.PullRequestObservation{10: {{
		Repository: 10, Number: 1, Title: "TM-1 を直す", HeadSHA: "s", URL: "https://github.example/acct-a/x/pull/1",
		State: github.PRStateMerged, CreatedAt: now.Add(time.Minute), UpdatedAt: now.Add(2 * time.Minute),
	}}}
	if err := e.gh.SetProjectRepositories(ctx, ps, []appgithub.ProjectRepository{{Repository: repo, Default: true}}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	if err := poller.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ingestor.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.rules(t); len(got) != 0 {
		t.Errorf("occurrences = %+v", got)
	}
	if c := e.category(t, tm1.ID); c != before {
		t.Errorf("category = %v, want %v", c, before)
	}
	if prs, err := e.gh.TaskPullRequests(ctx, ps, tm1.ID); err != nil || len(prs) != 1 {
		t.Errorf("the polled pull request was not linked: %+v, %v", prs, err)
	}
}
