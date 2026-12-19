package project

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// AutofixSettings はプロジェクトの「Renovate の CI 失敗を自動で直す」設定。WorkRepo はこのプロジェクトの作業
// リポジトリ、Agent は直すエージェント、Contact は人に戻すときの連絡先の人。EnabledAt はオフからオンに変えた時刻で、
// これより前に落ちた CI は拾わない。オフにしても選んだ値は残す。
type AutofixSettings struct {
	ProjectID ID
	Enabled   bool
	WorkRepo  WorkRepositoryID
	Agent     agent.ID
	Contact   user.ID
	EnabledAt time.Time
}

// DefaultAutofixSettings はプロジェクト p のまだ保存していない設定(オフ)を返す。
func DefaultAutofixSettings(p ID) AutofixSettings {
	return AutofixSettings{ProjectID: p}
}

// Enable は作業リポジトリ repo・エージェント a・連絡先 contact でオンにしたコピーを返す。PermProjectManage が要る。
// オフからオンに変えたときだけ EnabledAt を now にし、オンのまま値を変えたときは変えない。
func (s AutofixSettings) Enable(ps access.ProjectScope, repo WorkRepositoryID, a agent.ID, contact user.ID, now time.Time) (AutofixSettings, error) {
	if err := s.requireManage(ps); err != nil {
		return AutofixSettings{}, err
	}
	if !s.Enabled {
		s.EnabledAt = now
	}
	s.Enabled, s.WorkRepo, s.Agent, s.Contact = true, repo, a, contact
	return s, nil
}

// Disable はオフにしたコピーを返す。PermProjectManage が要る。
func (s AutofixSettings) Disable(ps access.ProjectScope) (AutofixSettings, error) {
	if err := s.requireManage(ps); err != nil {
		return AutofixSettings{}, err
	}
	s.Enabled = false
	return s, nil
}

// IsEnabled はオンかを返す。
func (s AutofixSettings) IsEnabled() bool {
	return s.Enabled
}

// AutofixRefs は設定が指す先を確かめた結果。AgentVisible はエージェントがワークスペースにあり、プロジェクトを
// 見られるか。ContactCanWrite は連絡先がサービスアカウントでない人で、プロジェクトのタスクを書けるか。RepoHolder は
// 同じワークスペースで同じ GitHub のリポジトリをオンにしている設定(無ければゼロ値)。
type AutofixRefs struct {
	AgentVisible    bool
	ContactCanWrite bool
	RepoHolder      AutofixSettings
}

// CheckRefs はオンにする設定の参照先を確かめる。エージェントが見えない・連絡先が書けないなら ErrValidation、
// 同じ GitHub のリポジトリをほかのプロジェクトがオンにしていれば ErrConflict(1 つのリポジトリに 1 つ)。
func (s AutofixSettings) CheckRefs(r AutofixRefs) error {
	if !r.AgentVisible {
		return fmt.Errorf("%w: unknown agent", domain.ErrValidation)
	}
	if !r.ContactCanWrite {
		return fmt.Errorf("%w: the contact must be a user who can write tasks in the project", domain.ErrValidation)
	}
	if r.RepoHolder.IsEnabled() && r.RepoHolder.ProjectID != s.ProjectID {
		return fmt.Errorf("%w: another project already fixes this repository", domain.ErrConflict)
	}
	return nil
}

// AutofixWarning はオンの設定の参照先が使えなくなっていることの警告。
type AutofixWarning string

const (
	// AutofixWarningAgentNotVisible は選んだエージェントが消えた・プロジェクトを見られないこと。
	AutofixWarningAgentNotVisible AutofixWarning = "agent_not_visible"
	// AutofixWarningContactCannotWrite は連絡先の人がプロジェクトのタスクを書けなくなったこと。
	AutofixWarningContactCannotWrite AutofixWarning = "contact_cannot_write"
)

func (w AutofixWarning) IsAgentNotVisible() bool    { return w == AutofixWarningAgentNotVisible }
func (w AutofixWarning) IsContactCannotWrite() bool { return w == AutofixWarningContactCannotWrite }

// Warnings はオンの設定の参照先の警告を返す。オフなら空。
func (s AutofixSettings) Warnings(r AutofixRefs) []AutofixWarning {
	out := []AutofixWarning{}
	if !s.IsEnabled() {
		return out
	}
	if !r.AgentVisible {
		out = append(out, AutofixWarningAgentNotVisible)
	}
	if !r.ContactCanWrite {
		out = append(out, AutofixWarningContactCannotWrite)
	}
	return out
}

// SyncAutofixAccount はワークスペースのサービスアカウント sa を、設定 s がオンなら人の参加者に足し、オフなら外した
// コピーを返す。PermProjectManage が要る。sa はワークスペースのメンバー(呼び出し元が用意した)とする。オフで参加者で
// なければ何もしない。
func (p Project) SyncAutofixAccount(ps access.ProjectScope, s AutofixSettings, sa user.ID) (Project, error) {
	x := Participant{Kind: ParticipantUser, ID: uuid.UUID(sa)}
	if s.IsEnabled() {
		return p.AddParticipant(ps, x, true)
	}
	if err := p.requireManage(ps); err != nil {
		return Project{}, err
	}
	if !p.hasUser(sa) {
		return p, nil
	}
	return p.RemoveParticipant(ps, x)
}

// requireManage は別のプロジェクトのスコープを、存在を漏らさないよう ErrNotFound で拒んでから PermProjectManage を確かめる。
func (s AutofixSettings) requireManage(ps access.ProjectScope) error {
	if ps.ProjectID() != uuid.UUID(s.ProjectID) {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	return ps.Require(access.PermProjectManage)
}
