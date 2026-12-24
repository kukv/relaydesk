package appgithub

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// APIFor は非公開の apiFor をテストから呼ぶためのもの。
func (s *Service) APIFor(ctx context.Context, ws workspace.ID) (API, github.App, error) {
	return s.apiFor(ctx, ws)
}

// SetAuthorCheckTimeout は作者を確かめる期限を d に縮め、元に戻す関数を返す。
func SetAuthorCheckTimeout(d time.Duration) func() {
	old := authorCheckTimeout
	authorCheckTimeout = d
	return func() { authorCheckTimeout = old }
}
