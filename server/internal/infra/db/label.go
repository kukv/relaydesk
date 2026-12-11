package db

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// labelRow はラベル 1 件。名前はワークスペースの中で一意。
type labelRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_labels_workspace_name,priority:1"`
	Name        string    `gorm:"type:text;not null;uniqueIndex:idx_labels_workspace_name,priority:2"`
	Color       string    `gorm:"type:text;not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (labelRow) TableName() string { return "labels" }

func toLabelRow(l label.Label) labelRow {
	return labelRow{ID: uuid.UUID(l.ID), WorkspaceID: uuid.UUID(l.WorkspaceID), Name: l.Name.String(), Color: l.Color.String()}
}

func (row labelRow) toDomain() (label.Label, error) {
	name, err := label.NewName(row.Name)
	if err != nil {
		return label.Label{}, fmt.Errorf("corrupt label %s: %v", row.ID, err)
	}
	c, err := color.New(row.Color)
	if err != nil {
		return label.Label{}, fmt.Errorf("corrupt label %s: %v", row.ID, err)
	}
	return label.Label{ID: label.ID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), Name: name, Color: c}, nil
}

type LabelRepository struct{ DB *gorm.DB }

func NewLabelRepository(db *gorm.DB) *LabelRepository {
	return &LabelRepository{DB: db}
}

// Create は ON CONFLICT DO NOTHING で同名(と ID の重複)を判定する。
func (r *LabelRepository) Create(ctx context.Context, l label.Label) error {
	row := toLabelRow(l)
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return fmt.Errorf("create label: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: label already exists", domain.ErrConflict)
	}
	return nil
}

// FindForUpdate はスコープのワークスペースのラベルの行を FOR UPDATE で読む。トランザクションの中で呼ぶ。
func (r *LabelRepository) FindForUpdate(ctx context.Context, scope access.WorkspaceScope, id label.ID) (label.Label, error) {
	var row labelRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND workspace_id = ?", uuid.UUID(id), scope.WorkspaceID()).Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return label.Label{}, fmt.Errorf("%w: label", domain.ErrNotFound)
		}
		return label.Label{}, fmt.Errorf("find label: %w", err)
	}
	return row.toDomain()
}

// Save は名前と色を上書きする。別のワークスペースのラベルは ErrNotFound、同名があれば ErrConflict。
func (r *LabelRepository) Save(ctx context.Context, scope access.WorkspaceScope, l label.Label) error {
	if uuid.UUID(l.WorkspaceID) != scope.WorkspaceID() {
		return fmt.Errorf("%w: label", domain.ErrNotFound)
	}
	res := conn(ctx, r.DB).Model(&labelRow{}).Where("id = ? AND workspace_id = ?", uuid.UUID(l.ID), scope.WorkspaceID()).
		Updates(map[string]any{"name": l.Name.String(), "color": l.Color.String(), "updated_at": time.Now()})
	if res.Error != nil {
		if errors.Is(res.Error, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: label name already used", domain.ErrConflict)
		}
		return fmt.Errorf("save label: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: label", domain.ErrNotFound)
	}
	return nil
}

// Delete はラベルの行を消し、同じトランザクションで task_labels の行も消して、付いていたタスクから外す。
// タスクの更新はラベルの集合を差分で保存するので、読んだ後の保存が消した行を書き戻さないよう、ラベルが付いた
// タスクの行を ID 昇順に FOR UPDATE で押さえてから消す(ロック順はラベル → タスク)。
func (r *LabelRepository) Delete(ctx context.Context, scope access.WorkspaceScope, id label.ID) error {
	res := conn(ctx, r.DB).Where("id = ? AND workspace_id = ?", uuid.UUID(id), scope.WorkspaceID()).Delete(&labelRow{})
	if res.Error != nil {
		return fmt.Errorf("delete label: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: label", domain.ErrNotFound)
	}
	ofLabel := func() *gorm.DB {
		return conn(ctx, r.DB).Model(&taskLabelRow{}).Where("workspace_id = ? AND label_id = ?", scope.WorkspaceID(), uuid.UUID(id))
	}
	var locked []uuid.UUID // ロックを取るためだけに読む。値は使わない。
	err := conn(ctx, r.DB).Model(&taskRow{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("workspace_id = ? AND id IN (?)", scope.WorkspaceID(), ofLabel().Select("task_id")).
		Order("id").Pluck("id", &locked).Error
	if err != nil {
		return fmt.Errorf("lock tasks of label: %w", err)
	}
	if err := ofLabel().Delete(&taskLabelRow{}).Error; err != nil {
		return fmt.Errorf("remove label from tasks: %w", err)
	}
	return nil
}

func (r *LabelRepository) List(ctx context.Context, scope access.WorkspaceScope) ([]label.Label, error) {
	var rows []labelRow
	if err := conn(ctx, r.DB).Where("workspace_id = ?", scope.WorkspaceID()).Order("name, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list labels: %w", err)
	}
	return toLabels(rows)
}

// FindSharedMany は ids のラベルを ID 昇順に FOR SHARE で読む(複数の行を同じ順で押さえてデッドロックを避ける)。
// 1 つでも無い・別のワークスペースのものなら ErrValidation(本文で参照する ID は 404 にしない)。
// 重複した ID は 1 件として扱い、返す順は ID 昇順。トランザクションの中で呼ぶ。
func (r *LabelRepository) FindSharedMany(ctx context.Context, scope access.WorkspaceScope, ids []label.ID) ([]label.Label, error) {
	if len(ids) == 0 {
		return []label.Label{}, nil
	}
	uids := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		uids = append(uids, uuid.UUID(id))
	}
	slices.SortFunc(uids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	uids = slices.Compact(uids)
	var rows []labelRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}).
		Where("workspace_id = ? AND id IN ?", scope.WorkspaceID(), uids).Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("find labels: %w", err)
	}
	if len(rows) != len(uids) {
		return nil, fmt.Errorf("%w: unknown label", domain.ErrValidation)
	}
	return toLabels(rows)
}

func toLabels(rows []labelRow) ([]label.Label, error) {
	out := make([]label.Label, 0, len(rows))
	for _, row := range rows {
		l, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}
