package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/githubapi"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

// githubIntegration は GitHub 連携の App のクライアントと、秘密を封じる箱を作る。連携が無効(PUBLIC_URL と
// SECRET_ENCRYPTION_KEY が無い)なら、どちらも nil。
func githubIntegration(cfg config.GitHubConfig) (appgithub.Apps, appgithub.Sealer, error) {
	if !cfg.Integration() {
		return nil, nil, nil
	}
	box, err := secretbox.New(cfg.SecretKey)
	if err != nil {
		return nil, nil, fmt.Errorf("create secret box: %w", err)
	}
	apps := githubapi.NewApps(githubapi.Endpoints{APIURL: cfg.APIURL, WebURL: cfg.WebURL}, &http.Client{Timeout: 30 * time.Second}, time.Now)
	return githubAppsAdapter{apps: apps}, box, nil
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

func (a githubAppsAdapter) Inspect(ctx context.Context, appID int64, privateKeyPEM string) (github.App, github.AppGrants, error) {
	return a.apps.Inspect(ctx, appID, privateKeyPEM)
}

func (a githubAppsAdapter) SetWebhook(ctx context.Context, appID int64, privateKeyPEM string, url, secret string) error {
	return a.apps.SetWebhook(ctx, appID, privateKeyPEM, url, secret)
}

// newAgentService はエージェントの Service を d(Enabled 以外)で組む。Anthropic の WIF の設定(ルール ID と組織 ID)が
// 無ければ無効になる。
func newAgentService(cfg config.AnthropicConfig, d appagent.Deps) *appagent.Service {
	d.Enabled = cfg.Enabled()
	return appagent.NewService(d)
}

// agentDispatcher はタスクの Service とコメントの Service の両方に渡す Dispatcher。
type agentDispatcher interface {
	apptask.AgentDispatcher
	appcomment.AgentDispatcher
}

// mentionDispatcher はタスクとコメントのメンションで run を立てる Dispatcher を返す。Anthropic の WIF の設定(ルール ID と
// 組織 ID)が無ければ nil を返し、既にあるエージェントをメンションしても run を立てない。
func mentionDispatcher(cfg config.AnthropicConfig, d appagentrun.DispatcherDeps) agentDispatcher {
	if !cfg.Enabled() {
		// 型つきの nil の *Dispatcher を interface に入れて返さない。
		return nil
	}
	return appagentrun.NewDispatcher(d)
}

// issueReader はタスクの Service に渡す Issue の読み取り。GitHub の Service はタスクの Service を使って作るので、作った
// 後で svc を入れる(配線の循環を断つ)。リクエストを受ける前に入れ終える。
type issueReader struct{ svc *appgithub.Service }

func (r *issueReader) OpenIssues(ctx context.Context, ws workspace.ID, w project.WorkRepository) ([]github.IssueObservation, error) {
	return r.svc.OpenIssues(ctx, ws, w)
}

func (r *issueReader) Issue(ctx context.Context, ws workspace.ID, w project.WorkRepository, number int) (github.IssueObservation, error) {
	return r.svc.Issue(ctx, ws, w, number)
}

var _ apptask.IssueReader = (*issueReader)(nil)
