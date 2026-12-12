package appgithub_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type pollEnv struct {
	repo   *githubtest.Repo
	api    *githubtest.API
	poller *appgithub.Poller
	now    time.Time
}

// newPollEnv はリポジトリ 10・12 をプロジェクトに紐づけ、11 は紐づけないインストールを用意する。
func newPollEnv(t *testing.T) *pollEnv {
	t.Helper()
	ctx := context.Background()
	ws, pid := workspace.ID(uuid.New()), uuid.New()
	e := &pollEnv{repo: githubtest.NewRepo(), api: &githubtest.API{}, now: t0}
	in := github.Installation{ID: 1, WorkspaceID: ws, Account: "acct-a", AccountType: github.AccountOrganization}
	repos := []github.Repository{{ID: 10, FullName: "acct-a/x"}, {ID: 11, FullName: "acct-a/y"}, {ID: 12, FullName: "acct-a/z"}}
	if err := e.repo.BindInstallation(ctx, in, repos); err != nil {
		t.Fatal(err)
	}
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(ws), user.ID(uuid.New()).Principal(), access.RoleAdmin), pid, access.ProjectRoleOwner)
	all := e.repo.Repositories(1)
	bound := []appgithub.ProjectRepository{{Repository: all[0], Default: true}, {Repository: all[2]}}
	if err := e.repo.SetProjectRepositories(ctx, ps, bound); err != nil {
		t.Fatal(err)
	}
	e.poller = appgithub.NewPoller(e.repo, e.api, func() time.Time { return e.now })
	return e
}

func obs(repo int64, number int, sha string, updated time.Time) github.PullRequestObservation {
	return github.PullRequestObservation{Repository: github.RepositoryID(repo), Number: number, HeadSHA: sha, State: github.PRStateOpen, UpdatedAt: updated}
}

// polled は poll の配信を、配信 ID・本文つきで返す。
func (e *pollEnv) polled(t *testing.T) []appgithub.PollPayload {
	t.Helper()
	out := []appgithub.PollPayload{}
	for _, d := range e.repo.Deliveries() {
		if d.Event != appgithub.PollEvent || !strings.HasPrefix(d.ID, "poll:") {
			t.Fatalf("delivery = %+v, want a poll delivery with a poll: id", d.Delivery)
		}
		if _, err := uuid.Parse(strings.TrimPrefix(d.ID, "poll:")); err != nil {
			t.Fatalf("delivery id %q: %v", d.ID, err)
		}
		var p appgithub.PollPayload
		if err := json.Unmarshal(d.Payload, &p); err != nil {
			t.Fatalf("payload: %v", err)
		}
		out = append(out, p)
	}
	return out
}

func TestPoller_OnlyRecentlyUpdated(t *testing.T) {
	e := newPollEnv(t)
	recent := obs(10, 3, "c", t0.Add(-5*time.Minute))
	recent.CreatedAt = t0.Add(-5 * time.Minute)
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{10: {
		recent,
		obs(10, 2, "b", t0.Add(-15*time.Minute)),
		obs(10, 1, "a", t0.Add(-11*time.Minute)),
	}}
	// polled_at が無ければ、古いものも含めてすべてを配信にする。
	if err := e.poller.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := e.polled(t)
	if len(got) != 3 {
		t.Fatalf("first poll deliveries = %d, want 3", len(got))
	}
	// 初回のポーリングは基準線なので、新しく作られた PR でも変化を出させない。
	for _, p := range got {
		if p.Announce {
			t.Errorf("first poll announced #%d", p.Observation.Number)
		}
	}
	if !e.repo.PolledAt(10).Equal(t0) {
		t.Errorf("polled_at = %v", e.repo.PolledAt(10))
	}

	// 前回 − 10 分より古い PR は配信にしない。
	e.now = t0.Add(5 * time.Minute) // 基準は t0 - 10 分 = t0-10m。#3(-5m)だけが新しい。
	e.repo.SetPolledAt(10, t0)
	before := len(e.repo.Deliveries())
	if err := e.poller.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	all := e.polled(t)
	if got := len(all) - before; got != 1 || all[before].Observation.Number != 3 {
		t.Fatalf("second poll added %d deliveries (%+v), want only #3", got, all[before:])
	}
	// 前回 − 10 分より後に作られた PR には Announce を立てる。作成の時刻は配信の本文を往復する。
	if p := all[before]; !p.Announce || !p.Observation.CreatedAt.Equal(recent.CreatedAt) {
		t.Errorf("second poll payload = %+v, want announce with created_at", p)
	}
	if !e.repo.PolledAt(10).Equal(e.now) {
		t.Errorf("polled_at = %v, want the poll's start %v", e.repo.PolledAt(10), e.now)
	}
}

func TestPoller_FetchesReviewsAndChecks(t *testing.T) {
	e := newPollEnv(t)
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{10: {obs(10, 7, "sha7", t0)}}
	e.api.ReviewsOf = map[int][]github.ReviewObservation{7: {{Reviewer: 5, ReviewID: 9, State: github.ReviewStateApproved, SubmittedAt: t0}}}
	e.api.ChecksOf = map[string][]github.CheckObservation{"sha7": {{Repository: 10, SHA: "sha7", Key: "check_suite:1", State: github.CheckSuccess, UpdatedAt: t0}}}
	if err := e.poller.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := e.polled(t)
	if len(got) != 1 || len(got[0].Reviews) != 1 || got[0].Reviews[0].State != github.ReviewStateApproved ||
		len(got[0].Checks) != 1 || got[0].Checks[0].Key != "check_suite:1" || got[0].Observation.HeadSHA != "sha7" {
		t.Fatalf("payload = %+v", got)
	}
	// 配信の本文は Go のフィールド名に依存しない。
	var raw map[string]any
	if err := json.Unmarshal(e.repo.Deliveries()[0].Payload, &raw); err != nil || raw["observation"] == nil || raw["reviews"] == nil || raw["checks"] == nil {
		t.Errorf("stored keys = %v, %v", raw, err)
	}
}

func TestPoller_RepoErrorContinues(t *testing.T) {
	e := newPollEnv(t)
	e.api.RecentErr = map[github.RepositoryID]error{10: errors.New("rate limited")}
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{12: {obs(12, 1, "a", t0)}}
	if err := e.poller.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := e.polled(t); len(got) != 1 || got[0].Observation.Repository != 12 {
		t.Fatalf("deliveries = %+v", got)
	}
	if !e.repo.PolledAt(10).IsZero() {
		t.Errorf("failed repository polled_at = %v, want unchanged", e.repo.PolledAt(10))
	}
	if !e.repo.PolledAt(12).Equal(t0) {
		t.Errorf("second repository polled_at = %v", e.repo.PolledAt(12))
	}
}

func TestPoller_OnlyBoundRepositories(t *testing.T) {
	e := newPollEnv(t)
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{11: {obs(11, 1, "a", t0)}}
	if err := e.poller.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, id := range e.api.RecentRead {
		if id == 11 {
			t.Error("polled a repository that is not bound to any project")
		}
	}
	if len(e.repo.Deliveries()) != 0 || !e.repo.PolledAt(11).IsZero() {
		t.Errorf("deliveries = %d, polled_at = %v", len(e.repo.Deliveries()), e.repo.PolledAt(11))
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
	if _, ok := e.repo.PullRequest(10, 1); ok {
		t.Error("a corrupt delivery stored a pull request")
	}
}
