package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/http/api"
)

// MCPDeps は mcp モードのルータの組み立てに必要な依存。
type MCPDeps struct {
	// OAuth は MCP のクライアント向けの OAuth の口(メタデータ・登録・認可・トークン・取り消し)。
	OAuth *OAuthEndpoints
	// MCP は MCP の口(/mcp。Bearer のアクセストークンを自前で確かめる)。
	MCP http.Handler
}

// NewMCPRouter は mcp モードの Engine を返す。持つのは healthz と MCP・OAuth の口だけで、/api・/webhooks・SPA・
// config.json は持たない(ほかは JSON の 404)。どの口も利用者の JWT の認証の外にある(OAuth の口はトークン無しで
// 呼ばれ、/mcp はアクセストークンを自分で確かめる)。本文の上限は口ごとに handler が掛け、読み取りの期限はここで掛ける。
func NewMCPRouter(d MCPDeps) *gin.Engine {
	r := gin.New()
	r.ContextWithFallback = true
	r.Use(AccessLog(), gin.Recovery(), bodyReadDeadline())

	r.GET("/healthz", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	d.OAuth.routes(r)
	r.Any("/mcp", gin.WrapH(d.MCP))

	r.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, api.Error{Code: api.ErrorCodeNotFound, Message: "not found"})
	})
	return r
}
