package oauth_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
)

func TestNewRedirectURI(t *testing.T) {
	for _, raw := range []string{
		"http://localhost:33418/callback",
		"http://127.0.0.1/cb",
		"http://[::1]:8080/cb",
		"http://localhost:1234/cb?x=1",
	} {
		if _, err := oauth.NewRedirectURI(raw); err != nil {
			t.Errorf("NewRedirectURI(%q) err = %v", raw, err)
		}
	}
	for _, raw := range []string{
		"https://localhost/cb",
		"http://example.com/cb",
		"http://localhost/cb#x",
		"http://localhost/cb#",
		"http://user@localhost/cb",
		"http://localhost@evil.com/cb",
		"http://localhost.evil.com/cb",
		"http://LOCALHOST/cb",
		"http://[::1%25lo]/cb",
		"http:localhost/cb",
		"localhost/cb",
		"",
		"http://localhost:" + strings.Repeat("1", 3000) + "/cb",
	} {
		if _, err := oauth.NewRedirectURI(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewRedirectURI(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestNewClientName(t *testing.T) {
	for _, raw := range []string{"Claude Code", strings.Repeat("あ", 100)} {
		n, err := oauth.NewClientName(raw)
		if err != nil {
			t.Errorf("NewClientName(len %d) err = %v", len(raw), err)
		}
		if n.Display() != raw {
			t.Errorf("Display() = %q, want %q", n.Display(), raw)
		}
	}
	// client_name は任意(RFC 7591)。無ければ名前のないアプリとして出す。
	for _, raw := range []string{"", "   "} {
		n, err := oauth.NewClientName(raw)
		if err != nil {
			t.Errorf("NewClientName(%q) err = %v", raw, err)
		}
		if n.String() != "" || n.Display() != "名前のないアプリ" {
			t.Errorf("NewClientName(%q): String() = %q, Display() = %q", raw, n.String(), n.Display())
		}
	}
	for _, raw := range []string{strings.Repeat("あ", 101)} {
		if _, err := oauth.NewClientName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewClientName(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestRegisterClient_NeedsRedirectURI(t *testing.T) {
	name, _ := oauth.NewClientName("Claude Code")
	if _, err := oauth.RegisterClient(name, nil); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

// 照合はポートを無視し、scheme・host・path・query が一致すること(RFC 8252 §7.3)。
func TestClient_ResolveRedirect(t *testing.T) {
	c := newClient(t, "http://localhost:1234/cb", "http://127.0.0.1/q?a=1")
	for _, raw := range []string{"http://localhost:5555/cb", "http://localhost/cb", "http://127.0.0.1:9/q?a=1"} {
		got, err := c.ResolveRedirect(raw)
		if err != nil || got.String() != raw {
			t.Errorf("ResolveRedirect(%q) = %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{
		"http://localhost:5555/other", "http://127.0.0.1:1234/cb", "http://[::1]:1234/cb", "http://127.0.0.1/q?a=2",
		"http://127.0.0.1/q", "http://localhost:5555/cb#x", "http://example.com:1234/cb", "",
	} {
		if _, err := c.ResolveRedirect(raw); !errors.Is(err, oauth.ErrInvalidRedirect) {
			t.Errorf("ResolveRedirect(%q) err = %v, want ErrInvalidRedirect", raw, err)
		}
	}
}

func newClient(t *testing.T, uris ...string) oauth.Client {
	t.Helper()
	name, err := oauth.NewClientName("Claude Code")
	if err != nil {
		t.Fatal(err)
	}
	parsed := make([]oauth.RedirectURI, len(uris))
	for i, raw := range uris {
		if parsed[i], err = oauth.NewRedirectURI(raw); err != nil {
			t.Fatal(err)
		}
	}
	c, err := oauth.RegisterClient(name, parsed)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// claude.ai の戻り先は完全一致だけを受ける。よく似た URL は登録の時点で断る。
func TestNewRedirectURI_Claude(t *testing.T) {
	if _, err := oauth.NewRedirectURI(oauth.ClaudeCallback); err != nil {
		t.Errorf("NewRedirectURI(%q) err = %v", oauth.ClaudeCallback, err)
	}
	for _, raw := range []string{
		"https://claude.ai/api/mcp/auth_callback/x",
		"https://claude.ai.evil.example/api/mcp/auth_callback",
		"http://claude.ai/api/mcp/auth_callback",
		"https://CLAUDE.ai/api/mcp/auth_callback?x=1",
		"https://claude.ai/api/mcp/auth_callback?x=1",
		"https://claude.ai:443/api/mcp/auth_callback",
		"https://claude.ai/api/mcp/auth_callback#x",
		"https://example.com/cb",
	} {
		if _, err := oauth.NewRedirectURI(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewRedirectURI(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestRedirectURI_Destination(t *testing.T) {
	for raw, want := range map[string]oauth.Destination{
		oauth.ClaudeCallback:       oauth.DestinationClaude,
		"http://127.0.0.1:5000/cb": oauth.DestinationLocal,
	} {
		r, err := oauth.NewRedirectURI(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Destination(); got != want {
			t.Errorf("Destination(%q) = %q, want %q", raw, got, want)
		}
	}
}

// claude.ai の戻り先はポートを無視せず完全一致で照合し、loopback の戻り先と取り違えない。
func TestClient_ResolveRedirect_Claude(t *testing.T) {
	claude := newClient(t, oauth.ClaudeCallback)
	if got, err := claude.ResolveRedirect(oauth.ClaudeCallback); err != nil || got.String() != oauth.ClaudeCallback {
		t.Errorf("ResolveRedirect(claude) = %q, %v", got, err)
	}
	if _, err := claude.ResolveRedirect("http://localhost:5555/cb"); !errors.Is(err, oauth.ErrInvalidRedirect) {
		t.Errorf("claude だけのクライアントに loopback: err = %v", err)
	}
	local := newClient(t, "http://localhost:1234/cb")
	if _, err := local.ResolveRedirect(oauth.ClaudeCallback); !errors.Is(err, oauth.ErrInvalidRedirect) {
		t.Errorf("loopback だけのクライアントに claude: err = %v", err)
	}
}

func TestCanonicalResource(t *testing.T) {
	const want = "https://mcp-relaydesk.b8m.app/mcp"
	for _, raw := range []string{
		"https://MCP-relaydesk.b8m.app/mcp",
		"https://mcp-relaydesk.b8m.app/mcp/",
		"https://mcp-relaydesk.b8m.app:443/mcp",
		"HTTPS://mcp-relaydesk.b8m.app/mcp",
		want,
	} {
		if got, err := oauth.CanonicalResource(raw); err != nil || got != want {
			t.Errorf("CanonicalResource(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if got, err := oauth.CanonicalResource("http://localhost:80/mcp"); err != nil || got != "http://localhost/mcp" {
		t.Errorf("http の既定のポート: %q, %v", got, err)
	}
	// 既定でないポートとパスの大文字小文字は残す。
	if got, err := oauth.CanonicalResource("https://mcp.example:8443/MCP"); err != nil || got != "https://mcp.example:8443/MCP" {
		t.Errorf("既定でないポート: %q, %v", got, err)
	}
	for _, raw := range []string{"https://mcp-relaydesk.b8m.app/mcp#x", "https://mcp-relaydesk.b8m.app/mcp#", "/mcp", "mcp", ""} {
		if _, err := oauth.CanonicalResource(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("CanonicalResource(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestRequireResource(t *testing.T) {
	const configured = "https://mcp-relaydesk.b8m.app/mcp"
	for _, raw := range []string{"", "https://MCP-relaydesk.b8m.app/mcp", "https://mcp-relaydesk.b8m.app/mcp/", "https://mcp-relaydesk.b8m.app:443/mcp"} {
		if err := oauth.RequireResource(raw, configured); err != nil {
			t.Errorf("RequireResource(%q) err = %v", raw, err)
		}
	}
	for _, raw := range []string{"https://mcp-relaydesk.b8m.app/mcp2", "https://evil.example/mcp", "https://mcp-relaydesk.b8m.app/mcp#x"} {
		err := oauth.RequireResource(raw, configured)
		if !errors.Is(err, oauth.ErrInvalidTarget) || errors.Is(err, oauth.ErrInvalidGrant) {
			t.Errorf("RequireResource(%q) err = %v, want ErrInvalidTarget", raw, err)
		}
	}
}
