package db

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// githubInstallationRow はワークスペースの App の持ち主のアカウントのインストール。ID は GitHub が採番した値。
// registration_id は App の登録、workspace_id はその App のワークスペース。polled_at は前回ポーリングした時刻で、
// 記録し直しても変えない。
type githubInstallationRow struct {
	ID             int64     `gorm:"primaryKey;autoIncrement:false"`
	RegistrationID uuid.UUID `gorm:"type:uuid;not null;index:idx_github_installations_registration"`
	WorkspaceID    uuid.UUID `gorm:"type:uuid;not null;index:idx_github_installations_workspace"`
	AccountID      int64     `gorm:"not null"`
	Account        string    `gorm:"type:text;not null"`
	AccountType    string    `gorm:"type:text;not null"`
	PolledAt       *time.Time
	CreatedAt      time.Time
}

func (githubInstallationRow) TableName() string { return "github_installations" }

// pullRequestRow は保存したプルリクエスト。ワークスペースごとに持ち、(workspace_id, repository_id, number) で一意
// (同じリポジトリの同じプルリクエストでも、ワークスペースが違えば別の行)。repository_name は owner/repo。
// github_updated_at は GitHub の updated_at(古い観測を見分けるため)。opened_announced は作成の変化をもう出したか。
// comment_id は PR に書いた連携のコメントの ID(まだ無ければ 0)で、SavePullRequest では書き換えない。
// author_id・author_login・author_is_bot は作者(author_id が 0 なら分からない。作者を持つ前に保存した行も 0)。
// head の SHA から CI を引くため (workspace_id, repository_id, head_sha) に索引を張る。
type pullRequestRow struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID     uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_pull_requests_number,priority:1;index:idx_pull_requests_head,priority:1"`
	RepositoryID    int64     `gorm:"not null;uniqueIndex:idx_pull_requests_number,priority:2;index:idx_pull_requests_head,priority:2"`
	RepositoryName  string    `gorm:"type:text;not null;default:''"`
	Number          int       `gorm:"not null;uniqueIndex:idx_pull_requests_number,priority:3"`
	Title           string    `gorm:"type:text;not null"`
	HeadRef         string    `gorm:"type:text;not null"`
	HeadSHA         string    `gorm:"column:head_sha;type:text;not null;index:idx_pull_requests_head,priority:3"`
	URL             string    `gorm:"column:url;type:text;not null"`
	State           string    `gorm:"type:text;not null"`
	Draft           bool      `gorm:"not null"`
	AuthorID        int64     `gorm:"not null;default:0"`
	AuthorLogin     string    `gorm:"type:text;not null;default:''"`
	AuthorIsBot     bool      `gorm:"not null;default:false"`
	Review          string    `gorm:"type:text;not null"`
	GitHubUpdatedAt time.Time `gorm:"column:github_updated_at;not null"`
	OpenedAnnounced bool      `gorm:"not null;default:false"`
	CommentID       int64     `gorm:"not null;default:0"`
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

// commitCheckRow はワークスペースの、コミットの 1 つの CI の最新の観測。updated_at は観測した時刻(GORM に書き換え
// させない)で、掃除のため索引を張る。
type commitCheckRow struct {
	WorkspaceID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	RepositoryID int64     `gorm:"primaryKey;autoIncrement:false"`
	SHA          string    `gorm:"column:sha;type:text;primaryKey"`
	Key          string    `gorm:"type:text;primaryKey"`
	State        string    `gorm:"type:text;not null"`
	UpdatedAt    time.Time `gorm:"not null;autoUpdateTime:false;index:idx_commit_checks_updated"`
}

func (commitCheckRow) TableName() string { return "commit_checks" }

// taskPullRequestRow はタスクとプルリクエストの紐づけ。linked_by は紐づけた行為者の種類、kind は紐づけの
// 種類(closes か refs)。プロジェクトは持たず、読むときに tasks から引く(タスクを移しても今のプロジェクト
// になる)。
type taskPullRequestRow struct {
	TaskID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	PullRequestID uuid.UUID `gorm:"type:uuid;primaryKey;index:idx_task_pull_requests_pull_request"`
	WorkspaceID   uuid.UUID `gorm:"type:uuid;not null"`
	LinkedBy      string    `gorm:"type:text;not null"`
	Kind          string    `gorm:"type:text;not null;default:'closes'"`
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

// githubDeliveryRow は受信の箱の 1 件(Webhook の配信またはポーリングの観測)。registration_id は受けた App の登録、
// workspace_id はその App のワークスペース(App を消すと、その登録の未処理の行を消す)。seq は書いた順の通し番号で、取り込みは未処理の行を seq 順に引くため、
// processed_at IS NULL AND failed_at IS NULL の部分索引を張る。payload は受けたバイト列のまま bytea に置く。
type githubDeliveryRow struct {
	ID             string    `gorm:"type:text;primaryKey"`
	RegistrationID uuid.UUID `gorm:"type:uuid;not null"`
	WorkspaceID    uuid.UUID `gorm:"type:uuid;not null"`
	Seq            int64     `gorm:"autoIncrement;not null;uniqueIndex:idx_github_deliveries_seq;index:idx_github_deliveries_ready,where:processed_at IS NULL AND failed_at IS NULL"`
	Event          string    `gorm:"type:text;not null"`
	Payload        []byte    `gorm:"type:bytea;not null"`
	Attempts       int       `gorm:"not null"`
	NextAttemptAt  time.Time `gorm:"not null"`
	ReceivedAt     time.Time `gorm:"not null"`
	ProcessedAt    *time.Time
	FailedAt       *time.Time
}

func (githubDeliveryRow) TableName() string { return "github_deliveries" }

// githubCommentRequestRow は PR のコメントの書き直しの依頼。pull_request_id で 1 PR 1 行(積み直しは上書き)。
// next_attempt_at が来たものを worker が古い順に処理する。
type githubCommentRequestRow struct {
	PullRequestID uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID   uuid.UUID `gorm:"type:uuid;not null;index:idx_github_comment_requests_workspace"`
	Attempts      int       `gorm:"not null"`
	NextAttemptAt time.Time `gorm:"not null;index:idx_github_comment_requests_next"`
}

func (githubCommentRequestRow) TableName() string { return "github_comment_requests" }

// automationRequestRow は自動化の依頼(GitHub の PR の観測から積む)。(pull_request_id, head_sha, kind) で一意(同じ PR の
// 同じ SHA の依頼は 1 件)。failed_at は CI が落ちた GitHub の時刻、finished_at は済み・見送りにした時刻(待ちなら NULL)。
// 待ちの依頼を next_attempt_at の順に引くため、state が pending の行に部分索引を張る。
type automationRequestRow struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID   uuid.UUID `gorm:"type:uuid;not null;index:idx_automation_requests_workspace"`
	Kind          string    `gorm:"type:text;not null;uniqueIndex:idx_automation_requests_target,priority:3"`
	PullRequestID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_automation_requests_target,priority:1"`
	HeadSHA       string    `gorm:"column:head_sha;type:text;not null;uniqueIndex:idx_automation_requests_target,priority:2"`
	FailedAt      time.Time `gorm:"not null"`
	State         string    `gorm:"type:text;not null"`
	Reason        string    `gorm:"type:text;not null;default:''"`
	NextAttemptAt time.Time `gorm:"not null;index:idx_automation_requests_ready,where:state = 'pending'"`
	CreatedAt     time.Time `gorm:"not null;autoCreateTime:false"`
	FinishedAt    *time.Time
	// MainPendingSince は既定のブランチの同じチェックの結果を待ち始めた時刻(待っていなければ NULL)。
	MainPendingSince *time.Time
}

func (automationRequestRow) TableName() string { return "automation_requests" }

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

func (row githubInstallationRow) toDomain() (github.Installation, error) {
	t, err := github.ParseAccountType(row.AccountType)
	if err != nil {
		return github.Installation{}, fmt.Errorf("corrupt installation %d: %v", row.ID, err)
	}
	return github.Installation{
		ID: github.InstallationID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), Account: row.Account, AccountType: t,
		Registration: github.AppRegistrationID(row.RegistrationID), AccountID: row.AccountID,
	}, nil
}

func (r *GitHubRepository) FindInstallation(ctx context.Context, reg github.AppRegistrationID, id github.InstallationID) (github.Installation, error) {
	var row githubInstallationRow
	err := conn(ctx, r.DB).Where("id = ? AND registration_id = ?", int64(id), uuid.UUID(reg)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return github.Installation{}, fmt.Errorf("%w: installation", domain.ErrNotFound)
	}
	if err != nil {
		return github.Installation{}, fmt.Errorf("find installation: %w", err)
	}
	return row.toDomain()
}

// SaveInstallation は upsert で、polled_at と created_at は変えない。
func (r *GitHubRepository) SaveInstallation(ctx context.Context, in github.Installation) error {
	return saveInstallations(conn(ctx, r.DB), []github.Installation{in})
}

func saveInstallations(c *gorm.DB, ins []github.Installation) error {
	if len(ins) == 0 {
		return nil
	}
	rows := make([]githubInstallationRow, 0, len(ins))
	for _, in := range ins {
		rows = append(rows, githubInstallationRow{
			ID: int64(in.ID), RegistrationID: uuid.UUID(in.Registration), WorkspaceID: uuid.UUID(in.WorkspaceID), AccountID: in.AccountID,
			Account: in.Account, AccountType: string(in.AccountType),
		})
	}
	// 同じ ID の行が別の登録(別のワークスペース)のものなら何も変えない。ワークスペースをまたいで行を移さない。
	err := c.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "github_installations.registration_id = excluded.registration_id"}}},
		DoUpdates: clause.AssignmentColumns([]string{"account_id", "account", "account_type"}),
	}).Create(&rows).Error
	if err != nil {
		return fmt.Errorf("save installations: %w", err)
	}
	return nil
}

func (r *GitHubRepository) DeleteInstallation(ctx context.Context, reg github.AppRegistrationID, id github.InstallationID) error {
	return deleteInstallations(conn(ctx, r.DB), reg, []int64{int64(id)})
}

// deleteInstallations は登録 reg のインストール ids を消す。別の登録のインストールは消さない。
func deleteInstallations(c *gorm.DB, reg github.AppRegistrationID, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	if err := c.Where("registration_id = ? AND id IN ?", uuid.UUID(reg), ids).Delete(&githubInstallationRow{}).Error; err != nil {
		return fmt.Errorf("delete installations: %w", err)
	}
	return nil
}

func (r *GitHubRepository) ReplaceInstallations(ctx context.Context, reg github.AppRegistrationID, ins []github.Installation) error {
	c := conn(ctx, r.DB)
	keep := make(map[int64]bool, len(ins))
	for _, in := range ins {
		keep[int64(in.ID)] = true
	}
	var current []int64
	if err := c.Model(&githubInstallationRow{}).Where("registration_id = ?", uuid.UUID(reg)).Pluck("id", &current).Error; err != nil {
		return fmt.Errorf("list installations: %w", err)
	}
	var gone []int64
	for _, id := range current {
		if !keep[id] {
			gone = append(gone, id)
		}
	}
	if len(gone) > 0 {
		if err := deleteInstallations(c, reg, gone); err != nil {
			return err
		}
	}
	return saveInstallations(c, ins)
}

// appInstallations はワークスペース ws の今の、用途 purpose の App の登録のインストールに絞る(App を消した後に記録の
// 前段で書かれた前の登録の行が残っていても読まない)。
func appInstallations(c *gorm.DB, ws uuid.UUID, purpose github.AppPurpose) *gorm.DB {
	return c.Where("workspace_id = ? AND registration_id IN (SELECT registration_id FROM github_apps WHERE workspace_id = ? AND purpose = ?)",
		ws, ws, string(purpose))
}

func (r *GitHubRepository) AppInstallations(ctx context.Context, ws access.WorkspaceScope) ([]github.Installation, error) {
	return listAppInstallations(conn(ctx, r.DB), ws, github.PurposeImplementer)
}

func (r *GitHubRepository) ReviewerInstallations(ctx context.Context, ws access.WorkspaceScope) ([]github.Installation, error) {
	return listAppInstallations(conn(ctx, r.DB), ws, github.PurposeReviewer)
}

func listAppInstallations(c *gorm.DB, ws access.WorkspaceScope, purpose github.AppPurpose) ([]github.Installation, error) {
	var rows []githubInstallationRow
	err := appInstallations(c, ws.WorkspaceID(), purpose).Order("account, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list app installations: %w", err)
	}
	out := make([]github.Installation, 0, len(rows))
	for _, row := range rows {
		in, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}

func (r *GitHubRepository) FindInstallationByAccount(ctx context.Context, ws access.WorkspaceScope, login string) (github.Installation, error) {
	var row githubInstallationRow
	err := appInstallations(conn(ctx, r.DB), ws.WorkspaceID(), github.PurposeImplementer).
		Where("lower(account) = lower(?)", login).Order("id").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return github.Installation{}, fmt.Errorf("%w: installation", domain.ErrNotFound)
	}
	if err != nil {
		return github.Installation{}, fmt.Errorf("find installation by account: %w", err)
	}
	return row.toDomain()
}

// ---- ポーリング

func (r *GitHubRepository) PolledInstallations(ctx context.Context, reg github.AppRegistrationID) ([]appgithub.PolledInstallation, error) {
	var rows []githubInstallationRow
	if err := conn(ctx, r.DB).Where("registration_id = ?", uuid.UUID(reg)).Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list polled installations: %w", err)
	}
	out := make([]appgithub.PolledInstallation, 0, len(rows))
	for _, row := range rows {
		in, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		p := appgithub.PolledInstallation{Installation: in}
		if row.PolledAt != nil {
			p.PolledAt = *row.PolledAt
		}
		out = append(out, p)
	}
	return out, nil
}

func (r *GitHubRepository) MarkInstallationPolled(ctx context.Context, reg github.AppRegistrationID, id github.InstallationID, at time.Time) error {
	err := conn(ctx, r.DB).Model(&githubInstallationRow{}).
		Where("id = ? AND registration_id = ?", int64(id), uuid.UUID(reg)).Update("polled_at", at).Error
	if err != nil {
		return fmt.Errorf("mark installation polled: %w", err)
	}
	return nil
}

// OpenPullRequestRepositories はリポジトリ ID ごとに 1 行にまとめる(名前が変わると行ごとに名前が違うことがある。名前は
// そのうちの 1 つ)。
func (r *GitHubRepository) OpenPullRequestRepositories(ctx context.Context, ws workspace.ID) ([]github.Repository, error) {
	var rows []struct {
		RepositoryID   int64
		RepositoryName string
	}
	err := conn(ctx, r.DB).Model(&pullRequestRow{}).
		Select("repository_id, MAX(repository_name) AS repository_name").
		Where("workspace_id = ? AND state = ?", uuid.UUID(ws), string(github.PRStateOpen)).
		Group("repository_id").Order("repository_id").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list open pull request repositories: %w", err)
	}
	out := make([]github.Repository, 0, len(rows))
	for _, row := range rows {
		out = append(out, github.Repository{ID: github.RepositoryID(row.RepositoryID), FullName: row.RepositoryName})
	}
	return out, nil
}

// StoredPullRequestNumbers はワークスペース ws に保存済みの、リポジトリ repo のプルリクエストの番号を昇順に返す。
func (r *GitHubRepository) StoredPullRequestNumbers(ctx context.Context, ws workspace.ID, repo github.RepositoryID) ([]int, error) {
	out := []int{}
	err := conn(ctx, r.DB).Model(&pullRequestRow{}).
		Where("workspace_id = ? AND repository_id = ?", uuid.UUID(ws), int64(repo)).
		Order("number").Pluck("number", &out).Error
	if err != nil {
		return nil, fmt.Errorf("list stored pull request numbers: %w", err)
	}
	return out, nil
}

// ---- プルリクエスト

func toPullRequestRow(p github.PullRequest) pullRequestRow {
	return pullRequestRow{
		ID: uuid.UUID(p.ID), WorkspaceID: uuid.UUID(p.WorkspaceID), RepositoryID: int64(p.Repository), RepositoryName: p.RepositoryName, Number: p.Number,
		Title: p.Title, HeadRef: p.HeadRef, HeadSHA: p.HeadSHA, URL: p.URL, State: string(p.State), Draft: p.Draft,
		AuthorID: p.Author.ID, AuthorLogin: p.Author.Login, AuthorIsBot: p.Author.Bot,
		Review: string(p.Review), GitHubUpdatedAt: p.UpdatedAt, OpenedAnnounced: p.OpenedAnnounced, CommentID: p.CommentID,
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
		RepositoryName: row.RepositoryName, Number: row.Number, Title: row.Title, HeadRef: row.HeadRef, HeadSHA: row.HeadSHA, URL: row.URL, State: state,
		Draft: row.Draft, Author: github.Author{ID: row.AuthorID, Login: row.AuthorLogin, Bot: row.AuthorIsBot},
		UpdatedAt: row.GitHubUpdatedAt, Review: review, OpenedAnnounced: row.OpenedAnnounced, CommentID: row.CommentID,
	}, nil
}

func (r *GitHubRepository) FindPullRequestForUpdate(ctx context.Context, ws workspace.ID, repo github.RepositoryID, number int) (github.PullRequest, error) {
	var row pullRequestRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("workspace_id = ? AND repository_id = ? AND number = ?", uuid.UUID(ws), int64(repo), number).Take(&row).Error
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
		DoUpdates: clause.AssignmentColumns([]string{"repository_name", "title", "head_ref", "head_sha", "url", "state", "draft", "author_id", "author_login", "author_is_bot", "review", "github_updated_at", "opened_announced"}),
	}).Create(&row).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return fmt.Errorf("%w: pull request already exists", domain.ErrConflict)
	}
	if err != nil {
		return fmt.Errorf("save pull request: %w", err)
	}
	return nil
}

func (r *GitHubRepository) FindPullRequest(ctx context.Context, pr github.PullRequestID) (github.PullRequest, error) {
	var row pullRequestRow
	err := conn(ctx, r.DB).Where("id = ?", uuid.UUID(pr)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return github.PullRequest{}, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	if err != nil {
		return github.PullRequest{}, fmt.Errorf("find pull request: %w", err)
	}
	return row.toDomain()
}

func (r *GitHubRepository) SavePullRequestComment(ctx context.Context, pr github.PullRequestID, commentID int64) error {
	if err := conn(ctx, r.DB).Model(&pullRequestRow{}).Where("id = ?", uuid.UUID(pr)).Update("comment_id", commentID).Error; err != nil {
		return fmt.Errorf("save pull request comment: %w", err)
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

func (r *GitHubRepository) SaveCheck(ctx context.Context, ws workspace.ID, c github.CheckObservation) error {
	err := conn(ctx, r.DB).Exec(`INSERT INTO commit_checks (workspace_id, repository_id, sha, key, state, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (workspace_id, repository_id, sha, key) DO UPDATE SET state = excluded.state, updated_at = excluded.updated_at
		WHERE commit_checks.updated_at <= excluded.updated_at`,
		uuid.UUID(ws), int64(c.Repository), c.SHA, c.Key, string(c.State), c.UpdatedAt).Error
	if err != nil {
		return fmt.Errorf("save check: %w", err)
	}
	return nil
}

func (r *GitHubRepository) ChecksFor(ctx context.Context, ws workspace.ID, repo github.RepositoryID, sha string) ([]github.CheckObservation, error) {
	return checksFor(conn(ctx, r.DB), uuid.UUID(ws), repo, sha)
}

func checksFor(c *gorm.DB, ws uuid.UUID, repo github.RepositoryID, sha string) ([]github.CheckObservation, error) {
	var rows []commitCheckRow
	if err := c.Where("workspace_id = ? AND repository_id = ? AND sha = ?", ws, int64(repo), sha).Order("key").Find(&rows).Error; err != nil {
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

func (r *GitHubRepository) PullRequestsWithHead(ctx context.Context, ws workspace.ID, repo github.RepositoryID, sha string) ([]github.PullRequest, error) {
	var rows []pullRequestRow
	err := conn(ctx, r.DB).Where("workspace_id = ? AND repository_id = ? AND head_sha = ?", uuid.UUID(ws), int64(repo), sha).Order("number").Find(&rows).Error
	if err != nil {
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
		Kind      string
		LinkedBy  string
	}
	err := conn(ctx, r.DB).Raw(`SELECT l.task_id, t.project_id, l.kind, l.linked_by FROM task_pull_requests l
		JOIN tasks t ON t.id = l.task_id AND t.workspace_id = l.workspace_id
		WHERE l.pull_request_id = ? ORDER BY l.task_id`, uuid.UUID(id)).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list linked tasks: %w", err)
	}
	out := make([]appgithub.LinkedTask, 0, len(rows))
	for _, row := range rows {
		kind, err := github.ParseLinkKind(row.Kind)
		if err != nil {
			return nil, fmt.Errorf("corrupt link of task %s: %v", row.TaskID, err)
		}
		out = append(out, appgithub.LinkedTask{
			Task: task.ID(row.TaskID), Project: project.ID(row.ProjectID), Kind: kind, Manual: activity.ActorKind(row.LinkedBy) != activity.ActorGitHub,
		})
	}
	return out, nil
}

func (r *GitHubRepository) Link(ctx context.Context, ws workspace.ID, t task.ID, pr github.PullRequestID, by activity.ActorKind, kind github.LinkKind) (bool, error) {
	row := taskPullRequestRow{TaskID: uuid.UUID(t), PullRequestID: uuid.UUID(pr), WorkspaceID: uuid.UUID(ws), LinkedBy: string(by), Kind: string(kind)}
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return false, fmt.Errorf("link pull request: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

func (r *GitHubRepository) SetLinkKind(ctx context.Context, ws workspace.ID, t task.ID, pr github.PullRequestID, kind github.LinkKind) error {
	err := conn(ctx, r.DB).Model(&taskPullRequestRow{}).
		Where("task_id = ? AND pull_request_id = ? AND workspace_id = ?", uuid.UUID(t), uuid.UUID(pr), uuid.UUID(ws)).
		Update("kind", string(kind)).Error
	if err != nil {
		return fmt.Errorf("set link kind: %w", err)
	}
	return nil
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

func (r *GitHubRepository) TaskPullRequests(ctx context.Context, ps access.ProjectScope, t task.ID) ([]appgithub.PullRequestView, error) {
	c := conn(ctx, r.DB)
	ws := ps.Workspace().WorkspaceID()
	var rows []pullRequestRow
	err := c.Raw(`SELECT p.* FROM task_pull_requests l
		JOIN pull_requests p ON p.id = l.pull_request_id AND p.workspace_id = l.workspace_id
		WHERE l.task_id = ? AND l.workspace_id = ? AND EXISTS (?)
		ORDER BY p.repository_id, p.number`, uuid.UUID(t), ws, r.taskInProject(ctx, ps, t)).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list task pull requests: %w", err)
	}
	var links []taskPullRequestRow
	if err := c.Where("task_id = ? AND workspace_id = ?", uuid.UUID(t), ws).Find(&links).Error; err != nil {
		return nil, fmt.Errorf("list task link kinds: %w", err)
	}
	kinds := make(map[uuid.UUID]string, len(links))
	for _, l := range links {
		kinds[l.PullRequestID] = l.Kind
	}
	out := make([]appgithub.PullRequestView, 0, len(rows))
	for _, row := range rows {
		p, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		kind, err := github.ParseLinkKind(kinds[row.ID])
		if err != nil {
			return nil, fmt.Errorf("corrupt link of task %s: %v", t, err)
		}
		checks, err := checksFor(c, ws, p.Repository, p.HeadSHA)
		if err != nil {
			return nil, err
		}
		out = append(out, appgithub.PullRequestView{PullRequest: p, CI: github.AggregateCI(checks), Kind: kind})
	}
	return out, nil
}

func (r *GitHubRepository) CountForTask(ctx context.Context, ps access.ProjectScope, t task.ID) (github.PullRequestCounts, error) {
	counts, err := r.countsForTasks(ctx, ps, []task.ID{t}, true)
	if err != nil {
		return github.PullRequestCounts{}, err
	}
	return counts[t], nil
}

func (r *GitHubRepository) CountsForTasks(ctx context.Context, ps access.ProjectScope, ids []task.ID) (map[task.ID]github.PullRequestCounts, error) {
	return r.countsForTasks(ctx, ps, ids, false)
}

// countsForTasks は ids それぞれの数を返す。closesOnly なら閉じる紐づけだけを数える。
func (r *GitHubRepository) countsForTasks(ctx context.Context, ps access.ProjectScope, ids []task.ID, closesOnly bool) (map[task.ID]github.PullRequestCounts, error) {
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
	kinds := []string{string(github.LinkCloses), string(github.LinkRefs)}
	if closesOnly {
		kinds = kinds[:1]
	}
	err := conn(ctx, r.DB).Raw(`SELECT l.task_id,
			count(*) FILTER (WHERE p.state = ? AND NOT p.draft) AS open,
			count(*) FILTER (WHERE p.state = ? AND p.draft) AS draft,
			count(*) FILTER (WHERE p.state = ?) AS merged,
			count(*) FILTER (WHERE p.state = ?) AS closed
		FROM task_pull_requests l
		JOIN pull_requests p ON p.id = l.pull_request_id AND p.workspace_id = l.workspace_id
		JOIN tasks ON tasks.id = l.task_id AND tasks.workspace_id = l.workspace_id
		WHERE tasks.workspace_id = ? AND tasks.project_id = ? AND l.task_id IN ? AND l.kind IN ?
		GROUP BY l.task_id`,
		open, open, merged, closed, ps.Workspace().WorkspaceID(), ps.ProjectID(), raw, kinds).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("count task pull requests: %w", err)
	}
	for _, row := range rows {
		out[task.ID(row.TaskID)] = github.PullRequestCounts{Open: row.Open, Draft: row.Draft, Merged: row.Merged, Closed: row.Closed}
	}
	return out, nil
}

// ---- コメントの書き直しの依頼

func (r *GitHubRepository) RequestComment(ctx context.Context, ws workspace.ID, pr github.PullRequestID, at time.Time) error {
	row := githubCommentRequestRow{PullRequestID: uuid.UUID(pr), WorkspaceID: uuid.UUID(ws), NextAttemptAt: at}
	err := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "pull_request_id"}},
		DoUpdates: clause.Assignments(map[string]any{"attempts": 0, "next_attempt_at": at}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("request comment: %w", err)
	}
	return nil
}

func (r *GitHubRepository) ReadyCommentRequests(ctx context.Context, now time.Time, limit int) ([]appgithub.CommentRequest, error) {
	var rows []githubCommentRequestRow
	err := conn(ctx, r.DB).Where("next_attempt_at <= ?", now).Order("next_attempt_at, pull_request_id").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list ready comment requests: %w", err)
	}
	out := make([]appgithub.CommentRequest, 0, len(rows))
	for _, row := range rows {
		out = append(out, appgithub.CommentRequest{
			PullRequest: github.PullRequestID(row.PullRequestID), Workspace: workspace.ID(row.WorkspaceID), Attempts: row.Attempts,
			NextAttemptAt: row.NextAttemptAt,
		})
	}
	return out, nil
}

func (r *GitHubRepository) TouchCommentRequest(ctx context.Context, pr github.PullRequestID, at time.Time) error {
	err := conn(ctx, r.DB).Model(&githubCommentRequestRow{}).Where("pull_request_id = ?", uuid.UUID(pr)).
		Updates(map[string]any{"attempts": 0, "next_attempt_at": at}).Error
	if err != nil {
		return fmt.Errorf("touch comment request: %w", err)
	}
	return nil
}

// FinishCommentRequest・RetryCommentRequest は、読んだときの attempts と next_attempt_at が変わっていない行だけを対象に
// する(処理の間に積み直された依頼を消さない・上書きしない)。
func (r *GitHubRepository) FinishCommentRequest(ctx context.Context, req appgithub.CommentRequest) error {
	err := conn(ctx, r.DB).Where("pull_request_id = ? AND attempts = ? AND next_attempt_at = ?", uuid.UUID(req.PullRequest), req.Attempts, req.NextAttemptAt).
		Delete(&githubCommentRequestRow{}).Error
	if err != nil {
		return fmt.Errorf("finish comment request: %w", err)
	}
	return nil
}

func (r *GitHubRepository) RetryCommentRequest(ctx context.Context, req appgithub.CommentRequest, attempts int, next time.Time) error {
	err := conn(ctx, r.DB).Model(&githubCommentRequestRow{}).
		Where("pull_request_id = ? AND attempts = ? AND next_attempt_at = ?", uuid.UUID(req.PullRequest), req.Attempts, req.NextAttemptAt).
		Updates(map[string]any{"attempts": attempts, "next_attempt_at": next}).Error
	if err != nil {
		return fmt.Errorf("retry comment request: %w", err)
	}
	return nil
}

// ---- 自動化の依頼

func (row automationRequestRow) toDomain() (github.AutomationRequest, error) {
	kind, err := github.ParseAutomationKind(row.Kind)
	if err != nil {
		return github.AutomationRequest{}, fmt.Errorf("corrupt automation request %s: %v", row.ID, err)
	}
	state, err := github.ParseAutomationState(row.State)
	if err != nil {
		return github.AutomationRequest{}, fmt.Errorf("corrupt automation request %s: %v", row.ID, err)
	}
	r := github.AutomationRequest{
		ID: github.AutomationRequestID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), Kind: kind,
		PullRequest: github.PullRequestID(row.PullRequestID), HeadSHA: row.HeadSHA, FailedAt: row.FailedAt, CreatedAt: row.CreatedAt,
		State: state, Reason: row.Reason, NextAttemptAt: row.NextAttemptAt,
	}
	if row.FinishedAt != nil {
		r.FinishedAt = *row.FinishedAt
	}
	if row.MainPendingSince != nil {
		r.MainPendingSince = *row.MainPendingSince
	}
	return r, nil
}

// finishedAt は終えた時刻の列の値(ゼロ値なら NULL)。
func finishedAt(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}

// EnqueueAutomation は一意の鍵(PR・SHA・種類)がぶつかれば何もしない。取り込みのトランザクションを試し直すたびに
// ID は新しくなるが、鍵で 1 件に保つ。
func (r *GitHubRepository) EnqueueAutomation(ctx context.Context, a github.AutomationRequest) error {
	row := automationRequestRow{
		ID: uuid.UUID(a.ID), WorkspaceID: uuid.UUID(a.WorkspaceID), Kind: string(a.Kind), PullRequestID: uuid.UUID(a.PullRequest),
		HeadSHA: a.HeadSHA, FailedAt: a.FailedAt, State: string(a.State), Reason: a.Reason, NextAttemptAt: a.NextAttemptAt,
		CreatedAt: a.CreatedAt, FinishedAt: finishedAt(a.FinishedAt), MainPendingSince: toNullTime(a.MainPendingSince),
	}
	err := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "pull_request_id"}, {Name: "head_sha"}, {Name: "kind"}},
		DoNothing: true,
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("enqueue automation request: %w", err)
	}
	return nil
}

func (r *GitHubRepository) ReadyAutomation(ctx context.Context, now time.Time, limit int) ([]github.AutomationRequest, error) {
	var rows []automationRequestRow
	err := conn(ctx, r.DB).Where("state = ? AND next_attempt_at <= ?", string(github.AutomationPending), now).
		Order("next_attempt_at, id").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list ready automation requests: %w", err)
	}
	out := make([]github.AutomationRequest, 0, len(rows))
	for _, row := range rows {
		a, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func (r *GitHubRepository) FindAutomationForUpdate(ctx context.Context, id github.AutomationRequestID) (github.AutomationRequest, error) {
	var row automationRequestRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", uuid.UUID(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return github.AutomationRequest{}, fmt.Errorf("%w: automation request", domain.ErrNotFound)
	}
	if err != nil {
		return github.AutomationRequest{}, fmt.Errorf("find automation request: %w", err)
	}
	return row.toDomain()
}

// SaveAutomation は処理で変わる列(状態・理由・次の時刻・終えた時刻・main を待ち始めた時刻)だけを書く。積んだ値は変えない。
func (r *GitHubRepository) SaveAutomation(ctx context.Context, a github.AutomationRequest) error {
	res := conn(ctx, r.DB).Model(&automationRequestRow{}).Where("id = ?", uuid.UUID(a.ID)).Updates(map[string]any{
		"state": string(a.State), "reason": a.Reason, "next_attempt_at": a.NextAttemptAt, "finished_at": finishedAt(a.FinishedAt),
		"main_pending_since": toNullTime(a.MainPendingSince),
	})
	if res.Error != nil {
		return fmt.Errorf("save automation request: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: automation request", domain.ErrNotFound)
	}
	return nil
}

func (r *GitHubRepository) CommentLinks(ctx context.Context, pr github.PullRequestID) ([]github.CommentLink, error) {
	var rows []struct {
		ProjectKey string
		Number     int
		Kind       string
	}
	err := conn(ctx, r.DB).Raw(`SELECT p.key AS project_key, t.number, l.kind FROM task_pull_requests l
		JOIN tasks t ON t.id = l.task_id AND t.workspace_id = l.workspace_id
		JOIN projects p ON p.id = t.project_id
		WHERE l.pull_request_id = ?`, uuid.UUID(pr)).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list comment links: %w", err)
	}
	out := make([]github.CommentLink, 0, len(rows))
	for _, row := range rows {
		pk, err := project.NewKey(row.ProjectKey)
		if err != nil {
			return nil, fmt.Errorf("corrupt project key %q: %v", row.ProjectKey, err)
		}
		n, err := task.NewNumber(row.Number)
		if err != nil {
			return nil, fmt.Errorf("corrupt task number %d: %v", row.Number, err)
		}
		kind, err := github.ParseLinkKind(row.Kind)
		if err != nil {
			return nil, fmt.Errorf("corrupt link kind of %s-%d: %v", row.ProjectKey, row.Number, err)
		}
		out = append(out, github.CommentLink{Key: task.NewKey(pk, n), Kind: kind})
	}
	slices.SortFunc(out, func(a, b github.CommentLink) int { return strings.Compare(a.Key.String(), b.Key.String()) })
	return out, nil
}

// ---- 受信の箱

func (r *GitHubRepository) InsertDelivery(ctx context.Context, d appgithub.Delivery) (bool, error) {
	row := githubDeliveryRow{
		ID: d.ID, RegistrationID: uuid.UUID(d.Registration), WorkspaceID: uuid.UUID(d.Workspace), Event: d.Event, Payload: d.Payload,
		Attempts: d.Attempts, NextAttemptAt: d.ReceivedAt, ReceivedAt: d.ReceivedAt,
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
		out = append(out, appgithub.Delivery{
			ID: row.ID, Event: row.Event, Registration: github.AppRegistrationID(row.RegistrationID), Workspace: workspace.ID(row.WorkspaceID),
			Payload: row.Payload, Attempts: row.Attempts, ReceivedAt: row.ReceivedAt,
		})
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

// PurgeAutomation は済み・見送りにした時刻が before より前の自動化の依頼を消す(待ちの依頼は消さない)。
func (r *GitHubRepository) PurgeAutomation(ctx context.Context, before time.Time) (int64, error) {
	res := conn(ctx, r.DB).Where("state <> ? AND finished_at < ?", string(github.AutomationPending), before).Delete(&automationRequestRow{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge automation requests: %w", res.Error)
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
