package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// githubAppRow はワークスペースに登録した GitHub App。ワークスペースと用途ごとに 1 件で、同じ App(App ID)は
// ワークスペース・用途をまたいで 1 件だけ。secrets は秘密の JSON を appgithub.Sealer で封じたバイト列で、平文は置かない。
type githubAppRow struct {
	RegistrationID uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID    uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_github_apps_workspace_purpose,priority:1"`
	Purpose        string    `gorm:"type:text;not null;default:'implementer';uniqueIndex:idx_github_apps_workspace_purpose,priority:2"`
	AppID          int64     `gorm:"not null;uniqueIndex:idx_github_apps_app_id"`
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
	Purpose        string    `gorm:"type:text;not null;default:'implementer'"`
	State          string    `gorm:"type:text;not null"`
	ExpiresAt      time.Time `gorm:"not null"`
}

func (githubAppIntentRow) TableName() string { return "github_app_intents" }

func (r *GitHubRepository) CreateAppIntent(ctx context.Context, i appgithub.AppIntent) error {
	row := githubAppIntentRow{
		ID: i.ID, UserID: uuid.UUID(i.User), WorkspaceID: uuid.UUID(i.Workspace), RegistrationID: uuid.UUID(i.Registration),
		Purpose: string(i.Purpose), State: i.State, ExpiresAt: i.ExpiresAt,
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
	purpose, err := github.ParseAppPurpose(row.Purpose)
	if err != nil {
		return appgithub.AppIntent{}, fmt.Errorf("corrupt app intent %s: %v", row.ID, err)
	}
	return appgithub.AppIntent{
		ID: row.ID, User: user.ID(row.UserID), Workspace: workspace.ID(row.WorkspaceID),
		Registration: github.AppRegistrationID(row.RegistrationID), Purpose: purpose, State: row.State, ExpiresAt: row.ExpiresAt,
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
		Purpose: string(app.Purpose), CreatedBy: uuid.UUID(by), Secrets: sealed,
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
	return findApp(conn(ctx, r.DB), "workspace_id = ? AND purpose = ?", uuid.UUID(ws), string(github.PurposeImplementer))
}

func (r *GitHubRepository) LockAppShared(ctx context.Context, ws workspace.ID) (github.App, error) {
	app, _, err := findApp(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}),
		"workspace_id = ? AND purpose = ?", uuid.UUID(ws), string(github.PurposeImplementer))
	return app, err
}

func (r *GitHubRepository) FindAppForUpdate(ctx context.Context, ws workspace.ID, purpose github.AppPurpose) (github.App, []byte, error) {
	return findApp(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}),
		"workspace_id = ? AND purpose = ?", uuid.UUID(ws), string(purpose))
}

// UpdateApp は登録 ID の行のスラッグ・名前・URL・client ID・持ち主のログイン名・secrets だけを書き換える。持ち主の ID と
// 種類・App ID・用途・ワークスペース・登録した人は変えない。
func (r *GitHubRepository) UpdateApp(ctx context.Context, app github.App, sealed []byte) error {
	res := conn(ctx, r.DB).Model(&githubAppRow{}).Where("registration_id = ?", uuid.UUID(app.Registration)).Updates(map[string]any{
		"slug": app.Slug, "name": app.Name, "html_url": app.HTMLURL, "client_id": app.ClientID, "owner_login": app.Owner.Login,
		"secrets": sealed,
	})
	if res.Error != nil {
		return fmt.Errorf("update github app: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: github app", domain.ErrNotFound)
	}
	return nil
}

func (r *GitHubRepository) AppIDRegistered(ctx context.Context, appID int64) (bool, error) {
	var n int64
	if err := conn(ctx, r.DB).Model(&githubAppRow{}).Where("app_id = ?", appID).Count(&n).Error; err != nil {
		return false, fmt.Errorf("find github app id: %w", err)
	}
	return n > 0, nil
}

func (r *GitHubRepository) FindReviewerApp(ctx context.Context, ws workspace.ID) (github.App, []byte, error) {
	return findApp(conn(ctx, r.DB), "workspace_id = ? AND purpose = ?", uuid.UUID(ws), string(github.PurposeReviewer))
}

func (r *GitHubRepository) FindAppByRegistration(ctx context.Context, id github.AppRegistrationID) (github.App, []byte, error) {
	return findApp(conn(ctx, r.DB), "registration_id = ?", uuid.UUID(id))
}

func findApp(q *gorm.DB, cond string, args ...any) (github.App, []byte, error) {
	var row githubAppRow
	err := q.Where(cond, args...).Take(&row).Error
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
	err := conn(ctx, r.DB).Where("purpose = ?", string(github.PurposeImplementer)).Order("registration_id").Find(&rows).Error
	if err != nil {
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

// DeleteApp は実装用の App の行を消し、その登録のインストール・未処理の配信と、ワークスペースの intent(レビュー用の
// ものも。実装用が無いとレビュー用は登録できない)を消す。レビュー用の登録とインストールは残す。
func (r *GitHubRepository) DeleteApp(ctx context.Context, ws workspace.ID) error {
	c := conn(ctx, r.DB)
	reg, err := deleteAppRegistration(c, ws, github.PurposeImplementer)
	if err != nil {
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

func (r *GitHubRepository) DeleteReviewerApp(ctx context.Context, ws workspace.ID) error {
	_, err := deleteAppRegistration(conn(ctx, r.DB), ws, github.PurposeReviewer)
	return err
}

// deleteAppRegistration はワークスペース ws の用途 purpose の App の行とそのインストールを消し、消した登録 ID を返す。
// 無ければ ErrNotFound。
func deleteAppRegistration(c *gorm.DB, ws workspace.ID, purpose github.AppPurpose) (uuid.UUID, error) {
	var regs []uuid.UUID
	err := c.Model(&githubAppRow{}).Where("workspace_id = ? AND purpose = ?", uuid.UUID(ws), string(purpose)).Pluck("registration_id", &regs).Error
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("find github app: %w", err)
	}
	if len(regs) == 0 {
		return uuid.UUID{}, fmt.Errorf("%w: github app", domain.ErrNotFound)
	}
	reg := regs[0]
	if err := c.Where("registration_id = ?", reg).Delete(&githubAppRow{}).Error; err != nil {
		return uuid.UUID{}, fmt.Errorf("delete github app: %w", err)
	}
	if err := c.Where("registration_id = ?", reg).Delete(&githubInstallationRow{}).Error; err != nil {
		return uuid.UUID{}, fmt.Errorf("delete app installations: %w", err)
	}
	return reg, nil
}

// toDomain は行を App にする。持ち主の種類か用途が読めなければデータ破損で、ErrNotFound にしない。
func (row githubAppRow) toDomain() (github.App, error) {
	t, err := github.ParseAccountType(row.OwnerType)
	if err != nil {
		return github.App{}, fmt.Errorf("corrupt github app %s: %v", row.RegistrationID, err)
	}
	purpose, err := github.ParseAppPurpose(row.Purpose)
	if err != nil {
		return github.App{}, fmt.Errorf("corrupt github app %s: %v", row.RegistrationID, err)
	}
	return github.App{
		Registration: github.AppRegistrationID(row.RegistrationID), WorkspaceID: workspace.ID(row.WorkspaceID), AppID: row.AppID,
		Slug: row.Slug, Name: row.Name, HTMLURL: row.HTMLURL, ClientID: row.ClientID,
		Owner: github.Account{ID: row.OwnerID, Login: row.OwnerLogin, Type: t}, Purpose: purpose,
	}, nil
}
