package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// githubAppRow はワークスペースに登録した GitHub App。ワークスペースごとに 1 件。secrets は秘密の JSON を
// appgithub.Sealer で封じたバイト列で、平文は置かない。
type githubAppRow struct {
	RegistrationID uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID    uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_github_apps_workspace"`
	AppID          int64     `gorm:"not null"`
	Slug           string    `gorm:"type:text;not null"`
	Name           string    `gorm:"type:text;not null"`
	HTMLURL        string    `gorm:"column:html_url;type:text;not null"`
	ClientID       string    `gorm:"type:text;not null"`
	OwnerID        int64     `gorm:"not null"`
	OwnerLogin     string    `gorm:"type:text;not null"`
	OwnerType      string    `gorm:"type:text;not null"`
	CreatedBy      uuid.UUID `gorm:"type:uuid;not null"`
	CreatedAt      time.Time
	Secrets        []byte `gorm:"type:bytea;not null"`
}

func (githubAppRow) TableName() string { return "github_apps" }

// githubAppIntentRow は App の登録の開始の記録(appgithub.AppIntent)。
type githubAppIntentRow struct {
	ID             uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID         uuid.UUID `gorm:"type:uuid;not null;index:idx_github_app_intents_user"`
	WorkspaceID    uuid.UUID `gorm:"type:uuid;not null;index:idx_github_app_intents_workspace"`
	RegistrationID uuid.UUID `gorm:"type:uuid;not null"`
	State          string    `gorm:"type:text;not null"`
	ExpiresAt      time.Time `gorm:"not null"`
}

func (githubAppIntentRow) TableName() string { return "github_app_intents" }

func (r *GitHubRepository) CreateAppIntent(ctx context.Context, i appgithub.AppIntent) error {
	row := githubAppIntentRow{
		ID: i.ID, UserID: uuid.UUID(i.User), WorkspaceID: uuid.UUID(i.Workspace), RegistrationID: uuid.UUID(i.Registration),
		State: i.State, ExpiresAt: i.ExpiresAt,
	}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("create app intent: %w", err)
	}
	return nil
}

func (r *GitHubRepository) FindAppIntent(ctx context.Context, uid user.ID, state string, now time.Time) (appgithub.AppIntent, error) {
	var row githubAppIntentRow
	err := conn(ctx, r.DB).Where("user_id = ? AND state = ? AND expires_at > ?", uuid.UUID(uid), state, now).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return appgithub.AppIntent{}, fmt.Errorf("%w: app intent", domain.ErrNotFound)
	}
	if err != nil {
		return appgithub.AppIntent{}, fmt.Errorf("find app intent: %w", err)
	}
	return appgithub.AppIntent{
		ID: row.ID, User: user.ID(row.UserID), Workspace: workspace.ID(row.WorkspaceID),
		Registration: github.AppRegistrationID(row.RegistrationID), State: row.State, ExpiresAt: row.ExpiresAt,
	}, nil
}

func (r *GitHubRepository) TakeAppIntent(ctx context.Context, id uuid.UUID) error {
	res := conn(ctx, r.DB).Where("id = ?", id).Delete(&githubAppIntentRow{})
	if res.Error != nil {
		return fmt.Errorf("take app intent: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: app intent", domain.ErrNotFound)
	}
	return nil
}

func (r *GitHubRepository) PurgeAppIntents(ctx context.Context, now time.Time) (int64, error) {
	res := conn(ctx, r.DB).Where("expires_at <= ?", now).Delete(&githubAppIntentRow{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge app intents: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *GitHubRepository) SaveApp(ctx context.Context, app github.App, by user.ID, sealed []byte) error {
	row := githubAppRow{
		RegistrationID: uuid.UUID(app.Registration), WorkspaceID: uuid.UUID(app.WorkspaceID), AppID: app.AppID,
		Slug: app.Slug, Name: app.Name, HTMLURL: app.HTMLURL, ClientID: app.ClientID,
		OwnerID: app.Owner.ID, OwnerLogin: app.Owner.Login, OwnerType: string(app.Owner.Type),
		CreatedBy: uuid.UUID(by), Secrets: sealed,
	}
	err := conn(ctx, r.DB).Create(&row).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return fmt.Errorf("%w: github app already registered", domain.ErrConflict)
	}
	if err != nil {
		return fmt.Errorf("save github app: %w", err)
	}
	return nil
}

func (r *GitHubRepository) FindApp(ctx context.Context, ws workspace.ID) (github.App, []byte, error) {
	return r.findApp(ctx, "workspace_id = ?", uuid.UUID(ws))
}

func (r *GitHubRepository) FindAppByRegistration(ctx context.Context, id github.AppRegistrationID) (github.App, []byte, error) {
	return r.findApp(ctx, "registration_id = ?", uuid.UUID(id))
}

func (r *GitHubRepository) findApp(ctx context.Context, cond string, arg uuid.UUID) (github.App, []byte, error) {
	var row githubAppRow
	err := conn(ctx, r.DB).Where(cond, arg).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return github.App{}, nil, fmt.Errorf("%w: github app", domain.ErrNotFound)
	}
	if err != nil {
		return github.App{}, nil, fmt.Errorf("find github app: %w", err)
	}
	app, err := row.toDomain()
	if err != nil {
		return github.App{}, nil, err
	}
	return app, row.Secrets, nil
}

func (r *GitHubRepository) ListApps(ctx context.Context) ([]github.App, error) {
	var rows []githubAppRow
	if err := conn(ctx, r.DB).Order("registration_id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list github apps: %w", err)
	}
	out := make([]github.App, 0, len(rows))
	for _, row := range rows {
		app, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, app)
	}
	return out, nil
}

// DeleteApp は App の行を消し、その登録のインストール・未処理の配信と、ワークスペースの intent を消す。
func (r *GitHubRepository) DeleteApp(ctx context.Context, ws workspace.ID) error {
	c := conn(ctx, r.DB)
	var regs []uuid.UUID
	if err := c.Model(&githubAppRow{}).Where("workspace_id = ?", uuid.UUID(ws)).Pluck("registration_id", &regs).Error; err != nil {
		return fmt.Errorf("find github app: %w", err)
	}
	if len(regs) == 0 {
		return fmt.Errorf("%w: github app", domain.ErrNotFound)
	}
	reg := regs[0]
	if err := c.Where("registration_id = ?", reg).Delete(&githubAppRow{}).Error; err != nil {
		return fmt.Errorf("delete github app: %w", err)
	}
	var installations []int64
	if err := c.Model(&githubInstallationRow{}).Where("registration_id = ?", reg).Pluck("id", &installations).Error; err != nil {
		return fmt.Errorf("list app installations: %w", err)
	}
	if err := deleteInstallations(c, github.AppRegistrationID(reg), installations); err != nil {
		return err
	}
	if err := c.Where("registration_id = ? AND processed_at IS NULL AND failed_at IS NULL", reg).Delete(&githubDeliveryRow{}).Error; err != nil {
		return fmt.Errorf("delete app deliveries: %w", err)
	}
	if err := c.Where("workspace_id = ?", uuid.UUID(ws)).Delete(&githubCommentRequestRow{}).Error; err != nil {
		return fmt.Errorf("delete comment requests: %w", err)
	}
	if err := c.Where("workspace_id = ?", uuid.UUID(ws)).Delete(&githubAppIntentRow{}).Error; err != nil {
		return fmt.Errorf("delete app intents: %w", err)
	}
	return nil
}

// toDomain は行を App にする。持ち主の種類が読めなければデータ破損で、ErrNotFound にしない。
func (row githubAppRow) toDomain() (github.App, error) {
	t, err := github.ParseAccountType(row.OwnerType)
	if err != nil {
		return github.App{}, fmt.Errorf("corrupt github app %s: %v", row.RegistrationID, err)
	}
	return github.App{
		Registration: github.AppRegistrationID(row.RegistrationID), WorkspaceID: workspace.ID(row.WorkspaceID), AppID: row.AppID,
		Slug: row.Slug, Name: row.Name, HTMLURL: row.HTMLURL, ClientID: row.ClientID,
		Owner: github.Account{ID: row.OwnerID, Login: row.OwnerLogin, Type: t},
	}, nil
}
