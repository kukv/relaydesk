package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

// milestoneRow はマイルストーン 1 件。期間の終わりが due_date。
type milestoneRow struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID  `gorm:"type:uuid;not null"`
	ProjectID   uuid.UUID  `gorm:"type:uuid;not null;index:idx_milestones_project,priority:1"`
	Name        string     `gorm:"type:text;not null"`
	Description string     `gorm:"type:text;not null"`
	StartDate   *time.Time `gorm:"type:date"`
	DueDate     *time.Time `gorm:"type:date"`
	Status      string     `gorm:"type:text;not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (milestoneRow) TableName() string { return "milestones" }

func toMilestoneRow(ws uuid.UUID, m project.Milestone) milestoneRow {
	start, due := periodColumns(m.Period)
	return milestoneRow{
		ID:          uuid.UUID(m.ID),
		WorkspaceID: ws,
		ProjectID:   uuid.UUID(m.ProjectID),
		Name:        m.Name.String(),
		Description: m.Description.String(),
		StartDate:   start,
		DueDate:     due,
		Status:      string(m.Status),
	}
}

func (row milestoneRow) toDomain() (project.Milestone, error) {
	corrupt := func(err error) (project.Milestone, error) {
		return project.Milestone{}, fmt.Errorf("corrupt milestone %s: %v", row.ID, err)
	}
	name, err := project.NewName(row.Name)
	if err != nil {
		return corrupt(err)
	}
	desc, err := project.NewDescription(row.Description)
	if err != nil {
		return corrupt(err)
	}
	status, err := project.ParseStatus(row.Status)
	if err != nil {
		return corrupt(err)
	}
	start, hasStart, err := dateColumn(row.StartDate)
	if err != nil {
		return corrupt(err)
	}
	due, hasDue, err := dateColumn(row.DueDate)
	if err != nil {
		return corrupt(err)
	}
	period, err := calendar.NewPeriod(start, hasStart, due, hasDue)
	if err != nil {
		return corrupt(err)
	}
	return project.Milestone{
		ID:          project.MilestoneID(row.ID),
		ProjectID:   project.ID(row.ProjectID),
		Name:        name,
		Description: desc,
		Period:      period,
		Status:      status,
	}, nil
}

// inProject はスコープのプロジェクトのマイルストーンに絞る。別のプロジェクトのものは行が無いのと同じ扱いになる。
func inProject(q *gorm.DB, ps access.ProjectScope) *gorm.DB {
	return q.Where("workspace_id = ? AND project_id = ?", ps.Workspace().WorkspaceID(), ps.ProjectID())
}

func (r *ProjectRepository) CreateMilestone(ctx context.Context, ps access.ProjectScope, m project.Milestone) error {
	if uuid.UUID(m.ProjectID) != ps.ProjectID() {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	row := toMilestoneRow(ps.Workspace().WorkspaceID(), m)
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("create milestone: %w", err)
	}
	return nil
}

func (r *ProjectRepository) FindMilestoneForUpdate(ctx context.Context, ps access.ProjectScope, id project.MilestoneID) (project.Milestone, error) {
	return r.findMilestone(inProject(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), ps), id)
}

// FindMilestoneShared は無い・別のプロジェクトのものを ErrNotFound ではなく ErrValidation(unknown milestone)にする。
func (r *ProjectRepository) FindMilestoneShared(ctx context.Context, ps access.ProjectScope, id project.MilestoneID) (project.Milestone, error) {
	m, err := r.findMilestone(inProject(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}), ps), id)
	if errors.Is(err, domain.ErrNotFound) {
		return project.Milestone{}, fmt.Errorf("%w: unknown milestone", domain.ErrValidation)
	}
	return m, err
}

// findMilestone は q(スコープで絞り済み)から id の行を読む。無ければ ErrNotFound。
func (r *ProjectRepository) findMilestone(q *gorm.DB, id project.MilestoneID) (project.Milestone, error) {
	var row milestoneRow
	if err := q.Where("id = ?", uuid.UUID(id)).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return project.Milestone{}, fmt.Errorf("%w: milestone", domain.ErrNotFound)
		}
		return project.Milestone{}, fmt.Errorf("find milestone: %w", err)
	}
	return row.toDomain()
}

// SaveMilestone はキー・プロジェクトを変えず、名前・説明・期間・状態だけを上書きする。
func (r *ProjectRepository) SaveMilestone(ctx context.Context, ps access.ProjectScope, m project.Milestone) error {
	start, due := periodColumns(m.Period)
	res := inProject(conn(ctx, r.DB).Model(&milestoneRow{}), ps).Where("id = ?", uuid.UUID(m.ID)).Updates(map[string]any{
		"name":        m.Name.String(),
		"description": m.Description.String(),
		"start_date":  start,
		"due_date":    due,
		"status":      string(m.Status),
		"updated_at":  time.Now(),
	})
	if res.Error != nil {
		return fmt.Errorf("save milestone: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: milestone", domain.ErrNotFound)
	}
	return nil
}

// DeleteMilestone はマイルストーンの行を消し、同じトランザクションでそのマイルストーンのタスクから外す
// (tasks.milestone_id を NULL にする)。外す UPDATE がタスクの行を ID 昇順に押さえる(ロック順はマイルストーン → タスク)。
func (r *ProjectRepository) DeleteMilestone(ctx context.Context, ps access.ProjectScope, id project.MilestoneID) error {
	res := inProject(conn(ctx, r.DB), ps).Where("id = ?", uuid.UUID(id)).Delete(&milestoneRow{})
	if res.Error != nil {
		return fmt.Errorf("delete milestone: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: milestone", domain.ErrNotFound)
	}
	var locked []uuid.UUID // ロックを取るためだけに読む。値は使わない。
	err := inProject(conn(ctx, r.DB).Model(&taskRow{}), ps).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("milestone_id = ?", uuid.UUID(id)).Order("id").Pluck("id", &locked).Error
	if err != nil {
		return fmt.Errorf("lock tasks of milestone: %w", err)
	}
	err = inProject(conn(ctx, r.DB).Model(&taskRow{}), ps).Where("milestone_id = ?", uuid.UUID(id)).
		Updates(map[string]any{"milestone_id": nil, "updated_at": time.Now()}).Error
	if err != nil {
		return fmt.Errorf("remove milestone from tasks: %w", err)
	}
	return nil
}

func (r *ProjectRepository) ListMilestones(ctx context.Context, ps access.ProjectScope) ([]project.Milestone, error) {
	var rows []milestoneRow
	if err := inProject(conn(ctx, r.DB), ps).Order("due_date ASC NULLS LAST, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list milestones: %w", err)
	}
	out := make([]project.Milestone, 0, len(rows))
	for _, row := range rows {
		m, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}
