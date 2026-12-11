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
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// teamRow はチーム 1 件。名前はワークスペースの中で一意。
type teamRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_teams_workspace_name,priority:1"`
	Name        string    `gorm:"type:text;not null;uniqueIndex:idx_teams_workspace_name,priority:2"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (teamRow) TableName() string { return "teams" }

// teamMemberRow はチームのメンバー 1 人。ワークスペースから外れた人を全チームから外せるよう workspace_id も持つ。
type teamMemberRow struct {
	TeamID      uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID      uuid.UUID `gorm:"type:uuid;primaryKey;index:idx_team_members_workspace_user,priority:2"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null;index:idx_team_members_workspace_user,priority:1"`
	Role        string    `gorm:"type:text;not null"`
	CreatedAt   time.Time
}

func (teamMemberRow) TableName() string { return "team_members" }

// teamMemberWithName はメンバーの行に表示名を JOIN した読み出し用の形。
type teamMemberWithName struct {
	TeamID      uuid.UUID
	UserID      uuid.UUID
	Role        string
	DisplayName *string
}

func (row teamMemberWithName) toDomain() (team.Member, error) {
	role, err := access.ParseTeamRole(row.Role)
	if err != nil {
		return team.Member{}, fmt.Errorf("corrupt team member %s/%s: %v", row.TeamID, row.UserID, err)
	}
	if row.DisplayName == nil {
		return team.Member{}, fmt.Errorf("corrupt team member %s/%s: user not found", row.TeamID, row.UserID)
	}
	name, err := user.NewDisplayName(*row.DisplayName)
	if err != nil {
		return team.Member{}, fmt.Errorf("corrupt team member %s/%s: %v", row.TeamID, row.UserID, err)
	}
	return team.Member{UserID: user.ID(row.UserID), DisplayName: name, Role: role}, nil
}

func toTeamMemberRows(t team.Team) []teamMemberRow {
	rows := make([]teamMemberRow, 0, len(t.Members))
	for _, m := range t.Members {
		rows = append(rows, teamMemberRow{
			TeamID:      uuid.UUID(t.ID),
			UserID:      uuid.UUID(m.UserID),
			WorkspaceID: uuid.UUID(t.WorkspaceID),
			Role:        string(m.Role),
		})
	}
	return rows
}

type TeamRepository struct{ DB *gorm.DB }

func NewTeamRepository(db *gorm.DB) *TeamRepository {
	return &TeamRepository{DB: db}
}

// Create は ON CONFLICT DO NOTHING で同名(と ID の重複)を判定する。
func (r *TeamRepository) Create(ctx context.Context, t team.Team) error {
	c := conn(ctx, r.DB)
	row := teamRow{ID: uuid.UUID(t.ID), WorkspaceID: uuid.UUID(t.WorkspaceID), Name: t.Name.String()}
	res := c.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return fmt.Errorf("create team: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: team already exists", domain.ErrConflict)
	}
	if members := toTeamMemberRows(t); len(members) > 0 {
		if err := c.Create(&members).Error; err != nil {
			return fmt.Errorf("create team members: %w", err)
		}
	}
	return nil
}

func (r *TeamRepository) Find(ctx context.Context, scope access.WorkspaceScope, id team.ID) (team.Team, error) {
	return r.findOne(ctx, conn(ctx, r.DB), scope, id)
}

// FindForUpdate はチームの行を FOR UPDATE で読んでから、別の文でメンバーを読む。トランザクションの中で呼ぶ。
func (r *TeamRepository) FindForUpdate(ctx context.Context, scope access.WorkspaceScope, id team.ID) (team.Team, error) {
	return r.findOne(ctx, conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), scope, id)
}

func (r *TeamRepository) findOne(ctx context.Context, q *gorm.DB, scope access.WorkspaceScope, id team.ID) (team.Team, error) {
	var row teamRow
	if err := q.Where("id = ? AND workspace_id = ?", uuid.UUID(id), scope.WorkspaceID()).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return team.Team{}, fmt.Errorf("%w: team", domain.ErrNotFound)
		}
		return team.Team{}, fmt.Errorf("find team: %w", err)
	}
	out, err := r.withMembers(ctx, []teamRow{row})
	if err != nil {
		return team.Team{}, err
	}
	return out[0], nil
}

// Save はスコープのワークスペースのチームだけを書き換える。名前を上書きし、メンバーを t.Members と同じにする。
func (r *TeamRepository) Save(ctx context.Context, scope access.WorkspaceScope, t team.Team) error {
	if uuid.UUID(t.WorkspaceID) != scope.WorkspaceID() {
		return fmt.Errorf("%w: team", domain.ErrNotFound)
	}
	c := conn(ctx, r.DB)
	id := uuid.UUID(t.ID)
	res := c.Model(&teamRow{}).Where("id = ? AND workspace_id = ?", id, scope.WorkspaceID()).
		Updates(map[string]any{"name": t.Name.String()})
	if res.Error != nil {
		if errors.Is(res.Error, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: team name already used", domain.ErrConflict)
		}
		return fmt.Errorf("save team: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: team", domain.ErrNotFound)
	}
	members := toTeamMemberRows(t)
	del := c.Where("team_id = ?", id)
	if len(members) > 0 {
		ids := make([]uuid.UUID, 0, len(members))
		for _, m := range members {
			ids = append(ids, m.UserID)
		}
		del = del.Where("user_id NOT IN ?", ids)
	}
	if err := del.Delete(&teamMemberRow{}).Error; err != nil {
		return fmt.Errorf("delete team members: %w", err)
	}
	if len(members) == 0 {
		return nil
	}
	err := c.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "team_id"}, {Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"role"}),
	}).Create(&members).Error
	if err != nil {
		return fmt.Errorf("save team members: %w", err)
	}
	return nil
}

// Delete はスコープのワークスペースのチームだけを、メンバーごと消す。
func (r *TeamRepository) Delete(ctx context.Context, scope access.WorkspaceScope, id team.ID) error {
	c := conn(ctx, r.DB)
	res := c.Where("id = ? AND workspace_id = ?", uuid.UUID(id), scope.WorkspaceID()).Delete(&teamRow{})
	if res.Error != nil {
		return fmt.Errorf("delete team: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: team", domain.ErrNotFound)
	}
	if err := c.Where("team_id = ?", uuid.UUID(id)).Delete(&teamMemberRow{}).Error; err != nil {
		return fmt.Errorf("delete team members: %w", err)
	}
	return nil
}

func (r *TeamRepository) List(ctx context.Context, scope access.WorkspaceScope) ([]team.Team, error) {
	var rows []teamRow
	err := conn(ctx, r.DB).Where("workspace_id = ?", scope.WorkspaceID()).Order("created_at, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list teams: %w", err)
	}
	return r.withMembers(ctx, rows)
}

// FindSharedMany は ids のチームを ID 昇順に FOR SHARE で読み(複数の行を同じ順で押さえてデッドロックを避ける)、
// 別の文でメンバーを詰める。1 つでも無い・別のワークスペースのものなら ErrValidation(本文で参照する ID は 404 に
// しない)。重複した ID は 1 件として扱う。トランザクションの中で呼ぶ。
func (r *TeamRepository) FindSharedMany(ctx context.Context, scope access.WorkspaceScope, ids []team.ID) ([]team.Team, error) {
	if len(ids) == 0 {
		return []team.Team{}, nil
	}
	uids := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		uids = append(uids, uuid.UUID(id))
	}
	slices.SortFunc(uids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	uids = slices.Compact(uids)
	var rows []teamRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}).
		Where("workspace_id = ? AND id IN ?", scope.WorkspaceID(), uids).Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("find teams: %w", err)
	}
	if len(rows) != len(uids) {
		return nil, fmt.Errorf("%w: unknown team", domain.ErrValidation)
	}
	return r.withMembers(ctx, rows)
}

func (r *TeamRepository) ListByMember(ctx context.Context, scope access.WorkspaceScope, uid user.ID) ([]team.Team, error) {
	var rows []teamRow
	err := conn(ctx, r.DB).
		Where("workspace_id = ? AND id IN (?)", scope.WorkspaceID(),
			conn(ctx, r.DB).Model(&teamMemberRow{}).Select("team_id").
				Where("workspace_id = ? AND user_id = ?", scope.WorkspaceID(), uuid.UUID(uid))).
		Order("created_at, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list teams by member: %w", err)
	}
	return r.withMembers(ctx, rows)
}

// RemoveUserFromAll は ws のすべてのチームから uid を外す。ワークスペースからメンバーを外すトランザクションの中で呼ぶ。
func (r *TeamRepository) RemoveUserFromAll(ctx context.Context, ws workspace.ID, uid user.ID) error {
	err := conn(ctx, r.DB).Where("workspace_id = ? AND user_id = ?", uuid.UUID(ws), uuid.UUID(uid)).
		Delete(&teamMemberRow{}).Error
	if err != nil {
		return fmt.Errorf("remove user from teams: %w", err)
	}
	return nil
}

// withMembers は rows のチームにメンバーを詰めて返す。表示名は users から LEFT JOIN で引き、
// 見つからなければデータ破損として扱う。
func (r *TeamRepository) withMembers(ctx context.Context, rows []teamRow) ([]team.Team, error) {
	out := make([]team.Team, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	var members []teamMemberWithName
	err := conn(ctx, r.DB).Table("team_members AS tm").
		Select("tm.team_id, tm.user_id, tm.role, u.display_name").
		Joins("LEFT JOIN users AS u ON u.id = tm.user_id").
		Where("tm.team_id IN ?", ids).
		Order("tm.created_at, tm.user_id").
		Scan(&members).Error
	if err != nil {
		return nil, fmt.Errorf("list team members: %w", err)
	}
	byTeam := make(map[uuid.UUID][]team.Member, len(rows))
	for _, mr := range members {
		m, err := mr.toDomain()
		if err != nil {
			return nil, err
		}
		byTeam[mr.TeamID] = append(byTeam[mr.TeamID], m)
	}
	for _, row := range rows {
		name, err := team.NewName(row.Name)
		if err != nil {
			return nil, fmt.Errorf("corrupt team %s: %v", row.ID, err)
		}
		out = append(out, team.Team{ID: team.ID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), Name: name, Members: byTeam[row.ID]})
	}
	return out, nil
}
