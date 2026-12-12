package main

import (
	"context"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/githubapi"
)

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
