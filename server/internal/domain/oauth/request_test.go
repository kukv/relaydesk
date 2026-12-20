package oauth_test

import (
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
)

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
	// 末尾の / は 1 つだけ除く。エスケープを含むパスは正規化しない(%2F を / と見なさない)。
	for _, raw := range []string{"https://mcp-relaydesk.b8m.app/mcp//", "https://mcp-relaydesk.b8m.app/mcp%2F", "https://mcp-relaydesk.b8m.app/mcp%2f%2f"} {
		if got, err := oauth.CanonicalResource(raw); err != nil || got == want {
			t.Errorf("CanonicalResource(%q) = %q, %v; want not %q", raw, got, err, want)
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
	for _, raw := range []string{
		"https://mcp-relaydesk.b8m.app/mcp2", "https://evil.example/mcp", "https://mcp-relaydesk.b8m.app/mcp#x",
		"https://mcp-relaydesk.b8m.app/mcp//", "https://mcp-relaydesk.b8m.app/mcp%2F", "https://mcp-relaydesk.b8m.app/mcp%2f%2f",
	} {
		err := oauth.RequireResource(raw, configured)
		if !errors.Is(err, oauth.ErrInvalidTarget) || errors.Is(err, oauth.ErrInvalidGrant) {
			t.Errorf("RequireResource(%q) err = %v, want ErrInvalidTarget", raw, err)
		}
	}
}

func TestSingleResource(t *testing.T) {
	for _, tc := range []struct {
		values []string
		want   string
	}{{nil, ""}, {[]string{"https://a.example/mcp"}, "https://a.example/mcp"}} {
		if got, err := oauth.SingleResource(tc.values); err != nil || got != tc.want {
			t.Errorf("SingleResource(%q) = %q, %v", tc.values, got, err)
		}
	}
	// 受け付けるリソースは 1 つだけ。同じ値でも 2 つ以上は断る。
	for _, values := range [][]string{{"https://a.example/mcp", "https://b.example/mcp"}, {"https://a.example/mcp", "https://a.example/mcp"}} {
		if _, err := oauth.SingleResource(values); !errors.Is(err, oauth.ErrInvalidTarget) {
			t.Errorf("SingleResource(%q) err = %v, want ErrInvalidTarget", values, err)
		}
	}
}
