package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// githubReviewAppRow はワークスペースで、エージェントがレビューを読んでよい GitHub App。github_user_id は App の Bot の
// user.id。ワークスペースの App の登録(github_apps)を消しても残す。
type githubReviewAppRow struct {
	WorkspaceID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	GitHubUserID int64     `gorm:"column:github_user_id;primaryKey;autoIncrement:false"`
	Slug         string    `gorm:"type:text;not null"`
	CreatedBy    uuid.UUID `gorm:"type:uuid;not null"`
	CreatedAt    time.Time
}

func (githubReviewAppRow) TableName() string { return "github_review_apps" }

func (r *GitHubRepository) ReviewApps(ctx context.Context, ws workspace.ID) ([]github.ReviewApp, error) {
	var rows []githubReviewAppRow
	if err := conn(ctx, r.DB).Where("workspace_id = ?", uuid.UUID(ws)).Order("slug, github_user_id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list review apps: %w", err)
	}
	out := make([]github.ReviewApp, 0, len(rows))
	for _, row := range rows {
		out = append(out, github.ReviewApp{UserID: row.GitHubUserID, Slug: row.Slug})
	}
	return out, nil
}

func (r *GitHubRepository) SaveReviewApp(ctx context.Context, ws workspace.ID, app github.ReviewApp, by user.ID) error {
	row := githubReviewAppRow{WorkspaceID: uuid.UUID(ws), GitHubUserID: app.UserID, Slug: app.Slug, CreatedBy: uuid.UUID(by)}
	err := conn(ctx, r.DB).Create(&row).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return fmt.Errorf("%w: review app already added", domain.ErrConflict)
	}
	if err != nil {
		return fmt.Errorf("save review app: %w", err)
	}
	return nil
}

func (r *GitHubRepository) DeleteReviewApp(ctx context.Context, ws workspace.ID, userID int64) error {
	res := conn(ctx, r.DB).Where("workspace_id = ? AND github_user_id = ?", uuid.UUID(ws), userID).Delete(&githubReviewAppRow{})
	if res.Error != nil {
		return fmt.Errorf("delete review app: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: review app", domain.ErrNotFound)
	}
	return nil
}
