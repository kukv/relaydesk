package workspace

import (
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// Member はワークスペースに属する行為者(人・エージェント)とそのロール。
type Member struct {
	Principal   principal.Principal
	DisplayName user.DisplayName
	Role        access.WorkspaceRole
}
