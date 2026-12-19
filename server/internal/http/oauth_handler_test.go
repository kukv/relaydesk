package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	appoauth "github.com/kukv/relaydesk/server/internal/app/oauth"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

const (
	// oauthMCPURL は mcp モードの公開 URL(MCP_URL。発行者)、oauthWebURL は SPA の公開 URL(PUBLIC_URL。承認画面)。
	oauthMCPURL = "https://relaydesk.example"
	oauthWebURL = "https://app.relaydesk.example"
	// pkceVerifier と pkceChallenge は RFC 7636 Appendix B の例。
	pkceVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	pkceChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	oauthRedirect = "http://127.0.0.1:5555/callback"
)

// oauthEnv は実 DB と実 Service で組んだ 2 つのルータ。router は server(SPA と承認・接続の REST。所有者の接続)、mcp は
// mcp モード(OAuth の口。付与を絞ったロールの接続)。oauth は server の側の Service。admin はシステム管理者、alice は確認済みのメールアドレスを持つ利用者。
type oauthEnv struct {
	router       http.Handler
	mcp          http.Handler
	gdb          *gorm.DB
	oauth        *appoauth.Service
	admin, alice user.User
	// now は OAuth の Service の今の時刻。進めると申請・コード・トークンの期限を確かめられる。
	now *time.Time
}

func newOAuthEnv(t *testing.T, mcpURL string) oauthEnv {
	t.Helper()
	return newOAuthEnvWith(t, mcpURL, true)
}

// newOAuthEnvWith は restEnabled が偽なら、server の承認・接続の REST を無効(server に MCP_URL が無い)にして組む。
func newOAuthEnvWith(t *testing.T, mcpURL string, restEnabled bool) oauthEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	gdb, restricted := dbtest.NewMCP(t)
	userRepo := db.NewUserRepository(gdb)
	tx := db.Tx{DB: gdb}
	now := time.Now()
	clock := func() time.Time { return now }
	oauthSvc := appoauth.NewService(db.NewOAuthRepository(gdb), userRepo, tx, MCPResource(mcpURL), clock, rand.Reader)
	// mcp モードの OAuth の口は本番と同じく、付与を絞ったロール(db.MCPRole)の接続で組む(付与が漏れていれば落ちる)。
	mcpSvc := appoauth.NewService(db.NewOAuthRepository(restricted), db.NewUserRepository(restricted), db.Tx{DB: restricted},
		MCPResource(mcpURL), clock, rand.Reader)
	users := appuser.NewService(userRepo, tx, nil, oauthSvc.RevokeAllForUser)
	e := oauthEnv{
		gdb:   gdb,
		oauth: oauthSvc,
		now:   &now,
		admin: dbUser(t, userRepo, "admin", true),
		alice: verifiedUser(t, userRepo, "alice", "alice@example.com"),
	}
	deps := HandlerDeps{Users: users, Admins: users}
	if restEnabled {
		deps.OAuth = oauthSvc
	}
	e.router = NewRouter(RouterDeps{
		API:  NewHandler(deps),
		Auth: Authenticate(tokenVerifier{}, users),
		SPA:  testSPA,
	})
	e.mcp = NewMCPRouter(MCPDeps{
		OAuth: NewOAuthEndpoints(mcpSvc, mcpURL, oauthWebURL, time.Now),
		MCP:   http.NotFoundHandler(),
	})
	return e
}

func verifiedUser(t *testing.T, repo *db.UserRepository, sub, email string) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject(sub)
	n, _ := user.NewDisplayName(sub)
	e, _ := user.NewEmail(email)
	u := user.Register(s, user.Profile{DisplayName: n, Email: e, HasEmail: true, EmailVerified: true})
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func postForm(r http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(w, req)
	return w
}

func jsonObject(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return m
}

// registerClient は oauthRedirect を戻り先に持つクライアントを登録し、client_id を返す。
func (e oauthEnv) registerClient(t *testing.T) string {
	t.Helper()
	w := request(e.mcp, http.MethodPost, "/oauth/register", "",
		`{"client_name":"Claude Code","redirect_uris":["http://127.0.0.1/callback"],"grant_types":["authorization_code","refresh_token"],"token_endpoint_auth_method":"none","scope":"mcp"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("register: got %d %s", w.Code, w.Body.String())
	}
	return jsonObject(t, w)["client_id"].(string)
}

func authorizeQuery(clientID string, override map[string]string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {oauthRedirect},
		"code_challenge":        {pkceChallenge},
		"code_challenge_method": {"S256"},
		"state":                 {"st-1"},
		"resource":              {oauthMCPURL + "/mcp"},
	}
	for k, v := range override {
		q.Set(k, v)
	}
	return "/oauth/authorize?" + q.Encode()
}

// authorize は /oauth/authorize から SPA(PUBLIC_URL)の承認画面への 302 を確かめ、申請の ID を返す。
func (e oauthEnv) authorize(t *testing.T, clientID string) string {
	t.Helper()
	w := request(e.mcp, http.MethodGet, authorizeQuery(clientID, nil), "", "")
	if w.Code != http.StatusFound {
		t.Fatalf("authorize: got %d %s", w.Code, w.Body.String())
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil || loc.Scheme+"://"+loc.Host != oauthWebURL || loc.Path != "/oauth/consent" || loc.Query().Get("request") == "" {
		t.Fatalf("authorize Location = %q", w.Header().Get("Location"))
	}
	return loc.Query().Get("request")
}

// approve は actor として申請を承認し、戻り先の code を返す。
func (e oauthEnv) approve(t *testing.T, actor, requestID string) string {
	t.Helper()
	w := request(e.router, http.MethodPost, "/api/oauth/requests/"+requestID+"/approve", actor, "")
	if w.Code != http.StatusOK {
		t.Fatalf("approve: got %d %s", w.Code, w.Body.String())
	}
	to, err := url.Parse(jsonObject(t, w)["redirectTo"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if to.Host != "127.0.0.1:5555" || to.Path != "/callback" || to.Query().Get("state") != "st-1" || to.Query().Get("code") == "" {
		t.Fatalf("redirectTo = %s", to)
	}
	return to.Query().Get("code")
}

func (e oauthEnv) exchange(clientID, code, verifier string) *httptest.ResponseRecorder {
	return postForm(e.mcp, "/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code},
		"code_verifier": {verifier}, "redirect_uri": {oauthRedirect},
	})
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
}

func decodeToken(t *testing.T, w *httptest.ResponseRecorder) tokenResponse {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("token: got %d %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	var tr tokenResponse
	if err := json.Unmarshal(w.Body.Bytes(), &tr); err != nil {
		t.Fatal(err)
	}
	if tr.AccessToken == "" || tr.RefreshToken == "" || tr.TokenType != "Bearer" || tr.ExpiresIn != 3600 {
		t.Fatalf("token response = %s", w.Body.String())
	}
	return tr
}

// connect は alice として登録から交換までを通し、client_id とトークンを返す。
func (e oauthEnv) connect(t *testing.T) (string, tokenResponse) {
	t.Helper()
	clientID := e.registerClient(t)
	code := e.approve(t, "alice", e.authorize(t, clientID))
	return clientID, decodeToken(t, e.exchange(clientID, code, pkceVerifier))
}

// connectAgain は登録済みのクライアントで alice として承認から交換までを通す。
func (e oauthEnv) connectAgain(t *testing.T, clientID string) tokenResponse {
	t.Helper()
	code := e.approve(t, "alice", e.authorize(t, clientID))
	return decodeToken(t, e.exchange(clientID, code, pkceVerifier))
}

func oauthErrorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	m := jsonObject(t, w)
	if _, ok := m["error_description"]; !ok {
		t.Errorf("error_description が無い: %s", w.Body.String())
	}
	s, _ := m["error"].(string)
	return s
}

func TestOAuthMetadata(t *testing.T) {
	// 末尾の / があっても、組み立てた URL に // が出ない。
	e := newOAuthEnv(t, oauthMCPURL+"/")
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		w := request(e.mcp, http.MethodGet, path, "", "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: got %d %s", path, w.Code, w.Body.String())
		}
		var m struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		if m.Resource != oauthMCPURL+"/mcp" || len(m.AuthorizationServers) != 1 || m.AuthorizationServers[0] != oauthMCPURL {
			t.Errorf("%s = %s", path, w.Body.String())
		}
	}

	w := request(e.mcp, http.MethodGet, "/.well-known/oauth-authorization-server", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	m := jsonObject(t, w)
	want := map[string]string{
		"issuer":                 oauthMCPURL,
		"authorization_endpoint": oauthMCPURL + "/oauth/authorize",
		"token_endpoint":         oauthMCPURL + "/oauth/token",
		"registration_endpoint":  oauthMCPURL + "/oauth/register",
		"revocation_endpoint":    oauthMCPURL + "/oauth/revoke",
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %s", k, m[k], v)
		}
	}
	lists := map[string][]string{
		"response_types_supported":              {"code"},
		"grant_types_supported":                 {"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      {"S256"},
		"token_endpoint_auth_methods_supported": {"none"},
		"scopes_supported":                      {"mcp"},
	}
	for k, v := range lists {
		got, _ := json.Marshal(m[k])
		wantJSON, _ := json.Marshal(v)
		if string(got) != string(wantJSON) {
			t.Errorf("%s = %s, want %s", k, got, wantJSON)
		}
	}
}

func TestMCPResource_FromConfig(t *testing.T) {
	env := map[string]string{"MCP_URL": "https://relaydesk.example//", "PUBLIC_URL": "https://app.relaydesk.example"}
	cfg, err := config.LoadMCP(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if got := MCPResource(cfg.MCPURL); got != "https://relaydesk.example/mcp" {
		t.Errorf("MCPResource = %q", got)
	}
	if got := ProtectedResourceMetadataURL(cfg.MCPURL); got != "https://relaydesk.example/.well-known/oauth-protected-resource" {
		t.Errorf("ProtectedResourceMetadataURL = %q", got)
	}
}

func TestOAuth_RoundTrip(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)

	w := request(e.mcp, http.MethodPost, "/oauth/register", "", `{"client_name":"Claude Code","redirect_uris":["http://127.0.0.1/callback"]}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("register: got %d %s", w.Code, w.Body.String())
	}
	reg := jsonObject(t, w)
	if reg["client_name"] != "Claude Code" || reg["token_endpoint_auth_method"] != "none" || reg["client_id_issued_at"] == nil {
		t.Errorf("register = %s", w.Body.String())
	}
	if _, ok := reg["client_secret"]; ok {
		t.Error("client_secret を返している")
	}
	clientID := reg["client_id"].(string)

	requestID := e.authorize(t, clientID)
	w = request(e.router, http.MethodGet, "/api/oauth/requests/"+requestID, "alice", "")
	if w.Code != http.StatusOK {
		t.Fatalf("get request: got %d %s", w.Code, w.Body.String())
	}
	if got := jsonObject(t, w); got["clientName"] != "Claude Code" || got["redirectHost"] != "127.0.0.1:5555" {
		t.Errorf("request = %s", w.Body.String())
	}
	code := e.approve(t, "alice", requestID)
	tokens := decodeToken(t, e.exchange(clientID, code, pkceVerifier))

	w = request(e.router, http.MethodGet, "/api/me/oauth-connections", "alice", "")
	var conns []struct {
		ID          string  `json:"id"`
		ClientName  string  `json:"clientName"`
		ConnectedAt string  `json:"connectedAt"`
		LastUsedAt  *string `json:"lastUsedAt"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &conns); err != nil || w.Code != http.StatusOK || len(conns) != 1 || conns[0].ClientName != "Claude Code" || conns[0].ConnectedAt == "" || conns[0].LastUsedAt != nil {
		t.Fatalf("connections: got %d %s", w.Code, w.Body.String())
	}

	if _, err := e.oauth.Authenticate(context.Background(), tokens.AccessToken); err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	refreshed := decodeToken(t, postForm(e.mcp, "/oauth/token", url.Values{
		"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {tokens.RefreshToken},
	}))
	if refreshed.RefreshToken == tokens.RefreshToken {
		t.Error("リフレッシュトークンが変わらない")
	}

	if w := postForm(e.mcp, "/oauth/revoke", url.Values{"token": {refreshed.RefreshToken}}); w.Code != http.StatusOK {
		t.Fatalf("revoke: got %d %s", w.Code, w.Body.String())
	}
	if _, err := e.oauth.Authenticate(context.Background(), refreshed.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("取り消した後の Authenticate = %v", err)
	}
	// client_id が違えば取り消さずに 200。
	again := e.connectAgain(t, clientID)
	if w := postForm(e.mcp, "/oauth/revoke", url.Values{"token": {again.AccessToken}, "client_id": {"0193b9a0-0000-7000-8000-000000000000"}}); w.Code != http.StatusOK {
		t.Fatalf("revoke other client: got %d %s", w.Code, w.Body.String())
	}
	if _, err := e.oauth.Authenticate(context.Background(), again.AccessToken); err != nil {
		t.Errorf("別のクライアントの client_id で取り消された: %v", err)
	}
	if w := postForm(e.mcp, "/oauth/revoke", url.Values{"token": {again.AccessToken}, "client_id": {clientID}}); w.Code != http.StatusOK {
		t.Fatalf("revoke own client: got %d %s", w.Code, w.Body.String())
	}
	if _, err := e.oauth.Authenticate(context.Background(), again.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("自分の client_id での取り消しの後の Authenticate = %v", err)
	}
	// 知らないトークンでも 200。
	if w := postForm(e.mcp, "/oauth/revoke", url.Values{"token": {"nope"}}); w.Code != http.StatusOK {
		t.Errorf("revoke unknown: got %d", w.Code)
	}
}

// claude.ai の戻り先でも、登録 → 認可 → 承認 → トークン(resource つき)→ リフレッシュ → 取り消しが HTTP の口で通る。
// 戻り先は完全一致で、承認の戻り先はそのまま claude.ai のコールバックになる。
func TestOAuth_RoundTripClaude(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	ctx := context.Background()
	w := request(e.mcp, http.MethodPost, "/oauth/register", "", `{"client_name":"Claude","redirect_uris":["`+oauth.ClaudeCallback+`"]}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("register: got %d %s", w.Code, w.Body.String())
	}
	clientID := jsonObject(t, w)["client_id"].(string)

	w = request(e.mcp, http.MethodGet, authorizeQuery(clientID, map[string]string{"redirect_uri": oauth.ClaudeCallback}), "", "")
	loc, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || err != nil || loc.Path != "/oauth/consent" {
		t.Fatalf("authorize: got %d Location=%q", w.Code, w.Header().Get("Location"))
	}
	w = request(e.router, http.MethodPost, "/api/oauth/requests/"+loc.Query().Get("request")+"/approve", "alice", "")
	if w.Code != http.StatusOK {
		t.Fatalf("approve: got %d %s", w.Code, w.Body.String())
	}
	redirectTo := jsonObject(t, w)["redirectTo"].(string)
	to, err := url.Parse(redirectTo)
	if err != nil || !strings.HasPrefix(redirectTo, oauth.ClaudeCallback+"?") || to.Query().Get("state") != "st-1" || to.Query().Get("code") == "" {
		t.Fatalf("redirectTo = %s", redirectTo)
	}

	tokens := decodeToken(t, postForm(e.mcp, "/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {to.Query().Get("code")},
		"code_verifier": {pkceVerifier}, "redirect_uri": {oauth.ClaudeCallback}, "resource": {oauthMCPURL + "/mcp"},
	}))
	if u, err := e.oauth.Authenticate(ctx, tokens.AccessToken); err != nil || u != e.alice.ID {
		t.Fatalf("Authenticate = %+v, %v", u, err)
	}
	refreshed := decodeToken(t, postForm(e.mcp, "/oauth/token", url.Values{
		"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {tokens.RefreshToken}, "resource": {oauthMCPURL + "/mcp"},
	}))
	if _, err := e.oauth.Authenticate(ctx, refreshed.AccessToken); err != nil {
		t.Fatalf("リフレッシュの後の Authenticate: %v", err)
	}
	if w := postForm(e.mcp, "/oauth/revoke", url.Values{"token": {refreshed.RefreshToken}, "client_id": {clientID}}); w.Code != http.StatusOK {
		t.Fatalf("revoke: got %d %s", w.Code, w.Body.String())
	}
	if _, err := e.oauth.Authenticate(ctx, refreshed.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("取り消した後の Authenticate = %v", err)
	}
}

// client_name は任意。無ければ登録の応答に client_name を出さず、承認画面と接続の一覧では「名前のないアプリ」と出す。
func TestOAuth_UnnamedClient(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	w := request(e.mcp, http.MethodPost, "/oauth/register", "", `{"redirect_uris":["http://127.0.0.1/callback"]}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("register: got %d %s", w.Code, w.Body.String())
	}
	reg := jsonObject(t, w)
	if _, ok := reg["client_name"]; ok {
		t.Errorf("名前の無い登録の応答に client_name がある: %s", w.Body.String())
	}
	clientID := reg["client_id"].(string)
	requestID := e.authorize(t, clientID)
	w = request(e.router, http.MethodGet, "/api/oauth/requests/"+requestID, "alice", "")
	if w.Code != http.StatusOK || jsonObject(t, w)["clientName"] != "名前のないアプリ" {
		t.Errorf("request: got %d %s", w.Code, w.Body.String())
	}
	e.approve(t, "alice", requestID)
	w = request(e.router, http.MethodGet, "/api/me/oauth-connections", "alice", "")
	var conns []struct {
		ClientName string `json:"clientName"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &conns); err != nil || len(conns) != 1 || conns[0].ClientName != "名前のないアプリ" {
		t.Errorf("connections: got %d %s", w.Code, w.Body.String())
	}
}

func TestOAuthAuthorize_InvalidRedirect(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	clientID := e.registerClient(t)
	cases := map[string]string{
		"unknown client":     authorizeQuery("0193b9a0-0000-7000-8000-000000000000", nil),
		"malformed client":   authorizeQuery("<script>alert(1)</script>", nil),
		"other path":         authorizeQuery(clientID, map[string]string{"redirect_uri": "http://127.0.0.1:5555/other"}),
		"not loopback":       authorizeQuery(clientID, map[string]string{"redirect_uri": "http://evil.example/callback"}),
		"script in redirect": authorizeQuery(clientID, map[string]string{"redirect_uri": "http://127.0.0.1/<script>alert(1)</script>"}),
	}
	for name, path := range cases {
		w := request(e.mcp, http.MethodGet, path, "", "")
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("%s: got %d Location=%q", name, w.Code, w.Header().Get("Location"))
		}
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || strings.Contains(w.Body.String(), "<script>") {
			t.Errorf("%s: Content-Type=%q body=%s", name, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
}

func TestOAuthAuthorize_ErrorToRedirect(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	clientID := e.registerClient(t)
	w := request(e.mcp, http.MethodGet, authorizeQuery(clientID, map[string]string{"code_challenge_method": "plain"}), "", "")
	if w.Code != http.StatusFound {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Host != "127.0.0.1:5555" || loc.Path != "/callback" || loc.Query().Get("error") != "invalid_request" || loc.Query().Get("state") != "st-1" {
		t.Errorf("Location = %s", loc)
	}
}

func TestOAuthToken_Errors(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	clientID := e.registerClient(t)
	code := e.approve(t, "alice", e.authorize(t, clientID))

	w := e.exchange(clientID, code, "wrong-verifier-wrong-verifier-wrong-verifier-00")
	if w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_grant" || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("verifier mismatch: got %d %s", w.Code, w.Body.String())
	}
	tokens := decodeToken(t, e.exchange(clientID, code, pkceVerifier))
	if w := e.exchange(clientID, code, pkceVerifier); w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_grant" {
		t.Errorf("code reuse: got %d %s", w.Code, w.Body.String())
	}
	// コードの再使用で接続ごと切れる。
	if _, err := e.oauth.Authenticate(context.Background(), tokens.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("再使用の後の Authenticate = %v", err)
	}

	if w := e.exchange("0193b9a0-0000-7000-8000-000000000000", code, pkceVerifier); w.Code != http.StatusUnauthorized || oauthErrorCode(t, w) != "invalid_client" {
		t.Errorf("unknown client: got %d %s", w.Code, w.Body.String())
	}
	if w := postForm(e.mcp, "/oauth/token", url.Values{"grant_type": {"password"}, "client_id": {clientID}}); w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "unsupported_grant_type" {
		t.Errorf("unsupported grant: got %d %s", w.Code, w.Body.String())
	}
	if w := postForm(e.mcp, "/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}}); w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_request" {
		t.Errorf("missing code: got %d %s", w.Code, w.Body.String())
	}
	if w := postForm(e.mcp, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {"rdk_rt_nope"}}); w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_grant" {
		t.Errorf("unknown refresh token: got %d %s", w.Code, w.Body.String())
	}
}

func TestOAuthRegister_Errors(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	cases := map[string]string{
		"secret auth method": `{"client_name":"x","redirect_uris":["http://127.0.0.1/cb"],"token_endpoint_auth_method":"client_secret_basic"}`,
		"https redirect":     `{"client_name":"x","redirect_uris":["https://example.com/cb"]}`,
		"no redirect":        `{"client_name":"x","redirect_uris":[]}`,
		"broken json":        `{"client_name":`,
	}
	for name, body := range cases {
		w := request(e.mcp, http.MethodPost, "/oauth/register", "", body)
		if w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_client_metadata" {
			t.Errorf("%s: got %d %s", name, w.Code, w.Body.String())
		}
	}
}

func TestOAuthREST_ApproveDenyDisconnect(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	clientID := e.registerClient(t)

	// 未登録のセッションは承認できない。
	requestID := e.authorize(t, clientID)
	if w := request(e.router, http.MethodPost, "/api/oauth/requests/"+requestID+"/approve", "stranger", ""); w.Code != http.StatusForbidden || errorCode(t, w) != "not_registered" {
		t.Errorf("unregistered approve: got %d %s", w.Code, w.Body.String())
	}
	// 拒否は access_denied の戻り先を返し、申請は消える。
	w := request(e.router, http.MethodPost, "/api/oauth/requests/"+requestID+"/deny", "alice", "")
	if w.Code != http.StatusOK {
		t.Fatalf("deny: got %d %s", w.Code, w.Body.String())
	}
	to, _ := url.Parse(jsonObject(t, w)["redirectTo"].(string))
	if to.Query().Get("error") != "access_denied" || to.Query().Get("state") != "st-1" {
		t.Errorf("deny redirectTo = %s", to)
	}
	if w := request(e.router, http.MethodPost, "/api/oauth/requests/"+requestID+"/approve", "alice", ""); w.Code != http.StatusNotFound {
		t.Errorf("approve after deny: got %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodGet, "/api/oauth/requests/not-a-uuid", "alice", ""); w.Code != http.StatusBadRequest {
		t.Errorf("bad id: got %d", w.Code)
	}

	// 切断: 他人の接続は 404、本人なら 204 でトークンも無効になる。
	code := e.approve(t, "alice", e.authorize(t, clientID))
	tokens := decodeToken(t, e.exchange(clientID, code, pkceVerifier))
	w = request(e.router, http.MethodGet, "/api/me/oauth-connections", "alice", "")
	var conns []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &conns); err != nil || len(conns) != 1 {
		t.Fatalf("connections: %s", w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, "/api/me/oauth-connections/"+conns[0].ID, "admin", ""); w.Code != http.StatusNotFound {
		t.Errorf("other's disconnect: got %d", w.Code)
	}
	if w := request(e.router, http.MethodDelete, "/api/me/oauth-connections/"+conns[0].ID, "alice", ""); w.Code != http.StatusNoContent {
		t.Fatalf("disconnect: got %d %s", w.Code, w.Body.String())
	}
	if _, err := e.oauth.Authenticate(context.Background(), tokens.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("切断の後の Authenticate = %v", err)
	}
}

func TestOAuth_DisableUserRevokesConnections(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	_, tokens := e.connect(t)

	if w := request(e.router, http.MethodPost, "/api/system/disabled-users", "admin", `{"email":"alice@example.com"}`); w.Code != http.StatusCreated {
		t.Fatalf("disable: got %d %s", w.Code, w.Body.String())
	}
	if _, err := e.oauth.Authenticate(context.Background(), tokens.AccessToken); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("無効にした後の Authenticate = %v", err)
	}
	// 無効の間は REST も使えないので、有効に戻してから接続が消えていることを確かめる。
	if w := request(e.router, http.MethodGet, "/api/me/oauth-connections", "alice", ""); w.Code != http.StatusForbidden || errorCode(t, w) != "account_disabled" {
		t.Errorf("disabled list: got %d %s", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, "/api/system/disabled-users/"+e.alice.ID.String(), "admin", ""); w.Code != http.StatusNoContent {
		t.Fatalf("enable: got %d %s", w.Code, w.Body.String())
	}
	w := request(e.router, http.MethodGet, "/api/me/oauth-connections", "alice", "")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("connections after disable: got %d %s", w.Code, w.Body.String())
	}
}

// 承認画面の申請: 別の人がすでに承認した申請・期限切れの申請は、取得・承認・拒否のどれも 404。
func TestOAuthREST_ProcessedOrExpiredRequest(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	clientID := e.registerClient(t)
	wantGone := func(name, requestID string) {
		t.Helper()
		for _, c := range []struct{ method, path string }{
			{http.MethodGet, "/api/oauth/requests/" + requestID},
			{http.MethodPost, "/api/oauth/requests/" + requestID + "/approve"},
			{http.MethodPost, "/api/oauth/requests/" + requestID + "/deny"},
		} {
			if w := request(e.router, c.method, c.path, "admin", ""); w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
				t.Errorf("%s: %s %s: got %d %s", name, c.method, c.path, w.Code, w.Body.String())
			}
		}
	}

	approved := e.authorize(t, clientID)
	e.approve(t, "alice", approved)
	wantGone("approved by alice", approved)

	expired := e.authorize(t, clientID)
	*e.now = e.now.Add(10*time.Minute + time.Second)
	wantGone("expired", expired)
}

// 登録の本文は 16 KiB まで。超えれば invalid_client_metadata で、クライアントの行を作らない。
func TestRegister_BodyLimit(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	// 読み捨てる項目で膨らませた、大きさのほかは正しい登録。
	body := `{"client_name":"x","redirect_uris":["http://127.0.0.1/cb"],"software_statement":"` + strings.Repeat("a", 17<<10) + `"}`
	w := request(e.mcp, http.MethodPost, "/oauth/register", "", body)
	if w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_client_metadata" {
		t.Errorf("got %d %s", w.Code, w.Body.String())
	}
	var n int64
	if err := e.gdb.Table("oauth_clients").Count(&n).Error; err != nil || n != 0 {
		t.Errorf("oauth_clients = %d, %v", n, err)
	}
}

// 承認画面の申請には戻り先の種類(claude.ai なら claude、loopback なら local)が付く。
func TestOAuthRequestAPI_Destination(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	for _, tc := range []struct{ redirect, want string }{
		{oauth.ClaudeCallback, "claude"},
		{oauthRedirect, "local"},
	} {
		w := request(e.mcp, http.MethodPost, "/oauth/register", "", `{"client_name":"Claude","redirect_uris":["`+tc.redirect+`"]}`)
		if w.Code != http.StatusCreated {
			t.Fatalf("register: got %d %s", w.Code, w.Body.String())
		}
		clientID := jsonObject(t, w)["client_id"].(string)
		w = request(e.mcp, http.MethodGet, authorizeQuery(clientID, map[string]string{"redirect_uri": tc.redirect}), "", "")
		loc, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || err != nil || loc.Path != "/oauth/consent" {
			t.Fatalf("authorize: got %d Location=%q", w.Code, w.Header().Get("Location"))
		}
		w = request(e.router, http.MethodGet, "/api/oauth/requests/"+loc.Query().Get("request"), "alice", "")
		if w.Code != http.StatusOK || jsonObject(t, w)["destination"] != tc.want {
			t.Errorf("%s: got %d %s", tc.want, w.Code, w.Body.String())
		}
	}
}

// トークンの要求の resource が違えば 400 の invalid_target。コードは消費しない。
func TestOAuthToken_InvalidTarget(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	clientID := e.registerClient(t)
	code := e.approve(t, "alice", e.authorize(t, clientID))
	form := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code},
		"code_verifier": {pkceVerifier}, "redirect_uri": {oauthRedirect}, "resource": {oauthMCPURL + "/mcp2"},
	}
	w := postForm(e.mcp, "/oauth/token", form)
	if w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_target" || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("code: got %d %s", w.Code, w.Body.String())
	}
	form.Set("resource", "https://RELAYDESK.example/mcp/")
	tokens := decodeToken(t, postForm(e.mcp, "/oauth/token", form))

	refresh := url.Values{
		"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {tokens.RefreshToken},
		"resource": {"https://other.example/mcp"},
	}
	if w := postForm(e.mcp, "/oauth/token", refresh); w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_target" {
		t.Errorf("refresh: got %d %s", w.Code, w.Body.String())
	}
	refresh.Set("resource", oauthMCPURL+"/mcp")
	tokens = decodeToken(t, postForm(e.mcp, "/oauth/token", refresh))

	// resource が 2 つ以上なら、どちらも受け付けるリソースでも invalid_target。リフレッシュトークンは消費しない。
	refresh.Set("refresh_token", tokens.RefreshToken)
	refresh["resource"] = []string{oauthMCPURL + "/mcp", oauthMCPURL + "/mcp"}
	if w := postForm(e.mcp, "/oauth/token", refresh); w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_target" {
		t.Errorf("refresh with two resources: got %d %s", w.Code, w.Body.String())
	}
	refresh["resource"] = nil
	decodeToken(t, postForm(e.mcp, "/oauth/token", refresh))
	// コードも消費しない。
	code = e.approve(t, "alice", e.authorize(t, clientID))
	form.Set("code", code)
	form["resource"] = []string{oauthMCPURL + "/mcp", "https://other.example/mcp"}
	if w := postForm(e.mcp, "/oauth/token", form); w.Code != http.StatusBadRequest || oauthErrorCode(t, w) != "invalid_target" {
		t.Errorf("code with two resources: got %d %s", w.Code, w.Body.String())
	}
	form["resource"] = nil
	decodeToken(t, postForm(e.mcp, "/oauth/token", form))
}

// resource が 2 つ以上でも、エラーの優先は resource が 1 つのときと同じ(要求の形 → クライアント → resource)。
func TestOAuthToken_MultipleResourcesErrorOrder(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	clientID := e.registerClient(t)
	two := []string{oauthMCPURL + "/mcp", oauthMCPURL + "/mcp"}
	for _, tc := range []struct {
		name   string
		form   url.Values
		status int
		want   string
	}{
		{"unknown client", url.Values{
			"grant_type": {"authorization_code"}, "client_id": {"0193b9a0-0000-7000-8000-000000000000"}, "code": {"rdk_ac_x"},
			"code_verifier": {pkceVerifier}, "redirect_uri": {oauthRedirect},
		}, http.StatusUnauthorized, "invalid_client"},
		{"malformed client", url.Values{
			"grant_type": {"refresh_token"}, "client_id": {"nope"}, "refresh_token": {"rdk_rt_x"},
		}, http.StatusUnauthorized, "invalid_client"},
		{"unsupported grant", url.Values{"grant_type": {"password"}, "client_id": {clientID}}, http.StatusBadRequest, "unsupported_grant_type"},
		{"missing code", url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}}, http.StatusBadRequest, "invalid_request"},
	} {
		tc.form["resource"] = two
		if w := postForm(e.mcp, "/oauth/token", tc.form); w.Code != tc.status || oauthErrorCode(t, w) != tc.want {
			t.Errorf("%s: got %d %s, want %d %s", tc.name, w.Code, w.Body.String(), tc.status, tc.want)
		}
	}
}

// 認可の要求の resource が 2 つ以上なら、検証した戻り先へ invalid_target を返す。
func TestOAuthAuthorize_MultipleResources(t *testing.T) {
	e := newOAuthEnv(t, oauthMCPURL)
	clientID := e.registerClient(t)
	path := authorizeQuery(clientID, nil) + "&" + url.Values{"resource": {oauthMCPURL + "/mcp"}}.Encode()
	w := request(e.mcp, http.MethodGet, path, "", "")
	loc, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || err != nil || loc.Host != "127.0.0.1:5555" || loc.Query().Get("error") != "invalid_target" || loc.Query().Get("state") != "st-1" {
		t.Errorf("got %d Location=%q", w.Code, w.Header().Get("Location"))
	}
}
