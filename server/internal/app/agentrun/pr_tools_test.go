package appagentrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// prGitHub は PR を読む道具が使う GitHub の API。githubtest.API に、PR の先頭とジョブのログを読んだ
// 「インストール:リポジトリ」の記録と、ジョブのログの失敗、ワークスペースで許可したレビューを読む App とその読み取りの失敗を足す。
type prGitHub struct {
	*githubtest.API
	reads       []string
	logMaxBytes []int
	logErr      error
	apps        []github.ReviewApp
	appsErr     error
	// reviewerBot はレビュー用の App の Bot(0 なら App が無い)。botErr があれば ReviewerBot はそれで失敗する。
	reviewerBot int64
	botErr      error
}

func (g *prGitHub) APIForWorkspace(context.Context, workspace.ID) (appgithub.API, error) {
	return g, nil
}

func (g *prGitHub) ReviewAppsForWorkspace(context.Context, workspace.ID) ([]github.ReviewApp, error) {
	if g.appsErr != nil {
		return nil, g.appsErr
	}
	return g.apps, nil
}

func (g *prGitHub) ReviewerForRepository(context.Context, workspace.ID, int64) (appgithub.API, int64, error) {
	return nil, 0, domain.ErrNotFound
}

// AppBots は実装用の Bot も GitHub から引くので、PR を読む道具は呼ばない。
func (g *prGitHub) AppBots(context.Context, workspace.ID, int64) (int64, int64, error) {
	return 0, 0, errors.New("PR を読む道具が AppBots を呼んだ")
}

func (g *prGitHub) ReviewerBot(_ context.Context, _ workspace.ID, installation int64) (int64, error) {
	if g.botErr != nil {
		return 0, g.botErr
	}
	if installation != implementerInstallation && installation != 77 {
		return 0, fmt.Errorf("ReviewerBot を PR のリポジトリのものでないインストール %d で引いた", installation)
	}
	return g.reviewerBot, nil
}

func (g *prGitHub) PullRequestHead(ctx context.Context, installation int64, fullName string, number int) (github.PullRequestHead, error) {
	g.reads = append(g.reads, fmt.Sprintf("%d:%s", installation, fullName))
	return g.API.PullRequestHead(ctx, installation, fullName, number)
}

func (g *prGitHub) JobLog(ctx context.Context, installation int64, fullName string, jobID int64, maxBytes int) (string, error) {
	g.reads = append(g.reads, fmt.Sprintf("%d:%s", installation, fullName))
	g.logMaxBytes = append(g.logMaxBytes, maxBytes)
	if g.logErr != nil {
		return "", g.logErr
	}
	return g.API.JobLog(ctx, installation, fullName, jobID, maxBytes)
}

// prReader はタスクに紐づいた PR を返す(apptask.Service の PullRequestsAsAgent のフェイク)。
type prReader struct {
	views []appgithub.PullRequestView
	calls int
}

func (f *prReader) PullRequestsAsAgent(context.Context, agentrun.Run, task.ID) ([]appgithub.PullRequestView, error) {
	f.calls++
	return f.views, nil
}

// prResolver はワークスペースの App のインストールから見えるリポジトリ(appgithub.Service の ResolveRepository の
// フェイク)。無ければ ErrValidation。
type prResolver struct {
	choices []appgithub.RepositoryChoice
	calls   []string
}

func (f *prResolver) ResolveRepository(_ context.Context, _ workspace.ID, fullName string) (appgithub.RepositoryChoice, error) {
	f.calls = append(f.calls, fullName)
	for _, c := range f.choices {
		if strings.EqualFold(c.FullName, fullName) {
			return c, nil
		}
	}
	return appgithub.RepositoryChoice{}, fmt.Errorf("%w: unknown repository", domain.ErrValidation)
}

// prFixture は PR を読む道具のテストの世界。インストール 42 の acme/api(ID 101)を登録し、タスクには acme/api#7
// (head renovate/foo・h1、CI 失敗、参照の紐づけ)が紐づいている。GitHub の #7 は h1 が先頭で、check run・レビュー・
// 行ごとのコメントは無い。
type prFixture struct {
	run      agentrun.Run
	github   *prGitHub
	prs      *prReader
	resolver *prResolver
	tools    *appagentrun.Tools
}

func newPRFixture(t *testing.T) *prFixture {
	t.Helper()
	run := agentrun.Run{ID: agentrun.NewID(), WorkspaceID: workspace.ID(uuid.New()), ProjectID: project.NewID(), TaskID: task.NewID()}
	gh := &prGitHub{API: &githubtest.API{
		Heads: map[int]github.PullRequestHead{7: {
			Number: 7, Title: "Update deps", URL: "https://github.com/acme/api/pull/7", State: github.PRStateOpen,
			HeadRef: "renovate/foo", HeadSHA: "h1", HeadRepositoryID: 101, BaseRepositoryID: 101,
		}},
		CheckRunsOf:      map[string][]github.CheckRun{"h1": {}},
		ReviewDetailsOf:  map[int][]github.ReviewDetail{7: {}},
		ReviewCommentsOf: map[int][]github.ReviewComment{7: {}},
		JobLogs:          map[int64]string{},
	}}
	prs := &prReader{views: []appgithub.PullRequestView{linkedPR(101, "acme/api", 7, "h1")}}
	resolver := &prResolver{}
	tools := appagentrun.NewTools(appagentrun.ToolsDeps{
		Sandbox: &recordingSandbox{}, GitHub: gh, Runs: &bindRuns{run: run}, DefaultImage: defaultImage, Tx: directTx{},
		WorkRepos:    fakeWorkRepos{{GitHubRepositoryID: 101, FullName: "acme/api", InstallationID: 42}},
		PullRequests: prs, Repos: resolver,
	})
	return &prFixture{run: run, github: gh, prs: prs, resolver: resolver, tools: tools}
}

// linkedPR は保存済みの、開いている参照の紐づけの PR(CI 失敗)。
func linkedPR(repo int64, name string, number int, sha string) appgithub.PullRequestView {
	return appgithub.PullRequestView{
		PullRequest: github.PullRequest{
			Repository: github.RepositoryID(repo), RepositoryName: name, Number: number, Title: "Update deps",
			HeadRef: "renovate/foo", HeadSHA: sha, URL: "https://github.com/" + name + "/pull/" + strconv.Itoa(number),
			State: github.PRStateOpen, Review: github.ReviewNone,
		},
		CI: github.CIFailure, Kind: github.LinkRefs,
	}
}

func (f *prFixture) call(name, input string) (agentrun.ToolResult, error) {
	return f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "toolu_1", Name: name, Input: json.RawMessage(input)})
}

// mustSucceed は道具が is_error でなく成功したことを確かめる。
func mustSucceed(t *testing.T, res agentrun.ToolResult, err error) {
	t.Helper()
	if err != nil || res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

// list_pull_requests は紐づいた PR を DB だけから JSON で返す(GitHub を呼ばない)。紐づいた PR が無ければ []。
func TestListPullRequests(t *testing.T) {
	f := newPRFixture(t)
	draft := linkedPR(202, "acme/web", 12, "w1")
	draft.PullRequest.Draft, draft.PullRequest.Review = true, github.ReviewApproved
	draft.CI, draft.Kind = github.CIPending, github.LinkCloses
	f.prs.views = append(f.prs.views, draft)

	res, err := f.call("list_pull_requests", `{}`)
	mustSucceed(t, res, err)
	want := `[{"repository":"acme/api","number":7,"title":"Update deps","url":"https://github.com/acme/api/pull/7","state":"open","draft":false,"headRef":"renovate/foo","headSha":"h1","ci":"failure","review":"none","link":"refs"},` +
		`{"repository":"acme/web","number":12,"title":"Update deps","url":"https://github.com/acme/web/pull/12","state":"open","draft":true,"headRef":"renovate/foo","headSha":"w1","ci":"pending","review":"approved","link":"closes"}]`
	if res.Content != want {
		t.Errorf("content = %s\nwant      %s", res.Content, want)
	}
	if f.github.Calls != 0 || len(f.resolver.calls) != 0 {
		t.Errorf("一覧で GitHub を呼んだ: calls = %d, resolver = %v", f.github.Calls, f.resolver.calls)
	}
	if f.tools.External("list_pull_requests") {
		t.Error("list_pull_requests は DB だけを読むので、トランザクションの中で動かす")
	}

	f.prs.views = []appgithub.PullRequestView{}
	res, err = f.call("list_pull_requests", `{}`)
	mustSucceed(t, res, err)
	if res.Content != "[]" {
		t.Errorf("content = %s, want []", res.Content)
	}
}

// リポジトリの名前を保存していない古い行は、PR の URL から名前を出す。read_pull_request もその名前で読める。
func TestListPullRequests_NameFromURL(t *testing.T) {
	f := newPRFixture(t)
	f.prs.views[0].PullRequest.RepositoryName = ""

	res, err := f.call("list_pull_requests", `{}`)
	mustSucceed(t, res, err)
	if !strings.HasPrefix(res.Content, `[{"repository":"acme/api","number":7,`) {
		t.Errorf("content = %s", res.Content)
	}
	res, err = f.call("read_pull_request", `{"repository":"acme/api","number":7}`)
	mustSucceed(t, res, err)
}

type prDetail struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	HeadRef    string `json:"headRef"`
	HeadSHA    string `json:"headSha"`
	Fork       *bool  `json:"fork"`
	Checks     []struct {
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		JobID      *int64 `json:"jobId"`
	} `json:"checks"`
	Statuses []struct {
		Context string `json:"context"`
		State   string `json:"state"`
	} `json:"statuses"`
	Reviews []struct {
		Author string `json:"author"`
		State  string `json:"state"`
		Body   string `json:"body"`
	} `json:"reviews"`
	ReviewComments []struct {
		ID   int64  `json:"id"`
		Path string `json:"path"`
		Line int    `json:"line"`
		Body string `json:"body"`
	} `json:"reviewComments"`
}

// read_pull_request は GitHub から head・フォークか・head の SHA の check run(Actions のものだけ jobId つき)と
// commit status・レビュー・行ごとのコメントを読む。check run と commit status は保存した SHA でなく GitHub の今の head の
// SHA で読む。レビューの本文は 2,000 文字で切って「…」を足し、行ごとのコメントは新しい 100 件。
func TestReadPullRequest(t *testing.T) {
	f := newPRFixture(t)
	f.prs.views[0].PullRequest.HeadSHA = "stale"
	f.github.CheckRunsOf["h1"] = []github.CheckRun{
		{ID: 555, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"},
		{ID: 9, Name: "renovate/stability-days", Status: "in_progress", App: "renovate"},
	}
	// commit status だけを statuses に出す(check suite は checks の check run で見える)。
	f.github.ChecksOf = map[string][]github.CheckObservation{"h1": {
		{Repository: 101, SHA: "h1", Key: "check_suite:1", State: github.CheckFailure},
		{Repository: 101, SHA: "h1", Key: "status:ci/circleci: build", State: github.CheckFailure},
		{Repository: 101, SHA: "h1", Key: "status:netlify", State: github.CheckPending},
	}}
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	f.github.ReviewDetailsOf[7] = []github.ReviewDetail{{Author: "alice", State: "CHANGES_REQUESTED", Body: strings.Repeat("あ", 2001), SubmittedAt: at}}
	var comments []github.ReviewComment
	for i := 101; i >= 1; i-- { // GitHub の順に頼らず、作った時刻で新しいものを選ぶ
		comments = append(comments, github.ReviewComment{
			ID: int64(i), Author: "bob", Path: "main.go", Line: i, Body: "c" + strconv.Itoa(i), CreatedAt: at.Add(time.Duration(i) * time.Minute),
		})
	}
	f.github.ReviewCommentsOf[7] = comments

	res, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`)
	mustSucceed(t, res, err)
	var got prDetail
	if err := json.Unmarshal([]byte(res.Content), &got); err != nil {
		t.Fatalf("content is not JSON: %v\n%s", err, res.Content)
	}
	if got.Repository != "acme/api" || got.Number != 7 || got.HeadRef != "renovate/foo" || got.HeadSHA != "h1" || got.Fork == nil || *got.Fork {
		t.Errorf("head = %+v", got)
	}
	if len(got.Checks) != 2 || got.Checks[0].Name != "test" || got.Checks[0].Conclusion != "failure" || got.Checks[0].JobID == nil || *got.Checks[0].JobID != 555 {
		t.Errorf("checks = %+v", got.Checks)
	}
	if len(got.Checks) == 2 && (got.Checks[1].JobID != nil || got.Checks[1].Status != "in_progress") {
		t.Errorf("Actions でない check run に jobId がある: %+v", got.Checks[1])
	}
	if len(got.Statuses) != 2 || got.Statuses[0].Context != "ci/circleci: build" || got.Statuses[0].State != "failure" ||
		got.Statuses[1].Context != "netlify" || got.Statuses[1].State != "pending" {
		t.Errorf("statuses = %+v", got.Statuses)
	}
	if len(got.Reviews) != 1 || got.Reviews[0].State != "CHANGES_REQUESTED" || got.Reviews[0].Body != strings.Repeat("あ", 2000)+"…" {
		t.Errorf("reviews = %+v", got.Reviews)
	}
	if n := len(got.ReviewComments); n != 100 || got.ReviewComments[0].ID != 2 || got.ReviewComments[n-1].ID != 101 || got.ReviewComments[n-1].Body != "c101" {
		t.Errorf("review comments = %d, first/last = %+v / %+v", n, got.ReviewComments[0], got.ReviewComments[n-1])
	}
	if want := "acme/api の PR #7 を読んだ"; res.Summary != want {
		t.Errorf("summary = %q, want %q", res.Summary, want)
	}
	if want := []string{"42:acme/api"}; strings.Join(f.github.reads, ",") != strings.Join(want, ",") {
		t.Errorf("reads = %v, want %v", f.github.reads, want)
	}
	if !f.tools.External("read_pull_request") {
		t.Error("read_pull_request は GitHub を呼ぶので、トランザクションの外で動かす")
	}
}

// レビューと行ごとのコメントが多くて 30,000 文字に収まらないときは、どちらも古いものから落とし、最新のレビューと最新の
// コメントを残す(出力は切れずに JSON のまま)。残すものは古い順に並ぶ。GitHub の順に頼らず、時刻で新しいものを選ぶ。
// check run と commit status は落とさず、その長さを除いた残りをレビューとコメントに使う。
func TestReadPullRequest_KeepsNewestFeedbackWithinLimit(t *testing.T) {
	f := newPRFixture(t)
	f.github.CheckRunsOf["h1"] = []github.CheckRun{{ID: 555, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"}}
	f.github.ChecksOf = map[string][]github.CheckObservation{"h1": {
		{Key: "status:" + strings.Repeat("s", 300), State: github.CheckFailure},
		{Key: "status:lint", State: github.CheckSuccess},
	}}
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	var reviews []github.ReviewDetail
	for i := 20; i >= 1; i-- {
		reviews = append(reviews, github.ReviewDetail{
			Author: "alice", State: "CHANGES_REQUESTED", Body: fmt.Sprintf("r%02d", i) + strings.Repeat("あ", 1997), SubmittedAt: at.Add(time.Duration(i) * time.Hour),
		})
	}
	f.github.ReviewDetailsOf[7] = reviews
	var comments []github.ReviewComment
	for i := 100; i >= 1; i-- {
		comments = append(comments, github.ReviewComment{
			ID: int64(i), Author: "bob", Path: "main.go", Line: i, Body: fmt.Sprintf("c%03d", i) + strings.Repeat("い", 1996),
			CreatedAt: at.Add(time.Duration(i) * time.Minute),
		})
	}
	f.github.ReviewCommentsOf[7] = comments

	res, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`)
	mustSucceed(t, res, err)
	if n := utf8.RuneCountInString(res.Content); n > 30_000 {
		t.Errorf("content = %d 文字, want <= 30000", n)
	}
	var got prDetail
	if err := json.Unmarshal([]byte(res.Content), &got); err != nil {
		t.Fatalf("content is not JSON (切れている): %v", err)
	}
	if len(got.Checks) != 1 || len(got.Statuses) != 2 {
		t.Errorf("checks = %+v, statuses = %+v", got.Checks, got.Statuses)
	}
	k := len(got.Reviews)
	if k == 0 || k >= 20 {
		t.Fatalf("reviews = %d, want the newest few", k)
	}
	for j, rv := range got.Reviews {
		if want := fmt.Sprintf("r%02d", 20-k+1+j); !strings.HasPrefix(rv.Body, want) {
			t.Errorf("reviews[%d] = %.3s, want %s(新しいものを古い順に)", j, rv.Body, want)
		}
	}
	m := len(got.ReviewComments)
	if m == 0 || m >= 100 {
		t.Fatalf("review comments = %d, want the newest few", m)
	}
	for j, c := range got.ReviewComments {
		if want := int64(100 - m + 1 + j); c.ID != want {
			t.Errorf("reviewComments[%d].id = %d, want %d(新しいものを古い順に)", j, c.ID, want)
		}
	}
}

// check run が多すぎて 30,000 文字を超えるときは、全体を 30,000 文字で切り、末尾に「…(以下省略)」を付ける。
func TestReadPullRequest_TruncatesWholeOutput(t *testing.T) {
	f := newPRFixture(t)
	var runs []github.CheckRun
	for i := 1; i <= 400; i++ {
		runs = append(runs, github.CheckRun{ID: int64(i), Name: fmt.Sprintf("job-%03d-", i) + strings.Repeat("う", 100), Status: "completed", Conclusion: "success", App: "github-actions"})
	}
	f.github.CheckRunsOf["h1"] = runs
	f.github.WithheldReviews = 3

	res, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`)
	mustSucceed(t, res, err)
	const suffix = "…(以下省略)"
	if !strings.HasSuffix(res.Content, suffix) || utf8.RuneCountInString(res.Content) != 30_000+utf8.RuneCountInString(suffix) {
		t.Errorf("content = %d 文字, ends with %q", utf8.RuneCountInString(res.Content), string([]rune(res.Content)[utf8.RuneCountInString(res.Content)-10:]))
	}
	if !strings.HasPrefix(res.Content, `{"repository":"acme/api","number":7,`) {
		t.Errorf("切った出力に head が残っていない: %.200s", res.Content)
	}
	if !strings.Contains(res.Content, `"withheldReviews":3`) {
		t.Errorf("切った出力に渡さなかった件数が残っていない: %.400s", res.Content)
	}
}

// seedFeedback は PR #7 に、失敗した check run と、本文で見分けられるレビューと行ごとのコメントを 1 件ずつ置く。
func (f *prFixture) seedFeedback() {
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	f.github.CheckRunsOf["h1"] = []github.CheckRun{{ID: 555, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"}}
	f.github.ReviewDetailsOf[7] = []github.ReviewDetail{{Author: "alice", State: "changes_requested", Body: "レビューの本文", SubmittedAt: at}}
	f.github.ReviewCommentsOf[7] = []github.ReviewComment{{ID: 1, Author: "alice", Path: "main.go", Line: 1, Body: "コメントの本文", CreatedAt: at}}
}

// レビューと行ごとのコメントは、リポジトリに書き込める人と、今ワークスペースで許可している App のものだけを読む。App を
// 外すと、次の読み取りから通さない。
func TestReadPullRequest_PassesReviewers(t *testing.T) {
	f := newPRFixture(t)
	f.github.WritersOf = []int64{1}
	f.github.apps = []github.ReviewApp{{UserID: 136622811, Slug: "coderabbitai"}}
	for _, appAllowed := range []bool{true, false} {
		if !appAllowed {
			f.github.apps = []github.ReviewApp{}
		}
		f.github.ReviewersSeen = nil
		res, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`)
		mustSucceed(t, res, err)
		if len(f.github.ReviewersSeen) != 2 {
			t.Fatalf("reads = %d, want reviews and comments", len(f.github.ReviewersSeen))
		}
		for i, from := range f.github.ReviewersSeen {
			if !from.Allows(1) || from.Allows(2) || from.Allows(136622811) != appAllowed {
				t.Errorf("app allowed %v, read %d: writer = %v, outsider = %v, app = %v", appAllowed, i, from.Allows(1), from.Allows(2), from.Allows(136622811))
			}
		}
	}
}

// 許可の一覧が空でも、ワークスペースのレビュー用の App のレビューは渡す。ほかの Bot のものは件数だけになる(Reviewers が
// 通さない)。App が無ければ何も足さない。
func TestReadPullRequest_ReviewerApp(t *testing.T) {
	const otherBot = 136622811
	for _, bot := range []int64{reviewerBot, 0} {
		f := newPRFixture(t)
		f.github.WritersOf = []int64{1}
		f.github.reviewerBot = bot
		res, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`)
		mustSucceed(t, res, err)
		if len(f.github.ReviewersSeen) != 2 {
			t.Fatalf("reads = %d, want reviews and comments", len(f.github.ReviewersSeen))
		}
		for _, from := range f.github.ReviewersSeen {
			if from.Allows(reviewerBot) != (bot != 0) || from.Allows(otherBot) || from.Allows(implementerBot) || from.Allows(0) || !from.Allows(1) {
				t.Errorf("bot = %d: reviewers = %+v", bot, from)
			}
		}
	}
}

// レビュー用の App の Bot を引けなくても、PR の状態と CI まで読めなくならないよう、レビュー用の App を足さずに続け、agent の
// ログに残す。一時的な失敗は、書き込める人の一覧と同じくエラーで返す(Executor が呼び直し、使い切る回に足さずに続ける。
// TestRunTools_ReviewerBotTransient)。ctx が終わったときもエラーで返す。
func TestReadPullRequest_ReviewerBotUnavailable(t *testing.T) {
	const input = `{"repository":"acme/api","number":7}`
	for name, botErr := range map[string]error{
		"404":      fmt.Errorf("read review bot: %w", domain.ErrNotFound),
		"403":      fmt.Errorf("read review bot: %w", appgithub.PermissionError{Needed: "metadata=read"}),
		"Bot でない人": fmt.Errorf("%w: not a bot", domain.ErrValidation),
		"分類の無い失敗":  errors.New("read review bot: unexpected"),
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			f := newPRFixture(t)
			f.seedFeedback()
			f.github.reviewerBot, f.github.botErr = reviewerBot, botErr
			res, err := f.call("read_pull_request", input)
			mustSucceed(t, res, err)
			for _, want := range []string{`"state":"open"`, `"headSha":"h1"`, `"checks":[{`} {
				if !strings.Contains(res.Content, want) {
					t.Errorf("content に %s が無い: %s", want, res.Content)
				}
			}
			if len(f.github.ReviewersSeen) != 2 || f.github.ReviewersSeen[0].Allows(reviewerBot) {
				t.Errorf("reviewers = %+v", f.github.ReviewersSeen)
			}
			if !strings.Contains(logs.String(), f.run.ID.String()) {
				t.Errorf("agent のログに残っていない: %s", logs.String())
			}
		})
	}

	f := newPRFixture(t)
	f.github.botErr = fmt.Errorf("read review bot: %w", appgithub.ErrTransient)
	if _, err := f.call("read_pull_request", input); !errors.Is(err, appgithub.ErrTransient) {
		t.Errorf("err = %v, want ErrTransient", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.github.botErr = fmt.Errorf("read review bot: %w", context.Canceled)
	if _, err := f.tools.Run(ctx, f.run, appagentrun.ToolCall{ID: "toolu_1", Name: "read_pull_request", Input: json.RawMessage(input)}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

// 渡さなかった件数を出す。0 件でも出す(欄が無いことと、渡さなかったものが無いことを見分けられるようにする)。タイムラインの
// 要約には、どちらかが 0 でないときだけ両方の件数を出す。
func TestReadPullRequest_ReportsWithheld(t *testing.T) {
	f := newPRFixture(t)
	for _, n := range []struct {
		reviews, comments int
		summary           string
	}{
		{3, 5, "acme/api の PR #7 を読んだ(渡さなかったレビュー 3 件・コメント 5 件)"},
		{3, 0, "acme/api の PR #7 を読んだ(渡さなかったレビュー 3 件・コメント 0 件)"},
		{0, 5, "acme/api の PR #7 を読んだ(渡さなかったレビュー 0 件・コメント 5 件)"},
		{0, 0, "acme/api の PR #7 を読んだ"},
	} {
		f.github.WithheldReviews, f.github.WithheldComments = n.reviews, n.comments
		res, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`)
		mustSucceed(t, res, err)
		for _, want := range []string{fmt.Sprintf(`"withheldReviews":%d`, n.reviews), fmt.Sprintf(`"withheldReviewComments":%d`, n.comments)} {
			if !strings.Contains(res.Content, want) {
				t.Errorf("content に %s が無い: %s", want, res.Content)
			}
		}
		if strings.Contains(res.Content, "reviewsUnavailable") {
			t.Errorf("読めたのに reviewsUnavailable がある: %s", res.Content)
		}
		if res.Summary != n.summary {
			t.Errorf("summary = %q, want %q", res.Summary, n.summary)
		}
	}
}

// 書き込める人の一覧を読めなければ、レビューを読まずに理由を返し、agent のログにも残す。PR の状態と CI は返す。
func TestReadPullRequest_WritersUnavailable(t *testing.T) {
	const reason = "リポジトリに書き込める人の一覧を GitHub から読めなかったため、レビューと行ごとのコメントを渡していません"
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"権限の不足":     {fmt.Errorf("list writers: %w", appgithub.PermissionError{Needed: "metadata=read"}), "metadata=read"},
		"見つからない":    {fmt.Errorf("list writers: %w", domain.ErrNotFound), reason},
		"ほかの失敗も閉じる": {errors.New("分類の無い失敗"), reason},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			f := newPRFixture(t)
			f.seedFeedback()
			f.github.WritersErr = tt.err
			res, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`)
			mustSucceed(t, res, err)
			var got struct {
				prDetail
				ReviewsUnavailable string `json:"reviewsUnavailable"`
			}
			if err := json.Unmarshal([]byte(res.Content), &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Checks) != 1 || got.HeadSHA != "h1" {
				t.Errorf("head・checks が無い: %s", res.Content)
			}
			if !strings.HasPrefix(got.ReviewsUnavailable, reason) || !strings.Contains(got.ReviewsUnavailable, tt.want) {
				t.Errorf("reviewsUnavailable = %q, want %q", got.ReviewsUnavailable, tt.want)
			}
			if !strings.Contains(res.Content, `"reviews":[]`) || !strings.Contains(res.Content, `"reviewComments":[]`) || strings.Contains(res.Content, "の本文") {
				t.Errorf("レビューが出力にある: %s", res.Content)
			}
			if want := "acme/api の PR #7 を読んだ(レビューは読めなかった)"; res.Summary != want {
				t.Errorf("summary = %q, want %q", res.Summary, want)
			}
			if len(f.github.ReviewersSeen) != 0 {
				t.Errorf("絞り込めないのにレビューを %d 回読んだ", len(f.github.ReviewersSeen))
			}
			if !strings.Contains(logs.String(), f.run.ID.String()) {
				t.Errorf("agent のログに残っていない: %s", logs.String())
			}
		})
	}
}

// 一時的な失敗は、レビュー抜きの結果にせずエラーで返す(Executor が呼び直す)。
func TestReadPullRequest_WritersTransient(t *testing.T) {
	f := newPRFixture(t)
	f.seedFeedback()
	f.github.WritersErr = fmt.Errorf("list writers: %w", appgithub.ErrTransient)
	if _, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`); !errors.Is(err, appgithub.ErrTransient) {
		t.Errorf("err = %v, want ErrTransient", err)
	}
	if len(f.github.ReviewersSeen) != 0 {
		t.Errorf("絞り込めないのにレビューを %d 回読んだ", len(f.github.ReviewersSeen))
	}
}

// 許可した App の一覧(DB)を読めなければ、書き込める人もレビューも読まずにエラーで返す。
func TestReadPullRequest_ReviewAppsError(t *testing.T) {
	f := newPRFixture(t)
	f.seedFeedback()
	f.github.appsErr = errors.New("DB に繋がらない")
	if _, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`); !errors.Is(err, f.github.appsErr) {
		t.Errorf("err = %v, want %v", err, f.github.appsErr)
	}
	// 呼んでよいのは、先に読む head・check run・CI の状態の 3 つだけ。
	if f.github.Calls != 3 || len(f.github.ReviewersSeen) != 0 {
		t.Errorf("calls = %d, review reads = %d, want 3, 0", f.github.Calls, len(f.github.ReviewersSeen))
	}
}

// agent が止まるなどで ctx が終わったときも、レビュー抜きの結果にせずエラーで返す。
func TestReadPullRequest_WritersCanceled(t *testing.T) {
	f := newPRFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.github.WritersErr = fmt.Errorf("list writers: %w", context.Canceled)
	_, err := f.tools.Run(ctx, f.run, appagentrun.ToolCall{ID: "toolu_1", Name: "read_pull_request", Input: json.RawMessage(`{"repository":"acme/api","number":7}`)})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

// 紐づけた PR と同じ名前・番号でも、GitHub の PR の base のリポジトリが紐づいた PR のリポジトリと違えば(名前が別の
// リポジトリに移った)、check run・レビューを読まずに is_error にする。
func TestReadPullRequest_OtherRepositoryUnderSameName(t *testing.T) {
	f := newPRFixture(t)
	f.prs.views[0].PullRequest.Repository = 500
	res, err := f.call("read_pull_request", `{"repository":"acme/api","number":7}`)
	if err != nil || !res.IsError || !strings.Contains(res.Content, "別のリポジトリ") {
		t.Fatalf("res = %+v, err = %v, want is_error", res, err)
	}
	if f.github.Calls != 1 {
		t.Errorf("calls = %d, want only the pull request head", f.github.Calls)
	}
}

// 紐づいていない PR は、登録したリポジトリのものでも読まない(GitHub を呼ばない)。
func TestReadPullRequest_NotLinked(t *testing.T) {
	f := newPRFixture(t)
	res, err := f.call("read_pull_request", `{"repository":"acme/api","number":9}`)
	if err != nil || !res.IsError {
		t.Fatalf("res = %+v, err = %v, want is_error", res, err)
	}
	if f.github.Calls != 0 || len(f.github.reads) != 0 || len(f.resolver.calls) != 0 {
		t.Errorf("紐づいていない PR で GitHub を呼んだ: calls = %d, resolver = %v", f.github.Calls, f.resolver.calls)
	}
}

// 登録していないリポジトリの紐づいた PR は、App のインストールから引いたインストールで読む。
func TestReadPullRequest_LinkedRepoNotRegistered(t *testing.T) {
	f := newPRFixture(t)
	f.prs.views = append(f.prs.views, linkedPR(301, "acme/deps", 3, "d1"))
	f.resolver.choices = []appgithub.RepositoryChoice{{ID: 301, FullName: "acme/deps", InstallationID: 77}}
	f.github.Heads[3] = github.PullRequestHead{Number: 3, State: github.PRStateOpen, HeadRef: "renovate/bar", HeadSHA: "d1", HeadRepositoryID: 301, BaseRepositoryID: 301}
	f.github.CheckRunsOf["d1"] = []github.CheckRun{}
	f.github.ReviewDetailsOf[3] = []github.ReviewDetail{}
	f.github.ReviewCommentsOf[3] = []github.ReviewComment{}

	res, err := f.call("read_pull_request", `{"repository":"ACME/deps","number":3}`)
	mustSucceed(t, res, err)
	var got prDetail
	if err := json.Unmarshal([]byte(res.Content), &got); err != nil {
		t.Fatal(err)
	}
	if got.Repository != "acme/deps" || got.Number != 3 || got.HeadRef != "renovate/bar" {
		t.Errorf("detail = %+v", got)
	}
	if want := "77:acme/deps"; strings.Join(f.github.reads, ",") != want {
		t.Errorf("reads = %v, want %s", f.github.reads, want)
	}
	if !strings.Contains(res.Content, `"checks":[]`) || !strings.Contains(res.Content, `"statuses":[]`) || !strings.Contains(res.Content, `"reviews":[]`) || !strings.Contains(res.Content, `"reviewComments":[]`) {
		t.Errorf("空の一覧は [] にする: %s", res.Content)
	}
}

// read_job_log はログの末尾 30,000 文字を返し、その前に省略の行を付ける。GitHub からは末尾 64 KiB を読む。
func TestReadJobLog_Tail(t *testing.T) {
	f := newPRFixture(t)
	f.github.JobLogs[555] = strings.Repeat("x", 20_000) + strings.Repeat("y", 30_000)

	res, err := f.call("read_job_log", `{"repository":"acme/api","jobId":555}`)
	mustSucceed(t, res, err)
	head, tail, ok := strings.Cut(res.Content, "\n")
	if !ok || tail != strings.Repeat("y", 30_000) || !strings.Contains(head, "省略") || strings.Contains(head, "x") {
		t.Errorf("content = %.200q…(%d 文字)", res.Content, len(res.Content))
	}
	if len(f.github.logMaxBytes) != 1 || f.github.logMaxBytes[0] != 64<<10 {
		t.Errorf("maxBytes = %v, want [65536]", f.github.logMaxBytes)
	}
	if !f.tools.External("read_job_log") {
		t.Error("read_job_log は GitHub を呼ぶので、トランザクションの外で動かす")
	}

	f.github.JobLogs[556] = "短いログ\x00\n"
	res, err = f.call("read_job_log", `{"repository":"acme/api","jobId":556}`)
	mustSucceed(t, res, err)
	if res.Content != "短いログ\n" {
		t.Errorf("content = %q, want the whole log without NUL", res.Content)
	}
}

// 登録も紐づけもないリポジトリのログは読まない(GitHub を呼ばない)。
func TestReadJobLog_UnknownRepository(t *testing.T) {
	f := newPRFixture(t)
	res, err := f.call("read_job_log", `{"repository":"acme/secret","jobId":1}`)
	if err != nil || !res.IsError || !strings.Contains(res.Content, "list_pull_requests") {
		t.Fatalf("res = %+v, err = %v, want is_error", res, err)
	}
	if f.github.Calls != 0 || len(f.github.reads) != 0 || len(f.resolver.calls) != 0 {
		t.Errorf("知らないリポジトリで GitHub を呼んだ: calls = %d, resolver = %v", f.github.Calls, f.resolver.calls)
	}
}

// 紐づいた PR のリポジトリでも、App のインストールから見えない・同じ名前の別のリポジトリになっているときは読まない。
func TestReadJobLog_LinkedRepoUnresolvable(t *testing.T) {
	for name, tt := range map[string]struct {
		choices []appgithub.RepositoryChoice
		want    string
	}{
		"インストールから見えない": {want: "インストールから見えません"},
		"別のリポジトリ":      {choices: []appgithub.RepositoryChoice{{ID: 999, FullName: "acme/deps", InstallationID: 77}}, want: "list_pull_requests"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPRFixture(t)
			f.prs.views = append(f.prs.views, linkedPR(301, "acme/deps", 3, "d1"))
			f.resolver.choices = tt.choices
			res, err := f.call("read_job_log", `{"repository":"acme/deps","jobId":1}`)
			if err != nil || !res.IsError || !strings.Contains(res.Content, tt.want) {
				t.Fatalf("res = %+v, err = %v, want is_error containing %q", res, err, tt.want)
			}
			if len(f.github.reads) != 0 {
				t.Errorf("reads = %v, want none", f.github.reads)
			}
		})
	}
}

// 権限の不足はエラーのまま返す(Executor が is_error の文にする)。
func TestReadJobLog_PermissionError(t *testing.T) {
	f := newPRFixture(t)
	f.github.logErr = fmt.Errorf("get job log: %w", appgithub.PermissionError{Needed: "actions=read"})
	_, err := f.call("read_job_log", `{"repository":"acme/api","jobId":555}`)
	var perm appgithub.PermissionError
	if !errors.As(err, &perm) || perm.Needed != "actions=read" {
		t.Fatalf("err = %v, want PermissionError{actions=read}", err)
	}
}

// 入力の誤りは is_error にして GitHub を呼ばない。
func TestPRTools_BadInput(t *testing.T) {
	for _, tt := range []struct{ name, input string }{
		{"read_pull_request", `{"repository":"acme/api"}`},
		{"read_pull_request", `{"number":7}`},
		{"read_job_log", `{"repository":"acme/api"}`},
		{"read_job_log", `{"repository":"acme/api","jobId":0}`},
		{"list_pull_requests", `{"repository":"acme/api"}`},
	} {
		f := newPRFixture(t)
		res, err := f.call(tt.name, tt.input)
		if err != nil || !res.IsError {
			t.Errorf("%s %s: res = %+v, err = %v, want is_error", tt.name, tt.input, res, err)
		}
		if f.github.Calls != 0 || len(f.github.reads) != 0 {
			t.Errorf("%s %s: GitHub を呼んだ", tt.name, tt.input)
		}
	}
}

// 紐づいた PR のリポジトリが、依頼者の見られないプロジェクトにだけ登録されているとき(タスクを移して、依頼者が元の
// プロジェクトから外れた)は、PR を読まない(GitHub を呼ばない)。
func TestReadPullRequest_LinkedRepoHiddenFromRequester(t *testing.T) {
	f := newPRFixture(t)
	f.prs.views = append(f.prs.views, linkedPR(301, "acme/deps", 3, "d1"))
	f.resolver.choices = []appgithub.RepositoryChoice{{ID: 301, FullName: "acme/deps", InstallationID: 77}}
	f.tools = appagentrun.NewTools(appagentrun.ToolsDeps{
		Sandbox: &recordingSandbox{}, GitHub: f.github, Runs: &bindRuns{run: f.run}, DefaultImage: defaultImage, Tx: directTx{},
		WorkRepos:    &hiddenRepos{fakeWorkRepos: fakeWorkRepos{{GitHubRepositoryID: 101, FullName: "acme/api", InstallationID: 42}}, hidden: []int64{301}},
		PullRequests: f.prs, Repos: f.resolver,
	})

	res, err := f.call("read_pull_request", `{"repository":"acme/deps","number":3}`)

	if err != nil || !res.IsError || !strings.Contains(res.Content, "登録されておらず") || strings.Contains(res.Content, "見られない") {
		t.Fatalf("res = %+v, err = %v, want is_error", res, err)
	}
	if f.github.Calls != 0 || len(f.github.reads) != 0 {
		t.Errorf("見られないリポジトリで GitHub を呼んだ: calls = %d, reads = %v", f.github.Calls, f.github.reads)
	}
}
