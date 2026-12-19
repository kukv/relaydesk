package workspace

import (
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// Member はワークスペースに属する行為者(人・エージェント)とそのロール。ServiceAccount は人の利用者のうち
// サービスアカウントであることの印で、読み出し時に利用者から埋める(エージェントは常に偽)。
type Member struct {
	Principal      principal.Principal
	DisplayName    user.DisplayName
	Role           access.WorkspaceRole
	ServiceAccount bool
}

// IsServiceAccount はサービスアカウントのメンバーかを返す。
func (m Member) IsServiceAccount() bool {
	return m.ServiceAccount
}
