package githubapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// エージェントが PR・CI・レビューを読む道具と CI 待ちのための読み取り。失敗は push の道具と同じく gitErr で分類する。

// PullRequestHead はプルリクエストの今の head と状態を読む。head のリポジトリが消されていれば(null)その ID は 0。
func (c *Client) PullRequestHead(ctx context.Context, installation int64, fullName string, number int) (github.PullRequestHead, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return github.PullRequestHead{}, gitErr("get pull request", err)
	}
	var out struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		HTMLURL string `json:"html_url"`
		State   string `json:"state"`
		Merged  bool   `json:"merged"`
		Draft   bool   `json:"draft"`
		// 投稿者が消されていれば(null)0。
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
		Additions int `json:"additions"`
		Deletions int `json:"deletions"`
		Head      struct {
			Ref  string `json:"ref"`
			SHA  string `json:"sha"`
			Repo struct {
				ID int64 `json:"id"`
			} `json:"repo"`
		} `json:"head"`
		Base struct {
			Repo struct {
				ID int64 `json:"id"`
			} `json:"repo"`
		} `json:"base"`
	}
	if err := c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/pulls/%d", c.apiURL, fullName, number), &out); err != nil {
		return github.PullRequestHead{}, gitErr("get pull request", err)
	}
	state := github.PRStateOpen
	switch {
	case out.Merged:
		state = github.PRStateMerged
	case out.State == "closed":
		state = github.PRStateClosed
	case out.State != "open":
		return github.PullRequestHead{}, fmt.Errorf("get pull request: unknown pull request state %q", out.State)
	}
	return github.PullRequestHead{
		Number: out.Number, Title: out.Title, URL: out.HTMLURL, State: state, Draft: out.Draft,
		HeadRef: out.Head.Ref, HeadSHA: out.Head.SHA, HeadRepositoryID: out.Head.Repo.ID, BaseRepositoryID: out.Base.Repo.ID,
		AuthorID: out.User.ID, Additions: out.Additions, Deletions: out.Deletions,
	}, nil
}

// CheckRuns はコミット sha の check run を全ページ読む。
func (c *Client) CheckRuns(ctx context.Context, installation int64, fullName, sha string) ([]github.CheckRun, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, gitErr("list check runs", err)
	}
	var out []github.CheckRun
	u := fmt.Sprintf("%s/repos/%s/commits/%s/check-runs?per_page=%d", c.apiURL, fullName, url.PathEscape(sha), perPage)
	err = c.paged(ctx, auth, u, func(body []byte) error {
		var page struct {
			CheckRuns []struct {
				ID         int64  `json:"id"`
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				App        struct {
					Slug string `json:"slug"`
				} `json:"app"`
			} `json:"check_runs"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, r := range page.CheckRuns {
			out = append(out, github.CheckRun{ID: r.ID, Name: r.Name, Status: r.Status, Conclusion: r.Conclusion, App: r.App.Slug})
		}
		return nil
	})
	if err != nil {
		return nil, gitErr("list check runs", err)
	}
	return out, nil
}

// Job は GitHub Actions のジョブ jobID を読む。
func (c *Client) Job(ctx context.Context, installation int64, fullName string, jobID int64) (github.Job, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return github.Job{}, gitErr("get job", err)
	}
	var out struct {
		ID         int64             `json:"id"`
		Steps      []json.RawMessage `json:"steps"`
		RunnerName string            `json:"runner_name"`
	}
	if err := c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/actions/jobs/%d", c.apiURL, fullName, jobID), &out); err != nil {
		return github.Job{}, gitErr("get job", err)
	}
	return github.Job{ID: out.ID, Steps: len(out.Steps), RunnerName: out.RunnerName}, nil
}

// head は s の先頭の n 文字を返す。切ったときは写しを返し、元の長い文字列を持ち続けない。
func head(s string, n int) string {
	for i := range s {
		if n == 0 {
			return strings.Clone(s[:i])
		}
		n--
	}
	return s
}

// Writers はリポジトリに書き込める人(write・maintain・admin)の user.id を全ページ読む。
func (c *Client) Writers(ctx context.Context, installation int64, fullName string) ([]int64, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, gitErr("list writers", err)
	}
	type collaborator struct {
		ID int64 `json:"id"`
	}
	var out []int64
	u := fmt.Sprintf("%s/repos/%s/collaborators?permission=push&per_page=%d", c.apiURL, fullName, perPage)
	err = eachItem(ctx, c, auth, u, func(r collaborator) error {
		out = append(out, r.ID)
		return nil
	})
	if err != nil {
		return nil, gitErr("list writers", err)
	}
	return out, nil
}

// Collaborator はログイン名 login の利用者の、リポジトリでの権限を 1 回の要求で読む。404 は権限なし。
func (c *Client) Collaborator(ctx context.Context, installation int64, fullName, login string) (github.Collaborator, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return github.Collaborator{}, gitErr("get collaborator", err)
	}
	var out struct {
		Permission string `json:"permission"`
		User       struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	err = c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/collaborators/%s/permission", c.apiURL, fullName, url.PathEscape(login)), &out)
	if errors.Is(err, domain.ErrNotFound) {
		return github.Collaborator{Permission: github.RepositoryPermissionNone}, nil
	}
	if err != nil {
		return github.Collaborator{}, gitErr("get collaborator", err)
	}
	p, err := github.ParseRepositoryPermission(out.Permission)
	if err != nil {
		return github.Collaborator{}, gitErr("get collaborator", fmt.Errorf("%w: %w", errUnexpectedResponse, err))
	}
	return github.Collaborator{UserID: out.User.ID, Permission: p}, nil
}

// ReviewDetails はプルリクエストのレビューのうち from が通す投稿者の新しい limit 件を、本文を先頭の bodyRunes 文字に切って
// 古い順に返し、通さなかった件数も返す。通さないものは limit に数えない(外部の人が大量に書いても、関係者の分を押し出さ
// ない)。GitHub は古い順にしか返さないので全ページを読む。状態は GitHub の値の小文字にする。
func (c *Client) ReviewDetails(ctx context.Context, installation int64, fullName string, number, limit, bodyRunes int, from github.Reviewers) ([]github.ReviewDetail, int, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, 0, gitErr("list reviews", err)
	}
	type review struct {
		User struct {
			ID    int64  `json:"id"` // 投稿者が無ければ(user が null)0
			Login string `json:"login"`
		} `json:"user"`
		State       string    `json:"state"`
		Body        string    `json:"body"`
		SubmittedAt time.Time `json:"submitted_at"`
	}
	var out []github.ReviewDetail
	withheld := 0
	u := fmt.Sprintf("%s/repos/%s/pulls/%d/reviews?per_page=%d", c.apiURL, fullName, number, perPage)
	err = eachItem(ctx, c, auth, u, func(r review) error {
		if !from.Allows(r.User.ID) {
			withheld++
			return nil
		}
		if len(out) == limit {
			out = slices.Delete(out, 0, 1)
		}
		out = append(out, github.ReviewDetail{Author: r.User.Login, State: strings.ToLower(r.State), Body: head(r.Body, bodyRunes), SubmittedAt: r.SubmittedAt})
		return nil
	})
	if err != nil {
		return nil, 0, gitErr("list reviews", err)
	}
	return out, withheld, nil
}

// ReviewComments はプルリクエストの行ごとのレビューコメントのうち from が通す投稿者の新しい limit 件を、本文を先頭の
// bodyRunes 文字に切って新しい順に返し、通さなかった件数も返す。通さないものは limit に数えない。limit 件そろった所で
// 読むのをやめるので、件数はそこまでに読んだもの。行は今の差分の行(line)、それが無ければ(null)元の差分の行
// (original_line)。
func (c *Client) ReviewComments(ctx context.Context, installation int64, fullName string, number, limit, bodyRunes int, from github.Reviewers) ([]github.ReviewComment, int, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, 0, gitErr("list review comments", err)
	}
	type comment struct {
		ID        int64 `json:"id"`
		InReplyTo int64 `json:"in_reply_to_id"`
		User      struct {
			ID    int64  `json:"id"` // 投稿者が無ければ(user が null)0
			Login string `json:"login"`
		} `json:"user"`
		Path         string    `json:"path"`
		Line         int       `json:"line"`
		OriginalLine int       `json:"original_line"`
		Body         string    `json:"body"`
		CreatedAt    time.Time `json:"created_at"`
	}
	var out []github.ReviewComment
	withheld := 0
	u := fmt.Sprintf("%s/repos/%s/pulls/%d/comments?sort=created&direction=desc&per_page=%d", c.apiURL, fullName, number, perPage)
	err = eachItem(ctx, c, auth, u, func(r comment) error {
		if !from.Allows(r.User.ID) {
			withheld++
			return nil
		}
		out = append(out, github.ReviewComment{
			ID: r.ID, InReplyTo: r.InReplyTo, Author: r.User.Login, Path: r.Path,
			Line: cmp.Or(r.Line, r.OriginalLine), Body: head(r.Body, bodyRunes), CreatedAt: r.CreatedAt,
		})
		if len(out) == limit {
			return errStopPaging
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStopPaging) {
		return nil, 0, gitErr("list review comments", err)
	}
	return out, withheld, nil
}

// ReviewBot は App のスラッグ slug の Bot(ログイン名が slug[bot] の利用者)を読む。無ければ domain.ErrNotFound、Bot で
// なければ domain.ErrValidation。返すスラッグは応答のログイン名から [bot] を除いたもの。[bot] で終わらなければ
// (Copilot のレビューの App のログイン名は Copilot)、ほかの App と見分けられるよう slug を返す。
func (c *Client) ReviewBot(ctx context.Context, installation int64, slug string) (github.ReviewApp, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return github.ReviewApp{}, gitErr("get github app bot", err)
	}
	var out struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	}
	if err := c.get(ctx, auth, c.apiURL+"/users/"+url.PathEscape(slug+"[bot]"), &out); err != nil {
		return github.ReviewApp{}, gitErr("get github app bot", err)
	}
	if out.Type != "Bot" {
		return github.ReviewApp{}, fmt.Errorf("%w: %s is not a bot", domain.ErrValidation, out.Login)
	}
	if name, ok := strings.CutSuffix(out.Login, "[bot]"); ok {
		slug = name
	}
	return github.ReviewApp{UserID: out.ID, Slug: slug}, nil
}

// JobLog は GitHub Actions のジョブ jobID のログの末尾 maxBytes バイトを読む(tail)。API への要求は転送をたどらず、
// 302 の転送先を Authorization を付けない別の要求で読む(downloadLog)。API と同じホストへの 301・307・308(名前の
// 変わったリポジトリの古い名前への要求など)だけは、トークンを付けて 1 回だけたどり、その答えを同じように読む。どの答えも
// 呼び直してよいかを決めて返す: API が直に返したログを読み切れなければ appgithub.ErrJobLogUnavailable(接続の失敗は
// appgithub.ErrTransient)。2xx・302 以外は send と同じく分類して gitErr で包み、それでも分類の無い答え(たどらない
// 転送・Location の無い 302 など)は github.ErrRejected にする(呼び直しても変わらないので、一時的な失敗として呼び
// 直し続けない)。
func (c *Client) JobLog(ctx context.Context, installation int64, fullName string, jobID int64, maxBytes int) (string, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return "", gitErr("get job log", err)
	}
	resp, err := c.getJobLog(ctx, auth, fmt.Sprintf("%s/repos/%s/actions/jobs/%d/logs", c.apiURL, fullName, jobID))
	if err != nil {
		return "", err
	}
	if loc, ok := c.apiRedirect(resp); ok {
		_ = resp.Body.Close()
		if resp, err = c.getJobLog(ctx, auth, loc.String()); err != nil {
			return "", err
		}
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode <= 299:
		text, err := tail(resp.Body, maxBytes)
		if err != nil {
			if ctx.Err() != nil {
				return "", fmt.Errorf("get job log: %w", ctx.Err())
			}
			if ue := (*url.Error)(nil); errors.As(err, &ue) {
				return "", gitErr("get job log", err)
			}
			return "", fmt.Errorf("get job log: %w: read from %s: %w", appgithub.ErrJobLogUnavailable, resp.Request.URL.Host, err)
		}
		return text, nil
	case resp.StatusCode == http.StatusFound:
		loc, err := resp.Location()
		if err != nil {
			return "", fmt.Errorf("get job log: %w: %w", github.ErrRejected, err)
		}
		return c.downloadLog(ctx, loc, maxBytes)
	}
	// 本文は GitHub の文を拾うためだけに読む。読み切れなくても、分類は状態コードで決める。
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	err = responseError(resp.Request, resp, body)
	if resp.StatusCode < 400 {
		// 4xx・5xx は responseError と gitErr が分類する。残るのは 3xx などで、呼び直しても変わらない。
		err = fmt.Errorf("%w: %w", github.ErrRejected, err)
	}
	return "", gitErr("get job log", err)
}

// getJobLog はジョブのログの API の URL rawURL を、トークン auth を付けて転送をたどらずに読む。繋がらなければ gitErr で
// 分類したエラー。
func (c *Client) getJobLog(ctx context.Context, auth, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	noRedirect := *c.http
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return nil, gitErr("get job log", err)
	}
	return resp, nil
}

// apiRedirect は応答 resp が API と同じスキーム・ホストへの 301・307・308 なら、その転送先を返す(paged の次のページと
// 同じく、トークンを別のホストへ送らないため)。
func (c *Client) apiRedirect(resp *http.Response) (*url.URL, bool) {
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return nil, false
	}
	loc, err := resp.Location()
	if err != nil {
		return nil, false
	}
	base, err := url.Parse(c.apiURL)
	if err != nil || loc.Scheme != base.Scheme || loc.Host != base.Host {
		return nil, false
	}
	return loc, true
}

// downloadLog は API が送った転送先 loc(署名つきの URL)からログを読む。繋がらない・2xx 以外・読み切れない(ctx が
// 切れたときを除く)は appgithub.ErrJobLogUnavailable にし、文にはホスト名だけを入れる(URL の署名を入れない)。転送先は agent の外向きの
// 通信の設定で塞がれうる。一時的な失敗として 5 回(合わせて約 9 分)呼び直さず、ホスト名つきですぐに返して原因が
// 見えるようにするため。転送先の URL は 1 分で切れるので呼び直しても意味が無い。
func (c *Client) downloadLog(ctx context.Context, loc *url.URL, maxBytes int) (string, error) {
	unavailable := func(err error) error {
		if ctx.Err() != nil {
			return fmt.Errorf("get job log: %w", ctx.Err())
		}
		if ue := (*url.Error)(nil); errors.As(err, &ue) {
			err = ue.Err // url.Error の文は署名つきの URL を含む
		}
		return fmt.Errorf("get job log: %w: download from %s: %w", appgithub.ErrJobLogUnavailable, loc.Host, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loc.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", unavailable(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", unavailable(fmt.Errorf("status %d", resp.StatusCode))
	}
	text, err := tail(resp.Body, maxBytes)
	if err != nil {
		return "", unavailable(err)
	}
	return text, nil
}

// tail は r を読み切り、末尾 n バイトを返す。持つのは末尾 n バイトと読みかけの分だけ。切ったら先頭に、省いたバイト数の
// 行を付ける。
func tail(r io.Reader, n int) (string, error) {
	var kept []byte
	var total int64
	chunk := make([]byte, 32<<10)
	for {
		k, err := r.Read(chunk)
		total += int64(k)
		kept = append(kept, chunk[:k]...)
		if len(kept) > n {
			kept = append(kept[:0], kept[len(kept)-n:]...)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if omitted := total - int64(len(kept)); omitted > 0 {
		return fmt.Sprintf("…(先頭の %d バイトを省略)\n", omitted) + string(kept), nil
	}
	return string(kept), nil
}
