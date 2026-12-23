package appgithub_test

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

// linksPG は実 DB の ingestPG に、手動の紐づけの Service と、ワークスペースの Viewer を足したもの。GitHub の API は
// 偽物で、リポジトリ 10(acct-a/x)の PR 5 だけを返す。ワークスペース B には、アカウント acct-b のインストール 2 がある。
type linksPG struct {
	ingestPG
	svc    *appgithub.Service
	api    *githubtest.API
	apps   *githubtest.Apps
	sealer appgithub.Sealer
	viewer user.User
	tk     task.Task
}

// service は repo と tx で、ワークスペースの App の API が e.api になる Service を作る。
func (e linksPG) service(repo appgithub.Repository, tx app.TxRunner) *appgithub.Service {
	return appgithub.NewService(appgithub.Deps{
		Repo: repo, Apps: e.apps, Sealer: e.sealer, Scopes: e.workspaces, Projects: e.projects, Tasks: e.tasks, Tx: tx,
		Events: &apptest.Recorder{}, Now: time.Now,
		Config: appgithub.Settings{WebURL: "https://github.example", PublicURL: "https://relaydesk.example"},
	})
}

// markedTx は、トランザクションの中で呼んだかを API の偽物が見分けられるよう、ctx に印を付ける。
type markedTx struct{ app.TxRunner }

type inTxMark struct{}

func (m markedTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	return m.TxRunner.InTx(ctx, func(ctx context.Context) error { return fn(context.WithValue(ctx, inTxMark{}, true)) })
}

const pr5URL = "https://github.example/acct-a/x/pull/5"

func newLinksPG(t *testing.T) linksPG {
	t.Helper()
	ctx := context.Background()
	e := linksPG{ingestPG: newIngestPG(t)}
	e.api = &githubtest.API{
		Pulls: map[int]github.PullRequestObservation{5: {
			Repository: 10, RepositoryName: "acct-a/x", Number: 5, Title: "直す", Body: "", HeadRef: "fix", HeadSHA: "s5", URL: pr5URL,
			State: github.PRStateOpen, UpdatedAt: time.Now().UTC().Truncate(time.Second),
		}},
		InTx: func(ctx context.Context) bool { return ctx.Value(inTxMark{}) != nil },
	}
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	e.sealer = box
	e.apps = &githubtest.Apps{
		Code: "good", API: e.api,
		App:     github.App{AppID: 2, Slug: "your-app", Owner: github.Account{ID: 100, Login: "acct-a", Type: github.AccountOrganization}},
		Secrets: appgithub.AppSecrets{PrivateKey: testPEM, WebhookSecret: "hook-secret"},
	}
	e.svc = e.service(e.gh, markedTx{e.tx})
	// ワークスペースの App を登録し直す(ingestPG が置いた App を消してから、Service の流れで封じた秘密つきで保存する)。
	if err := e.gh.DeleteApp(ctx, e.ws); err != nil {
		t.Fatal(err)
	}
	u, _, err := e.svc.StartAppManifest(ctx, e.owner.ID, e.ws, appgithub.AppManifestInput{AccountType: github.AccountUser, Name: "your-app"})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteAppManifest(ctx, e.owner.ID, "good", parsed.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
	if err := e.gh.SaveInstallation(ctx, github.Installation{
		ID: 1, WorkspaceID: e.ws, Registration: mustApp(t, e.gh, e.ws).Registration, AccountID: 100, Account: "acct-a", AccountType: github.AccountOrganization,
	}); err != nil {
		t.Fatal(err)
	}

	s, _ := user.NewAuthSubject("sub-viewer")
	n, _ := user.NewDisplayName("viewer")
	e.viewer = user.Register(s, user.Profile{DisplayName: n})
	if err := e.users.Save(ctx, e.viewer); err != nil {
		t.Fatal(err)
	}
	ws, err := e.wsRepo.Find(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleAdmin))
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: e.viewer.ID.Principal(), DisplayName: n, Role: access.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	if err := e.wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}

	wn, _ := workspace.NewName("B")
	b, err := e.workspaces.Create(ctx, e.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	in := github.Installation{ID: 2, WorkspaceID: b.ID, Registration: github.AppRegistrationID(uuid.New()), AccountID: 200, Account: "acct-b", AccountType: github.AccountUser}
	if err := e.gh.SaveInstallation(ctx, in); err != nil {
		t.Fatal(err)
	}
	e.tk = e.create(t, "直す")
	e.next(t)
	return e
}

func mustApp(t *testing.T, gh *db.GitHubRepository, ws workspace.ID) github.App {
	t.Helper()
	a, _, err := gh.FindApp(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// activities はタスクの履歴のうち、プルリクエストの紐づけ・外しの行を返す。
func (e linksPG) prActivities(t *testing.T) []activity.Entry {
	t.Helper()
	allPage, err := e.tasks.Activities(context.Background(), e.owner.ID, e.ws, e.tk.ID, apptask.ActivityPageRequest{})
	all := allPage.Items
	if err != nil {
		t.Fatal(err)
	}
	out := []activity.Entry{}
	for _, a := range all {
		if a.Kind.IsPullRequestLinked() || a.Kind.IsPullRequestUnlinked() {
			out = append(out, a)
		}
	}
	return out
}

// PR はトランザクションの外で API から読み、未保存なら保存する。紐づけと履歴(行為者は人)を書き、PR がレビューを
// 求められる状態なので、タスクに作成の出来事を 1 つ出す。同じ PR をもう一度紐づけると、保存済みの行を使って何もせず
// created が false(出来事も出さない)。
func TestLinkByURL_StoresAndOpens(t *testing.T) {
	e := newLinksPG(t)
	ctx := context.Background()
	v, created, err := e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL+"/files?w=1#top")
	if err != nil {
		t.Fatal(err)
	}
	if !created || v.PullRequest.Number != 5 || v.PullRequest.RepositoryName != "acct-a/x" || v.PullRequest.Title != "直す" || v.CI != github.CINone {
		t.Errorf("view = %+v, created = %v", v, created)
	}
	if e.api.Calls != 1 || e.api.CalledInTx {
		t.Errorf("api calls = %d, in tx = %v", e.api.Calls, e.api.CalledInTx)
	}
	p, err := e.gh.FindPullRequestForUpdate(ctx, e.ws, 10, 5)
	if err != nil || p.WorkspaceID != e.ws || p.ID != v.PullRequest.ID {
		t.Fatalf("stored = %+v, %v", p, err)
	}
	if got := e.next(t); len(got) != 1 || got[0].Kind != occurrence.KindPullRequestOpened || got[0].TaskID != e.tk.ID {
		t.Errorf("occurrences = %+v, want one opened", got)
	}
	if !p.OpenedAnnounced {
		t.Error("OpenedAnnounced was not stored")
	}
	if linked, err := e.gh.LinkedTaskIDs(ctx, p.ID); err != nil || len(linked) != 1 || linked[0].Kind != github.LinkCloses {
		t.Errorf("linked = %+v, %v, want one closes", linked, err)
	}
	acts := e.prActivities(t)
	if len(acts) != 1 || !acts[0].Kind.IsPullRequestLinked() || !acts[0].Actor.Kind.IsUser() || acts[0].Actor.Principal != e.owner.ID.Principal() ||
		acts[0].PullRequest != (activity.PullRequestRef{Repository: "acct-a/x", Number: 5, URL: pr5URL}) {
		t.Errorf("activities = %+v", acts)
	}

	v, created, err = e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL)
	if err != nil || created || v.PullRequest.ID != p.ID {
		t.Errorf("relink = %+v, %v, %v", v, created, err)
	}
	if e.api.Calls != 2 || e.api.CalledInTx {
		t.Errorf("api calls = %d, in tx = %v", e.api.Calls, e.api.CalledInTx)
	}
	if acts := e.prActivities(t); len(acts) != 1 {
		t.Errorf("relink wrote history: %+v", acts)
	}
	if got := e.next(t); len(got) != 0 {
		t.Errorf("relink occurrences = %+v", got)
	}
	list, err := e.svc.TaskPullRequests(ctx, e.owner.ID, e.ws, e.tk.ID)
	if err != nil || len(list) != 1 || list[0].PullRequest.ID != p.ID {
		t.Errorf("task pull requests = %+v, %v", list, err)
	}
}

// ドラフトの PR を手で紐づけても、作成の出来事は出さない。
func TestLinkByURL_DraftDoesNotOpen(t *testing.T) {
	e := newLinksPG(t)
	ctx := context.Background()
	o := e.api.Pulls[5]
	o.Draft = true
	e.api.Pulls[5] = o
	if _, created, err := e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL); err != nil || !created {
		t.Fatalf("link = %v, %v", created, err)
	}
	if got := e.next(t); len(got) != 0 {
		t.Errorf("occurrences = %+v, want none", got)
	}
}

// 手で外すと外した印が書かれ、手で紐づけ直すと印が消える。紐づいていない PR を外すと ErrNotFound。紐づけ直しも
// 新しい紐づけなので、作成の出来事を出す。
func TestLinkByURL_ClearsUnlink(t *testing.T) {
	e := newLinksPG(t)
	ctx := context.Background()
	v, _, err := e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL)
	if err != nil {
		t.Fatal(err)
	}
	id := v.PullRequest.ID
	if err := e.svc.Unlink(ctx, e.owner.ID, e.ws, e.tk.ID, id); err != nil {
		t.Fatal(err)
	}
	if un, err := e.gh.IsUnlinked(ctx, e.tk.ID, id); err != nil || !un {
		t.Fatalf("unlinked = %v, %v", un, err)
	}
	if list, err := e.svc.TaskPullRequests(ctx, e.owner.ID, e.ws, e.tk.ID); err != nil || len(list) != 0 {
		t.Errorf("after unlink = %+v, %v", list, err)
	}
	if err := e.svc.Unlink(ctx, e.owner.ID, e.ws, e.tk.ID, id); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unlink twice: err = %v, want ErrNotFound", err)
	}

	if _, created, err := e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL); err != nil || !created {
		t.Fatalf("relink = %v, %v", created, err)
	}
	if un, err := e.gh.IsUnlinked(ctx, e.tk.ID, id); err != nil || un {
		t.Errorf("unlink mark after relink = %v, %v", un, err)
	}
	acts := e.prActivities(t)
	if len(acts) != 3 || !acts[0].Kind.IsPullRequestLinked() || !acts[1].Kind.IsPullRequestUnlinked() || !acts[2].Kind.IsPullRequestLinked() {
		t.Errorf("activities = %+v", acts)
	}
	if got := e.next(t); len(got) != 2 || got[0].Kind != occurrence.KindPullRequestOpened || got[1].Kind != occurrence.KindPullRequestOpened {
		t.Errorf("occurrences = %+v, want opened for the link and the relink", got)
	}
}

// owner が別のワークスペースのインストールのアカウントの PR は 400 で、API を呼ばない。
func TestLinkByURL_OtherWorkspaceRepo(t *testing.T) {
	e := newLinksPG(t)
	_, _, err := e.svc.LinkByURL(context.Background(), e.owner.ID, e.ws, e.tk.ID, "https://github.example/acct-b/z/pull/5")
	if !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
	if e.api.Calls != 0 {
		t.Errorf("api calls = %d", e.api.Calls)
	}
}

// 形の違う URL と GitHub に無い PR は 400。
func TestLinkByURL_BadURL(t *testing.T) {
	e := newLinksPG(t)
	for _, raw := range []string{
		"https://evil.example/acct-a/x/pull/5",
		"https://github.example/acct-a/x/issues/5",
		"https://github.example/acct-a/x/pull/0",
		"not a url",
		"https://github.example/acct-a/x/pull/6",
	} {
		if _, _, err := e.svc.LinkByURL(context.Background(), e.owner.ID, e.ws, e.tk.ID, raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%q: err = %v, want ErrValidation", raw, err)
		}
	}
	if acts := e.prActivities(t); len(acts) != 0 {
		t.Errorf("activities = %+v", acts)
	}
}

// Viewer は紐づけも外しも 403 で、API を呼ばない。
func TestLinkByURL_ViewerForbidden(t *testing.T) {
	e := newLinksPG(t)
	ctx := context.Background()
	if _, _, err := e.svc.LinkByURL(ctx, e.viewer.ID, e.ws, e.tk.ID, pr5URL); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("link: err = %v, want ErrForbidden", err)
	}
	if e.api.Calls != 0 {
		t.Errorf("api calls = %d", e.api.Calls)
	}
	v, _, err := e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Unlink(ctx, e.viewer.ID, e.ws, e.tk.ID, v.PullRequest.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("unlink: err = %v, want ErrForbidden", err)
	}
	if list, err := e.svc.TaskPullRequests(ctx, e.viewer.ID, e.ws, e.tk.ID); err != nil || len(list) != 1 {
		t.Errorf("viewer reads = %+v, %v", list, err)
	}
}

// racingRepo は、最初の SavePullRequest の直前に、取り込みが同じリポジトリ・番号の PR を別の ID で先に保存した状態を
// 作る(トランザクションの外で書いてコミットする)。
type racingRepo struct {
	*db.GitHubRepository
	pre github.PullRequestID
}

func (r *racingRepo) SavePullRequest(ctx context.Context, p github.PullRequest) error {
	if r.pre == (github.PullRequestID{}) {
		first := p
		first.ID = github.NewPullRequestID()
		if err := r.GitHubRepository.SavePullRequest(context.Background(), first); err != nil {
			return err
		}
		r.pre = first.ID
	}
	return r.GitHubRepository.SavePullRequest(ctx, p)
}

// 手動の紐づけが API から読んだ PR を保存する前に取り込みが同じ PR を保存していたら、トランザクションを開き直して
// 保存済みの行に紐づける。
func TestLinkByURL_SavedConcurrently(t *testing.T) {
	e := newLinksPG(t)
	repo := &racingRepo{GitHubRepository: e.gh}
	svc := e.service(repo, e.tx)
	v, created, err := svc.LinkByURL(context.Background(), e.owner.ID, e.ws, e.tk.ID, pr5URL)
	if err != nil {
		t.Fatal(err)
	}
	if !created || v.PullRequest.ID != repo.pre || e.api.Calls != 1 {
		t.Errorf("view = %+v, created = %v, pre = %v, calls = %d", v.PullRequest, created, repo.pre, e.api.Calls)
	}
	if acts := e.prActivities(t); len(acts) != 1 {
		t.Errorf("activities = %+v", acts)
	}
}

// linkTasks は手動の紐づけのテスト用の TaskLinker。LockShared は、どのワークスペースでもタスクのプロジェクトの
// オーナーのスコープを返す。
type linkTasks struct {
	*githubtest.Tasks
	project uuid.UUID
}

func (l linkTasks) LockShared(_ context.Context, actor user.ID, ws workspace.ID, _ task.ID) (access.ProjectScope, task.Task, error) {
	scope := access.GrantWorkspace(uuid.UUID(ws), actor.Principal(), access.RoleMember)
	return access.GrantProject(scope, l.project, access.ProjectRoleOwner), task.Task{}, nil
}

// URL の owner と大文字小文字だけ違うアカウントのインストールで、トランザクションの外で名前から PR を読んで紐づける。
// owner のインストールが無い・GitHub に無い・リポジトリの ID が分からない PR は 400、App が無いワークスペースでは 404。
func TestLinkByURL_Installation(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	e.register(t)
	a, _, err := e.repo.FindApp(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	e.repo.SeedInstallation(github.Installation{
		ID: 3, WorkspaceID: e.ws, Registration: a.Registration, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization,
	})
	e.api.Pulls = map[int]github.PullRequestObservation{
		5: {Repository: 10, RepositoryName: "your-org/x", Number: 5, Title: "直す", URL: "https://github.example/your-org/x/pull/5", State: github.PRStateOpen, UpdatedAt: t0},
		7: {Number: 7, Title: "base なし", State: github.PRStateOpen, UpdatedAt: t0},
	}
	pid := uuid.New()
	tasks := linkTasks{Tasks: githubtest.NewTasks(e.repo), project: pid}
	tk := tasks.AddTask(project.ID(pid), "TM-1")
	svc := appgithub.NewService(appgithub.Deps{
		Repo: e.repo, Scopes: e.workspaces, Tasks: tasks, Tx: bothTx{e.repo.Tx(), e.wsRepo.Tx()}, Events: &apptest.Recorder{},
		Apps: e.apps, Sealer: e.sealer, Now: func() time.Time { return *e.now },
		Config: appgithub.Settings{WebURL: "https://github.example", PublicURL: "https://relaydesk.example"},
	})

	v, created, err := svc.LinkByURL(ctx, e.admin.ID, e.ws, tk, "https://github.example/Your-Org/x/pull/5")
	if err != nil || !created || v.PullRequest.RepositoryName != "your-org/x" {
		t.Fatalf("link = %+v, %v, %v", v, created, err)
	}
	if want := []string{"3:Your-Org/x#5"}; !slices.Equal(e.api.PullsRead, want) || e.api.CalledInTx {
		t.Errorf("api reads = %v (in tx = %v), want %v outside a transaction", e.api.PullsRead, e.api.CalledInTx, want)
	}
	if p, ok := e.repo.PullRequest(e.ws, 10, 5); !ok || p.ID != v.PullRequest.ID {
		t.Errorf("stored = %+v, %v", p, ok)
	}

	calls := e.api.Calls
	if _, _, err := svc.LinkByURL(ctx, e.admin.ID, e.ws, tk, "https://github.example/stranger/x/pull/5"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("owner without an installation: err = %v, want ErrValidation", err)
	}
	if e.api.Calls != calls {
		t.Error("the API was called for an owner without an installation")
	}
	for _, raw := range []string{"https://github.example/your-org/x/pull/6", "https://github.example/your-org/x/pull/7"} {
		if _, _, err := svc.LinkByURL(ctx, e.admin.ID, e.ws, tk, raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", raw, err)
		}
	}
	if _, _, err := svc.LinkByURL(ctx, e.admin.ID, e.other, tk, "https://github.example/your-org/x/pull/5"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("no app: err = %v, want ErrNotFound", err)
	}
}

// GitHub の API が返した PR の URL が GitHub の PR の URL の形でなければ、保存も紐づけもしない。
func TestLinkByURL_RejectsBadURLFromGitHub(t *testing.T) {
	e := newLinksPG(t)
	ctx := context.Background()
	o := e.api.Pulls[5]
	o.URL = "javascript:alert(1)"
	e.api.Pulls[5] = o
	if _, _, err := e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL); err == nil {
		t.Fatal("linked a pull request with a bad url")
	}
	if _, err := e.gh.FindPullRequestForUpdate(ctx, e.ws, 10, 5); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("stored = %v, want ErrNotFound", err)
	}
	if acts := e.prActivities(t); len(acts) != 0 {
		t.Errorf("activities = %+v", acts)
	}
}

// commentRequests は積まれたコメントの書き直しの依頼を返す(時刻で絞らない)。
func (e linksPG) commentRequests(t *testing.T) []appgithub.CommentRequest {
	t.Helper()
	rs, err := e.gh.ReadyCommentRequests(context.Background(), time.Now().Add(24*time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// finishComments は積まれたコメントの書き直しの依頼をすべて消す。
func (e linksPG) finishComments(t *testing.T) {
	t.Helper()
	for _, r := range e.commentRequests(t) {
		if err := e.gh.FinishCommentRequest(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
}

// readyComments は積まれたコメントの書き直しの依頼のプルリクエストを返す(時刻で絞らない)。
func (e linksPG) readyComments(t *testing.T) []github.PullRequestID {
	t.Helper()
	out := []github.PullRequestID{}
	for _, r := range e.commentRequests(t) {
		out = append(out, r.PullRequest)
	}
	return out
}

// 開いている PR を手で紐づけるとコメントの依頼を積む。コメントのある PR を手で外すと、また積む。
func TestLinkByURL_RequestsComment(t *testing.T) {
	e := newLinksPG(t)
	ctx := context.Background()
	v, _, err := e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL)
	if err != nil {
		t.Fatal(err)
	}
	id := v.PullRequest.ID
	if got := e.readyComments(t); !slices.Equal(got, []github.PullRequestID{id}) {
		t.Fatalf("after link = %v, want %v", got, id)
	}
	e.finishComments(t)
	if err := e.gh.SavePullRequestComment(ctx, id, 9); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Unlink(ctx, e.owner.ID, e.ws, e.tk.ID, id); err != nil {
		t.Fatal(err)
	}
	if got := e.readyComments(t); !slices.Equal(got, []github.PullRequestID{id}) {
		t.Errorf("after unlink = %v, want %v", got, id)
	}
}

// コメントの無い PR を手で外しても、依頼は積まない。
func TestUnlink_NoCommentNoRequest(t *testing.T) {
	e := newLinksPG(t)
	ctx := context.Background()
	v, _, err := e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL)
	if err != nil {
		t.Fatal(err)
	}
	e.finishComments(t)
	if err := e.svc.Unlink(ctx, e.owner.ID, e.ws, e.tk.ID, v.PullRequest.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.readyComments(t); len(got) != 0 {
		t.Errorf("requests = %v, want none", got)
	}
}

// コメントがまだ無い PR でも、依頼が積まれていれば(最初のコメントを書いている最中かもしれない)、手で外すと依頼を
// 今に戻す。
func TestUnlink_TouchesPendingRequest(t *testing.T) {
	e := newLinksPG(t)
	ctx := context.Background()
	v, _, err := e.svc.LinkByURL(ctx, e.owner.ID, e.ws, e.tk.ID, pr5URL)
	if err != nil {
		t.Fatal(err)
	}
	rs := e.commentRequests(t)
	if len(rs) != 1 {
		t.Fatalf("requests = %+v", rs)
	}
	later := time.Now().Add(time.Hour)
	if err := e.gh.RetryCommentRequest(ctx, rs[0], 3, later); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Unlink(ctx, e.owner.ID, e.ws, e.tk.ID, v.PullRequest.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.commentRequests(t); len(got) != 1 || got[0].Attempts != 0 || !got[0].NextAttemptAt.Before(later) {
		t.Errorf("requests = %+v, want touched to attempts 0 and now", got)
	}
}

// LinkStored は保存済みの PR を、GitHub を呼ばずに人の行為者で閉じる種類で紐づける。作成をもう知らせた(Webhook の
// opened で保存した)キー無しの PR でも、新しく紐づいたタスクには作成の出来事を出す。2 回目は何もしない。保存の無い PR は
// ErrNotFound。
func TestLinkStored_LinksStoredPullRequest(t *testing.T) {
	e := newLinksPG(t)
	ctx := context.Background()
	p, _ := github.NewPullRequest(e.ws, e.api.Pulls[5], true)
	if !p.OpenedAnnounced {
		t.Fatal("fixture should be announced")
	}
	if err := e.tx.InTx(ctx, func(ctx context.Context) error { return e.gh.SavePullRequest(ctx, p) }); err != nil {
		t.Fatal(err)
	}
	created, err := e.svc.LinkStored(ctx, e.owner.ID, e.ws, e.tk.ID, 10, 5)
	if err != nil || !created {
		t.Fatalf("link stored = %v, %v", created, err)
	}
	if e.api.Calls != 0 {
		t.Errorf("api calls = %d, want none", e.api.Calls)
	}
	linked, err := e.gh.LinkedTaskIDs(ctx, p.ID)
	if err != nil || len(linked) != 1 || linked[0].Task != e.tk.ID || linked[0].Kind != github.LinkCloses || !linked[0].Manual {
		t.Errorf("linked = %+v, %v, want one manual closes", linked, err)
	}
	if got := e.next(t); len(got) != 1 || got[0].Kind != occurrence.KindPullRequestOpened || got[0].TaskID != e.tk.ID {
		t.Errorf("occurrences = %+v, want one opened", got)
	}
	if acts := e.prActivities(t); len(acts) != 1 || acts[0].Actor.Principal != e.owner.ID.Principal() {
		t.Errorf("activities = %+v", acts)
	}
	if created, err := e.svc.LinkStored(ctx, e.owner.ID, e.ws, e.tk.ID, 10, 5); err != nil || created {
		t.Errorf("link again = %v, %v", created, err)
	}
	if _, err := e.svc.LinkStored(ctx, e.owner.ID, e.ws, e.tk.ID, 10, 6); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown pull request err = %v, want ErrNotFound", err)
	}
}
