package db_test

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

type githubFixture struct {
	taskFixture
	gh *db.GitHubRepository
}

func newGitHubFixture(t *testing.T) githubFixture {
	t.Helper()
	f := githubFixture{taskFixture: newTaskFixture(t)}
	f.gh = db.NewGitHubRepository(f.gdb)
	return f
}

func wsID(s access.WorkspaceScope) workspace.ID { return workspace.ID(s.WorkspaceID()) }

func ghRepo(id int64, name string) github.Repository {
	return github.Repository{ID: github.RepositoryID(id), FullName: name, URL: "https://example.com/" + name}
}

func (f githubFixture) bind(t *testing.T, ws access.WorkspaceScope, inst int64, repos ...github.Repository) {
	t.Helper()
	in := github.Installation{ID: github.InstallationID(inst), WorkspaceID: wsID(ws), Account: "acct", AccountType: github.AccountOrganization}
	if err := f.gh.BindInstallation(context.Background(), in, repos); err != nil {
		t.Fatal(err)
	}
}

var ghT0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func (f githubFixture) savePR(t *testing.T, ws access.WorkspaceScope, repo int64, number int, state github.PRState, draft bool, sha string) github.PullRequest {
	t.Helper()
	p := github.PullRequest{
		ID: github.NewPullRequestID(), WorkspaceID: wsID(ws), Repository: github.RepositoryID(repo), Number: number,
		Title: "PR", HeadRef: "feature", HeadSHA: sha, URL: "https://example.com/pr", State: state, Draft: draft,
		UpdatedAt: ghT0, Review: github.ReviewNone,
	}
	if err := f.gh.SavePullRequest(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f githubFixture) link(t *testing.T, tk task.Task, pr github.PullRequest) {
	t.Helper()
	if _, err := f.gh.Link(context.Background(), tk.WorkspaceID, tk.ID, pr.ID, activity.ActorGitHub); err != nil {
		t.Fatal(err)
	}
}

func repoNames(rs []github.Repository) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.FullName)
	}
	return out
}

// 結ぶとリポジトリが入る。同じワークスペースで結び直すとリポジトリが差分で入れ替わる(名前の変更も写る)。別の
// ワークスペースで結ぶと ErrConflict で、元のワークスペースのリポジトリは変わらない。
func TestGitHubRepo_BindInstallation(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"), ghRepo(11, "o/b"))
	got, err := f.gh.WorkspaceRepositories(ctx, f.a)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(repoNames(got), []string{"o/a", "o/b"}) {
		t.Fatalf("repos = %v", repoNames(got))
	}
	if got[0].WorkspaceID != wsID(f.a) || got[0].Installation != 1 {
		t.Errorf("repo = %+v, want workspace A and installation 1", got[0])
	}
	ps := ownerScope(f.pub, f.a)
	if err := f.gh.SetProjectRepositories(ctx, ps, []appgithub.ProjectRepository{{Repository: ghRepo(10, "o/a")}, {Repository: ghRepo(11, "o/b")}}); err != nil {
		t.Fatal(err)
	}

	f.bind(t, f.a, 1, ghRepo(11, "o/b2"), ghRepo(12, "o/c"))
	got, err = f.gh.WorkspaceRepositories(ctx, f.a)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(repoNames(got), []string{"o/b2", "o/c"}) {
		t.Errorf("repos after rebind = %v", repoNames(got))
	}
	pr, err := f.gh.ProjectRepositories(ctx, ps)
	if err != nil || len(pr) != 1 || pr[0].Repository.ID != 11 {
		t.Errorf("project repos after rebind = %+v, %v (want only 11)", pr, err)
	}
	views, err := f.gh.Installations(ctx, f.a)
	if err != nil || len(views) != 1 || views[0].RepositoryCount != 2 || views[0].Installation.Account != "acct" {
		t.Errorf("installations = %+v, %v", views, err)
	}

	in := github.Installation{ID: 1, WorkspaceID: wsID(f.b), Account: "acct", AccountType: github.AccountOrganization}
	if err := f.gh.BindInstallation(ctx, in, []github.Repository{ghRepo(13, "o/d")}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("bind to another workspace: err = %v, want ErrConflict", err)
	}
	if got, _ := f.gh.WorkspaceRepositories(ctx, f.a); !slices.Equal(repoNames(got), []string{"o/b2", "o/c"}) {
		t.Errorf("repos after conflict = %v", repoNames(got))
	}
	if got, _ := f.gh.WorkspaceRepositories(ctx, f.b); len(got) != 0 {
		t.Errorf("workspace B repos = %v", repoNames(got))
	}
}

// 失効した intent・他人の intent は LatestIntent で取れない。SetVerified の候補が読み戻せる。TakeIntent の後は取れない。
func TestGitHubRepo_Intent(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	now := ghT0
	expired := appgithub.Intent{ID: uuid.Must(uuid.NewV7()), User: f.alice.ID, Workspace: wsID(f.a), ExpiresAt: now.Add(-time.Minute)}
	if err := f.gh.CreateIntent(ctx, expired); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gh.LatestIntent(ctx, f.alice.ID, now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("expired intent: err = %v, want ErrNotFound", err)
	}
	live := appgithub.Intent{ID: uuid.Must(uuid.NewV7()), User: f.alice.ID, Workspace: wsID(f.a), ExpiresAt: now.Add(10 * time.Minute)}
	if err := f.gh.CreateIntent(ctx, live); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gh.LatestIntent(ctx, f.bob.ID, now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another user's intent: err = %v, want ErrNotFound", err)
	}
	ins := []github.Installation{
		{ID: 1, Account: "alice", AccountType: github.AccountUser},
		{ID: 2, Account: "org", AccountType: github.AccountOrganization},
	}
	if err := f.gh.SetVerified(ctx, live.ID, ins); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.LatestIntent(ctx, f.alice.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != live.ID || got.Workspace != wsID(f.a) || !got.ExpiresAt.Equal(live.ExpiresAt) || !slices.Equal(got.Verified, ins) {
		t.Errorf("intent = %+v", got)
	}
	if err := f.gh.TakeIntent(ctx, live.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.TakeIntent(ctx, live.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("take twice: err = %v, want ErrNotFound", err)
	}
	if _, err := f.gh.LatestIntent(ctx, f.alice.ID, now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after take: err = %v, want ErrNotFound", err)
	}
	if err := f.gh.SetVerified(ctx, live.ID, ins); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("set verified on a taken intent: err = %v, want ErrNotFound", err)
	}
}

// PurgeIntents は now に失効した intent だけを消す。
func TestGitHubRepo_PurgeIntents(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	now := ghT0
	expired := appgithub.Intent{ID: uuid.Must(uuid.NewV7()), User: f.alice.ID, Workspace: wsID(f.a), ExpiresAt: now.Add(-time.Minute)}
	live := appgithub.Intent{ID: uuid.Must(uuid.NewV7()), User: f.alice.ID, Workspace: wsID(f.a), ExpiresAt: now.Add(time.Minute)}
	for _, i := range []appgithub.Intent{expired, live} {
		if err := f.gh.CreateIntent(ctx, i); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := f.gh.PurgeIntents(ctx, now); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v; want 1", n, err)
	}
	if err := f.gh.TakeIntent(ctx, expired.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("expired intent remains: err = %v", err)
	}
	if err := f.gh.TakeIntent(ctx, live.ID); err != nil {
		t.Errorf("live intent was purged: %v", err)
	}
}

// タスクを別のプロジェクトへ移すと、LinkedTaskIDs のプロジェクトも今のものになる。
func TestGitHubRepo_LinkedTaskFollowsMove(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"))
	tk := f.newTask(t, f.pub, 1, "移す")
	f.save(t, f.pub, tk)
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")
	f.link(t, tk, pr)
	if got, err := f.gh.LinkedTaskIDs(ctx, pr.ID); err != nil || !slices.Equal(got, []appgithub.LinkedTask{{Task: tk.ID, Project: f.pub.ID}}) {
		t.Fatalf("linked = %+v, %v", got, err)
	}

	from, to := ownerScope(f.pub, f.a), ownerScope(f.priv, f.a)
	moved, err := tk.MoveTo(from, to, tk.Number)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Move(ctx, from, to, moved); err != nil {
		t.Fatal(err)
	}
	if got, err := f.gh.LinkedTaskIDs(ctx, pr.ID); err != nil || !slices.Equal(got, []appgithub.LinkedTask{{Task: tk.ID, Project: f.priv.ID}}) {
		t.Errorf("linked after move = %+v, %v", got, err)
	}
}

// ワークスペース A のスコープでは、B のリポジトリは一覧にも名前の検索にも出ず、プロジェクトにも紐づけられない。
func TestGitHubRepo_WorkspaceIsolation(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"))
	f.bind(t, f.b, 2, ghRepo(20, "o/b"))

	if got, err := f.gh.WorkspaceRepositories(ctx, f.a); err != nil || !slices.Equal(repoNames(got), []string{"o/a"}) {
		t.Errorf("A repos = %v, %v", repoNames(got), err)
	}
	if _, err := f.gh.FindRepositoryByName(ctx, f.a, "o/b"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("B's repo by name in A: err = %v, want ErrNotFound", err)
	}
	if got, err := f.gh.FindRepositoryByName(ctx, f.a, "O/A"); err != nil || got.ID != 10 {
		t.Errorf("by name ignoring case = %+v, %v", got, err)
	}
	ps := ownerScope(f.pub, f.a)
	err := f.gh.SetProjectRepositories(ctx, ps, []appgithub.ProjectRepository{{Repository: ghRepo(10, "o/a")}, {Repository: ghRepo(20, "o/b")}})
	if !errors.Is(err, domain.ErrValidation) {
		t.Errorf("link B's repo to A's project: err = %v, want ErrValidation", err)
	}
	if got, err := f.gh.ProjectRepositories(ctx, ps); err != nil || len(got) != 0 {
		t.Errorf("project repos after rejection = %+v, %v", got, err)
	}
}

// 差分で保存する(消した行は消え、残した行は作り直さない、足した行が入る)。既定の印が読み戻せる。
func TestGitHubRepo_SetProjectRepositories(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"), ghRepo(11, "o/b"), ghRepo(12, "o/c"))
	ps := ownerScope(f.pub, f.a)
	if err := f.gh.SetProjectRepositories(ctx, ps, []appgithub.ProjectRepository{
		{Repository: ghRepo(10, "o/a"), Default: true}, {Repository: ghRepo(11, "o/b")},
	}); err != nil {
		t.Fatal(err)
	}
	var before time.Time
	if err := f.gdb.Table("project_repositories").Select("created_at").Where("repository_id = 11").Scan(&before).Error; err != nil {
		t.Fatal(err)
	}

	if err := f.gh.SetProjectRepositories(ctx, ps, []appgithub.ProjectRepository{
		{Repository: ghRepo(11, "o/b"), Default: true}, {Repository: ghRepo(12, "o/c")},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.ProjectRepositories(ctx, ps)
	if err != nil {
		t.Fatal(err)
	}
	type pr struct {
		name string
		def  bool
	}
	var gotPairs []pr
	for _, r := range got {
		gotPairs = append(gotPairs, pr{r.Repository.FullName, r.Default})
	}
	if !slices.Equal(gotPairs, []pr{{"o/b", true}, {"o/c", false}}) {
		t.Errorf("project repos = %+v", gotPairs)
	}
	var after time.Time
	if err := f.gdb.Table("project_repositories").Select("created_at").Where("repository_id = 11").Scan(&after).Error; err != nil {
		t.Fatal(err)
	}
	if !after.Equal(before) {
		t.Errorf("kept row was recreated: created_at %v -> %v", before, after)
	}
	if got, err := f.gh.ProjectRepositories(ctx, ownerScope(f.priv, f.a)); err != nil || len(got) != 0 {
		t.Errorf("another project's repos = %+v, %v", got, err)
	}
	if _, pids, err := f.gh.BoundRepository(ctx, 12); err != nil || !slices.Equal(pids, []project.ID{f.pub.ID}) {
		t.Errorf("bound projects of 12 = %v, %v", pids, err)
	}
	if _, pids, err := f.gh.BoundRepository(ctx, 10); err != nil || len(pids) != 0 {
		t.Errorf("bound projects of 10 = %v, %v", pids, err)
	}
	polled, err := f.gh.PolledRepositories(ctx)
	if err != nil || len(polled) != 2 || !polled[0].PolledAt.IsZero() {
		t.Fatalf("polled = %+v, %v", polled, err)
	}
	if err := f.gh.MarkPolled(ctx, 11, ghT0); err != nil {
		t.Fatal(err)
	}
	polled, _ = f.gh.PolledRepositories(ctx)
	for _, p := range polled {
		if p.Repository.ID == 11 && !p.PolledAt.Equal(ghT0) {
			t.Errorf("polled at = %v", p.PolledAt)
		}
	}
}

// リポジトリを外すとプロジェクトの紐づけは消え、プルリクエストとタスクの紐づけは残る。
func TestGitHubRepo_RemoveRepositories(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"), ghRepo(11, "o/b"))
	ps := ownerScope(f.pub, f.a)
	if err := f.gh.SetProjectRepositories(ctx, ps, []appgithub.ProjectRepository{{Repository: ghRepo(10, "o/a")}}); err != nil {
		t.Fatal(err)
	}
	tk := f.newTask(t, f.pub, 1, "PR つき")
	f.save(t, f.pub, tk)
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")
	f.link(t, tk, pr)

	if err := f.gh.RemoveRepositories(ctx, 1, []github.RepositoryID{10}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.gh.ProjectRepositories(ctx, ps); err != nil || len(got) != 0 {
		t.Errorf("project repos = %+v, %v", got, err)
	}
	if got, _ := f.gh.WorkspaceRepositories(ctx, f.a); !slices.Equal(repoNames(got), []string{"o/b"}) {
		t.Errorf("workspace repos = %v", repoNames(got))
	}
	if _, _, err := f.gh.BoundRepository(ctx, 10); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("removed repo: err = %v, want ErrNotFound", err)
	}
	views, err := f.gh.TaskPullRequests(ctx, ps, tk.ID)
	if err != nil || len(views) != 1 || views[0].PullRequest.ID != pr.ID || views[0].Repository.ID != 10 {
		t.Errorf("task pull requests = %+v, %v", views, err)
	}
	if got, err := f.gh.LinkedTaskIDs(ctx, pr.ID); err != nil || len(got) != 1 {
		t.Errorf("linked = %+v, %v", got, err)
	}

	if err := f.gh.DeleteInstallation(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.gh.WorkspaceRepositories(ctx, f.a); len(got) != 0 {
		t.Errorf("repos after uninstall = %v", repoNames(got))
	}
	if err := f.gh.DeleteInstallation(ctx, 1); err != nil {
		t.Errorf("delete twice: %v", err)
	}
	if err := f.gh.AddRepositories(ctx, 1, []github.Repository{ghRepo(12, "o/c")}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("add to a missing installation: err = %v, want ErrNotFound", err)
	}
}

// Link は 2 回目に false。別のプロジェクトのスコープでは外せない。Unlink は外した印を書き、ClearUnlink で消える。
func TestGitHubRepo_LinkUnlink(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"))
	tk := f.newTask(t, f.pub, 1, "紐づけ")
	f.save(t, f.pub, tk)
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")

	if ok, err := f.gh.Link(ctx, tk.WorkspaceID, tk.ID, pr.ID, activity.ActorUser); err != nil || !ok {
		t.Fatalf("first link = %v, %v", ok, err)
	}
	if ok, err := f.gh.Link(ctx, tk.WorkspaceID, tk.ID, pr.ID, activity.ActorGitHub); err != nil || ok {
		t.Errorf("second link = %v, %v, want false", ok, err)
	}
	if ok, err := f.gh.Unlink(ctx, ownerScope(f.priv, f.a), tk.ID, pr.ID); err != nil || ok {
		t.Errorf("unlink in another project = %v, %v, want false", ok, err)
	}
	if got, _ := f.gh.LinkedTaskIDs(ctx, pr.ID); len(got) != 1 {
		t.Errorf("linked after a wrong-project unlink = %+v", got)
	}
	if unl, err := f.gh.IsUnlinked(ctx, tk.ID, pr.ID); err != nil || unl {
		t.Errorf("unlinked before unlink = %v, %v", unl, err)
	}

	ps := ownerScope(f.pub, f.a)
	if ok, err := f.gh.Unlink(ctx, ps, tk.ID, pr.ID); err != nil || !ok {
		t.Fatalf("unlink = %v, %v", ok, err)
	}
	if unl, err := f.gh.IsUnlinked(ctx, tk.ID, pr.ID); err != nil || !unl {
		t.Errorf("unlinked = %v, %v, want true", unl, err)
	}
	if got, _ := f.gh.LinkedTaskIDs(ctx, pr.ID); len(got) != 0 {
		t.Errorf("linked after unlink = %+v", got)
	}
	if ok, err := f.gh.Unlink(ctx, ps, tk.ID, pr.ID); err != nil || ok {
		t.Errorf("unlink twice = %v, %v, want false", ok, err)
	}
	if err := f.gh.ClearUnlink(ctx, tk.ID, pr.ID); err != nil {
		t.Fatal(err)
	}
	if unl, err := f.gh.IsUnlinked(ctx, tk.ID, pr.ID); err != nil || unl {
		t.Errorf("unlinked after clear = %v, %v, want false", unl, err)
	}
}

// open・ドラフト・merged・closed が 1 つずつ紐づいたタスクは、どちらの数え方でも 1・1・1・1。PR の無いタスクは
// CountsForTasks に入らない。別のプロジェクトのスコープでは数えず、一覧にも出ない。一覧は CI つき。
func TestGitHubRepo_Counts(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"))
	tk, other := f.newTask(t, f.pub, 1, "4 つ"), f.newTask(t, f.pub, 2, "なし")
	f.save(t, f.pub, tk)
	f.save(t, f.pub, other)
	open := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-open")
	f.link(t, tk, open)
	f.link(t, tk, f.savePR(t, f.a, 10, 2, github.PRStateOpen, true, "sha-draft"))
	f.link(t, tk, f.savePR(t, f.a, 10, 3, github.PRStateMerged, false, "sha-merged"))
	f.link(t, tk, f.savePR(t, f.a, 10, 4, github.PRStateClosed, false, "sha-closed"))
	if err := f.gh.SaveCheck(ctx, github.CheckObservation{Repository: 10, SHA: "sha-open", Key: "status:ci", State: github.CheckFailure, UpdatedAt: ghT0}); err != nil {
		t.Fatal(err)
	}

	want := github.PullRequestCounts{Open: 1, Draft: 1, Merged: 1, Closed: 1}
	ps := ownerScope(f.pub, f.a)
	counts, err := f.gh.CountsForTasks(ctx, ps, []task.ID{tk.ID, other.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 1 || counts[tk.ID] != want {
		t.Errorf("counts = %+v", counts)
	}
	if got, err := f.gh.CountForTask(ctx, ps, tk.ID); err != nil || got != want {
		t.Errorf("count = %+v, %v", got, err)
	}
	wrong := ownerScope(f.priv, f.a)
	if got, err := f.gh.CountForTask(ctx, wrong, tk.ID); err != nil || got.Total() != 0 {
		t.Errorf("count in another project = %+v, %v", got, err)
	}
	if got, err := f.gh.TaskPullRequests(ctx, wrong, tk.ID); err != nil || len(got) != 0 {
		t.Errorf("pull requests in another project = %+v, %v", got, err)
	}

	views, err := f.gh.TaskPullRequests(ctx, ps, tk.ID)
	if err != nil || len(views) != 4 {
		t.Fatalf("pull requests = %+v, %v", views, err)
	}
	for _, v := range views {
		want := github.CINone
		if v.PullRequest.ID == open.ID {
			want = github.CIFailure
		}
		if v.CI != want || v.Repository.FullName != "o/a" {
			t.Errorf("view #%d: ci %v repo %q", v.PullRequest.Number, v.CI, v.Repository.FullName)
		}
	}
}

// 保存と読み戻し。同じリポジトリ・番号の別の行は ErrConflict。レビューは差分で入れ替わる。
func TestGitHubRepo_PullRequestRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"))
	pr := f.savePR(t, f.a, 10, 7, github.PRStateOpen, true, "sha1")
	tx := db.Tx{DB: f.gdb}

	pr.Title, pr.Draft, pr.HeadSHA, pr.Review, pr.UpdatedAt = "改題", false, "sha2", github.ReviewApproved, ghT0.Add(time.Hour)
	pr.OpenedAnnounced = true
	if err := f.gh.SavePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	err := tx.InTx(ctx, func(ctx context.Context) error {
		got, err := f.gh.FindPullRequestForUpdate(ctx, 10, 7)
		if err != nil {
			return err
		}
		if got.ID != pr.ID || got.Title != "改題" || got.Draft || got.Review != github.ReviewApproved || !got.UpdatedAt.Equal(pr.UpdatedAt) || got.WorkspaceID != wsID(f.a) || !got.OpenedAnnounced {
			t.Errorf("pull request = %+v", got)
		}
		_, err = f.gh.FindPullRequestForUpdate(ctx, 10, 8)
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("missing: err = %v, want ErrNotFound", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 作成を知らせた印は、false に戻す更新も保存する(ドラフトに戻したとき)。
	pr.Draft, pr.OpenedAnnounced = true, false
	if err := f.gh.SavePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	err = tx.InTx(ctx, func(ctx context.Context) error {
		got, err := f.gh.FindPullRequestForUpdate(ctx, 10, 7)
		if err == nil && (got.OpenedAnnounced || !got.Draft) {
			t.Errorf("after reset = %+v", got)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	dup := pr
	dup.ID = github.NewPullRequestID()
	if err := f.gh.SavePullRequest(ctx, dup); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("same number: err = %v, want ErrConflict", err)
	}
	if got, err := f.gh.PullRequestsWithHead(ctx, 10, "sha2"); err != nil || len(got) != 1 || got[0].ID != pr.ID {
		t.Errorf("with head = %+v, %v", got, err)
	}
	if got, err := f.gh.PullRequestsWithHead(ctx, 10, "sha1"); err != nil || len(got) != 0 {
		t.Errorf("with old head = %+v, %v", got, err)
	}

	r1 := github.ReviewObservation{Reviewer: 1, ReviewID: 100, State: github.ReviewStateApproved, SubmittedAt: ghT0}
	r2 := github.ReviewObservation{Reviewer: 2, ReviewID: 200, State: github.ReviewStateChangesRequested, SubmittedAt: ghT0}
	if err := f.gh.SaveReviews(ctx, pr.ID, map[int64]github.ReviewObservation{1: r1, 2: r2}); err != nil {
		t.Fatal(err)
	}
	r2b := github.ReviewObservation{Reviewer: 2, ReviewID: 201, State: github.ReviewStateApproved, SubmittedAt: ghT0.Add(time.Minute)}
	r3 := github.ReviewObservation{Reviewer: 3, ReviewID: 300, State: github.ReviewStateApproved, SubmittedAt: ghT0}
	want := map[int64]github.ReviewObservation{2: r2b, 3: r3}
	if err := f.gh.SaveReviews(ctx, pr.ID, want); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.Reviews(ctx, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[2].ReviewID != 201 || got[2].State != github.ReviewStateApproved || !got[2].SubmittedAt.Equal(r2b.SubmittedAt) || got[3].ReviewID != 300 {
		t.Errorf("reviews = %+v", got)
	}
}

// 同じ鍵の CI は、古い updated_at では上書きしない(同じ時刻なら上書きする)。古い行は PurgeChecks で消える。
func TestGitHubRepo_SaveCheckNewerOnly(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	c := func(state github.CheckState, at time.Time) github.CheckObservation {
		return github.CheckObservation{Repository: 10, SHA: "sha", Key: "check_suite:1", State: state, UpdatedAt: at}
	}
	read := func() github.CheckState {
		t.Helper()
		got, err := f.gh.ChecksFor(ctx, 10, "sha")
		if err != nil || len(got) != 1 {
			t.Fatalf("checks = %+v, %v", got, err)
		}
		return got[0].State
	}
	if err := f.gh.SaveCheck(ctx, c(github.CheckSuccess, ghT0.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.SaveCheck(ctx, c(github.CheckFailure, ghT0)); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != github.CheckSuccess {
		t.Errorf("after an older observation = %v, want success", got)
	}
	if err := f.gh.SaveCheck(ctx, c(github.CheckPending, ghT0.Add(2*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != github.CheckPending {
		t.Errorf("after a newer observation = %v, want pending", got)
	}
	if err := f.gh.SaveCheck(ctx, c(github.CheckSuccess, ghT0.Add(2*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != github.CheckSuccess {
		t.Errorf("after an observation at the same time = %v, want success", got)
	}
	if err := f.gh.SaveCheck(ctx, github.CheckObservation{Repository: 10, SHA: "sha", Key: "status:ci", State: github.CheckSuccess, UpdatedAt: ghT0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.gh.PurgeChecks(ctx, ghT0.Add(30*time.Minute)); err != nil || n != 1 {
		t.Errorf("purged = %d, %v, want 1", n, err)
	}
}

// 同じ配信 ID の 2 回目は false。ReadyDeliveries は seq 順で、次の試行が先のもの・処理済み・失敗を除く。
// PurgeDeliveries は未処理を消さない。
func TestGitHubRepo_Deliveries(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	insert := func(id string, at time.Time) bool {
		t.Helper()
		ok, err := f.gh.InsertDelivery(ctx, appgithub.Delivery{ID: id, Event: "pull_request", Payload: []byte(`{"a": 1}`), ReceivedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	ids := func(ds []appgithub.Delivery) []string {
		out := []string{}
		for _, d := range ds {
			out = append(out, d.ID)
		}
		return out
	}
	// d3 は d2 より受けた時刻が早いが、後に入れたので seq は後。
	if !insert("d1", ghT0) || !insert("d2", ghT0.Add(time.Second)) || !insert("d3", ghT0) {
		t.Fatal("first insert returned false")
	}
	if insert("d1", ghT0) {
		t.Error("duplicate delivery returned true")
	}
	got, err := f.gh.ReadyDeliveries(ctx, ghT0.Add(time.Second), 10)
	if err != nil || !slices.Equal(ids(got), []string{"d1", "d2", "d3"}) {
		t.Fatalf("ready = %v, %v", ids(got), err)
	}
	if string(got[0].Payload) != `{"a": 1}` || got[0].Event != "pull_request" || !got[0].ReceivedAt.Equal(ghT0) {
		t.Errorf("delivery = %+v", got[0])
	}
	if got, _ := f.gh.ReadyDeliveries(ctx, ghT0.Add(time.Second), 2); !slices.Equal(ids(got), []string{"d1", "d2"}) {
		t.Errorf("limited = %v", ids(got))
	}

	if err := f.gh.MarkDeliveryFailed(ctx, "d1", 1, ghT0.Add(5*time.Second), false, ghT0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.MarkDeliveryProcessed(ctx, "d2", ghT0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.gh.ReadyDeliveries(ctx, ghT0.Add(time.Second), 10); !slices.Equal(ids(got), []string{"d3"}) {
		t.Errorf("ready while d1 waits = %v", ids(got))
	}
	failedAt := ghT0.Add(1500 * time.Millisecond)
	if err := f.gh.MarkDeliveryFailed(ctx, "d3", 5, ghT0.Add(2*time.Second), true, failedAt); err != nil {
		t.Fatal(err)
	}
	var stamped time.Time
	if err := f.gdb.Table("github_deliveries").Select("failed_at").Where("id = ?", "d3").Scan(&stamped).Error; err != nil || !stamped.Equal(failedAt) {
		t.Errorf("failed_at = %v, %v, want %v", stamped, err, failedAt)
	}
	got, err = f.gh.ReadyDeliveries(ctx, ghT0.Add(time.Hour), 10)
	if err != nil || !slices.Equal(ids(got), []string{"d1"}) || got[0].Attempts != 1 {
		t.Fatalf("ready later = %+v, %v", got, err)
	}

	if n, err := f.gh.PurgeDeliveries(ctx, ghT0.Add(time.Hour)); err != nil || n != 2 {
		t.Errorf("purged = %d, %v, want 2", n, err)
	}
	if got, _ := f.gh.ReadyDeliveries(ctx, ghT0.Add(time.Hour), 10); !slices.Equal(ids(got), []string{"d1"}) {
		t.Errorf("unprocessed after purge = %v", ids(got))
	}
}

// 既存のリポジトリが別のワークスペースのインストールの下へ移ると、元のワークスペースの PR とそのレビュー・紐づけ・
// 外した印が消える。移った先のワークスペースにも PR は残らない。
func TestGitHubRepo_RepositoryMovedDropsOldWorkspacePRs(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"))
	tk := f.newTask(t, f.pub, 1, "移る前")
	f.save(t, f.pub, tk)
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")
	gone := f.savePR(t, f.a, 10, 2, github.PRStateOpen, false, "sha2")
	f.link(t, tk, pr)
	f.link(t, tk, gone)
	ps := ownerScope(f.pub, f.a)
	if ok, err := f.gh.Unlink(ctx, ps, tk.ID, gone.ID); err != nil || !ok {
		t.Fatalf("unlink = %v, %v", ok, err)
	}
	review := github.ReviewObservation{Reviewer: 1, ReviewID: 100, State: github.ReviewStateApproved, SubmittedAt: ghT0}
	if err := f.gh.SaveReviews(ctx, pr.ID, map[int64]github.ReviewObservation{1: review}); err != nil {
		t.Fatal(err)
	}

	f.bind(t, f.b, 2, ghRepo(10, "o/a"))

	err := db.Tx{DB: f.gdb}.InTx(ctx, func(ctx context.Context) error {
		_, err := f.gh.FindPullRequestForUpdate(ctx, 10, 1)
		return err
	})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("pull request after move: err = %v, want ErrNotFound", err)
	}
	if got, err := f.gh.CountForTask(ctx, ps, tk.ID); err != nil || got.Total() != 0 {
		t.Errorf("counts in A = %+v, %v", got, err)
	}
	if got, err := f.gh.TaskPullRequests(ctx, ps, tk.ID); err != nil || len(got) != 0 {
		t.Errorf("pull requests in A = %+v, %v", got, err)
	}
	for _, table := range []string{"pull_requests", "pull_request_reviews", "task_pull_requests", "task_pull_request_unlinks"} {
		var n int64
		if err := f.gdb.Table(table).Count(&n).Error; err != nil || n != 0 {
			t.Errorf("%s rows remain: %d, %v", table, n, err)
		}
	}
	if got, err := f.gh.WorkspaceRepositories(ctx, f.b); err != nil || !slices.Equal(repoNames(got), []string{"o/a"}) {
		t.Errorf("B repos = %v, %v", repoNames(got), err)
	}
}

// InstallationWorkspaces は結ばれたインストールだけを、結ばれたワークスペースつきで返す。
func TestGitHubRepo_InstallationWorkspaces(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1)
	f.bind(t, f.b, 2)
	got, err := f.gh.InstallationWorkspaces(ctx, []github.InstallationID{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	want := map[github.InstallationID]workspace.ID{1: wsID(f.a), 2: wsID(f.b)}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got, err := f.gh.InstallationWorkspaces(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("empty: got %v, %v", got, err)
	}
}

// polledAt はリポジトリ id の polled_at を読む(NULL なら nil)。
func (f githubFixture) polledAt(t *testing.T, id int64) *time.Time {
	t.Helper()
	var at sql.NullTime
	if err := f.gdb.Table("github_repositories").Select("polled_at").Where("id = ?", id).Row().Scan(&at); err != nil {
		t.Fatal(err)
	}
	if !at.Valid {
		return nil
	}
	return &at.Time
}

// プロジェクトの紐づけが 1 つでも残っていれば polled_at は残り、すべて外れたら消える(紐づけ直した後の最初の
// ポーリングを基準線にする)。別のワークスペースへ移ったリポジトリも消える。
func TestGitHubRepo_PolledAtResetWhenUnbound(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.bind(t, f.a, 1, ghRepo(10, "o/a"))
	pub, priv := ownerScope(f.pub, f.a), ownerScope(f.priv, f.a)
	bound := []appgithub.ProjectRepository{{Repository: ghRepo(10, "o/a")}}
	for _, ps := range []access.ProjectScope{pub, priv} {
		if err := f.gh.SetProjectRepositories(ctx, ps, bound); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.gh.MarkPolled(ctx, 10, ghT0); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.SetProjectRepositories(ctx, pub, nil); err != nil {
		t.Fatal(err)
	}
	if at := f.polledAt(t, 10); at == nil || !at.Equal(ghT0) {
		t.Fatalf("one binding left: polled_at = %v, want kept", at)
	}
	if err := f.gh.SetProjectRepositories(ctx, priv, nil); err != nil {
		t.Fatal(err)
	}
	if at := f.polledAt(t, 10); at != nil {
		t.Fatalf("no binding left: polled_at = %v, want NULL", at)
	}

	// 移譲: 元のワークスペースの紐づけが消えるので、polled_at も消える。
	if err := f.gh.SetProjectRepositories(ctx, pub, bound); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.MarkPolled(ctx, 10, ghT0); err != nil {
		t.Fatal(err)
	}
	f.bind(t, f.b, 2, ghRepo(10, "o/a"))
	if at := f.polledAt(t, 10); at != nil {
		t.Errorf("moved repository: polled_at = %v, want NULL", at)
	}
}
