package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// serviceAccountRow は手で作ったサービスアカウント 1 件。名前は users の display_name だけに持つ。自動化の
// サービスアカウントの行は無い(行の有無で見分ける)。削除しても、過去の名前を出せるように行を残す。
type serviceAccountRow struct {
	UserID      uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null;index"`
	Description string    `gorm:"type:text;not null;default:''"`
	// DeletedAt は削除した日時。NULL なら今いる。GORM の論理削除は使わない(一覧で削除済みも読む)。
	DeletedAt *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (serviceAccountRow) TableName() string { return "service_accounts" }

// serviceAccountWithName はサービスアカウントの行に名前を JOIN した読み出し用の形。
type serviceAccountWithName struct {
	UserID      uuid.UUID
	WorkspaceID uuid.UUID
	Description string
	DeletedAt   *time.Time
	DisplayName string
}

func (row serviceAccountWithName) toDomain() (workspace.ServiceAccount, error) {
	name, err := user.NewDisplayName(row.DisplayName)
	if err != nil {
		return workspace.ServiceAccount{}, fmt.Errorf("corrupt service account %s: %v", row.UserID, err)
	}
	desc, err := workspace.NewServiceAccountDescription(row.Description)
	if err != nil {
		return workspace.ServiceAccount{}, fmt.Errorf("corrupt service account %s: %v", row.UserID, err)
	}
	a := workspace.ServiceAccount{ID: user.ID(row.UserID), WorkspaceID: workspace.ID(row.WorkspaceID), Name: name, Description: desc}
	if row.DeletedAt != nil {
		a.DeletedAt = *row.DeletedAt
	}
	return a, nil
}

func (r *WorkspaceRepository) CreateServiceAccount(ctx context.Context, a workspace.ServiceAccount) error {
	row := serviceAccountRow{UserID: uuid.UUID(a.ID), WorkspaceID: uuid.UUID(a.WorkspaceID), Description: a.Description.String()}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: service account already exists", domain.ErrConflict)
		}
		return fmt.Errorf("create service account: %w", err)
	}
	return nil
}

func (r *WorkspaceRepository) SaveServiceAccount(ctx context.Context, a workspace.ServiceAccount) error {
	var deletedAt *time.Time
	if a.IsDeleted() {
		deletedAt = &a.DeletedAt
	}
	res := conn(ctx, r.DB).Model(&serviceAccountRow{}).
		Where("user_id = ? AND workspace_id = ?", uuid.UUID(a.ID), uuid.UUID(a.WorkspaceID)).
		Updates(map[string]any{"description": a.Description.String(), "deleted_at": deletedAt, "updated_at": time.Now()})
	if res.Error != nil {
		return fmt.Errorf("save service account: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: service account", domain.ErrNotFound)
	}
	return nil
}

func (r *WorkspaceRepository) FindServiceAccount(ctx context.Context, scope access.WorkspaceScope, id user.ID) (workspace.ServiceAccount, error) {
	var row serviceAccountWithName
	err := r.serviceAccounts(ctx, scope).Where("sa.user_id = ? AND sa.deleted_at IS NULL", uuid.UUID(id)).Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return workspace.ServiceAccount{}, fmt.Errorf("%w: service account", domain.ErrNotFound)
		}
		return workspace.ServiceAccount{}, fmt.Errorf("find service account: %w", err)
	}
	return row.toDomain()
}

func (r *WorkspaceRepository) ListServiceAccounts(ctx context.Context, scope access.WorkspaceScope) ([]workspace.ServiceAccount, error) {
	var rows []serviceAccountWithName
	if err := r.serviceAccounts(ctx, scope).Order("sa.created_at, sa.user_id").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list service accounts: %w", err)
	}
	out := make([]workspace.ServiceAccount, 0, len(rows))
	for _, row := range rows {
		a, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func (r *WorkspaceRepository) serviceAccounts(ctx context.Context, scope access.WorkspaceScope) *gorm.DB {
	return conn(ctx, r.DB).Table("service_accounts AS sa").
		Select("sa.user_id, sa.workspace_id, sa.description, sa.deleted_at, u.display_name").
		Joins("JOIN users AS u ON u.id = sa.user_id").
		Where("sa.workspace_id = ?", scope.WorkspaceID())
}
