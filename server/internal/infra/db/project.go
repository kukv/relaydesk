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
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const dateLayout = "2006-01-02"

// projectRow はプロジェクト 1 件。キーはワークスペースの中で一意。next_task_number はタスクの次の連番で、
// 集約には持たせない(NextTaskNumber だけが増やす)。
type projectRow struct {
	ID             uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WorkspaceID    uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:idx_projects_workspace_key,priority:1;index:idx_projects_workspace_owner,priority:1"`
	Key            string     `gorm:"type:text;not null;uniqueIndex:idx_projects_workspace_key,priority:2"`
	Name           string     `gorm:"type:text;not null"`
	Description    string     `gorm:"type:text;not null"`
	StartDate      *time.Time `gorm:"type:date"`
	EndDate        *time.Time `gorm:"type:date"`
	Status         string     `gorm:"type:text;not null"`
	Visibility     string     `gorm:"type:text;not null"`
	OwnerID        uuid.UUID  `gorm:"type:uuid;not null;index:idx_projects_workspace_owner,priority:2"`
	Context        string     `gorm:"type:text;not null"`
	NextTaskNumber int        `gorm:"not null;default:1"`
	ArchivedAt     *time.Time `gorm:"type:timestamptz"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (projectRow) TableName() string { return "projects" }

// projectParticipantRow はプロジェクトの参加者 1 件(人・チーム・エージェント)。ワークスペースから外れた人・削除したチームを
// すべてのプロジェクトから外せるよう workspace_id も持つ。
type projectParticipantRow struct {
	ProjectID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	Kind          string    `gorm:"type:text;primaryKey;index:idx_project_participants_lookup,priority:2"`
	ParticipantID uuid.UUID `gorm:"type:uuid;primaryKey;index:idx_project_participants_lookup,priority:3"`
	WorkspaceID   uuid.UUID `gorm:"type:uuid;not null;index:idx_project_participants_lookup,priority:1"`
	CreatedAt     time.Time
}

func (projectParticipantRow) TableName() string { return "project_participants" }

func toProjectRow(p project.Project) projectRow {
	start, end := periodColumns(p.Period)
	return projectRow{
		ID:             uuid.UUID(p.ID),
		WorkspaceID:    uuid.UUID(p.WorkspaceID),
		Key:            p.Key.String(),
		Name:           p.Name.String(),
		Description:    p.Description.String(),
		StartDate:      start,
		EndDate:        end,
		Status:         string(p.Status),
		Visibility:     string(p.Visibility),
		OwnerID:        uuid.UUID(p.Owner),
		Context:        p.Context.String(),
		NextTaskNumber: 1,
		ArchivedAt:     p.ArchivedAt,
	}
}

// periodColumns は期間を date 列の値にする。無い端は NULL。
func periodColumns(p calendar.Period) (*time.Time, *time.Time) {
	col := func(d calendar.Date, ok bool) *time.Time {
		if !ok {
			return nil
		}
		// calendar.Date は検証済みの YYYY-MM-DD なので失敗しない。
		t, _ := time.Parse(dateLayout, d.String())
		return &t
	}
	start, hasStart := p.Start()
	end, hasEnd := p.End()
	return col(start, hasStart), col(end, hasEnd)
}

func toParticipantRows(p project.Project) []projectParticipantRow {
	rows := make([]projectParticipantRow, 0, len(p.Participants))
	for _, x := range p.Participants {
		rows = append(rows, projectParticipantRow{
			ProjectID:     uuid.UUID(p.ID),
			Kind:          string(x.Kind),
			ParticipantID: x.ID,
			WorkspaceID:   uuid.UUID(p.WorkspaceID),
		})
	}
	return rows
}

func (row projectRow) toDomain(participants []project.Participant) (project.Project, error) {
	corrupt := func(err error) (project.Project, error) {
		return project.Project{}, fmt.Errorf("corrupt project %s: %v", row.ID, err)
	}
	key, err := project.NewKey(row.Key)
	if err != nil {
		return corrupt(err)
	}
	name, err := project.NewName(row.Name)
	if err != nil {
		return corrupt(err)
	}
	desc, err := project.NewDescription(row.Description)
	if err != nil {
		return corrupt(err)
	}
	pctx, err := project.NewContext(row.Context)
	if err != nil {
		return corrupt(err)
	}
	status, err := project.ParseStatus(row.Status)
	if err != nil {
		return corrupt(err)
	}
	vis, err := project.ParseVisibility(row.Visibility)
	if err != nil {
		return corrupt(err)
	}
	start, hasStart, err := dateColumn(row.StartDate)
	if err != nil {
		return corrupt(err)
	}
	end, hasEnd, err := dateColumn(row.EndDate)
	if err != nil {
		return corrupt(err)
	}
	period, err := calendar.NewPeriod(start, hasStart, end, hasEnd)
	if err != nil {
		return corrupt(err)
	}
	return project.Project{
		ID:           project.ID(row.ID),
		WorkspaceID:  workspace.ID(row.WorkspaceID),
		Key:          key,
		Name:         name,
		Description:  desc,
		Period:       period,
		Status:       status,
		Visibility:   vis,
		Owner:        user.ID(row.OwnerID),
		Participants: participants,
		Context:      pctx,
		ArchivedAt:   row.ArchivedAt,
	}, nil
}

func dateColumn(t *time.Time) (calendar.Date, bool, error) {
	if t == nil {
		return calendar.Date{}, false, nil
	}
	d, err := calendar.ParseDate(t.Format(dateLayout))
	if err != nil {
		return calendar.Date{}, false, err
	}
	return d, true, nil
}

type ProjectRepository struct{ DB *gorm.DB }

func NewProjectRepository(db *gorm.DB) *ProjectRepository {
	return &ProjectRepository{DB: db}
}

// Create は ON CONFLICT DO NOTHING で同じキー(と ID の重複)を判定する。
func (r *ProjectRepository) Create(ctx context.Context, p project.Project) error {
	c := conn(ctx, r.DB)
	row := toProjectRow(p)
	res := c.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return fmt.Errorf("create project: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: project key already used", domain.ErrConflict)
	}
	if rows := toParticipantRows(p); len(rows) > 0 {
		if err := c.Create(&rows).Error; err != nil {
			return fmt.Errorf("create project participants: %w", err)
		}
	}
	return nil
}

func (r *ProjectRepository) Find(ctx context.Context, scope access.WorkspaceScope, id project.ID) (project.Project, error) {
	return r.findOne(ctx, conn(ctx, r.DB), scope.WorkspaceID(), uuid.UUID(id))
}

// FindIDByKey はスコープを受けない読み取りの例外(理由は apptask.ProjectReader の doc コメントにある)。
func (r *ProjectRepository) FindIDByKey(ctx context.Context, ws workspace.ID, key project.Key) (project.ID, error) {
	var ids []uuid.UUID
	err := conn(ctx, r.DB).Model(&projectRow{}).Where("workspace_id = ? AND key = ?", uuid.UUID(ws), key.String()).Pluck("id", &ids).Error
	if err != nil {
		return project.ID{}, fmt.Errorf("find project by key: %w", err)
	}
	if len(ids) == 0 {
		return project.ID{}, fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	return project.ID(ids[0]), nil
}

// FindForUpdate はプロジェクトの行を FOR UPDATE で読んでから、別の文で参加者を読む(ロックを待つ間にコミットされた
// 参加者の変更も見えるように)。トランザクションの中で呼ぶ。
func (r *ProjectRepository) FindForUpdate(ctx context.Context, ps access.ProjectScope) (project.Project, error) {
	return r.findOne(ctx, conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}), ps.Workspace().WorkspaceID(), ps.ProjectID())
}

func (r *ProjectRepository) findOne(ctx context.Context, q *gorm.DB, ws, id uuid.UUID) (project.Project, error) {
	var row projectRow
	if err := q.Where("id = ? AND workspace_id = ?", id, ws).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return project.Project{}, fmt.Errorf("%w: project", domain.ErrNotFound)
		}
		return project.Project{}, fmt.Errorf("find project: %w", err)
	}
	out, err := r.withParticipants(ctx, []projectRow{row})
	if err != nil {
		return project.Project{}, err
	}
	return out[0], nil
}

// Save は ps のプロジェクトだけを書き換える。キー・連番は変えない。参加者は今の行と比べ、p に無い行を消し、
// 無い行を足す(集合を丸ごと消して入れ直さない)。プロジェクトの行を FOR UPDATE で押さえたトランザクションの中で呼ぶ。
func (r *ProjectRepository) Save(ctx context.Context, ps access.ProjectScope, p project.Project) error {
	ws, id := ps.Workspace().WorkspaceID(), ps.ProjectID()
	if uuid.UUID(p.ID) != id || uuid.UUID(p.WorkspaceID) != ws {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	c := conn(ctx, r.DB)
	start, end := periodColumns(p.Period)
	res := c.Model(&projectRow{}).Where("id = ? AND workspace_id = ?", id, ws).Updates(map[string]any{
		"name":        p.Name.String(),
		"description": p.Description.String(),
		"start_date":  start,
		"end_date":    end,
		"status":      string(p.Status),
		"visibility":  string(p.Visibility),
		"owner_id":    uuid.UUID(p.Owner),
		"context":     p.Context.String(),
		"archived_at": p.ArchivedAt,
	})
	if res.Error != nil {
		return fmt.Errorf("save project: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	return r.saveParticipants(c, p)
}

type participantKey struct {
	kind string
	id   uuid.UUID
}

func (r *ProjectRepository) saveParticipants(c *gorm.DB, p project.Project) error {
	var current []projectParticipantRow
	if err := c.Where("project_id = ?", uuid.UUID(p.ID)).Find(&current).Error; err != nil {
		return fmt.Errorf("list project participants: %w", err)
	}
	have := make(map[participantKey]bool, len(current))
	for _, row := range current {
		have[participantKey{row.Kind, row.ParticipantID}] = true
	}
	want := make(map[participantKey]bool, len(p.Participants))
	var added []projectParticipantRow
	for _, row := range toParticipantRows(p) {
		k := participantKey{row.Kind, row.ParticipantID}
		want[k] = true
		if !have[k] {
			added = append(added, row)
		}
	}
	for _, row := range current {
		if want[participantKey{row.Kind, row.ParticipantID}] {
			continue
		}
		err := c.Where("project_id = ? AND kind = ? AND participant_id = ?", row.ProjectID, row.Kind, row.ParticipantID).
			Delete(&projectParticipantRow{}).Error
		if err != nil {
			return fmt.Errorf("delete project participant: %w", err)
		}
	}
	if len(added) == 0 {
		return nil
	}
	if err := c.Create(&added).Error; err != nil {
		return fmt.Errorf("add project participants: %w", err)
	}
	return nil
}

// List は visibleProjectIDs で絞り、作成順に返す。一覧ではコンテキストを読まない(大きいため)。
func (r *ProjectRepository) List(ctx context.Context, scope access.WorkspaceScope) ([]project.Project, error) {
	var rows []projectRow
	err := conn(ctx, r.DB).Omit("context").
		Where("id IN (?)", visibleProjectIDs(conn(ctx, r.DB), scope)).
		Order("created_at, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	return r.withParticipants(ctx, rows)
}

// OwnedBy はメンバーを外すトランザクションの中(MemberRemovalHook)からだけ呼ぶ。
func (r *ProjectRepository) OwnedBy(ctx context.Context, ws workspace.ID, uid user.ID) (bool, error) {
	var n int64
	err := conn(ctx, r.DB).Model(&projectRow{}).
		Where("workspace_id = ? AND owner_id = ?", uuid.UUID(ws), uuid.UUID(uid)).Limit(1).Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("find owned projects: %w", err)
	}
	return n > 0, nil
}

// RemoveUserParticipant はメンバーを外すトランザクションの中(MemberRemovalHook)からだけ呼ぶ。プロジェクトを
// 変える操作はワークスペースの行を FOR SHARE で押さえるので、外す操作(FOR UPDATE)と直列になる。
func (r *ProjectRepository) RemoveUserParticipant(ctx context.Context, ws workspace.ID, uid user.ID) error {
	err := conn(ctx, r.DB).
		Where("workspace_id = ? AND kind = ? AND participant_id = ?", uuid.UUID(ws), string(project.ParticipantUser), uuid.UUID(uid)).
		Delete(&projectParticipantRow{}).Error
	if err != nil {
		return fmt.Errorf("remove user from projects: %w", err)
	}
	return nil
}

// RemoveAgentParticipant はエージェントを消すトランザクションの中(MemberRemovalHook)からだけ呼ぶ。エージェントの
// 削除はワークスペースの行を FOR UPDATE で押さえるので、プロジェクトを変える操作(FOR SHARE)と直列になる。
func (r *ProjectRepository) RemoveAgentParticipant(ctx context.Context, ws workspace.ID, id uuid.UUID) error {
	err := conn(ctx, r.DB).
		Where("workspace_id = ? AND kind = ? AND participant_id = ?", uuid.UUID(ws), string(project.ParticipantAgent), id).
		Delete(&projectParticipantRow{}).Error
	if err != nil {
		return fmt.Errorf("remove agent from projects: %w", err)
	}
	return nil
}

// RemoveTeamParticipant はチームを削除するトランザクションの中(TeamDeletionHook)からだけ呼ぶ。チームの削除は
// ワークスペースの行を FOR SHARE でしか押さえず、プロジェクトの変更と並行して走るので、参加チームとして持つ
// プロジェクトの行を ID 昇順に FOR UPDATE で押さえてから消す。参加者を読んだ後の保存が、消した行を書き戻さない。
func (r *ProjectRepository) RemoveTeamParticipant(ctx context.Context, ws workspace.ID, id team.ID) error {
	ofTeam := func() *gorm.DB {
		return conn(ctx, r.DB).Model(&projectParticipantRow{}).
			Where("workspace_id = ? AND kind = ? AND participant_id = ?", uuid.UUID(ws), string(project.ParticipantTeam), uuid.UUID(id))
	}
	var locked []uuid.UUID // ロックを取るためだけに読む。値は使わない。
	err := conn(ctx, r.DB).Model(&projectRow{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("workspace_id = ? AND id IN (?)", uuid.UUID(ws), ofTeam().Select("project_id")).
		Order("id").Pluck("id", &locked).Error
	if err != nil {
		return fmt.Errorf("lock projects of team: %w", err)
	}
	if err := ofTeam().Delete(&projectParticipantRow{}).Error; err != nil {
		return fmt.Errorf("remove team from projects: %w", err)
	}
	return nil
}

// NextTaskNumber は UPDATE でプロジェクトの行をロックして連番を 1 増やし、増やす前の値を返す。
// トランザクションの中で呼ぶ。
func (r *ProjectRepository) NextTaskNumber(ctx context.Context, ps access.ProjectScope) (int, error) {
	var next []int
	err := conn(ctx, r.DB).Raw(
		"UPDATE projects SET next_task_number = next_task_number + 1 WHERE id = ? AND workspace_id = ? RETURNING next_task_number - 1",
		ps.ProjectID(), ps.Workspace().WorkspaceID()).Scan(&next).Error
	if err != nil {
		return 0, fmt.Errorf("next task number: %w", err)
	}
	if len(next) == 0 {
		return 0, fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	return next[0], nil
}

// withParticipants は rows のプロジェクトに参加者を詰めて返す。
func (r *ProjectRepository) withParticipants(ctx context.Context, rows []projectRow) ([]project.Project, error) {
	out := make([]project.Project, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	var prows []projectParticipantRow
	err := conn(ctx, r.DB).Where("project_id IN ?", ids).Order("created_at, kind, participant_id").Find(&prows).Error
	if err != nil {
		return nil, fmt.Errorf("list project participants: %w", err)
	}
	byProject := make(map[uuid.UUID][]project.Participant, len(rows))
	for _, pr := range prows {
		kind, err := project.ParseParticipantKind(pr.Kind)
		if err != nil {
			return nil, fmt.Errorf("corrupt project participant %s/%s: %v", pr.ProjectID, pr.ParticipantID, err)
		}
		byProject[pr.ProjectID] = append(byProject[pr.ProjectID], project.Participant{Kind: kind, ID: pr.ParticipantID})
	}
	for _, row := range rows {
		p, err := row.toDomain(byProject[row.ID])
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
