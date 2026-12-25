// Package githubapi は GitHub の REST API のクライアント。GitHub App の JWT とインストールのトークンで認証し、
// 読んだ値を domain/github の観測の型に写す。ワークスペースの ID は知らないので、返す値では空のままにする。
package githubapi

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

const (
	// apiVersion は GitHub の REST API の版(X-GitHub-Api-Version)。
	// https://docs.github.com/en/rest/about-the-rest-api/api-versions で確かめた最新の値。
	apiVersion = "2026-03-10"
	// tokenRefreshMargin は期限のこの長さ前から、インストールのトークンを使い回さず取り直す。
	tokenRefreshMargin = 5 * time.Minute
	perPage            = 100
	recentPerPage      = 50
	// maxBody は 1 つの応答で読む上限。
	maxBody = 32 << 20
)

type installationToken struct {
	token     string
	expiresAt time.Time
}

// Client は 1 つの GitHub App の REST API のクライアント(Apps.ForApp が作る)。
type Client struct {
	appID int64
	// pem は鍵の PEM。Apps.ForApp が鍵の入れ替えを見分けるために持つ(ログやエラーに出さない)。
	pem    string
	apiURL string
	key    *rsa.PrivateKey
	http   *http.Client
	now    func() time.Time

	mu     sync.Mutex
	tokens map[int64]installationToken
}

var _ appgithub.API = (*Client)(nil)

// newAppClient は 1 つの App のクライアントを作る。秘密鍵の PEM(PKCS#1 と PKCS#8)を読めなければエラー。
func newAppClient(ep Endpoints, httpClient *http.Client, now func() time.Time, appID int64, privateKeyPEM string) (*Client, error) {
	key, err := parsePrivateKey(privateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("github app private key: %w", err)
	}
	return &Client{
		appID:  appID,
		pem:    privateKeyPEM,
		apiURL: strings.TrimRight(ep.APIURL, "/"),
		key:    key,
		http:   httpClient,
		now:    now,
		tokens: map[int64]installationToken{},
	}, nil
}

type installationJSON struct {
	ID      int64 `json:"id"`
	Account struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
}

func (i installationJSON) toDomain() (github.Installation, error) {
	t, err := github.ParseAccountType(i.Account.Type)
	if err != nil {
		return github.Installation{}, err
	}
	return github.Installation{ID: github.InstallationID(i.ID), Account: i.Account.Login, AccountType: t, AccountID: i.Account.ID}, nil
}

// knownInstallations は未知のアカウントの種類(Enterprise 等)のインストールを、記録できないので外して残りを返す。
func knownInstallations(raw []installationJSON) []github.Installation {
	out := make([]github.Installation, 0, len(raw))
	for _, i := range raw {
		inst, err := i.toDomain()
		if err != nil {
			slog.Warn("skip github installation of unknown account type", "installation", i.ID, "type", i.Account.Type)
			continue
		}
		out = append(out, inst)
	}
	return out
}

// App はこのクライアントの App を App の JWT で読む(GET /app)。ID・スラッグ・名前・URL は Inspect と同じく検証し、
// 持ち主は見ない。返す App の Owner・Registration・WorkspaceID・Purpose は空。
func (c *Client) App(ctx context.Context) (github.App, error) {
	jwtStr, err := c.appJWT()
	if err != nil {
		return github.App{}, err
	}
	var out appJSON
	if err := c.get(ctx, "Bearer "+jwtStr, c.apiURL+"/app", &out); err != nil {
		return github.App{}, gitErr("get github app", err)
	}
	return out.toDomain(c.appID)
}

// AppInstallations は App のインストールを App の JWT で全ページ読む。
func (c *Client) AppInstallations(ctx context.Context) ([]github.Installation, error) {
	jwtStr, err := c.appJWT()
	if err != nil {
		return nil, err
	}
	var out []github.Installation
	err = c.paged(ctx, "Bearer "+jwtStr, c.apiURL+"/app/installations?per_page="+strconv.Itoa(perPage), func(body []byte) error {
		var page []installationJSON
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		out = append(out, knownInstallations(page)...)
		return nil
	})
	if err != nil {
		return nil, gitErr("list app installations", err)
	}
	return out, nil
}

// Installation はインストールを App の JWT で読む。
func (c *Client) Installation(ctx context.Context, id int64) (github.Installation, error) {
	jwtStr, err := c.appJWT()
	if err != nil {
		return github.Installation{}, err
	}
	var out installationJSON
	if err := c.get(ctx, "Bearer "+jwtStr, c.apiURL+"/app/installations/"+strconv.FormatInt(id, 10), &out); err != nil {
		return github.Installation{}, fmt.Errorf("get installation: %w", err)
	}
	return out.toDomain()
}

// InstallationRepositories はインストールで見えるリポジトリを全ページ読む。
func (c *Client) InstallationRepositories(ctx context.Context, installation int64) ([]github.Repository, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, gitErr("list installation repositories", err)
	}
	var out []github.Repository
	err = c.paged(ctx, auth, c.apiURL+"/installation/repositories?per_page="+strconv.Itoa(perPage), func(body []byte) error {
		var page struct {
			Repositories []struct {
				ID       int64      `json:"id"`
				FullName string     `json:"full_name"`
				Private  bool       `json:"private"`
				HTMLURL  string     `json:"html_url"`
				PushedAt *time.Time `json:"pushed_at"`
			} `json:"repositories"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, r := range page.Repositories {
			repo := github.Repository{
				ID: github.RepositoryID(r.ID), FullName: r.FullName, Private: r.Private, URL: r.HTMLURL,
			}
			if r.PushedAt != nil {
				repo.PushedAt = *r.PushedAt
			}
			out = append(out, repo)
		}
		return nil
	})
	if err != nil {
		return nil, gitErr("list installation repositories", err)
	}
	return out, nil
}

type pullRequestJSON struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	State     string     `json:"state"`
	Draft     bool       `json:"draft"`
	MergedAt  *time.Time `json:"merged_at"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	HTMLURL   string     `json:"html_url"`
	User      struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
	Head struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Repo struct {
			ID       int64  `json:"id"`
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

// toDomain は観測に写す。リポジトリの ID は repo のもの。名前はリネームに追従するため base.repo.full_name を使い、
// 無ければ repo のものにする。作者は user から埋める(type が Bot ならボット。user が無ければ分からない)。
func (p pullRequestJSON) toDomain(repo github.Repository) (github.PullRequestObservation, error) {
	state := github.PRStateOpen
	switch {
	case p.MergedAt != nil:
		state = github.PRStateMerged
	case p.State == "closed":
		state = github.PRStateClosed
	case p.State != "open":
		return github.PullRequestObservation{}, fmt.Errorf("unknown pull request state %q", p.State)
	}
	return github.PullRequestObservation{
		Repository: repo.ID, RepositoryName: cmp.Or(p.Base.Repo.FullName, repo.FullName), Number: p.Number, Title: p.Title, Body: p.Body,
		HeadRef: p.Head.Ref, HeadSHA: p.Head.SHA, URL: p.HTMLURL,
		State: state, Draft: p.Draft, Author: github.Author{ID: p.User.ID, Login: p.User.Login, Bot: p.User.Type == "Bot"},
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}, nil
}

// PullRequestByName はリポジトリの名前(owner/repo)でプルリクエスト 1 件を読む。リポジトリの ID と名前は
// base.repo から埋める。
func (c *Client) PullRequestByName(ctx context.Context, installation int64, fullName string, number int) (github.PullRequestObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return github.PullRequestObservation{}, err
	}
	var out pullRequestJSON
	if err := c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/pulls/%d", c.apiURL, fullName, number), &out); err != nil {
		return github.PullRequestObservation{}, fmt.Errorf("get pull request: %w", err)
	}
	return out.toDomain(github.Repository{ID: github.RepositoryID(out.Base.Repo.ID), FullName: fullName})
}

// RecentPullRequests は更新の新しい順にプルリクエストを 1 ページ(50 件)読む。
func (c *Client) RecentPullRequests(ctx context.Context, installation int64, repo github.Repository) ([]github.PullRequestObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, err
	}
	out := make([]github.PullRequestObservation, 0, recentPerPage)
	u := fmt.Sprintf("%s/repos/%s/pulls?state=all&sort=updated&direction=desc&per_page=%d", c.apiURL, repo.FullName, recentPerPage)
	_, err = c.page(ctx, auth, u, func(body io.Reader) error {
		return decodeItems(body, func(p pullRequestJSON) error {
			o, err := p.toDomain(repo)
			if err != nil {
				return err
			}
			out = append(out, o)
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("list pull requests: %w", err)
	}
	return out, nil
}

// Reviews はプルリクエストのレビューを全ページ読む。提出前(PENDING)のレビューは除く。
func (c *Client) Reviews(ctx context.Context, installation int64, repo github.Repository, number int) ([]github.ReviewObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, err
	}
	type review struct {
		ID          int64      `json:"id"`
		State       string     `json:"state"`
		SubmittedAt *time.Time `json:"submitted_at"`
		User        *struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	var out []github.ReviewObservation
	u := fmt.Sprintf("%s/repos/%s/pulls/%d/reviews?per_page=%d", c.apiURL, repo.FullName, number, perPage)
	err = eachItem(ctx, c, auth, u, func(r review) error {
		state, err := github.ParseReviewState(strings.ToLower(r.State))
		if err != nil || r.SubmittedAt == nil || r.User == nil {
			return nil // PENDING・提出時刻や投稿者の無いもの・未知の状態は取らない
		}
		out = append(out, github.ReviewObservation{Reviewer: r.User.ID, ReviewID: r.ID, State: state, SubmittedAt: *r.SubmittedAt})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list reviews: %w", err)
	}
	return out, nil
}

// Checks はコミットの CI(check suite と commit status)を読む。失敗はエージェントの道具(read_pull_request)のために
// gitErr で分類する(呼び出しの上限は github.ErrRateLimited のまま残る)。
func (c *Client) Checks(ctx context.Context, installation int64, repo github.Repository, sha string) ([]github.CheckObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, gitErr("list check suites", err)
	}
	var out []github.CheckObservation
	base := fmt.Sprintf("%s/repos/%s/commits/%s", c.apiURL, repo.FullName, sha)
	err = c.paged(ctx, auth, fmt.Sprintf("%s/check-suites?per_page=%d", base, perPage), func(body []byte) error {
		var page struct {
			CheckSuites []struct {
				ID         int64     `json:"id"`
				Status     string    `json:"status"`
				Conclusion *string   `json:"conclusion"`
				UpdatedAt  time.Time `json:"updated_at"`
				Runs       int       `json:"latest_check_runs_count"`
				App        struct {
					Slug string `json:"slug"`
				} `json:"app"`
			} `json:"check_suites"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, s := range page.CheckSuites {
			// checks の権限を持つ App ごとに GitHub が suite を作り、実行を作らない App の suite は queued のまま残るため、
			// 実行 0 件の suite は数えない。GitHub Actions の実行 0 件の suite はジョブが作られる前のことがあるので残す。
			if s.Runs == 0 && !(github.CheckRun{App: s.App.Slug}).IsActionsJob() {
				continue
			}
			conclusion := ""
			if s.Conclusion != nil {
				conclusion = *s.Conclusion
			}
			out = append(out, github.CheckObservation{
				Repository: repo.ID, SHA: sha, Key: "check_suite:" + strconv.FormatInt(s.ID, 10),
				State: github.SuiteCheckState(s.Status, conclusion), UpdatedAt: s.UpdatedAt,
			})
		}
		return nil
	})
	if err != nil {
		return nil, gitErr("list check suites", err)
	}
	err = c.paged(ctx, auth, fmt.Sprintf("%s/status?per_page=%d", base, perPage), func(body []byte) error {
		var page struct {
			Statuses []struct {
				Context   string    `json:"context"`
				State     string    `json:"state"`
				UpdatedAt time.Time `json:"updated_at"`
			} `json:"statuses"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, s := range page.Statuses {
			out = append(out, github.CheckObservation{
				Repository: repo.ID, SHA: sha, Key: "status:" + s.Context,
				State: github.StatusCheckState(s.State), UpdatedAt: s.UpdatedAt,
			})
		}
		return nil
	})
	if err != nil {
		return nil, gitErr("get commit status", err)
	}
	return out, nil
}

// errStopPaging は、eachItem の each が残りを読まずに止めるために返す番兵のエラー。
var errStopPaging = errors.New("stop paging")

// FindLinkComment は PR(issue)のコメントをページの順に読み、この App が書いた、本文が github.LinkCommentHeading で
// 始まるコメントの ID を返す(いくつかあれば最初のもの。見つかったら残りのページは読まない)。該当するコメントが無い
// とき、または PR が無いときは domain.ErrNotFound。同じ組織に別のワークスペースの App が入っていても、その App の
// コメントは拾わない。
func (c *Client) FindLinkComment(ctx context.Context, installation int64, fullName string, number int) (int64, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return 0, err
	}
	type comment struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
		App  *struct {
			ID int64 `json:"id"`
		} `json:"performed_via_github_app"`
	}
	var found int64
	u := fmt.Sprintf("%s/repos/%s/issues/%d/comments?per_page=%d", c.apiURL, fullName, number, perPage)
	err = eachItem(ctx, c, auth, u, func(cm comment) error {
		if cm.App != nil && cm.App.ID == c.appID && strings.HasPrefix(cm.Body, github.LinkCommentHeading) {
			found = cm.ID
			return errStopPaging
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStopPaging) {
		return 0, fmt.Errorf("list issue comments: %w", err)
	}
	if found == 0 {
		return 0, fmt.Errorf("%w: link comment", domain.ErrNotFound)
	}
	return found, nil
}

// CreateIssueComment は PR(issue)にコメントを作り、そのコメントの ID を返す。
func (c *Client) CreateIssueComment(ctx context.Context, installation int64, fullName string, number int, body string) (int64, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	if err := c.writeComment(ctx, installation, http.MethodPost, fmt.Sprintf("%s/repos/%s/issues/%d/comments", c.apiURL, fullName, number), body, &out); err != nil {
		return 0, fmt.Errorf("create issue comment: %w", err)
	}
	return out.ID, nil
}

// UpdateIssueComment はコメントの本文を書き換える。
func (c *Client) UpdateIssueComment(ctx context.Context, installation int64, fullName string, commentID int64, body string) error {
	if err := c.writeComment(ctx, installation, http.MethodPatch, fmt.Sprintf("%s/repos/%s/issues/comments/%d", c.apiURL, fullName, commentID), body, nil); err != nil {
		return fmt.Errorf("update issue comment: %w", err)
	}
	return nil
}

func (c *Client) writeComment(ctx context.Context, installation int64, method, rawURL, body string, out any) error {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	_, err = c.send(req, out)
	return err
}

// installationAuth はインストールのトークンの Authorization の値を返す。期限の 5 分前まで使い回す。GitHub から
// 取り直す間はロックを持たない(他のインストールの呼び出しを待たせない。同じインストールで同時に取り直しても、
// どちらのトークンも使える)。
func (c *Client) installationAuth(ctx context.Context, installation int64) (string, error) {
	c.mu.Lock()
	t, ok := c.tokens[installation]
	c.mu.Unlock()
	if ok && c.now().Before(t.expiresAt.Add(-tokenRefreshMargin)) {
		return "token " + t.token, nil
	}
	jwtStr, err := c.appJWT()
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/app/installations/%d/access_tokens", c.apiURL, installation), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwtStr)
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if _, err := c.send(req, &out); err != nil {
		return "", fmt.Errorf("create installation token: %w", err)
	}
	c.mu.Lock()
	c.tokens[installation] = installationToken{token: out.Token, expiresAt: out.ExpiresAt}
	c.mu.Unlock()
	return "token " + out.Token, nil
}

func (c *Client) get(ctx context.Context, auth, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	_, err = c.send(req, out)
	return err
}

// errUnexpectedResponse は、一覧の応答が配列でない、次のページが別のホストにあるなど、応答が想定と違うこと(gitErr が
// 分類に使う)。
var errUnexpectedResponse = errors.New("unexpected github response")

// paged は全ページの本文を each に渡す。本文を丸ごと持つので、外部の人が長い文を書ける一覧には eachItem を使う。
func (c *Client) paged(ctx context.Context, auth, firstURL string, each func(body []byte) error) error {
	return c.pages(ctx, auth, firstURL, func(body io.Reader) error {
		raw, err := io.ReadAll(io.LimitReader(body, maxBody))
		if err != nil {
			return err
		}
		return each(raw)
	})
}

// eachItem は応答が配列の一覧を全ページ読み、要素を 1 つずつ each に渡す。持つのは要素 1 つ分だけなので、公開リポジトリの
// PR に長いコメントを大量に付けられてもメモリを使い切らない(ページの大きさに上限を置かないのもこのため)。
func eachItem[T any](ctx context.Context, c *Client, auth, firstURL string, each func(T) error) error {
	return c.pages(ctx, auth, firstURL, func(body io.Reader) error { return decodeItems(body, each) })
}

// decodeItems は JSON の配列の要素を 1 つずつ読んで each に渡す。
func decodeItems[T any](body io.Reader, each func(T) error) error {
	dec := json.NewDecoder(body)
	start, err := dec.Token()
	if err != nil {
		return err
	}
	if start != json.Delim('[') {
		return fmt.Errorf("%w: want a JSON array, got %v", errUnexpectedResponse, start)
	}
	for dec.More() {
		var item T
		if err := dec.Decode(&item); err != nil {
			return err
		}
		if err := each(item); err != nil {
			return err
		}
	}
	_, err = dec.Token() // 配列の終わり。途中で切れていればここでエラーになる
	return err
}

// page は 1 ページの本文を read に渡し、次のページの URL(無ければ空)を返す。
func (c *Client) page(ctx context.Context, auth, rawURL string, read func(body io.Reader) error) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", auth)
	resp, err := do(c.http, req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := read(resp.Body); err != nil {
		return "", fmt.Errorf("decode: %w", err)
	}
	return nextLink(resp.Header.Get("Link")), nil
}

// pages は Link の rel="next" をたどって全ページの本文を read に渡す。次のページは API と同じホストのものだけ読む
// (トークンを別のホストへ送らないため)。
func (c *Client) pages(ctx context.Context, auth, firstURL string, read func(body io.Reader) error) error {
	base, err := url.Parse(c.apiURL)
	if err != nil {
		return err
	}
	next := firstURL
	for next != "" {
		if next, err = c.page(ctx, auth, next, read); err != nil {
			return err
		}
		if next != "" {
			u, err := url.Parse(next)
			if err != nil || u.Scheme != base.Scheme || u.Host != base.Host {
				return fmt.Errorf("%w: next link %q", errUnexpectedResponse, next)
			}
		}
	}
	return nil
}

// nextLink は Link ヘッダーの rel="next" の URL を返す。無ければ空。
func nextLink(header string) string {
	for _, part := range strings.Split(header, ",") {
		target, params, ok := strings.Cut(part, ";")
		if !ok || !strings.Contains(params, `rel="next"`) {
			continue
		}
		return strings.Trim(strings.TrimSpace(target), "<>")
	}
	return ""
}

// statusError は GitHub が 2xx 以外を返したことを表す。accepted は応答の X-Accepted-GitHub-Permissions(要る権限)、
// message は本文の GitHub の文(git.go の失敗の分類が使う)。
type statusError struct {
	method, path      string
	status            int
	accepted, message string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("github api %s %s: status %d", e.method, e.path, e.status)
}

func (c *Client) send(req *http.Request, out any) (http.Header, error) {
	return send(c.http, req, out)
}

// do は共通のヘッダーを付けて送り、2xx の応答を返す(本文は呼び出し元が閉じる)。2xx 以外は responseError で分類した
// エラーにする。
func do(httpClient *http.Client, req *http.Request) (*http.Response, error) {
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, err
	}
	return nil, responseError(req, resp, body)
}

// send は do で送り、2xx の本文を out に読む。
func send(httpClient *http.Client, req *http.Request, out any) (http.Header, error) {
	resp, err := do(httpClient, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, err
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return nil, errors.Join(errors.New("decode github response"), err)
		}
	}
	return resp.Header, nil
}

// responseError は 2xx 以外の応答(本文 body)を *statusError にし、404 は domain.ErrNotFound で、呼び出しの上限
// (429、残りが 0 か Retry-After つきの 403)は github.ErrRateLimited で、それ以外の 4xx は github.ErrRejected で包む。
func responseError(req *http.Request, resp *http.Response, body []byte) error {
	err := &statusError{
		method: req.Method, path: req.URL.Path, status: resp.StatusCode,
		accepted: resp.Header.Get("X-Accepted-GitHub-Permissions"), message: errorMessage(body),
	}
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %w", domain.ErrNotFound, err)
	}
	if rateLimited(resp) {
		return fmt.Errorf("%w: %w", github.ErrRateLimited, err)
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return fmt.Errorf("%w: %w", github.ErrRejected, err)
	}
	return err
}

// rateLimited は GitHub の応答が呼び出しの上限に達したことを表すか(429、または残りが 0 か Retry-After つきの 403)。
func rateLimited(resp *http.Response) bool {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""
	}
	return false
}
