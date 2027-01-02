package workspace

import (
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// Member はワークスペースに属する行為者(人・エージェント)とそのロール。ServiceAccount は人の利用者のうち
// サービスアカウントであることの印、Automation はそのうち自動化のもの(手で変えられない)の印で、どちらも読み出し時に
// 埋める(エージェントは常に偽)。
type Member struct {
	Principal      principal.Principal
	DisplayName    user.DisplayName
	Role           access.WorkspaceRole
	ServiceAccount bool
	Automation     bool
}

// IsServiceAccount はサービスアカウントのメンバーかを返す。
func (m Member) IsServiceAccount() bool {
	return m.ServiceAccount
}

// IsAutomation は自動化のサービスアカウントのメンバーかを返す。
func (m Member) IsAutomation() bool {
	return m.Automation
}
