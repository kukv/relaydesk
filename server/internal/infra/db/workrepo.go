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
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// workRepositoryRow はプロジェクトの作業するリポジトリ 1 件。同じプロジェクトに同じ GitHub のリポジトリは 1 つだけ。
// 表名を project_repositories にしないのは、2-B の古い表を消す処理(dropLegacyGitHubTables)の目印の名前のため。
type workRepositoryRow struct {
	ID                 uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID        uuid.UUID `gorm:"type:uuid;not null"`
	ProjectID          uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_project_work_repositories_repo,priority:1"`
	GitHubRepositoryID int64     `gorm:"column:github_repository_id;not null;uniqueIndex:idx_project_work_repositories_repo,priority:2"`
	FullName           string    `gorm:"type:text;not null"`
	InstallationID     int64     `gorm:"not null"`
	Description        string    `gorm:"type:text;not null"`
	SandboxImage       string    `gorm:"type:text;not null"`
	CreatedAt          time.Time
}

func (workRepositoryRow) TableName() string { return "project_work_repositories" }

func (row workRepositoryRow) toDomain() (project.WorkRepository, error) {
	desc, err := project.NewWorkRepoDescription(row.Description)
	if err != nil {
		return project.WorkRepository{}, fmt.Errorf("corrupt work repository %s: %v", row.ID, err)
	}
	image, err := project.NewSandboxImage(row.SandboxImage)
	if err != nil {
		return project.WorkRepository{}, fmt.Errorf("corrupt work repository %s: %v", row.ID, err)
	}
	return project.WorkRepository{
		ID: project.WorkRepositoryID(row.ID), ProjectID: project.ID(row.ProjectID), GitHubRepositoryID: row.GitHubRepositoryID,
		FullName: row.FullName, InstallationID: row.InstallationID, Description: desc, SandboxImage: image,
	}, nil
}

// WorkRepoRepository はプロジェクトの作業するリポジトリの永続化(appproject.WorkRepoRepository)。
type WorkRepoRepository struct{ DB *gorm.DB }

func NewWorkRepoRepository(db *gorm.DB) *WorkRepoRepository {
	return &WorkRepoRepository{DB: db}
}

// Create は登録の行を足す。同じプロジェクトに同じリポジトリがあれば ErrConflict。スコープと違うプロジェクトの値は ErrNotFound。
func (r *WorkRepoRepository) Create(ctx context.Context, ps access.ProjectScope, w project.WorkRepository) error {
	if uuid.UUID(w.ProjectID) != ps.ProjectID() {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	row := workRepositoryRow{
		ID: uuid.UUID(w.ID), WorkspaceID: ps.Workspace().WorkspaceID(), ProjectID: ps.ProjectID(), GitHubRepositoryID: w.GitHubRepositoryID,
		FullName: w.FullName, InstallationID: w.InstallationID, Description: w.Description, SandboxImage: w.SandboxImage,
	}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: work repository already registered", domain.ErrConflict)
		}
		return fmt.Errorf("create work repository: %w", err)
	}
	return nil
}

// FindForUpdate はスコープのプロジェクトの登録の行を FOR UPDATE で読む。無い・別のプロジェクトのものなら ErrNotFound。
func (r *WorkRepoRepository) FindForUpdate(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) (project.WorkRepository, error) {
	var row workRepositoryRow
	err := inProject(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), ps).Where("id = ?", uuid.UUID(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return project.WorkRepository{}, fmt.Errorf("%w: work repository", domain.ErrNotFound)
	}
	if err != nil {
		return project.WorkRepository{}, fmt.Errorf("find work repository: %w", err)
	}
	return row.toDomain()
}

// Find はスコープのプロジェクトの登録を、行を押さえずに読む。無い・別のプロジェクトのものなら ErrNotFound。
func (r *WorkRepoRepository) Find(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) (project.WorkRepository, error) {
	var row workRepositoryRow
	err := inProject(conn(ctx, r.DB), ps).Where("id = ?", uuid.UUID(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return project.WorkRepository{}, fmt.Errorf("%w: work repository", domain.ErrNotFound)
	}
	if err != nil {
		return project.WorkRepository{}, fmt.Errorf("find work repository: %w", err)
	}
	return row.toDomain()
}

// FindShared は本文で渡された登録の参照用の読み取り(自動修正の設定)。スコープのプロジェクトの行を FOR SHARE で
// 押さえる。無い・別のプロジェクトのものなら、区別せず ErrValidation(unknown work repository)。
func (r *WorkRepoRepository) FindShared(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) (project.WorkRepository, error) {
	var row workRepositoryRow
	err := inProject(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}), ps).Where("id = ?", uuid.UUID(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return project.WorkRepository{}, fmt.Errorf("%w: unknown work repository", domain.ErrValidation)
	}
	if err != nil {
		return project.WorkRepository{}, fmt.Errorf("find work repository: %w", err)
	}
	return row.toDomain()
}

// Save は説明とイメージだけを上書きする(リポジトリとインストールは変えない)。別のプロジェクトのものは ErrNotFound。
func (r *WorkRepoRepository) Save(ctx context.Context, ps access.ProjectScope, w project.WorkRepository) error {
	res := inProject(conn(ctx, r.DB).Model(&workRepositoryRow{}), ps).Where("id = ?", uuid.UUID(w.ID)).Updates(map[string]any{
		"description":   w.Description,
		"sandbox_image": w.SandboxImage,
	})
	if res.Error != nil {
		return fmt.Errorf("save work repository: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: work repository", domain.ErrNotFound)
	}
	return nil
}

// Delete は登録の行を消す。無い・別のプロジェクトのものなら ErrNotFound。
func (r *WorkRepoRepository) Delete(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) error {
	res := inProject(conn(ctx, r.DB), ps).Where("id = ?", uuid.UUID(id)).Delete(&workRepositoryRow{})
	if res.Error != nil {
		return fmt.Errorf("delete work repository: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: work repository", domain.ErrNotFound)
	}
	return nil
}

// List はスコープのプロジェクトの登録を名前の順に返す。
func (r *WorkRepoRepository) List(ctx context.Context, ps access.ProjectScope) ([]project.WorkRepository, error) {
	return r.list(inProject(conn(ctx, r.DB), ps))
}

// ListForWorker はワークスペース ws のプロジェクト p の登録を名前の順に返す。可視性は見ない。主体を持たない
// agent(3-A3 のエージェントの作業)だけが appproject.WorkRepoService.WorkRepositoriesFor を通して呼ぶ。
func (r *WorkRepoRepository) ListForWorker(ctx context.Context, ws workspace.ID, p project.ID) ([]project.WorkRepository, error) {
	return r.list(conn(ctx, r.DB).Where("workspace_id = ? AND project_id = ?", uuid.UUID(ws), uuid.UUID(p)))
}

// ProjectsOfRepositoryForWorker はワークスペース ws で GitHub のリポジトリ repo を登録しているプロジェクトの ID を、
// ID の順に返す。可視性は見ない。appproject.WorkRepoService.RepositoryUsableBy だけが呼ぶ。
func (r *WorkRepoRepository) ProjectsOfRepositoryForWorker(ctx context.Context, ws workspace.ID, repo int64) ([]project.ID, error) {
	var ids []uuid.UUID
	err := conn(ctx, r.DB).Model(&workRepositoryRow{}).
		Where("workspace_id = ? AND github_repository_id = ?", uuid.UUID(ws), repo).Order("project_id").Pluck("project_id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list projects of work repository: %w", err)
	}
	out := make([]project.ID, 0, len(ids))
	for _, id := range ids {
		out = append(out, project.ID(id))
	}
	return out, nil
}

// RelinkForWorker はワークスペース ws の登録 w のインストールと名前を、w を読んだときのインストールのままのときだけ
// 上書きする。変わった・消えた登録には何もしない。可視性は見ない。appproject.WorkRepoService.Relink だけが呼ぶ。
func (r *WorkRepoRepository) RelinkForWorker(ctx context.Context, ws workspace.ID, w project.WorkRepository, installation int64, fullName string) error {
	err := conn(ctx, r.DB).Model(&workRepositoryRow{}).
		Where("id = ? AND workspace_id = ? AND project_id = ? AND installation_id = ?", uuid.UUID(w.ID), uuid.UUID(ws), uuid.UUID(w.ProjectID), w.InstallationID).
		Updates(map[string]any{"installation_id": installation, "full_name": fullName}).Error
	if err != nil {
		return fmt.Errorf("relink work repository: %w", err)
	}
	return nil
}

func (r *WorkRepoRepository) list(q *gorm.DB) ([]project.WorkRepository, error) {
	var rows []workRepositoryRow
	if err := q.Order("lower(full_name), id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list work repositories: %w", err)
	}
	out := make([]project.WorkRepository, 0, len(rows))
	for _, row := range rows {
		w, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}
