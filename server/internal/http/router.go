package httpapi

import (
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// RouterDeps はルータの組み立てに必要な依存。
type RouterDeps struct {
	API    api.ServerInterface
	Auth   gin.HandlerFunc
	Events gin.HandlerFunc
	// GitHubWebhook は GitHub の Webhook を受けるハンドラ。nil(GitHub 連携が無効)なら経路を登録せず 404 になる。
	GitHubWebhook gin.HandlerFunc
	SPA           fs.FS // dist のルート
	PublicConfig  PublicConfig
}

// PublicConfig は SPA が起動時に取得する公開設定(/config.json)。
type PublicConfig struct {
	Issuer                string `json:"issuer"`
	ClientID              string `json:"clientId"`
	RedirectURI           string `json:"redirectUri"`
	PostLogoutRedirectURI string `json:"postLogoutRedirectUri"`
	Scope                 string `json:"scope"`
	// MCPURL は Claude などに登録する MCP の口の URL(MCP_URL + "/mcp")。MCP_URL が無ければ空で、JSON に出さない。
	// 出さなければ SPA は接続中のアプリへの入口を出さない。
	MCPURL string `json:"mcpUrl,omitempty"`
}

// NewRouter は healthz・config.json・認証付き /api・SPA 配信を持つ Engine を返す。
func NewRouter(d RouterDeps) *gin.Engine {
	r := gin.New()
	// handler に渡る *gin.Context をリクエストの context に委譲させ、切断時に DB 呼び出しも止める。
	r.ContextWithFallback = true
	// AccessLog を外側に置き、panic を Recovery が 500 にした結果も記録する。
	r.Use(AccessLog(), gin.Recovery())

	r.GET("/healthz", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/config.json", func(c *gin.Context) {
		c.Header("Cache-Control", cacheNoCache)
		c.JSON(http.StatusOK, d.PublicConfig)
	})

	// Webhook は利用者のトークンでなく署名で確かめるので、認証の外に置く。
	if d.GitHubWebhook != nil {
		r.POST(webhookRoute, d.GitHubWebhook)
	}

	authed := r.Group("", limitAttachmentUpload(), d.Auth)
	api.RegisterHandlersWithOptions(authed, d.API, api.GinServerOptions{
		// パスパラメータの形式不正などをエラーレスポンスの形式に揃える。
		ErrorHandler: func(c *gin.Context, err error, _ int) {
			WriteError(c, fmt.Errorf("%w: %v", domain.ErrValidation, err))
		},
	})
	// SSE は 1 イベントごとに flush するため、生成コードを通さず gin の生ルートで登録する。
	authed.GET(eventsRoute, d.Events)

	r.NoRoute(func(c *gin.Context) {
		isAPI := strings.HasPrefix(c.Request.URL.Path, "/api/") || c.Request.URL.Path == "/api"
		isRead := c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead
		if isAPI || isMachineRoute(c.Request.URL.Path) || !isRead {
			c.JSON(http.StatusNotFound, api.Error{Code: api.ErrorCodeNotFound, Message: "not found"})
			return
		}
		serveSPA(c, d.SPA)
	})
	return r
}

// isMachineRoute は、SPA ではなくクライアント(MCP・OAuth)が読む経路かを返す。これらの口は mcp モードだけが持つので、
// server に来たとき(MCP_URL の名前を取り違えた、知らない well-known など)に HTML を返すと、クライアントが JSON として
// 読めずに戸惑う。そのため 404 にする。承認画面(/oauth/consent)は SPA の経路。
func isMachineRoute(p string) bool {
	switch {
	case p == consentRoute:
		return false
	case strings.HasPrefix(p, "/oauth/"), strings.HasPrefix(p, "/.well-known/"):
		return true
	default:
		return p == "/mcp" || strings.HasPrefix(p, "/mcp/")
	}
}

// attachmentUploadRoute は添付のアップロードの経路(gin のパターン)。
const attachmentUploadRoute = "/api/workspaces/:workspaceId/tasks/:taskId/attachments"

// multipartOverhead は添付のアップロードの本文のうち、ファイルの中身でない部分(multipart の境界と見出し)に許す大きさ。
const multipartOverhead = 64 << 10

// limitAttachmentUpload は添付のアップロードの本文を、ファイルの上限に multipartOverhead を足した大きさまでに絞る。
// 生成コードが handler より前に multipart を読み始めるので、gin のミドルウェアで掛ける。
func limitAttachmentUpload() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodPost && c.FullPath() == attachmentUploadRoute {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, attachment.MaxBytes+multipartOverhead)
		}
		c.Next()
	}
}

const (
	// Vite のビルド成果物(/assets/*)はファイル名にハッシュを含むので永続キャッシュしてよい。
	cacheImmutable = "public, max-age=31536000, immutable"
	// index.html と config.json は毎回再検証させ、デプロイ後に古いアセットを参照させない。
	cacheNoCache = "no-cache"
)

func serveSPA(c *gin.Context, spa fs.FS) {
	name := strings.TrimPrefix(path.Clean(c.Request.URL.Path), "/")
	isAsset := strings.HasPrefix(name, "assets/")
	if name != "" && name != "index.html" {
		if st, err := fs.Stat(spa, name); err == nil && !st.IsDir() {
			if isAsset {
				c.Header("Cache-Control", cacheImmutable)
			}
			c.FileFromFS(name, http.FS(spa))
			return
		}
	}
	// 存在しないアセットに index.html を返すと、古い HTML が参照する JS が HTML として解釈されてしまう。
	if isAsset {
		c.String(http.StatusNotFound, "404 page not found")
		return
	}
	index, err := fs.ReadFile(spa, "index.html")
	if err != nil {
		c.String(http.StatusNotFound, "404 page not found")
		return
	}
	c.Header("Cache-Control", cacheNoCache)
	// 承認画面を他のサイトの iframe に埋め込ませない(クリックジャッキング対策)
	c.Header("X-Frame-Options", "DENY")
	c.Header("Content-Security-Policy", "frame-ancestors 'none'")
	// FileFromFS は index.html を "./" へリダイレクトするため直接書く。
	c.Data(http.StatusOK, "text/html; charset=utf-8", index)
}
