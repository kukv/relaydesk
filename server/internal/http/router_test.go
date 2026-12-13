package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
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
	MCPEnabled:            true,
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
	if raw["mcpEnabled"] != true {
		t.Errorf("mcpEnabled = %v, want true", raw["mcpEnabled"])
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
