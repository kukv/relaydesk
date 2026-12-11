package project

import (
	"fmt"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
)

type MilestoneID uuid.UUID

// NewMilestoneID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewMilestoneID() MilestoneID {
	return MilestoneID(uuid.Must(uuid.NewV7()))
}

func ParseMilestoneID(raw string) (MilestoneID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return MilestoneID{}, fmt.Errorf("%w: invalid milestone id", domain.ErrValidation)
	}
	return MilestoneID(u), nil
}

func (id MilestoneID) String() string {
	return uuid.UUID(id).String()
}

// NewMilestoneName はマイルストーンの名前を作る。上限はプロジェクトの名前(NewName)と同じで、検証のメッセージだけを
// マイルストーンのものにする。
func NewMilestoneName(raw string) (Name, error) {
	n, err := NewName(raw)
	if err != nil {
		return Name{}, fmt.Errorf("%w: milestone name must be 1-%d characters", domain.ErrValidation, maxNameLength)
	}
	return n, nil
}

// NewMilestoneDescription はマイルストーンの説明を作る。上限はプロジェクトの説明(NewDescription)と同じで、検証の
// メッセージだけをマイルストーンのものにする。
func NewMilestoneDescription(raw string) (Description, error) {
	d, err := NewDescription(raw)
	if err != nil {
		return Description{}, fmt.Errorf("%w: milestone description must be at most %d characters", domain.ErrValidation, maxDescriptionLength)
	}
	return d, nil
}

// Milestone はプロジェクトの中のタスクの区切り。名前と説明の上限はプロジェクトと同じ。
// 期間の終わりが期限(due date)になる。状態の値もプロジェクトと同じ。
type Milestone struct {
	ID          MilestoneID
	ProjectID   ID
	Name        Name
	Description Description
	Period      calendar.Period
	Status      Status
}

// NewMilestone はスコープのプロジェクトにマイルストーンを作る。PermTaskWrite が要り、状態は not_started から始める。
func NewMilestone(ps access.ProjectScope, name Name, desc Description, period calendar.Period) (Milestone, error) {
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return Milestone{}, err
	}
	return Milestone{
		ID:          NewMilestoneID(),
		ProjectID:   ID(ps.ProjectID()),
		Name:        name,
		Description: desc,
		Period:      period,
		Status:      StatusNotStarted,
	}, nil
}

// Update は名前・説明・期間・状態を変えたコピーを返す。PermTaskWrite が要る。
func (m Milestone) Update(ps access.ProjectScope, name Name, desc Description, period calendar.Period, status Status) (Milestone, error) {
	if err := m.requireWrite(ps); err != nil {
		return Milestone{}, err
	}
	m.Name, m.Description, m.Period, m.Status = name, desc, period, status
	return m, nil
}

// CanDelete は ps がこのマイルストーンを削除できるかを確かめる。PermTaskWrite が要る。
func (m Milestone) CanDelete(ps access.ProjectScope) error {
	return m.requireWrite(ps)
}

// requireWrite は別のプロジェクトのスコープを、存在を漏らさないよう ErrNotFound で拒んでから PermTaskWrite を確かめる。
func (m Milestone) requireWrite(ps access.ProjectScope) error {
	if ps.ProjectID() != uuid.UUID(m.ProjectID) {
		return fmt.Errorf("%w: milestone", domain.ErrNotFound)
	}
	return ps.Require(access.PermTaskWrite)
}
