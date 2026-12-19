package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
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
