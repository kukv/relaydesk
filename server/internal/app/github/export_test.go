package appgithub

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// APIFor は非公開の apiFor をテストから呼ぶためのもの。
func (s *Service) APIFor(ctx context.Context, ws workspace.ID) (API, github.App, error) {
	return s.apiFor(ctx, ws)
}
