package githubapi_test

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lestrrat-go/jwx/v4/jwa"
	"github.com/lestrrat-go/jwx/v4/jwt"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/githubapi"
)

func newApps(srv *httptest.Server, now func() time.Time) *githubapi.Apps {
	return githubapi.NewApps(githubapi.Endpoints{APIURL: srv.URL, WebURL: srv.URL}, srv.Client(), now)
}

func testApp(appID int64) github.App {
	return github.App{Registration: github.AppRegistrationID(uuid.MustParse("01900000-0000-7000-8000-000000000001")), AppID: appID}
}

// conversionBody は Manifest の変換の応答の本文。pem は秘密鍵の PEM。
func conversionBody(pemStr string) map[string]any {
	return map[string]any{
		"id": 123, "slug": "your-app", "node_id": "n1", "name": "Your App",
		"client_id": "Iv1.abc", "client_secret": "csecret", "webhook_secret": "whsecret", "pem": pemStr,
		"html_url": "https://github.com/apps/your-app",
		"owner":    map[string]any{"id": 77, "login": "your-org", "type": "Organization"},
	}
}

func TestConvertManifest(t *testing.T) {
	_, pemStr := newKey(t)
	var gotPath, gotMethod string
	var gotAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod, gotAuth = r.URL.Path, r.Method, r.Header.Values("Authorization")
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, conversionBody(pemStr))
	}))
	defer srv.Close()
	apps := newApps(srv, time.Now)

	app, secrets, err := apps.ConvertManifest(t.Context(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/app-manifests/c1/conversions" || len(gotAuth) != 0 {
		t.Errorf("request = %s %s, Authorization = %v", gotMethod, gotPath, gotAuth)
	}
	want := github.App{
		AppID: 123, Slug: "your-app", Name: "Your App", HTMLURL: "https://github.com/apps/your-app", ClientID: "Iv1.abc",
		Owner: github.Account{ID: 77, Login: "your-org", Type: github.AccountOrganization},
	}
	if app != want {
		t.Errorf("app = %+v\nwant %+v", app, want)
	}
	if secrets != (githubapi.ConvertedSecrets{ClientSecret: "csecret", PrivateKey: pemStr, WebhookSecret: "whsecret"}) {
		t.Errorf("secrets = %+v", secrets)
	}
}

// 変換の結果が欠けている・読めない(App の ID・スラッグ・持ち主の ID・鍵)なら、保存せずに
// ErrValidation。エラーの文に秘密を出さない。
func TestConvertManifest_InvalidResult(t *testing.T) {
	_, pemStr := newKey(t)
	for name, edit := range map[string]func(map[string]any){
		"no app id": func(b map[string]any) { b["id"] = 0 },
		"no slug":   func(b map[string]any) { b["slug"] = "" },
		"no owner id": func(b map[string]any) {
			b["owner"] = map[string]any{"id": 0, "login": "your-org", "type": "Organization"}
		},
		"no pem": func(b map[string]any) { b["pem"] = "" },
		"unreadable pem": func(b map[string]any) {
			b["pem"] = "-----BEGIN RSA PRIVATE KEY-----\nc2VjcmV0\n-----END RSA PRIVATE KEY-----\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := conversionBody(pemStr)
				edit(body)
				w.WriteHeader(http.StatusCreated)
				writeJSON(w, body)
			}))
			defer srv.Close()
			_, _, err := newApps(srv, time.Now).ConvertManifest(t.Context(), "c1")
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
			for _, secret := range []string{"csecret", "whsecret", "c2VjcmV0", "PRIVATE KEY"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks a secret: %v", err)
				}
			}
		})
	}
}

// Webhook を使わない App では GitHub が webhook_secret を返さないことがある。変換は通し、要るかは呼び出し側が決める。
func TestConvertManifest_NoWebhookSecret(t *testing.T) {
	_, pemStr := newKey(t)
	for name, edit := range map[string]func(map[string]any){
		"empty":   func(b map[string]any) { b["webhook_secret"] = "" },
		"null":    func(b map[string]any) { b["webhook_secret"] = nil },
		"missing": func(b map[string]any) { delete(b, "webhook_secret") },
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				body := conversionBody(pemStr)
				edit(body)
				w.WriteHeader(http.StatusCreated)
				writeJSON(w, body)
			}))
			defer srv.Close()
			app, secrets, err := newApps(srv, time.Now).ConvertManifest(t.Context(), "c1")
			if err != nil || app.AppID != 123 || secrets.PrivateKey != pemStr || secrets.WebhookSecret != "" {
				t.Errorf("app = %+v, webhook secret is empty = %v, err = %v", app, secrets.WebhookSecret == "", err)
			}
		})
	}
}

// GitHub が code を受けない(404・422)のは利用者の入力の誤りなので ErrValidation。エラー文に code を出さない。
func TestConvertManifest_Rejected(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusUnprocessableEntity} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			defer srv.Close()
			_, _, err := newApps(srv, time.Now).ConvertManifest(t.Context(), "secret-code")
			if !errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
			if strings.Contains(err.Error(), "secret-code") {
				t.Errorf("error leaks the code: %v", err)
			}
		})
	}
}

// GitHub の 5xx は ErrValidation にしない(一時的な失敗)。
func TestConvertManifest_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	_, _, err := newApps(srv, time.Now).ConvertManifest(t.Context(), "secret-code")
	if err == nil || errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want a non-validation error", err)
	}
	if strings.Contains(err.Error(), "secret-code") {
		t.Errorf("error leaks the code: %v", err)
	}
}

func TestForApp_CachesPerRegistration(t *testing.T) {
	_, pemStr := newKey(t)
	var mu sync.Mutex
	tokenCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/installations/9/access_tokens":
			mu.Lock()
			tokenCalls++
			mu.Unlock()
			writeJSON(w, map[string]any{"token": "itok", "expires_at": t0.Add(time.Hour).Format(time.RFC3339)})
		case "/repos/o/r/pulls/3":
			writeJSON(w, map[string]any{"number": 3, "state": "open", "updated_at": t0.Format(time.RFC3339), "head": map[string]any{"ref": "b", "sha": "s"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	apps := newApps(srv, func() time.Time { return t0 })
	pull := func(app github.App) {
		t.Helper()
		c, err := apps.ForApp(app, pemStr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.PullRequestByName(t.Context(), 9, "o/r", 3); err != nil {
			t.Fatal(err)
		}
	}

	pull(testApp(42))
	pull(testApp(42))
	if tokenCalls != 1 {
		t.Fatalf("access_tokens の呼び出し = %d, want 1(同じ登録はトークンを使い回す)", tokenCalls)
	}
	pull(testApp(43))
	if tokenCalls != 2 {
		t.Fatalf("access_tokens の呼び出し = %d, want 2(AppID が変われば作り直す)", tokenCalls)
	}
	apps.Forget(testApp(43).Registration)
	pull(testApp(43))
	if tokenCalls != 3 {
		t.Fatalf("access_tokens の呼び出し = %d, want 3(Forget の後は作り直す)", tokenCalls)
	}
}

func TestForApp_RejectsBadKey(t *testing.T) {
	apps := githubapi.NewApps(githubapi.Endpoints{}, http.DefaultClient, time.Now)
	if _, err := apps.ForApp(testApp(1), "nope"); err == nil {
		t.Fatal("エラーになるはずが nil")
	}
}

func TestAppInstallations_Paged(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/installations" {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Errorf("Authorization = %q, want the app JWT", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, []map[string]any{{"id": 2, "account": map[string]any{"id": 202, "login": "bob", "type": "User"}}})
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/app/installations?per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, []map[string]any{
			{"id": 1, "account": map[string]any{"id": 101, "login": "your-org", "type": "Organization"}},
			{"id": 3, "account": map[string]any{"id": 303, "login": "corp", "type": "Enterprise"}},
		})
	}))
	defer srv.Close()
	c, err := newApps(srv, func() time.Time { return t0 }).ForApp(testApp(42), pemStr)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.AppInstallations(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []github.Installation{
		{ID: 1, Account: "your-org", AccountType: github.AccountOrganization, AccountID: 101},
		{ID: 2, Account: "bob", AccountType: github.AccountUser, AccountID: 202},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestPullRequestByName(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/your-org/your-repo/pulls/5" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{
			"number": 5, "state": "open", "updated_at": "2026-12-12T09:30:00Z",
			"head": map[string]any{"ref": "feature/x", "sha": "deadbeef"},
			"base": map[string]any{"repo": map[string]any{"id": 11, "full_name": "your-org/your-repo"}},
		})
	})
	defer srv.Close()
	c, err := newApps(srv, func() time.Time { return t0 }).ForApp(testApp(42), pemStr)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.PullRequestByName(t.Context(), 9, "your-org/your-repo", 5)
	if err != nil {
		t.Fatal(err)
	}
	if got.Repository != 11 || got.RepositoryName != "your-org/your-repo" || got.Number != 5 || got.HeadSHA != "deadbeef" {
		t.Errorf("got %+v", got)
	}
	if _, err := c.PullRequestByName(t.Context(), 9, "your-org/your-repo", 6); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestInstallationRepositories_PushedAt(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"repositories": []map[string]any{
			{"id": 1, "full_name": "o/a", "pushed_at": "2026-12-12T09:00:00Z"},
			{"id": 2, "full_name": "o/b", "pushed_at": nil},
		}})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })
	got, err := c.InstallationRepositories(t.Context(), 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].PushedAt.Equal(time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)) || !got[1].PushedAt.IsZero() {
		t.Errorf("got %+v", got)
	}
}

// インストールとそのリポジトリの一覧の失敗も、エージェントの道具(登録したリポジトリのつなぎ直し)が呼び直すかを決められる
// よう分類する: 5xx・呼び出しの上限は一時的な失敗(上限はポーリングが見分ける ErrRateLimited のまま)、404 は ErrNotFound。
func TestInstallationReads_ClassifyFailures(t *testing.T) {
	reads := map[string]struct {
		path string
		call func(c *githubapi.Client) error
	}{
		"インストールの一覧": {"/app/installations", func(c *githubapi.Client) error {
			_, err := c.AppInstallations(t.Context())
			return err
		}},
		"リポジトリの一覧": {"/installation/repositories", func(c *githubapi.Client) error {
			_, err := c.InstallationRepositories(t.Context(), 9)
			return err
		}},
		"インストールのトークン": {"/app/installations/9/access_tokens", func(c *githubapi.Client) error {
			_, err := c.InstallationRepositories(t.Context(), 9)
			return err
		}},
	}
	failures := map[int][]error{
		http.StatusBadGateway:      {appgithub.ErrTransient},
		http.StatusTooManyRequests: {appgithub.ErrTransient, github.ErrRateLimited},
		http.StatusNotFound:        {domain.ErrNotFound},
	}
	for name, read := range reads {
		for status, want := range failures {
			t.Run(fmt.Sprintf("%s の %d", name, status), func(t *testing.T) {
				_, pemStr := newKey(t)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == read.path {
						w.WriteHeader(status)
						return
					}
					writeJSON(w, map[string]any{"token": "tok", "expires_at": t0.Add(time.Hour)})
				}))
				defer srv.Close()
				err := read.call(newClient(t, srv, pemStr, func() time.Time { return t0 }))
				for _, w := range want {
					if !errors.Is(err, w) {
						t.Errorf("err = %v, want %v", err, w)
					}
				}
				if status == http.StatusNotFound && errors.Is(err, appgithub.ErrTransient) {
					t.Errorf("err = %v, want not transient", err)
				}
			})
		}
	}
}

// appBody は GET /app の応答の本文。
func appBody(id int64) map[string]any {
	return map[string]any{
		"id": id, "slug": "your-app", "name": "Your App", "html_url": "https://github.com/apps/your-app", "client_id": "Iv1.abc",
		"owner":       map[string]any{"id": 77, "login": "your-org", "type": "Organization"},
		"permissions": map[string]any{"contents": "write", "metadata": "read"},
		"events":      []string{"pull_request"},
	}
}

// 既存の App は、その鍵の JWT(iss が App の ID)で GET /app を読み、App の情報と与えられた権限・イベントを返す。
func TestInspect(t *testing.T) {
	key, pemStr := newKey(t)
	var gotMethod, gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		writeJSON(w, appBody(123))
	}))
	defer srv.Close()
	apps := newApps(srv, func() time.Time { return t0 })

	app, grants, err := apps.Inspect(t.Context(), 123, pemStr)
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodGet || gotPath != "/app" {
		t.Errorf("request = %s %s", gotMethod, gotPath)
	}
	assertAppJWT(t, gotAuth, key, "123")
	want := github.App{
		AppID: 123, Slug: "your-app", Name: "Your App", HTMLURL: "https://github.com/apps/your-app", ClientID: "Iv1.abc",
		Owner: github.Account{ID: 77, Login: "your-org", Type: github.AccountOrganization},
	}
	if app != want {
		t.Errorf("app = %+v\nwant %+v", app, want)
	}
	if !maps.Equal(grants.Permissions, map[string]string{"contents": "write", "metadata": "read"}) || !slices.Equal(grants.Events, []string{"pull_request"}) {
		t.Errorf("grants = %+v", grants)
	}
}

// クライアントは自分の App を、App の JWT で GET /app から読む。持ち主は使わないので返さず、種類が
// 未知でも(Bot の照合まで)失敗させない。
func TestClient_App(t *testing.T) {
	key, pemStr := newKey(t)
	var gotMethod, gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		body := appBody(123)
		body["owner"] = map[string]any{"id": 77, "login": "corp", "type": "Enterprise"}
		writeJSON(w, body)
	}))
	defer srv.Close()
	c, err := newApps(srv, func() time.Time { return t0 }).ForApp(testApp(123), pemStr)
	if err != nil {
		t.Fatal(err)
	}
	app, err := c.App(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodGet || gotPath != "/app" {
		t.Errorf("request = %s %s", gotMethod, gotPath)
	}
	assertAppJWT(t, gotAuth, key, "123")
	want := github.App{
		AppID: 123, Slug: "your-app", Name: "Your App", HTMLURL: "https://github.com/apps/your-app", ClientID: "Iv1.abc",
	}
	if app != want {
		t.Errorf("app = %+v\nwant %+v", app, want)
	}
}

// 読んだ値をそのまま保存すると使えない登録になるもの(別の App の ID、欠けたスラッグ・名前、画面のリンクにできない URL)は、
// 既存の App の登録(Inspect)でも、登録した App の読み直し(Client.App)でも断る。
func TestReadApp_InvalidResult(t *testing.T) {
	for name, edit := range map[string]func(map[string]any){
		"別の App の ID":       func(b map[string]any) { b["id"] = 999 },
		"スラッグが無い":           func(b map[string]any) { b["slug"] = "" },
		"名前が無い":             func(b map[string]any) { b["name"] = "" },
		"URL が無い":           func(b map[string]any) { delete(b, "html_url") },
		"URL が http(s) でない": func(b map[string]any) { b["html_url"] = "javascript:alert(1)" },
	} {
		t.Run(name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				body := appBody(123)
				edit(body)
				writeJSON(w, body)
			}))
			defer srv.Close()
			apps := newApps(srv, time.Now)
			if _, _, err := apps.Inspect(t.Context(), 123, pemStr); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("Inspect err = %v, want ErrValidation", err)
			}
			c, err := apps.ForApp(testApp(123), pemStr)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.App(t.Context()); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("App err = %v, want ErrValidation", err)
			}
		})
	}
}

// App の読み直しの失敗は、エージェントの道具が呼び直すかを決められるよう、ほかの API と同じく分類する。秘密は出さない。
func TestClient_App_Failures(t *testing.T) {
	for status, want := range map[int]error{
		http.StatusNotFound: domain.ErrNotFound, http.StatusUnauthorized: github.ErrRejected, http.StatusBadGateway: appgithub.ErrTransient,
	} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			_, pemStr := newKey(t)
			var gotAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				w.WriteHeader(status)
			}))
			defer srv.Close()
			c, err := newApps(srv, time.Now).ForApp(testApp(123), pemStr)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.App(t.Context())
			if !errors.Is(err, want) {
				t.Fatalf("err = %v, want %v", err, want)
			}
			assertNoSecret(t, err, pemStr, strings.TrimPrefix(gotAuth, "Bearer "))
		})
	}
}

// 応答の App の ID が入力と違うなら、その ID と鍵は組になっていない。
func TestInspect_IDMismatch(t *testing.T) {
	_, pemStr := newKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, appBody(999))
	}))
	defer srv.Close()
	_, _, err := newApps(srv, time.Now).Inspect(t.Context(), 123, pemStr)
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
}

// 持ち主の種類が未知なら、記録できないので ParseAccountType のエラー。
func TestInspect_UnknownOwnerType(t *testing.T) {
	_, pemStr := newKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body := appBody(123)
		body["owner"] = map[string]any{"id": 77, "login": "corp", "type": "Enterprise"}
		writeJSON(w, body)
	}))
	defer srv.Close()
	_, _, err := newApps(srv, time.Now).Inspect(t.Context(), 123, pemStr)
	if _, want := github.ParseAccountType("Enterprise"); err == nil || err.Error() != want.Error() {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

// GitHub が JWT を受けない(401)・App が無い(404)のは、App の ID と鍵の組の誤りなので ErrValidation。エラーの文に
// 鍵も JWT も出さない。
func TestInspect_Unauthorized(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusNotFound} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			_, pemStr := newKey(t)
			var gotAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				w.WriteHeader(status)
			}))
			defer srv.Close()
			_, _, err := newApps(srv, time.Now).Inspect(t.Context(), 123, pemStr)
			if !errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
			assertNoSecret(t, err, pemStr, strings.TrimPrefix(gotAuth, "Bearer "))
		})
	}
}

// GitHub の 5xx は ErrValidation にしない(一時的な失敗)。エラーの文に鍵も JWT も出さない。
func TestInspect_ServerError(t *testing.T) {
	_, pemStr := newKey(t)
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	_, _, err := newApps(srv, time.Now).Inspect(t.Context(), 123, pemStr)
	if err == nil || errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want a non-validation error", err)
	}
	assertNoSecret(t, err, pemStr, strings.TrimPrefix(gotAuth, "Bearer "))
}

// 鍵を読めなければ GitHub を呼ばずに ErrValidation。
func TestInspect_UnreadableKey(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		writeJSON(w, appBody(123))
	}))
	defer srv.Close()
	apps := newApps(srv, time.Now)
	if _, _, err := apps.Inspect(t.Context(), 123, "not a pem"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("Inspect err = %v, want ErrValidation", err)
	}
	if err := apps.SetWebhook(t.Context(), 123, "not a pem", "https://rd.example/webhooks/github/r1", "s1"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("SetWebhook err = %v, want ErrValidation", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 0 {
		t.Errorf("requests = %d, want 0", requests)
	}
}

// Webhook の設定は、その鍵の JWT で PATCH /app/hook/config に URL と秘密を送る。
func TestSetWebhook(t *testing.T) {
	key, pemStr := newKey(t)
	const secret = "webhook-secret-s1"
	var gotMethod, gotPath, gotAuth, gotType string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth, gotType = r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		gotBody = nil
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body: %v", err)
		}
		writeJSON(w, gotBody)
	}))
	defer srv.Close()
	apps := newApps(srv, func() time.Time { return t0 })

	if err := apps.SetWebhook(t.Context(), 123, pemStr, "https://rd.example/webhooks/github/r1", secret); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPatch || gotPath != "/app/hook/config" || gotType != "application/json" {
		t.Errorf("request = %s %s (Content-Type %q)", gotMethod, gotPath, gotType)
	}
	assertAppJWT(t, gotAuth, key, "123")
	want := map[string]string{"url": "https://rd.example/webhooks/github/r1", "secret": secret, "content_type": "json", "insecure_ssl": "0"}
	if !maps.Equal(gotBody, want) {
		t.Errorf("body = %v\nwant %v", gotBody, want)
	}
}

// 401・404 は App の ID と鍵の組の誤りなので ErrValidation、5xx はそうしない。どちらもエラーの文に秘密を出さない。
func TestSetWebhook_Failures(t *testing.T) {
	const secret = "webhook-secret-s1"
	for status, validation := range map[int]bool{
		http.StatusUnauthorized: true, http.StatusNotFound: true, http.StatusInternalServerError: false,
	} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			_, pemStr := newKey(t)
			var gotAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				w.WriteHeader(status)
			}))
			defer srv.Close()
			err := newApps(srv, time.Now).SetWebhook(t.Context(), 123, pemStr, "https://rd.example/webhooks/github/r1", secret)
			if err == nil || errors.Is(err, domain.ErrValidation) != validation || errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("err = %v, want ErrValidation = %v", err, validation)
			}
			assertNoSecret(t, err, pemStr, strings.TrimPrefix(gotAuth, "Bearer "), secret)
		})
	}
}

// 401・404 以外の失敗も、responseError の分類(呼び出しの上限は ErrRateLimited、それ以外の 4xx は ErrRejected)を残す。
func TestSetWebhook_KeepsClassification(t *testing.T) {
	const secret = "webhook-secret-s1"
	for status, want := range map[int]error{
		http.StatusUnprocessableEntity: github.ErrRejected,
		http.StatusTooManyRequests:     github.ErrRateLimited,
	} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			_, pemStr := newKey(t)
			var gotAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				w.WriteHeader(status)
				writeJSON(w, map[string]any{"message": "body-text-from-github"})
			}))
			defer srv.Close()
			err := newApps(srv, time.Now).SetWebhook(t.Context(), 123, pemStr, "https://rd.example/webhooks/github/r1", secret)
			if !errors.Is(err, want) || errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want %v and not ErrValidation", err, want)
			}
			assertNoSecret(t, err, pemStr, strings.TrimPrefix(gotAuth, "Bearer "), secret, "body-text-from-github")
		})
	}
}

// 同じ登録でも鍵が変われば(鍵の入れ替え)クライアントを作り直す。鍵も App の ID も同じなら使い回す。
func TestForApp_RebuildsOnKeyChange(t *testing.T) {
	_, pem1 := newKey(t)
	_, pem2 := newKey(t)
	apps := githubapi.NewApps(githubapi.Endpoints{}, http.DefaultClient, time.Now)
	c1, err := apps.ForApp(testApp(1), pem1)
	if err != nil {
		t.Fatal(err)
	}
	c1b, err := apps.ForApp(testApp(1), pem1)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := apps.ForApp(testApp(1), pem2)
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c1b {
		t.Error("同じ鍵なのにクライアントを作り直した")
	}
	if c1 == c2 {
		t.Error("鍵が変わったのに前のクライアントを返した")
	}
}

// assertAppJWT は Authorization が App の JWT(key で署名し、iss が wantIss)であることを確かめる。
func assertAppJWT(t *testing.T, auth string, key *rsa.PrivateKey, wantIss string) {
	t.Helper()
	raw, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok {
		t.Fatalf("Authorization = %q, want the app JWT", auth)
	}
	tok, err := jwt.Parse([]byte(raw), jwt.WithKey(jwa.RS256(), &key.PublicKey), jwt.WithValidate(true), jwt.WithClock(jwt.ClockFunc(func() time.Time { return t0 })))
	if err != nil {
		t.Fatalf("JWT を検証できない: %v", err)
	}
	if iss, _ := tok.Issuer(); iss != wantIss {
		t.Errorf("iss = %q, want %s", iss, wantIss)
	}
}

// assertNoSecret は err の文に PEM(本文の 1 行も)・JWT・その他の秘密が入っていないことを確かめる。
func assertNoSecret(t *testing.T, err error, pemStr, jwtStr string, others ...string) {
	t.Helper()
	msg := err.Error()
	lines := strings.Split(strings.TrimSpace(pemStr), "\n")
	secrets := append([]string{"PRIVATE KEY", "Bearer", lines[1]}, others...)
	if jwtStr != "" {
		secrets = append(secrets, jwtStr)
	}
	for _, s := range secrets {
		if strings.Contains(msg, s) {
			t.Errorf("error leaks a secret %q: %v", s, msg)
		}
	}
}
