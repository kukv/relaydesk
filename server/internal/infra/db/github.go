package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// githubInstallationRow はワークスペースに結んだ GitHub App のインストール。ID は GitHub が採番した値。
type githubInstallationRow struct {
	ID          int64     `gorm:"primaryKey;autoIncrement:false"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null;index:idx_github_installations_workspace"`
	Account     string    `gorm:"type:text;not null"`
	AccountType string    `gorm:"type:text;not null"`
	CreatedAt   time.Time
}

func (githubInstallationRow) TableName() string { return "github_installations" }

// githubInstallIntentRow はインストールの開始の記録(appgithub.Intent)。verified は確かめたインストールの JSON の配列。
type githubInstallIntentRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID      uuid.UUID `gorm:"type:uuid;not null;index:idx_github_install_intents_user"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null"`
	ExpiresAt   time.Time `gorm:"not null"`
	Verified    []byte    `gorm:"type:jsonb;not null"`
}

func (githubInstallIntentRow) TableName() string { return "github_install_intents" }

// githubRepositoryRow はインストールで見えるリポジトリ。ID は GitHub が採番した値。workspace_id はインストールの
// ワークスペース。polled_at は前回ポーリングした時刻。
type githubRepositoryRow struct {
	ID             int64     `gorm:"primaryKey;autoIncrement:false"`
	WorkspaceID    uuid.UUID `gorm:"type:uuid;not null;index:idx_github_repositories_workspace"`
	InstallationID int64     `gorm:"not null;index:idx_github_repositories_installation"`
	FullName       string    `gorm:"type:text;not null"`
	Private        bool      `gorm:"not null"`
	URL            string    `gorm:"column:url;type:text;not null"`
	PolledAt       *time.Time
}

func (githubRepositoryRow) TableName() string { return "github_repositories" }

// projectRepositoryRow はプロジェクトに紐づけたリポジトリ。
type projectRepositoryRow struct {
	ProjectID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	RepositoryID int64     `gorm:"primaryKey;autoIncrement:false;index:idx_project_repositories_repository"`
	WorkspaceID  uuid.UUID `gorm:"type:uuid;not null"`
	IsDefault    bool      `gorm:"not null"`
	CreatedAt    time.Time
}

func (projectRepositoryRow) TableName() string { return "project_repositories" }

// pullRequestRow は保存したプルリクエスト。(repository_id, number) で一意。github_updated_at は GitHub の updated_at
// (古い観測を見分けるため)。opened_announced は作成の変化をもう出したか。head の SHA から CI を引くため
// (repository_id, head_sha) に索引を張る。
type pullRequestRow struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID     uuid.UUID `gorm:"type:uuid;not null"`
	RepositoryID    int64     `gorm:"not null;uniqueIndex:idx_pull_requests_number,priority:1;index:idx_pull_requests_head,priority:1"`
	Number          int       `gorm:"not null;uniqueIndex:idx_pull_requests_number,priority:2"`
	Title           string    `gorm:"type:text;not null"`
	HeadRef         string    `gorm:"type:text;not null"`
	HeadSHA         string    `gorm:"column:head_sha;type:text;not null;index:idx_pull_requests_head,priority:2"`
	URL             string    `gorm:"column:url;type:text;not null"`
	State           string    `gorm:"type:text;not null"`
	Draft           bool      `gorm:"not null"`
	Review          string    `gorm:"type:text;not null"`
	GitHubUpdatedAt time.Time `gorm:"column:github_updated_at;not null"`
	OpenedAnnounced bool      `gorm:"not null;default:false"`
}

func (pullRequestRow) TableName() string { return "pull_requests" }

// pullRequestReviewRow はプルリクエストのレビュアー 1 人の最新のレビュー。
type pullRequestReviewRow struct {
	PullRequestID uuid.UUID `gorm:"type:uuid;primaryKey"`
	Reviewer      int64     `gorm:"primaryKey;autoIncrement:false"`
	WorkspaceID   uuid.UUID `gorm:"type:uuid;not null"`
	ReviewID      int64     `gorm:"not null"`
	State         string    `gorm:"type:text;not null"`
	SubmittedAt   time.Time `gorm:"not null"`
}

func (pullRequestReviewRow) TableName() string { return "pull_request_reviews" }

// commitCheckRow はコミットの 1 つの CI の最新の観測。ワークスペースはリポジトリで辿る。updated_at は観測した時刻
// (GORM に書き換えさせない)で、掃除のため索引を張る。
type commitCheckRow struct {
	RepositoryID int64     `gorm:"primaryKey;autoIncrement:false"`
	SHA          string    `gorm:"column:sha;type:text;primaryKey"`
	Key          string    `gorm:"type:text;primaryKey"`
	State        string    `gorm:"type:text;not null"`
	UpdatedAt    time.Time `gorm:"not null;autoUpdateTime:false;index:idx_commit_checks_updated"`
}

func (commitCheckRow) TableName() string { return "commit_checks" }

// taskPullRequestRow はタスクとプルリクエストの紐づけ。linked_by は紐づけた行為者の種類。プロジェクトは持たず、
// 読むときに tasks から引く(タスクを移しても今のプロジェクトになる)。
type taskPullRequestRow struct {
	TaskID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	PullRequestID uuid.UUID `gorm:"type:uuid;primaryKey;index:idx_task_pull_requests_pull_request"`
	WorkspaceID   uuid.UUID `gorm:"type:uuid;not null"`
	LinkedBy      string    `gorm:"type:text;not null"`
	CreatedAt     time.Time
}

func (taskPullRequestRow) TableName() string { return "task_pull_requests" }

// taskPullRequestUnlinkRow は手で外した紐づけの印。印があれば取り込みで紐づけ直さない。
type taskPullRequestUnlinkRow struct {
	TaskID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	PullRequestID uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID   uuid.UUID `gorm:"type:uuid;not null"`
	CreatedAt     time.Time
}

func (taskPullRequestUnlinkRow) TableName() string { return "task_pull_request_unlinks" }

// githubDeliveryRow は受信の箱の 1 件(Webhook の配信またはポーリングの観測)。受けた時点ではワークスペースが
// 分からないので持たない。seq は書いた順の通し番号で、取り込みは未処理の行を seq 順に引くため、
// processed_at IS NULL AND failed_at IS NULL の部分索引を張る。payload は受けたバイト列のまま bytea に置く。
type githubDeliveryRow struct {
	ID            string    `gorm:"type:text;primaryKey"`
	Seq           int64     `gorm:"autoIncrement;not null;uniqueIndex:idx_github_deliveries_seq;index:idx_github_deliveries_ready,where:processed_at IS NULL AND failed_at IS NULL"`
	Event         string    `gorm:"type:text;not null"`
	Payload       []byte    `gorm:"type:bytea;not null"`
	Attempts      int       `gorm:"not null"`
	NextAttemptAt time.Time `gorm:"not null"`
	ReceivedAt    time.Time `gorm:"not null"`
	ProcessedAt   *time.Time
	FailedAt      *time.Time
}

func (githubDeliveryRow) TableName() string { return "github_deliveries" }

// GitHubRepository は appgithub.Repository の実装。生の ID を受けるメソッドの理由は appgithub.Repository の doc
// コメントにある。
type GitHubRepository struct {
	DB *gorm.DB
}

var _ appgithub.Repository = (*GitHubRepository)(nil)

func NewGitHubRepository(gdb *gorm.DB) *GitHubRepository {
	return &GitHubRepository{DB: gdb}
}

// ---- インストール

type installationJSON struct {
	ID          int64  `json:"id"`
	Account     string `json:"account"`
	AccountType string `json:"accountType"`
}

func (r *GitHubRepository) CreateIntent(ctx context.Context, i appgithub.Intent) error {
	verified, err := encodeInstallations(i.Verified)
	if err != nil {
		return err
	}
	row := githubInstallIntentRow{
		ID: i.ID, UserID: uuid.UUID(i.User), WorkspaceID: uuid.UUID(i.Workspace), ExpiresAt: i.ExpiresAt, Verified: verified,
	}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("create install intent: %w", err)
	}
	return nil
}

func encodeInstallations(ins []github.Installation) ([]byte, error) {
	out := make([]installationJSON, 0, len(ins))
	for _, in := range ins {
		out = append(out, installationJSON{ID: int64(in.ID), Account: in.Account, AccountType: string(in.AccountType)})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal installations: %w", err)
	}
	return b, nil
}

func (r *GitHubRepository) LatestIntent(ctx context.Context, uid user.ID, now time.Time) (appgithub.Intent, error) {
	var row githubInstallIntentRow
	err := conn(ctx, r.DB).Where("user_id = ? AND expires_at > ?", uuid.UUID(uid), now).
		Order("expires_at DESC, id DESC").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return appgithub.Intent{}, fmt.Errorf("%w: install intent", domain.ErrNotFound)
	}
	if err != nil {
		return appgithub.Intent{}, fmt.Errorf("find install intent: %w", err)
	}
	var raw []installationJSON
	if err := json.Unmarshal(row.Verified, &raw); err != nil {
		return appgithub.Intent{}, fmt.Errorf("corrupt install intent %s: %v", row.ID, err)
	}
	verified := make([]github.Installation, 0, len(raw))
	for _, j := range raw {
		t, err := github.ParseAccountType(j.AccountType)
		if err != nil {
			return appgithub.Intent{}, fmt.Errorf("corrupt install intent %s: %v", row.ID, err)
		}
		verified = append(verified, github.Installation{ID: github.InstallationID(j.ID), Account: j.Account, AccountType: t})
	}
	return appgithub.Intent{
		ID: row.ID, User: user.ID(row.UserID), Workspace: workspace.ID(row.WorkspaceID), ExpiresAt: row.ExpiresAt, Verified: verified,
	}, nil
}

func (r *GitHubRepository) SetVerified(ctx context.Context, id uuid.UUID, ins []github.Installation) error {
	verified, err := encodeInstallations(ins)
	if err != nil {
		return err
	}
	res := conn(ctx, r.DB).Model(&githubInstallIntentRow{}).Where("id = ?", id).Update("verified", verified)
	if res.Error != nil {
		return fmt.Errorf("set verified installations: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: install intent", domain.ErrNotFound)
	}
	return nil
}

func (r *GitHubRepository) PurgeIntents(ctx context.Context, now time.Time) (int64, error) {
	res := conn(ctx, r.DB).Where("expires_at <= ?", now).Delete(&githubInstallIntentRow{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge install intents: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *GitHubRepository) TakeIntent(ctx context.Context, id uuid.UUID) error {
	res := conn(ctx, r.DB).Where("id = ?", id).Delete(&githubInstallIntentRow{})
	if res.Error != nil {
		return fmt.Errorf("take install intent: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: install intent", domain.ErrNotFound)
	}
	return nil
}

// BindInstallation は、別のワークスペースの行を書き換えない条件付きの upsert で結ぶ(並行して結んでも、
// 片方だけが通り、もう片方は ErrConflict になる)。
func (r *GitHubRepository) BindInstallation(ctx context.Context, in github.Installation, repos []github.Repository) error {
	c := conn(ctx, r.DB)
	res := c.Exec(`INSERT INTO github_installations (id, workspace_id, account, account_type, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET account = excluded.account, account_type = excluded.account_type
		WHERE github_installations.workspace_id = excluded.workspace_id`,
		int64(in.ID), uuid.UUID(in.WorkspaceID), in.Account, string(in.AccountType), time.Now())
	if res.Error != nil {
		return fmt.Errorf("bind installation: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: installation is bound to another workspace", domain.ErrConflict)
	}
	var current []int64
	if err := c.Model(&githubRepositoryRow{}).Where("installation_id = ?", int64(in.ID)).Pluck("id", &current).Error; err != nil {
		return fmt.Errorf("list installation repositories: %w", err)
	}
	want := make(map[int64]bool, len(repos))
	for _, repo := range repos {
		want[int64(repo.ID)] = true
	}
	var gone []int64
	for _, id := range current {
		if !want[id] {
			gone = append(gone, id)
		}
	}
	if err := removeRepositories(c, in.ID, gone); err != nil {
		return err
	}
	return upsertRepositories(c, in.WorkspaceID, in.ID, repos)
}

// upsertRepositories はリポジトリを足し、あれば名前などを上書きする。ワークスペースはいつもインストールのもの。
// 別のワークスペースから移ってきたリポジトリ(移譲)は、元のワークスペースのプロジェクトの紐づけと PR を先に消す。
func upsertRepositories(c *gorm.DB, ws workspace.ID, inst github.InstallationID, repos []github.Repository) error {
	if len(repos) == 0 {
		return nil
	}
	rows := make([]githubRepositoryRow, 0, len(repos))
	ids := make([]int64, 0, len(repos))
	for _, repo := range repos {
		rows = append(rows, githubRepositoryRow{
			ID: int64(repo.ID), WorkspaceID: uuid.UUID(ws), InstallationID: int64(inst), FullName: repo.FullName,
			Private: repo.Private, URL: repo.URL,
		})
		ids = append(ids, int64(repo.ID))
	}
	if err := c.Where("repository_id IN ? AND workspace_id <> ?", ids, uuid.UUID(ws)).Delete(&projectRepositoryRow{}).Error; err != nil {
		return fmt.Errorf("delete moved repository links: %w", err)
	}
	if err := resetPollingIfUnbound(c, ids); err != nil {
		return err
	}
	if err := dropMovedPullRequests(c, ws, ids); err != nil {
		return err
	}
	err := c.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"workspace_id", "installation_id", "full_name", "private", "url"}),
	}).Create(&rows).Error
	if err != nil {
		return fmt.Errorf("save repositories: %w", err)
	}
	return nil
}

// resetPollingIfUnbound は、リポジトリ ids のうちどのプロジェクトにも紐づかなくなったものの polled_at を消す。
// 紐づけ直した後の最初のポーリングを基準線(変化を出さない)にし、外れていた間の PR で出来事を出さないため。
func resetPollingIfUnbound(c *gorm.DB, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	err := c.Exec(`UPDATE github_repositories SET polled_at = NULL WHERE id IN ? AND polled_at IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM project_repositories p WHERE p.repository_id = github_repositories.id)`, ids).Error
	if err != nil {
		return fmt.Errorf("reset polled_at: %w", err)
	}
	return nil
}

// dropMovedPullRequests はリポジトリ ids の、ws 以外のワークスペースの PR と、そのレビュー・タスクとの紐づけ・
// 外した印を消す。移った先のワークスペースから元のワークスペースの PR を読ませないため。
func dropMovedPullRequests(c *gorm.DB, ws workspace.ID, ids []int64) error {
	var prs []uuid.UUID
	err := c.Model(&pullRequestRow{}).Where("repository_id IN ? AND workspace_id <> ?", ids, uuid.UUID(ws)).Pluck("id", &prs).Error
	if err != nil {
		return fmt.Errorf("list moved pull requests: %w", err)
	}
	if len(prs) == 0 {
		return nil
	}
	for _, m := range []any{&pullRequestReviewRow{}, &taskPullRequestRow{}, &taskPullRequestUnlinkRow{}} {
		if err := c.Where("pull_request_id IN ?", prs).Delete(m).Error; err != nil {
			return fmt.Errorf("delete moved pull request children: %w", err)
		}
	}
	if err := c.Where("id IN ?", prs).Delete(&pullRequestRow{}).Error; err != nil {
		return fmt.Errorf("delete moved pull requests: %w", err)
	}
	return nil
}

// removeRepositories はインストール inst のリポジトリ ids と、そのプロジェクトの紐づけを消す。プルリクエストと
// タスクの紐づけは残す。
func removeRepositories(c *gorm.DB, inst github.InstallationID, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	owned := c.Session(&gorm.Session{NewDB: true}).Model(&githubRepositoryRow{}).Select("id").
		Where("installation_id = ? AND id IN ?", int64(inst), ids)
	if err := c.Where("repository_id IN (?)", owned).Delete(&projectRepositoryRow{}).Error; err != nil {
		return fmt.Errorf("delete project repositories: %w", err)
	}
	if err := c.Where("installation_id = ? AND id IN ?", int64(inst), ids).Delete(&githubRepositoryRow{}).Error; err != nil {
		return fmt.Errorf("delete repositories: %w", err)
	}
	return nil
}

func (r *GitHubRepository) InstallationWorkspaces(ctx context.Context, ids []github.InstallationID) (map[github.InstallationID]workspace.ID, error) {
	out := map[github.InstallationID]workspace.ID{}
	if len(ids) == 0 {
		return out, nil
	}
	raw := make([]int64, 0, len(ids))
	for _, id := range ids {
		raw = append(raw, int64(id))
	}
	var rows []githubInstallationRow
	if err := conn(ctx, r.DB).Select("id", "workspace_id").Where("id IN ?", raw).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("find installation workspaces: %w", err)
	}
	for _, row := range rows {
		out[github.InstallationID(row.ID)] = workspace.ID(row.WorkspaceID)
	}
	return out, nil
}

func (r *GitHubRepository) Installations(ctx context.Context, ws access.WorkspaceScope) ([]appgithub.InstallationView, error) {
	var rows []struct {
		Row             githubInstallationRow `gorm:"embedded"`
		RepositoryCount int
	}
	err := conn(ctx, r.DB).Raw(`SELECT i.*, (SELECT count(*) FROM github_repositories g WHERE g.installation_id = i.id) AS repository_count
		FROM github_installations i WHERE i.workspace_id = ? ORDER BY i.account, i.id`, ws.WorkspaceID()).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list installations: %w", err)
	}
	out := make([]appgithub.InstallationView, 0, len(rows))
	for _, row := range rows {
		in, err := row.Row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, appgithub.InstallationView{Installation: in, RepositoryCount: row.RepositoryCount})
	}
	return out, nil
}

func (row githubInstallationRow) toDomain() (github.Installation, error) {
	t, err := github.ParseAccountType(row.AccountType)
	if err != nil {
		return github.Installation{}, fmt.Errorf("corrupt installation %d: %v", row.ID, err)
	}
	return github.Installation{
		ID: github.InstallationID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), Account: row.Account, AccountType: t,
	}, nil
}

func (r *GitHubRepository) DeleteInstallation(ctx context.Context, id github.InstallationID) error {
	c := conn(ctx, r.DB)
	var ids []int64
	if err := c.Model(&githubRepositoryRow{}).Where("installation_id = ?", int64(id)).Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("list installation repositories: %w", err)
	}
	if err := removeRepositories(c, id, ids); err != nil {
		return err
	}
	if err := c.Where("id = ?", int64(id)).Delete(&githubInstallationRow{}).Error; err != nil {
		return fmt.Errorf("delete installation: %w", err)
	}
	return nil
}

func (r *GitHubRepository) AddRepositories(ctx context.Context, id github.InstallationID, repos []github.Repository) error {
	c := conn(ctx, r.DB)
	var row githubInstallationRow
	err := c.Where("id = ?", int64(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("%w: installation", domain.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("find installation: %w", err)
	}
	return upsertRepositories(c, workspace.ID(row.WorkspaceID), id, repos)
}

func (r *GitHubRepository) RemoveRepositories(ctx context.Context, id github.InstallationID, ids []github.RepositoryID) error {
	raw := make([]int64, 0, len(ids))
	for _, x := range ids {
		raw = append(raw, int64(x))
	}
	return removeRepositories(conn(ctx, r.DB), id, raw)
}

// ---- リポジトリ

func (row githubRepositoryRow) toDomain() github.Repository {
	return github.Repository{
		ID: github.RepositoryID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), Installation: github.InstallationID(row.InstallationID),
		FullName: row.FullName, Private: row.Private, URL: row.URL,
	}
}

func (r *GitHubRepository) WorkspaceRepositories(ctx context.Context, ws access.WorkspaceScope) ([]github.Repository, error) {
	var rows []githubRepositoryRow
	if err := conn(ctx, r.DB).Where("workspace_id = ?", ws.WorkspaceID()).Order("full_name, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	out := make([]github.Repository, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.toDomain())
	}
	return out, nil
}

func (r *GitHubRepository) FindRepositoryByName(ctx context.Context, ws access.WorkspaceScope, fullName string) (github.Repository, error) {
	var row githubRepositoryRow
	err := conn(ctx, r.DB).Where("workspace_id = ? AND lower(full_name) = lower(?)", ws.WorkspaceID(), fullName).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return github.Repository{}, fmt.Errorf("%w: repository", domain.ErrNotFound)
	}
	if err != nil {
		return github.Repository{}, fmt.Errorf("find repository: %w", err)
	}
	return row.toDomain(), nil
}

func (r *GitHubRepository) ProjectRepositories(ctx context.Context, ps access.ProjectScope) ([]appgithub.ProjectRepository, error) {
	var rows []struct {
		Row       githubRepositoryRow `gorm:"embedded"`
		IsDefault bool
	}
	ws := ps.Workspace().WorkspaceID()
	err := conn(ctx, r.DB).Raw(`SELECT g.*, p.is_default FROM project_repositories p
		JOIN github_repositories g ON g.id = p.repository_id AND g.workspace_id = p.workspace_id
		WHERE p.workspace_id = ? AND p.project_id = ? ORDER BY g.full_name, g.id`, ws, ps.ProjectID()).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list project repositories: %w", err)
	}
	out := make([]appgithub.ProjectRepository, 0, len(rows))
	for _, row := range rows {
		out = append(out, appgithub.ProjectRepository{Repository: row.Row.toDomain(), Default: row.IsDefault})
	}
	return out, nil
}

func (r *GitHubRepository) SetProjectRepositories(ctx context.Context, ps access.ProjectScope, rs []appgithub.ProjectRepository) error {
	c := conn(ctx, r.DB)
	ws, pid := ps.Workspace().WorkspaceID(), ps.ProjectID()
	want := make(map[int64]bool, len(rs))
	for _, x := range rs {
		want[int64(x.Repository.ID)] = x.Default
	}
	if len(want) > 0 {
		ids := make([]int64, 0, len(want))
		for id := range want {
			ids = append(ids, id)
		}
		var n int64
		if err := c.Model(&githubRepositoryRow{}).Where("workspace_id = ? AND id IN ?", ws, ids).Count(&n).Error; err != nil {
			return fmt.Errorf("check repositories: %w", err)
		}
		if n != int64(len(ids)) {
			return fmt.Errorf("%w: unknown repository", domain.ErrValidation)
		}
	}
	var current []projectRepositoryRow
	if err := c.Where("workspace_id = ? AND project_id = ?", ws, pid).Find(&current).Error; err != nil {
		return fmt.Errorf("list project repositories: %w", err)
	}
	have := make(map[int64]bool, len(current))
	var removed []int64
	for _, row := range current {
		have[row.RepositoryID] = true
		def, keep := want[row.RepositoryID]
		switch {
		case !keep:
			err := c.Where("project_id = ? AND repository_id = ?", pid, row.RepositoryID).Delete(&projectRepositoryRow{}).Error
			if err != nil {
				return fmt.Errorf("delete project repository: %w", err)
			}
			removed = append(removed, row.RepositoryID)
		case def != row.IsDefault:
			err := c.Model(&projectRepositoryRow{}).Where("project_id = ? AND repository_id = ?", pid, row.RepositoryID).
				Update("is_default", def).Error
			if err != nil {
				return fmt.Errorf("update project repository: %w", err)
			}
		}
	}
	if err := resetPollingIfUnbound(c, removed); err != nil {
		return err
	}
	var add []projectRepositoryRow
	for _, x := range rs {
		id := int64(x.Repository.ID)
		if have[id] {
			continue
		}
		have[id] = true
		add = append(add, projectRepositoryRow{ProjectID: pid, RepositoryID: id, WorkspaceID: ws, IsDefault: x.Default})
	}
	if len(add) > 0 {
		if err := c.Create(&add).Error; err != nil {
			return fmt.Errorf("add project repositories: %w", err)
		}
	}
	return nil
}

func (r *GitHubRepository) BoundRepository(ctx context.Context, id github.RepositoryID) (github.Repository, []project.ID, error) {
	c := conn(ctx, r.DB)
	var row githubRepositoryRow
	err := c.Where("id = ?", int64(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return github.Repository{}, nil, fmt.Errorf("%w: repository", domain.ErrNotFound)
	}
	if err != nil {
		return github.Repository{}, nil, fmt.Errorf("find repository: %w", err)
	}
	var raw []uuid.UUID
	err = c.Model(&projectRepositoryRow{}).Where("repository_id = ? AND workspace_id = ?", row.ID, row.WorkspaceID).
		Order("project_id").Pluck("project_id", &raw).Error
	if err != nil {
		return github.Repository{}, nil, fmt.Errorf("list bound projects: %w", err)
	}
	pids := make([]project.ID, 0, len(raw))
	for _, u := range raw {
		pids = append(pids, project.ID(u))
	}
	return row.toDomain(), pids, nil
}

func (r *GitHubRepository) PolledRepositories(ctx context.Context) ([]appgithub.PolledRepository, error) {
	c := conn(ctx, r.DB)
	var rows []githubRepositoryRow
	bound := c.Session(&gorm.Session{NewDB: true}).Model(&projectRepositoryRow{}).Select("repository_id")
	if err := c.Where("id IN (?)", bound).Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list polled repositories: %w", err)
	}
	out := make([]appgithub.PolledRepository, 0, len(rows))
	for _, row := range rows {
		p := appgithub.PolledRepository{Repository: row.toDomain()}
		if row.PolledAt != nil {
			p.PolledAt = *row.PolledAt
		}
		out = append(out, p)
	}
	return out, nil
}

func (r *GitHubRepository) MarkPolled(ctx context.Context, id github.RepositoryID, at time.Time) error {
	if err := conn(ctx, r.DB).Model(&githubRepositoryRow{}).Where("id = ?", int64(id)).Update("polled_at", at).Error; err != nil {
		return fmt.Errorf("mark repository polled: %w", err)
	}
	return nil
}

// ---- プルリクエスト

func toPullRequestRow(p github.PullRequest) pullRequestRow {
	return pullRequestRow{
		ID: uuid.UUID(p.ID), WorkspaceID: uuid.UUID(p.WorkspaceID), RepositoryID: int64(p.Repository), Number: p.Number,
		Title: p.Title, HeadRef: p.HeadRef, HeadSHA: p.HeadSHA, URL: p.URL, State: string(p.State), Draft: p.Draft,
		Review: string(p.Review), GitHubUpdatedAt: p.UpdatedAt, OpenedAnnounced: p.OpenedAnnounced,
	}
}

func (row pullRequestRow) toDomain() (github.PullRequest, error) {
	state, err := github.ParsePRState(row.State)
	if err != nil {
		return github.PullRequest{}, fmt.Errorf("corrupt pull request %s: %v", row.ID, err)
	}
	review, err := github.ParseReviewDecision(row.Review)
	if err != nil {
		return github.PullRequest{}, fmt.Errorf("corrupt pull request %s: %v", row.ID, err)
	}
	return github.PullRequest{
		ID: github.PullRequestID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), Repository: github.RepositoryID(row.RepositoryID),
		Number: row.Number, Title: row.Title, HeadRef: row.HeadRef, HeadSHA: row.HeadSHA, URL: row.URL, State: state,
		Draft: row.Draft, UpdatedAt: row.GitHubUpdatedAt, Review: review, OpenedAnnounced: row.OpenedAnnounced,
	}, nil
}

func (r *GitHubRepository) FindPullRequestForUpdate(ctx context.Context, repo github.RepositoryID, number int) (github.PullRequest, error) {
	var row pullRequestRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("repository_id = ? AND number = ?", int64(repo), number).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return github.PullRequest{}, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	if err != nil {
		return github.PullRequest{}, fmt.Errorf("find pull request: %w", err)
	}
	return row.toDomain()
}

func (r *GitHubRepository) SavePullRequest(ctx context.Context, p github.PullRequest) error {
	row := toPullRequestRow(p)
	err := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"title", "head_ref", "head_sha", "url", "state", "draft", "review", "github_updated_at", "opened_announced"}),
	}).Create(&row).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return fmt.Errorf("%w: pull request already exists", domain.ErrConflict)
	}
	if err != nil {
		return fmt.Errorf("save pull request: %w", err)
	}
	return nil
}

func (r *GitHubRepository) Reviews(ctx context.Context, id github.PullRequestID) (map[int64]github.ReviewObservation, error) {
	var rows []pullRequestReviewRow
	if err := conn(ctx, r.DB).Where("pull_request_id = ?", uuid.UUID(id)).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list reviews: %w", err)
	}
	out := make(map[int64]github.ReviewObservation, len(rows))
	for _, row := range rows {
		s, err := github.ParseReviewState(row.State)
		if err != nil {
			return nil, fmt.Errorf("corrupt review %s/%d: %v", row.PullRequestID, row.Reviewer, err)
		}
		out[row.Reviewer] = github.ReviewObservation{Reviewer: row.Reviewer, ReviewID: row.ReviewID, State: s, SubmittedAt: row.SubmittedAt}
	}
	return out, nil
}

func (r *GitHubRepository) SaveReviews(ctx context.Context, id github.PullRequestID, latest map[int64]github.ReviewObservation) error {
	c := conn(ctx, r.DB)
	var ws []uuid.UUID
	if err := c.Model(&pullRequestRow{}).Where("id = ?", uuid.UUID(id)).Pluck("workspace_id", &ws).Error; err != nil {
		return fmt.Errorf("find pull request: %w", err)
	}
	if len(ws) == 0 {
		return fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	keep := make([]int64, 0, len(latest))
	rows := make([]pullRequestReviewRow, 0, len(latest))
	for reviewer, o := range latest {
		keep = append(keep, reviewer)
		rows = append(rows, pullRequestReviewRow{
			PullRequestID: uuid.UUID(id), Reviewer: reviewer, WorkspaceID: ws[0], ReviewID: o.ReviewID, State: string(o.State), SubmittedAt: o.SubmittedAt,
		})
	}
	del := c.Where("pull_request_id = ?", uuid.UUID(id))
	if len(keep) > 0 {
		del = del.Where("reviewer NOT IN ?", keep)
	}
	if err := del.Delete(&pullRequestReviewRow{}).Error; err != nil {
		return fmt.Errorf("delete reviews: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}
	err := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "pull_request_id"}, {Name: "reviewer"}},
		DoUpdates: clause.AssignmentColumns([]string{"review_id", "state", "submitted_at"}),
	}).Create(&rows).Error
	if err != nil {
		return fmt.Errorf("save reviews: %w", err)
	}
	return nil
}

func (r *GitHubRepository) SaveCheck(ctx context.Context, c github.CheckObservation) error {
	err := conn(ctx, r.DB).Exec(`INSERT INTO commit_checks (repository_id, sha, key, state, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (repository_id, sha, key) DO UPDATE SET state = excluded.state, updated_at = excluded.updated_at
		WHERE commit_checks.updated_at <= excluded.updated_at`,
		int64(c.Repository), c.SHA, c.Key, string(c.State), c.UpdatedAt).Error
	if err != nil {
		return fmt.Errorf("save check: %w", err)
	}
	return nil
}

func (r *GitHubRepository) ChecksFor(ctx context.Context, repo github.RepositoryID, sha string) ([]github.CheckObservation, error) {
	return checksFor(conn(ctx, r.DB), repo, sha)
}

func checksFor(c *gorm.DB, repo github.RepositoryID, sha string) ([]github.CheckObservation, error) {
	var rows []commitCheckRow
	if err := c.Where("repository_id = ? AND sha = ?", int64(repo), sha).Order("key").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list checks: %w", err)
	}
	out := make([]github.CheckObservation, 0, len(rows))
	for _, row := range rows {
		s, err := github.ParseCheckState(row.State)
		if err != nil {
			return nil, fmt.Errorf("corrupt check %d/%s/%s: %v", row.RepositoryID, row.SHA, row.Key, err)
		}
		out = append(out, github.CheckObservation{Repository: repo, SHA: row.SHA, Key: row.Key, State: s, UpdatedAt: row.UpdatedAt})
	}
	return out, nil
}

func (r *GitHubRepository) PullRequestsWithHead(ctx context.Context, repo github.RepositoryID, sha string) ([]github.PullRequest, error) {
	var rows []pullRequestRow
	if err := conn(ctx, r.DB).Where("repository_id = ? AND head_sha = ?", int64(repo), sha).Order("number").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list pull requests with head: %w", err)
	}
	out := make([]github.PullRequest, 0, len(rows))
	for _, row := range rows {
		p, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// ---- 紐づけ

func (r *GitHubRepository) LinkedTaskIDs(ctx context.Context, id github.PullRequestID) ([]appgithub.LinkedTask, error) {
	var rows []struct {
		TaskID    uuid.UUID
		ProjectID uuid.UUID
	}
	err := conn(ctx, r.DB).Raw(`SELECT l.task_id, t.project_id FROM task_pull_requests l
		JOIN tasks t ON t.id = l.task_id AND t.workspace_id = l.workspace_id
		WHERE l.pull_request_id = ? ORDER BY l.task_id`, uuid.UUID(id)).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list linked tasks: %w", err)
	}
	out := make([]appgithub.LinkedTask, 0, len(rows))
	for _, row := range rows {
		out = append(out, appgithub.LinkedTask{Task: task.ID(row.TaskID), Project: project.ID(row.ProjectID)})
	}
	return out, nil
}

func (r *GitHubRepository) Link(ctx context.Context, ws workspace.ID, t task.ID, pr github.PullRequestID, by activity.ActorKind) (bool, error) {
	row := taskPullRequestRow{TaskID: uuid.UUID(t), PullRequestID: uuid.UUID(pr), WorkspaceID: uuid.UUID(ws), LinkedBy: string(by)}
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return false, fmt.Errorf("link pull request: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

// taskInProject はスコープのプロジェクトにタスク t があるかを見る副問い合わせ(EXISTS に渡す)。
func (r *GitHubRepository) taskInProject(ctx context.Context, ps access.ProjectScope, t task.ID) *gorm.DB {
	return inTaskProject(conn(ctx, r.DB).Model(&taskRow{}).Select("1"), ps).Where("tasks.id = ?", uuid.UUID(t))
}

func (r *GitHubRepository) Unlink(ctx context.Context, ps access.ProjectScope, t task.ID, pr github.PullRequestID) (bool, error) {
	c := conn(ctx, r.DB)
	ws := ps.Workspace().WorkspaceID()
	res := c.Where("task_id = ? AND pull_request_id = ? AND workspace_id = ? AND EXISTS (?)", uuid.UUID(t), uuid.UUID(pr), ws, r.taskInProject(ctx, ps, t)).
		Delete(&taskPullRequestRow{})
	if res.Error != nil {
		return false, fmt.Errorf("unlink pull request: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	mark := taskPullRequestUnlinkRow{TaskID: uuid.UUID(t), PullRequestID: uuid.UUID(pr), WorkspaceID: ws}
	if err := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&mark).Error; err != nil {
		return false, fmt.Errorf("mark pull request unlinked: %w", err)
	}
	return true, nil
}

func (r *GitHubRepository) IsUnlinked(ctx context.Context, t task.ID, pr github.PullRequestID) (bool, error) {
	var n int64
	err := conn(ctx, r.DB).Model(&taskPullRequestUnlinkRow{}).Where("task_id = ? AND pull_request_id = ?", uuid.UUID(t), uuid.UUID(pr)).Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("find unlink mark: %w", err)
	}
	return n > 0, nil
}

func (r *GitHubRepository) ClearUnlink(ctx context.Context, t task.ID, pr github.PullRequestID) error {
	err := conn(ctx, r.DB).Where("task_id = ? AND pull_request_id = ?", uuid.UUID(t), uuid.UUID(pr)).Delete(&taskPullRequestUnlinkRow{}).Error
	if err != nil {
		return fmt.Errorf("clear unlink mark: %w", err)
	}
	return nil
}

// TaskPullRequests はリポジトリを外した後のプルリクエストも返す(CountForTask と同じ行を数えるため)。そのとき
// Repository は ID だけを持つ。
func (r *GitHubRepository) TaskPullRequests(ctx context.Context, ps access.ProjectScope, t task.ID) ([]appgithub.PullRequestView, error) {
	c := conn(ctx, r.DB)
	var rows []struct {
		Row                pullRequestRow `gorm:"embedded"`
		RepoWorkspaceID    *uuid.UUID
		RepoInstallationID *int64
		RepoFullName       *string
		RepoPrivate        *bool
		RepoURL            *string
	}
	err := c.Raw(`SELECT p.*, g.workspace_id AS repo_workspace_id, g.installation_id AS repo_installation_id,
			g.full_name AS repo_full_name, g.private AS repo_private, g.url AS repo_url
		FROM task_pull_requests l
		JOIN pull_requests p ON p.id = l.pull_request_id AND p.workspace_id = l.workspace_id
		LEFT JOIN github_repositories g ON g.id = p.repository_id AND g.workspace_id = p.workspace_id
		WHERE l.task_id = ? AND l.workspace_id = ? AND EXISTS (?)
		ORDER BY p.repository_id, p.number`, uuid.UUID(t), ps.Workspace().WorkspaceID(), r.taskInProject(ctx, ps, t)).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list task pull requests: %w", err)
	}
	out := make([]appgithub.PullRequestView, 0, len(rows))
	for _, row := range rows {
		p, err := row.Row.toDomain()
		if err != nil {
			return nil, err
		}
		repo := github.Repository{ID: p.Repository}
		if row.RepoFullName != nil {
			repo = githubRepositoryRow{
				ID: row.Row.RepositoryID, WorkspaceID: *row.RepoWorkspaceID, InstallationID: *row.RepoInstallationID,
				FullName: *row.RepoFullName, Private: *row.RepoPrivate, URL: *row.RepoURL,
			}.toDomain()
		}
		checks, err := checksFor(c, p.Repository, p.HeadSHA)
		if err != nil {
			return nil, err
		}
		out = append(out, appgithub.PullRequestView{PullRequest: p, Repository: repo, CI: github.AggregateCI(checks)})
	}
	return out, nil
}

func (r *GitHubRepository) CountForTask(ctx context.Context, ps access.ProjectScope, t task.ID) (github.PullRequestCounts, error) {
	counts, err := r.CountsForTasks(ctx, ps, []task.ID{t})
	if err != nil {
		return github.PullRequestCounts{}, err
	}
	return counts[t], nil
}

func (r *GitHubRepository) CountsForTasks(ctx context.Context, ps access.ProjectScope, ids []task.ID) (map[task.ID]github.PullRequestCounts, error) {
	out := map[task.ID]github.PullRequestCounts{}
	if len(ids) == 0 {
		return out, nil
	}
	raw := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		raw = append(raw, uuid.UUID(id))
	}
	var rows []struct {
		TaskID                      uuid.UUID
		Open, Draft, Merged, Closed int
	}
	open, merged, closed := string(github.PRStateOpen), string(github.PRStateMerged), string(github.PRStateClosed)
	err := conn(ctx, r.DB).Raw(`SELECT l.task_id,
			count(*) FILTER (WHERE p.state = ? AND NOT p.draft) AS open,
			count(*) FILTER (WHERE p.state = ? AND p.draft) AS draft,
			count(*) FILTER (WHERE p.state = ?) AS merged,
			count(*) FILTER (WHERE p.state = ?) AS closed
		FROM task_pull_requests l
		JOIN pull_requests p ON p.id = l.pull_request_id AND p.workspace_id = l.workspace_id
		JOIN tasks ON tasks.id = l.task_id AND tasks.workspace_id = l.workspace_id
		WHERE tasks.workspace_id = ? AND tasks.project_id = ? AND l.task_id IN ?
		GROUP BY l.task_id`,
		open, open, merged, closed, ps.Workspace().WorkspaceID(), ps.ProjectID(), raw).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("count task pull requests: %w", err)
	}
	for _, row := range rows {
		out[task.ID(row.TaskID)] = github.PullRequestCounts{Open: row.Open, Draft: row.Draft, Merged: row.Merged, Closed: row.Closed}
	}
	return out, nil
}

// ---- 受信の箱

func (r *GitHubRepository) InsertDelivery(ctx context.Context, d appgithub.Delivery) (bool, error) {
	row := githubDeliveryRow{
		ID: d.ID, Event: d.Event, Payload: d.Payload, Attempts: d.Attempts, NextAttemptAt: d.ReceivedAt, ReceivedAt: d.ReceivedAt,
	}
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).Create(&row)
	if res.Error != nil {
		return false, fmt.Errorf("insert delivery: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

func (r *GitHubRepository) ReadyDeliveries(ctx context.Context, now time.Time, limit int) ([]appgithub.Delivery, error) {
	var rows []githubDeliveryRow
	err := conn(ctx, r.DB).Where("processed_at IS NULL AND failed_at IS NULL AND next_attempt_at <= ?", now).
		Order("seq").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list ready deliveries: %w", err)
	}
	out := make([]appgithub.Delivery, 0, len(rows))
	for _, row := range rows {
		out = append(out, appgithub.Delivery{ID: row.ID, Event: row.Event, Payload: row.Payload, Attempts: row.Attempts, ReceivedAt: row.ReceivedAt})
	}
	return out, nil
}

func (r *GitHubRepository) MarkDeliveryProcessed(ctx context.Context, id string, at time.Time) error {
	if err := conn(ctx, r.DB).Model(&githubDeliveryRow{}).Where("id = ?", id).Update("processed_at", at).Error; err != nil {
		return fmt.Errorf("mark delivery processed: %w", err)
	}
	return nil
}

func (r *GitHubRepository) MarkDeliveryFailed(ctx context.Context, id string, attempts int, next time.Time, final bool, at time.Time) error {
	set := map[string]any{"attempts": attempts, "next_attempt_at": next}
	if final {
		set["failed_at"] = at
	}
	if err := conn(ctx, r.DB).Model(&githubDeliveryRow{}).Where("id = ?", id).Updates(set).Error; err != nil {
		return fmt.Errorf("mark delivery failed: %w", err)
	}
	return nil
}

func (r *GitHubRepository) PurgeDeliveries(ctx context.Context, before time.Time) (int64, error) {
	res := conn(ctx, r.DB).Where("processed_at < ? OR failed_at < ?", before, before).Delete(&githubDeliveryRow{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge deliveries: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *GitHubRepository) PurgeChecks(ctx context.Context, before time.Time) (int64, error) {
	res := conn(ctx, r.DB).Where("updated_at < ?", before).Delete(&commitCheckRow{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge checks: %w", res.Error)
	}
	return res.RowsAffected, nil
}
