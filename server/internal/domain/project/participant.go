package project

import (
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// ParticipantKind は参加者の種類。人・チーム・エージェント。
type ParticipantKind string

const (
	ParticipantUser  ParticipantKind = "user"
	ParticipantTeam  ParticipantKind = "team"
	ParticipantAgent ParticipantKind = "agent"
)

// ParseParticipantKind は保存先やパスの文字列を検証して種類に戻す。user・team・agent 以外は ErrValidation。
func ParseParticipantKind(raw string) (ParticipantKind, error) {
	switch k := ParticipantKind(raw); k {
	case ParticipantUser, ParticipantTeam, ParticipantAgent:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid participant kind %q", domain.ErrValidation, raw)
}

func (k ParticipantKind) IsUser() bool  { return k == ParticipantUser }
func (k ParticipantKind) IsTeam() bool  { return k == ParticipantTeam }
func (k ParticipantKind) IsAgent() bool { return k == ParticipantAgent }

// Participant はプロジェクトの参加者。ID は Kind に応じて user.ID・team.ID・エージェントの ID の値。
type Participant struct {
	Kind ParticipantKind
	ID   uuid.UUID
}

// CanSee は p がこのプロジェクトを見られるかを返す。担当者の検査に使う。公開なら常に true。
// 非公開なら、人は参加者か参加チームのメンバー(teamsOfUser はその人が属するチーム)、チームは参加チームだけ。
func (p Project) CanSee(x Participant, teamsOfUser []team.ID) bool {
	if p.Visibility.IsPublic() {
		return true
	}
	if p.hasParticipant(x) {
		return true
	}
	return x.Kind.IsUser() && p.hasAnyTeam(teamsOfUser)
}

// hasUser は uid が人の参加者かを返す。
func (p Project) hasUser(uid user.ID) bool {
	return p.hasParticipant(Participant{Kind: ParticipantUser, ID: uuid.UUID(uid)})
}

// hasAnyTeam は teams のどれかが参加チームかを返す。
func (p Project) hasAnyTeam(teams []team.ID) bool {
	for _, t := range teams {
		if p.hasParticipant(Participant{Kind: ParticipantTeam, ID: uuid.UUID(t)}) {
			return true
		}
	}
	return false
}

func (p Project) hasParticipant(x Participant) bool {
	return p.indexOf(x) >= 0
}

func (p Project) indexOf(x Participant) int {
	return slices.Index(p.Participants, x)
}

// RequireManualChange は、手で参加者に足す・外す相手が自動化のサービスアカウント(automation が真)なら ErrForbidden を
// 返す。自動化の参加は、プロジェクトの自動修正の設定(SyncAutofixAccount)だけで変わる。
func RequireManualChange(automation bool) error {
	if automation {
		return fmt.Errorf("%w: the automation service account joins a project only through the autofix settings", domain.ErrForbidden)
	}
	return nil
}

// RequireHumanOwner は、オーナーを移す相手がサービスアカウント(serviceAccount が真)なら ErrForbidden を返す。
func RequireHumanOwner(serviceAccount bool) error {
	if serviceAccount {
		return fmt.Errorf("%w: a service account cannot own a project", domain.ErrForbidden)
	}
	return nil
}
