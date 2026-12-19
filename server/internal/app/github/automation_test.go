package appgithub_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// renovateUser は配信の pull_request の user の Renovate のボット。
var renovateUser = map[string]any{"id": github.RenovateBotID, "login": "renovate[bot]", "type": "Bot"}

// suiteEvent はリポジトリ 10 のコミット sha の check_suite の配信(id は check suite の ID)。
func suiteEvent(id int64, sha, status, conclusion string, at time.Time) string {
	var c any
	if conclusion != "" {
		c = conclusion
	}
	return mustJSON(map[string]any{
		"action":      "completed",
		"check_suite": map[string]any{"id": id, "head_sha": sha, "status": status, "conclusion": c, "updated_at": at},
		"repository":  map[string]any{"id": 10}, "installation": map[string]any{"id": 1},
	})
}

// renovatePoll はリポジトリ 10 の Renovate の PR(キー無し)のポーリングの配信。
func renovatePoll(number int, sha string, updated time.Time, checks []github.CheckObservation) string {
	return mustJSON(appgithub.PollPayload{Observation: github.PullRequestObservation{
		Repository: 10, RepositoryName: "acct-a/x", Number: number, Title: "chore(deps): update go", HeadRef: "renovate/go",
		HeadSHA: sha, URL: fmt.Sprintf("https://github.example/acct-a/x/pull/%d", number), State: github.PRStateOpen, UpdatedAt: updated,
		Author: github.Author{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true},
	}, Checks: checks})
}

// キーの無い Renovate の PR は、リポジトリの自動修正がオンなら保存する(紐づけは無い)。オフのリポジトリでは保存しない。
func TestIngest_StoresUnkeyedRenovatePR(t *testing.T) {
	e := newIngestEnv(t)
	e.autofix.Enable(e.ws, 10, t0)
	e.push(t, "pull_request", prEvent(prFields{
		Action: "opened", Number: 7, Title: "chore(deps): update go", Ref: "renovate/go", SHA: "abc", State: "open", Updated: t1, User: renovateUser,
	}))
	if got := e.pr(t, 7); !got.Author.Is(github.RenovateBotID) || got.HeadSHA != "abc" {
		t.Errorf("stored = %+v", got)
	}
	if got := e.tasks.Links(); len(got) != 0 {
		t.Errorf("links = %+v, want none", got)
	}

	e.push(t, "pull_request", prEvent(prFields{
		Action: "opened", Repo: 11, Number: 8, Title: "chore(deps): update node", SHA: "def", State: "open", Updated: t1, User: renovateUser,
		URL: "https://github.example/acct-a/r11/pull/8",
	}))
	if _, ok := e.repo.PullRequest(e.ws, 11, 8); ok {
		t.Error("an unkeyed Renovate PR of a repository without autofix was stored")
	}
}

// 人の(と、ほかのボットの)キーの無い PR は、自動修正がオンのリポジトリでも保存しない。
func TestIngest_IgnoresUnkeyedHumanPR(t *testing.T) {
	e := newIngestEnv(t)
	e.autofix.Enable(e.ws, 10, t0)
	e.push(t, "pull_request", prEvent(prFields{
		Action: "opened", Number: 7, Title: "直す", SHA: "abc", State: "open", Updated: t1, User: map[string]any{"id": 42, "login": "alice", "type": "User"},
	}))
	e.push(t, "pull_request", prEvent(prFields{
		Action: "opened", Number: 8, Title: "bump", SHA: "def", State: "open", Updated: t1,
		User: map[string]any{"id": 49699333, "login": "dependabot[bot]", "type": "Bot"},
	}))
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 9, Title: "作者なし", SHA: "ghi", State: "open", Updated: t1}))
	for _, n := range []int{7, 8, 9} {
		if _, ok := e.repo.PullRequest(e.ws, 10, n); ok {
			t.Errorf("#%d was stored", n)
		}
	}
}

// 保存した Renovate の PR の CI が失敗に変わると、依頼を 1 件積む(Webhook の check_suite)。失敗のまま・同じ SHA の
// 2 度目の失敗では増えない。キーで紐づいた Renovate の PR でも積み、人の PR では積まない。
func TestIngest_EnqueuesOnFailureTransition(t *testing.T) {
	e := newIngestEnv(t)
	e.autofix.Enable(e.ws, 10, t0)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 7, Title: "update go", SHA: "abc", State: "open", Updated: t1, User: renovateUser}))
	e.push(t, "check_suite", suiteEvent(1, "abc", "in_progress", "", t1))
	if got := e.repo.AutomationRequests(); len(got) != 0 {
		t.Fatalf("requests while pending = %+v", got)
	}
	e.push(t, "check_suite", suiteEvent(1, "abc", "completed", "failure", t2))
	got := e.repo.AutomationRequests()
	if len(got) != 1 {
		t.Fatalf("requests = %+v, want 1", got)
	}
	r := got[0]
	if r.PullRequest != e.pr(t, 7).ID || r.HeadSHA != "abc" || !r.Kind.IsRenovateCIFix() || !r.State.IsPending() || r.WorkspaceID != e.ws {
		t.Errorf("request = %+v", r)
	}
	if !r.FailedAt.Equal(t2) || !r.CreatedAt.Equal(*e.now) || !r.NextAttemptAt.Equal(*e.now) {
		t.Errorf("request times = %+v, want failed at %v", r, t2)
	}
	// 失敗のまま(別のチェックも失敗)、成功に戻ってまた失敗しても、同じ SHA なら 1 件のまま。
	e.push(t, "status", mustJSON(map[string]any{"sha": "abc", "state": "failure", "context": "ci/x", "updated_at": t2, "repository": map[string]any{"id": 10}, "installation": map[string]any{"id": 1}}))
	e.push(t, "status", mustJSON(map[string]any{"sha": "abc", "state": "success", "context": "ci/x", "updated_at": t3, "repository": map[string]any{"id": 10}, "installation": map[string]any{"id": 1}}))
	e.push(t, "check_suite", suiteEvent(1, "abc", "completed", "success", t3))
	e.push(t, "check_suite", suiteEvent(1, "abc", "completed", "failure", t3.Add(time.Minute)))
	if got := e.repo.AutomationRequests(); len(got) != 1 {
		t.Errorf("requests after repeated failures = %+v, want 1", got)
	}

	// キーで紐づいた Renovate の PR は積む。人の PR は積まない。
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 8, Title: "TM-1 update node", SHA: "k1", State: "open", Updated: t1, User: renovateUser}))
	e.push(t, "pull_request", prEvent(prFields{
		Action: "opened", Number: 9, Title: "TM-1 を直す", SHA: "h1", State: "open", Updated: t1, User: map[string]any{"id": 42, "login": "alice", "type": "User"},
	}))
	e.push(t, "check_suite", suiteEvent(2, "k1", "completed", "failure", t2))
	e.push(t, "check_suite", suiteEvent(3, "h1", "completed", "failure", t2))
	prs := []github.PullRequestID{}
	for _, r := range e.repo.AutomationRequests() {
		prs = append(prs, r.PullRequest)
	}
	if want := []github.PullRequestID{e.pr(t, 7).ID, e.pr(t, 8).ID}; !slices.Equal(prs, want) {
		t.Errorf("requested pull requests = %v, want #7 and #8", prs)
	}
}

// 自動修正をオンにした時刻より前に落ちた CI では積まない(GitHub のチェックの時刻で比べる)。オンにした後の初めての
// ポーリングで、前から落ちていた PR を CI ごと初めて保存しても積まない。オンにした後に新しい SHA で落ちれば積む。
func TestIngest_RenovateFailureBeforeEnabledIsIgnored(t *testing.T) {
	e := newIngestEnv(t)
	e.autofix.Enable(e.ws, 10, t2)
	*e.now = t3
	e.push(t, appgithub.PollEvent, renovatePoll(7, "abc", t1, []github.CheckObservation{
		{Repository: 10, SHA: "abc", Key: "check_suite:1", State: github.CheckFailure, UpdatedAt: t1},
	}))
	if p := e.pr(t, 7); p.HeadSHA != "abc" {
		t.Fatalf("stored = %+v", p)
	}
	if got := e.repo.AutomationRequests(); len(got) != 0 {
		t.Fatalf("requests for a failure before enabling = %+v", got)
	}
	// Webhook でも、オンにする前の時刻の失敗では積まない。
	e.push(t, "pull_request", prEvent(prFields{Action: "synchronize", Number: 7, Title: "chore(deps): update go", SHA: "def", State: "open", Updated: t3, User: renovateUser}))
	e.push(t, "check_suite", suiteEvent(2, "def", "completed", "failure", t1))
	if got := e.repo.AutomationRequests(); len(got) != 0 {
		t.Fatalf("requests for an old webhook failure = %+v", got)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "synchronize", Number: 7, Title: "chore(deps): update go", SHA: "ghi", State: "open", Updated: t3.Add(time.Minute), User: renovateUser}))
	e.push(t, "check_suite", suiteEvent(3, "ghi", "completed", "failure", t3))
	got := e.repo.AutomationRequests()
	if len(got) != 1 || got[0].HeadSHA != "ghi" || !got[0].FailedAt.Equal(t3) {
		t.Errorf("requests = %+v, want one for ghi", got)
	}
}

// 紐づけの無い PR では、作成・レビュー・CI・マージのどれでも、出来事・TaskChanged・コメントの依頼を出さない。
func TestIngest_UnlinkedPRHasNoSideEffects(t *testing.T) {
	e := newIngestEnv(t)
	e.autofix.Enable(e.ws, 10, t0)
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 7, Title: "update go", SHA: "abc", State: "open", Updated: t1, User: renovateUser}))
	e.push(t, "pull_request_review", reviewEvent(prFields{
		Action: "submitted", Number: 7, Title: "update go", SHA: "abc", State: "open", Updated: t2, User: renovateUser,
		ReviewID: 1, Reviewer: 42, ReviewState: "approved", Submitted: t2,
	}))
	e.push(t, "check_suite", suiteEvent(1, "abc", "completed", "failure", t2))
	e.push(t, "check_suite", suiteEvent(1, "abc", "completed", "success", t3))
	e.push(t, "pull_request", prEvent(prFields{Action: "closed", Number: 7, Title: "update go", SHA: "abc", State: "closed", Merged: true, Updated: t3, User: renovateUser}))

	if got := e.pr(t, 7); !got.State.IsMerged() || !got.Review.IsApproved() {
		t.Errorf("stored = %+v, want merged and approved", got)
	}
	if got := e.tasks.Occurrences(); len(got) != 0 {
		t.Errorf("occurrences = %+v", got)
	}
	if got := e.changedTasks(); len(got) != 0 {
		t.Errorf("TaskChanged = %v", got)
	}
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("comment requests = %+v", got)
	}
	if got := e.tasks.Links(); len(got) != 0 {
		t.Errorf("links = %+v", got)
	}
}

// 作者が自動化の対象になりえない PR(人・作者不明)では、キーの有無を問わず、取り込みでもポーリングでも自動修正の設定を
// 読まない。Renovate の PR なら読む。
func TestIngest_SkipsAutofixReadForOtherAuthors(t *testing.T) {
	e := newIngestEnv(t)
	e.autofix.Enable(e.ws, 10, t0)
	e.tasks.AddTask(e.pid(), "TM-1")
	alice := map[string]any{"id": 42, "login": "alice", "type": "User"}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 7, Title: "直す", SHA: "u1", State: "open", Updated: t1, User: alice}))
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 8, Title: "作者なし", SHA: "u2", State: "open", Updated: t1}))
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 9, Title: "TM-1 を直す", SHA: "k1", State: "open", Updated: t1, User: alice}))
	e.push(t, "check_suite", suiteEvent(1, "k1", "completed", "failure", t2))
	e.push(t, appgithub.PollEvent, mustJSON(appgithub.PollPayload{Observation: github.PullRequestObservation{
		Repository: 10, RepositoryName: "acct-a/x", Number: 9, Title: "TM-1 を直す", HeadSHA: "k1", URL: "https://github.example/acct-a/x/pull/9",
		State: github.PRStateOpen, UpdatedAt: t2, Author: github.Author{ID: 42, Login: "alice"},
	}, Checks: []github.CheckObservation{{Repository: 10, SHA: "k1", Key: "status:ci/x", State: github.CheckFailure, UpdatedAt: t2}}}))
	if got := e.autofix.Reads(); got != 0 {
		t.Errorf("autofix settings read %d times for non-automation authors", got)
	}
	if got := e.repo.AutomationRequests(); len(got) != 0 {
		t.Errorf("requests = %+v", got)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 10, Title: "update go", SHA: "r1", State: "open", Updated: t1, User: renovateUser}))
	if got := e.autofix.Reads(); got == 0 {
		t.Error("autofix settings were not read for a Renovate PR")
	}
}

// ポーリングは、保存の無いキーの無い PR の作者が自動化の対象になりえなければ、自動修正の設定を読まない。
func TestPoll_SkipsAutofixReadForOtherAuthors(t *testing.T) {
	e := newPollEnv(t)
	e.autofix.Enable(e.ws, 12, pollBase)
	e.storePR(e.ws, 12, 1, github.PRStateOpen)
	human := obs(12, 2, *e.now, *e.now)
	human.Title, human.Author = "直す", github.Author{ID: 42, Login: "alice"}
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{12: {human}}
	e.poll(t)
	if got := e.autofix.Reads(); got != 0 {
		t.Errorf("autofix settings read %d times", got)
	}
}

// ポーリングは、保存が無くキーも無い PR のうち、自動修正がオンのリポジトリの Renovate の PR だけを配信にする(作者を運ぶ)。
func TestPoll_FetchesUnkeyedRenovatePR(t *testing.T) {
	e := newPollEnv(t)
	e.autofix.Enable(e.ws, 12, pollBase)
	e.storePR(e.ws, 11, 1, github.PRStateOpen)
	e.storePR(e.ws, 12, 1, github.PRStateOpen)
	renovate := github.Author{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true}
	bot, human, otherRepo := obs(12, 2, *e.now, *e.now), obs(12, 3, *e.now, *e.now), obs(11, 4, *e.now, *e.now)
	bot.Title, human.Title, otherRepo.Title = "chore(deps): update go", "直す", "chore(deps): update node"
	bot.Author, human.Author, otherRepo.Author = renovate, github.Author{ID: 42, Login: "alice"}, renovate
	e.api.Recent = map[github.RepositoryID][]github.PullRequestObservation{11: {otherRepo}, 12: {bot, human}}
	e.poll(t)
	_, ps := e.polled(t)
	got := []int{}
	for _, p := range ps {
		got = append(got, p.Observation.Number)
		if p.Observation.Number == 2 && p.Observation.Author != renovate {
			t.Errorf("author of #2 = %+v", p.Observation.Author)
		}
	}
	if !slices.Equal(got, []int{2}) {
		t.Errorf("delivered = %v, want only #2", got)
	}
}
