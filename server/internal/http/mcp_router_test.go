package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// mcp モードのルータは MCP と OAuth の口だけを持つ。発行者は MCP_URL、リソースは MCP_URL/mcp、認可の申請は
// SPA(PUBLIC_URL)の承認画面へ送る。/api・/webhooks・SPA・config.json は持たない。
func TestMCPRouter_Routes(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)

	if w := request(e.mcp, http.MethodGet, "/healthz", "", ""); w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Errorf("GET /healthz: got %d %q", w.Code, w.Body.String())
	}

	var as struct {
		Issuer string `json:"issuer"`
	}
	w := request(e.mcp, http.MethodGet, "/.well-known/oauth-authorization-server", "", "")
	if err := json.Unmarshal(w.Body.Bytes(), &as); err != nil || w.Code != http.StatusOK || as.Issuer != oauthMCPURL {
		t.Errorf("authorization server metadata: got %d %s", w.Code, w.Body.String())
	}
	var pr struct {
		Resource string `json:"resource"`
	}
	w = request(e.mcp, http.MethodGet, "/.well-known/oauth-protected-resource", "", "")
	if err := json.Unmarshal(w.Body.Bytes(), &pr); err != nil || w.Code != http.StatusOK || pr.Resource != oauthMCPURL+"/mcp" {
		t.Errorf("protected resource metadata: got %d %s", w.Code, w.Body.String())
	}

	w = request(e.mcp, http.MethodGet, authorizeQuery(e.registerClient(t), nil), "", "")
	loc, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || err != nil || loc.Scheme+"://"+loc.Host+loc.Path != oauthWebURL+"/oauth/consent" || loc.Query().Get("request") == "" {
		t.Errorf("authorize: got %d Location=%q", w.Code, w.Header().Get("Location"))
	}

	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/me"},
		{http.MethodPost, "/webhooks/github/x"},
		{http.MethodGet, "/"},
		{http.MethodGet, "/config.json"},
		{http.MethodGet, "/oauth/consent?request=x"},
		{http.MethodGet, "/assets/app-1.js"},
	} {
		w := request(e.mcp, c.method, c.path, "alice", "")
		if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
			t.Errorf("%s %s: got %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
}

// newBodyMCPRouter は /mcp で本文を読み切り、読めた量を read に送る mcp モードのルータを返す。after があれば、読み終えた
// 後、応答を書く前に呼ぶ。
func newBodyMCPRouter(t *testing.T, after func(r *http.Request)) (*gin.Engine, chan bodyRead) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	read := make(chan bodyRead, 1)
	return NewMCPRouter(MCPDeps{
		OAuth: NewOAuthEndpoints(nil, oauthMCPURL, oauthWebURL, time.Now),
		MCP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n, err := io.Copy(io.Discard, r.Body)
			read <- bodyRead{n: n, err: err}
			if after != nil {
				after(r)
			}
			w.WriteHeader(http.StatusOK)
		}),
	}), read
}

// mcp モードでも、本文を少しずつしか送らない要求は読み取りの期限で打ち切る。
func TestMCPRouter_SlowBodyCutByDeadline(t *testing.T) {
	shortenBodyReadTimeout(t)
	r, read := newBodyMCPRouter(t, nil)
	got := sendSlowly(t, r, read, http.MethodPost, "/mcp", 40, 50*time.Millisecond)
	var netErr net.Error
	if !errors.As(got.err, &netErr) || !netErr.Timeout() {
		t.Errorf("handler read %d bytes and got %v, want a timeout", got.n, got.err)
	}
}

// 本文を読み終えた後は、/mcp の応答(ストリームのこともある)が読み取りの期限より長く続いても、要求の ctx を取り消さない。
func TestMCPRouter_ContextKeptAfterBodyRead(t *testing.T) {
	shortenBodyReadTimeout(t)
	ctxErr := make(chan error, 1)
	r, read := newBodyMCPRouter(t, func(r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		ctxErr <- r.Context().Err()
	})
	srv := httptest.NewServer(r)
	defer srv.Close()

	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Post(srv.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0"}`))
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
