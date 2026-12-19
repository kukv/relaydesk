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
	"sync/atomic"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v4/jwa"
	"github.com/lestrrat-go/jwx/v4/jwt"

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
	c, err := newApps(srv, now).ForApp(testApp(42), pemStr)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func TestForApp_AcceptsPKCS8(t *testing.T) {
	key, _ := newKey(t)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	p := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	apps := githubapi.NewApps(githubapi.Endpoints{APIURL: "https://api.github.example"}, http.DefaultClient, time.Now)
	if _, err := apps.ForApp(testApp(1), p); err != nil {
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

	for range 2 {
		if _, err := c.PullRequestByName(t.Context(), 9, "o/r", 3); err != nil {
			t.Fatal(err)
		}
	}
	if tokenCalls != 1 {
		t.Fatalf("access_tokens の呼び出し = %d, want 1", tokenCalls)
	}
	clk.advance(56 * time.Minute) // 期限の 5 分前を過ぎる
	if _, err := c.PullRequestByName(t.Context(), 9, "o/r", 3); err != nil {
		t.Fatal(err)
	}
	if tokenCalls != 2 {
		t.Fatalf("期限前に取り直していない: %d", tokenCalls)
	}
}

// 未知のアカウントの種類(Enterprise 等)のインストールは、一覧の取得を失敗にせず外す。
func TestClient_AppInstallationsSkipsUnknownAccountType(t *testing.T) {
	_, pemStr := newKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{
			{"id": 1, "account": map[string]any{"login": "corp", "type": "Enterprise"}},
			{"id": 2, "account": map[string]any{"login": "octo", "type": "Organization"}},
		})
	}))
	defer srv.Close()
	c := newClient(t, srv, pemStr, time.Now)
	insts, err := c.AppInstallations(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(insts) != 1 || insts[0].ID != 2 {
		t.Fatalf("insts = %+v, want only #2", insts)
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

func TestClient_PullRequestByNameMapping(t *testing.T) {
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

	got, err := c.PullRequestByName(t.Context(), 9, "o/r", 5)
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

// プルリクエストの user から作者を埋める(type が Bot ならボット)。user の無いものは作者が分からない(ゼロ値)。
func TestClient_PullRequestAuthor(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []map[string]any{
			{"number": 1, "state": "open", "user": map[string]any{"id": 29139614, "login": "renovate[bot]", "type": "Bot"}},
			{"number": 2, "state": "open", "user": map[string]any{"id": 42, "login": "alice", "type": "User"}},
			{"number": 3, "state": "open"},
		})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })
	got, err := c.RecentPullRequests(t.Context(), 9, github.Repository{ID: 11, FullName: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	want := []github.Author{{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true}, {ID: 42, Login: "alice"}, {}}
	if len(got) != len(want) {
		t.Fatalf("got %d pull requests", len(got))
	}
	for i := range want {
		if got[i].Author != want[i] {
			t.Errorf("#%d author = %+v, want %+v", got[i].Number, got[i].Author, want[i])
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
				{"id": 10, "status": "completed", "conclusion": "success", "latest_check_runs_count": 1, "updated_at": "2026-12-12T09:00:00Z"},
				{"id": 11, "status": "in_progress", "conclusion": nil, "latest_check_runs_count": 1, "updated_at": "2026-12-12T09:01:00Z"},
				{"id": 12, "status": "completed", "conclusion": "neutral", "latest_check_runs_count": 1, "updated_at": "2026-12-12T09:02:00Z"},
				{"id": 13, "status": "completed", "conclusion": "timed_out", "latest_check_runs_count": 1, "updated_at": "2026-12-12T09:03:00Z"},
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

// checks の権限を持つ App ごとに GitHub が suite を作るので、実行を作らない App(renovate・claude)の suite は実行 0 件の
// queued のまま残る。これは CI に数えない。GitHub Actions の実行 0 件の suite はジョブが作られる前のことがあるので、
// 実行中として残す。
func TestChecks_SkipsSuitesWithoutRuns(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/commits/sha1/check-suites":
			writeJSON(w, map[string]any{"check_suites": []map[string]any{
				{"id": 1, "status": "queued", "conclusion": nil, "latest_check_runs_count": 0, "app": map[string]any{"slug": "renovate"}, "updated_at": "2026-12-12T09:00:00Z"},
				{"id": 2, "status": "queued", "conclusion": nil, "latest_check_runs_count": 0, "app": map[string]any{"slug": "claude"}, "updated_at": "2026-12-12T09:00:00Z"},
				{"id": 3, "status": "queued", "conclusion": nil, "latest_check_runs_count": 0, "app": map[string]any{"slug": "github-actions"}, "updated_at": "2026-12-12T09:00:00Z"},
				{"id": 4, "status": "completed", "conclusion": "success", "latest_check_runs_count": 5, "app": map[string]any{"slug": "github-actions"}, "updated_at": "2026-12-12T09:05:00Z"},
			}})
		case "/repos/o/r/commits/sha1/status":
			writeJSON(w, map[string]any{"statuses": []map[string]any{}})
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
		"check_suite:3": github.CheckPending,
		"check_suite:4": github.CheckSuccess,
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want github-actions の 2 つだけ", got)
	}
	for _, o := range got {
		if s, ok := want[o.Key]; !ok || s != o.State {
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
	if len(got) != 2 || got[0].ID != 1 || !got[0].Private || got[1].FullName != "o/b" {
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
	_, err := c.PullRequestByName(t.Context(), 9, "o/r", 1)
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
	_, err := c.PullRequestByName(t.Context(), 9, "o/r", 1)
	if err == nil || errors.Is(err, domain.ErrNotFound) || !strings.Contains(err.Error(), "502") {
		t.Fatalf("err = %v", err)
	}
}

// 呼び出しの上限(429、残りが 0 の 403、Retry-After つきの 403)は github.ErrRateLimited。ほかの 403 は違う。
func TestClient_RateLimited(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		headers map[string]string
		limited bool
	}{
		{"429", http.StatusTooManyRequests, nil, true},
		{"403 primary", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "0"}, true},
		{"403 secondary", http.StatusForbidden, map[string]string{"Retry-After": "60"}, true},
		{"403 forbidden", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "4999"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.headers {
					w.Header().Set(k, v)
				}
				http.Error(w, "limited", tt.status)
			})
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })
			_, err := c.PullRequestByName(t.Context(), 9, "o/r", 1)
			if err == nil || errors.Is(err, github.ErrRateLimited) != tt.limited {
				t.Fatalf("err = %v, want rate limited = %v", err, tt.limited)
			}
		})
	}
}

// あるインストールのトークンの取得を待っている間も、同じ App の別のインストールの呼び出しは待たされない。
func TestClient_TokenFetchDoesNotBlockOtherInstallations(t *testing.T) {
	_, pemStr := newKey(t)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/installations/1/access_tokens":
			<-release
			writeJSON(w, map[string]any{"token": "tok1", "expires_at": t0.Add(time.Hour).Format(time.RFC3339)})
		case "/app/installations/2/access_tokens":
			writeJSON(w, map[string]any{"token": "tok2", "expires_at": t0.Add(time.Hour).Format(time.RFC3339)})
		default:
			writeJSON(w, map[string]any{"number": 3, "state": "open", "updated_at": t0.Format(time.RFC3339), "head": map[string]any{"ref": "b", "sha": "s"}})
		}
	}))
	defer srv.Close()
	defer close(release)
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	started := make(chan struct{})
	go func() {
		close(started)
		_, _ = c.PullRequestByName(t.Context(), 1, "o/r", 3)
	}()
	<-started
	time.Sleep(50 * time.Millisecond) // インストール 1 のトークンの取得を待たせておく
	done := make(chan error, 1)
	go func() {
		_, err := c.PullRequestByName(t.Context(), 2, "o/r", 3)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("installation 2 waited for installation 1's token")
	}
}

func TestClient_CreateIssueComment(t *testing.T) {
	_, pemStr := newKey(t)
	var gotMethod, gotPath, gotAuth string
	var gotBody map[string]any
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"id": 4242})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	id, err := c.CreateIssueComment(t.Context(), 9, "o/r", 5, "本文")
	if err != nil {
		t.Fatal(err)
	}
	if id != 4242 {
		t.Errorf("id = %d", id)
	}
	if gotMethod != http.MethodPost || gotPath != "/repos/o/r/issues/5/comments" || gotAuth != "token itok" {
		t.Errorf("request = %s %s %s", gotMethod, gotPath, gotAuth)
	}
	if len(gotBody) != 1 || gotBody["body"] != "本文" {
		t.Errorf("body = %v", gotBody)
	}
}

func TestClient_UpdateIssueComment(t *testing.T) {
	_, pemStr := newKey(t)
	var gotMethod, gotPath string
	var gotBody map[string]any
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Error(err)
		}
		writeJSON(w, map[string]any{"id": 4242})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	if err := c.UpdateIssueComment(t.Context(), 9, "o/r", 4242, "新しい本文"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPatch || gotPath != "/repos/o/r/issues/comments/4242" {
		t.Errorf("request = %s %s", gotMethod, gotPath)
	}
	if len(gotBody) != 1 || gotBody["body"] != "新しい本文" {
		t.Errorf("body = %v", gotBody)
	}
}

// 書き込みの失敗: 404 は ErrNotFound、上限は ErrRateLimited、それ以外の 4xx は ErrRejected。
func TestClient_CommentWriteErrors(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		headers     map[string]string
		notFound    bool
		rateLimited bool
		rejected    bool
	}{
		{"404", http.StatusNotFound, nil, true, false, false},
		{"403 forbidden", http.StatusForbidden, nil, false, false, true},
		{"422", http.StatusUnprocessableEntity, nil, false, false, true},
		{"429", http.StatusTooManyRequests, nil, false, true, false},
		{"403 primary", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "0"}, false, true, false},
		{"403 secondary", http.StatusForbidden, map[string]string{"Retry-After": "60"}, false, true, false},
		{"502", http.StatusBadGateway, nil, false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.headers {
					w.Header().Set(k, v)
				}
				http.Error(w, "x", tt.status)
			})
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })
			for name, call := range map[string]func() error{
				"update": func() error { return c.UpdateIssueComment(t.Context(), 9, "o/r", 1, "b") },
				"create": func() error { _, err := c.CreateIssueComment(t.Context(), 9, "o/r", 1, "b"); return err },
			} {
				err := call()
				if err == nil {
					t.Fatalf("%s: err = nil", name)
				}
				if errors.Is(err, domain.ErrNotFound) != tt.notFound ||
					errors.Is(err, github.ErrRateLimited) != tt.rateLimited ||
					errors.Is(err, github.ErrRejected) != tt.rejected {
					t.Errorf("%s: err = %v", name, err)
				}
			}
		})
	}
}

// linkCommentJSON は issue のコメントの一覧の 1 件。appID が 0 なら performed_via_github_app を null にする。
func linkCommentJSON(id, appID int64, body string) map[string]any {
	c := map[string]any{"id": id, "body": body, "performed_via_github_app": nil}
	if appID != 0 {
		c["performed_via_github_app"] = map[string]any{"id": appID}
	}
	return c
}

// この App(ID 42)が書いた、見出しで始まるコメントの ID を返す。他の App のもの・人のもの・見出しの違うものは拾わない。
// 一覧はページをたどって読み、いくつかあれば先のものを返す。
func TestClient_FindLinkComment(t *testing.T) {
	_, pemStr := newKey(t)
	heading := github.LinkCommentHeading
	var srv *httptest.Server
	var gotPath, gotPerPage string
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, []map[string]any{
				linkCommentJSON(4, 42, "前置き\n"+heading),
				linkCommentJSON(5, 42, heading+"\n- [TM-1](x)"),
				linkCommentJSON(6, 42, heading+"\n- [TM-2](x)"),
			})
			return
		}
		gotPath, gotPerPage = r.URL.Path, r.URL.Query().Get("per_page")
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/issues/5/comments?per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, []map[string]any{
			linkCommentJSON(1, 7, heading+"\n紐づいたタスクはありません"),
			linkCommentJSON(2, 0, heading),
			linkCommentJSON(3, 42, "LGTM"),
		})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	id, err := c.FindLinkComment(t.Context(), 9, "o/r", 5)
	if err != nil {
		t.Fatal(err)
	}
	if id != 5 {
		t.Errorf("id = %d, want 5", id)
	}
	if gotPath != "/repos/o/r/issues/5/comments" || gotPerPage != "100" {
		t.Errorf("request = %s per_page=%s", gotPath, gotPerPage)
	}
}

// 見つかったら、残りのページは読まない。
func TestClient_FindLinkCommentStopsPaging(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *httptest.Server
	var page2 atomic.Bool
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			page2.Store(true)
			writeJSON(w, []map[string]any{})
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/issues/5/comments?per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, []map[string]any{linkCommentJSON(3, 42, github.LinkCommentHeading)})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	id, err := c.FindLinkComment(t.Context(), 9, "o/r", 5)
	if err != nil {
		t.Fatal(err)
	}
	if id != 3 {
		t.Errorf("id = %d, want 3", id)
	}
	if page2.Load() {
		t.Error("read the next page after finding the comment")
	}
}

// この App の見出しのコメントが無ければ ErrNotFound。PR(issue)が無い 404 も ErrNotFound。
func TestClient_FindLinkCommentNotFound(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"none", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, []map[string]any{linkCommentJSON(1, 7, github.LinkCommentHeading), linkCommentJSON(2, 42, "LGTM")})
		}},
		{"empty", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, []map[string]any{}) }},
		{"404", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "x", http.StatusNotFound) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := installationServer(t, tt.handler)
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })
			if _, err := c.FindLinkComment(t.Context(), 9, "o/r", 5); !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("err = %v, want ErrNotFound", err)
			}
		})
	}
}
