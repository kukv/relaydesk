package appoauth_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	appoauth "github.com/kukv/relaydesk/server/internal/app/oauth"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

const (
	resource = "https://relaydesk.example/mcp"
	verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	// challenge は verifier の S256(RFC 7636 Appendix B)。
	challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	redirect  = "http://localhost:5555/cb"
)

var t0 = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

type fixture struct {
	ctx         context.Context
	gdb         *gorm.DB
	now         time.Time
	svc         *appoauth.Service
	alice, bob  user.User
	client      oauth.Client
	otherClient oauth.Client
}

func setup(t *testing.T) *fixture {
	t.Helper()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	f := &fixture{ctx: context.Background(), gdb: gdb, now: t0}
	f.svc = appoauth.NewService(db.NewOAuthRepository(gdb), users, db.Tx{DB: gdb}, resource, func() time.Time { return f.now }, rand.Reader)
	f.alice, f.bob = saveUser(t, users, "Alice"), saveUser(t, users, "Bob")
	f.client = f.register(t, "Claude Code")
	f.otherClient = f.register(t, "Codex")
	return f
}

func saveUser(t *testing.T, users *db.UserRepository, name string) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n})
	if err := users.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func (f *fixture) register(t *testing.T, name string) oauth.Client {
	t.Helper()
	c, err := f.svc.RegisterClient(f.ctx, name, []string{"http://localhost:1234/cb"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func authorizeParams(c oauth.Client) oauth.AuthorizeParams {
	return oauth.AuthorizeParams{
		ClientID: c.ID.String(), RedirectURI: redirect, ResponseType: "code", CodeChallenge: challenge,
		CodeChallengeMethod: "S256", State: "st-1", Resources: []string{resource},
	}
}

func (f *fixture) start(t *testing.T, c oauth.Client) oauth.RequestID {
	t.Helper()
	id, err := f.svc.StartAuthorization(f.ctx, authorizeParams(c))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// approve は actor が c の申請を承認し、戻り先に付いた認可コードを返す。
func (f *fixture) approve(t *testing.T, actor user.User, c oauth.Client) string {
	t.Helper()
	to, err := f.svc.Approve(f.ctx, actor.ID, f.start(t, c))
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(to)
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("state") != "st-1" || !strings.HasPrefix(to, redirect+"?") {
		t.Fatalf("redirect = %s", to)
	}
	return u.Query().Get("code")
}

// connect は承認からトークンの取得までを通す。
func (f *fixture) connect(t *testing.T, actor user.User, c oauth.Client) oauth.TokenPair {
	t.Helper()
	pair, err := f.svc.ExchangeCode(f.ctx, c.ID.String(), f.approve(t, actor, c), verifier, redirect, nil)
	if err != nil {
		t.Fatal(err)
	}
	return pair
}

func (f *fixture) wantAuthenticated(t *testing.T, token string, want user.User) {
	t.Helper()
	got, err := f.svc.Authenticate(f.ctx, token)
	if err != nil || got != want.ID {
		t.Fatalf("Authenticate = %v, %v; want %v", got, err, want.ID)
	}
}

func (f *fixture) wantUnauthenticated(t *testing.T, token string) {
	t.Helper()
	if _, err := f.svc.Authenticate(f.ctx, token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("Authenticate err = %v, want ErrUnauthenticated", err)
	}
}

func TestService_RegisterClient(t *testing.T) {
	f := setup(t)
	for _, uris := range [][]string{
		{"https://localhost/cb"}, {"http://example.com/cb"}, {"http://localhost/cb#x"}, {},
	} {
		if _, err := f.svc.RegisterClient(f.ctx, "x", uris); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("RegisterClient(%v) err = %v, want ErrValidation", uris, err)
		}
	}
	if _, err := f.svc.RegisterClient(f.ctx, strings.Repeat("a", 101), []string{"http://127.0.0.1/cb"}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("long name: err = %v", err)
	}
	c, err := f.svc.RegisterClient(f.ctx, " Claude ", []string{"http://127.0.0.1/cb", "http://[::1]:8080/cb"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.StartAuthorization(f.ctx, oauth.AuthorizeParams{
		ClientID: c.ID.String(), RedirectURI: "http://[::1]:9/cb", ResponseType: "code", CodeChallenge: challenge,
		CodeChallengeMethod: "S256", State: "s",
	}); err != nil {
		t.Errorf("登録した戻り先で申請できる: %v", err)
	}
}

func TestService_StartAuthorization(t *testing.T) {
	f := setup(t)
	for name, mod := range map[string]func(*oauth.AuthorizeParams){
		"知らない client_id": func(p *oauth.AuthorizeParams) { p.ClientID = oauth.NewClientID().String() },
		"不正な client_id":  func(p *oauth.AuthorizeParams) { p.ClientID = "nope" },
		"path 違い":        func(p *oauth.AuthorizeParams) { p.RedirectURI = "http://localhost:5555/other" },
		"loopback でない":   func(p *oauth.AuthorizeParams) { p.RedirectURI = "http://example.com:1234/cb" },
	} {
		p := authorizeParams(f.client)
		mod(&p)
		if _, err := f.svc.StartAuthorization(f.ctx, p); !errors.Is(err, oauth.ErrInvalidRedirect) {
			t.Errorf("%s: err = %v, want ErrInvalidRedirect", name, err)
		}
	}
	p := authorizeParams(f.client)
	p.CodeChallengeMethod = "plain"
	var ae oauth.AuthorizeError
	if _, err := f.svc.StartAuthorization(f.ctx, p); !errors.As(err, &ae) || ae.Code != "invalid_request" || ae.RedirectURI != redirect {
		t.Errorf("plain: err = %v", err)
	}
}

func TestService_GetRequest(t *testing.T) {
	f := setup(t)
	id := f.start(t, f.client)
	v, err := f.svc.GetRequest(f.ctx, f.alice.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if v.ClientName.String() != "Claude Code" || v.RedirectHost != "localhost:5555" || v.ID != id {
		t.Errorf("view = %+v", v)
	}
	if _, err := f.svc.GetRequest(f.ctx, f.alice.ID, oauth.NewRequestID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown: err = %v", err)
	}
}

// 10 分を過ぎた申請・処理済みの申請に GetRequest・Approve・Deny は ErrNotFound。
func TestService_RequestExpiredOrProcessed(t *testing.T) {
	f := setup(t)
	expired := f.start(t, f.client)
	f.now = t0.Add(10 * time.Minute)
	if _, err := f.svc.GetRequest(f.ctx, f.alice.ID, expired); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("GetRequest expired: err = %v", err)
	}
	if _, err := f.svc.Approve(f.ctx, f.alice.ID, expired); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Approve expired: err = %v", err)
	}
	if _, err := f.svc.Deny(f.ctx, f.alice.ID, expired); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Deny expired: err = %v", err)
	}

	approved := f.start(t, f.client)
	if _, err := f.svc.Approve(f.ctx, f.alice.ID, approved); err != nil {
		t.Fatal(err)
	}
	// 別人がすでに承認した申請。
	if _, err := f.svc.Approve(f.ctx, f.bob.ID, approved); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Approve processed: err = %v", err)
	}
	if _, err := f.svc.GetRequest(f.ctx, f.bob.ID, approved); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("GetRequest processed: err = %v", err)
	}

	denied := f.start(t, f.client)
	to, err := f.svc.Deny(f.ctx, f.alice.ID, denied)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(to)
	if u.Query().Get("error") != "access_denied" || u.Query().Get("state") != "st-1" {
		t.Errorf("deny redirect = %s", to)
	}
	if _, err := f.svc.Approve(f.ctx, f.alice.ID, denied); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Approve denied: err = %v", err)
	}
	conns, err := f.svc.ListConnections(f.ctx, f.bob.ID)
	if err != nil || len(conns) != 0 {
		t.Errorf("拒否・失敗では接続を作らない: %v, %v", conns, err)
	}
}

func TestService_ExchangeCode(t *testing.T) {
	f := setup(t)
	code := f.approve(t, f.alice, f.client)
	// 違う verifier・別のクライアント・違う戻り先は invalid_grant で、コードは消費しない。
	for name, args := range map[string][3]string{
		"違う verifier": {f.client.ID.String(), strings.Repeat("a", 43), redirect},
		"別のクライアント":    {f.otherClient.ID.String(), verifier, redirect},
		"戻り先の違い":      {f.client.ID.String(), verifier, "http://localhost:5556/cb"},
	} {
		if _, err := f.svc.ExchangeCode(f.ctx, args[0], code, args[1], args[2], nil); !errors.Is(err, oauth.ErrInvalidGrant) {
			t.Errorf("%s: err = %v, want ErrInvalidGrant", name, err)
		}
	}
	// client_id が UUID でない・登録されていないなら invalid_client(invalid_grant と区別する)。
	for _, id := range []string{"nope", "", oauth.NewClientID().String()} {
		_, err := f.svc.ExchangeCode(f.ctx, id, code, verifier, redirect, nil)
		if !errors.Is(err, oauth.ErrInvalidClient) || errors.Is(err, oauth.ErrInvalidGrant) {
			t.Errorf("client %q: err = %v, want ErrInvalidClient", id, err)
		}
	}
	for _, bad := range []string{"", "rdk_code_unknown", "garbage"} {
		if _, err := f.svc.ExchangeCode(f.ctx, f.client.ID.String(), bad, verifier, redirect, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
			t.Errorf("code %q: err = %v", bad, err)
		}
	}
	pair, err := f.svc.ExchangeCode(f.ctx, f.client.ID.String(), code, verifier, redirect, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pair.ExpiresIn != time.Hour {
		t.Errorf("ExpiresIn = %v", pair.ExpiresIn)
	}
	f.wantAuthenticated(t, pair.AccessToken, f.alice)

	// 2 回目は invalid_grant で、接続ごと切る(1 回目のアクセストークンも無効)。
	if _, err := f.svc.ExchangeCode(f.ctx, f.client.ID.String(), code, verifier, redirect, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Fatalf("reuse: err = %v", err)
	}
	f.wantUnauthenticated(t, pair.AccessToken)
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), pair.RefreshToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Errorf("refresh after reuse: err = %v", err)
	}
	if conns, _ := f.svc.ListConnections(f.ctx, f.alice.ID); len(conns) != 0 {
		t.Errorf("接続が残っている: %v", conns)
	}
}

func TestService_ExchangeCode_Expired(t *testing.T) {
	f := setup(t)
	code := f.approve(t, f.alice, f.client)
	f.now = t0.Add(5 * time.Minute)
	if _, err := f.svc.ExchangeCode(f.ctx, f.client.ID.String(), code, verifier, redirect, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Errorf("expired code: err = %v", err)
	}
}

// 同じコードを同時に 2 回出しても、トークンを得るのは 1 回だけ。後のほうは再使用として接続ごと切る。
func TestService_ExchangeCode_Concurrent(t *testing.T) {
	f := setup(t)
	code := f.approve(t, f.alice, f.client)
	var wg sync.WaitGroup
	pairs := make([]oauth.TokenPair, 2)
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pairs[i], errs[i] = f.svc.ExchangeCode(f.ctx, f.client.ID.String(), code, verifier, redirect, nil)
		}()
	}
	wg.Wait()
	ok := 0
	var winners []oauth.TokenPair
	for i, err := range errs {
		switch {
		case err == nil:
			ok++
			winners = append(winners, pairs[i])
		case !errors.Is(err, oauth.ErrInvalidGrant):
			t.Errorf("err = %v", err)
		}
	}
	if ok != 1 {
		t.Errorf("successes = %d, want 1 (%v)", ok, errs)
	}
	f.wantRevoked(t, f.alice, winners)
}

// wantRevoked は actor の接続が無く、tokens のアクセストークンがどれも使えないことを確かめる。
func (f *fixture) wantRevoked(t *testing.T, actor user.User, tokens []oauth.TokenPair) {
	t.Helper()
	conns, err := f.svc.ListConnections(f.ctx, actor.ID)
	if err != nil || len(conns) != 0 {
		t.Errorf("接続が残っている: %+v, %v", conns, err)
	}
	for _, p := range tokens {
		f.wantUnauthenticated(t, p.AccessToken)
	}
}

// 同じリフレッシュトークンを同時に 2 回出すと、成功は 1 回だけ。後のほうは猶予内の再提示なので invalid_grant だが
// 接続は切らず、先のほうが得たトークンはそのまま使える(資格情報を共有する Claude Code のセッションの同時のリフレッシュ)。
func TestService_Refresh_Concurrent(t *testing.T) {
	f := setup(t)
	first := f.connect(t, f.alice, f.client)
	var wg sync.WaitGroup
	pairs := make([]oauth.TokenPair, 2)
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pairs[i], errs[i] = f.svc.Refresh(f.ctx, f.client.ID.String(), first.RefreshToken, nil)
		}()
	}
	wg.Wait()
	var winners []oauth.TokenPair
	for i, err := range errs {
		switch {
		case err == nil:
			winners = append(winners, pairs[i])
		case !errors.Is(err, oauth.ErrInvalidGrant):
			t.Errorf("err = %v", err)
		}
	}
	if len(winners) != 1 {
		t.Fatalf("successes = %d, want 1 (%v)", len(winners), errs)
	}
	f.wantAlive(t, f.alice, winners[0])
}

// wantAlive は actor の接続が残り、pair のアクセストークンで認証でき、リフレッシュトークンでリフレッシュできることを
// 確かめる。
func (f *fixture) wantAlive(t *testing.T, actor user.User, pair oauth.TokenPair) {
	t.Helper()
	if conns, err := f.svc.ListConnections(f.ctx, actor.ID); err != nil || len(conns) != 1 {
		t.Fatalf("connections = %+v, %v", conns, err)
	}
	f.wantAuthenticated(t, pair.AccessToken, actor)
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), pair.RefreshToken, nil); err != nil {
		t.Errorf("新しいリフレッシュトークンで Refresh = %v", err)
	}
}

// 使ったリフレッシュトークンの再提示は、使ってから 30 秒未満なら接続を切らずに invalid_grant、30 秒からは接続ごと切る。
// 認可コードの再使用には猶予が無い(TestService_ExchangeCode)。
func TestService_Refresh_ReuseGrace(t *testing.T) {
	f := setup(t)
	first := f.connect(t, f.alice, f.client)
	used := t0.Add(time.Minute)
	f.now = used
	second, err := f.svc.Refresh(f.ctx, f.client.ID.String(), first.RefreshToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.now = used.Add(oauth.RefreshReuseGrace - time.Second)
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), first.RefreshToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Fatalf("猶予内: err = %v, want ErrInvalidGrant", err)
	}
	f.wantAlive(t, f.alice, second)

	// 猶予の後は漏れと見なして接続ごと切る(猶予内の確認で使った second の後のトークンも無効)。
	f.now = used.Add(oauth.RefreshReuseGrace)
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), first.RefreshToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Fatalf("猶予後: err = %v, want ErrInvalidGrant", err)
	}
	f.wantRevoked(t, f.alice, []oauth.TokenPair{second})
}

func TestService_Refresh(t *testing.T) {
	f := setup(t)
	first := f.connect(t, f.alice, f.client)
	f.now = t0.Add(2 * time.Hour)
	f.wantUnauthenticated(t, first.AccessToken) // 1 時間を過ぎた
	if _, err := f.svc.Refresh(f.ctx, f.otherClient.ID.String(), first.RefreshToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Errorf("別のクライアント: err = %v", err)
	}
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), first.AccessToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Errorf("アクセストークン: err = %v", err)
	}
	for _, id := range []string{"nope", oauth.NewClientID().String()} {
		_, err := f.svc.Refresh(f.ctx, id, first.RefreshToken, nil)
		if !errors.Is(err, oauth.ErrInvalidClient) || errors.Is(err, oauth.ErrInvalidGrant) {
			t.Errorf("client %q: err = %v, want ErrInvalidClient", id, err)
		}
	}
	second, err := f.svc.Refresh(f.ctx, f.client.ID.String(), first.RefreshToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.RefreshToken == first.RefreshToken || second.AccessToken == first.AccessToken {
		t.Fatal("新しいペアが返らない")
	}
	f.wantAuthenticated(t, second.AccessToken, f.alice)
	third, err := f.svc.Refresh(f.ctx, f.client.ID.String(), second.RefreshToken, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 使用済みのリフレッシュトークンの再提示(猶予の後)で接続ごと無効。
	f.now = f.now.Add(oauth.RefreshReuseGrace)
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), first.RefreshToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Fatalf("reuse: err = %v", err)
	}
	f.wantUnauthenticated(t, second.AccessToken)
	f.wantUnauthenticated(t, third.AccessToken)
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), third.RefreshToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Errorf("新しいリフレッシュトークンも無効: err = %v", err)
	}
}

func TestService_Connections(t *testing.T) {
	f := setup(t)
	first := f.connect(t, f.alice, f.client)
	second := f.connect(t, f.alice, f.client) // 再承認
	f.connect(t, f.alice, f.otherClient)
	bobs := f.connect(t, f.bob, f.client)

	conns, err := f.svc.ListConnections(f.ctx, f.alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(conns) != 2 || conns[0].ClientName.String() != "Claude Code" || conns[1].ClientName.String() != "Codex" {
		t.Fatalf("connections = %+v", conns)
	}
	if !conns[0].ConnectedAt.Equal(t0) {
		t.Errorf("ConnectedAt = %v, want %v(注入した now)", conns[0].ConnectedAt, t0)
	}
	// 再承認は同じ接続の古いトークンを消してから新しい組を発行するので、前のトークンは使えない。
	f.wantUnauthenticated(t, first.AccessToken)
	f.wantAuthenticated(t, second.AccessToken, f.alice)

	// 他人の接続は ErrNotFound。
	if err := f.svc.Disconnect(f.ctx, f.bob.ID, conns[0].ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("他人の接続: err = %v", err)
	}
	f.wantAuthenticated(t, second.AccessToken, f.alice)

	if err := f.svc.Disconnect(f.ctx, f.alice.ID, conns[0].ID); err != nil {
		t.Fatal(err)
	}
	f.wantUnauthenticated(t, first.AccessToken)
	f.wantUnauthenticated(t, second.AccessToken)
	if err := f.svc.Disconnect(f.ctx, f.alice.ID, conns[0].ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("切断済み: err = %v", err)
	}
	if conns, _ := f.svc.ListConnections(f.ctx, f.alice.ID); len(conns) != 1 {
		t.Errorf("残りの接続 = %+v", conns)
	}
	f.wantAuthenticated(t, bobs.AccessToken, f.bob)
}

func TestService_RevokeAllForUser(t *testing.T) {
	f := setup(t)
	a1 := f.connect(t, f.alice, f.client)
	a2 := f.connect(t, f.alice, f.otherClient)
	b := f.connect(t, f.bob, f.client)
	for range 2 { // 冪等
		if err := f.svc.RevokeAllForUser(f.ctx, f.alice.ID); err != nil {
			t.Fatal(err)
		}
	}
	f.wantUnauthenticated(t, a1.AccessToken)
	f.wantUnauthenticated(t, a2.AccessToken)
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), a1.RefreshToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Errorf("refresh: err = %v", err)
	}
	if conns, _ := f.svc.ListConnections(f.ctx, f.alice.ID); len(conns) != 0 {
		t.Errorf("connections = %+v", conns)
	}
	f.wantAuthenticated(t, b.AccessToken, f.bob)
}

// 最後に使った日時は、前回から 1 分以上空いたときだけ書き直す。
func TestService_AuthenticateTouchesConnection(t *testing.T) {
	f := setup(t)
	pair := f.connect(t, f.alice, f.client)
	lastUsed := func() time.Time {
		t.Helper()
		conns, err := f.svc.ListConnections(f.ctx, f.alice.ID)
		if err != nil || len(conns) != 1 {
			t.Fatalf("connections = %v, %v", conns, err)
		}
		return conns[0].LastUsedAt
	}
	if !lastUsed().IsZero() {
		t.Fatal("未使用なのに日時がある")
	}
	f.wantAuthenticated(t, pair.AccessToken, f.alice)
	if got := lastUsed(); !got.Equal(t0) {
		t.Errorf("last used = %v, want %v", got, t0)
	}
	f.now = t0.Add(59 * time.Second)
	f.wantAuthenticated(t, pair.AccessToken, f.alice)
	if got := lastUsed(); !got.Equal(t0) {
		t.Errorf("1 分未満で書き直した: %v", got)
	}
	f.now = t0.Add(time.Minute)
	f.wantAuthenticated(t, pair.AccessToken, f.alice)
	if got := lastUsed(); !got.Equal(t0.Add(time.Minute)) {
		t.Errorf("last used = %v", got)
	}
}

func TestService_Revoke(t *testing.T) {
	f := setup(t)
	for _, tok := range []string{"", "garbage", "rdk_at_unknown", "rdk_rt_unknown"} {
		if err := f.svc.Revoke(f.ctx, tok, ""); err != nil {
			t.Errorf("Revoke(%q) = %v", tok, err)
		}
	}
	pair := f.connect(t, f.alice, f.client)
	if err := f.svc.Revoke(f.ctx, pair.AccessToken, ""); err != nil {
		t.Fatal(err)
	}
	f.wantUnauthenticated(t, pair.AccessToken)
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), pair.RefreshToken, nil); err != nil {
		t.Errorf("アクセストークンの取り消しではリフレッシュトークンは残る: %v", err)
	}

	pair = f.connect(t, f.alice, f.otherClient)
	if err := f.svc.Revoke(f.ctx, pair.RefreshToken, ""); err != nil {
		t.Fatal(err)
	}
	f.wantUnauthenticated(t, pair.AccessToken)
	if _, err := f.svc.Refresh(f.ctx, f.otherClient.ID.String(), pair.RefreshToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Errorf("取り消したリフレッシュトークン: err = %v", err)
	}
}

// 取り消しに client_id が付いていれば、そのクライアントのトークンだけを取り消す(違えば何もせず nil)。
func TestService_Revoke_ClientID(t *testing.T) {
	f := setup(t)
	pair := f.connect(t, f.alice, f.client)
	for _, other := range []string{f.otherClient.ID.String(), "not-a-uuid"} {
		if err := f.svc.Revoke(f.ctx, pair.RefreshToken, other); err != nil {
			t.Fatalf("Revoke(client %q) = %v", other, err)
		}
		f.wantAuthenticated(t, pair.AccessToken, f.alice)
	}
	if err := f.svc.Revoke(f.ctx, pair.AccessToken, f.client.ID.String()); err != nil {
		t.Fatal(err)
	}
	f.wantUnauthenticated(t, pair.AccessToken)
}

// 古いリフレッシュトークンの取り消しが、再承認の交換のコミットを待ったときは、交換がそのトークンを消した後なので何もしない
// (交換で得た新しい組の接続を切らない)。
func TestService_Revoke_RacesExchangeCode(t *testing.T) {
	f := setup(t)
	old := f.connect(t, f.alice, f.client)
	code := f.approve(t, f.alice, f.client)
	done := make(chan error, 1)
	var pair oauth.TokenPair
	// 交換を外側のトランザクションに参加させ、接続の行を押さえたままコミットの前で止める。
	err := db.Tx{DB: f.gdb}.InTx(f.ctx, func(ctx context.Context) error {
		var err error
		if pair, err = f.svc.ExchangeCode(ctx, f.client.ID.String(), code, verifier, redirect, nil); err != nil {
			return err
		}
		go func() { done <- f.svc.Revoke(f.ctx, old.RefreshToken, "") }()
		select {
		case err := <-done:
			return fmt.Errorf("取り消しが接続の行のロックを待たなかった: %v", err)
		case <-time.After(200 * time.Millisecond):
			return nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Revoke = %v", err)
	}
	f.wantAuthenticated(t, pair.AccessToken, f.alice)
}

// 申請の後にクライアントが消えていたら(掃除と承認の競合)、承認は ErrNotFound で接続を作らない。
func TestService_Approve_ClientGone(t *testing.T) {
	f := setup(t)
	id := f.start(t, f.client)
	if err := f.gdb.Exec("DELETE FROM oauth_clients WHERE id = ?", uuid.UUID(f.client.ID)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Approve(f.ctx, f.alice.ID, id); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Approve err = %v, want ErrNotFound", err)
	}
	if conns, err := f.svc.ListConnections(f.ctx, f.alice.ID); err != nil || len(conns) != 0 {
		t.Errorf("connections = %+v, %v", conns, err)
	}
	var n int64
	if err := f.gdb.Table("oauth_connections").Count(&n).Error; err != nil || n != 0 {
		t.Errorf("oauth_connections = %d, %v", n, err)
	}
}

// 無効の利用者は承認できない(ErrForbidden)。接続を作らず、申請も消さない。
func TestService_Approve_DisabledUser(t *testing.T) {
	f := setup(t)
	id := f.start(t, f.client)
	if err := f.gdb.Exec("UPDATE users SET disabled_at = ? WHERE id = ?", t0, uuid.UUID(f.alice.ID)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Approve(f.ctx, f.alice.ID, id); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("Approve err = %v, want ErrForbidden", err)
	}
	f.wantNoConnections(t)
	if _, err := f.svc.GetRequest(f.ctx, f.bob.ID, id); err != nil {
		t.Errorf("申請が消えた: %v", err)
	}
}

// 承認の認証の後に無効化が割り込んでも、承認は利用者の行のロックで無効化のコミットを待ち、無効を読んで
// 接続を作らない(無効化が利用者の行を押さえてから接続をすべて切った後に、新しい接続が残らない)。
func TestService_Approve_RacesDisable(t *testing.T) {
	f := setup(t)
	id := f.start(t, f.client)
	// 無効化のトランザクション: 利用者の行を FOR UPDATE で押さえる(appuser.Service.DisableUser と同じ)。
	disabling := f.gdb.Begin()
	defer disabling.Rollback()
	if err := disabling.Exec("SELECT 1 FROM users WHERE id = ? FOR UPDATE", uuid.UUID(f.alice.ID)).Error; err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.Approve(f.ctx, f.alice.ID, id)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("承認が利用者の行のロックを待たなかった: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := disabling.Exec("UPDATE users SET disabled_at = ? WHERE id = ?", t0, uuid.UUID(f.alice.ID)).Error; err != nil {
		t.Fatal(err)
	}
	if err := disabling.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("Approve err = %v, want ErrForbidden", err)
	}
	f.wantNoConnections(t)
}

// 再承認が、掃除が押さえて消そうとしている古い接続を待った後でも、承認は新しい接続を作って成功する。
func TestService_Approve_RacesPurge(t *testing.T) {
	f := setup(t)
	f.approve(t, f.alice, f.client) // コードを換えずに残った接続
	id := f.start(t, f.client)
	// 掃除のトランザクション: 接続の行を押さえる(purgeDeadConnections と同じ)。
	purging := f.gdb.Begin()
	defer purging.Rollback()
	if err := purging.Exec("SELECT 1 FROM oauth_connections WHERE user_id = ? FOR UPDATE", uuid.UUID(f.alice.ID)).Error; err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	var to string
	go func() {
		var err error
		to, err = f.svc.Approve(f.ctx, f.alice.ID, id)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("承認が接続の行のロックを待たなかった: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := purging.Exec("DELETE FROM oauth_connections WHERE user_id = ?", uuid.UUID(f.alice.ID)).Error; err != nil {
		t.Fatal(err)
	}
	if err := purging.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Approve = %v", err)
	}
	u, err := url.Parse(to)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := f.svc.ExchangeCode(f.ctx, f.client.ID.String(), u.Query().Get("code"), verifier, redirect, nil)
	if err != nil {
		t.Fatalf("ExchangeCode = %v", err)
	}
	f.wantAuthenticated(t, pair.AccessToken, f.alice)
}

func (f *fixture) wantNoConnections(t *testing.T) {
	t.Helper()
	var n int64
	if err := f.gdb.Table("oauth_connections").Count(&n).Error; err != nil || n != 0 {
		t.Errorf("oauth_connections = %d, %v", n, err)
	}
}

// DB には秘密のハッシュだけが残り、平文は残らない。
func TestService_StoresOnlyHashes(t *testing.T) {
	f := setup(t)
	code := f.approve(t, f.alice, f.client)
	pair, err := f.svc.ExchangeCode(f.ctx, f.client.ID.String(), code, verifier, redirect, nil)
	if err != nil {
		t.Fatal(err)
	}
	var tokenHashes, codeHashes [][]byte
	if err := f.gdb.Raw("SELECT hash FROM oauth_tokens").Scan(&tokenHashes).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Raw("SELECT hash FROM oauth_codes").Scan(&codeHashes).Error; err != nil {
		t.Fatal(err)
	}
	check := func(hashes [][]byte, secrets ...string) {
		t.Helper()
		if len(hashes) != len(secrets) {
			t.Fatalf("rows = %d, want %d", len(hashes), len(secrets))
		}
		for _, s := range secrets {
			sum := sha256.Sum256([]byte(s))
			found := false
			for _, h := range hashes {
				if bytes.Contains(h, []byte(s)) {
					t.Errorf("平文が残っている: %s", s)
				}
				found = found || bytes.Equal(h, sum[:])
			}
			if !found {
				t.Errorf("ハッシュが無い: %s", s)
			}
		}
	}
	check(tokenHashes, pair.AccessToken, pair.RefreshToken)
	check(codeHashes, code)
	// 平文の列が無いこと: どの表の行の文字列表現にも平文が現れない。
	for _, table := range []string{"oauth_tokens", "oauth_codes", "oauth_connections", "oauth_requests", "oauth_clients"} {
		var n int64
		if err := f.gdb.Raw("SELECT count(*) FROM "+table+" t WHERE t::text LIKE ? OR t::text LIKE ? OR t::text LIKE ?",
			"%"+pair.AccessToken+"%", "%"+pair.RefreshToken+"%", "%"+code+"%").Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s に平文が残っている", table)
		}
	}
}

// 掃除: 期限切れの申請・コード・トークン(使用済みのリフレッシュトークンも期限まで残す)、接続も申請も無く
// 古いクライアントを消す。使えるものは残す。
func TestOAuthRepository_PurgeStale(t *testing.T) {
	f := setup(t)
	repo := db.NewOAuthRepository(f.gdb)
	count := func(table string) int64 {
		t.Helper()
		var n int64
		if err := f.gdb.Table(table).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}

	first := f.connect(t, f.alice, f.client)
	f.now = t0.Add(10 * time.Minute)
	pair, err := f.svc.Refresh(f.ctx, f.client.ID.String(), first.RefreshToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.now = t0
	f.start(t, f.otherClient) // t0+10 分で期限切れの申請
	pending := f.register(t, "Pending")
	// 一度接続して切断したクライアントは、接続が無くても消さない(切断後の再接続で client_id が無効にならないように)。
	f.now = t0
	disconnected := f.register(t, "Disconnected")
	f.connect(t, f.bob, disconnected)
	if err := f.svc.RevokeAllForUser(f.ctx, f.bob.ID); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(2 * time.Hour)
	f.start(t, pending) // 期限内の申請

	now := t0.Add(2 * time.Hour)
	// クライアントはまだ若い(作った時刻は DB の今)ので消さない。
	if err := repo.PurgeStale(f.ctx, now, now.Add(-24*time.Hour), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := count("oauth_clients"); got != 4 {
		t.Errorf("若いクライアントを消した: %d", got)
	}
	if err := repo.PurgeStale(f.ctx, now, now.Add(-24*time.Hour), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int64{
		"oauth_requests": 1, // 期限内の申請だけ
		"oauth_codes":    0, // 使用済みで期限切れ
		"oauth_tokens":   2, // アクセスはどちらも期限切れ。リフレッシュは新旧とも残る(使用済みも期限まで残す)
		"oauth_clients":  3, // 接続のある f.client、申請のある Pending、接続したことのある Disconnected。otherClient は消える
	} {
		if got := count(table); got != want {
			t.Errorf("%s = %d, want %d", table, got, want)
		}
	}
	if _, err := repo.FindClient(f.ctx, f.otherClient.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("otherClient が残っている: %v", err)
	}
	if _, err := repo.FindClient(f.ctx, disconnected.ID); err != nil {
		t.Errorf("接続したことのあるクライアントを消した: %v", err)
	}

	// 使用済みのリフレッシュトークンは、使ってから 8 日たっても期限(90 日)まで残す(再提示を漏れと見なして接続を切れるように)。
	// 新しいリフレッシュトークンも使える。
	week := t0.Add(8 * 24 * time.Hour)
	if err := repo.PurgeStale(f.ctx, week, week.Add(-24*time.Hour), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := count("oauth_tokens"); got != 2 {
		t.Errorf("oauth_tokens = %d, want 2(使用済みも残る)", got)
	}
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), pair.RefreshToken, nil); err != nil {
		t.Errorf("残したリフレッシュトークンで Refresh = %v", err)
	}

	// リフレッシュトークンの期限(90 日)を過ぎたら消す。
	late := t0.Add(oauth.RefreshTokenLifetime + 24*time.Hour)
	// トークンが無くなった接続も消す(接続中のアプリの一覧から消える)。
	if err := repo.PurgeStale(f.ctx, late, late.Add(-24*time.Hour), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := count("oauth_tokens"); got != 0 {
		t.Errorf("期限切れの後の oauth_tokens = %d, want 0", got)
	}
	if got := count("oauth_connections"); got != 0 {
		t.Errorf("期限切れの後の oauth_connections = %d, want 0", got)
	}
}

// 掃除: 使えるトークンもコードも無く、接続して(最後に使って)から 1 日を過ぎた接続を、そのコード・トークンとともに
// 消す。使えるトークンがある・最近接続した・最近使った接続と、ほかのトランザクションが押さえている接続は残す。
func TestOAuthRepository_PurgeStale_DeadConnections(t *testing.T) {
	f := setup(t)
	repo := db.NewOAuthRepository(f.gdb)
	purgeAt := t0.Add(48 * time.Hour)
	purge := func(t *testing.T, now time.Time) {
		t.Helper()
		if err := repo.PurgeStale(f.ctx, now, now.Add(-24*time.Hour), time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	names := func(t *testing.T, u user.User) []string {
		t.Helper()
		conns, err := f.svc.ListConnections(f.ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range conns {
			got = append(got, c.ClientName.String())
		}
		return got
	}

	f.approve(t, f.alice, f.client)        // 承認したがコードを換えていない(5 分でコードが切れる)
	alive := f.connect(t, f.bob, f.client) // 使えるリフレッシュトークンがある
	recentlyUsed := f.connect(t, f.alice, f.otherClient)
	f.now = purgeAt.Add(-time.Hour)
	f.approve(t, f.bob, f.otherClient) // 接続して 1 時間(コードは切れている)
	// 最近使った接続: 使った後でトークンがどれも切れた。
	f.now = purgeAt.Add(-2 * time.Hour)
	refreshed, err := f.svc.Refresh(f.ctx, f.otherClient.ID.String(), recentlyUsed.RefreshToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.wantAuthenticated(t, refreshed.AccessToken, f.alice)
	if err := f.gdb.Exec(`UPDATE oauth_tokens SET expires_at = ? WHERE connection_id =
		(SELECT id FROM oauth_connections WHERE user_id = ? AND client_id = ?)`,
		t0, uuid.UUID(f.alice.ID), uuid.UUID(f.otherClient.ID)).Error; err != nil {
		t.Fatal(err)
	}

	purge(t, purgeAt)
	if got := names(t, f.alice); len(got) != 1 || got[0] != "Codex" {
		t.Errorf("alice = %v, want [Codex](最近使った接続だけ)", got)
	}
	if got := names(t, f.bob); len(got) != 2 {
		t.Errorf("bob = %v, want 2(使える接続と最近の接続)", got)
	}
	f.now = purgeAt
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), alive.RefreshToken, nil); err != nil {
		t.Errorf("残した接続で Refresh = %v", err)
	}
	var codes int64
	if err := f.gdb.Raw(`SELECT count(*) FROM oauth_codes c
		WHERE NOT EXISTS (SELECT 1 FROM oauth_connections k WHERE k.id = c.connection_id)`).Scan(&codes).Error; err != nil {
		t.Fatal(err)
	}
	if codes != 0 {
		t.Errorf("消した接続のコードが残っている: %d", codes)
	}

	// ほかのトランザクション(再承認)が押さえている接続は待たずに飛ばし、次の掃除に回す。
	later := purgeAt.Add(48 * time.Hour)
	holding := f.gdb.Begin()
	defer holding.Rollback()
	if err := holding.Exec("SELECT 1 FROM oauth_connections WHERE user_id = ? AND client_id = ? FOR UPDATE",
		uuid.UUID(f.alice.ID), uuid.UUID(f.otherClient.ID)).Error; err != nil {
		t.Fatal(err)
	}
	purge(t, later)
	if got := names(t, f.alice); len(got) != 1 {
		t.Errorf("押さえている接続を消した: %v", got)
	}
	if err := holding.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	purge(t, later)
	if got := names(t, f.alice); len(got) != 0 {
		t.Errorf("alice = %v, want 空", got)
	}

	// 消した後も、承認し直せば新しい接続で使える。
	f.now = later
	f.wantAuthenticated(t, f.connect(t, f.alice, f.client).AccessToken, f.alice)
}

// Claude のアプリ(claude.ai の戻り先)で、登録 → 申請 → 承認 → コードの交換 → リフレッシュを通す。
// トークンの要求の resource は正規化して比べ、違えば invalid_target で、コード・リフレッシュトークンを消費しない。
func TestService_ClaudeFlow(t *testing.T) {
	f := setup(t)
	c, err := f.svc.RegisterClient(f.ctx, "Claude", []string{oauth.ClaudeCallback})
	if err != nil {
		t.Fatal(err)
	}
	p := authorizeParams(c)
	p.RedirectURI = oauth.ClaudeCallback
	p.Resources = []string{"https://RELAYDESK.example:443/mcp/"}
	id, err := f.svc.StartAuthorization(f.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.svc.GetRequest(f.ctx, f.alice.ID, id)
	if err != nil || v.Destination != oauth.DestinationClaude {
		t.Fatalf("GetRequest = %+v, %v", v, err)
	}
	to, err := f.svc.Approve(f.ctx, f.alice.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(to)
	if err != nil || !strings.HasPrefix(to, oauth.ClaudeCallback+"?") || u.Query().Get("state") != "st-1" || u.Query().Get("code") == "" {
		t.Fatalf("redirect = %s", to)
	}
	code := u.Query().Get("code")

	for _, bad := range [][]string{
		{"https://relaydesk.example/mcp2"},
		{"https://other.example/mcp"},
		// 2 つ以上は、どちらも受け付けるリソースでも断る。
		{"https://relaydesk.example/mcp", "https://relaydesk.example/mcp"},
	} {
		if _, err := f.svc.ExchangeCode(f.ctx, c.ID.String(), code, verifier, oauth.ClaudeCallback, bad); !errors.Is(err, oauth.ErrInvalidTarget) {
			t.Errorf("exchange resource %q: err = %v, want ErrInvalidTarget", bad, err)
		}
	}
	pair, err := f.svc.ExchangeCode(f.ctx, c.ID.String(), code, verifier, oauth.ClaudeCallback, []string{"https://relaydesk.example/mcp"})
	if err != nil {
		t.Fatalf("resource の違いでコードを消費した: %v", err)
	}
	f.wantAuthenticated(t, pair.AccessToken, f.alice)

	if _, err := f.svc.Refresh(f.ctx, c.ID.String(), pair.RefreshToken, []string{"https://relaydesk.example/mcp2"}); !errors.Is(err, oauth.ErrInvalidTarget) {
		t.Errorf("refresh resource: err = %v, want ErrInvalidTarget", err)
	}
	refreshed, err := f.svc.Refresh(f.ctx, c.ID.String(), pair.RefreshToken, []string{"https://relaydesk.example/mcp/"})
	if err != nil {
		t.Fatalf("resource の違いでリフレッシュトークンを消費した: %v", err)
	}
	f.wantAuthenticated(t, refreshed.AccessToken, f.alice)
	// resource を付けないトークンの要求(Claude Code・Codex)も受ける。
	if _, err := f.svc.Refresh(f.ctx, c.ID.String(), refreshed.RefreshToken, nil); err != nil {
		t.Errorf("resource 無しのリフレッシュ: %v", err)
	}
}

// 再承認(同じ利用者 × クライアントの接続を使い直す)でコードを換えたら、その接続の古いトークンはすべて消える。
// 盗まれたリフレッシュトークンの系統は、再承認の 30 秒以内でも 8 日後でも、再承認の後は invalid_grant になる
// (猶予内の再提示は接続を切らないので、トークンが消えていなければ使えてしまう)。
func TestService_ExchangeCode_Reauthorize_DropsOldTokens(t *testing.T) {
	for name, gap := range map[string]time.Duration{
		"30 秒以内": 10 * time.Second,
		"8 日後":   8 * 24 * time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			original := f.connect(t, f.alice, f.client)
			stolen := original // 盗まれたのは、まだ使われていない現在のリフレッシュトークン
			// 攻撃者が先にリフレッシュして、自分の系統を持つ。
			f.now = t0.Add(time.Minute)
			attacker, err := f.svc.Refresh(f.ctx, f.client.ID.String(), stolen.RefreshToken, nil)
			if err != nil {
				t.Fatal(err)
			}

			// 正規のクライアントが再承認する(接続 ID は変わらず、同じ接続が使い直される)。
			f.now = t0.Add(time.Minute + gap)
			fresh := f.connect(t, f.alice, f.client)

			f.wantUnauthenticated(t, original.AccessToken)
			f.wantUnauthenticated(t, attacker.AccessToken)
			for label, token := range map[string]string{"盗まれた系統": stolen.RefreshToken, "攻撃者の系統": attacker.RefreshToken} {
				if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), token, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
					t.Errorf("%s の更新: err = %v, want ErrInvalidGrant", label, err)
				}
			}
			// 古い系統を出されても、再承認で得た新しい組は生きている。
			f.wantAlive(t, f.alice, fresh)
		})
	}
}

// 再承認の時点でまだ使っていない、盗まれたリフレッシュトークン(接続 ID は同じ)も、再承認の後は使えない。
func TestService_ExchangeCode_Reauthorize_DropsUnusedStolenToken(t *testing.T) {
	f := setup(t)
	stolen := f.connect(t, f.alice, f.client)
	f.now = t0.Add(10 * time.Second)
	fresh := f.connect(t, f.alice, f.client)
	if _, err := f.svc.Refresh(f.ctx, f.client.ID.String(), stolen.RefreshToken, nil); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Fatalf("盗まれたリフレッシュトークンの更新: err = %v, want ErrInvalidGrant", err)
	}
	f.wantUnauthenticated(t, stolen.AccessToken)
	f.wantAlive(t, f.alice, fresh)
}
