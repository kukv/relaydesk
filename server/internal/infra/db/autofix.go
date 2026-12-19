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
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// autofixSettingsRow はプロジェクトの自動修正の設定 1 件。行が無ければオフの既定値。GitHubRepositoryID は作業リポジトリの
// 登録から保存のときに写した値で、同じワークスペースで同じ GitHub のリポジトリをオンにできるのを 1 つのプロジェクトに
// 限る部分一意索引(idx_project_autofix_enabled_repo)のために持つ。参照先は、選んでいなければ NULL。
type autofixSettingsRow struct {
	ProjectID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WorkspaceID        uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:idx_project_autofix_enabled_repo,priority:1,where:enabled"`
	Enabled            bool       `gorm:"not null"`
	GitHubRepositoryID *int64     `gorm:"column:github_repository_id;uniqueIndex:idx_project_autofix_enabled_repo,priority:2,where:enabled"`
	WorkRepositoryID   *uuid.UUID `gorm:"type:uuid"`
	AgentID            *uuid.UUID `gorm:"type:uuid"`
	ContactUserID      *uuid.UUID `gorm:"type:uuid"`
	EnabledAt          *time.Time
}

func (autofixSettingsRow) TableName() string { return "project_autofix_settings" }

func (row autofixSettingsRow) toDomain() project.AutofixSettings {
	s := project.AutofixSettings{ProjectID: project.ID(row.ProjectID), Enabled: row.Enabled}
	if row.WorkRepositoryID != nil {
		s.WorkRepo = project.WorkRepositoryID(*row.WorkRepositoryID)
	}
	if row.AgentID != nil {
		s.Agent = agent.ID(*row.AgentID)
	}
	if row.ContactUserID != nil {
		s.Contact = user.ID(*row.ContactUserID)
	}
	if row.EnabledAt != nil {
		s.EnabledAt = row.EnabledAt.UTC()
	}
	return s
}

// nullableID はゼロ値の ID を NULL にする。
func nullableID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// AutofixRepository はプロジェクトの自動修正の設定の永続化(appproject.AutofixRepository)。
type AutofixRepository struct{ DB *gorm.DB }

func NewAutofixRepository(db *gorm.DB) *AutofixRepository {
	return &AutofixRepository{DB: db}
}

// Find はスコープのプロジェクトの設定を返す。行が無ければオフの既定値。
func (r *AutofixRepository) Find(ctx context.Context, ps access.ProjectScope) (project.AutofixSettings, error) {
	return r.find(conn(ctx, r.DB), ps)
}

// FindForUpdate は設定の行を FOR UPDATE で読む。トランザクションの中で呼ぶ。行が無ければオフの既定値。
func (r *AutofixRepository) FindForUpdate(ctx context.Context, ps access.ProjectScope) (project.AutofixSettings, error) {
	return r.find(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), ps)
}

func (r *AutofixRepository) find(q *gorm.DB, ps access.ProjectScope) (project.AutofixSettings, error) {
	var row autofixSettingsRow
	err := inProject(q, ps).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return project.DefaultAutofixSettings(project.ID(ps.ProjectID())), nil
	}
	if err != nil {
		return project.AutofixSettings{}, fmt.Errorf("find autofix settings: %w", err)
	}
	return row.toDomain(), nil
}

// Save は設定の行を足すか上書きする。作業リポジトリの GitHub のリポジトリ ID を登録から写す(登録が消えていれば NULL)。
// 同じワークスペースで同じ GitHub のリポジトリをほかのプロジェクトがオンにしていれば、部分一意索引で ErrConflict。
// スコープと違うプロジェクトの値は ErrNotFound。
func (r *AutofixRepository) Save(ctx context.Context, ps access.ProjectScope, s project.AutofixSettings) error {
	if uuid.UUID(s.ProjectID) != ps.ProjectID() {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	row := autofixSettingsRow{
		ProjectID: ps.ProjectID(), WorkspaceID: ps.Workspace().WorkspaceID(), Enabled: s.Enabled,
		WorkRepositoryID: nullableID(uuid.UUID(s.WorkRepo)), AgentID: nullableID(uuid.UUID(s.Agent)),
		ContactUserID: nullableID(uuid.UUID(s.Contact)),
	}
	if !s.EnabledAt.IsZero() {
		at := s.EnabledAt.UTC()
		row.EnabledAt = &at
	}
	if row.WorkRepositoryID != nil {
		var ids []int64
		err := inProject(conn(ctx, r.DB).Model(&workRepositoryRow{}), ps).Where("id = ?", *row.WorkRepositoryID).
			Pluck("github_repository_id", &ids).Error
		if err != nil {
			return fmt.Errorf("find work repository of autofix settings: %w", err)
		}
		if len(ids) > 0 {
			row.GitHubRepositoryID = &ids[0]
		}
	}
	err := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "project_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"enabled", "github_repository_id", "work_repository_id", "agent_id", "contact_user_id", "enabled_at",
		}),
	}).Create(&row).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return fmt.Errorf("%w: another project already fixes this repository", domain.ErrConflict)
	}
	if err != nil {
		return fmt.Errorf("save autofix settings: %w", err)
	}
	return nil
}

// EnabledForRepository はワークスペース ws で GitHub のリポジトリ githubRepo をオンにしている設定を返す。アーカイブ済みの
// プロジェクトの設定は返さない(worker が自動修正を始めないため)。無ければ ErrNotFound。生のワークスペース ID を受けるのは、主体を持たない worker が appproject.AutofixService.TargetFor で
// 引くためと、AutofixService.Update が管理の権限を確かめた後に、ほかのプロジェクトがオンにしているかを見るため。
func (r *AutofixRepository) EnabledForRepository(ctx context.Context, ws workspace.ID, githubRepo int64) (project.AutofixSettings, error) {
	var row autofixSettingsRow
	live := conn(ctx, r.DB).Model(&projectRow{}).Select("id").Where("workspace_id = ? AND archived_at IS NULL", uuid.UUID(ws))
	err := conn(ctx, r.DB).Where("workspace_id = ? AND enabled AND github_repository_id = ? AND project_id IN (?)", uuid.UUID(ws), githubRepo, live).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return project.AutofixSettings{}, fmt.Errorf("%w: autofix settings", domain.ErrNotFound)
	}
	if err != nil {
		return project.AutofixSettings{}, fmt.Errorf("find enabled autofix settings: %w", err)
	}
	return row.toDomain(), nil
}

// DisableForAgent はワークスペース ws でエージェント a を選んだオンの設定をオフにし、そのプロジェクトの人の参加者から
// ワークスペースのサービスアカウントを外す。エージェントを消すトランザクションの中(appproject.AutofixAgentRemovalHook)
// だけが呼ぶ。エージェントの削除はワークスペースの行を FOR UPDATE で押さえるので、設定とプロジェクトを変える操作
// (FOR SHARE)と直列になり、参加者を読んだ後の保存が、外した行を書き戻さない。
func (r *AutofixRepository) DisableForAgent(ctx context.Context, ws workspace.ID, a agent.ID) error {
	return r.disable(ctx, ws, "agent_id = ?", uuid.UUID(a))
}

// DisableForWorkRepository はスコープのプロジェクトで作業リポジトリ id を選んだオンの設定をオフにし、参加者から
// ワークスペースのサービスアカウントを外す。登録を消すトランザクションの中(appproject.AutofixWorkRepoDeletionHook)
// だけが呼ぶ。登録の削除はプロジェクトの行を FOR UPDATE で押さえているので、参加者を読んだ後の保存と直列になる。
func (r *AutofixRepository) DisableForWorkRepository(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) error {
	return r.disable(ctx, workspace.ID(ps.Workspace().WorkspaceID()), "project_id = ? AND work_repository_id = ?", ps.ProjectID(), uuid.UUID(id))
}

// disable はワークスペース ws の、cond(と args)に当たるオンの設定をオフにし、オフにしたプロジェクトの人の参加者から
// サービスアカウントを外す。参加者の行は集約を通さずに生の SQL で消し、ProjectChanged も出さない。これはメンバー削除の
// フックの RemoveAgentParticipant・RemoveUserParticipant と同じ扱いで、フックを動かす操作(エージェントの削除・作業
// リポジトリの登録の削除)の側が合図を出すか、画面が読み直すときに反映される。
func (r *AutofixRepository) disable(ctx context.Context, ws workspace.ID, cond string, args ...any) error {
	var projects []uuid.UUID
	err := conn(ctx, r.DB).Raw(`
UPDATE project_autofix_settings SET enabled = false
WHERE workspace_id = ? AND enabled AND `+cond+`
RETURNING project_id`, append([]any{uuid.UUID(ws)}, args...)...).Scan(&projects).Error
	if err != nil {
		return fmt.Errorf("disable autofix settings: %w", err)
	}
	if len(projects) == 0 {
		return nil
	}
	sa := conn(ctx, r.DB).Model(&userRow{}).Select("id").
		Where("auth_subject = ? AND service_account", user.ServiceAccountSubject(uuid.UUID(ws)).String())
	err = conn(ctx, r.DB).
		Where("workspace_id = ? AND kind = ? AND project_id IN ? AND participant_id IN (?)",
			uuid.UUID(ws), string(project.ParticipantUser), projects, sa).
		Delete(&projectParticipantRow{}).Error
	if err != nil {
		return fmt.Errorf("remove service account from autofix projects: %w", err)
	}
	return nil
}
