package appgithub_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// pollBase はポーリングのテストの前回の時刻(10:00)。
var pollBase = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

type pollEnv struct {
	appEnv
	app     github.App
	autofix *githubtest.Autofix
	poller  *appgithub.Poller
}

// newPollEnv は、ワークスペース ws に App(持ち主は your-org。ID 9)を登録し、GitHub の側に持ち主のインストール 1 と、
// そのリポジトリ 10・11・12 を置く。ポーリングは本物の Service で App と API を引き、インストールを同期する。
func newPollEnv(t *testing.T) pollEnv {
	t.Helper()
	e := pollEnv{appEnv: newAppEnv(t), autofix: githubtest.NewAutofix()}
	*e.now = pollBase.Add(5 * time.Minute)
	e.registerIn(t, e.ws)
	e.app = mustStored(t, e.appEnv).App
	e.api.AppInstalls = []github.Installation{{ID: 1, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}}
	e.api.Repos = map[github.InstallationID][]github.Repository{1: {
		{ID: 10, FullName: "your-org/x"}, {ID: 11, FullName: "your-org/y"}, {ID: 12, FullName: "your-org/z"},
	}}
	e.poller = appgithub.NewPoller(e.repo, e.appSvc, e.autofix, func() time.Time { return *e.now })
	return e
}

// registerIn は admin でワークスペース ws に App を登録する。
func (e pollEnv) registerIn(t *testing.T, ws workspace.ID) {
	t.Helper()
	ctx := context.Background()
	u, _, err := e.appSvc.StartAppManifest(ctx, e.admin.ID, ws, orgInput())
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", parsed.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
}

// seedInstallation は App の持ち主のインストール id を記録済みにする。
func (e pollEnv) seedInstallation(id github.InstallationID) {
	e.repo.SeedInstallation(github.Installation{
		ID: id, Registration: e.app.Registration, WorkspaceID: e.ws, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization,
	})
}

// pushed はリポジトリ id の pushed_at を at にする。
func (e pollEnv) pushed(id github.RepositoryID, at time.Time) {
	for in, rs := range e.api.Repos {
		for i := range rs {
			if rs[i].ID == id {
				e.api.Repos[in][i].PushedAt = at
			}
		}
	}
}

// storePR はワークスペース ws に、リポジトリ repo の保存済みのプルリクエストを置く。
func (e pollEnv) storePR(ws workspace.ID, repo github.RepositoryID, number int, state github.PRState) {
	e.repo.SeedPullRequest(github.PullRequest{
		ID: github.PullRequestID(uuid.New()), WorkspaceID: ws, Repository: repo, Number: number, State: state,
	})
}

func (e pollEnv) poll(t *testing.T) {
	t.Helper()
	if err := e.poller.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.api.CalledInTx {
		t.Error("GitHub API was called inside a transaction")
	}
}

func obs(repo int64, number int, created, updated time.Time) github.PullRequestObservation {
	return github.PullRequestObservation{
		Repository: github.RepositoryID(repo), Number: number, Title: "TM-1", HeadSHA: "sha", State: github.PRStateOpen, CreatedAt: created, UpdatedAt: updated,
	}
}

// polled は poll の配信を本文とともに返す。配信 ID は poll:{登録 ID}:{ポーリングを始めた時刻の時の Unix 秒}:{本文の
// SHA-256 の hex}。
func (e pollEnv) polled(t *testing.T) ([]githubtest.DeliveryState, []appgithub.PollPayload) {
	t.Helper()
	ds := e.repo.Deliveries()
	out := make([]appgithub.PollPayload, 0, len(ds))
	for _, d := range ds {
		if d.Event != appgithub.PollEvent || !strings.HasPrefix(d.ID, "poll:") {
			t.Fatalf("delivery = %+v, want a poll delivery with a poll: id", d.Delivery)
		}
		sum := sha256.Sum256(d.Payload)
		if want := fmt.Sprintf("poll:%s:%d:%s", d.Registration, d.ReceivedAt.Truncate(time.Hour).Unix(), hex.EncodeToString(sum[:])); d.ID != want {
			t.Fatalf("delivery id %q, want %q", d.ID, want)
		}
		var p appgithub.PollPayload
		if err := json.Unmarshal(d.Payload, &p); err != nil {
			t.Fatalf("payload: %v", err)
		}
		out = append(out, p)
	}
	return ds, out
}

func sortedRead(ids []github.RepositoryID) []github.RepositoryID {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// 初回(polled_at が無い)は、保存済みでオープンの PR があるリポジトリだけを読み、基準線として変化を出させない。
// 最近 push されたリポジトリ・閉じた PR だけのリポジトリ・別のワークスペースの PR のリポジトリは読まない。
func TestPoll_FirstRoundBaseline(t *testing.T) {
	e := newPollEnv(t)
	recent := e.now.Add(-time.Minute)
	e.pushed(10, recent)
	e.pushed(11, recent)
	e.storePR(e.ws, 12, 1, github.PRStateOpen)
	e.storePR(e.ws, 11, 2, github.PRStateClosed)
	e.storePR(e.other, 10, 3, github.PRStateOpen)
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{
		10: {obs(10, 3, recent, recent)}, 11: {obs(11, 2, recent, recent)},
		12: {obs(12, 1, recent, recent), obs(12, 4, pollBase.Add(-24*time.Hour), pollBase.Add(-24*time.Hour))},
	}
	e.poll(t)
	if got := sortedRead(e.api.RecentRead); !slices.Equal(got, []github.RepositoryID{12}) {
		t.Fatalf("read repositories = %v, want only 12", got)
	}
	_, ps := e.polled(t)
	if len(ps) != 2 {
		t.Fatalf("deliveries = %+v, want every pull request of 12", ps)
	}
	for _, p := range ps {
		if p.Announce {
			t.Errorf("first round announced #%d", p.Observation.Number)
		}
	}
	if got := e.repo.PolledAt(1); !got.Equal(*e.now) {
		t.Errorf("polled_at = %v, want %v", got, *e.now)
	}
}

// 2 回目からは、pushed_at が polled_at − 10 分より後のリポジトリと、保存済みでオープンの PR があるリポジトリの和を読む。
// PR は updated_at が polled_at − 10 分より後のものだけを配信にし、その後に作られたものには Announce を立てる。
// インストールで見えないリポジトリの PR は読まずに、失敗にもしない。
func TestPoll_RecentlyPushed(t *testing.T) {
	e := newPollEnv(t)
	e.seedInstallation(1)
	e.repo.SetPolledAt(1, pollBase)
	e.pushed(10, pollBase.Add(-5*time.Minute))  // 09:55 → 対象
	e.pushed(11, pollBase.Add(-20*time.Minute)) // 09:40 → 対象でない
	e.pushed(12, pollBase.Add(-20*time.Minute)) // 09:40 だが保存済みでオープンの PR がある → 対象
	e.storePR(e.ws, 12, 5, github.PRStateOpen)
	e.storePR(e.ws, 13, 6, github.PRStateOpen) // インストールで見えないリポジトリ
	fresh := pollBase.Add(-5 * time.Minute)
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{
		10: {obs(10, 1, fresh, fresh), obs(10, 2, pollBase.Add(-time.Hour), pollBase.Add(-30*time.Minute))},
		11: {obs(11, 3, fresh, fresh)},
		12: {obs(12, 5, pollBase.Add(-24*time.Hour), pollBase.Add(-2*time.Minute))},
	}
	e.poll(t)
	if got := sortedRead(e.api.RecentRead); !slices.Equal(got, []github.RepositoryID{10, 12}) {
		t.Fatalf("read repositories = %v, want 10 and 12", got)
	}
	_, ps := e.polled(t)
	got := map[int]bool{}
	for _, p := range ps {
		got[p.Observation.Number] = p.Announce
	}
	if announce5, ok := got[5]; len(got) != 2 || !got[1] || !ok || announce5 {
		t.Errorf("deliveries (number → announce) = %v, want #1 announced and #5 not", got)
	}
	if at := e.repo.PolledAt(1); !at.Equal(*e.now) {
		t.Errorf("polled_at = %v, want %v", at, *e.now)
	}
}

// ポーリングの始めに App のインストールを同期する。持ち主でないアカウントのインストールは記録せず、ポーリングもしない。
// GitHub に無くなったインストールは消え、ポーリングされない。
func TestPoll_SyncsInstallations(t *testing.T) {
	e := newPollEnv(t)
	e.api.AppInstalls = append(e.api.AppInstalls, github.Installation{ID: 2, AccountID: 10, Account: "stranger", AccountType: github.AccountUser})
	e.api.Repos[2] = []github.Repository{{ID: 20, FullName: "stranger/x"}}
	e.seedInstallation(3)
	e.api.Repos[3] = []github.Repository{{ID: 30, FullName: "your-org/gone"}}
	e.storePR(e.ws, 20, 1, github.PRStateOpen)
	e.storePR(e.ws, 30, 1, github.PRStateOpen)
	e.poll(t)
	if in, ok := e.repo.Installation(1); !ok || in.Registration != e.app.Registration || in.WorkspaceID != e.ws {
		t.Errorf("owner's installation = %+v, %v", in, ok)
	}
	if _, ok := e.repo.Installation(2); ok {
		t.Error("another account's installation was recorded")
	}
	if _, ok := e.repo.Installation(3); ok {
		t.Error("an installation gone from GitHub was kept")
	}
	if got := e.api.RepositoriesRead(); !slices.Equal(got, []github.InstallationID{1}) {
		t.Errorf("listed installations = %v, want only 1", got)
	}
}

// 1 つのインストールのリポジトリの一覧が読めなくても次のインストールに進み、失敗したほうの polled_at は進めない。
// 1 つのリポジトリの PR が読めなくても次のリポジトリに進み、そのインストールの polled_at は進めない。
func TestPoll_InstallationFailure(t *testing.T) {
	t.Run("installation", func(t *testing.T) {
		e := newPollEnv(t)
		e.api.AppInstalls = append(e.api.AppInstalls, github.Installation{ID: 4, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization})
		e.api.Repos[4] = []github.Repository{{ID: 40, FullName: "your-org/w", PushedAt: e.now.Add(-time.Minute)}}
		for _, id := range []github.InstallationID{1, 4} {
			e.seedInstallation(id)
			e.repo.SetPolledAt(id, pollBase)
		}
		e.api.RepositoriesErr = map[github.InstallationID]error{1: errors.New("rate limited")}
		e.poll(t)
		if got := e.repo.PolledAt(1); !got.Equal(pollBase) {
			t.Errorf("failed installation polled_at = %v, want unchanged", got)
		}
		if got := e.repo.PolledAt(4); !got.Equal(*e.now) {
			t.Errorf("next installation polled_at = %v, want %v", got, *e.now)
		}
		if got := e.api.RecentRead; !slices.Equal(got, []github.RepositoryID{40}) {
			t.Errorf("read repositories = %v, want 40", got)
		}
	})
	t.Run("repository", func(t *testing.T) {
		e := newPollEnv(t)
		e.seedInstallation(1)
		e.repo.SetPolledAt(1, pollBase)
		e.pushed(10, e.now.Add(-time.Minute))
		e.pushed(12, e.now.Add(-time.Minute))
		e.api.RecentErr = map[github.RepositoryID]error{10: errors.New("rate limited")}
		e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{12: {obs(12, 1, *e.now, *e.now)}}
		e.poll(t)
		if _, ps := e.polled(t); len(ps) != 1 || ps[0].Observation.Repository != 12 {
			t.Errorf("deliveries = %+v, want #1 of 12", ps)
		}
		if got := e.repo.PolledAt(1); !got.Equal(pollBase) {
			t.Errorf("polled_at = %v, want unchanged", got)
		}
	})
}

// 書いた配信の登録とワークスペースは、インストールの App のもの。
func TestPoll_DeliveryCarriesWorkspace(t *testing.T) {
	e := pollEnv{appEnv: newAppEnv(t), autofix: githubtest.NewAutofix()}
	e.registerIn(t, e.other)
	stored, ok := e.repo.StoredApp(e.other)
	if !ok {
		t.Fatal("no app")
	}
	e.api.AppInstalls = []github.Installation{{ID: 1, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}}
	e.api.Repos = map[github.InstallationID][]github.Repository{1: {{ID: 10, FullName: "your-org/x"}, {ID: 11, FullName: "your-org/y"}}}
	e.poller = appgithub.NewPoller(e.repo, e.appSvc, e.autofix, func() time.Time { return *e.now })
	e.storePR(e.other, 10, 1, github.PRStateOpen)
	e.storePR(e.ws, 11, 2, github.PRStateOpen) // App の無いワークスペースの PR は読まない
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{
		10: {obs(10, 1, *e.now, *e.now)}, 11: {obs(11, 2, *e.now, *e.now)},
	}
	e.poll(t)
	ds, _ := e.polled(t)
	if len(ds) != 1 {
		t.Fatalf("deliveries = %+v, want 1", ds)
	}
	if d := ds[0]; d.Registration != stored.App.Registration || d.Workspace != e.other {
		t.Errorf("delivery registration = %v, workspace = %v, want %v, %v", d.Registration, d.Workspace, stored.App.Registration, e.other)
	}
}

// 未知のレビュー・CI の状態の poll 配信は、試し直さずに失敗にする。
func TestIngest_CorruptPollStates(t *testing.T) {
	e := newIngestEnv(t)
	base := func(extra string) string {
		return `{"observation":{"repository":10,"number":1,"state":"open","updated_at":"2026-01-01T00:00:00Z"}` + extra + `}`
	}
	e.deliver(t, "r", appgithub.PollEvent, base(`,"reviews":[{"reviewer":1,"review_id":1,"state":"weird","submitted_at":"2026-01-01T00:00:00Z"}]`))
	e.deliver(t, "c", appgithub.PollEvent, base(`,"checks":[{"repository":10,"sha":"x","key":"k","state":"weird","updated_at":"2026-01-01T00:00:00Z"}]`))
	e.drain(t)
	for _, id := range []string{"r", "c"} {
		if d := e.state(t, id); d.FailedAt.IsZero() || d.Attempts != 1 {
			t.Errorf("delivery %s = %+v, want failed at once", id, d)
		}
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 1); ok {
		t.Error("a corrupt delivery stored a pull request")
	}
}

// 同じ観測は、同じ時間のうちは何度ポーリングしても配信を 1 件だけにする(配信 ID が本文で決まる)。次の時間には
// 取り直す(失敗した配信を試し直すため)。観測が変われば新しい配信にする。
func TestPoll_SameObservationDeliveredOnce(t *testing.T) {
	e := newPollEnv(t)
	e.seedInstallation(1)
	e.repo.SetPolledAt(1, pollBase)
	e.pushed(10, e.now.Add(-time.Minute))
	e.api.RecentErr = map[github.RepositoryID]error{10: errors.New("boom")} // polled_at を進めない
	e.storePR(e.ws, 12, 1, github.PRStateOpen)
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{12: {obs(12, 1, *e.now, *e.now)}}
	e.poll(t)
	e.poll(t)
	if ds, _ := e.polled(t); len(ds) != 1 {
		t.Fatalf("deliveries = %d, want 1", len(ds))
	}
	*e.now = e.now.Add(time.Hour)
	e.poll(t)
	if ds, _ := e.polled(t); len(ds) != 2 {
		t.Fatalf("deliveries in the next hour = %d, want 2", len(ds))
	}
	changed := obs(12, 1, *e.now, *e.now)
	changed.HeadSHA = "sha2"
	e.api.Recent[12] = []github.PullRequestObservation{changed}
	e.poll(t)
	if ds, _ := e.polled(t); len(ds) != 3 {
		t.Errorf("deliveries after a change = %d, want 3", len(ds))
	}
}

// 保存が無く、タイトル・ブランチ名・本文にタスクのキーも無い PR は、レビューと CI を読まず、配信にもしない
// (取り込んでも何もしないため)。保存済みの PR は、キーが無くても配信にする(手で紐づけたもの)。
func TestPoll_SkipsPullRequestsThatCannotLink(t *testing.T) {
	e := newPollEnv(t)
	e.storePR(e.ws, 12, 1, github.PRStateOpen)
	stored, keyless, branch := obs(12, 1, *e.now, *e.now), obs(12, 2, *e.now, *e.now), obs(12, 3, *e.now, *e.now)
	stored.Title, keyless.Title, branch.Title, branch.HeadRef = "直す", "直す", "直す", "tm-3-fix"
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{12: {stored, keyless, branch}}
	e.poll(t)
	_, ps := e.polled(t)
	got := []int{}
	for _, p := range ps {
		got = append(got, p.Observation.Number)
	}
	if !slices.Equal(got, []int{1, 3}) {
		t.Errorf("delivered = %v, want #1 and #3", got)
	}
	if !slices.Equal(e.api.ReviewsRead, []int{1, 3}) {
		t.Errorf("reviews read = %v, want #1 and #3", e.api.ReviewsRead)
	}
}

// GitHub の呼び出しの上限に達したら、そのインストールのその回のポーリングを打ち切る(残りのリポジトリを読まない)。
func TestPoll_RateLimitedStopsInstallation(t *testing.T) {
	e := newPollEnv(t)
	e.seedInstallation(1)
	e.repo.SetPolledAt(1, pollBase)
	e.pushed(10, e.now.Add(-time.Minute))
	e.pushed(12, e.now.Add(-time.Minute))
	e.api.RecentErr = map[github.RepositoryID]error{10: fmt.Errorf("recent: %w", github.ErrRateLimited)}
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{12: {obs(12, 1, *e.now, *e.now)}}
	e.poll(t)
	if !slices.Equal(e.api.RecentRead, []github.RepositoryID{10}) {
		t.Errorf("read repositories = %v, want only 10", e.api.RecentRead)
	}
	if got := e.repo.PolledAt(1); !got.Equal(pollBase) {
		t.Errorf("polled_at = %v, want unchanged", got)
	}
}
