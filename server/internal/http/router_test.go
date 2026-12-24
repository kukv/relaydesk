package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

type fakeVerifier struct{}

func (fakeVerifier) Verify(_ context.Context, raw string) (user.AuthSubject, error) {
	if raw != "good" {
		return user.AuthSubject{}, domain.ErrUnauthenticated
	}
	return user.NewAuthSubject("sub-1")
}

type fakeResolver struct{ err error }

func (f fakeResolver) Resolve(_ context.Context, sub user.AuthSubject) (user.User, error) {
	if f.err != nil {
		return user.User{}, f.err
	}
	return user.User{ID: user.NewID(), Subject: sub}, nil
}

var testSPA = fstest.MapFS{
	"index.html":      {Data: []byte("<html>spa</html>")},
	"assets/app-1.js": {Data: []byte("console.log(1)")},
}

func newTestRouter(t *testing.T, resolverErr error) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	return NewRouter(RouterDeps{
		API:          NewHandler(HandlerDeps{}),
		Auth:         Authenticate(fakeVerifier{}, fakeResolver{err: resolverErr}),
		SPA:          testSPA,
		PublicConfig: testPublicConfig,
	})
}

var testPublicConfig = PublicConfig{
	Issuer:                "https://issuer",
	ClientID:              "cid",
	RedirectURI:           "http://localhost/cb",
	PostLogoutRedirectURI: "http://localhost/welcome",
	Scope:                 config.AuthConfig{ExtraScopes: []string{"extra"}}.Scope(),
	MCPURL:                "https://mcp.example/mcp",
}

func do(r http.Handler, path, authorization string) *httptest.ResponseRecorder {
	return doMethod(r, http.MethodGet, path, authorization)
}

func doMethod(r http.Handler, method, path, authorization string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	r.ServeHTTP(w, req)
	return w
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return body.Code
}

func TestRouter_Healthz(t *testing.T) {
	w := do(newTestRouter(t, nil), "/healthz", "")
	if w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
}

func TestRouter_ConfigJSON(t *testing.T) {
	w := do(newTestRouter(t, nil), "/config.json", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q", got)
	}
	var got PublicConfig
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got != testPublicConfig {
		t.Fatalf("got %+v, want %+v", got, testPublicConfig)
	}
	// SPA が読むキーの名前(web/src/config.ts)。
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if raw["mcpUrl"] != "https://mcp.example/mcp" {
		t.Errorf("mcpUrl = %v", raw["mcpUrl"])
	}
}

// MCP_URL が無ければ mcpUrl を出さない(SPA は接続中のアプリへの入口を出さない)。
func TestRouter_ConfigJSON_MCPDisabled(t *testing.T) {
	cfg := testPublicConfig
	cfg.MCPURL = ""
	r := NewRouter(RouterDeps{API: NewHandler(HandlerDeps{}), Auth: Authenticate(fakeVerifier{}, fakeResolver{}), SPA: testSPA, PublicConfig: cfg})
	var raw map[string]any
	if err := json.Unmarshal(do(r, "/config.json", "").Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["mcpUrl"]; ok {
		t.Errorf("mcpUrl = %v, want absent", raw["mcpUrl"])
	}
}

func TestRouter_APIRequiresToken(t *testing.T) {
	r := newTestRouter(t, nil)
	for _, authorization := range []string{"", "Bearer", "Bearer ", "Bearer bad"} {
		w := do(r, "/api/me", authorization)
		if w.Code != http.StatusUnauthorized || errorCode(t, w) != "unauthorized" {
			t.Errorf("%q: got %d %s", authorization, w.Code, w.Body.String())
		}
	}
}

func TestRouter_RegisteredUser(t *testing.T) {
	w := do(newTestRouter(t, nil), "/api/me", "Bearer good")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var me struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if _, err := user.ParseID(me.ID); err != nil {
		t.Errorf("id %q: %v", me.ID, err)
	}
}

func TestRouter_UnregisteredUser(t *testing.T) {
	w := do(newTestRouter(t, domain.ErrNotFound), "/api/me", "Bearer good")
	if w.Code != http.StatusForbidden || errorCode(t, w) != "not_registered" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestRouter_ResolverFailure(t *testing.T) {
	w := do(newTestRouter(t, errors.New("db down")), "/api/me", "Bearer good")
	if w.Code != http.StatusInternalServerError || errorCode(t, w) != "internal" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestRouter_UnknownAPI(t *testing.T) {
	w := do(newTestRouter(t, nil), "/api/nope", "")
	if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestRouter_SPAFallback(t *testing.T) {
	w := do(newTestRouter(t, nil), "/some/page", "")
	if w.Code != http.StatusOK || w.Body.String() != "<html>spa</html>" {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
}

// 承認画面を iframe に埋め込まれてクリックさせられないよう、SPA の HTML は埋め込みを禁じる。
func TestRouter_SPAForbidsFraming(t *testing.T) {
	w := do(newTestRouter(t, nil), "/oauth/consent", "")
	if got := w.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q", got)
	}
	if got := w.Header().Get("Content-Security-Policy"); got != "frame-ancestors 'none'" {
		t.Fatalf("Content-Security-Policy = %q", got)
	}
}

func TestRouter_SPAAsset(t *testing.T) {
	w := do(newTestRouter(t, nil), "/assets/app-1.js", "")
	if w.Code != http.StatusOK || w.Body.String() != "console.log(1)" {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", got)
	}
}

// 無いアセットに index.html を返すと、古い HTML が読む JS が HTML として解釈されてしまう。
func TestRouter_SPAMissingAssetIs404(t *testing.T) {
	w := do(newTestRouter(t, nil), "/assets/app-0.js", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
}

func TestRouter_SPANonGetIs404(t *testing.T) {
	r := newTestRouter(t, nil)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		w := doMethod(r, method, "/some/page", "")
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s: got %d %s", method, w.Code, w.Body.String())
		}
	}
}

func TestRouter_SPAHead(t *testing.T) {
	w := doMethod(newTestRouter(t, nil), http.MethodHead, "/some/page", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d", w.Code)
	}
}

func TestRouter_WebhookDisabled(t *testing.T) {
	r := newTestRouter(t, nil)
	w := doMethod(r, http.MethodPost, "/webhooks/github/01938a3c-0000-7000-8000-00000000000a", "")
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", w.Code)
	}
}

func TestRouter_WebhookNoAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	called := false
	r := NewRouter(RouterDeps{
		API:           NewHandler(HandlerDeps{}),
		Auth:          Authenticate(fakeVerifier{}, fakeResolver{}),
		GitHubWebhook: func(c *gin.Context) { called = true; c.Status(http.StatusAccepted) },
		SPA:           testSPA,
		PublicConfig:  testPublicConfig,
	})
	w := doMethod(r, http.MethodPost, "/webhooks/github/01938a3c-0000-7000-8000-00000000000a", "")
	if w.Code != http.StatusAccepted || !called {
		t.Errorf("status = %d, called = %v; want 202 without Authorization", w.Code, called)
	}
}

// MCP と OAuth の口は mcp モードだけが持つ。server では MCP_URL の有無に関わらず SPA の HTML でない 404 にする。
// 承認・接続の REST は MCP_URL があるときだけで、利用者の無効化はいつも使える。
func TestRouter_NoMachineRoutesOnServer(t *testing.T) {
	machine := []struct{ method, path string }{
		{http.MethodGet, "/oauth/authorize?client_id=x"},
		{http.MethodPost, "/oauth/token"},
		{http.MethodPost, "/oauth/register"},
		{http.MethodPost, "/oauth/revoke"},
		// 知らない /oauth/* も SPA にしない。
		{http.MethodGet, "/oauth/unknown"},
		{http.MethodGet, "/.well-known/oauth-authorization-server"},
		{http.MethodGet, "/.well-known/oauth-protected-resource"},
		{http.MethodGet, "/.well-known/oauth-protected-resource/mcp"},
		{http.MethodGet, "/mcp"},
		{http.MethodPost, "/mcp"},
	}
	for _, enabled := range []bool{true, false} {
		e := newOAuthEnvWith(t, oauthMCPURL, enabled)
		for _, c := range machine {
			w := request(e.router, c.method, c.path, "", "")
			if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("MCP_URL=%v: %s %s: got %d %s", enabled, c.method, c.path, w.Code, w.Body.String())
			}
		}
		// 承認画面は SPA の経路。
		if w := request(e.router, http.MethodGet, "/oauth/consent?request=x", "", ""); w.Code != http.StatusOK || w.Body.String() != "<html>spa</html>" {
			t.Errorf("MCP_URL=%v: GET /oauth/consent: got %d %s", enabled, w.Code, w.Body.String())
		}
		// 利用者の無効化は MCP_URL に関係なく使える。
		if w := request(e.router, http.MethodGet, "/api/system/disabled-users", "admin", ""); w.Code != http.StatusOK {
			t.Errorf("MCP_URL=%v: GET /api/system/disabled-users: got %d %s", enabled, w.Code, w.Body.String())
		}
	}

	e := newOAuthEnvWith(t, oauthMCPURL, false)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/me/oauth-connections"},
		{http.MethodGet, "/api/oauth/requests/0193b9a0-0000-7000-8000-000000000000"},
		{http.MethodPost, "/api/oauth/requests/0193b9a0-0000-7000-8000-000000000000/approve"},
		{http.MethodPost, "/api/oauth/requests/0193b9a0-0000-7000-8000-000000000000/deny"},
		{http.MethodDelete, "/api/me/oauth-connections/0193b9a0-0000-7000-8000-000000000000"},
	} {
		if w := request(e.router, c.method, c.path, "alice", ""); w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("MCP_URL なし: %s %s: got %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
}

// bodyRead は本文を読む handler が読めた量と、読み終えたときのエラー。
type bodyRead struct {
	n   int64
	err error
}

// bodyReadingAPI はタスクの更新と添付のアップロードで本文を読み切り、読めた量を read に送る API。after があれば、
// 読み終えた後、応答を書く前に呼ぶ。本文の上限と期限は生成コードより前のミドルウェアで掛かるので、handler の中身を
// 差し替えて確かめる。
type bodyReadingAPI struct {
	api.ServerInterface
	read  chan bodyRead
	after func(c *gin.Context)
}

func (a bodyReadingAPI) UpdateTask(c *gin.Context, _ api.WorkspaceId, _ api.TaskId) { a.readBody(c) }

func (a bodyReadingAPI) UploadTaskAttachment(c *gin.Context, _ api.WorkspaceId, _ api.TaskId) {
	fileStarted(c)
	a.readBody(c)
}

func (a bodyReadingAPI) readBody(c *gin.Context) {
	n, err := io.Copy(io.Discard, c.Request.Body)
	a.read <- bodyRead{n: n, err: err}
	if err != nil {
		WriteError(c, fmt.Errorf("%w: %v", domain.ErrValidation, err))
		return
	}
	if a.after != nil {
		a.after(c)
	}
	c.Status(http.StatusOK)
}

// newBodyRouter は本文を読む API と SSE の handler を載せたルータを返す。
func newBodyRouter(t *testing.T, events gin.HandlerFunc) (*gin.Engine, chan bodyRead) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	read := make(chan bodyRead, 1)
	return NewRouter(RouterDeps{
		API:          bodyReadingAPI{read: read},
		Auth:         Authenticate(fakeVerifier{}, fakeResolver{}),
		Events:       events,
		SPA:          testSPA,
		PublicConfig: testPublicConfig,
	}), read
}

const (
	testWorkspace = "01938a3c-0000-7000-8000-000000000001"
	testTask      = "01938a3c-0000-7000-8000-000000000002"
	testTaskPath  = "/api/workspaces/" + testWorkspace + "/tasks/" + testTask
)

// shortenBodyReadTimeout は本文の読み取りの期限をテストの間だけ 100ms にする。
func shortenBodyReadTimeout(t *testing.T) {
	t.Helper()
	old := bodyReadTimeout
	bodyReadTimeout = 100 * time.Millisecond
	t.Cleanup(func() { bodyReadTimeout = old })
}

// filler は size バイトの本文を返す。
func filler(size int64) io.Reader { return bytes.NewReader(bytes.Repeat([]byte{'a'}, int(size))) }

func sendBody(r http.Handler, method, path string, body io.Reader) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Authorization", "Bearer good")
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func TestRouter_JSONBodyOverLimitRejected(t *testing.T) {
	r, read := newBodyRouter(t, nil)
	w := sendBody(r, http.MethodPatch, testTaskPath, filler(maxLargeBody+1))
	if w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "request body too large") {
		t.Errorf("body = %s, want the size error", w.Body.String())
	}
	if len(read) != 0 {
		t.Error("the body reached the handler")
	}
}

func TestRouter_JSONBodyAtLimitAccepted(t *testing.T) {
	r, read := newBodyRouter(t, nil)
	w := sendBody(r, http.MethodPatch, testTaskPath, filler(maxLargeBody))
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if got := <-read; got.n != maxLargeBody || got.err != nil {
		t.Errorf("handler read %d bytes (%v), want %d", got.n, got.err, maxLargeBody)
	}
}

// 添付のアップロードは、自分の上限だけが掛かり、JSON の上限で切られない。
func TestRouter_AttachmentUploadKeepsOwnLimit(t *testing.T) {
	const size = 3 << 20
	r, read := newBodyRouter(t, nil)
	w := sendBody(r, http.MethodPost, testTaskPath+"/attachments", filler(size))
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if got := <-read; got.n != size || got.err != nil {
		t.Errorf("handler read %d bytes (%v), want %d", got.n, got.err, size)
	}
}

// 本文の無い SSE には読み取りの期限を掛けない(掛けると、期限で接続の背景の読み取りが失敗して ctx が取り消される)。
func TestRouter_EventsNotCutByBodyDeadline(t *testing.T) {
	shortenBodyReadTimeout(t)
	r, _ := newBodyRouter(t, func(c *gin.Context) {
		select {
		case <-time.After(300 * time.Millisecond):
			c.String(http.StatusOK, "waited")
		case <-c.Request.Context().Done():
			c.String(http.StatusOK, "canceled")
		}
	})
	srv := httptest.NewServer(r)
	defer srv.Close()

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/workspaces/"+testWorkspace+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer good")
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	got, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK || string(got) != "waited" {
		t.Errorf("got %d %q, want 200 \"waited\"", res.StatusCode, got)
	}
}

// sendSlowly は本物の接続で、本文を 1 バイトずつ interval の間隔で n バイト送り、handler が読み終えた結果を返す。
func sendSlowly(t *testing.T, r http.Handler, read <-chan bodyRead, method, path string, n int, interval time.Duration) bodyRead {
	t.Helper()
	srv := httptest.NewServer(r)
	defer srv.Close()

	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	go func() {
		for range n {
			if _, err := pw.Write([]byte{'a'}); err != nil {
				return
			}
			time.Sleep(interval)
		}
		_ = pw.Close()
	}()
	req, err := http.NewRequest(method, srv.URL+path, pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer good")
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// 期限で打ち切られた接続は応答の前に切れることがあるので、結果は handler の側で見る。
		if res, err := client.Do(req); err == nil {
			_ = res.Body.Close()
		}
	}()
	defer func() { <-done }()

	select {
	case got := <-read:
		return got
	case <-time.After(4 * time.Second):
		t.Fatal("handler did not finish reading")
		return bodyRead{}
	}
}

// watchedBody は読めた量と、最後の読み取りのエラーを覚えておく本文。
type watchedBody struct {
	io.ReadCloser
	got bodyRead
}

func (b *watchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.got.n, b.got.err = b.got.n+int64(n), err
	return n, err
}

// 本文を少しずつしか送らない要求は、読み取りの期限で打ち切る。
func TestRouter_SlowBodyCutByDeadline(t *testing.T) {
	shortenBodyReadTimeout(t)
	r, handled := newBodyRouter(t, nil)
	// 本文はミドルウェアが読み、handler には届かないので、接続の本文を包んで読み取りの結果を見る。
	read := make(chan bodyRead, 1)
	watched := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body := &watchedBody{ReadCloser: req.Body}
		req.Body = body
		r.ServeHTTP(w, req)
		read <- body.got
	})
	got := sendSlowly(t, watched, read, http.MethodPatch, testTaskPath, 40, 50*time.Millisecond)
	var netErr net.Error
	if !errors.As(got.err, &netErr) || !netErr.Timeout() {
		t.Errorf("read %d bytes and got %v, want a timeout", got.n, got.err)
	}
	if len(handled) != 0 {
		t.Error("the body reached the handler")
	}
}

// 添付のアップロードには、JSON の期限でなく添付の期限が掛かる。
func TestRouter_AttachmentUploadKeepsOwnDeadline(t *testing.T) {
	shortenBodyReadTimeout(t)
	r, read := newBodyRouter(t, nil)
	got := sendSlowly(t, r, read, http.MethodPost, testTaskPath+"/attachments", 6, 50*time.Millisecond)
	if got.n != 6 || got.err != nil {
		t.Errorf("handler read %d bytes (%v), want 6 bytes without an error", got.n, got.err)
	}
}

// 本文を読み終えた後は、handler が読み取りの期限より長く動いても、要求の ctx を取り消さない(本文を読み終えると
// net/http が接続の背景の読み取りを始めるときに期限を外す)。
func TestRouter_ContextKeptAfterBodyRead(t *testing.T) {
	shortenBodyReadTimeout(t)
	gin.SetMode(gin.TestMode)
	read := make(chan bodyRead, 1)
	ctxErr := make(chan error, 1)
	r := NewRouter(RouterDeps{
		API: bodyReadingAPI{read: read, after: func(c *gin.Context) {
			time.Sleep(300 * time.Millisecond)
			ctxErr <- c.Request.Context().Err()
		}},
		Auth:         Authenticate(fakeVerifier{}, fakeResolver{}),
		SPA:          testSPA,
		PublicConfig: testPublicConfig,
	})
	srv := httptest.NewServer(r)
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPatch, srv.URL+testTaskPath, strings.NewReader(`{"title":"a"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer good")
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if got := <-read; got.err != nil {
		t.Fatalf("handler read %d bytes and got %v, want no error", got.n, got.err)
	}
	if err := <-ctxErr; err != nil {
		t.Errorf("request ctx err = %v after the deadline, want nil", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", res.StatusCode)
	}
}
