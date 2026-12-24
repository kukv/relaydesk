package appgithub_test

import (
	"context"
	"errors"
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
	"github.com/kukv/relaydesk/server/internal/domain"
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
// 既定のルール、App(持ち主 acct-a)とそのインストール 1、公開プロジェクト TM が入る。
type ingestPG struct {
	gh       *db.GitHubRepository
	api      *githubtest.API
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
	e := ingestPG{gh: db.NewGitHubRepository(gdb), api: &githubtest.API{}, outbox: db.NewOutboxRepository(gdb)}
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo), apprule.NewSeeder(ruleRepo, tx)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, db.NewAgentRepository(gdb), tx, &apptest.Recorder{})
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
		Repo: e.gh, Apps: githubtest.Resolver{Apps: e.gh, API: e.api}, Tx: tx, Events: &apptest.Recorder{}, Tasks: e.tasks,
		Scopes: projects, Locks: wsRepo, Now: time.Now, WebURL: "https://github.example",
		Autofix:  appproject.NewAutofixService(projects, db.NewAutofixRepository(gdb), db.NewWorkRepoRepository(gdb), workspaces, db.NewAgentRepository(gdb), tx),
		KeyLinks: appproject.NewWorkRepoService(projects, db.NewWorkRepoRepository(gdb), nil, tx),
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
		Registration: e.reg, WorkspaceID: e.ws, AppID: 1, Slug: "your-app", Purpose: github.PurposeImplementer,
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
	e.pushTo(t, e.reg, e.ws, event, payload)
}

// pushTo は登録 reg(ワークスペース ws)の配信を受信の箱に入れ、すべて取り込む。
func (e ingestPG) pushTo(t *testing.T, reg github.AppRegistrationID, ws workspace.ID, event, payload string) {
	t.Helper()
	ctx := context.Background()
	seq++
	d := appgithub.Delivery{
		ID: fmt.Sprintf("pg%d", seq), Event: event, Registration: reg, Workspace: ws, Payload: []byte(payload), ReceivedAt: time.Now(),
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

// 初めてのポーリング(基準線)で、タイトルに TM-1 のある過去のマージ済みの PR を初めて見ても、保存と紐づけだけで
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

// pgSite は 1 つのワークスペースの App・インストール・プロジェクト WEB と、そのタスク WEB-2。
type pgSite struct {
	ws    workspace.ID
	reg   github.AppRegistrationID
	web   project.ID
	web2  task.ID
	scope access.ProjectScope
}

// site は、ワークスペース ws に App(持ち主 acct-a)とインストール installation を置き、プロジェクト WEB とタスク
// WEB-1・WEB-2 を作る。ws がゼロ値なら新しいワークスペースを作る。
func (e ingestPG) site(t *testing.T, ws workspace.ID, reg github.AppRegistrationID, installation github.InstallationID) pgSite {
	t.Helper()
	ctx := context.Background()
	if ws == (workspace.ID{}) {
		wn, _ := workspace.NewName("B")
		w, err := e.workspaces.Create(ctx, e.owner.ID, wn, workspace.Description{})
		if err != nil {
			t.Fatal(err)
		}
		ws = w.ID
		a := github.App{
			Registration: reg, WorkspaceID: ws, AppID: int64(installation), Slug: "your-app-b", Purpose: github.PurposeImplementer,
			Owner: github.Account{ID: 100, Login: "acct-a", Type: github.AccountOrganization},
		}
		if err := e.gh.SaveApp(ctx, a, e.owner.ID, []byte("sealed")); err != nil {
			t.Fatal(err)
		}
		in := github.Installation{
			ID: installation, WorkspaceID: ws, Registration: reg, AccountID: 100, Account: "acct-a", AccountType: github.AccountOrganization,
		}
		if err := e.gh.SaveInstallation(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	k, _ := project.NewKey("WEB")
	pn, _ := project.NewName("WEB")
	v, err := e.projects.Create(ctx, e.owner.ID, ws, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	out := pgSite{ws: ws, reg: reg, web: v.Project.ID}
	for _, raw := range []string{"1", "2"} {
		title, _ := task.NewTitle(raw)
		tv, err := e.tasks.Create(ctx, e.owner.ID, ws, v.Project.ID, apptask.NewTask{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		out.web2 = tv.Task.ID
	}
	out.scope = access.GrantProject(access.GrantWorkspace(uuid.UUID(ws), e.owner.ID.Principal(), access.RoleAdmin), uuid.UUID(v.Project.ID), access.ProjectRoleOwner)
	return out
}

// linked はタスク id に紐づいたプルリクエストを返す。
func (e ingestPG) linked(t *testing.T, s pgSite, id task.ID) []appgithub.PullRequestView {
	t.Helper()
	prs, err := e.gh.TaskPullRequests(context.Background(), s.scope, id)
	if err != nil {
		t.Fatal(err)
	}
	return prs
}

// 同じリポジトリに 2 つのワークスペースの App があり、同じ pull_request の本文が両方の登録に届くと、PR の行は
// ワークスペースごとに 1 つずつで、各ワークスペースの WEB-2 にだけ紐づき、出来事も各ワークスペースに 1 つずつ出る。
// 一方で手で外しても、他方の紐づけは残る(Review Focus 1)。
func TestIngest_TwoWorkspacesSameRepository(t *testing.T) {
	e := newIngestPG(t)
	ctx := context.Background()
	w1 := e.site(t, e.ws, e.reg, 1)
	w2 := e.site(t, workspace.ID{}, github.AppRegistrationID(uuid.New()), 2)
	e.rules(t)
	now := time.Now().UTC().Truncate(time.Second)
	body := func(installation int64, action string, at time.Time) string {
		return prEvent(prFields{Installation: installation, Action: action, Number: 5, Title: "WEB-2 fix", SHA: "s", State: "open", Updated: at})
	}

	e.pushTo(t, w1.reg, w1.ws, "pull_request", body(1, "opened", now))
	e.pushTo(t, w2.reg, w2.ws, "pull_request", body(2, "opened", now))

	p1, err := e.gh.FindPullRequestForUpdate(ctx, w1.ws, 10, 5)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := e.gh.FindPullRequestForUpdate(ctx, w2.ws, 10, 5)
	if err != nil {
		t.Fatal(err)
	}
	if p1.ID == p2.ID || p1.RepositoryName != "acct-a/x" {
		t.Fatalf("rows = %+v / %+v, want one row per workspace", p1, p2)
	}
	if got := e.linked(t, w1, w1.web2); len(got) != 1 || got[0].PullRequest.ID != p1.ID {
		t.Errorf("W1 WEB-2 = %+v, want only the W1 row", got)
	}
	if got := e.linked(t, w2, w2.web2); len(got) != 1 || got[0].PullRequest.ID != p2.ID {
		t.Errorf("W2 WEB-2 = %+v, want only the W2 row", got)
	}
	got := ofKind(e.next(t), occurrence.KindPullRequestOpened)
	per := map[workspace.ID][]task.ID{}
	for _, o := range got {
		per[o.WorkspaceID] = append(per[o.WorkspaceID], o.TaskID)
	}
	if len(got) != 2 || len(per[w1.ws]) != 1 || per[w1.ws][0] != w1.web2 || len(per[w2.ws]) != 1 || per[w2.ws][0] != w2.web2 {
		t.Errorf("opened occurrences = %+v, want one per workspace", got)
	}

	if removed, err := e.gh.Unlink(ctx, w1.scope, w1.web2, p1.ID); err != nil || !removed {
		t.Fatalf("unlink in W1 = %v, %v", removed, err)
	}
	e.pushTo(t, w1.reg, w1.ws, "pull_request", body(1, "edited", now.Add(time.Minute)))
	e.pushTo(t, w2.reg, w2.ws, "pull_request", body(2, "edited", now.Add(time.Minute)))
	if got := e.linked(t, w1, w1.web2); len(got) != 0 {
		t.Errorf("W1 WEB-2 was relinked: %+v", got)
	}
	if got := e.linked(t, w2, w2.web2); len(got) != 1 || got[0].PullRequest.ID != p2.ID {
		t.Errorf("W2 WEB-2 = %+v, want the link kept", got)
	}
}

// キーの無い PR の opened では何も保存しない。後で edited でタイトルに WEB-2 を足すと、保存して紐づけ、WEB-2 に作成の
// 出来事を 1 つ出す(後から付けたキーでもルールを動かす)。
func TestIngest_KeylessPullRequest(t *testing.T) {
	e := newIngestPG(t)
	ctx := context.Background()
	w := e.site(t, e.ws, e.reg, 1)
	e.rules(t)
	now := time.Now().UTC().Truncate(time.Second)

	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 5, Title: "fix", SHA: "s", State: "open", Updated: now}))
	if _, err := e.gh.FindPullRequestForUpdate(ctx, e.ws, 10, 5); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("a keyless pull request was stored: %v", err)
	}

	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 5, Title: "WEB-2 fix", SHA: "s", State: "open", Updated: now.Add(time.Minute)}))
	if got := e.linked(t, w, w.web2); len(got) != 1 || got[0].PullRequest.Number != 5 {
		t.Errorf("WEB-2 = %+v, want the pull request linked", got)
	}
	if got := e.next(t); len(got) != 1 || got[0].Kind != occurrence.KindPullRequestOpened || got[0].TaskID != w.web2 {
		t.Errorf("occurrences = %+v, want one opened for WEB-2", got)
	}
}

// 書き込み権限の無い作者が、PR に非公開のプロジェクトのキーを書いても、タスクは動かず、PR も紐づけもコメントの依頼も
// 残らない。書き込める作者なら、既定のルールでレビュー待ちになる。
func TestIngest_PrivateProjectNeedsWriter(t *testing.T) {
	e := newIngestPG(t)
	ctx := context.Background()
	k, _ := project.NewKey("SEC")
	n, _ := project.NewName("SEC")
	v, err := e.projects.Create(ctx, e.owner.ID, e.ws, k, n, project.Description{}, calendar.Period{}, project.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	title, _ := task.NewTitle("秘密")
	created, err := e.tasks.Create(ctx, e.owner.ID, e.ws, v.Project.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	sec1 := created.Task.ID
	e.rules(t)
	before := e.category(t, sec1)
	e.api.Collaborators = map[string]github.Collaborator{"alice": {UserID: writerID, Permission: github.RepositoryPermissionAdmin}}
	now := time.Now().UTC().Truncate(time.Second)
	open := func(number int, user map[string]any) string {
		return prEvent(prFields{Action: "opened", Number: number, Title: "SEC-1", SHA: "s", State: "open", Updated: now, User: user})
	}

	e.push(t, "pull_request", open(1, outsiderUser))
	if got := e.rules(t); len(got) != 0 {
		t.Errorf("occurrences = %+v, want none", got)
	}
	if c := e.category(t, sec1); c != before {
		t.Errorf("category = %v, want %v", c, before)
	}
	if nums, err := e.gh.StoredPullRequestNumbers(ctx, e.ws, 10); err != nil || len(nums) != 0 {
		t.Errorf("stored = %v, %v; want none", nums, err)
	}
	if reqs, err := e.gh.ReadyCommentRequests(ctx, time.Now().Add(time.Hour), 10); err != nil || len(reqs) != 0 {
		t.Errorf("comment requests = %+v, %v; want none", reqs, err)
	}

	e.push(t, "pull_request", open(2, writerUser))
	e.rules(t)
	if c := e.category(t, sec1); c != status.CategoryInReview {
		t.Errorf("after the writer's pull request: %v, want in_review", c)
	}
}
