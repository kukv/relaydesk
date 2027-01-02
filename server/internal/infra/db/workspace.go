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
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type workspaceRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	Name        string    `gorm:"not null"`
	Description string    `gorm:"not null;default:''"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (workspaceRow) TableName() string { return "workspaces" }

// workspaceMemberRow はメンバー 1 人。principal_id は種類によって users などを指すため外部キーを張らない。
type workspaceMemberRow struct {
	WorkspaceID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	PrincipalKind string    `gorm:"type:text;primaryKey;index:idx_workspace_members_principal,priority:1"`
	PrincipalID   uuid.UUID `gorm:"type:uuid;primaryKey;index:idx_workspace_members_principal,priority:2"`
	Role          string    `gorm:"type:text;not null"`
	CreatedAt     time.Time
}

func (workspaceMemberRow) TableName() string { return "workspace_members" }

// memberWithName はメンバーの行に表示名とサービスアカウント・自動化の印を JOIN した読み出し用の形。
type memberWithName struct {
	WorkspaceID    uuid.UUID
	PrincipalKind  string
	PrincipalID    uuid.UUID
	Role           string
	DisplayName    *string
	ServiceAccount bool
	Automation     bool
}

func (row memberWithName) toDomain() (workspace.Member, error) {
	kind, err := principal.ParseKind(row.PrincipalKind)
	if err != nil {
		return workspace.Member{}, fmt.Errorf("corrupt workspace member %s/%s: %v", row.WorkspaceID, row.PrincipalID, err)
	}
	role, err := access.ParseWorkspaceRole(row.Role)
	if err != nil {
		return workspace.Member{}, fmt.Errorf("corrupt workspace member %s/%s: %v", row.WorkspaceID, row.PrincipalID, err)
	}
	if row.DisplayName == nil {
		return workspace.Member{}, fmt.Errorf("corrupt workspace member %s/%s: principal not found", row.WorkspaceID, row.PrincipalID)
	}
	name, err := user.NewDisplayName(*row.DisplayName)
	if err != nil {
		return workspace.Member{}, fmt.Errorf("corrupt workspace member %s/%s: %v", row.WorkspaceID, row.PrincipalID, err)
	}
	return workspace.Member{Principal: principal.Principal{Kind: kind, ID: row.PrincipalID}, DisplayName: name, Role: role, ServiceAccount: row.ServiceAccount, Automation: row.Automation}, nil
}

func toMemberRows(ws workspace.Workspace) []workspaceMemberRow {
	rows := make([]workspaceMemberRow, 0, len(ws.Members))
	for _, m := range ws.Members {
		rows = append(rows, workspaceMemberRow{
			WorkspaceID:   uuid.UUID(ws.ID),
			PrincipalKind: string(m.Principal.Kind),
			PrincipalID:   m.Principal.ID,
			Role:          string(m.Role),
		})
	}
	return rows
}

type WorkspaceRepository struct{ DB *gorm.DB }

func NewWorkspaceRepository(db *gorm.DB) *WorkspaceRepository {
	return &WorkspaceRepository{DB: db}
}

func (r *WorkspaceRepository) Create(ctx context.Context, ws workspace.Workspace) error {
	c := conn(ctx, r.DB)
	row := workspaceRow{ID: uuid.UUID(ws.ID), Name: ws.Name.String(), Description: ws.Description.String()}
	if err := c.Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: workspace already exists", domain.ErrConflict)
		}
		return fmt.Errorf("create workspace: %w", err)
	}
	if members := toMemberRows(ws); len(members) > 0 {
		if err := c.Create(&members).Error; err != nil {
			return fmt.Errorf("create workspace members: %w", err)
		}
	}
	return nil
}

// FindForUpdate はワークスペースの行を FOR UPDATE で読んでから、別の文でメンバーを読む。
// ロックを待った後のメンバーを読むため、1 つの JOIN にまとめない。トランザクションの中で呼ぶ。
func (r *WorkspaceRepository) FindForUpdate(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error) {
	return r.FindByIDForUpdate(ctx, workspace.ID(scope.WorkspaceID()))
}

func (r *WorkspaceRepository) Find(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error) {
	return r.findOne(ctx, conn(ctx, r.DB), workspace.ID(scope.WorkspaceID()))
}

// FindByIDForUpdate はスコープを持たずに行を FOR UPDATE で読む。招待の承認だけが使う
// (承認する人はまだメンバーではなく、スコープを作れないため)。トランザクションの中で呼ぶ。
func (r *WorkspaceRepository) FindByIDForUpdate(ctx context.Context, id workspace.ID) (workspace.Workspace, error) {
	return r.findOne(ctx, conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), id)
}

// LockWorkspaceShared はワークスペースの行を FOR SHARE で読む。チームにメンバーを入れる操作が、
// メンバーを外す操作(行を FOR UPDATE で押さえる)と直列になるように使う。トランザクションの中で呼ぶ。
func (r *WorkspaceRepository) LockWorkspaceShared(ctx context.Context, id workspace.ID) error {
	var row workspaceRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}).Select("id").Where("id = ?", uuid.UUID(id)).Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w: workspace", domain.ErrNotFound)
		}
		return fmt.Errorf("lock workspace: %w", err)
	}
	return nil
}

func (r *WorkspaceRepository) findOne(ctx context.Context, q *gorm.DB, id workspace.ID) (workspace.Workspace, error) {
	var row workspaceRow
	if err := q.Where("id = ?", uuid.UUID(id)).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return workspace.Workspace{}, fmt.Errorf("%w: workspace", domain.ErrNotFound)
		}
		return workspace.Workspace{}, fmt.Errorf("find workspace: %w", err)
	}
	out, err := r.withMembers(ctx, []workspaceRow{row})
	if err != nil {
		return workspace.Workspace{}, err
	}
	return out[0], nil
}

// Save は名前・説明を上書きし、人のメンバーを ws.Members の人と同じにする(無い人は消し、ある人はロールを更新して足す)。
// エージェントのメンバーの行は AgentRepository の Create・Delete だけが書くので、ここでは消さず足さない
// (エージェントを作る前・消す前に読んだ集約で保存しても、その行を消したり書き戻したりしない)。
func (r *WorkspaceRepository) Save(ctx context.Context, ws workspace.Workspace) error {
	c := conn(ctx, r.DB)
	id := uuid.UUID(ws.ID)
	res := c.Model(&workspaceRow{}).Where("id = ?", id).
		Updates(map[string]any{"name": ws.Name.String(), "description": ws.Description.String(), "updated_at": time.Now()})
	if res.Error != nil {
		return fmt.Errorf("save workspace: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}

	members := make([]workspaceMemberRow, 0, len(ws.Members))
	for _, m := range toMemberRows(ws) {
		if principal.Kind(m.PrincipalKind).IsUser() {
			members = append(members, m)
		}
	}
	del := c.Where("workspace_id = ? AND principal_kind = ?", id, string(principal.KindUser))
	if len(members) > 0 {
		keys := make([][]any, 0, len(members))
		for _, m := range members {
			keys = append(keys, []any{m.PrincipalKind, m.PrincipalID})
		}
		del = del.Where("(principal_kind, principal_id) NOT IN ?", keys)
	}
	if err := del.Delete(&workspaceMemberRow{}).Error; err != nil {
		return fmt.Errorf("delete workspace members: %w", err)
	}
	if len(members) == 0 {
		return nil
	}
	err := c.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "workspace_id"}, {Name: "principal_kind"}, {Name: "principal_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"role"}),
	}).Create(&members).Error
	if err != nil {
		return fmt.Errorf("save workspace members: %w", err)
	}
	return nil
}

// AddMember はメンバーの行を 1 つ足す。すでにメンバーなら何もしない(ロールも変えない)。ワークスペースの行は押さえない。
// Save はメンバーの全体を書き直すのでワークスペースの行の FOR UPDATE が要るが、これは 1 行を足すだけなので、
// 呼び出し元がワークスペースを FOR SHARE で押さえた同じトランザクションの中で呼べる。トランザクションの中で呼ぶ。
func (r *WorkspaceRepository) AddMember(ctx context.Context, id workspace.ID, m workspace.Member) error {
	row := workspaceMemberRow{
		WorkspaceID:   uuid.UUID(id),
		PrincipalKind: string(m.Principal.Kind),
		PrincipalID:   m.Principal.ID,
		Role:          string(m.Role),
	}
	if err := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return fmt.Errorf("add workspace member: %w", err)
	}
	return nil
}

func (r *WorkspaceRepository) ListByPrincipal(ctx context.Context, p principal.Principal) ([]workspace.Workspace, error) {
	var rows []workspaceRow
	err := conn(ctx, r.DB).
		Where("id IN (?)", conn(ctx, r.DB).Model(&workspaceMemberRow{}).Select("workspace_id").
			Where("principal_kind = ? AND principal_id = ?", string(p.Kind), p.ID)).
		Order("created_at, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	return r.withMembers(ctx, rows)
}

func (r *WorkspaceRepository) FindMembership(ctx context.Context, id workspace.ID, p principal.Principal) (access.WorkspaceRole, error) {
	var row workspaceMemberRow
	err := conn(ctx, r.DB).
		Where("workspace_id = ? AND principal_kind = ? AND principal_id = ?", uuid.UUID(id), string(p.Kind), p.ID).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", fmt.Errorf("%w: workspace", domain.ErrNotFound)
		}
		return "", fmt.Errorf("find workspace membership: %w", err)
	}
	role, err := access.ParseWorkspaceRole(row.Role)
	if err != nil {
		return "", fmt.Errorf("corrupt workspace member %s/%s: %v", row.WorkspaceID, row.PrincipalID, err)
	}
	return role, nil
}

// withMembers は rows のワークスペースにメンバーを詰めて返す。表示名は人なら users、エージェントなら agents から LEFT JOIN で引き、
// 見つからなければデータ破損として扱う(INNER JOIN で黙って落とすと admin の数を数え違える)。
// サービスアカウントのうち service_accounts に行の無いものが自動化。
func (r *WorkspaceRepository) withMembers(ctx context.Context, rows []workspaceRow) ([]workspace.Workspace, error) {
	out := make([]workspace.Workspace, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	var members []memberWithName
	err := conn(ctx, r.DB).Table("workspace_members AS wm").
		Select("wm.workspace_id, wm.principal_kind, wm.principal_id, wm.role, COALESCE(u.display_name, a.display_name) AS display_name, "+
			"COALESCE(u.service_account, false) AS service_account, COALESCE(u.service_account, false) AND sa.user_id IS NULL AS automation").
		Joins("LEFT JOIN users AS u ON wm.principal_kind = ? AND u.id = wm.principal_id", string(principal.KindUser)).
		Joins("LEFT JOIN agents AS a ON wm.principal_kind = ? AND a.id = wm.principal_id", string(principal.KindAgent)).
		Joins("LEFT JOIN service_accounts AS sa ON sa.user_id = u.id").
		Where("wm.workspace_id IN ?", ids).
		Order("wm.created_at, wm.principal_kind, wm.principal_id").
		Scan(&members).Error
	if err != nil {
		return nil, fmt.Errorf("list workspace members: %w", err)
	}
	byWorkspace := make(map[uuid.UUID][]workspace.Member, len(rows))
	for _, mr := range members {
		m, err := mr.toDomain()
		if err != nil {
			return nil, err
		}
		byWorkspace[mr.WorkspaceID] = append(byWorkspace[mr.WorkspaceID], m)
	}
	for _, row := range rows {
		name, err := workspace.NewName(row.Name)
		if err != nil {
			return nil, fmt.Errorf("corrupt workspace %s: %v", row.ID, err)
		}
		desc, err := workspace.NewDescription(row.Description)
		if err != nil {
			return nil, fmt.Errorf("corrupt workspace %s: %v", row.ID, err)
		}
		out = append(out, workspace.Workspace{ID: workspace.ID(row.ID), Name: name, Description: desc, Members: byWorkspace[row.ID]})
	}
	return out, nil
}
