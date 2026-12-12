package githubapi_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v4/jwa"
	"github.com/lestrrat-go/jwx/v4/jwt"

	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/githubapi"
)

var t0 = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return key, string(pemBytes)
}

func newClient(t *testing.T, srv *httptest.Server, pemStr string, now func() time.Time) *githubapi.Client {
	t.Helper()
	c, err := githubapi.New(config.GitHubConfig{
		AppID: 42, ClientID: "cid", ClientSecret: "csecret", PrivateKeyPEM: pemStr,
		APIURL: srv.URL, WebURL: srv.URL,
	}, srv.Client(), now)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func TestNew_RejectsBadKey(t *testing.T) {
	_, err := githubapi.New(config.GitHubConfig{AppID: 1, PrivateKeyPEM: "nope"}, http.DefaultClient, time.Now)
	if err == nil {
		t.Fatal("エラーになるはずが nil")
	}
}

func TestNew_AcceptsPKCS8(t *testing.T) {
	key, _ := newKey(t)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	p := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if _, err := githubapi.New(config.GitHubConfig{AppID: 1, PrivateKeyPEM: p}, http.DefaultClient, time.Now); err != nil {
		t.Fatal(err)
	}
}

func TestClient_AppJWT(t *testing.T) {
	key, pemStr := newKey(t)
	clk := &clock{t: t0}
	var gotAuth, gotAccept, gotVersion string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotVersion = r.Header.Get("X-GitHub-Api-Version")
		writeJSON(w, map[string]any{"id": 7, "account": map[string]any{"id": 70, "login": "octo", "type": "Organization"}})
	}))
	defer srv.Close()
	c := newClient(t, srv, pemStr, clk.now)

	inst, err := c.Installation(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if inst.ID != 7 || inst.Account != "octo" || !inst.AccountType.IsOrganization() || inst.AccountID != 70 {
		t.Errorf("inst = %+v", inst)
	}
	raw, ok := strings.CutPrefix(gotAuth, "Bearer ")
	if !ok {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	tok, err := jwt.Parse([]byte(raw), jwt.WithKey(jwa.RS256(), &key.PublicKey), jwt.WithValidate(true), jwt.WithClock(jwt.ClockFunc(clk.now)))
	if err != nil {
		t.Fatal(err)
	}
	if iss, _ := tok.Issuer(); iss != "42" {
		t.Errorf("iss = %q", iss)
	}
	iat, _ := tok.IssuedAt()
	exp, _ := tok.Expiration()
	if d := exp.Sub(iat); d > 10*time.Minute || d <= 0 {
		t.Errorf("exp - iat = %v", d)
	}
	if !iat.Before(t0) {
		t.Errorf("iat = %v, 時計のずれに備えて now より前にする", iat)
	}
	if gotAccept != "application/vnd.github+json" || gotVersion == "" {
		t.Errorf("Accept = %q, X-GitHub-Api-Version = %q", gotAccept, gotVersion)
	}
}

func TestClient_InstallationTokenCached(t *testing.T) {
	_, pemStr := newKey(t)
	clk := &clock{t: t0}
	var mu sync.Mutex
	tokenCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/app/installations/9/access_tokens" && r.Method == http.MethodPost:
			mu.Lock()
			tokenCalls++
			n := tokenCalls
			mu.Unlock()
			writeJSON(w, map[string]any{"token": fmt.Sprintf("tok%d", n), "expires_at": clk.now().Add(time.Hour).Format(time.RFC3339)})
		case r.URL.Path == "/repos/o/r/pulls/3":
			if want := fmt.Sprintf("token tok%d", tokenCalls); r.Header.Get("Authorization") != want {
				t.Errorf("Authorization = %q, want %q", r.Header.Get("Authorization"), want)
			}
			writeJSON(w, map[string]any{"number": 3, "state": "open", "updated_at": t0.Format(time.RFC3339), "head": map[string]any{"ref": "b", "sha": "s"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newClient(t, srv, pemStr, clk.now)
	repo := github.Repository{ID: 1, FullName: "o/r"}

	for range 2 {
		if _, err := c.PullRequest(t.Context(), 9, repo, 3); err != nil {
			t.Fatal(err)
		}
	}
	if tokenCalls != 1 {
		t.Fatalf("access_tokens の呼び出し = %d, want 1", tokenCalls)
	}
	clk.advance(56 * time.Minute) // 期限の 5 分前を過ぎる
	if _, err := c.PullRequest(t.Context(), 9, repo, 3); err != nil {
		t.Fatal(err)
	}
	if tokenCalls != 2 {
		t.Fatalf("期限前に取り直していない: %d", tokenCalls)
	}
}

func TestClient_ExchangeCodeAndUserInstallations(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("client_id") != "cid" || r.Form.Get("client_secret") != "csecret" || r.Form.Get("code") != "the-code" {
				t.Errorf("form = %v", r.Form)
			}
			writeJSON(w, map[string]any{"access_token": "utok"})
		case "/user/installations":
			if r.Header.Get("Authorization") != "Bearer utok" {
				t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
			}
			if r.URL.Query().Get("page") == "2" {
				writeJSON(w, map[string]any{"installations": []map[string]any{{"id": 2, "account": map[string]any{"login": "bob", "type": "User"}}}})
				return
			}
			w.Header().Set("Link", fmt.Sprintf(`<%s/user/installations?page=2>; rel="next", <%s/user/installations?page=2>; rel="last"`, srv.URL, srv.URL))
			writeJSON(w, map[string]any{"installations": []map[string]any{{"id": 1, "account": map[string]any{"login": "octo", "type": "Organization"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newClient(t, srv, pemStr, time.Now)

	tok, err := c.ExchangeCode(t.Context(), "the-code")
	if err != nil {
		t.Fatal(err)
	}
	if tok != "utok" {
		t.Fatalf("token = %q", tok)
	}
	insts, err := c.UserInstallations(t.Context(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if len(insts) != 2 || insts[0].ID != 1 || insts[1].Account != "bob" || !insts[1].AccountType.IsUser() {
		t.Fatalf("insts = %+v", insts)
	}
}

// 未知のアカウントの種類(Enterprise 等)のインストールは、一覧の取得を失敗にせず外す。
func TestClient_UserInstallationsSkipsUnknownAccountType(t *testing.T) {
	_, pemStr := newKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"installations": []map[string]any{
			{"id": 1, "account": map[string]any{"login": "corp", "type": "Enterprise"}},
			{"id": 2, "account": map[string]any{"login": "octo", "type": "Organization"}},
		}})
	}))
	defer srv.Close()
	c := newClient(t, srv, pemStr, time.Now)
	insts, err := c.UserInstallations(t.Context(), "utok")
	if err != nil {
		t.Fatal(err)
	}
	if len(insts) != 1 || insts[0].ID != 2 {
		t.Fatalf("insts = %+v, want only #2", insts)
	}
}

// 不正・期限切れの code(200 で OAuth の error が返る、またはトークンが無い)は ErrValidation。エラー文に code を出さない。
func TestClient_ExchangeCodeError(t *testing.T) {
	_, pemStr := newKey(t)
	for name, body := range map[string]map[string]any{
		"oauth error": {"error": "bad_verification_code"},
		"no token":    {},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, body)
			}))
			defer srv.Close()
			c := newClient(t, srv, pemStr, time.Now)
			_, err := c.ExchangeCode(t.Context(), "secret-code")
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
			if strings.Contains(err.Error(), "secret-code") {
				t.Errorf("error leaks the code: %v", err)
			}
		})
	}
}

// GitHub の 5xx は ErrValidation にしない(一時的な失敗)。
func TestClient_ExchangeCodeServerError(t *testing.T) {
	_, pemStr := newKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	c := newClient(t, srv, pemStr, time.Now)
	if _, err := c.ExchangeCode(t.Context(), "x"); err == nil || errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want a non-validation error", err)
	}
}

// installationServer は access_tokens を返し、それ以外を handler に渡す。
func installationServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/access_tokens") {
			writeJSON(w, map[string]any{"token": "itok", "expires_at": t0.Add(time.Hour).Format(time.RFC3339)})
			return
		}
		handler(w, r)
	}))
}

func TestClient_PullRequestMapping(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"number": 5, "title": "TM-1 fix", "body": "本文", "state": "closed", "draft": true,
			"merged_at":  "2026-12-12T09:00:00Z",
			"created_at": "2026-12-12T08:00:00Z",
			"updated_at": "2026-12-12T09:30:00Z",
			"html_url":   "https://github.com/o/r/pull/5",
			"head":       map[string]any{"ref": "feature/x", "sha": "deadbeef"},
			"base":       map[string]any{"repo": map[string]any{"id": 11, "full_name": "o/renamed"}},
		})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, err := c.PullRequest(t.Context(), 9, github.Repository{ID: 11, FullName: "o/r"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := github.PullRequestObservation{
		Repository: 11, RepositoryName: "o/renamed", Number: 5, Title: "TM-1 fix", Body: "本文", HeadRef: "feature/x", HeadSHA: "deadbeef",
		URL: "https://github.com/o/r/pull/5", State: github.PRStateMerged, Draft: true,
		CreatedAt: time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC),
	}
	if got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestClient_RecentPullRequests(t *testing.T) {
	_, pemStr := newKey(t)
	var query string
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		writeJSON(w, []map[string]any{
			{"number": 1, "state": "open", "updated_at": "2026-12-12T09:30:00Z", "head": map[string]any{"ref": "a", "sha": "s1"}},
			{"number": 2, "state": "closed", "updated_at": "2026-12-12T09:00:00Z", "head": map[string]any{"ref": "b", "sha": "s2"}},
		})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })
	got, err := c.RecentPullRequests(t.Context(), 9, github.Repository{ID: 11, FullName: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].State != github.PRStateClosed || got[0].Repository != 11 || got[0].RepositoryName != "o/r" {
		t.Errorf("got %+v", got)
	}
	for _, p := range []string{"state=all", "sort=updated", "direction=desc", "per_page=50"} {
		if !strings.Contains(query, p) {
			t.Errorf("query %q に %s が無い", query, p)
		}
	}
}

func TestClient_ReviewsMapping(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{
			{"id": 1, "state": "APPROVED", "submitted_at": "2026-12-12T09:00:00Z", "user": map[string]any{"id": 100}},
			{"id": 2, "state": "CHANGES_REQUESTED", "submitted_at": "2026-12-12T09:01:00Z", "user": map[string]any{"id": 101}},
			{"id": 3, "state": "COMMENTED", "submitted_at": "2026-12-12T09:02:00Z", "user": map[string]any{"id": 102}},
			{"id": 4, "state": "DISMISSED", "submitted_at": "2026-12-12T09:03:00Z", "user": map[string]any{"id": 103}},
			{"id": 5, "state": "PENDING", "user": map[string]any{"id": 104}},
		})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })
	got, err := c.Reviews(t.Context(), 9, github.Repository{FullName: "o/r"}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("PENDING を除いた 4 件のはず: %+v", got)
	}
	if got[0].Reviewer != 100 || got[0].ReviewID != 1 || !got[0].State.IsApproved() {
		t.Errorf("got[0] = %+v", got[0])
	}
	if !got[1].State.IsChangesRequested() || !got[2].State.IsCommented() || !got[3].State.IsDismissed() {
		t.Errorf("states = %+v", got)
	}
}

func TestClient_ChecksMapping(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/commits/sha1/check-suites":
			writeJSON(w, map[string]any{"check_suites": []map[string]any{
				{"id": 10, "status": "completed", "conclusion": "success", "updated_at": "2026-12-12T09:00:00Z"},
				{"id": 11, "status": "in_progress", "conclusion": nil, "updated_at": "2026-12-12T09:01:00Z"},
				{"id": 12, "status": "completed", "conclusion": "neutral", "updated_at": "2026-12-12T09:02:00Z"},
				{"id": 13, "status": "completed", "conclusion": "timed_out", "updated_at": "2026-12-12T09:03:00Z"},
			}})
		case "/repos/o/r/commits/sha1/status":
			writeJSON(w, map[string]any{"statuses": []map[string]any{
				{"context": "ci/build", "state": "failure", "updated_at": "2026-12-12T09:04:00Z"},
				{"context": "ci/lint", "state": "pending", "updated_at": "2026-12-12T09:05:00Z"},
				{"context": "ci/test", "state": "error", "updated_at": "2026-12-12T09:06:00Z"},
				{"context": "ci/ok", "state": "success", "updated_at": "2026-12-12T09:07:00Z"},
			}})
		default:
			http.NotFound(w, r)
		}
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })
	got, err := c.Checks(t.Context(), 9, github.Repository{ID: 11, FullName: "o/r"}, "sha1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]github.CheckState{
		"check_suite:10":  github.CheckSuccess,
		"check_suite:11":  github.CheckPending,
		"check_suite:12":  github.CheckSuccess,
		"check_suite:13":  github.CheckFailure,
		"status:ci/build": github.CheckFailure,
		"status:ci/lint":  github.CheckPending,
		"status:ci/test":  github.CheckFailure,
		"status:ci/ok":    github.CheckSuccess,
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for _, o := range got {
		if s, ok := want[o.Key]; !ok || s != o.State || o.SHA != "sha1" || o.Repository != 11 || o.UpdatedAt.IsZero() {
			t.Errorf("unexpected %+v", o)
		}
	}
}

func TestClient_InstallationRepositories(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *httptest.Server
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, map[string]any{"repositories": []map[string]any{{"id": 2, "full_name": "o/b", "private": false, "html_url": "https://github.com/o/b"}}})
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/installation/repositories?per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, map[string]any{"repositories": []map[string]any{{"id": 1, "full_name": "o/a", "private": true, "html_url": "https://github.com/o/a"}}})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })
	got, err := c.InstallationRepositories(t.Context(), 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != 1 || !got[0].Private || got[0].Installation != 9 || got[1].FullName != "o/b" {
		t.Errorf("got %+v", got)
	}
}

func TestClient_NotFound(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })
	_, err := c.PullRequest(t.Context(), 9, github.Repository{FullName: "o/r"}, 1)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestClient_ServerError(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })
	_, err := c.PullRequest(t.Context(), 9, github.Repository{FullName: "o/r"}, 1)
	if err == nil || errors.Is(err, domain.ErrNotFound) || !strings.Contains(err.Error(), "502") {
		t.Fatalf("err = %v", err)
	}
}
