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
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// statusRow はステータス 1 件。名前はワークスペースの中で一意。
type statusRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_statuses_workspace_name,priority:1"`
	Name        string    `gorm:"type:text;not null;uniqueIndex:idx_statuses_workspace_name,priority:2"`
	Color       string    `gorm:"type:text;not null"`
	Category    string    `gorm:"type:text;not null"`
	Duplicate   bool      `gorm:"not null"`
	Position    int       `gorm:"not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (statusRow) TableName() string { return "statuses" }

func toStatusRow(s status.Status) statusRow {
	return statusRow{
		ID:          uuid.UUID(s.ID),
		WorkspaceID: uuid.UUID(s.WorkspaceID),
		Name:        s.Name.String(),
		Color:       s.Color.String(),
		Category:    string(s.Category),
		Duplicate:   s.Duplicate,
		Position:    s.Position,
	}
}

func (row statusRow) toDomain() (status.Status, error) {
	name, err := status.NewName(row.Name)
	if err != nil {
		return status.Status{}, fmt.Errorf("corrupt status %s: %v", row.ID, err)
	}
	c, err := color.New(row.Color)
	if err != nil {
		return status.Status{}, fmt.Errorf("corrupt status %s: %v", row.ID, err)
	}
	cat, err := status.ParseCategory(row.Category)
	if err != nil {
		return status.Status{}, fmt.Errorf("corrupt status %s: %v", row.ID, err)
	}
	return status.Status{
		ID:          status.ID(row.ID),
		WorkspaceID: workspace.ID(row.WorkspaceID),
		Name:        name,
		Color:       c,
		Category:    cat,
		Duplicate:   row.Duplicate,
		Position:    row.Position,
	}, nil
}

type StatusRepository struct{ DB *gorm.DB }

func NewStatusRepository(db *gorm.DB) *StatusRepository {
	return &StatusRepository{DB: db}
}

func (r *StatusRepository) LoadSet(ctx context.Context, scope access.WorkspaceScope) (status.Set, error) {
	return r.load(ctx, scope)
}

// LoadSetForUpdate は行を ID 昇順に FOR UPDATE で押さえてから、別の文で読み直す。ロック待ちの間に別の
// トランザクションが足した行は、待っていた文からは見えないため。トランザクションの中で呼ぶ。
func (r *StatusRepository) LoadSetForUpdate(ctx context.Context, scope access.WorkspaceScope) (status.Set, error) {
	var ids []uuid.UUID
	err := conn(ctx, r.DB).Model(&statusRow{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("workspace_id = ?", scope.WorkspaceID()).Order("id").Pluck("id", &ids).Error
	if err != nil {
		return status.Set{}, fmt.Errorf("lock statuses: %w", err)
	}
	return r.load(ctx, scope)
}

func (r *StatusRepository) load(ctx context.Context, scope access.WorkspaceScope) (status.Set, error) {
	var rows []statusRow
	if err := conn(ctx, r.DB).Where("workspace_id = ?", scope.WorkspaceID()).Order("position, id").Find(&rows).Error; err != nil {
		return status.Set{}, fmt.Errorf("list statuses: %w", err)
	}
	out := make([]status.Status, 0, len(rows))
	for _, row := range rows {
		s, err := row.toDomain()
		if err != nil {
			return status.Set{}, err
		}
		out = append(out, s)
	}
	return status.Set{Statuses: out}, nil
}

// SaveSet はスコープのワークスペースのステータスだけを書き換える。set に無い行を消し、ある行を挿入・上書きする
// (集合を丸ごと消して入れ直さない)。
func (r *StatusRepository) SaveSet(ctx context.Context, scope access.WorkspaceScope, set status.Set) error {
	rows := make([]statusRow, 0, len(set.Statuses))
	ids := make([]uuid.UUID, 0, len(set.Statuses))
	for _, s := range set.Statuses {
		if uuid.UUID(s.WorkspaceID) != scope.WorkspaceID() {
			return fmt.Errorf("%w: status", domain.ErrNotFound)
		}
		rows = append(rows, toStatusRow(s))
		ids = append(ids, uuid.UUID(s.ID))
	}
	c := conn(ctx, r.DB)
	del := c.Where("workspace_id = ?", scope.WorkspaceID())
	if len(ids) > 0 {
		del = del.Where("id NOT IN ?", ids)
	}
	if err := del.Delete(&statusRow{}).Error; err != nil {
		return fmt.Errorf("delete statuses: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}
	err := c.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "color", "duplicate", "position", "updated_at"}),
		Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "statuses.workspace_id = excluded.workspace_id"}}},
	}).Create(&rows).Error
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: status name already used", domain.ErrConflict)
		}
		return fmt.Errorf("save statuses: %w", err)
	}
	return nil
}

// InsertDefaults は新しいワークスペースのステータスを挿入する。ワークスペースを作るトランザクションの中で呼ぶ。
func (r *StatusRepository) InsertDefaults(ctx context.Context, set status.Set) error {
	if len(set.Statuses) == 0 {
		return nil
	}
	rows := make([]statusRow, 0, len(set.Statuses))
	for _, s := range set.Statuses {
		rows = append(rows, toStatusRow(s))
	}
	if err := conn(ctx, r.DB).Create(&rows).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: status already exists", domain.ErrConflict)
		}
		return fmt.Errorf("insert default statuses: %w", err)
	}
	return nil
}

// InUse はスコープのワークスペースのタスクが id のステータスを使っているかを返す。削除はステータスの行を FOR UPDATE で
// 押さえた後に呼ぶので、FOR SHARE でステータスを押さえてタスクに付けた更新とは直列になり、コミットされた値を見る。
func (r *StatusRepository) InUse(ctx context.Context, scope access.WorkspaceScope, id status.ID) (bool, error) {
	var n int64
	err := conn(ctx, r.DB).Model(&taskRow{}).Where("workspace_id = ? AND status_id = ?", scope.WorkspaceID(), uuid.UUID(id)).
		Limit(1).Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("find tasks using status: %w", err)
	}
	return n > 0, nil
}

// FindShared はスコープのワークスペースのステータスを FOR SHARE で読む。無い・別のワークスペースのものなら
// ErrValidation(本文で参照する ID は 404 にしない)。トランザクションの中で呼ぶ。
func (r *StatusRepository) FindShared(ctx context.Context, scope access.WorkspaceScope, id status.ID) (status.Status, error) {
	var row statusRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}).
		Where("id = ? AND workspace_id = ?", uuid.UUID(id), scope.WorkspaceID()).Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return status.Status{}, fmt.Errorf("%w: unknown status", domain.ErrValidation)
		}
		return status.Status{}, fmt.Errorf("find status: %w", err)
	}
	return row.toDomain()
}
