package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	appoauth "github.com/kukv/relaydesk/server/internal/app/oauth"
	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/config"
	httpapi "github.com/kukv/relaydesk/server/internal/http"
	"github.com/kukv/relaydesk/server/internal/http/mcpapi"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/eventbus"
)

// mcpServer は mcp モードの HTTP の口(MCP と OAuth)と、道具が呼ぶサービス。
type mcpServer struct {
	core
	oauth  *appoauth.Service
	router *gin.Engine
}

// newMCPServer は mcp モードを配線する。道具が呼ぶサービスは worker・agent と同じ newCore で組む(フックが server と
// 同じなので、MCP から書いたタスク・コメントも通知・送信箱・SSE の合図・メンションの run が REST と同じに動く)。
// GitHub 連携と添付のストレージは渡さない(添付に触るのはタスクの削除だけで、MCP には削除の道具が無い)。紐づいた
// プルリクエストは、GitHub 連携が無効のときと同じく無いものとして返る。
func newMCPServer(gdb *gorm.DB, events app.Publisher, mcpURL, publicURL string) *mcpServer {
	c := newCore(gdb, events, nil, nil)
	userRepo := db.NewUserRepository(gdb)
	oauthService := appoauth.NewService(db.NewOAuthRepository(gdb), userRepo, c.tx, httpapi.MCPResource(mcpURL), time.Now, rand.Reader)
	// 利用者は IdP から登録しない(アクセストークンの利用者を読むだけ)ので、最初のシステム管理者の subject は渡さない。
	users := appuser.NewService(userRepo, c.tx, nil, oauthService.RevokeAllForUser)
	// Apps が nil なので、紐づいたプルリクエストの読み取りは ErrNotFound になる(道具は無いものとして返す)。
	pullRequests := appgithub.NewService(appgithub.Deps{
		Repo: c.githubRepo, Scopes: c.workspaces, Projects: c.projects, Tasks: c.tasks, Tx: c.tx, Events: events, Now: time.Now,
	})
	// MCP の道具は、アクセストークンの利用者本人として app のサービスを呼ぶ。
	handler := mcpapi.NewHandler(mcpapi.Deps{
		Tokens: oauthService, Users: users, Workspaces: c.workspaces, Projects: c.projects,
		Statuses: appstatus.NewService(c.statusRepo, c.workspaces, c.wsRepo, c.tx),
		Labels:   applabel.NewService(c.labelRepo, c.workspaces, c.wsRepo, c.tx),
		Tasks:    c.tasks, Comments: c.comments,
		Search:              appsearch.NewService(db.NewSearchRepository(gdb), c.workspaces),
		PullRequests:        pullRequests,
		ResourceMetadataURL: httpapi.ProtectedResourceMetadataURL(mcpURL),
	})
	router := httpapi.NewMCPRouter(httpapi.MCPDeps{
		OAuth: httpapi.NewOAuthEndpoints(oauthService, mcpURL, publicURL, time.Now),
		MCP:   handler,
	})
	return &mcpServer{core: c, oauth: oauthService, router: router}
}

// runMCP は MCP と OAuth の口を、シグナルまで動かす。DDL の権限を持たないので migrate は流さない(表は server が作る)。
// SSE の合図を EVENT_BUS_URL の NATS で運ぶので、つながらないときは起動しない。
func runMCP(ctx context.Context, cfg config.MCPModeConfig) error {
	gdb, err := db.Open(cfg.DatabaseURL, db.WithoutMigrate())
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer closeDB(gdb)
	bus, err := eventbus.Open(cfg.EventBusURL)
	if err != nil {
		return fmt.Errorf("open event bus: %w", err)
	}
	defer closeEventBus(bus)
	// SSE の合図は送るだけで、手元に購読は無い(Start しない)。
	s := newMCPServer(gdb, eventbus.NewRelay(bus, nil), cfg.MCPURL, cfg.PublicURL)

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: s.router, ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", srv.Addr, "mode", "mcp")
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
