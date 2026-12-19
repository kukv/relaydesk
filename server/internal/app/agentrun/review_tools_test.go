package appagentrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	implementerInstallation = 42
	reviewerInstallation    = 900
	implementerBot          = 7001
	reviewerBot             = 7002
)

// reviewFailure は CreateReview の 1 回の失敗。written なら、GitHub には書けていて応答だけが失われたことにする。
type reviewFailure struct {
	err     error
	written bool
}

// reviewerAPI はレビュー用の App の API。CreateReview は failures を先頭から 1 つずつ返した後は成功し、FindReview は
// 書かれたレビューを、投稿者(レビュー用の App の Bot)と目印で探す。
type reviewerAPI struct {
	*githubtest.API
	failures []reviewFailure
	attempts int
}

func (g *reviewerAPI) CreateReview(ctx context.Context, installation int64, fullName string, number int, sha, body string, cs []github.NewReviewComment) (int64, error) {
	g.attempts++
	if len(g.failures) > 0 {
		f := g.failures[0]
		g.failures = g.failures[1:]
		if f.written {
			if _, err := g.API.CreateReview(ctx, installation, fullName, number, sha, body, cs); err != nil {
				return 0, err
			}
		}
		return 0, f.err
	}
	return g.API.CreateReview(ctx, installation, fullName, number, sha, body, cs)
}

func (g *reviewerAPI) FindReview(_ context.Context, installation int64, fullName string, number int, author int64, marker string) (int64, error) {
	for i, w := range g.CreatedReviews {
		if author == reviewerBot && w.Installation == installation && w.FullName == fullName && w.Number == number && strings.Contains(w.Body, marker) {
			return 5000 + int64(i), nil
		}
	}
	return 0, fmt.Errorf("%w: review", domain.ErrNotFound)
}

// reviewGitHub は submit_review のテストの GitHub 連携。実装用とレビュー用の App の API を分けて持つ。
type reviewGitHub struct {
	implementer *githubtest.API
	reviewer    *reviewerAPI
	// reviewerErr があれば、レビュー用の App が使えない。reviewerBot は AppBots が返すレビュー用の Bot。
	reviewerErr error
	reviewerBot int64
}

func (g *reviewGitHub) APIForWorkspace(context.Context, workspace.ID) (appgithub.API, error) {
	return g.implementer, nil
}

func (g *reviewGitHub) ReviewAppsForWorkspace(context.Context, workspace.ID) ([]github.ReviewApp, error) {
	return []github.ReviewApp{}, nil
}

func (g *reviewGitHub) ReviewerForRepository(_ context.Context, _ workspace.ID, repo int64) (appgithub.API, int64, error) {
	if g.reviewerErr != nil {
		return nil, 0, g.reviewerErr
	}
	if repo != 101 {
		return nil, 0, appgithub.ErrReviewerNotInstalled
	}
	return g.reviewer, reviewerInstallation, nil
}

func (g *reviewGitHub) AppBots(_ context.Context, _ workspace.ID, installation int64) (int64, int64, error) {
	if installation != implementerInstallation {
		return 0, 0, fmt.Errorf("AppBots を実装用でないインストール %d で引いた", installation)
	}
	return implementerBot, g.reviewerBot, nil
}

func (g *reviewGitHub) ReviewerBot(context.Context, workspace.ID, int64) (int64, error) {
	return g.reviewerBot, nil
}

// reviewRuns は push の道具の Repository に、流れの読み取りと、書いたレビューの記録を足す。
type reviewRuns struct {
	*pushRuns
	flow    agentrun.ReviewFlow
	reviews []agentrun.RunReview
	saveErr error
}

func (f *reviewRuns) FindFlow(_ context.Context, id agentrun.ReviewFlowID) (agentrun.ReviewFlow, error) {
	if id != f.flow.ID {
		return agentrun.ReviewFlow{}, fmt.Errorf("%w: review flow", domain.ErrNotFound)
	}
	return f.flow, nil
}

func (f *reviewRuns) RunReviews(context.Context, agentrun.ID) ([]agentrun.RunReview, error) {
	return slices.Clone(f.reviews), nil
}

func (f *reviewRuns) SaveRunReview(_ context.Context, r agentrun.RunReview) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.reviews = append(f.reviews, r)
	return nil
}

// reviewFixture は submit_review のテストの世界。流れの 1 回目に acme/api#7 が残り、run はそれを先頭 h1 で checkout して
// いる。#7 は実装用の App が出した開いている PR で、差分の中の行は server/api.go の 42 と web/List.tsx の 10。
type reviewFixture struct {
	run     agentrun.Run
	github  *reviewGitHub
	runs    *reviewRuns
	sandbox *recordingSandbox
	deps    appagentrun.ToolsDeps
	tools   *appagentrun.Tools
}

func newReviewFixture(t *testing.T) *reviewFixture {
	t.Helper()
	key, err := task.ParseKey("MDPJ-25")
	if err != nil {
		t.Fatal(err)
	}
	flow := agentrun.ReviewFlow{ID: agentrun.NewReviewFlowID(), Phase: agentrun.PhaseReviewing, Round: 1, PRs: []agentrun.FlowPR{
		{RepositoryID: 101, InstallationID: implementerInstallation, FullName: "acme/api", Number: 7},
		{RepositoryID: 102, InstallationID: implementerInstallation, FullName: "acme/web", Number: 8, Drop: agentrun.DropTooLarge},
	}}
	run := agentrun.Run{
		ID: agentrun.NewID(), WorkspaceID: workspace.ID(uuid.New()), ProjectID: project.NewID(), TaskID: task.NewID(),
		AgentID: agent.ID(uuid.New()), Mode: agentrun.ModeReview, Flow: flow.ID,
	}
	gh := &reviewGitHub{implementer: &githubtest.API{}, reviewerBot: reviewerBot, reviewer: &reviewerAPI{API: &githubtest.API{
		Heads: map[int]github.PullRequestHead{7: {
			Number: 7, State: github.PRStateOpen, HeadRef: "mdpj-25", HeadSHA: "h1", HeadRepositoryID: 101, BaseRepositoryID: 101, AuthorID: implementerBot,
		}},
		LinesOf: map[int]map[string]map[int]bool{7: {"server/api.go": {42: true}, "web/List.tsx": {10: true}}},
	}}}
	runs := &reviewRuns{flow: flow, pushRuns: &pushRuns{run: run, branches: []agentrun.Branch{
		{RunID: run.ID, RepositoryID: 101, FullName: "acme/api", Name: "mdpj-25", PullRequest: 7, ExpectedHead: "h1"},
	}}}
	sandbox := &recordingSandbox{}
	deps := appagentrun.ToolsDeps{
		Tasks:   pushTasks{view: apptask.TaskView{Task: task.Task{ID: run.TaskID}, Key: key}},
		Sandbox: sandbox, GitHub: gh, Runs: runs, Tx: directTx{},
	}
	return &reviewFixture{run: run, github: gh, runs: runs, sandbox: sandbox, deps: deps, tools: appagentrun.NewTools(deps)}
}

type findingIn struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Body     string `json:"body"`
}

func (f *reviewFixture) submit(t *testing.T, summary string, findings ...findingIn) (agentrun.ToolResult, error) {
	t.Helper()
	if findings == nil {
		findings = []findingIn{}
	}
	in, err := json.Marshal(map[string]any{"repository": "acme/api", "number": 7, "summary": summary, "findings": findings})
	if err != nil {
		t.Fatal(err)
	}
	return f.submitRaw(string(in))
}

func (f *reviewFixture) submitRaw(input string) (agentrun.ToolResult, error) {
	return f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "toolu_r", Name: "submit_review", Input: json.RawMessage(input)})
}

// written は GitHub に書いたレビューがちょうど 1 件であることを確かめて返す。
func (f *reviewFixture) written(t *testing.T) githubtest.ReviewWrite {
	t.Helper()
	if n := len(f.github.reviewer.CreatedReviews); n != 1 {
		t.Fatalf("書いたレビュー = %d 件, want 1", n)
	}
	return f.github.reviewer.CreatedReviews[0]
}

// nothingWritten は GitHub に書こうとせず、記録も残していないことを確かめる。
func (f *reviewFixture) nothingWritten(t *testing.T) {
	t.Helper()
	if f.github.reviewer.attempts != 0 || len(f.github.implementer.CreatedReviews) != 0 || len(f.runs.reviews) != 0 {
		t.Errorf("断ったのに書いた: attempts = %d, records = %+v", f.github.reviewer.attempts, f.runs.reviews)
	}
}

func toolNames(specs []appagentrun.ToolSpec) []string {
	out := []string{}
	for _, s := range specs {
		out = append(out, s.Name)
	}
	return out
}

// レビューの run には、読む道具と submit_review だけを渡す。タスクの書き換え・コメント・質問・提案・push は渡さない。
// edit と explore には submit_review を渡さない(ほかの道具は TestToolsForRealSpecs が確かめる)。
func TestToolsFor_Review(t *testing.T) {
	tools := newReviewFixture(t).tools
	specs := tools.Specs()
	want := []string{
		"read_task", "list_repositories", "clone_repository", "run_command", "read_file", "list_files",
		"list_pull_requests", "read_pull_request", "read_job_log", "checkout_pull_request", "submit_review",
	}
	if got := toolNames(appagentrun.ToolsFor(agentrun.Run{Mode: agentrun.ModeReview}, specs)); !slices.Equal(got, want) {
		t.Errorf("review = %v, want %v", got, want)
	}
	for _, mode := range []agentrun.Mode{agentrun.ModeEdit, agentrun.ModeExplore} {
		if slices.Contains(toolNames(appagentrun.ToolsFor(agentrun.Run{Mode: mode}, specs)), "submit_review") {
			t.Errorf("%s に submit_review がある", mode)
		}
	}
	if !tools.External("submit_review") {
		t.Error("submit_review は GitHub を呼ぶので、トランザクションの外で動かす")
	}
}

// 差分の中の指摘は行ごとに、外の指摘は本文に出し、checkout した先頭に付ける。記録は、モデルが渡した指摘のまま残す。
func TestSubmitReview(t *testing.T) {
	f := newReviewFixture(t)
	res, err := f.submit(t, " まとめの文 ",
		findingIn{"server/api.go", 42, "must", "空の配列で panic します。"},
		findingIn{"server/api.go", 120, "must", "閉じ忘れています。"},
		findingIn{"web/List.tsx", 10, "optional", "使われていません。"},
		findingIn{"docs/x.md", 3, "optional", "古い説明です。"},
	)
	mustSucceed(t, res, err)

	w := f.written(t)
	if w.Installation != reviewerInstallation || w.FullName != "acme/api" || w.Number != 7 || w.SHA != "h1" {
		t.Errorf("書き先 = %+v", w)
	}
	wantComments := []github.NewReviewComment{
		{Path: "server/api.go", Line: 42, Body: "**【直すべき】** 空の配列で panic します。"},
		{Path: "web/List.tsx", Line: 10, Body: "**【任意】** 使われていません。"},
	}
	if !slices.Equal(w.Comments, wantComments) {
		t.Errorf("comments = %+v, want %+v", w.Comments, wantComments)
	}
	wantBody := "まとめの文\n\n" +
		"### 差分の外の指摘\n" +
		"- **【直すべき】** `server/api.go` 120 行: 閉じ忘れています。\n" +
		"- **【任意】** `docs/x.md` 3 行: 古い説明です。\n\n" +
		"<!-- relaydesk:review:" + f.run.ID.String() + " -->"
	if w.Body != wantBody {
		t.Errorf("body = %q\nwant   %q", w.Body, wantBody)
	}

	want := []agentrun.RunReview{{
		RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Number: 7, SHA: "h1", GitHubReviewID: 5000, Summary: "まとめの文",
		Findings: []agentrun.Finding{
			{Path: "server/api.go", Line: 42, Severity: agentrun.SeverityMust, Body: "空の配列で panic します。"},
			{Path: "server/api.go", Line: 120, Severity: agentrun.SeverityMust, Body: "閉じ忘れています。"},
			{Path: "web/List.tsx", Line: 10, Severity: agentrun.SeverityOptional, Body: "使われていません。"},
			{Path: "docs/x.md", Line: 3, Severity: agentrun.SeverityOptional, Body: "古い説明です。"},
		},
	}}
	if !reflect.DeepEqual(f.runs.reviews, want) {
		t.Errorf("records = %+v, want %+v", f.runs.reviews, want)
	}
	if f.github.implementer.Calls != 0 {
		t.Errorf("レビューを書くのに実装用の App の API を %d 回呼んだ", f.github.implementer.Calls)
	}
}

// 指摘が無くても書ける。差分の外の指摘の節は出さない。2 回目のレビューでも、本文に回を出さない。
func TestSubmitReview_NoFindings(t *testing.T) {
	f := newReviewFixture(t)
	f.runs.flow.Round = 2
	res, err := f.submit(t, "問題ありません。")
	mustSucceed(t, res, err)
	want := "問題ありません。\n\n<!-- relaydesk:review:" + f.run.ID.String() + " -->"
	if w := f.written(t); w.Body != want || len(w.Comments) != 0 {
		t.Errorf("review = %+v, want body %q", w, want)
	}
	if len(f.runs.reviews) != 1 || len(f.runs.reviews[0].Findings) != 0 {
		t.Errorf("records = %+v", f.runs.reviews)
	}
}

// レビュー役がタスクを見られなくなっていたら、GitHub に書かずに止める。
func TestSubmitReview_TaskNotVisible(t *testing.T) {
	f := newReviewFixture(t)
	f.deps.Tasks = pushTasks{err: fmt.Errorf("%w: task", domain.ErrNotFound)}
	f.tools = appagentrun.NewTools(f.deps)
	if _, err := f.submit(t, "まとめ", findingIn{"server/api.go", 42, "must", "b"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	f.nothingWritten(t)
}

// 見てよい PR でない・入力が使えないときは、GitHub に書かずに断る。
func TestSubmitReview_Rejected(t *testing.T) {
	const ok = `{"repository":"acme/api","number":7,"summary":"s","findings":[]}`
	head := func(change func(*github.PullRequestHead)) func(*reviewFixture) {
		return func(f *reviewFixture) {
			h := f.github.reviewer.Heads[7]
			change(&h)
			f.github.reviewer.Heads[7] = h
		}
	}
	finding := `{"path":"a.go","line":1,"severity":"must","body":"b"}`
	for name, tt := range map[string]struct {
		input   string
		prepare func(*reviewFixture)
		want    string
	}{
		"流れに無い PR":         {input: `{"repository":"acme/api","number":9,"summary":"s","findings":[]}`, want: "acme/api#7"},
		"流れから外れた PR":       {input: `{"repository":"acme/web","number":8,"summary":"s","findings":[]}`, want: "acme/api#7"},
		"流れの外の run":        {input: ok, prepare: func(f *reviewFixture) { f.run.Flow = agentrun.ReviewFlowID{} }, want: "レビューの流れの中に無い"},
		"checkout していない":   {input: ok, prepare: func(f *reviewFixture) { f.runs.branches = nil }, want: "checkout_pull_request"},
		"別の PR を checkout": {input: ok, prepare: func(f *reviewFixture) { f.runs.branches[0].PullRequest = 6 }, want: "checkout_pull_request"},
		"閉じられた PR":         {input: ok, prepare: head(func(h *github.PullRequestHead) { h.State = github.PRStateClosed }), want: "開いていません"},
		"人が出した PR":         {input: ok, prepare: head(func(h *github.PullRequestHead) { h.AuthorID = 1 }), want: "レビューを書けません"},
		"フォークからの PR":       {input: ok, prepare: head(func(h *github.PullRequestHead) { h.HeadRepositoryID = 555 }), want: "フォーク"},
		"findings の省略":     {input: `{"repository":"acme/api","number":7,"summary":"s"}`, want: "findings"},
		"findings が null":  {input: `{"repository":"acme/api","number":7,"summary":"s","findings":null}`, want: "findings"},
		"指摘が 31 件":         {input: `{"repository":"acme/api","number":7,"summary":"s","findings":[` + strings.TrimSuffix(strings.Repeat(finding+",", 31), ",") + `]}`, want: "30"},
		"summary が空白だけ":    {input: `{"repository":"acme/api","number":7,"summary":" \n","findings":[]}`, want: "summary"},
		"summary が長い":      {input: `{"repository":"acme/api","number":7,"summary":"` + strings.Repeat("あ", 4001) + `","findings":[]}`, want: "4000"},
		"number が無い":       {input: `{"repository":"acme/api","summary":"s","findings":[]}`, want: "number"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReviewFixture(t)
			if tt.prepare != nil {
				tt.prepare(f)
			}
			res, err := f.submitRaw(tt.input)
			if msg := refused(t, res, err); !strings.Contains(msg, tt.want) || strings.Contains(msg, "知らない道具") {
				t.Errorf("msg = %s, want %q を含む", msg, tt.want)
			}
			f.nothingWritten(t)
		})
	}
}

// 作者が実装用の App の Bot なら書ける。Renovate の PR は、run が push した(直した)ものだけ書ける。人の PR は、run が
// push していても書けない。作者が分からなければ書けない。
func TestReviewableAuthor(t *testing.T) {
	for _, tt := range []struct {
		name        string
		author      int64
		implementer int64
		pushed      bool
		want        bool
	}{
		{"実装用の App の PR", implementerBot, implementerBot, false, true},
		{"実装用の App の PR に push した", implementerBot, implementerBot, true, true},
		{"run が直した Renovate の PR", github.RenovateBotID, implementerBot, true, true},
		{"push していない Renovate の PR", github.RenovateBotID, implementerBot, false, false},
		{"run が push した人の PR", 1, implementerBot, true, false},
		{"人の PR", 1, implementerBot, false, false},
		{"作者が分からない", 0, 0, true, false},
		{"実装用の App が分からない", implementerBot, 0, false, false},
	} {
		if got := appagentrun.ReviewableAuthor(tt.author, tt.implementer, tt.pushed); got != tt.want {
			t.Errorf("%s: reviewableAuthor = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// run が push した(直した)Renovate の PR には、レビューを書ける。push していない Renovate の PR と、run が push した人の PR
// には書かない。
func TestCheckReviewable_AllowsPushedRenovatePR(t *testing.T) {
	for name, tt := range map[string]struct {
		author int64
		pushed bool
		ok     bool
	}{
		"run が直した Renovate の PR":   {author: github.RenovateBotID, pushed: true, ok: true},
		"push していない Renovate の PR": {author: github.RenovateBotID},
		"run が push した人の PR":       {author: 1, pushed: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReviewFixture(t)
			f.runs.flow.PRs[0].PushedByRun = tt.pushed
			h := f.github.reviewer.Heads[7]
			h.AuthorID = tt.author
			f.github.reviewer.Heads[7] = h
			res, err := f.submit(t, "s")
			if !tt.ok {
				if msg := refused(t, res, err); !strings.Contains(msg, "レビューを書けません") {
					t.Errorf("msg = %s", msg)
				}
				f.nothingWritten(t)
				return
			}
			if err != nil || res.IsError {
				t.Fatalf("submit = %+v, %v", res, err)
			}
			f.written(t)
		})
	}
}

// checkout の後に PR の先頭が変わっていたら、古いコミットには書かず、取り直しを求める。
func TestSubmitReview_HeadMoved(t *testing.T) {
	f := newReviewFixture(t)
	h := f.github.reviewer.Heads[7]
	h.HeadSHA = "h2"
	f.github.reviewer.Heads[7] = h
	res, err := f.submit(t, "s")
	if msg := refused(t, res, err); !strings.Contains(msg, "先頭が checkout の後に変わった") || !strings.Contains(msg, "checkout_pull_request") {
		t.Errorf("msg = %s", msg)
	}
	f.nothingWritten(t)
}

// GitHub に書いた直後に落ちても、再開した run は目印で見つけて記録だけを残す。落ちている間に push やマージがあっても
// 記録は失わない。
func TestSubmitReview_ResumeAfterCrash(t *testing.T) {
	finding := findingIn{"server/api.go", 42, "must", "b"}
	f := newReviewFixture(t)
	f.runs.saveErr = errors.New("DB に繋がらない")
	if _, err := f.submit(t, "s", finding); !errors.Is(err, f.runs.saveErr) {
		t.Fatalf("err = %v, want %v", err, f.runs.saveErr)
	}
	f.runs.saveErr = nil
	h := f.github.reviewer.Heads[7]
	h.HeadSHA, h.State = "h2", github.PRStateMerged
	f.github.reviewer.Heads[7] = h

	res, err := f.submit(t, "s", finding)
	mustSucceed(t, res, err)
	f.written(t)
	want := []agentrun.RunReview{{
		RunID: f.run.ID, RepositoryID: 101, FullName: "acme/api", Number: 7, SHA: "h1", GitHubReviewID: 5000, Summary: "s",
		Findings: []agentrun.Finding{{Path: "server/api.go", Line: 42, Severity: agentrun.SeverityMust, Body: "b"}},
	}}
	if !reflect.DeepEqual(f.runs.reviews, want) {
		t.Errorf("records = %+v, want %+v", f.runs.reviews, want)
	}

	// 同じ run で、違う指摘でもう一度呼ばれても、書き足さず、記録は GitHub に出したものから変えない。
	res, err = f.submit(t, "違うまとめ")
	mustSucceed(t, res, err)
	f.written(t)
	if !reflect.DeepEqual(f.runs.reviews, want) {
		t.Errorf("2 回目で記録が変わった: %+v", f.runs.reviews)
	}
}

// 別の run の目印のあるレビューは、この run のレビューとみなさない(1 回目と 2 回目の run が同じ PR に 1 件ずつ書く)。
func TestSubmitReview_OtherRunsReview(t *testing.T) {
	f := newReviewFixture(t)
	f.github.reviewer.CreatedReviews = []githubtest.ReviewWrite{{
		Installation: reviewerInstallation, FullName: "acme/api", Number: 7, Body: "<!-- relaydesk:review:" + agentrun.NewID().String() + " -->",
	}}
	res, err := f.submit(t, "s")
	mustSucceed(t, res, err)
	if n := len(f.github.reviewer.CreatedReviews); n != 2 {
		t.Errorf("レビュー = %d 件, want 2", n)
	}
}

// 一時的な失敗はエラーのまま返す(Executor が呼び直す)。GitHub には書けていて応答だけを失ったなら、呼び直しで目印を見つけ、
// 二重に書かない。
func TestSubmitReview_Transient(t *testing.T) {
	for _, written := range []bool{true, false} {
		f := newReviewFixture(t)
		f.github.reviewer.failures = []reviewFailure{{err: fmt.Errorf("create review: %w", appgithub.ErrTransient), written: written}}
		if _, err := f.submit(t, "s"); !errors.Is(err, appgithub.ErrTransient) {
			t.Fatalf("written=%v: err = %v, want ErrTransient", written, err)
		}
		res, err := f.submit(t, "s")
		mustSucceed(t, res, err)
		f.written(t)
		if len(f.runs.reviews) != 1 || f.runs.reviews[0].GitHubReviewID != 5000 {
			t.Errorf("written=%v: records = %+v", written, f.runs.reviews)
		}
	}
}

// 差分の中のはずの行を GitHub が断ったら、指摘を全部本文に入れて 1 回だけ出し直す。それも断られたら is_error にする。
func TestSubmitReview_422FallsBackToBody(t *testing.T) {
	rejected := reviewFailure{err: fmt.Errorf("create review: %w: Line could not be resolved", domain.ErrValidation)}
	finding := findingIn{"server/api.go", 42, "must", "b"}

	f := newReviewFixture(t)
	f.github.reviewer.failures = []reviewFailure{rejected}
	res, err := f.submit(t, "s", finding)
	mustSucceed(t, res, err)
	w := f.written(t)
	if len(w.Comments) != 0 || !strings.HasPrefix(w.Body, "s\n\n### 差分の外の指摘\n") ||
		!strings.Contains(w.Body, "### 差分の外の指摘\n- **【直すべき】** `server/api.go` 42 行: b\n") || f.github.reviewer.attempts != 2 {
		t.Errorf("attempts = %d, review = %+v", f.github.reviewer.attempts, w)
	}
	if len(f.runs.reviews) != 1 || len(f.runs.reviews[0].Findings) != 1 {
		t.Errorf("records = %+v", f.runs.reviews)
	}

	f = newReviewFixture(t)
	f.github.reviewer.failures = []reviewFailure{rejected, rejected, rejected}
	res, err = f.submit(t, "s", finding)
	refused(t, res, err)
	if f.github.reviewer.attempts != 2 || len(f.runs.reviews) != 0 {
		t.Errorf("attempts = %d, records = %+v, want 2 回で止まり記録なし", f.github.reviewer.attempts, f.runs.reviews)
	}
}

// 文の中の @名前 で GitHub の利用者に通知が飛ばないよう、すべての @ の後にゼロ幅スペースを入れる。行ごとのコメントの
// ファイルのパスは GitHub が照らし合わせるので変えない。記録はモデルの文のまま残す。
func TestSubmitReview_NeutralizesMentions(t *testing.T) {
	f := newReviewFixture(t)
	f.github.reviewer.LinesOf[7]["web/@types/x.ts"] = map[int]bool{1: true}
	res, err := f.submit(t, "@alice まとめ",
		findingIn{"web/@types/x.ts", 1, "must", "@alice 行ごと"},
		findingIn{"docs/@alice.md", 9, "must", "@alice と @acme/team 外"},
	)
	mustSucceed(t, res, err)
	w := f.written(t)
	for _, s := range []string{"@\u200balice まとめ", "`docs/@\u200balice.md` 9 行: @\u200balice と @\u200bacme/team 外"} {
		if !strings.Contains(w.Body, s) {
			t.Errorf("body に %q が無い: %q", s, w.Body)
		}
	}
	want := []github.NewReviewComment{{Path: "web/@types/x.ts", Line: 1, Body: "**【直すべき】** @\u200balice 行ごと"}}
	if !slices.Equal(w.Comments, want) {
		t.Errorf("comments = %+v, want %+v", w.Comments, want)
	}
	if strings.Count(w.Body, "@") != strings.Count(w.Body, "@\u200b") || strings.Contains(w.Body, "\u200b\u200b") {
		t.Errorf("置き換えていないか二重の @ がある: %q", w.Body)
	}
	if rec := f.runs.reviews[0]; rec.Summary != "@alice まとめ" || rec.Findings[0].Body != "@alice 行ごと" {
		t.Errorf("record = %+v", rec)
	}
}

// @ を表す文字参照と、後ろを隠す HTML のコメントの始まりも、行ごとの指摘・まとめ・差分の外の指摘(パスと文)のどれでも
// 崩す。記録はモデルの文のまま残す。
func TestSubmitReview_NeutralizesReferencesAndComments(t *testing.T) {
	for raw, want := range map[string]string{
		"&#64;alice":            "&\u200b#64;alice",
		"&#0064;alice":          "&\u200b#0064;alice",
		"&#64alice":             "&\u200b#64alice",
		"&#x40;alice":           "&\u200b#x40;alice",
		"&#X0040;alice":         "&\u200b#X0040;alice",
		"&#x40 alice":           "&\u200b#x40 alice",
		"&commat;alice":         "&\u200bcommat;alice",
		"&ComMat;alice":         "&\u200bComMat;alice",
		"&commat alice":         "&\u200bcommat alice",
		"<!-- 隠す":               "<\u200b!-- 隠す",
		"<!--@a --> &#64;b":     "<\u200b!--@\u200ba --> &\u200b#64;b",
		"a && b &amp; &lt; <b>": "a && b &amp; &lt; <b>",
	} {
		t.Run(raw, func(t *testing.T) {
			f := newReviewFixture(t)
			res, err := f.submit(t, "まとめ "+raw, findingIn{"server/api.go", 42, "must", "中 " + raw}, findingIn{"docs/" + raw, 9, "must", "外 " + raw})
			mustSucceed(t, res, err)
			w := f.written(t)
			if len(w.Comments) != 1 || w.Comments[0].Body != "**【直すべき】** 中 "+want {
				t.Errorf("comments = %+v, want %q", w.Comments, want)
			}
			wantBody := "まとめ " + want + "\n\n" +
				"### 差分の外の指摘\n- **【直すべき】** `docs/" + want + "` 9 行: 外 " + want + "\n\n" +
				"<!-- relaydesk:review:" + f.run.ID.String() + " -->"
			if w.Body != wantBody {
				t.Errorf("body = %q\nwant   %q", w.Body, wantBody)
			}
			rec := f.runs.reviews[0]
			if rec.Summary != "まとめ "+raw || rec.Findings[0].Body != "中 "+raw || rec.Findings[1].Path != "docs/"+raw || rec.Findings[1].Body != "外 "+raw {
				t.Errorf("record = %+v", rec)
			}
		})
	}
}

// モデルの文にこの run の目印と同じ文字列があっても、効く目印は自分が付けた 1 つだけで、書いた直後に落ちて再開しても
// 二重に書かない。
func TestSubmitReview_MarkerInModelText(t *testing.T) {
	f := newReviewFixture(t)
	marker := "<!-- relaydesk:review:" + f.run.ID.String() + " -->"
	f.runs.saveErr = errors.New("DB に繋がらない")
	if _, err := f.submit(t, marker+" まとめ", findingIn{"docs/x.md", 3, "must", marker}); !errors.Is(err, f.runs.saveErr) {
		t.Fatalf("err = %v, want %v", err, f.runs.saveErr)
	}
	if body := f.written(t).Body; strings.Count(body, marker) != 1 || !strings.HasSuffix(body, marker) {
		t.Errorf("目印が末尾の 1 つだけでない: %q", body)
	}

	f.runs.saveErr = nil
	res, err := f.submit(t, marker+" まとめ", findingIn{"docs/x.md", 3, "must", marker})
	mustSucceed(t, res, err)
	f.written(t)
	if len(f.runs.reviews) != 1 || f.runs.reviews[0].GitHubReviewID != 5000 || f.runs.reviews[0].Summary != marker+" まとめ" {
		t.Errorf("records = %+v", f.runs.reviews)
	}
}

// DB の jsonb と text は NUL と壊れた UTF-8 を受け付けないので、GitHub に書く前に除く(書いた後の記録だけが失敗し続けない)。
func TestSubmitReview_CleansText(t *testing.T) {
	f := newReviewFixture(t)
	res, err := f.submitRaw(`{"repository":"acme/api","number":7,"summary":"ま\u0000とめ` + "\xff" + `","findings":[` +
		`{"path":"server/\u0000api.go","line":42,"severity":"must","body":"文\u0000` + "\xff" + `"}]}`)
	mustSucceed(t, res, err)
	rec := f.runs.reviews[0]
	if rec.Summary != "まとめ�" || rec.Findings[0].Path != "server/api.go" || rec.Findings[0].Body != "文�" {
		t.Errorf("record = %+v", rec)
	}
	if w := f.written(t); strings.Contains(w.Body, "\x00") || len(w.Comments) != 1 || w.Comments[0].Body != "**【直すべき】** 文�" {
		t.Errorf("review = %+v", w)
	}

	f = newReviewFixture(t)
	res, err = f.submitRaw(`{"repository":"acme/api","number":7,"summary":"s","findings":[{"path":"a.go","line":1,"severity":"must","body":"\u0000"}]}`)
	refused(t, res, err)
	f.nothingWritten(t)
}

// レビュー用の App が無い・リポジトリに入っていないときは、実装用の App で代わりに書かず、管理者に設定を確かめてもらう
// ことを伝える。ErrReviewerNotInstalled はドメインエラーでないので、is_error の結果にしないと run が回り続ける。
func TestSubmitReview_NoFallbackApp(t *testing.T) {
	for name, prepare := range map[string]func(*reviewGitHub){
		"App が無い": func(g *reviewGitHub) { g.reviewerErr = fmt.Errorf("%w: github app", domain.ErrNotFound) },
		"App が入っていない": func(g *reviewGitHub) {
			g.reviewerErr = fmt.Errorf("%w: repository 101", appgithub.ErrReviewerNotInstalled)
		},
		"App の Bot が無い": func(g *reviewGitHub) { g.reviewerBot = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newReviewFixture(t)
			prepare(f.github)
			res, err := f.submit(t, "s")
			if err != nil || !res.IsError || !strings.Contains(res.Content, "管理者") || !strings.Contains(res.Content, "GitHub 連携") {
				t.Errorf("res = %+v, err = %v, want is_error asking the admin", res, err)
			}
			if f.github.implementer.Calls != 0 {
				t.Errorf("実装用の App の API を %d 回呼んだ", f.github.implementer.Calls)
			}
			f.nothingWritten(t)
		})
	}

	// GitHub の一時的な失敗は、App が無いことと取り違えずに呼び直す。
	f := newReviewFixture(t)
	f.github.reviewerErr = fmt.Errorf("list installations: %w", appgithub.ErrTransient)
	if _, err := f.submit(t, "s"); !errors.Is(err, appgithub.ErrTransient) {
		t.Errorf("err = %v, want ErrTransient", err)
	}
}

// レビューのモードには push_branch が無いので、checkout の後は変更を読んで submit_review で書くよう案内する。
func TestCheckout_ReviewGuidance(t *testing.T) {
	f, h1 := newPRBranchFixture(t)
	f.run.Mode = agentrun.ModeReview
	res := f.mustCheckout(t)
	for _, s := range []string{"submit_review", "git diff origin/main...HEAD", h1} {
		if !strings.Contains(res.Content, s) {
			t.Errorf("content に %q が無い: %s", s, res.Content)
		}
	}
	for _, s := range []string{"push", "wait_for_ci"} {
		if strings.Contains(res.Content, s) {
			t.Errorf("content に %q がある: %s", s, res.Content)
		}
	}

	f, h1 = newPRBranchFixture(t)
	want := "acme/api の PR #7(ブランチ renovate/foo)を /workspace/acme/api に checkout しました(先頭 " + h1 + ")。直したらコミットして push_branch で push し、wait_for_ci で CI を待ってください。"
	if res := f.mustCheckout(t); res.Content != want {
		t.Errorf("ほかのモードの文が変わった: %s", res.Content)
	}
}

// fileLines は、作業場所で checkout したコミットのファイルの行数を答える(行数の問い合わせは cat-file を使う sh -c で、
// 引数は sh -c <script> sh <dir> <sha> <path>...。答えは path ごとに 1 行で、ファイルが無ければ -)。lines に無いパスは無いファイル。
func (f *reviewFixture) fileLines(lines map[string]int) (queries *int) {
	queries = new(int)
	f.sandbox.handle = func(cmd appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
		if len(cmd.Args) < 7 || cmd.Args[0] != "sh" || !strings.Contains(cmd.Args[2], "cat-file") {
			return appagentrun.ExecResult{}, nil
		}
		*queries++
		if cmd.Args[5] != "h1" {
			return appagentrun.ExecResult{}, fmt.Errorf("checkout したコミット h1 で引くはずが %s", cmd.Args[5])
		}
		var out strings.Builder
		for _, p := range cmd.Args[6:] {
			if n, ok := lines[p]; ok {
				fmt.Fprintf(&out, "%d\n", n)
			} else {
				out.WriteString("-\n")
			}
		}
		return appagentrun.ExecResult{Stdout: []byte(out.String())}, nil
	}
	return queries
}

// 変更後のファイルの最後の行までは通り、その次の行は、GitHub に書かずに断る。何番目の指摘かとパスと行、確かめ方を返す。
func TestSubmitReview_LineBeyondFile(t *testing.T) {
	f := newReviewFixture(t)
	f.fileLines(map[string]int{"server/api.go": 120, "web/List.tsx": 30})

	res, err := f.submit(t, "s", findingIn{"server/api.go", 120, "must", "最後の行"})
	mustSucceed(t, res, err)
	f.written(t)

	f = newReviewFixture(t)
	f.fileLines(map[string]int{"server/api.go": 120, "web/List.tsx": 30})
	res, err = f.submit(t, "s",
		findingIn{"server/api.go", 42, "must", "中の行"},
		findingIn{"server/api.go", 121, "must", "次の行"},
		findingIn{"web/List.tsx", 99, "optional", "外の行"},
	)
	msg := refused(t, res, err)
	for _, s := range []string{"2 番目", "`server/api.go` 121 行", "120 行まで", "3 番目", "`web/List.tsx` 99 行", "30 行まで", "変更後のファイルの行番号", "git diff", "read_file", "cat -n", "呼び直"} {
		if !strings.Contains(msg, s) {
			t.Errorf("%q が無い: %s", s, msg)
		}
	}
	if strings.Contains(msg, "1 番目") {
		t.Errorf("範囲内の指摘が入っている: %s", msg)
	}
	f.nothingWritten(t)
}

// 変更後のファイルに無いパス(削除されたファイルなど)への指摘は、今までどおり本文に回す。
func TestSubmitReview_MissingPathGoesToBody(t *testing.T) {
	f := newReviewFixture(t)
	f.fileLines(map[string]int{"server/api.go": 120})
	res, err := f.submit(t, "s", findingIn{"docs/removed.md", 500, "optional", "消えた文書"})
	mustSucceed(t, res, err)
	if w := f.written(t); len(w.Comments) != 0 || !strings.Contains(w.Body, "`docs/removed.md` 500 行") {
		t.Errorf("review = %+v", w)
	}
}

// 行数を調べられないとき(コマンドの失敗・時間切れ・読めない答え・作業場所のエラー)は、断らずに今までどおり進める。
func TestSubmitReview_LineCountUnavailable(t *testing.T) {
	for name, handle := range map[string]func(appagentrun.ExecCommand) (appagentrun.ExecResult, error){
		"終了コードが 0 でない": func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
			return appagentrun.ExecResult{ExitCode: 128, Stdout: []byte("1\n")}, nil
		},
		"時間切れ": func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
			return appagentrun.ExecResult{TimedOut: true, Stdout: []byte("1\n")}, nil
		},
		"読めない答え": func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
			return appagentrun.ExecResult{Stdout: []byte("たくさん\n")}, nil
		},
		"答えの数が違う": func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
			return appagentrun.ExecResult{Stdout: []byte("1\n2\n")}, nil
		},
		"作業場所のエラー": func(appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
			return appagentrun.ExecResult{}, errors.New("作業場所に繋がらない")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReviewFixture(t)
			f.sandbox.handle = handle
			res, err := f.submit(t, "s", findingIn{"server/api.go", 999, "must", "行数が分からない"})
			mustSucceed(t, res, err)
			f.written(t)
		})
	}
}

// 再開(GitHub に目印がある・記録がある)は、行が範囲外でも成功し、行数を調べない。
func TestSubmitReview_ResumeSkipsLineCheck(t *testing.T) {
	f := newReviewFixture(t)
	queries := f.fileLines(map[string]int{"server/api.go": 120})
	f.runs.saveErr = errors.New("DB に繋がらない")
	if _, err := f.submit(t, "s", findingIn{"server/api.go", 42, "must", "b"}); !errors.Is(err, f.runs.saveErr) {
		t.Fatalf("err = %v, want %v", err, f.runs.saveErr)
	}
	f.runs.saveErr = nil
	before := *queries

	late := findingIn{"server/api.go", 500, "must", "範囲外"}
	res, err := f.submit(t, "s", late) // 目印だけある
	mustSucceed(t, res, err)
	res, err = f.submit(t, "s", late) // 記録もある
	mustSucceed(t, res, err)
	f.written(t)
	if *queries != before {
		t.Errorf("再開で行数を調べた: %d 回", *queries-before)
	}
}
