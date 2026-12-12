package appgithub

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// APIFor と APIForRegistration は、まだ呼び出し元の無い非公開のメソッドをテストから呼ぶためのもの。
func (s *Service) APIFor(ctx context.Context, ws workspace.ID) (API, github.App, error) {
	return s.apiFor(ctx, ws)
}

func (s *Service) APIForRegistration(ctx context.Context, id github.AppRegistrationID) (API, github.App, error) {
	return s.apiForRegistration(ctx, id)
}
