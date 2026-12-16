package appagentrun

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// PullRequestReader はエージェントとしてタスクに紐づいたプルリクエストを読む(apptask.Service が満たす)。
type PullRequestReader interface {
	PullRequestsAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) ([]appgithub.PullRequestView, error)
}

// RepoResolver はワークスペースの App のインストールから見えるリポジトリを名前で引く(appgithub.Service が満たす)。
// GitHub の API を呼ぶので、トランザクションの外で呼ぶ。
type RepoResolver interface {
	ResolveRepository(ctx context.Context, ws workspace.ID, fullName string) (appgithub.RepositoryChoice, error)
}

const (
	toolListPullRequests = "list_pull_requests"
	toolReadPullRequest  = "read_pull_request"
	toolReadJobLog       = "read_job_log"

	// maxJobLogBytes は GitHub から読むジョブのログの末尾の大きさ。モデルにはそのうち末尾 maxToolOutput 文字を渡す。
	maxJobLogBytes = 64 << 10
	// maxReviewBodyRunes はレビューと行ごとのコメントの本文をモデルに返す上限(文字数)。
	maxReviewBodyRunes = 2000
	// maxReviews は GitHub から読むレビューの数(新しいものから)。
	maxReviews = 100
	// maxReviewComments はモデルに返す行ごとのレビューコメントの数(新しいものから)。
	maxReviewComments = 100
)

// prRepoName は紐づいた PR のリポジトリの名前(owner/repo)。保存した名前が無い古い行は、PR の URL のパス
// /<owner>/<repo>/pull/<番号> から作る(appgithub.Service の named と同じ扱い)。作れなければ空。
func prRepoName(v appgithub.PullRequestView) string {
	if v.PullRequest.RepositoryName != "" {
		return v.PullRequest.RepositoryName
	}
	u, err := url.Parse(v.PullRequest.URL)
	if err != nil {
		return ""
	}
	name, _, err := github.ParsePullRequestURL(u.Scheme+"://"+u.Host, v.PullRequest.URL)
	if err != nil {
		return ""
	}
	return name
}

type pullRequestView struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	State      string `json:"state"`
	Draft      bool   `json:"draft"`
	HeadRef    string `json:"headRef"`
	HeadSHA    string `json:"headSha"`
	CI         string `json:"ci"`
	Review     string `json:"review"`
	Link       string `json:"link"`
}

// listPullRequests はタスクに紐づいた PR を DB から読む(GitHub を呼ばない)。
func (t *Tools) listPullRequests(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	if err := decodeInput(input, &struct{}{}); err != nil {
		return "", "", err
	}
	prs, err := t.pullRequests.PullRequestsAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return "", "", err
	}
	out := make([]pullRequestView, 0, len(prs))
	for _, v := range prs {
		p := v.PullRequest
		out = append(out, pullRequestView{
			Repository: prRepoName(v), Number: p.Number, Title: cleanText(p.Title), URL: p.URL, State: string(p.State), Draft: p.Draft,
			HeadRef: cleanText(p.HeadRef), HeadSHA: p.HeadSHA, CI: string(v.CI), Review: string(p.Review), Link: string(v.Kind),
		})
	}
	content, err := encodeOutput(out)
	if err != nil {
		return "", "", fmt.Errorf("encode list_pull_requests output: %w", err)
	}
	return content, "紐づいた PR の一覧を読んだ", nil
}

type readPullRequestInput struct {
	Repository *string `json:"repository"`
	Number     *int    `json:"number"`
}

type checkRunView struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	JobID      int64  `json:"jobId,omitempty"`
}

// statusView は head の SHA の commit status 1 つ。State は CI の状態(pending・success・failure)。
type statusView struct {
	Context string `json:"context"`
	State   string `json:"state"`
}

type reviewView struct {
	Author      string `json:"author"`
	State       string `json:"state"`
	Body        string `json:"body"`
	SubmittedAt string `json:"submittedAt"`
}

type reviewCommentView struct {
	ID        int64  `json:"id"`
	InReplyTo int64  `json:"inReplyTo,omitempty"`
	Author    string `json:"author"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

// pullRequestDetail は read_pull_request の出力。Statuses は commit status で出す CI(check run でないもの)。レビューと
// 行ごとのコメントは古い順に並べ、出力が maxToolOutput 文字に収まるよう、それぞれ古いものから落とす(直すべき最新の
// レビューを残す)。全体の切り詰めは、check run が多すぎるときの最後の備え。WithheldReviews・WithheldReviewComments は
// 投稿者を許可していないので渡さなかった件数、ReviewsUnavailable はレビューを読まなかった理由で、切り詰めても残るよう
// 長い一覧より前に置く。
type pullRequestDetail struct {
	Repository             string              `json:"repository"`
	Number                 int                 `json:"number"`
	Title                  string              `json:"title"`
	URL                    string              `json:"url"`
	State                  string              `json:"state"`
	Draft                  bool                `json:"draft"`
	HeadRef                string              `json:"headRef"`
	HeadSHA                string              `json:"headSha"`
	Fork                   bool                `json:"fork"`
	WithheldReviews        int                 `json:"withheldReviews"`
	WithheldReviewComments int                 `json:"withheldReviewComments"`
	ReviewsUnavailable     string              `json:"reviewsUnavailable,omitempty"`
	Checks                 []checkRunView      `json:"checks"`
	Statuses               []statusView        `json:"statuses"`
	Reviews                []reviewView        `json:"reviews"`
	ReviewComments         []reviewCommentView `json:"reviewComments"`
}

// readPullRequest はタスクに紐づいた PR を GitHub から読む(head・check run・commit status・レビュー・行ごとのコメント)。
// 紐づいていない PR は GitHub を呼ばずに toolInputError。GitHub の PR の base のリポジトリが紐づいた PR のリポジトリと違えば
// (名前が別のリポジトリに移った)、それ以上読まずに toolInputError。レビューと行ごとのコメントは、リポジトリに書き込める人と
// ワークスペースで許可した App・レビュー用の App のものだけを読む。書き込める人の一覧を読めなければ、レビューを読まずに理由を返す。
// レビュー用の App の Bot を読めなければ(一時的な失敗は、呼び直しを使い切ったとき)、足さずに続ける。
func (t *Tools) readPullRequest(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in readPullRequestInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	if in.Repository == nil || in.Number == nil {
		return "", "", toolInputError{msg: "repository と number が要ります"}
	}
	want := strings.TrimSpace(cleanText(*in.Repository))
	prs, err := t.pullRequests.PullRequestsAsAgent(ctx, r, r.TaskID)
	if err != nil {
		return "", "", err
	}
	i := slices.IndexFunc(prs, func(v appgithub.PullRequestView) bool {
		return strings.EqualFold(prRepoName(v), want) && v.PullRequest.Number == *in.Number
	})
	if i < 0 {
		return "", "", toolInputError{msg: fmt.Sprintf("%s#%d はこのタスクに紐づいた PR ではありません。list_pull_requests にある PR を指定してください", want, *in.Number)}
	}
	linked := prs[i].PullRequest
	w, _, err := t.targetRepo(ctx, r, want)
	if err != nil {
		return "", "", err
	}
	api, err := t.github.APIForWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return "", "", err
	}
	head, err := api.PullRequestHead(ctx, w.InstallationID, w.FullName, *in.Number)
	if err != nil {
		return "", "", err
	}
	if head.BaseRepositoryID != int64(linked.Repository) {
		return "", "", toolInputError{msg: fmt.Sprintf("GitHub の %s#%d は、このタスクに紐づいた PR と別のリポジトリのものです(リポジトリの名前が別のリポジトリに移ったおそれがあります)", w.FullName, *in.Number)}
	}
	runs, err := api.CheckRuns(ctx, w.InstallationID, w.FullName, head.HeadSHA)
	if err != nil {
		return "", "", err
	}
	checks, err := api.Checks(ctx, w.InstallationID, github.Repository{ID: github.RepositoryID(w.GitHubRepositoryID), FullName: w.FullName}, head.HeadSHA)
	if err != nil {
		return "", "", err
	}
	apps, err := t.github.ReviewAppsForWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return "", "", err
	}
	reviewer, err := t.github.ReviewerBot(ctx, r.WorkspaceID, w.InstallationID)
	switch {
	case err != nil && (ctx.Err() != nil || errors.Is(err, appgithub.ErrTransient) && !isLastAttempt(ctx)):
		return "", "", err
	case err != nil:
		// PR の状態と CI まで読めなくしないよう、レビュー用の App を足さずに続ける(そのレビューは渡さなかった件数に入る)。
		slog.WarnContext(ctx, "agent run: read reviewer bot failed, reviewer app not allowed", "run", r.ID.String(), "error", err.Error())
	case reviewer != 0:
		apps = append(slices.Clone(apps), github.ReviewApp{UserID: reviewer})
	}
	var (
		reviews                           []github.ReviewDetail
		comments                          []github.ReviewComment
		withheldReviews, withheldComments int
		unavailable                       string
	)
	writers, err := api.Writers(ctx, w.InstallationID, w.FullName)
	switch {
	case err == nil:
		from := github.NewReviewers(writers, apps)
		// 本文は上限より 1 文字多く読み、長くて切ったことを reviewBody が「…」で示せるようにする。
		reviews, withheldReviews, err = api.ReviewDetails(ctx, w.InstallationID, w.FullName, *in.Number, maxReviews, maxReviewBodyRunes+1, from)
		if err != nil {
			return "", "", err
		}
		comments, withheldComments, err = api.ReviewComments(ctx, w.InstallationID, w.FullName, *in.Number, maxReviewComments, maxReviewBodyRunes+1, from)
		if err != nil {
			return "", "", err
		}
	case errors.Is(err, appgithub.ErrTransient), ctx.Err() != nil:
		return "", "", err
	default:
		// 投稿者を確かめられないので、レビューは 1 件も読まない。PR の状態と CI は返す。
		slog.WarnContext(ctx, "agent run: list writers failed, reviews withheld", "run", r.ID.String(), "repository", w.FullName, "error", err.Error())
		unavailable = "リポジトリに書き込める人の一覧を GitHub から読めなかったため、レビューと行ごとのコメントを渡していません"
		if perm := (appgithub.PermissionError{}); errors.As(err, &perm) && perm.Needed != "" {
			unavailable += "(GitHub App に要る権限: " + perm.Needed + ")"
		}
	}

	out := pullRequestDetail{
		Repository: w.FullName, Number: head.Number, Title: cleanText(head.Title), URL: head.URL, State: string(head.State), Draft: head.Draft,
		HeadRef: cleanText(head.HeadRef), HeadSHA: head.HeadSHA, Fork: head.FromFork(),
		WithheldReviews: withheldReviews, WithheldReviewComments: withheldComments, ReviewsUnavailable: unavailable,
		Checks:         make([]checkRunView, 0, len(runs)),
		Statuses:       []statusView{},
		Reviews:        []reviewView{},
		ReviewComments: []reviewCommentView{},
	}
	for _, c := range runs {
		v := checkRunView{Name: cleanText(c.Name), Status: c.Status, Conclusion: c.Conclusion}
		if c.IsActionsJob() {
			v.JobID = c.ID
		}
		out.Checks = append(out.Checks, v)
	}
	// CI の状態(Checks・AggregateCI)は commit status も数えるので、check run だけでは見えない失敗をここで出す。
	for _, c := range checks {
		if name, ok := strings.CutPrefix(c.Key, "status:"); ok {
			out.Statuses = append(out.Statuses, statusView{Context: cleanText(name), State: string(c.State)})
		}
	}
	reviews = slices.Clone(reviews)
	slices.SortStableFunc(reviews, func(a, b github.ReviewDetail) int { return a.SubmittedAt.Compare(b.SubmittedAt) })
	reviewViews := make([]reviewView, 0, len(reviews))
	for _, rv := range reviews {
		reviewViews = append(reviewViews, reviewView{
			Author: cleanText(rv.Author), State: rv.State, Body: reviewBody(rv.Body), SubmittedAt: rv.SubmittedAt.UTC().Format(time.RFC3339),
		})
	}
	comments = slices.Clone(comments)
	slices.SortStableFunc(comments, func(a, b github.ReviewComment) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	commentViews := make([]reviewCommentView, 0, min(len(comments), maxReviewComments))
	for _, c := range comments[max(len(comments)-maxReviewComments, 0):] {
		commentViews = append(commentViews, reviewCommentView{
			ID: c.ID, InReplyTo: c.InReplyTo, Author: cleanText(c.Author), Path: cleanText(c.Path), Line: c.Line,
			Body: reviewBody(c.Body), CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	// head と check run・commit status の残りの字数の半分までをレビューに、その残りを行ごとのコメントに使う(どちらも新しい
	// ものから入れる)。
	base, err := encodeJSON(out)
	if err != nil {
		return "", "", fmt.Errorf("encode read_pull_request output: %w", err)
	}
	rest := maxToolOutput - utf8.RuneCountInString(base)
	var used int
	if out.Reviews, used, err = keepNewest(reviewViews, rest/2); err != nil {
		return "", "", fmt.Errorf("encode read_pull_request output: %w", err)
	}
	if out.ReviewComments, _, err = keepNewest(commentViews, rest-used); err != nil {
		return "", "", fmt.Errorf("encode read_pull_request output: %w", err)
	}
	content, err := encodeOutput(out)
	if err != nil {
		return "", "", fmt.Errorf("encode read_pull_request output: %w", err)
	}
	// レビューが抜けたことは、モデルが書かなくてもタイムラインで分かるようにする。出すのは件数だけ。
	summary := fmt.Sprintf("%s の PR #%d を読んだ", w.FullName, head.Number)
	switch {
	case unavailable != "":
		summary += "(レビューは読めなかった)"
	case withheldReviews > 0 || withheldComments > 0:
		summary += fmt.Sprintf("(渡さなかったレビュー %d 件・コメント %d 件)", withheldReviews, withheldComments)
	}
	return content, summary, nil
}

type readJobLogInput struct {
	Repository *string `json:"repository"`
	JobID      *int64  `json:"jobId"`
}

// readJobLog は GitHub Actions のジョブのログの末尾 maxToolOutput 文字を返す。切ったときは前に省略の行を付ける。
func (t *Tools) readJobLog(ctx context.Context, r agentrun.Run, input json.RawMessage) (string, string, error) {
	var in readJobLogInput
	if err := decodeInput(input, &in); err != nil {
		return "", "", err
	}
	if in.Repository == nil || in.JobID == nil {
		return "", "", toolInputError{msg: "repository と jobId が要ります"}
	}
	if *in.JobID <= 0 {
		return "", "", toolInputError{msg: "jobId は read_pull_request の checks にある jobId を指定してください"}
	}
	w, _, err := t.targetRepo(ctx, r, *in.Repository)
	if err != nil {
		return "", "", err
	}
	api, err := t.github.APIForWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return "", "", err
	}
	log, err := api.JobLog(ctx, w.InstallationID, w.FullName, *in.JobID, maxJobLogBytes)
	if err != nil {
		return "", "", err
	}
	log = cleanText(log)
	if n := utf8.RuneCountInString(log); n > maxToolOutput {
		log = fmt.Sprintf("…(ログの末尾 %d 文字だけを返します。前は省略しました)\n", maxToolOutput) + string([]rune(log)[n-maxToolOutput:])
	}
	return log, fmt.Sprintf("%s のジョブ %d のログを読んだ", w.FullName, *in.JobID), nil
}

// reviewBody はレビューの本文 s をモデルに返せる文にし、maxReviewBodyRunes 文字を超えたら切って「…」を足す。
func reviewBody(s string) string {
	s = cleanText(s)
	if utf8.RuneCountInString(s) <= maxReviewBodyRunes {
		return s
	}
	return truncate(s, maxReviewBodyRunes) + "…"
}

// keepNewest は古い順に並んだ items から、JSON にした長さ(文字数。区切りの 1 文字を含む)の合計が budget に収まるだけの
// 新しいものを古い順のまま返し、使った長さも返す。
func keepNewest[T any](items []T, budget int) ([]T, int, error) {
	used, i := 0, len(items)
	for ; i > 0; i-- {
		s, err := encodeJSON(items[i-1])
		if err != nil {
			return nil, 0, err
		}
		n := utf8.RuneCountInString(s) + 1
		if used+n > budget {
			break
		}
		used += n
	}
	return items[i:], used, nil
}

// encodeOutput は道具の出力 v を JSON にし、maxToolOutput 文字を超えたら切って末尾に「…(以下省略)」を付ける。
func encodeOutput(v any) (string, error) {
	s, err := encodeJSON(v)
	if err != nil {
		return "", err
	}
	if utf8.RuneCountInString(s) > maxToolOutput {
		s = truncate(s, maxToolOutput) + "…(以下省略)"
	}
	return s, nil
}

// encodeJSON は v を JSON にする(HTML の文字を逃がさず、末尾の改行を付けない)。
func encodeJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}
