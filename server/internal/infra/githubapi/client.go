// Package githubapi は GitHub の REST API のクライアント。GitHub App の JWT とインストールのトークンで認証し、
// 読んだ値を domain/github の観測の型に写す。ワークスペースの ID は知らないので、返す値では空のままにする。
package githubapi

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/config"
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

// Client は GitHub の REST API のクライアント。
type Client struct {
	appID        int64
	clientID     string
	clientSecret string
	apiURL       string
	webURL       string
	key          *rsa.PrivateKey
	http         *http.Client
	now          func() time.Time

	mu     sync.Mutex
	tokens map[int64]installationToken
}

var _ appgithub.API = (*Client)(nil)

// New はクライアントを作る。秘密鍵の PEM(PKCS#1 と PKCS#8)を読めなければエラー。
func New(cfg config.GitHubConfig, httpClient *http.Client, now func() time.Time) (*Client, error) {
	key, err := parsePrivateKey(cfg.PrivateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("github app private key: %w", err)
	}
	return &Client{
		appID:        cfg.AppID,
		clientID:     cfg.ClientID,
		clientSecret: cfg.ClientSecret,
		apiURL:       strings.TrimRight(cfg.APIURL, "/"),
		webURL:       strings.TrimRight(cfg.WebURL, "/"),
		key:          key,
		http:         httpClient,
		now:          now,
		tokens:       map[int64]installationToken{},
	}, nil
}

// ExchangeCode は OAuth の code を user access token に換える。
func (c *Client) ExchangeCode(ctx context.Context, code string) (string, error) {
	form := url.Values{"client_id": {c.clientID}, "client_secret": {c.clientSecret}, "code": {code}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.webURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json") // 既定では form 形式で返る
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if _, err := c.send(req, &out); err != nil {
		return "", fmt.Errorf("exchange code: %w", err)
	}
	// 不正・期限切れの code は 200 で error を返す。利用者の入力の誤りなので ErrValidation にする(code は出さない)。
	if out.Error != "" || out.AccessToken == "" {
		return "", fmt.Errorf("%w: invalid or expired oauth code (%s)", domain.ErrValidation, out.Error)
	}
	return out.AccessToken, nil
}

type installationJSON struct {
	ID      int64 `json:"id"`
	Account struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
}

func (i installationJSON) toDomain() (github.Installation, error) {
	t, err := github.ParseAccountType(i.Account.Type)
	if err != nil {
		return github.Installation{}, err
	}
	return github.Installation{ID: github.InstallationID(i.ID), Account: i.Account.Login, AccountType: t}, nil
}

// UserInstallations は user access token の利用者がアクセスできるインストールを全ページ読む。
func (c *Client) UserInstallations(ctx context.Context, userToken string) ([]github.Installation, error) {
	var out []github.Installation
	err := c.paged(ctx, "Bearer "+userToken, c.apiURL+"/user/installations?per_page="+strconv.Itoa(perPage), func(body []byte) error {
		var page struct {
			Installations []installationJSON `json:"installations"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, i := range page.Installations {
			inst, err := i.toDomain()
			if err != nil {
				return err
			}
			out = append(out, inst)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list user installations: %w", err)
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
		return nil, err
	}
	var out []github.Repository
	err = c.paged(ctx, auth, c.apiURL+"/installation/repositories?per_page="+strconv.Itoa(perPage), func(body []byte) error {
		var page struct {
			Repositories []struct {
				ID       int64  `json:"id"`
				FullName string `json:"full_name"`
				Private  bool   `json:"private"`
				HTMLURL  string `json:"html_url"`
			} `json:"repositories"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, r := range page.Repositories {
			out = append(out, github.Repository{
				ID: github.RepositoryID(r.ID), Installation: github.InstallationID(installation),
				FullName: r.FullName, Private: r.Private, URL: r.HTMLURL,
			})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list installation repositories: %w", err)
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
	UpdatedAt time.Time  `json:"updated_at"`
	HTMLURL   string     `json:"html_url"`
	Head      struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
}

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
		Repository: repo.ID, Number: p.Number, Title: p.Title, Body: p.Body,
		HeadRef: p.Head.Ref, HeadSHA: p.Head.SHA, URL: p.HTMLURL,
		State: state, Draft: p.Draft, UpdatedAt: p.UpdatedAt,
	}, nil
}

// PullRequest はプルリクエスト 1 件を読む。
func (c *Client) PullRequest(ctx context.Context, installation int64, repo github.Repository, number int) (github.PullRequestObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return github.PullRequestObservation{}, err
	}
	var out pullRequestJSON
	if err := c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/pulls/%d", c.apiURL, repo.FullName, number), &out); err != nil {
		return github.PullRequestObservation{}, fmt.Errorf("get pull request: %w", err)
	}
	return out.toDomain(repo)
}

// RecentPullRequests は更新の新しい順にプルリクエストを 1 ページ(50 件)読む。
func (c *Client) RecentPullRequests(ctx context.Context, installation int64, repo github.Repository) ([]github.PullRequestObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, err
	}
	var raw []pullRequestJSON
	u := fmt.Sprintf("%s/repos/%s/pulls?state=all&sort=updated&direction=desc&per_page=%d", c.apiURL, repo.FullName, recentPerPage)
	if err := c.get(ctx, auth, u, &raw); err != nil {
		return nil, fmt.Errorf("list pull requests: %w", err)
	}
	out := make([]github.PullRequestObservation, 0, len(raw))
	for _, p := range raw {
		o, err := p.toDomain(repo)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

// Reviews はプルリクエストのレビューを全ページ読む。提出前(PENDING)のレビューは除く。
func (c *Client) Reviews(ctx context.Context, installation int64, repo github.Repository, number int) ([]github.ReviewObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, err
	}
	var out []github.ReviewObservation
	u := fmt.Sprintf("%s/repos/%s/pulls/%d/reviews?per_page=%d", c.apiURL, repo.FullName, number, perPage)
	err = c.paged(ctx, auth, u, func(body []byte) error {
		var page []struct {
			ID          int64      `json:"id"`
			State       string     `json:"state"`
			SubmittedAt *time.Time `json:"submitted_at"`
			User        *struct {
				ID int64 `json:"id"`
			} `json:"user"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, r := range page {
			state, err := github.ParseReviewState(strings.ToLower(r.State))
			if err != nil || r.SubmittedAt == nil || r.User == nil {
				continue // PENDING・提出時刻や投稿者の無いもの・未知の状態は取らない
			}
			out = append(out, github.ReviewObservation{Reviewer: r.User.ID, ReviewID: r.ID, State: state, SubmittedAt: *r.SubmittedAt})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list reviews: %w", err)
	}
	return out, nil
}

// Checks はコミットの CI(check suite と commit status)を読む。
func (c *Client) Checks(ctx context.Context, installation int64, repo github.Repository, sha string) ([]github.CheckObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, err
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
			} `json:"check_suites"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, s := range page.CheckSuites {
			conclusion := ""
			if s.Conclusion != nil {
				conclusion = *s.Conclusion
			}
			out = append(out, github.CheckObservation{
				Repository: repo.ID, SHA: sha, Key: "check_suite:" + strconv.FormatInt(s.ID, 10),
				State: suiteState(s.Status, conclusion), UpdatedAt: s.UpdatedAt,
			})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list check suites: %w", err)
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
				State: statusState(s.State), UpdatedAt: s.UpdatedAt,
			})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("get commit status: %w", err)
	}
	return out, nil
}

// suiteState は check suite の status と conclusion を CI の状態に写す。completed 以外は実行中、
// completed の success・neutral・skipped は成功、それ以外の結論は失敗。
func suiteState(status, conclusion string) github.CheckState {
	if status != "completed" {
		return github.CheckPending
	}
	switch conclusion {
	case "success", "neutral", "skipped":
		return github.CheckSuccess
	}
	return github.CheckFailure
}

// statusState は commit status の state を CI の状態に写す。
func statusState(state string) github.CheckState {
	switch state {
	case "success":
		return github.CheckSuccess
	case "pending":
		return github.CheckPending
	}
	return github.CheckFailure // failure・error
}

// installationAuth はインストールのトークンの Authorization の値を返す。期限の 5 分前まで使い回す。
func (c *Client) installationAuth(ctx context.Context, installation int64) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.tokens[installation]; ok && c.now().Before(t.expiresAt.Add(-tokenRefreshMargin)) {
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
	c.tokens[installation] = installationToken{token: out.Token, expiresAt: out.ExpiresAt}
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

// paged は Link の rel="next" をたどって全ページの本文を each に渡す。次のページは API と同じホストのものだけ読む
// (トークンを別のホストへ送らないため)。
func (c *Client) paged(ctx context.Context, auth, firstURL string, each func(body []byte) error) error {
	base, err := url.Parse(c.apiURL)
	if err != nil {
		return err
	}
	next := firstURL
	for next != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, next, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", auth)
		var raw json.RawMessage
		header, err := c.send(req, &raw)
		if err != nil {
			return err
		}
		if err := each(raw); err != nil {
			return fmt.Errorf("decode: %w", err)
		}
		next = nextLink(header.Get("Link"))
		if next != "" {
			u, err := url.Parse(next)
			if err != nil || u.Scheme != base.Scheme || u.Host != base.Host {
				return fmt.Errorf("unexpected next link %q", next)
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

// send は共通のヘッダーを付けて送り、2xx の本文を out に読む。2xx 以外は状態コードを含むエラーにし、404 は
// domain.ErrNotFound で包む。
func (c *Client) send(req *http.Request, out any) (http.Header, error) {
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		err := fmt.Errorf("github api %s %s: status %d", req.Method, req.URL.Path, resp.StatusCode)
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%w: %w", domain.ErrNotFound, err)
		}
		return nil, err
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return nil, errors.Join(errors.New("decode github response"), err)
		}
	}
	return resp.Header, nil
}
