package task

import (
	"fmt"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// AssigneeKind は担当者の種類。人・チーム・エージェント。
type AssigneeKind string

const (
	AssigneeUser  AssigneeKind = "user"
	AssigneeTeam  AssigneeKind = "team"
	AssigneeAgent AssigneeKind = "agent"
)

func ParseAssigneeKind(raw string) (AssigneeKind, error) {
	switch k := AssigneeKind(raw); k {
	case AssigneeUser, AssigneeTeam, AssigneeAgent:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid assignee kind %q", domain.ErrValidation, raw)
}

func (k AssigneeKind) IsUser() bool  { return k == AssigneeUser }
func (k AssigneeKind) IsTeam() bool  { return k == AssigneeTeam }
func (k AssigneeKind) IsAgent() bool { return k == AssigneeAgent }

// Assignee はタスクの担当者。ID は Kind に応じて user.ID・team.ID・エージェントの ID の値。
type Assignee struct {
	Kind AssigneeKind
	ID   uuid.UUID
}
