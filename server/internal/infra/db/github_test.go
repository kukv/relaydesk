package db_test

import (
	"bytes"
	"context"
	"errors"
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
	"github.com/kukv/relaydesk/server/internal/domain/status"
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

var ghT0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func (f githubFixture) savePR(t *testing.T, ws access.WorkspaceScope, repo int64, number int, state github.PRState, draft bool, sha string) github.PullRequest {
	t.Helper()
	p := github.PullRequest{
		ID: github.NewPullRequestID(), WorkspaceID: wsID(ws), Repository: github.RepositoryID(repo), RepositoryName: "o/a", Number: number,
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
	if _, err := f.gh.Link(context.Background(), tk.WorkspaceID, tk.ID, pr.ID, activity.ActorGitHub, github.LinkCloses); err != nil {
		t.Fatal(err)
	}
}

// App のインストールは登録で絞って読み書きする。SaveInstallation は上書きし、ReplaceInstallations は差分で入れ替える。
// AppInstallations はワークスペースの今の App の登録のものだけをアカウント名の順に返す。DeleteInstallation は
// 別の登録のものを消さず、2 回目も失敗しない。
func TestGitHubRepo_Installations(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	app := ghApp(f.a, 42)
	if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	reg := app.Registration
	inst := func(id int64, account string) github.Installation {
		return github.Installation{
			ID: github.InstallationID(id), WorkspaceID: wsID(f.a), Registration: reg, AccountID: 9, Account: account, AccountType: github.AccountOrganization,
		}
	}
	if err := f.gh.SaveInstallation(ctx, inst(1, "old")); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.SaveInstallation(ctx, inst(1, "your-org")); err != nil {
		t.Fatal(err)
	}
	if got, err := f.gh.FindInstallation(ctx, reg, 1); err != nil || got != inst(1, "your-org") {
		t.Errorf("FindInstallation = %+v, %v", got, err)
	}
	other := github.AppRegistrationID(uuid.New())
	if _, err := f.gh.FindInstallation(ctx, other, 1); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another registration: err = %v, want ErrNotFound", err)
	}
	// 消した前の登録のインストールが残っていても、今の App のものとして読まない。
	stale := inst(9, "stale")
	stale.Registration = other
	if err := f.gh.SaveInstallation(ctx, stale); err != nil {
		t.Fatal(err)
	}

	if err := f.gh.ReplaceInstallations(ctx, reg, []github.Installation{inst(3, "b-org"), inst(2, "a-org")}); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.AppInstallations(ctx, f.a)
	if err != nil || len(got) != 2 || got[0] != inst(2, "a-org") || got[1] != inst(3, "b-org") {
		t.Fatalf("AppInstallations = %+v, %v", got, err)
	}
	if _, err := f.gh.FindInstallation(ctx, reg, 1); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("replace kept a missing installation: %v", err)
	}
	if got, err := f.gh.AppInstallations(ctx, f.b); err != nil || len(got) != 0 {
		t.Errorf("workspace B = %+v, %v", got, err)
	}
	if _, err := f.gh.FindInstallation(ctx, other, 9); err != nil {
		t.Errorf("replace removed another registration's installation: %v", err)
	}

	if err := f.gh.DeleteInstallation(ctx, other, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gh.FindInstallation(ctx, reg, 2); err != nil {
		t.Errorf("deleted with another registration: %v", err)
	}
	for range 2 {
		if err := f.gh.DeleteInstallation(ctx, reg, 2); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.gh.FindInstallation(ctx, reg, 2); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after delete: err = %v, want ErrNotFound", err)
	}
}

// タスクを別のプロジェクトへ移すと、LinkedTaskIDs のプロジェクトも今のものになる。
func TestGitHubRepo_LinkedTaskFollowsMove(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	tk := f.newTask(t, f.pub, 1, "移す")
	f.save(t, f.pub, tk)
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")
	f.link(t, tk, pr)
	if got, err := f.gh.LinkedTaskIDs(ctx, pr.ID); err != nil || !slices.Equal(got, []appgithub.LinkedTask{{Task: tk.ID, Project: f.pub.ID, Kind: github.LinkCloses}}) {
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
	if got, err := f.gh.LinkedTaskIDs(ctx, pr.ID); err != nil || !slices.Equal(got, []appgithub.LinkedTask{{Task: tk.ID, Project: f.priv.ID, Kind: github.LinkCloses}}) {
		t.Errorf("linked after move = %+v, %v", got, err)
	}
}

// Link は 2 回目に false。別のプロジェクトのスコープでは外せない。Unlink は外した印を書き、ClearUnlink で消える。
func TestGitHubRepo_LinkUnlink(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	tk := f.newTask(t, f.pub, 1, "紐づけ")
	f.save(t, f.pub, tk)
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")

	if ok, err := f.gh.Link(ctx, tk.WorkspaceID, tk.ID, pr.ID, activity.ActorUser, github.LinkCloses); err != nil || !ok {
		t.Fatalf("first link = %v, %v", ok, err)
	}
	if ok, err := f.gh.Link(ctx, tk.WorkspaceID, tk.ID, pr.ID, activity.ActorGitHub, github.LinkCloses); err != nil || ok {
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
	tk, other := f.newTask(t, f.pub, 1, "4 つ"), f.newTask(t, f.pub, 2, "なし")
	f.save(t, f.pub, tk)
	f.save(t, f.pub, other)
	open := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-open")
	f.link(t, tk, open)
	f.link(t, tk, f.savePR(t, f.a, 10, 2, github.PRStateOpen, true, "sha-draft"))
	f.link(t, tk, f.savePR(t, f.a, 10, 3, github.PRStateMerged, false, "sha-merged"))
	f.link(t, tk, f.savePR(t, f.a, 10, 4, github.PRStateClosed, false, "sha-closed"))
	if err := f.gh.SaveCheck(ctx, wsID(f.a), github.CheckObservation{Repository: 10, SHA: "sha-open", Key: "status:ci", State: github.CheckFailure, UpdatedAt: ghT0}); err != nil {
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
		if v.CI != want || v.PullRequest.RepositoryName != "o/a" {
			t.Errorf("view #%d: ci %v repo %q", v.PullRequest.Number, v.CI, v.PullRequest.RepositoryName)
		}
	}
}

// 保存と読み戻し。同じワークスペース・リポジトリ・番号の別の行は ErrConflict。レビューは差分で入れ替わる。
func TestGitHubRepo_PullRequestRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	pr := f.savePR(t, f.a, 10, 7, github.PRStateOpen, true, "sha1")
	tx := db.Tx{DB: f.gdb}

	pr.Title, pr.Draft, pr.HeadSHA, pr.Review, pr.UpdatedAt = "改題", false, "sha2", github.ReviewApproved, ghT0.Add(time.Hour)
	pr.OpenedAnnounced = true
	if err := f.gh.SavePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	err := tx.InTx(ctx, func(ctx context.Context) error {
		got, err := f.gh.FindPullRequestForUpdate(ctx, wsID(f.a), 10, 7)
		if err != nil {
			return err
		}
		if got.ID != pr.ID || got.Title != "改題" || got.Draft || got.Review != github.ReviewApproved || !got.UpdatedAt.Equal(pr.UpdatedAt) || got.WorkspaceID != wsID(f.a) || !got.OpenedAnnounced {
			t.Errorf("pull request = %+v", got)
		}
		_, err = f.gh.FindPullRequestForUpdate(ctx, wsID(f.a), 10, 8)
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
		got, err := f.gh.FindPullRequestForUpdate(ctx, wsID(f.a), 10, 7)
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
	if got, err := f.gh.PullRequestsWithHead(ctx, wsID(f.a), 10, "sha2"); err != nil || len(got) != 1 || got[0].ID != pr.ID {
		t.Errorf("with head = %+v, %v", got, err)
	}
	if got, err := f.gh.PullRequestsWithHead(ctx, wsID(f.a), 10, "sha1"); err != nil || len(got) != 0 {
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

// 作者は保存して読み出せる。作者の無い行を、作者の分かった値で上書きしても保存する(既存の行の更新)。
func TestGitHubRepo_PullRequestAuthor(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	pr := f.savePR(t, f.a, 10, 7, github.PRStateOpen, false, "sha1")
	pr.Author = github.Author{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true}
	if err := f.gh.SavePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.FindPullRequest(ctx, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Author != pr.Author {
		t.Errorf("author = %+v, want %+v", got.Author, pr.Author)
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
		got, err := f.gh.ChecksFor(ctx, wsID(f.a), 10, "sha")
		if err != nil || len(got) != 1 {
			t.Fatalf("checks = %+v, %v", got, err)
		}
		return got[0].State
	}
	if err := f.gh.SaveCheck(ctx, wsID(f.a), c(github.CheckSuccess, ghT0.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.SaveCheck(ctx, wsID(f.a), c(github.CheckFailure, ghT0)); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != github.CheckSuccess {
		t.Errorf("after an older observation = %v, want success", got)
	}
	if err := f.gh.SaveCheck(ctx, wsID(f.a), c(github.CheckPending, ghT0.Add(2*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != github.CheckPending {
		t.Errorf("after a newer observation = %v, want pending", got)
	}
	if err := f.gh.SaveCheck(ctx, wsID(f.a), c(github.CheckSuccess, ghT0.Add(2*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != github.CheckSuccess {
		t.Errorf("after an observation at the same time = %v, want success", got)
	}
	if err := f.gh.SaveCheck(ctx, wsID(f.a), github.CheckObservation{Repository: 10, SHA: "sha", Key: "status:ci", State: github.CheckSuccess, UpdatedAt: ghT0.Add(time.Hour)}); err != nil {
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
	reg := github.AppRegistrationID(uuid.New())
	insert := func(id string, at time.Time) bool {
		t.Helper()
		ok, err := f.gh.InsertDelivery(ctx, appgithub.Delivery{
			ID: id, Event: "pull_request", Registration: reg, Workspace: wsID(f.a), Payload: []byte(`{"a": 1}`), ReceivedAt: at,
		})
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
	if string(got[0].Payload) != `{"a": 1}` || got[0].Event != "pull_request" || !got[0].ReceivedAt.Equal(ghT0) ||
		got[0].Registration != reg || got[0].Workspace != wsID(f.a) {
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

// 同じ (リポジトリ ID, 番号) の PR を、ワークスペース A・B のそれぞれに保存できる。同じワークスペースに 2 つ目は
// ErrConflict。読むのも head で引くのも CI も、ワークスペースで絞る。
func TestPullRequest_UniquePerWorkspace(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	a := f.savePR(t, f.a, 10, 7, github.PRStateOpen, false, "sha")
	b := f.savePR(t, f.b, 10, 7, github.PRStateOpen, false, "sha")
	dup := a
	dup.ID = github.NewPullRequestID()
	if err := f.gh.SavePullRequest(ctx, dup); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("second row in A: err = %v, want ErrConflict", err)
	}
	for _, c := range []struct {
		ws   access.WorkspaceScope
		want github.PullRequestID
	}{{f.a, a.ID}, {f.b, b.ID}} {
		got, err := f.gh.FindPullRequestForUpdate(ctx, wsID(c.ws), 10, 7)
		if err != nil || got.ID != c.want {
			t.Errorf("find in %v = %+v, %v", wsID(c.ws), got, err)
		}
		heads, err := f.gh.PullRequestsWithHead(ctx, wsID(c.ws), 10, "sha")
		if err != nil || len(heads) != 1 || heads[0].ID != c.want {
			t.Errorf("with head in %v = %+v, %v", wsID(c.ws), heads, err)
		}
	}
	if err := f.gh.SaveCheck(ctx, wsID(f.a), github.CheckObservation{Repository: 10, SHA: "sha", Key: "status:ci", State: github.CheckFailure, UpdatedAt: ghT0}); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.SaveCheck(ctx, wsID(f.b), github.CheckObservation{Repository: 10, SHA: "sha", Key: "status:ci", State: github.CheckSuccess, UpdatedAt: ghT0}); err != nil {
		t.Fatal(err)
	}
	for ws, want := range map[workspace.ID]github.CheckState{wsID(f.a): github.CheckFailure, wsID(f.b): github.CheckSuccess} {
		if got, err := f.gh.ChecksFor(ctx, ws, 10, "sha"); err != nil || len(got) != 1 || got[0].State != want {
			t.Errorf("checks in %v = %+v, %v; want %v", ws, got, err, want)
		}
	}
}

// 同じ ID のインストールを別の登録(別のワークスペース)で記録し直しても、元の行の登録・ワークスペースは変わらない
// (SaveInstallation でも ReplaceInstallations でも)。FindInstallationByAccount はワークスペースの今の App の
// インストールを、アカウント名の大文字小文字を区別せずに引く。
func TestGitHubRepo_InstallationStaysInWorkspace(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	appA, appB := ghApp(f.a, 1), ghApp(f.b, 2)
	for _, app := range []github.App{appA, appB} {
		if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte("sealed")); err != nil {
			t.Fatal(err)
		}
	}
	in := github.Installation{ID: 5, WorkspaceID: wsID(f.a), Registration: appA.Registration, AccountID: 9, Account: "Your-Org", AccountType: github.AccountOrganization}
	if err := f.gh.SaveInstallation(ctx, in); err != nil {
		t.Fatal(err)
	}
	hijack := in
	hijack.WorkspaceID, hijack.Registration, hijack.Account = wsID(f.b), appB.Registration, "hijack"
	if err := f.gh.SaveInstallation(ctx, hijack); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.ReplaceInstallations(ctx, appB.Registration, []github.Installation{hijack}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.gh.FindInstallation(ctx, appA.Registration, 5); err != nil || got != in {
		t.Errorf("A's installation = %+v, %v; want %+v", got, err, in)
	}
	if _, err := f.gh.FindInstallation(ctx, appB.Registration, 5); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("B's registration: err = %v, want ErrNotFound", err)
	}
	if got, err := f.gh.AppInstallations(ctx, f.b); err != nil || len(got) != 0 {
		t.Errorf("B's installations = %+v, %v", got, err)
	}

	if got, err := f.gh.FindInstallationByAccount(ctx, f.a, "your-org"); err != nil || got.ID != 5 {
		t.Errorf("by account in A = %+v, %v", got, err)
	}
	for _, c := range []struct {
		ws    access.WorkspaceScope
		login string
	}{{f.a, "stranger"}, {f.b, "your-org"}, {f.b, "hijack"}} {
		if _, err := f.gh.FindInstallationByAccount(ctx, c.ws, c.login); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s in %v: err = %v, want ErrNotFound", c.login, wsID(c.ws), err)
		}
	}
}

// ポーリングの記録は登録で絞る。polled_at は記録し直し(SaveInstallation・ReplaceInstallations)でも残る。
// OpenPullRequestRepositories はワークスペースのオープンの PR があるリポジトリを、名前が変わっていても 1 つずつ返す。
func TestGitHubRepo_Polling(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	appA, appB := ghApp(f.a, 1), ghApp(f.b, 2)
	for _, app := range []github.App{appA, appB} {
		if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte("sealed")); err != nil {
			t.Fatal(err)
		}
	}
	inst := func(id int64, app github.App) github.Installation {
		return github.Installation{
			ID: github.InstallationID(id), WorkspaceID: app.WorkspaceID, Registration: app.Registration, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization,
		}
	}
	for _, in := range []github.Installation{inst(2, appA), inst(1, appA), inst(3, appB)} {
		if err := f.gh.SaveInstallation(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.gh.PolledInstallations(ctx, appA.Registration)
	if err != nil || len(got) != 2 || got[0].Installation != inst(1, appA) || got[1].Installation != inst(2, appA) || !got[0].PolledAt.IsZero() {
		t.Fatalf("PolledInstallations = %+v, %v", got, err)
	}
	if err := f.gh.MarkInstallationPolled(ctx, appA.Registration, 1, ghT0); err != nil {
		t.Fatal(err)
	}
	// 別の登録のインストールの時刻は変えない。
	if err := f.gh.MarkInstallationPolled(ctx, appA.Registration, 3, ghT0); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.SaveInstallation(ctx, inst(1, appA)); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.ReplaceInstallations(ctx, appA.Registration, []github.Installation{inst(1, appA)}); err != nil {
		t.Fatal(err)
	}
	got, err = f.gh.PolledInstallations(ctx, appA.Registration)
	if err != nil || len(got) != 1 || !got[0].PolledAt.Equal(ghT0) {
		t.Errorf("after re-recording = %+v, %v; want polled_at kept", got, err)
	}
	if got, err := f.gh.PolledInstallations(ctx, appB.Registration); err != nil || len(got) != 1 || !got[0].PolledAt.IsZero() {
		t.Errorf("B = %+v, %v; want polled_at untouched", got, err)
	}

	f.savePR(t, f.a, 20, 1, github.PRStateOpen, false, "a")
	renamed := f.savePR(t, f.a, 20, 2, github.PRStateOpen, true, "b")
	renamed.RepositoryName = "o/renamed"
	if err := f.gh.SavePullRequest(ctx, renamed); err != nil {
		t.Fatal(err)
	}
	f.savePR(t, f.a, 10, 3, github.PRStateOpen, false, "c")
	f.savePR(t, f.a, 30, 4, github.PRStateMerged, false, "d")
	f.savePR(t, f.b, 40, 5, github.PRStateOpen, false, "e")
	repos, err := f.gh.OpenPullRequestRepositories(ctx, wsID(f.a))
	if err != nil || len(repos) != 2 || repos[0].ID != 10 || repos[1].ID != 20 || repos[0].FullName != "o/a" {
		t.Errorf("OpenPullRequestRepositories = %+v, %v; want 10 and 20 once each", repos, err)
	}
	for _, tt := range []struct {
		ws   access.WorkspaceScope
		repo github.RepositoryID
		want []int
	}{{f.a, 20, []int{1, 2}}, {f.a, 30, []int{4}}, {f.b, 20, []int{}}} {
		got, err := f.gh.StoredPullRequestNumbers(ctx, wsID(tt.ws), tt.repo)
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("StoredPullRequestNumbers(%d) = %v, %v; want %v", tt.repo, got, err, tt.want)
		}
	}
}

func TestGitHubRepository_LinkKinds(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	tk, human := f.newTask(t, f.pub, 1, "自動"), f.newTask(t, f.pub, 2, "手")
	f.save(t, f.pub, tk)
	f.save(t, f.pub, human)
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1")
	if ok, err := f.gh.Link(ctx, tk.WorkspaceID, tk.ID, pr.ID, activity.ActorGitHub, github.LinkRefs); err != nil || !ok {
		t.Fatalf("link refs = %v, %v", ok, err)
	}
	if ok, err := f.gh.Link(ctx, human.WorkspaceID, human.ID, pr.ID, activity.ActorUser, github.LinkCloses); err != nil || !ok {
		t.Fatalf("link by user = %v, %v", ok, err)
	}
	want := []appgithub.LinkedTask{
		{Task: tk.ID, Project: f.pub.ID, Kind: github.LinkRefs, Manual: false},
		{Task: human.ID, Project: f.pub.ID, Kind: github.LinkCloses, Manual: true},
	}
	slices.SortFunc(want, func(a, b appgithub.LinkedTask) int { return bytes.Compare(a.Task[:], b.Task[:]) })
	if got, err := f.gh.LinkedTaskIDs(ctx, pr.ID); err != nil || !slices.Equal(got, want) {
		t.Fatalf("linked = %+v, %v", got, err)
	}
	ps := ownerScope(f.pub, f.a)
	views, err := f.gh.TaskPullRequests(ctx, ps, tk.ID)
	if err != nil || len(views) != 1 || views[0].Kind != github.LinkRefs {
		t.Fatalf("views = %+v, %v", views, err)
	}

	// 別のワークスペースの ID では種類を変えない。
	if err := f.gh.SetLinkKind(ctx, wsID(f.b), tk.ID, pr.ID, github.LinkCloses); err != nil {
		t.Fatal(err)
	}
	if views, err = f.gh.TaskPullRequests(ctx, ps, tk.ID); err != nil || len(views) != 1 || views[0].Kind != github.LinkRefs {
		t.Fatalf("views after set in another workspace = %+v, %v", views, err)
	}
	if err := f.gh.SetLinkKind(ctx, tk.WorkspaceID, tk.ID, pr.ID, github.LinkCloses); err != nil {
		t.Fatal(err)
	}
	if views, err = f.gh.TaskPullRequests(ctx, ps, tk.ID); err != nil || len(views) != 1 || views[0].Kind != github.LinkCloses {
		t.Fatalf("views after set = %+v, %v", views, err)
	}
	got, err := f.gh.LinkedTaskIDs(ctx, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("linked = %+v", got)
	}
	for _, l := range got {
		if l.Kind != github.LinkCloses {
			t.Errorf("kind after set = %+v", l)
		}
	}
}

func TestGitHubRepository_CountForTaskClosesOnly(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	both, refsOnly := f.newTask(t, f.pub, 1, "両方"), f.newTask(t, f.pub, 2, "参照だけ")
	f.save(t, f.pub, both)
	f.save(t, f.pub, refsOnly)
	merged := f.savePR(t, f.a, 10, 1, github.PRStateMerged, false, "sha-m")
	open := f.savePR(t, f.a, 10, 2, github.PRStateOpen, false, "sha-o")
	for _, l := range []struct {
		tk   task.Task
		pr   github.PullRequest
		kind github.LinkKind
	}{{both, merged, github.LinkCloses}, {both, open, github.LinkRefs}, {refsOnly, merged, github.LinkRefs}} {
		if _, err := f.gh.Link(ctx, l.tk.WorkspaceID, l.tk.ID, l.pr.ID, activity.ActorGitHub, l.kind); err != nil {
			t.Fatal(err)
		}
	}
	ps := ownerScope(f.pub, f.a)
	got, err := f.gh.CountForTask(ctx, ps, both.ID)
	if err != nil || got != (github.PullRequestCounts{Merged: 1}) || !got.AllMerged() {
		t.Errorf("count = %+v, %v", got, err)
	}
	got, err = f.gh.CountForTask(ctx, ps, refsOnly.ID)
	if err != nil || got.Total() != 0 || got.AllMerged() {
		t.Errorf("refs only count = %+v, %v", got, err)
	}
	counts, err := f.gh.CountsForTasks(ctx, ps, []task.ID{both.ID})
	if err != nil || counts[both.ID] != (github.PullRequestCounts{Open: 1, Merged: 1}) {
		t.Errorf("display counts = %+v, %v", counts, err)
	}
}

func TestGitHubRepository_CommentID(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	p := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1")
	if err := f.gdb.Exec("UPDATE pull_requests SET comment_id = 77 WHERE id = ?", uuid.UUID(p.ID)).Error; err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.FindPullRequestForUpdate(ctx, p.WorkspaceID, p.Repository, p.Number)
	if err != nil || got.CommentID != 77 {
		t.Fatalf("read comment id = %d, %v", got.CommentID, err)
	}
	p.CommentID, p.Title = 5, "更新"
	if err := f.gh.SavePullRequest(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, err = f.gh.FindPullRequestForUpdate(ctx, p.WorkspaceID, p.Repository, p.Number)
	if err != nil || got.CommentID != 77 || got.Title != "更新" {
		t.Errorf("after save = %+v, %v", got, err)
	}
}

// 依頼を積み直すと 1 行のまま attempts が 0・次の時刻が積んだ時刻に戻る。Ready は時刻で絞って古い順に返す。
// Retry で次の時刻が後ろになると出なくなり、Finish で消える。
func TestGitHubRepository_CommentRequests(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	p1 := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1")
	p2 := f.savePR(t, f.a, 10, 2, github.PRStateOpen, false, "sha-2")
	ws := wsID(f.a)

	if err := f.gh.RequestComment(ctx, ws, p1.ID, ghT0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.RequestComment(ctx, ws, p2.ID, ghT0); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.ReadyCommentRequests(ctx, ghT0.Add(time.Hour), 10)
	if err != nil || len(got) != 2 || got[0].PullRequest != p2.ID || got[1].PullRequest != p1.ID || got[0].Workspace != ws {
		t.Fatalf("ready = %+v, %v", got, err)
	}
	if got, err = f.gh.ReadyCommentRequests(ctx, ghT0, 10); err != nil || len(got) != 1 || got[0].PullRequest != p2.ID {
		t.Fatalf("ready at t0 = %+v, %v", got, err)
	}
	r2 := got[0]
	if !r2.NextAttemptAt.Equal(ghT0) {
		t.Errorf("next attempt = %v, want %v", r2.NextAttemptAt, ghT0)
	}
	if got, err = f.gh.ReadyCommentRequests(ctx, ghT0.Add(time.Hour), 1); err != nil || len(got) != 1 {
		t.Fatalf("ready limit 1 = %+v, %v", got, err)
	}

	if err := f.gh.RetryCommentRequest(ctx, r2, 3, ghT0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err = f.gh.ReadyCommentRequests(ctx, ghT0.Add(time.Hour), 10); err != nil || len(got) != 1 || got[0].PullRequest != p1.ID {
		t.Fatalf("after retry = %+v, %v", got, err)
	}
	if got, err = f.gh.ReadyCommentRequests(ctx, ghT0.Add(3*time.Hour), 10); err != nil || len(got) != 2 || got[1].PullRequest != p2.ID || got[1].Attempts != 3 {
		t.Fatalf("after retry later = %+v, %v", got, err)
	}

	// 積み直すと attempts が 0 に戻り、行は増えない。
	if err := f.gh.RequestComment(ctx, ws, p2.ID, ghT0.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := f.gdb.Table("github_comment_requests").Count(&n).Error; err != nil || n != 2 {
		t.Fatalf("rows = %d, %v", n, err)
	}
	if got, err = f.gh.ReadyCommentRequests(ctx, ghT0.Add(5*time.Hour), 10); err != nil || len(got) != 2 || got[1].PullRequest != p2.ID || got[1].Attempts != 0 {
		t.Fatalf("after re-request = %+v, %v", got, err)
	}

	r1 := got[0]
	if err := f.gh.FinishCommentRequest(ctx, r1); err != nil {
		t.Fatal(err)
	}
	if got, err = f.gh.ReadyCommentRequests(ctx, ghT0.Add(5*time.Hour), 10); err != nil || len(got) != 1 || got[0].PullRequest != p2.ID {
		t.Fatalf("after finish = %+v, %v", got, err)
	}
	if err := f.gh.FinishCommentRequest(ctx, r1); err != nil {
		t.Errorf("finish twice: %v", err)
	}
}

// FinishCommentRequest・RetryCommentRequest は、読んだ後に積み直された(失敗の回数か次の時刻が変わった)依頼には何も
// しない。TouchCommentRequest はある依頼だけを今に戻し、無い依頼を積まない。
func TestGitHubRepository_CommentRequestsConditional(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	p1 := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1")
	p2 := f.savePR(t, f.a, 10, 2, github.PRStateOpen, false, "sha-2")
	ws := wsID(f.a)
	ready := func() []appgithub.CommentRequest {
		t.Helper()
		got, err := f.gh.ReadyCommentRequests(ctx, ghT0.Add(24*time.Hour), 10)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if err := f.gh.RequestComment(ctx, ws, p1.ID, ghT0); err != nil {
		t.Fatal(err)
	}
	read := ready()[0]
	// 読んだ後に積み直される。
	if err := f.gh.RequestComment(ctx, ws, p1.ID, ghT0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.FinishCommentRequest(ctx, read); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.RetryCommentRequest(ctx, read, 1, ghT0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := ready(); len(got) != 1 || got[0].Attempts != 0 || !got[0].NextAttemptAt.Equal(ghT0.Add(time.Second)) {
		t.Fatalf("re-requested = %+v, want kept as re-requested", got)
	}

	// 失敗の後に、手の紐づけが今に戻す。
	if err := f.gh.RetryCommentRequest(ctx, ready()[0], 4, ghT0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.TouchCommentRequest(ctx, p1.ID, ghT0.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.TouchCommentRequest(ctx, p2.ID, ghT0); err != nil {
		t.Fatal(err)
	}
	got := ready()
	if len(got) != 1 || got[0].PullRequest != p1.ID || got[0].Attempts != 0 || !got[0].NextAttemptAt.Equal(ghT0.Add(2*time.Second)) {
		t.Errorf("touched = %+v, want only #1 at attempts 0", got)
	}
}

// CommentLinks は紐づいたタスクのキーと種類を、キーの文字列の順に返す。
func TestGitHubRepository_CommentLinks(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	t2, t10 := f.newTask(t, f.pub, 2, "二"), f.newTask(t, f.pub, 10, "十")
	f.save(t, f.pub, t2)
	f.save(t, f.pub, t10)
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1")
	if _, err := f.gh.Link(ctx, t2.WorkspaceID, t2.ID, pr.ID, activity.ActorGitHub, github.LinkRefs); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gh.Link(ctx, t10.WorkspaceID, t10.ID, pr.ID, activity.ActorGitHub, github.LinkCloses); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.CommentLinks(ctx, pr.ID)
	if err != nil || len(got) != 2 {
		t.Fatalf("links = %+v, %v", got, err)
	}
	if got[0].Key.String() != "PUB-10" || got[0].Kind != github.LinkCloses || got[1].Key.String() != "PUB-2" || got[1].Kind != github.LinkRefs {
		t.Errorf("links = %+v", got)
	}
	other := f.savePR(t, f.a, 10, 2, github.PRStateOpen, false, "sha-2")
	if got, err = f.gh.CommentLinks(ctx, other.ID); err != nil || len(got) != 0 {
		t.Errorf("no links = %+v, %v", got, err)
	}
}

// CommentLinks のキーはタスクの今のもの(別のプロジェクトへ移せば移した先のキー)。別のワークスペースの紐づけは
// 混ざらない(同じリポジトリ・番号の PR も、紐づけの行とタスクのワークスペースが合わない行も)。
func TestGitHubRepository_CommentLinksCurrentKeyInWorkspace(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	tk := f.newTask(t, f.pub, 1, "移す")
	f.save(t, f.pub, tk)
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1")
	f.link(t, tk, pr)

	from, to := ownerScope(f.pub, f.a), ownerScope(f.priv, f.a)
	moved, err := tk.MoveTo(from, to, tk.Number)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Move(ctx, from, to, moved); err != nil {
		t.Fatal(err)
	}

	pubB := newProject(t, f.b, "PUB", project.VisibilityPublic)
	if err := f.repo.Create(ctx, pubB); err != nil {
		t.Fatal(err)
	}
	n, _ := task.NewNumber(2)
	title, _ := task.NewTitle("B")
	inB, err := task.Create(ownerScope(pubB, f.b), n, title, task.Body{}, status.Status{ID: status.NewID(), WorkspaceID: pubB.WorkspaceID}, task.Task{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Create(ctx, ownerScope(pubB, f.b), inB); err != nil {
		t.Fatal(err)
	}
	prB := f.savePR(t, f.b, 10, 1, github.PRStateOpen, false, "sha-1")
	f.link(t, inB, prB)
	// ワークスペース A の紐づけの行が B のタスクを指していても、CommentLinks には出さない。
	if _, err := f.gh.Link(ctx, wsID(f.a), inB.ID, pr.ID, activity.ActorGitHub, github.LinkCloses); err != nil {
		t.Fatal(err)
	}

	got, err := f.gh.CommentLinks(ctx, pr.ID)
	if err != nil || len(got) != 1 || got[0].Key.String() != "PRIV-1" || got[0].Kind != github.LinkCloses {
		t.Errorf("links of A = %+v, %v; want PRIV-1 only", got, err)
	}
	if got, err = f.gh.CommentLinks(ctx, prB.ID); err != nil || len(got) != 1 || got[0].Key.String() != "PUB-2" {
		t.Errorf("links of B = %+v, %v; want PUB-2 only", got, err)
	}
}

// SavePullRequestComment は comment_id だけを書き、FindPullRequest が読む。無ければ ErrNotFound。
func TestGitHubRepository_SavePullRequestComment(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	p := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1")
	if err := f.gh.SavePullRequestComment(ctx, p.ID, 99); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.FindPullRequest(ctx, p.ID)
	if err != nil || got.CommentID != 99 || got.Title != p.Title || got.Number != p.Number {
		t.Fatalf("find = %+v, %v", got, err)
	}
	if _, err := f.gh.FindPullRequest(ctx, github.NewPullRequestID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing: err = %v, want ErrNotFound", err)
	}
}
