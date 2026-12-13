package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/githubapi"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

// githubIntegration は GitHub 連携の App のクライアントと、秘密を封じる箱を作る。連携が無効(PUBLIC_URL と
// SECRET_ENCRYPTION_KEY が無い)なら、どちらも nil。
func githubIntegration(cfg config.GitHubConfig) (appgithub.Apps, appgithub.Sealer, error) {
	if !cfg.Integration() {
		return nil, nil, nil
	}
	box, err := secretBox(cfg)
	if err != nil {
		return nil, nil, err
	}
	apps := githubapi.NewApps(githubapi.Endpoints{APIURL: cfg.APIURL, WebURL: cfg.WebURL}, &http.Client{Timeout: 30 * time.Second}, time.Now)
	return githubAppsAdapter{apps: apps}, box, nil
}

// secretBox は秘密を封じる箱を作る。鍵が無ければ nil, nil。
// 戻り値を interface に入れる側は、nil のときに型つきの nil(*secretbox.Box)ではなく、型なしの nil を渡すこと。
func secretBox(cfg config.GitHubConfig) (*secretbox.Box, error) {
	if !cfg.Secrets() {
		return nil, nil
	}
	box, err := secretbox.New(cfg.SecretKey)
	if err != nil {
		return nil, fmt.Errorf("create secret box: %w", err)
	}
	return box, nil
}

// githubAppsAdapter は infra の githubapi.Apps を appgithub.Apps に合わせる(クライアントを API に、秘密を AppSecrets に写す)。
type githubAppsAdapter struct {
	apps *githubapi.Apps
}

var _ appgithub.Apps = githubAppsAdapter{}

func (a githubAppsAdapter) ForApp(app github.App, privateKeyPEM string) (appgithub.API, error) {
	c, err := a.apps.ForApp(app, privateKeyPEM)
	if err != nil {
		// 型つきの nil の *Client を interface に入れて返さない。
		return nil, err
	}
	return c, nil
}

func (a githubAppsAdapter) Forget(id github.AppRegistrationID) { a.apps.Forget(id) }

func (a githubAppsAdapter) ConvertManifest(ctx context.Context, code string) (github.App, appgithub.AppSecrets, error) {
	app, s, err := a.apps.ConvertManifest(ctx, code)
	if err != nil {
		return github.App{}, appgithub.AppSecrets{}, err
	}
	return app, appgithub.AppSecrets{ClientSecret: s.ClientSecret, PrivateKey: s.PrivateKey, WebhookSecret: s.WebhookSecret}, nil
}

// newAgentService はエージェントの Service を組む。SECRET_ENCRYPTION_KEY が無ければ Sealer は nil で、無効になる。
// 鍵が無いときは、型つきの nil(*secretbox.Box)ではなく型なしの nil を Sealer に渡す。
func newAgentService(cfg config.GitHubConfig, repo appagent.Repository, workspaces appagent.WorkspaceLocker, scopes appagent.Scoper,
	tx app.TxRunner, hooks []appworkspace.MemberRemovedHook,
) (*appagent.Service, error) {
	box, err := secretBox(cfg)
	if err != nil {
		return nil, err
	}
	var sealer appagent.Sealer
	if box != nil {
		sealer = box
	}
	return appagent.NewService(appagent.Deps{Agents: repo, Workspaces: workspaces, Scoper: scopes, Sealer: sealer, Tx: tx, Hooks: hooks}), nil
}
