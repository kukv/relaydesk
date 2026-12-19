package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// consentRoute は SPA の承認画面の経路。mcp モードの /oauth/authorize は申請を保存して、PUBLIC_URL のここへ送る。
const consentRoute = "/oauth/consent"

// oauthMaxBytes は認証の外の OAuth の口(トークン・取り消し)で読む本文の上限。
const oauthMaxBytes = 64 << 10

// registerMaxBytes は動的クライアント登録で読む本文の上限。誰でも登録できるので、ほかの口より絞る。
const registerMaxBytes = 16 << 10

// MCPResource は MCP の口の URL(OAuth の resource)を返す。メタデータと認可のリクエストの検証で同じ値を使うため、
// どちらもここで組み立てる。mcpURL(MCP_URL)の末尾の / は落とす。
func MCPResource(mcpURL string) string {
	return strings.TrimRight(mcpURL, "/") + "/mcp"
}

// ProtectedResourceMetadataURL は保護されたリソース(/mcp)のメタデータの URL を返す。/mcp が 401 で返す
// WWW-Authenticate の resource_metadata に使う。mcpURL(MCP_URL)の末尾の / は落とす。
func ProtectedResourceMetadataURL(mcpURL string) string {
	return strings.TrimRight(mcpURL, "/") + "/.well-known/oauth-protected-resource"
}

// OAuthServer は認証の外の OAuth の口が使うユースケース(appoauth.Service が満たす)。
type OAuthServer interface {
	RegisterClient(ctx context.Context, name string, redirectURIs []string) (oauth.Client, error)
	StartAuthorization(ctx context.Context, p oauth.AuthorizeParams) (oauth.RequestID, error)
	ExchangeCode(ctx context.Context, clientID, code, verifier, redirectURI, resource string) (oauth.TokenPair, error)
	Refresh(ctx context.Context, clientID, refreshToken, resource string) (oauth.TokenPair, error)
	Revoke(ctx context.Context, token, clientID string) error
}

// OAuthManager は承認・接続の REST が使うユースケース(appoauth.Service が満たす)。
type OAuthManager interface {
	GetRequest(ctx context.Context, actor user.ID, id oauth.RequestID) (oauth.RequestView, error)
	Approve(ctx context.Context, actor user.ID, id oauth.RequestID) (string, error)
	Deny(ctx context.Context, actor user.ID, id oauth.RequestID) (string, error)
	ListConnections(ctx context.Context, actor user.ID) ([]oauth.ConnectionView, error)
	Disconnect(ctx context.Context, actor user.ID, id oauth.ConnectionID) error
}

// OAuthEndpoints は MCP のクライアント向けの OAuth の口(メタデータ・登録・認可・トークン・取り消し)。mcp モードの
// ルータに、利用者の認証の外に置く。エラーは RFC 6749 §5.2 の形({error, error_description})で返し、{code, message} の
// WriteError は使わない。
type OAuthEndpoints struct {
	svc    OAuthServer
	issuer string
	// consent は SPA の承認画面の URL(PUBLIC_URL + /oauth/consent)。
	consent string
	now     func() time.Time
}

// NewOAuthEndpoints は mcpURL(MCP_URL)を発行者とし、認可の申請を publicURL(PUBLIC_URL)の承認画面へ送る OAuth の口を
// 作る。どちらも末尾の / は落とす。
func NewOAuthEndpoints(svc OAuthServer, mcpURL, publicURL string, now func() time.Time) *OAuthEndpoints {
	return &OAuthEndpoints{
		svc: svc, issuer: strings.TrimRight(mcpURL, "/"), consent: strings.TrimRight(publicURL, "/") + consentRoute, now: now,
	}
}

func (o *OAuthEndpoints) routes(r *gin.Engine) {
	r.GET("/.well-known/oauth-protected-resource", o.protectedResource)
	// RFC 9728 §3.1: resource の path を後ろに付けた場所でも引ける。
	r.GET("/.well-known/oauth-protected-resource/mcp", o.protectedResource)
	r.GET("/.well-known/oauth-authorization-server", o.authorizationServer)
	r.POST("/oauth/register", o.register)
	r.GET("/oauth/authorize", o.authorize)
	r.POST("/oauth/token", o.token)
	r.POST("/oauth/revoke", o.revoke)
}

// protectedResource は保護されたリソース(/mcp)のメタデータ(RFC 9728)。
func (o *OAuthEndpoints) protectedResource(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"resource":                 MCPResource(o.issuer),
		"authorization_servers":    []string{o.issuer},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{"mcp"},
	})
}

// authorizationServer は認可サーバのメタデータ(RFC 8414)。
func (o *OAuthEndpoints) authorizationServer(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"issuer":                                     o.issuer,
		"authorization_endpoint":                     o.issuer + "/oauth/authorize",
		"token_endpoint":                             o.issuer + "/oauth/token",
		"registration_endpoint":                      o.issuer + "/oauth/register",
		"revocation_endpoint":                        o.issuer + "/oauth/revoke",
		"response_types_supported":                   []string{"code"},
		"grant_types_supported":                      []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":           []string{"S256"},
		"token_endpoint_auth_methods_supported":      []string{"none"},
		"revocation_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                           []string{"mcp"},
	})
}

type oauthError struct {
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

// oauthFail は RFC 6749 §5.2 の形のエラーを書く。description に入力やトークンを入れないこと。
func oauthFail(c *gin.Context, status int, code, description string) {
	c.Header("Cache-Control", "no-store")
	c.AbortWithStatusJSON(status, oauthError{Error: code, Description: description})
}

// oauthInternal は原因をログにだけ残して 500 の server_error を返す。err にトークン・コードは含まれない。
func oauthInternal(c *gin.Context, what string, err error) {
	slog.ErrorContext(c.Request.Context(), "oauth internal error", "op", what, "error", err)
	oauthFail(c, http.StatusInternalServerError, "server_error", internalMessage)
}

type registerRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// register は動的クライアント登録(RFC 7591)。公開クライアントだけを受け、client_secret は発行しない。grant_types などの
// ほかの項目は読み捨て、受け付ける値を応答で返す(§3.2.1)。
func (o *OAuthEndpoints) register(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, registerMaxBytes)
	var req registerRequest
	if err := json.NewDecoder(c.Request.Body).Decode(&req); err != nil {
		oauthFail(c, http.StatusBadRequest, "invalid_client_metadata", "request body must be a JSON object")
		return
	}
	if req.TokenEndpointAuthMethod != "" && req.TokenEndpointAuthMethod != "none" {
		oauthFail(c, http.StatusBadRequest, "invalid_client_metadata", "token_endpoint_auth_method must be none")
		return
	}
	client, err := o.svc.RegisterClient(c.Request.Context(), req.ClientName, req.RedirectURIs)
	if errors.Is(err, domain.ErrValidation) {
		oauthFail(c, http.StatusBadRequest, "invalid_client_metadata", err.Error())
		return
	}
	if err != nil {
		oauthInternal(c, "register", err)
		return
	}
	uris := make([]string, 0, len(client.RedirectURIs))
	for _, u := range client.RedirectURIs {
		uris = append(uris, u.String())
	}
	resp := gin.H{
		"client_id":                  client.ID.String(),
		"redirect_uris":              uris,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"client_id_issued_at":        o.now().Unix(),
	}
	// client_name は任意。登録した値だけを返す(名前が無ければ載せない)。
	if name := client.Name.String(); name != "" {
		resp["client_name"] = name
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, resp)
}

// 認可のリクエストが受け付けられないときに出す画面。入力を埋め込まない(XSS を避ける)。
const (
	authorizeInvalidPage = `<!DOCTYPE html><html lang="ja"><head><meta charset="utf-8"><title>relaydesk</title></head>` +
		`<body><p>この接続の依頼は正しくありません。接続しようとしたアプリからやり直してください。</p></body></html>`
	authorizeFailedPage = `<!DOCTYPE html><html lang="ja"><head><meta charset="utf-8"><title>relaydesk</title></head>` +
		`<body><p>接続の依頼を処理できませんでした。しばらくしてからやり直してください。</p></body></html>`
)

func authorizePage(c *gin.Context, status int, page string) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'")
	c.Data(status, "text/html; charset=utf-8", []byte(page))
	c.Abort()
}

// authorize は認可のリクエストを検証して申請を保存し、SPA(PUBLIC_URL)の承認画面へ送る。client_id・redirect_uri が不正なら
// 戻り先へ飛ばさず 400 の画面にする(オープンリダイレクトにしない)。それ以外の不正は、検証済みの戻り先へ error を返す。
func (o *OAuthEndpoints) authorize(c *gin.Context) {
	id, err := o.svc.StartAuthorization(c.Request.Context(), oauth.AuthorizeParams{
		ClientID:            c.Query("client_id"),
		RedirectURI:         c.Query("redirect_uri"),
		ResponseType:        c.Query("response_type"),
		CodeChallenge:       c.Query("code_challenge"),
		CodeChallengeMethod: c.Query("code_challenge_method"),
		State:               c.Query("state"),
		Resources:           c.QueryArray("resource"),
	})
	var authErr oauth.AuthorizeError
	switch {
	case err == nil:
		c.Header("Cache-Control", "no-store")
		c.Redirect(http.StatusFound, o.consent+"?"+url.Values{"request": {id.String()}}.Encode())
	case errors.As(err, &authErr):
		c.Header("Cache-Control", "no-store")
		c.Redirect(http.StatusFound, authErr.Location())
	case errors.Is(err, domain.ErrValidation):
		// ErrInvalidRedirect を含む。戻り先が確かめられていないので、どれも飛ばさない。
		authorizePage(c, http.StatusBadRequest, authorizeInvalidPage)
	default:
		slog.ErrorContext(c.Request.Context(), "oauth internal error", "op", "authorize", "error", err)
		authorizePage(c, http.StatusInternalServerError, authorizeFailedPage)
	}
}

// token はトークンのエンドポイント(authorization_code・refresh_token)。本文は application/x-www-form-urlencoded。
func (o *OAuthEndpoints) token(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, oauthMaxBytes)
	if err := c.Request.ParseForm(); err != nil {
		oauthFail(c, http.StatusBadRequest, "invalid_request", "request body must be application/x-www-form-urlencoded")
		return
	}
	form := c.Request.PostForm
	clientID := form.Get("client_id")
	if clientID == "" {
		oauthFail(c, http.StatusBadRequest, "invalid_request", "client_id is required")
		return
	}
	resource, err := oauth.SingleResource(form["resource"])
	if err != nil {
		oauthFail(c, http.StatusBadRequest, "invalid_target", "only one resource is supported")
		return
	}
	var pair oauth.TokenPair
	switch form.Get("grant_type") {
	case "authorization_code":
		code, verifier, redirectURI := form.Get("code"), form.Get("code_verifier"), form.Get("redirect_uri")
		if code == "" || verifier == "" || redirectURI == "" {
			oauthFail(c, http.StatusBadRequest, "invalid_request", "code, code_verifier and redirect_uri are required")
			return
		}
		pair, err = o.svc.ExchangeCode(c.Request.Context(), clientID, code, verifier, redirectURI, resource)
	case "refresh_token":
		refresh := form.Get("refresh_token")
		if refresh == "" {
			oauthFail(c, http.StatusBadRequest, "invalid_request", "refresh_token is required")
			return
		}
		pair, err = o.svc.Refresh(c.Request.Context(), clientID, refresh, resource)
	case "":
		oauthFail(c, http.StatusBadRequest, "invalid_request", "grant_type is required")
		return
	default:
		oauthFail(c, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
		return
	}
	switch {
	case err == nil:
	case errors.Is(err, oauth.ErrInvalidClient):
		oauthFail(c, http.StatusUnauthorized, "invalid_client", "unknown client_id")
		return
	case errors.Is(err, oauth.ErrInvalidGrant):
		oauthFail(c, http.StatusBadRequest, "invalid_grant", "the grant is invalid, expired, revoked, or was issued to another client")
		return
	case errors.Is(err, oauth.ErrInvalidTarget):
		oauthFail(c, http.StatusBadRequest, "invalid_target", "unknown resource")
		return
	case errors.Is(err, domain.ErrValidation):
		oauthFail(c, http.StatusBadRequest, "invalid_request", "invalid token request")
		return
	default:
		oauthInternal(c, "token", err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.JSON(http.StatusOK, gin.H{
		"access_token":  pair.AccessToken,
		"token_type":    "Bearer",
		"expires_in":    int64(pair.ExpiresIn / time.Second),
		"refresh_token": pair.RefreshToken,
		"scope":         "mcp",
	})
}

// revoke はトークンの取り消し(RFC 7009)。知らない・壊れたトークンでも 200 を返す。client_id が送られたら、その
// クライアントに発行したトークンだけを取り消す(違えば取り消さずに 200。公開クライアントなので認証はしない)。
func (o *OAuthEndpoints) revoke(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, oauthMaxBytes)
	if err := c.Request.ParseForm(); err != nil {
		oauthFail(c, http.StatusBadRequest, "invalid_request", "request body must be application/x-www-form-urlencoded")
		return
	}
	if err := o.svc.Revoke(c.Request.Context(), c.Request.PostForm.Get("token"), c.Request.PostForm.Get("client_id")); err != nil {
		oauthInternal(c, "revoke", err)
		return
	}
	c.Status(http.StatusOK)
}

// oauthEnabled は承認・接続の REST のユースケースを返す。server に MCP_URL が無く OAuth が無効なら ErrNotFound。
func (h *Handler) oauthEnabled() (OAuthManager, error) {
	if h.oauthApps == nil {
		return nil, fmt.Errorf("%w: oauth is disabled", domain.ErrNotFound)
	}
	return h.oauthApps, nil
}

func (h *Handler) GetOAuthRequest(ctx context.Context, req api.GetOAuthRequestRequestObject) (api.GetOAuthRequestResponseObject, error) {
	svc, err := h.oauthEnabled()
	if err != nil {
		return nil, err
	}
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := svc.GetRequest(ctx, actor.ID, oauth.RequestID(req.RequestId))
	if err != nil {
		return nil, err
	}
	return api.GetOAuthRequest200JSONResponse{
		Id: uuid.UUID(v.ID), ClientName: v.ClientName.Display(), RedirectHost: v.RedirectHost,
		Destination: api.OAuthRequestDestination(v.Destination),
	}, nil
}

func (h *Handler) ApproveOAuthRequest(ctx context.Context, req api.ApproveOAuthRequestRequestObject) (api.ApproveOAuthRequestResponseObject, error) {
	svc, err := h.oauthEnabled()
	if err != nil {
		return nil, err
	}
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	to, err := svc.Approve(ctx, actor.ID, oauth.RequestID(req.RequestId))
	if err != nil {
		return nil, err
	}
	return api.ApproveOAuthRequest200JSONResponse{RedirectTo: to}, nil
}

func (h *Handler) DenyOAuthRequest(ctx context.Context, req api.DenyOAuthRequestRequestObject) (api.DenyOAuthRequestResponseObject, error) {
	svc, err := h.oauthEnabled()
	if err != nil {
		return nil, err
	}
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	to, err := svc.Deny(ctx, actor.ID, oauth.RequestID(req.RequestId))
	if err != nil {
		return nil, err
	}
	return api.DenyOAuthRequest200JSONResponse{RedirectTo: to}, nil
}

func (h *Handler) ListOAuthConnections(ctx context.Context, _ api.ListOAuthConnectionsRequestObject) (api.ListOAuthConnectionsResponseObject, error) {
	svc, err := h.oauthEnabled()
	if err != nil {
		return nil, err
	}
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	conns, err := svc.ListConnections(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	out := make(api.ListOAuthConnections200JSONResponse, 0, len(conns))
	for _, v := range conns {
		a := api.OAuthConnection{Id: uuid.UUID(v.ID), ClientName: v.ClientName.Display(), ConnectedAt: v.ConnectedAt}
		if !v.LastUsedAt.IsZero() {
			used := v.LastUsedAt
			a.LastUsedAt = &used
		}
		out = append(out, a)
	}
	return out, nil
}

func (h *Handler) DeleteOAuthConnection(ctx context.Context, req api.DeleteOAuthConnectionRequestObject) (api.DeleteOAuthConnectionResponseObject, error) {
	svc, err := h.oauthEnabled()
	if err != nil {
		return nil, err
	}
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := svc.Disconnect(ctx, actor.ID, oauth.ConnectionID(req.ConnectionId)); err != nil {
		return nil, err
	}
	return api.DeleteOAuthConnection204Response{}, nil
}
