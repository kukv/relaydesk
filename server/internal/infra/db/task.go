package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// taskRow はタスク 1 件。番号はプロジェクトの中で一意。properties はカスタムプロパティの値(キーは定義の ID)で、
// 使っていない定義の値も残す。
type taskRow struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WorkspaceID   uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:idx_tasks_issue,priority:1,where:issue_repository_id IS NOT NULL"`
	ProjectID     uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:idx_tasks_project_number,priority:1"`
	Number        int        `gorm:"not null;uniqueIndex:idx_tasks_project_number,priority:2"`
	Title         string     `gorm:"type:text;not null"`
	Body          string     `gorm:"type:text;not null"`
	StatusID      uuid.UUID  `gorm:"type:uuid;not null;index:idx_tasks_status"`
	StartDate     *time.Time `gorm:"type:date"`
	DueDate       *time.Time `gorm:"type:date"`
	MilestoneID   *uuid.UUID `gorm:"type:uuid"`
	ParentID      *uuid.UUID `gorm:"type:uuid;index:idx_tasks_parent"`
	Properties    []byte     `gorm:"type:jsonb;not null;default:'{}';index:idx_tasks_properties,type:gin,expression:properties jsonb_path_ops"`
	CreatedByKind string     `gorm:"type:text;not null"`
	CreatedByID   uuid.UUID  `gorm:"type:uuid;not null"`
	CreatedAt     time.Time
	UpdatedAt     time.Time

	// HandedBack は自動化が人に戻した印(task.Task.HandedBack)。
	HandedBack bool `gorm:"not null;default:false"`

	// 取り込み元の GitHub Issue(取り込んだタスクだけ)。4 列とも NULL か、4 列とも値がある。同じワークスペースの
	// 同じ Issue は 1 件だけ(部分一意索引 idx_tasks_issue)。
	IssueRepositoryID   *int64  `gorm:"uniqueIndex:idx_tasks_issue,priority:2,where:issue_repository_id IS NOT NULL"`
	IssueRepositoryName *string `gorm:"type:text"`
	IssueNumber         *int    `gorm:"uniqueIndex:idx_tasks_issue,priority:3,where:issue_repository_id IS NOT NULL"`
	IssueURL            *string `gorm:"type:text"`
}

func (taskRow) TableName() string { return "tasks" }

// taskLabelRow はタスクに付いたラベル 1 件。ラベルの削除で外せるよう label_id に索引を張る。
type taskLabelRow struct {
	TaskID      uuid.UUID `gorm:"type:uuid;primaryKey"`
	LabelID     uuid.UUID `gorm:"type:uuid;primaryKey;index:idx_task_labels_label"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null"`
}

func (taskLabelRow) TableName() string { return "task_labels" }

// taskAssigneeRow はタスクの担当者 1 件(人・チーム・エージェント)。チームの削除で外せるよう (kind, assignee_id) に
// 索引を張る。
type taskAssigneeRow struct {
	TaskID      uuid.UUID `gorm:"type:uuid;primaryKey"`
	Kind        string    `gorm:"type:text;primaryKey;index:idx_task_assignees_assignee,priority:1"`
	AssigneeID  uuid.UUID `gorm:"type:uuid;primaryKey;index:idx_task_assignees_assignee,priority:2"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null"`
}

func (taskAssigneeRow) TableName() string { return "task_assignees" }

// taskRelationRow はタスクの関連 1 件。相手のタスクは ID だけを持ち、キーやタイトルを写さない。同じ組・同じ種類は
// 1 つだけ(related は From < To に並べ替えて保存する)。相手の側から引けるよう to_task_id に索引を張る。
type taskRelationRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null"`
	FromTaskID  uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_task_relations_pair,priority:1"`
	ToTaskID    uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_task_relations_pair,priority:2;index:idx_task_relations_to"`
	Kind        string    `gorm:"type:text;not null;uniqueIndex:idx_task_relations_pair,priority:3"`
	CreatedAt   time.Time
}

func (taskRelationRow) TableName() string { return "task_relations" }

// taskAliasRow は移す前のタスクの ID(プロジェクトと番号)1 件。キーでの取得で、移した先のタスクに転送する。番号は
// プロジェクトの連番から取って使い回さないので、今のタスクの番号とも、ほかの旧 ID とも重ならない。タスクの削除で
// 消せるよう task_id に索引を張る。
type taskAliasRow struct {
	ProjectID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	Number      int       `gorm:"primaryKey;autoIncrement:false"`
	TaskID      uuid.UUID `gorm:"type:uuid;not null;index:idx_task_aliases_task"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null"`
}

func (taskAliasRow) TableName() string { return "task_aliases" }

func (row taskRelationRow) toDomain() (task.Relation, error) {
	kind, err := task.ParseRelationKind(row.Kind)
	if err != nil {
		return task.Relation{}, fmt.Errorf("corrupt task relation %s: %v", row.ID, err)
	}
	return task.Relation{
		ID:          task.RelationID(row.ID),
		WorkspaceID: workspace.ID(row.WorkspaceID),
		From:        task.ID(row.FromTaskID),
		To:          task.ID(row.ToTaskID),
		Kind:        kind,
	}, nil
}

func toTaskRow(t task.Task) (taskRow, error) {
	start, due := periodColumns(t.Period)
	props, err := propertiesColumn(t.Properties)
	if err != nil {
		return taskRow{}, err
	}
	row := taskRow{
		ID:            uuid.UUID(t.ID),
		WorkspaceID:   uuid.UUID(t.WorkspaceID),
		ProjectID:     uuid.UUID(t.ProjectID),
		Number:        t.Number.Int(),
		Title:         t.Title.String(),
		Body:          t.Body.String(),
		StatusID:      uuid.UUID(t.StatusID),
		StartDate:     start,
		DueDate:       due,
		MilestoneID:   optionalUUID(uuid.UUID(t.MilestoneID), t.HasMilestone),
		ParentID:      optionalUUID(uuid.UUID(t.ParentID), t.HasParent),
		Properties:    props,
		CreatedByKind: string(t.CreatedBy.Kind),
		CreatedByID:   t.CreatedBy.ID,
		HandedBack:    t.HandedBack,
	}
	if t.HasIssue {
		id, name, n, url := t.Issue.RepositoryID(), t.Issue.RepositoryName(), t.Issue.Number(), t.Issue.URL()
		row.IssueRepositoryID, row.IssueRepositoryName, row.IssueNumber, row.IssueURL = &id, &name, &n, &url
	}
	return row, nil
}

func optionalUUID(id uuid.UUID, has bool) *uuid.UUID {
	if !has {
		return nil
	}
	return &id
}

// propertiesColumn はプロパティの値を、定義の ID をキーにした JSON のオブジェクトにする。
func propertiesColumn(props map[property.ID]property.Value) ([]byte, error) {
	m := make(map[string]json.RawMessage, len(props))
	for id, v := range props {
		m[id.String()] = v.JSON()
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("marshal task properties: %w", err)
	}
	return b, nil
}

func toLabelRows(t task.Task) []taskLabelRow {
	rows := make([]taskLabelRow, 0, len(t.Labels))
	for _, id := range t.Labels {
		rows = append(rows, taskLabelRow{TaskID: uuid.UUID(t.ID), LabelID: uuid.UUID(id), WorkspaceID: uuid.UUID(t.WorkspaceID)})
	}
	return rows
}

func toAssigneeRows(t task.Task) []taskAssigneeRow {
	rows := make([]taskAssigneeRow, 0, len(t.Assignees))
	for _, a := range t.Assignees {
		rows = append(rows, taskAssigneeRow{TaskID: uuid.UUID(t.ID), Kind: string(a.Kind), AssigneeID: a.ID, WorkspaceID: uuid.UUID(t.WorkspaceID)})
	}
	return rows
}

// toDomain は行と、別に読んだラベル・担当者・プロパティの定義からタスクを組み立てる。保存済みのプロパティの値は
// DecodeStored で形だけを読む(アーカイブされた選択肢・ワークスペースから外れた人の値もそのまま読む)。
func (row taskRow) toDomain(labels []label.ID, assignees []task.Assignee, defs map[uuid.UUID]property.Definition) (task.Task, error) {
	corrupt := func(err error) (task.Task, error) {
		return task.Task{}, fmt.Errorf("corrupt task %s: %v", row.ID, err)
	}
	number, err := task.NewNumber(row.Number)
	if err != nil {
		return corrupt(err)
	}
	title, err := task.NewTitle(row.Title)
	if err != nil {
		return corrupt(err)
	}
	body, err := task.NewBody(row.Body)
	if err != nil {
		return corrupt(err)
	}
	start, hasStart, err := dateColumn(row.StartDate)
	if err != nil {
		return corrupt(err)
	}
	due, hasDue, err := dateColumn(row.DueDate)
	if err != nil {
		return corrupt(err)
	}
	period, err := calendar.NewPeriod(start, hasStart, due, hasDue)
	if err != nil {
		return corrupt(err)
	}
	kind, err := principal.ParseKind(row.CreatedByKind)
	if err != nil {
		return corrupt(err)
	}
	raw, err := decodeProperties(row.Properties)
	if err != nil {
		return corrupt(err)
	}
	props := make(map[property.ID]property.Value, len(raw))
	for id, v := range raw {
		d, ok := defs[id]
		if !ok {
			// 定義は消せない(アーカイブだけ)ので、無ければデータ破損。
			return corrupt(fmt.Errorf("unknown property definition %s", id))
		}
		val, err := d.DecodeStored(v)
		if err != nil {
			return corrupt(err)
		}
		props[property.ID(id)] = val
	}
	t := task.Task{
		ID:          task.ID(row.ID),
		WorkspaceID: workspace.ID(row.WorkspaceID),
		ProjectID:   project.ID(row.ProjectID),
		Number:      number,
		Title:       title,
		Body:        body,
		StatusID:    status.ID(row.StatusID),
		Period:      period,
		Labels:      labels,
		Assignees:   assignees,
		Properties:  props,
		CreatedBy:   principal.Principal{Kind: kind, ID: row.CreatedByID},
		HandedBack:  row.HandedBack,
	}
	if row.MilestoneID != nil {
		t.MilestoneID, t.HasMilestone = project.MilestoneID(*row.MilestoneID), true
	}
	if row.ParentID != nil {
		t.ParentID, t.HasParent = task.ID(*row.ParentID), true
	}
	if row.IssueRepositoryID != nil {
		if row.IssueRepositoryName == nil || row.IssueNumber == nil || row.IssueURL == nil {
			return corrupt(errors.New("incomplete issue source"))
		}
		src, err := task.NewIssueSource(*row.IssueRepositoryID, *row.IssueRepositoryName, *row.IssueNumber, *row.IssueURL)
		if err != nil {
			return corrupt(err)
		}
		t.Issue, t.HasIssue = src, true
	}
	return t, nil
}

func decodeProperties(b []byte) (map[uuid.UUID]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]json.RawMessage, len(m))
	for k, v := range m {
		id, err := uuid.Parse(k)
		if err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, nil
}

type TaskRepository struct{ DB *gorm.DB }

func NewTaskRepository(db *gorm.DB) *TaskRepository {
	return &TaskRepository{DB: db}
}

var _ apptask.Repository = (*TaskRepository)(nil)

// inTaskProject はスコープのプロジェクトのタスクに絞る。別のプロジェクトのタスクは行が無いのと同じ扱いになる。
func inTaskProject(q *gorm.DB, ps access.ProjectScope) *gorm.DB {
	return q.Where("tasks.workspace_id = ? AND tasks.project_id = ?", ps.Workspace().WorkspaceID(), ps.ProjectID())
}

// Locate は visibleProjectIDs で絞るので、見えないプロジェクトのタスクは無いタスクと同じ ErrNotFound になる。
func (r *TaskRepository) Locate(ctx context.Context, scope access.WorkspaceScope, id task.ID) (project.ID, error) {
	var pids []uuid.UUID
	err := conn(ctx, r.DB).Model(&taskRow{}).
		Where("id = ? AND workspace_id = ? AND project_id IN (?)", uuid.UUID(id), scope.WorkspaceID(), visibleProjectIDs(conn(ctx, r.DB), scope)).
		Pluck("project_id", &pids).Error
	if err != nil {
		return project.ID{}, fmt.Errorf("locate task: %w", err)
	}
	if len(pids) == 0 {
		return project.ID{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return project.ID(pids[0]), nil
}

// CurrentProject はワークスペース ws のタスク id の今の所属プロジェクトを返す。可視性では絞らない(読み取りのスコープの
// 例外。run の変化の SSE の合図の宛先を決めるのと、run の途中でタスクが消されたかを見分けるのにだけ使い、配信先は合図を受けた側がプロジェクトを読める人に絞る)。
// タスクが無ければ(別のワークスペースのものを含む)ErrNotFound。
func (r *TaskRepository) CurrentProject(ctx context.Context, ws workspace.ID, id task.ID) (project.ID, error) {
	var pids []uuid.UUID
	err := conn(ctx, r.DB).Model(&taskRow{}).Where("id = ? AND workspace_id = ?", uuid.UUID(id), uuid.UUID(ws)).
		Pluck("project_id", &pids).Error
	if err != nil {
		return project.ID{}, fmt.Errorf("find task project: %w", err)
	}
	if len(pids) == 0 {
		return project.ID{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return project.ID(pids[0]), nil
}

func (r *TaskRepository) Create(ctx context.Context, ps access.ProjectScope, t task.Task) error {
	if uuid.UUID(t.ProjectID) != ps.ProjectID() || uuid.UUID(t.WorkspaceID) != ps.Workspace().WorkspaceID() {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	row, err := toTaskRow(t)
	if err != nil {
		return err
	}
	c := conn(ctx, r.DB)
	if err := c.Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			// 取り込み済みの Issue の重複と番号の重複は、制約の名前で見分ける。
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.ConstraintName == "idx_tasks_issue" {
				return fmt.Errorf("%w: issue already imported", domain.ErrConflict)
			}
			return fmt.Errorf("%w: task number already used", domain.ErrConflict)
		}
		return fmt.Errorf("create task: %w", err)
	}
	if rows := toLabelRows(t); len(rows) > 0 {
		if err := c.Create(&rows).Error; err != nil {
			return fmt.Errorf("create task labels: %w", err)
		}
	}
	if rows := toAssigneeRows(t); len(rows) > 0 {
		if err := c.Create(&rows).Error; err != nil {
			return fmt.Errorf("create task assignees: %w", err)
		}
	}
	return nil
}

func (r *TaskRepository) Find(ctx context.Context, ps access.ProjectScope, id task.ID) (apptask.TaskRecord, error) {
	recs, err := r.find(ctx, inTaskProject(conn(ctx, r.DB), ps).Where("tasks.id = ?", uuid.UUID(id)))
	if err != nil {
		return apptask.TaskRecord{}, err
	}
	if len(recs) == 0 {
		return apptask.TaskRecord{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return recs[0], nil
}

// FindForUpdate はタスクの行を FOR UPDATE で押さえてから、別の文で読み直す(ロックを待つ間にコミットされた
// ラベル・担当者の変更も見えるように)。トランザクションの中で呼ぶ。
func (r *TaskRepository) FindForUpdate(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error) {
	locked, err := r.lock(ctx, ps, []uuid.UUID{uuid.UUID(id)})
	if err != nil {
		return task.Task{}, err
	}
	if len(locked) == 0 {
		return task.Task{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	rec, err := r.Find(ctx, ps, id)
	if err != nil {
		return task.Task{}, err
	}
	return rec.Task, nil
}

// FindShared はタスクの行を FOR SHARE で押さえてから、別の文で読み直す。トランザクションの中で呼ぶ。
func (r *TaskRepository) FindShared(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error) {
	var locked []uuid.UUID
	err := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}), ps).Clauses(clause.Locking{Strength: "SHARE"}).
		Where("tasks.id = ?", uuid.UUID(id)).Pluck("tasks.id", &locked).Error
	if err != nil {
		return task.Task{}, fmt.Errorf("lock task: %w", err)
	}
	if len(locked) == 0 {
		return task.Task{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	rec, err := r.Find(ctx, ps, id)
	if err != nil {
		return task.Task{}, err
	}
	return rec.Task, nil
}

// LockPair は a と b の行を ID 昇順に FOR UPDATE で押さえてから読む。トランザクションの中で呼ぶ。
func (r *TaskRepository) LockPair(ctx context.Context, ps access.ProjectScope, a, b task.ID) (task.Task, task.Task, error) {
	ids := []uuid.UUID{uuid.UUID(a), uuid.UUID(b)}
	slices.SortFunc(ids, func(x, y uuid.UUID) int { return slices.Compare(x[:], y[:]) })
	ids = slices.Compact(ids)
	locked, err := r.lock(ctx, ps, ids)
	if err != nil {
		return task.Task{}, task.Task{}, err
	}
	if len(locked) != len(ids) {
		return task.Task{}, task.Task{}, fmt.Errorf("%w: unknown task", domain.ErrValidation)
	}
	recs, err := r.find(ctx, inTaskProject(conn(ctx, r.DB), ps).Where("tasks.id IN ?", ids))
	if err != nil {
		return task.Task{}, task.Task{}, err
	}
	byID := make(map[task.ID]task.Task, len(recs))
	for _, rec := range recs {
		byID[rec.Task.ID] = rec.Task
	}
	ta, okA := byID[a]
	tb, okB := byID[b]
	if !okA || !okB {
		return task.Task{}, task.Task{}, fmt.Errorf("%w: unknown task", domain.ErrValidation)
	}
	return ta, tb, nil
}

// lock はスコープのプロジェクトのタスクの行 ids を ID 昇順に FOR UPDATE で押さえ、押さえた ID を返す。
func (r *TaskRepository) lock(ctx context.Context, ps access.ProjectScope, ids []uuid.UUID) ([]uuid.UUID, error) {
	var locked []uuid.UUID
	err := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}), ps).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tasks.id IN ?", ids).Order("tasks.id").Pluck("tasks.id", &locked).Error
	if err != nil {
		return nil, fmt.Errorf("lock tasks: %w", err)
	}
	return locked, nil
}

// ListChildrenForUpdate は親と子の行を 1 つの集合として ID 昇順に押さえる(後から親に付けた子は、親より ID が小さい
// ことがある)。1 文目がロックを待つ間に付いた子はその文の読み取りに入らないので、親を押さえた後の 2 文目で押さえる
// (子を付ける操作はどれも親の行を押さえるので、2 文目の後には増えない)。トランザクションの中で呼ぶ。
func (r *TaskRepository) ListChildrenForUpdate(ctx context.Context, ps access.ProjectScope, parent task.ID) ([]task.Task, error) {
	pid := uuid.UUID(parent)
	lock := func(cond string, args ...any) error {
		var locked []uuid.UUID // ロックを取るためだけに読む。
		err := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}), ps).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(cond, args...).Order("tasks.id").Pluck("tasks.id", &locked).Error
		if err != nil {
			return fmt.Errorf("lock subtasks: %w", err)
		}
		return nil
	}
	if err := lock("tasks.id = ? OR tasks.parent_id = ?", pid, pid); err != nil {
		return nil, err
	}
	if err := lock("tasks.parent_id = ?", pid); err != nil {
		return nil, err
	}
	recs, err := r.find(ctx, inTaskProject(conn(ctx, r.DB), ps).Where("tasks.parent_id = ?", pid))
	if err != nil {
		return nil, err
	}
	out := make([]task.Task, 0, len(recs))
	for _, rec := range recs {
		out = append(out, rec.Task)
	}
	slices.SortFunc(out, func(a, b task.Task) int { return slices.Compare(a.ID[:], b.ID[:]) })
	return out, nil
}

func (r *TaskRepository) HasChildren(ctx context.Context, ps access.ProjectScope, id task.ID) (bool, error) {
	var n int64
	err := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}), ps).Where("tasks.parent_id = ?", uuid.UUID(id)).Limit(1).Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("count subtasks: %w", err)
	}
	return n > 0, nil
}

func (r *TaskRepository) ListChildIDs(ctx context.Context, ps access.ProjectScope, parent task.ID, limit int) ([]task.ID, error) {
	q := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}), ps).Where("tasks.parent_id = ?", uuid.UUID(parent)).Order("tasks.id")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var ids []uuid.UUID
	if err := q.Pluck("tasks.id", &ids).Error; err != nil {
		return nil, fmt.Errorf("list subtask ids: %w", err)
	}
	out := make([]task.ID, 0, len(ids))
	for _, id := range ids {
		out = append(out, task.ID(id))
	}
	return out, nil
}

// Save は ps のプロジェクトのタスクだけを書き換える。番号・プロジェクト・作成者は変えない。ラベルと担当者は今の行と
// 比べ、t に無い行を消し、無い行を足す。
// 書き換える列を変えたら、mcp モードのロールの付与(grants.go の taskSaveColumns)も直す。
func (r *TaskRepository) Save(ctx context.Context, ps access.ProjectScope, t task.Task) error {
	if uuid.UUID(t.ProjectID) != ps.ProjectID() || uuid.UUID(t.WorkspaceID) != ps.Workspace().WorkspaceID() {
		return fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	row, err := toTaskRow(t)
	if err != nil {
		return err
	}
	c := conn(ctx, r.DB)
	res := inTaskProject(c.Model(&taskRow{}), ps).Where("tasks.id = ?", row.ID).Updates(map[string]any{
		"title":        row.Title,
		"body":         row.Body,
		"status_id":    row.StatusID,
		"start_date":   row.StartDate,
		"due_date":     row.DueDate,
		"milestone_id": row.MilestoneID,
		"parent_id":    row.ParentID,
		"properties":   row.Properties,
		"handed_back":  row.HandedBack,
		"updated_at":   time.Now(),
	})
	if res.Error != nil {
		return fmt.Errorf("save task: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	if err := r.saveLabels(c, t); err != nil {
		return err
	}
	return r.saveAssignees(c, t)
}

// Move は from のプロジェクトのタスクだけを書き換える。プロジェクト・番号・マイルストーンのほかは変えない。
func (r *TaskRepository) Move(ctx context.Context, from, to access.ProjectScope, t task.Task) error {
	if uuid.UUID(t.ProjectID) != to.ProjectID() || uuid.UUID(t.WorkspaceID) != to.Workspace().WorkspaceID() {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	res := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}), from).Where("tasks.id = ?", uuid.UUID(t.ID)).Updates(map[string]any{
		"project_id":   uuid.UUID(t.ProjectID),
		"number":       t.Number.Int(),
		"milestone_id": optionalUUID(uuid.UUID(t.MilestoneID), t.HasMilestone),
		"updated_at":   time.Now(),
	})
	if res.Error != nil {
		if errors.Is(res.Error, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: task number already used", domain.ErrConflict)
		}
		return fmt.Errorf("move task: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return nil
}

func (r *TaskRepository) AddAlias(ctx context.Context, ws workspace.ID, pid project.ID, n task.Number, id task.ID) error {
	row := taskAliasRow{ProjectID: uuid.UUID(pid), Number: n.Int(), TaskID: uuid.UUID(id), WorkspaceID: uuid.UUID(ws)}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: task alias already exists", domain.ErrConflict)
		}
		return fmt.Errorf("add task alias: %w", err)
	}
	return nil
}

func (r *TaskRepository) saveLabels(c *gorm.DB, t task.Task) error {
	var current []taskLabelRow
	if err := c.Where("task_id = ?", uuid.UUID(t.ID)).Find(&current).Error; err != nil {
		return fmt.Errorf("list task labels: %w", err)
	}
	want := map[uuid.UUID]bool{}
	var added []taskLabelRow
	for _, row := range toLabelRows(t) {
		want[row.LabelID] = true
		if !slices.ContainsFunc(current, func(x taskLabelRow) bool { return x.LabelID == row.LabelID }) {
			added = append(added, row)
		}
	}
	for _, row := range current {
		if want[row.LabelID] {
			continue
		}
		if err := c.Where("task_id = ? AND label_id = ?", row.TaskID, row.LabelID).Delete(&taskLabelRow{}).Error; err != nil {
			return fmt.Errorf("delete task label: %w", err)
		}
	}
	if len(added) == 0 {
		return nil
	}
	if err := c.Create(&added).Error; err != nil {
		return fmt.Errorf("add task labels: %w", err)
	}
	return nil
}

func (r *TaskRepository) saveAssignees(c *gorm.DB, t task.Task) error {
	var current []taskAssigneeRow
	if err := c.Where("task_id = ?", uuid.UUID(t.ID)).Find(&current).Error; err != nil {
		return fmt.Errorf("list task assignees: %w", err)
	}
	type key struct {
		kind string
		id   uuid.UUID
	}
	have := make(map[key]bool, len(current))
	for _, row := range current {
		have[key{row.Kind, row.AssigneeID}] = true
	}
	want := map[key]bool{}
	var added []taskAssigneeRow
	for _, row := range toAssigneeRows(t) {
		k := key{row.Kind, row.AssigneeID}
		want[k] = true
		if !have[k] {
			added = append(added, row)
		}
	}
	for _, row := range current {
		if want[key{row.Kind, row.AssigneeID}] {
			continue
		}
		err := c.Where("task_id = ? AND kind = ? AND assignee_id = ?", row.TaskID, row.Kind, row.AssigneeID).Delete(&taskAssigneeRow{}).Error
		if err != nil {
			return fmt.Errorf("delete task assignee: %w", err)
		}
	}
	if len(added) == 0 {
		return nil
	}
	if err := c.Create(&added).Error; err != nil {
		return fmt.Errorf("add task assignees: %w", err)
	}
	return nil
}

// Delete はタスクの行を消してから、ラベル・担当者・履歴・旧 ID・コメント・購読・通知・ルールの実行の記録の行と、このタスクが From・To のどちらかの関連を消す。
// 紐づいていたプルリクエストのうちコメントのあるものには、コメントの書き直しの依頼を積む。
// 相手のタスクの履歴に残る、このタスクを相手にした行は消さない(相手が見えなくなるので ListActivities が返さない)。
func (r *TaskRepository) Delete(ctx context.Context, ps access.ProjectScope, id task.ID) error {
	c := conn(ctx, r.DB)
	res := inTaskProject(c, ps).Where("tasks.id = ?", uuid.UUID(id)).Delete(&taskRow{})
	if res.Error != nil {
		return fmt.Errorf("delete task: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	// 紐づけを消すと PR のコメントに消したタスクのリンクが残るので、コメントのある PR に書き直しの依頼を積む。
	err := c.Exec(`INSERT INTO github_comment_requests (pull_request_id, workspace_id, attempts, next_attempt_at)
		SELECT p.id, p.workspace_id, 0, ? FROM task_pull_requests l JOIN pull_requests p ON p.id = l.pull_request_id
		WHERE l.task_id = ? AND p.comment_id <> 0
		ON CONFLICT (pull_request_id) DO UPDATE SET attempts = 0, next_attempt_at = EXCLUDED.next_attempt_at`,
		time.Now(), uuid.UUID(id)).Error
	if err != nil {
		return fmt.Errorf("request pull request comments: %w", err)
	}
	for _, m := range []any{&taskLabelRow{}, &taskAssigneeRow{}, &taskActivityRow{}, &taskAliasRow{}, &commentRow{}, &taskSubscriptionRow{}, &notificationRow{}, &ruleRunRow{}, &taskPullRequestRow{}, &taskPullRequestUnlinkRow{}} {
		if err := c.Where("task_id = ?", uuid.UUID(id)).Delete(m).Error; err != nil {
			return fmt.Errorf("delete task children: %w", err)
		}
	}
	if err := c.Where("from_task_id = ? OR to_task_id = ?", uuid.UUID(id), uuid.UUID(id)).Delete(&taskRelationRow{}).Error; err != nil {
		return fmt.Errorf("delete task relations: %w", err)
	}
	return nil
}

// visibleTasks はスコープのワークスペースの、行為者が見られるプロジェクト(visibleProjectIDs)のタスクの ID を返す
// 副問い合わせ。
func (r *TaskRepository) visibleTasks(ctx context.Context, scope access.WorkspaceScope) *gorm.DB {
	return conn(ctx, r.DB).Model(&taskRow{}).Select("tasks.id").
		Where("tasks.workspace_id = ? AND tasks.project_id IN (?)", scope.WorkspaceID(), visibleProjectIDs(conn(ctx, r.DB), scope))
}

// hasTask はスコープのプロジェクトにタスク id があるかを見る副問い合わせ(EXISTS に渡す)。
func (r *TaskRepository) hasTask(ctx context.Context, ps access.ProjectScope, id task.ID) *gorm.DB {
	return inTaskProject(conn(ctx, r.DB).Model(&taskRow{}).Select("1"), ps).Where("tasks.id = ?", uuid.UUID(id))
}

// LockForRelation は from(スコープのプロジェクトのタスク)と to(見られるタスク)の行を ID 昇順に FOR UPDATE で
// 押さえてから読む。トランザクションの中で呼ぶ。
func (r *TaskRepository) LockForRelation(ctx context.Context, ps access.ProjectScope, from, to task.ID) (task.Task, task.Task, error) {
	ws := ps.Workspace().WorkspaceID()
	ids := []uuid.UUID{uuid.UUID(from), uuid.UUID(to)}
	slices.SortFunc(ids, func(x, y uuid.UUID) int { return slices.Compare(x[:], y[:]) })
	var locked []uuid.UUID // ロックを取るためだけに読む。
	err := conn(ctx, r.DB).Model(&taskRow{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tasks.workspace_id = ? AND tasks.id IN ?", ws, slices.Compact(ids)).
		Where("(tasks.id = ? AND tasks.project_id = ?) OR (tasks.id = ? AND tasks.project_id IN (?))",
			uuid.UUID(from), ps.ProjectID(), uuid.UUID(to), visibleProjectIDs(conn(ctx, r.DB), ps.Workspace())).
		Order("tasks.id").Pluck("tasks.id", &locked).Error
	if err != nil {
		return task.Task{}, task.Task{}, fmt.Errorf("lock tasks for relation: %w", err)
	}
	tf, err := r.Find(ctx, ps, from)
	if err != nil {
		return task.Task{}, task.Task{}, err
	}
	if !slices.Contains(locked, uuid.UUID(to)) {
		return task.Task{}, task.Task{}, fmt.Errorf("%w: unknown task", domain.ErrValidation)
	}
	recs, err := r.find(ctx, conn(ctx, r.DB).Where("tasks.workspace_id = ? AND tasks.id = ?", ws, uuid.UUID(to)))
	if err != nil {
		return task.Task{}, task.Task{}, err
	}
	if len(recs) == 0 {
		return task.Task{}, task.Task{}, fmt.Errorf("%w: unknown task", domain.ErrValidation)
	}
	return tf.Task, recs[0].Task, nil
}

func (r *TaskRepository) CreateRelation(ctx context.Context, rel task.Relation) error {
	row := taskRelationRow{
		ID:          uuid.UUID(rel.ID),
		WorkspaceID: uuid.UUID(rel.WorkspaceID),
		FromTaskID:  uuid.UUID(rel.From),
		ToTaskID:    uuid.UUID(rel.To),
		Kind:        string(rel.Kind),
	}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: relation already exists", domain.ErrConflict)
		}
		return fmt.Errorf("create task relation: %w", err)
	}
	return nil
}

func (r *TaskRepository) DeleteRelation(ctx context.Context, ps access.ProjectScope, id task.ID, rid task.RelationID) error {
	tid := uuid.UUID(id)
	res := conn(ctx, r.DB).
		Where("workspace_id = ? AND id = ? AND (from_task_id = ? OR to_task_id = ?) AND EXISTS (?)",
			ps.Workspace().WorkspaceID(), uuid.UUID(rid), tid, tid, r.hasTask(ctx, ps, id)).
		Delete(&taskRelationRow{})
	if res.Error != nil {
		return fmt.Errorf("delete task relation: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: relation", domain.ErrNotFound)
	}
	return nil
}

// ListRelations はスコープのプロジェクトのタスク id の関連のうち、相手のタスクが visibleTasks に入るものだけを
// 作成順に返す(見えないタスクの存在を漏らさない)。
func (r *TaskRepository) ListRelations(ctx context.Context, ps access.ProjectScope, id task.ID) ([]task.Relation, error) {
	ws := ps.Workspace().WorkspaceID()
	tid := uuid.UUID(id)
	var rows []taskRelationRow
	err := conn(ctx, r.DB).Where("workspace_id = ? AND EXISTS (?)", ws, r.hasTask(ctx, ps, id)).
		Where("(from_task_id = ? AND to_task_id IN (?)) OR (to_task_id = ? AND from_task_id IN (?))",
			tid, r.visibleTasks(ctx, ps.Workspace()), tid, r.visibleTasks(ctx, ps.Workspace())).
		Order("created_at, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list task relations: %w", err)
	}
	out := make([]task.Relation, 0, len(rows))
	for _, row := range rows {
		rel, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, rel)
	}
	return out, nil
}

// ListBlockers は visibleTasks を使わないので、エージェントに見えないタスクもアーカイブ済みのプロジェクトのタスクも返す。
func (r *TaskRepository) ListBlockers(ctx context.Context, ps access.ProjectScope, id task.ID) ([]apptask.Blocker, error) {
	ws := ps.Workspace().WorkspaceID()
	var rows []taskRow
	err := conn(ctx, r.DB).Select("tasks.*").
		Joins("JOIN task_relations ON task_relations.from_task_id = tasks.id AND task_relations.workspace_id = tasks.workspace_id").
		Where("task_relations.kind = ? AND task_relations.to_task_id = ? AND tasks.workspace_id = ? AND EXISTS (?)",
			string(task.RelationBlocks), uuid.UUID(id), ws, r.hasTask(ctx, ps, id)).
		Order("tasks.project_id, tasks.number").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list task blockers: %w", err)
	}
	out := make([]apptask.Blocker, 0, len(rows))
	for _, row := range rows {
		n, err := task.NewNumber(row.Number)
		if err != nil {
			return nil, fmt.Errorf("blocker number: %w", err)
		}
		title, err := task.NewTitle(row.Title)
		if err != nil {
			return nil, fmt.Errorf("blocker title: %w", err)
		}
		out = append(out, apptask.Blocker{ProjectID: project.ID(row.ProjectID), Number: n, Title: title, StatusID: status.ID(row.StatusID)})
	}
	return out, nil
}

func (r *TaskRepository) ListByProject(ctx context.Context, ps access.ProjectScope, after task.Cursor, size task.PageSize) ([]apptask.SummaryRecord, bool, error) {
	q := inTaskProject(conn(ctx, r.DB), ps)
	if !after.IsZero() {
		q = q.Where("tasks.number > ?", after.Number().Int())
	}
	return r.findSummaries(ctx, q, size)
}

// ListAssignedTo は visibleProjectIDs で絞るので、見えないプロジェクトのタスクは担当でも返さない。
// アーカイブ済みプロジェクトのタスクも返さない。
func (r *TaskRepository) ListAssignedTo(ctx context.Context, scope access.WorkspaceScope, who principal.Principal, teams []team.ID, after task.Cursor, size task.PageSize) ([]apptask.SummaryRecord, bool, error) {
	ws := scope.WorkspaceID()
	kind := task.AssigneeUser
	if who.Kind.IsAgent() {
		kind = task.AssigneeAgent
	}
	cond, args := "(kind = ? AND assignee_id = ?)", []any{string(kind), who.ID}
	if len(teams) > 0 {
		ids := make([]uuid.UUID, 0, len(teams))
		for _, id := range teams {
			ids = append(ids, uuid.UUID(id))
		}
		cond += " OR (kind = ? AND assignee_id IN ?)"
		args = append(args, string(task.AssigneeTeam), ids)
	}
	assigned := conn(ctx, r.DB).Model(&taskAssigneeRow{}).Select("task_id").Where("workspace_id = ?", ws).Where("("+cond+")", args...)
	q := r.acrossProjects(ctx, scope, after).Where("tasks.id IN (?)", assigned)
	return r.findSummaries(ctx, q, size)
}

// ListVisible は visibleProjectIDs で絞るので、見えないプロジェクトのタスクは返さない。
func (r *TaskRepository) ListVisible(ctx context.Context, scope access.WorkspaceScope, after task.Cursor, size task.PageSize) ([]apptask.SummaryRecord, bool, error) {
	return r.findSummaries(ctx, r.acrossProjects(ctx, scope, after), size)
}

// acrossProjects はスコープの行為者が見られる、アーカイブしていないプロジェクトのタスクを、after より後ろに絞った問い
// 合わせを返す。同じプロジェクトのタスクが続くよう、プロジェクトの作成順(ProjectRepository.List と同じ)に並べる
// (その中の番号順は findSummaries が足す)。プロジェクトは消せないので、カーソルのプロジェクトの位置はいつも引ける
// (このワークスペースに無いプロジェクトを指すカーソルは、0 件になる)。
func (r *TaskRepository) acrossProjects(ctx context.Context, scope access.WorkspaceScope, after task.Cursor) *gorm.DB {
	ws := scope.WorkspaceID()
	q := conn(ctx, r.DB).Joins("JOIN projects ON projects.id = tasks.project_id").
		Where("projects.archived_at IS NULL AND tasks.workspace_id = ? AND tasks.project_id IN (?)", ws, visibleProjectIDs(conn(ctx, r.DB), scope)).
		Order("projects.created_at, projects.id")
	if !after.IsZero() {
		q = q.Where(`(projects.created_at, projects.id, tasks.number) >
			(SELECT c.created_at, c.id, ?::bigint FROM projects AS c WHERE c.id = ? AND c.workspace_id = ?)`,
			after.Number().Int(), uuid.UUID(after.Project()), ws)
	}
	return q
}

// FindByKey は、キーが今のタスクの番号か旧 ID のどちらかに当たるタスクを、今のプロジェクトを visibleProjectIDs で
// 絞って引く。見えないプロジェクトへ移したタスクの旧 ID も、無いキーと同じ ErrNotFound になる(新しいキーを漏らさない)。
func (r *TaskRepository) FindByKey(ctx context.Context, scope access.WorkspaceScope, key task.Key) (task.Task, error) {
	ws := scope.WorkspaceID()
	n := key.Number().Int()
	ofKey := conn(ctx, r.DB).Model(&projectRow{}).Select("id").Where("workspace_id = ? AND key = ?", ws, key.Project().String())
	aliased := conn(ctx, r.DB).Model(&taskAliasRow{}).Select("task_id").Where("workspace_id = ? AND number = ? AND project_id IN (?)", ws, n, ofKey)
	recs, err := r.find(ctx, conn(ctx, r.DB).
		Where("tasks.workspace_id = ? AND tasks.project_id IN (?)", ws, visibleProjectIDs(conn(ctx, r.DB), scope)).
		Where("((tasks.number = ? AND tasks.project_id IN (?)) OR tasks.id IN (?))", n, ofKey, aliased))
	if err != nil {
		return task.Task{}, err
	}
	if len(recs) == 0 {
		return task.Task{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return recs[0].Task, nil
}

// ImportedIssues はスコープのワークスペースの、リポジトリ repositoryID の Issue から取り込んだタスクを返す。スコープの
// 行為者が見られないプロジェクト(visibleProjectIDs に入らない)のタスクも、取り込み済みかどうかを知らせるために返すが、
// Visible を偽にして Task・Key はゼロ値にする(存在しか漏らさない)。これは読み取りのスコープの例外で、Issue の
// 取り込みの一覧(取り込み済みの印)だけが使う。
func (r *TaskRepository) ImportedIssues(ctx context.Context, scope access.WorkspaceScope, repositoryID int64) ([]apptask.ImportedIssue, error) {
	var rows []struct {
		ID          uuid.UUID
		IssueNumber int
		Number      int
		ProjectKey  string
		Visible     bool
	}
	err := conn(ctx, r.DB).Model(&taskRow{}).
		Select("tasks.id, tasks.issue_number, tasks.number, projects.key AS project_key, tasks.project_id IN (?) AS visible", visibleProjectIDs(conn(ctx, r.DB), scope)).
		Joins("JOIN projects ON projects.id = tasks.project_id").
		Where("tasks.workspace_id = ? AND tasks.issue_repository_id = ?", scope.WorkspaceID(), repositoryID).
		Order("tasks.issue_number").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list imported issues: %w", err)
	}
	out := make([]apptask.ImportedIssue, 0, len(rows))
	for _, row := range rows {
		imported := apptask.ImportedIssue{Number: row.IssueNumber}
		if row.Visible {
			pk, err := project.NewKey(row.ProjectKey)
			if err != nil {
				return nil, fmt.Errorf("corrupt project key of task %s: %v", row.ID, err)
			}
			n, err := task.NewNumber(row.Number)
			if err != nil {
				return nil, fmt.Errorf("corrupt task %s: %v", row.ID, err)
			}
			imported.Task, imported.Key, imported.Visible = task.ID(row.ID), task.NewKey(pk, n), true
		}
		out = append(out, imported)
	}
	return out, nil
}

func (r *TaskRepository) FindIDByNumber(ctx context.Context, ps access.ProjectScope, n task.Number) (task.ID, error) {
	var ids []uuid.UUID
	err := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}), ps).Where("tasks.number = ?", n.Int()).Pluck("tasks.id", &ids).Error
	if err != nil {
		return task.ID{}, fmt.Errorf("find task by number: %w", err)
	}
	if len(ids) == 0 {
		return task.ID{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return task.ID(ids[0]), nil
}

// RemoveTeamAssignee はチームを削除するトランザクションの中(TeamDeletionHook)からだけ呼ぶ。チームの削除は
// ワークスペースの行を FOR SHARE でしか押さえず、タスクの更新と並行して走るので、チームを担当者に持つタスクの行を
// ID 昇順に FOR UPDATE で押さえてから消す。担当者を読んだ後の保存が、消した行を書き戻さない。
func (r *TaskRepository) RemoveTeamAssignee(ctx context.Context, ws workspace.ID, id team.ID) error {
	ofTeam := func() *gorm.DB {
		return conn(ctx, r.DB).Model(&taskAssigneeRow{}).
			Where("workspace_id = ? AND kind = ? AND assignee_id = ?", uuid.UUID(ws), string(task.AssigneeTeam), uuid.UUID(id))
	}
	var locked []uuid.UUID // ロックを取るためだけに読む。値は使わない。
	err := conn(ctx, r.DB).Model(&taskRow{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("workspace_id = ? AND id IN (?)", uuid.UUID(ws), ofTeam().Select("task_id")).
		Order("id").Pluck("id", &locked).Error
	if err != nil {
		return fmt.Errorf("lock tasks of team: %w", err)
	}
	if err := ofTeam().Delete(&taskAssigneeRow{}).Error; err != nil {
		return fmt.Errorf("remove team from task assignees: %w", err)
	}
	return nil
}

// findSummaries は q(スコープで絞り済み)のタスクを番号順に size 件まで読み、さらに続きがあれば true を返す。本文の列は
// 読まない(一覧の応答を本文の大きさによらず小さく保ち、メモリに載せない)。ラベル・担当者は返すタスクの分だけ読む。
// q に Select を付けると Omit が効かないので、付けずに渡す。
func (r *TaskRepository) findSummaries(ctx context.Context, q *gorm.DB, size task.PageSize) ([]apptask.SummaryRecord, bool, error) {
	var rows []taskRow
	// 続きの有無を知るために 1 件多く読む。
	if err := q.Omit("Body").Order("tasks.number").Limit(size.Int() + 1).Find(&rows).Error; err != nil {
		return nil, false, fmt.Errorf("find tasks: %w", err)
	}
	more := len(rows) > size.Int()
	if more {
		rows = rows[:size.Int()]
	}
	recs, err := r.assemble(ctx, rows)
	if err != nil {
		return nil, false, err
	}
	out := make([]apptask.SummaryRecord, 0, len(recs))
	for _, rec := range recs {
		out = append(out, apptask.SummaryRecord{Task: task.Summary(rec.Task), CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt})
	}
	return out, more, nil
}

// find は q(スコープで絞り済み)のタスクを番号順に読み、ラベル・担当者・プロパティの定義を詰めて返す。
func (r *TaskRepository) find(ctx context.Context, q *gorm.DB) ([]apptask.TaskRecord, error) {
	var rows []taskRow
	if err := q.Order("tasks.number").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("find tasks: %w", err)
	}
	return r.assemble(ctx, rows)
}

// assemble は読んだ行にラベル・担当者・プロパティの定義を詰めてタスクにする。
func (r *TaskRepository) assemble(ctx context.Context, rows []taskRow) ([]apptask.TaskRecord, error) {
	out := make([]apptask.TaskRecord, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	c := conn(ctx, r.DB)
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	labels, err := r.labelsOf(c, ids)
	if err != nil {
		return nil, err
	}
	assignees, err := r.assigneesOf(c, ids)
	if err != nil {
		return nil, err
	}
	defs, err := r.definitionsOf(c, rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		ls := labels[row.ID]
		if ls == nil {
			ls = []label.ID{}
		}
		as := assignees[row.ID]
		if as == nil {
			as = []task.Assignee{}
		}
		t, err := row.toDomain(ls, as, defs)
		if err != nil {
			return nil, err
		}
		out = append(out, apptask.TaskRecord{Task: t, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt})
	}
	return out, nil
}

func (r *TaskRepository) labelsOf(c *gorm.DB, ids []uuid.UUID) (map[uuid.UUID][]label.ID, error) {
	var rows []taskLabelRow
	if err := c.Where("task_id IN ?", ids).Order("task_id, label_id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list task labels: %w", err)
	}
	out := make(map[uuid.UUID][]label.ID, len(ids))
	for _, row := range rows {
		out[row.TaskID] = append(out[row.TaskID], label.ID(row.LabelID))
	}
	return out, nil
}

func (r *TaskRepository) assigneesOf(c *gorm.DB, ids []uuid.UUID) (map[uuid.UUID][]task.Assignee, error) {
	var rows []taskAssigneeRow
	if err := c.Where("task_id IN ?", ids).Order("task_id, kind, assignee_id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list task assignees: %w", err)
	}
	out := make(map[uuid.UUID][]task.Assignee, len(ids))
	for _, row := range rows {
		kind, err := task.ParseAssigneeKind(row.Kind)
		if err != nil {
			return nil, fmt.Errorf("corrupt task assignee %s/%s: %v", row.TaskID, row.AssigneeID, err)
		}
		out[row.TaskID] = append(out[row.TaskID], task.Assignee{Kind: kind, ID: row.AssigneeID})
	}
	return out, nil
}

// definitionsOf は rows のプロパティの値の定義を読む。使っているかどうか(UsableIn)は問わない。
func (r *TaskRepository) definitionsOf(c *gorm.DB, rows []taskRow) (map[uuid.UUID]property.Definition, error) {
	var ids []uuid.UUID
	for _, row := range rows {
		raw, err := decodeProperties(row.Properties)
		if err != nil {
			return nil, fmt.Errorf("corrupt task %s: %v", row.ID, err)
		}
		for id := range raw {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	out := make(map[uuid.UUID]property.Definition, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var drows []propertyDefinitionRow
	if err := c.Where("workspace_id = ? AND id IN ?", rows[0].WorkspaceID, ids).Find(&drows).Error; err != nil {
		return nil, fmt.Errorf("find property definitions: %w", err)
	}
	defs, err := toDefinitions(drows)
	if err != nil {
		return nil, err
	}
	for _, d := range defs {
		out[uuid.UUID(d.ID)] = d
	}
	return out, nil
}
