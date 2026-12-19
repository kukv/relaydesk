package oauth_test

import (
	"crypto/rand"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// RFC 7636 Appendix B の例。
const (
	rfcVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	rfcChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	resource     = "https://relaydesk.example/mcp"
)

var t0 = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

func params(c oauth.Client) oauth.AuthorizeParams {
	return oauth.AuthorizeParams{
		ClientID: c.ID.String(), RedirectURI: "http://localhost:5555/cb", ResponseType: "code",
		CodeChallenge: rfcChallenge, CodeChallengeMethod: "S256", State: "st-1", Resources: []string{resource},
	}
}

func TestStartRequest(t *testing.T) {
	c := newClient(t, "http://localhost:1234/cb")
	if _, err := oauth.StartRequest(c, params(c), resource, t0); err != nil {
		t.Fatalf("valid: %v", err)
	}
	noResource := params(c)
	noResource.Resources = nil
	if _, err := oauth.StartRequest(c, noResource, resource, t0); err != nil {
		t.Errorf("resource は省略できる: %v", err)
	}

	badRedirect := params(c)
	badRedirect.RedirectURI = "http://localhost:5555/other"
	if _, err := oauth.StartRequest(c, badRedirect, resource, t0); !errors.Is(err, oauth.ErrInvalidRedirect) {
		t.Errorf("redirect mismatch: err = %v, want ErrInvalidRedirect", err)
	}

	cases := []struct {
		name   string
		modify func(*oauth.AuthorizeParams)
		code   string
	}{
		{"plain", func(p *oauth.AuthorizeParams) { p.CodeChallengeMethod = "plain" }, "invalid_request"},
		{"method 省略", func(p *oauth.AuthorizeParams) { p.CodeChallengeMethod = "" }, "invalid_request"},
		{"challenge 不正", func(p *oauth.AuthorizeParams) { p.CodeChallenge = "short" }, "invalid_request"},
		{"state 無し", func(p *oauth.AuthorizeParams) { p.State = "" }, "invalid_request"},
		{"response_type", func(p *oauth.AuthorizeParams) { p.ResponseType = "token" }, "unsupported_response_type"},
		{"resource が 2 つ", func(p *oauth.AuthorizeParams) { p.Resources = []string{resource, resource} }, "invalid_target"},
		{"resource 違い", func(p *oauth.AuthorizeParams) { p.Resources = []string{"https://evil.example/mcp"} }, "invalid_target"},
	}
	for _, tc := range cases {
		p := params(c)
		tc.modify(&p)
		_, err := oauth.StartRequest(c, p, resource, t0)
		var ae oauth.AuthorizeError
		if !errors.As(err, &ae) {
			t.Errorf("%s: err = %v, want AuthorizeError", tc.name, err)
			continue
		}
		if ae.Code != tc.code || ae.RedirectURI != p.RedirectURI || ae.State != p.State {
			t.Errorf("%s: got %+v", tc.name, ae)
		}
		loc, _ := url.Parse(ae.Location())
		if loc.Query().Get("error") != tc.code || loc.Host != "localhost:5555" {
			t.Errorf("%s: Location = %s", tc.name, ae.Location())
		}
	}
}

func startRequest(t *testing.T, c oauth.Client) oauth.Request {
	t.Helper()
	r, err := oauth.StartRequest(c, params(c), resource, t0)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRequest_Expiry(t *testing.T) {
	c := newClient(t, "http://localhost:1234/cb")
	r := startRequest(t, c)
	conn := oauth.Connect(user.NewID(), c.ID, t0)
	if _, err := r.View(c, t0.Add(10*time.Minute-time.Second)); err != nil {
		t.Errorf("10 分以内は見られる: %v", err)
	}
	expired := t0.Add(10 * time.Minute)
	if _, err := r.View(c, expired); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("View after 10m: err = %v, want ErrNotFound", err)
	}
	if _, _, err := r.Approve(conn, rand.Reader, expired); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Approve after 10m: err = %v, want ErrNotFound", err)
	}
	if _, err := r.Deny(expired); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Deny after 10m: err = %v, want ErrNotFound", err)
	}
}

func TestRequest_ApproveAndDeny(t *testing.T) {
	c := newClient(t, "http://localhost:1234/cb?x=1")
	p := params(c)
	p.RedirectURI = "http://localhost:5555/cb?x=1"
	r, err := oauth.StartRequest(c, p, resource, t0)
	if err != nil {
		t.Fatal(err)
	}
	conn := oauth.Connect(user.NewID(), c.ID, t0)
	to, code, err := r.Approve(conn, rand.Reader, t0)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(to)
	q := u.Query()
	if u.Host != "localhost:5555" || u.Path != "/cb" || q.Get("x") != "1" || q.Get("state") != "st-1" || !strings.HasPrefix(q.Get("code"), "rdk_code_") {
		t.Errorf("redirect = %s", to)
	}
	if code.Connection != conn.ID || !code.ExpiresAt.Equal(t0.Add(5*time.Minute)) {
		t.Errorf("code = %+v", code)
	}
	if h, err := oauth.ParseCode(q.Get("code")); err != nil || h != code.Hash {
		t.Errorf("code hash mismatch: %v", err)
	}
	other := oauth.Connect(user.NewID(), newClient(t, "http://localhost/cb").ID, t0)
	if _, _, err := r.Approve(other, rand.Reader, t0); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("別のクライアントの接続では承認できない: err = %v, want ErrConflict", err)
	}

	denied, err := r.Deny(t0)
	if err != nil {
		t.Fatal(err)
	}
	du, _ := url.Parse(denied)
	if du.Query().Get("error") != "access_denied" || du.Query().Get("state") != "st-1" || du.Query().Get("code") != "" {
		t.Errorf("deny redirect = %s", denied)
	}
}

func TestCodeChallenge_Verify(t *testing.T) {
	ch, err := oauth.NewCodeChallenge(rfcChallenge)
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Verify(rfcVerifier) {
		t.Error("RFC 7636 の例が通らない")
	}
	for _, v := range []string{"", rfcVerifier + "x", strings.Repeat("a", 43), rfcChallenge} {
		if ch.Verify(v) {
			t.Errorf("Verify(%q) = true", v)
		}
	}
}

// approved は承認して発行したコードと、その接続を返す。
func approved(t *testing.T) (oauth.Client, oauth.Connection, oauth.Code) {
	t.Helper()
	c := newClient(t, "http://localhost:1234/cb")
	conn := oauth.Connect(user.NewID(), c.ID, t0)
	_, code, err := startRequest(t, c).Approve(conn, rand.Reader, t0)
	if err != nil {
		t.Fatal(err)
	}
	return c, conn, code
}

func TestCode_Redeem(t *testing.T) {
	c, conn, code := approved(t)
	const redirect = "http://localhost:5555/cb"
	used, err := code.Redeem(conn, c.ID, redirect, rfcVerifier, t0.Add(5*time.Minute-time.Second))
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	if _, err := used.Redeem(conn, c.ID, redirect, rfcVerifier, t0); !errors.Is(err, oauth.ErrReplayed) {
		t.Errorf("2 回目: err = %v, want ErrReplayed", err)
	}
	other := newClient(t, "http://localhost:1234/cb")
	for name, fn := range map[string]func() (oauth.Code, error){
		"違う verifier": func() (oauth.Code, error) { return code.Redeem(conn, c.ID, redirect, strings.Repeat("a", 43), t0) },
		"5 分を過ぎた": func() (oauth.Code, error) {
			return code.Redeem(conn, c.ID, redirect, rfcVerifier, t0.Add(5*time.Minute))
		},
		"別のクライアント": func() (oauth.Code, error) { return code.Redeem(conn, other.ID, redirect, rfcVerifier, t0) },
		"redirect 違い": func() (oauth.Code, error) {
			return code.Redeem(conn, c.ID, "http://localhost:5556/cb", rfcVerifier, t0)
		},
	} {
		_, err := fn()
		if !errors.Is(err, oauth.ErrInvalidGrant) || errors.Is(err, oauth.ErrReplayed) {
			t.Errorf("%s: err = %v, want ErrInvalidGrant (not replayed)", name, err)
		}
	}
}

func TestIssueTokens_AndRefresh(t *testing.T) {
	c, conn, _ := approved(t)
	pair, tokens, err := oauth.IssueTokens(conn.ID, rand.Reader, t0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pair.AccessToken, "rdk_at_") || !strings.HasPrefix(pair.RefreshToken, "rdk_rt_") || pair.ExpiresIn != time.Hour {
		t.Errorf("pair = %+v", pair)
	}
	if len(tokens) != 2 {
		t.Fatalf("tokens = %d", len(tokens))
	}
	access, refresh := tokens[0], tokens[1]
	if !access.Kind.IsAccess() || !refresh.Kind.IsRefresh() {
		t.Fatalf("kinds = %v, %v", access.Kind, refresh.Kind)
	}
	if h, err := oauth.ParseAccessToken(pair.AccessToken); err != nil || h != access.Hash {
		t.Errorf("access hash: %v", err)
	}
	if h, err := oauth.ParseRefreshToken(pair.RefreshToken); err != nil || h != refresh.Hash {
		t.Errorf("refresh hash: %v", err)
	}
	if _, err := oauth.ParseAccessToken(pair.RefreshToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("refresh as access: err = %v", err)
	}
	if _, err := oauth.ParseRefreshToken(pair.AccessToken); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Errorf("access as refresh: err = %v", err)
	}

	// アクセストークンは 1 時間。
	if err := access.Authenticate(t0.Add(time.Hour - time.Second)); err != nil {
		t.Errorf("authenticate: %v", err)
	}
	if err := access.Authenticate(t0.Add(time.Hour)); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("expired access: err = %v", err)
	}
	if err := refresh.Authenticate(t0); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("refresh を access として使えない: err = %v", err)
	}

	// リフレッシュトークンは 90 日、1 回限り。
	usedAt := t0.Add(90*24*time.Hour - time.Second)
	used, err := refresh.Redeem(conn, c.ID, usedAt)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	// 使ってから 30 秒未満の再提示は同時のリフレッシュの競合と見なし、接続を切らない invalid_grant。
	for _, at := range []time.Time{usedAt, usedAt.Add(30*time.Second - time.Nanosecond)} {
		if _, err := used.Redeem(conn, c.ID, at); !errors.Is(err, oauth.ErrInvalidGrant) || errors.Is(err, oauth.ErrReplayed) {
			t.Errorf("猶予内の再提示(%v): err = %v, want ErrInvalidGrant (not ErrReplayed)", at.Sub(usedAt), err)
		}
	}
	if _, err := used.Redeem(conn, c.ID, usedAt.Add(30*time.Second)); !errors.Is(err, oauth.ErrReplayed) {
		t.Errorf("猶予後の再提示: err = %v, want ErrReplayed", err)
	}
	if _, err := refresh.Redeem(conn, c.ID, t0.Add(90*24*time.Hour)); !errors.Is(err, oauth.ErrInvalidGrant) || errors.Is(err, oauth.ErrReplayed) {
		t.Errorf("期限切れ: err = %v", err)
	}
	other := newClient(t, "http://localhost/cb")
	if _, err := refresh.Redeem(conn, other.ID, t0); !errors.Is(err, oauth.ErrInvalidGrant) || errors.Is(err, oauth.ErrReplayed) {
		t.Errorf("別のクライアント: err = %v", err)
	}
	if _, err := access.Redeem(conn, c.ID, t0); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Errorf("access でリフレッシュできない: err = %v", err)
	}
	if !refresh.RevokesConnection() || access.RevokesConnection() {
		t.Error("リフレッシュトークンの取り消しだけが接続を切る")
	}
}

func TestConnection_Touch(t *testing.T) {
	conn := oauth.Connect(user.NewID(), oauth.NewClientID(), t0)
	conn, ok := conn.Touch(t0)
	if !ok || !conn.LastUsedAt.Equal(t0) {
		t.Fatalf("初回は記録する: %v %v", ok, conn.LastUsedAt)
	}
	if _, ok := conn.Touch(t0.Add(59 * time.Second)); ok {
		t.Error("1 分未満は記録しない")
	}
	if c2, ok := conn.Touch(t0.Add(time.Minute)); !ok || !c2.LastUsedAt.Equal(t0.Add(time.Minute)) {
		t.Error("1 分以上空いたら記録する")
	}
}

// 取り消しの client_id: 送られなければ取り消せる。送られたら接続のクライアントと一致するときだけ(大文字小文字は問わない)。
func TestConnection_RevocableBy(t *testing.T) {
	client := oauth.NewClientID()
	conn := oauth.Connect(user.NewID(), client, t0)
	for _, raw := range []string{"", client.String(), strings.ToUpper(client.String())} {
		if !conn.RevocableBy(raw) {
			t.Errorf("RevocableBy(%q) = false", raw)
		}
	}
	for _, raw := range []string{oauth.NewClientID().String(), "not-a-uuid"} {
		if conn.RevocableBy(raw) {
			t.Errorf("RevocableBy(%q) = true", raw)
		}
	}
}

func TestConnection_OwnedBy(t *testing.T) {
	owner := user.NewID()
	conn := oauth.Connect(owner, oauth.NewClientID(), t0)
	if err := conn.OwnedBy(owner); err != nil {
		t.Error(err)
	}
	if err := conn.OwnedBy(user.NewID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("他人: err = %v, want ErrNotFound", err)
	}
}

// Claude が送る resource の表記ゆれは受け、別のパス・別のホストは invalid_target で戻り先へ返す。
func TestStartRequest_Resource(t *testing.T) {
	const configured = "https://mcp-relaydesk.b8m.app/mcp"
	c := newClient(t, oauth.ClaudeCallback)
	p := params(c)
	p.RedirectURI = oauth.ClaudeCallback
	for _, raw := range []string{"https://MCP-relaydesk.b8m.app/mcp", "https://mcp-relaydesk.b8m.app/mcp/", "https://mcp-relaydesk.b8m.app:443/mcp"} {
		p.Resources = []string{raw}
		if _, err := oauth.StartRequest(c, p, configured, t0); err != nil {
			t.Errorf("resource %q: err = %v", raw, err)
		}
	}
	for _, raw := range []string{"https://mcp-relaydesk.b8m.app/mcp2", "https://other.b8m.app/mcp"} {
		p.Resources = []string{raw}
		_, err := oauth.StartRequest(c, p, configured, t0)
		var ae oauth.AuthorizeError
		if !errors.As(err, &ae) || ae.Code != "invalid_target" || ae.RedirectURI != oauth.ClaudeCallback {
			t.Errorf("resource %q: err = %v, want AuthorizeError invalid_target", raw, err)
		}
	}
}

func TestRequest_ViewDestination(t *testing.T) {
	c := newClient(t, oauth.ClaudeCallback)
	p := params(c)
	p.RedirectURI = oauth.ClaudeCallback
	r, err := oauth.StartRequest(c, p, resource, t0)
	if err != nil {
		t.Fatal(err)
	}
	v, err := r.View(c, t0)
	if err != nil {
		t.Fatal(err)
	}
	if v.Destination != oauth.DestinationClaude || v.RedirectHost != "claude.ai" {
		t.Errorf("view = %+v", v)
	}
	to, _, err := r.Approve(oauth.Connect(user.NewID(), c.ID, t0), rand.Reader, t0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(to, oauth.ClaudeCallback+"?") {
		t.Errorf("Approve = %s", to)
	}
}
