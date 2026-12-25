package db

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ruleRow はルール 1 件。project_id が NULL ならワークスペースの層。トリガー・条件・アクションは JSONB に置く。
// 壊れているかは保存しない(読むたびにカタログと照らして求める)。
type ruleRow struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID  `gorm:"type:uuid;not null;index:idx_rules_layer,priority:1"`
	ProjectID   *uuid.UUID `gorm:"type:uuid;index:idx_rules_layer,priority:2"`
	Name        string     `gorm:"type:text;not null"`
	Enabled     bool       `gorm:"not null"`
	Position    int        `gorm:"not null"`
	Trigger     []byte     `gorm:"type:jsonb;not null"`
	Conditions  []byte     `gorm:"type:jsonb;not null"`
	Actions     []byte     `gorm:"type:jsonb;not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (ruleRow) TableName() string { return "rules" }

// ruleRunRow はルールの実行の記録 1 件。ID は UUIDv7 なので、ID の降順が新しい順。タスクの削除で消せるよう task_id に、
// 掃除のため at に索引を張る。
type ruleRunRow struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID  uuid.UUID `gorm:"type:uuid;not null"`
	RuleID       uuid.UUID `gorm:"type:uuid;not null;index:idx_rule_runs_rule"`
	OccurrenceID uuid.UUID `gorm:"type:uuid;not null"`
	TaskID       uuid.UUID `gorm:"type:uuid;not null;index:idx_rule_runs_task"`
	Outcome      string    `gorm:"type:text;not null"`
	Detail       string    `gorm:"type:text;not null"`
	At           time.Time `gorm:"not null;index:idx_rule_runs_at"`
}

func (ruleRunRow) TableName() string { return "rule_runs" }

// ruleSeedRow は、ワークスペースに既定のルール seed_key を入れたことの印。消された既定のルールを入れ直さないため、
// ルールを消しても残す。
type ruleSeedRow struct {
	WorkspaceID uuid.UUID `gorm:"type:uuid;primaryKey"`
	SeedKey     string    `gorm:"type:text;primaryKey;index:idx_rule_seeds_key"`
	CreatedAt   time.Time
}

func (ruleSeedRow) TableName() string { return "rule_seeds" }

// ruleProcessedRow は、出来事をルールの評価で処理したことの印(二重に届いた出来事を落とすため)。
type ruleProcessedRow struct {
	OccurrenceID uuid.UUID `gorm:"type:uuid;primaryKey"`
	ProcessedAt  time.Time `gorm:"not null;index:idx_rule_processed_at"`
}

func (ruleProcessedRow) TableName() string { return "rule_processed" }

// statusRefJSON は StatusRef の JSON。分類か個別のステータスのどちらか一方。
type statusRefJSON struct {
	Category string     `json:"category,omitempty"`
	StatusID *uuid.UUID `json:"statusId,omitempty"`
}

type triggerJSON struct {
	Kind   string         `json:"kind"`
	Fields []string       `json:"fields,omitempty"`
	From   *statusRefJSON `json:"from,omitempty"`
	To     *statusRefJSON `json:"to,omitempty"`
	Review string         `json:"review,omitempty"`
}

// conditionJSON は条件の JSON。is_subtask・all_pull_requests_merged の op は使わないので保存しない(読むときも見ない)。
type conditionJSON struct {
	Kind     string          `json:"kind"`
	Op       string          `json:"op,omitempty"`
	Status   *statusRefJSON  `json:"status,omitempty"`
	Label    uuid.UUID       `json:"label"`
	Property uuid.UUID       `json:"property"`
	Value    json.RawMessage `json:"value,omitempty"`
	Subtask  bool            `json:"subtask"`
}

type assigneeJSON struct {
	Kind string    `json:"kind"`
	ID   uuid.UUID `json:"id"`
}

type actionJSON struct {
	Kind     string          `json:"kind"`
	Target   string          `json:"target"`
	Status   *statusRefJSON  `json:"status,omitempty"`
	Property uuid.UUID       `json:"property"`
	Value    json.RawMessage `json:"value,omitempty"`
	Label    uuid.UUID       `json:"label"`
	Assignee *assigneeJSON   `json:"assignee,omitempty"`
	Body     string          `json:"body,omitempty"`
}

func toStatusRefJSON(r rule.StatusRef) *statusRefJSON {
	if c, ok := r.Category(); ok {
		return &statusRefJSON{Category: string(c)}
	}
	if id, ok := r.Status(); ok {
		u := uuid.UUID(id)
		return &statusRefJSON{StatusID: &u}
	}
	return nil
}

func (j *statusRefJSON) toDomain() (rule.StatusRef, error) {
	switch {
	case j == nil:
		return rule.StatusRef{}, nil
	case j.StatusID != nil:
		return rule.ByStatus(status.ID(*j.StatusID)), nil
	}
	c, err := status.ParseCategory(j.Category)
	if err != nil {
		return rule.StatusRef{}, err
	}
	return rule.ByCategory(c), nil
}

func toRuleRow(r rule.Rule) (ruleRow, error) {
	t := triggerJSON{Kind: string(r.Trigger.Kind), Review: string(r.Trigger.Review)}
	for _, f := range r.Trigger.Fields {
		t.Fields = append(t.Fields, string(f))
	}
	if r.Trigger.HasFrom {
		t.From = toStatusRefJSON(r.Trigger.From)
	}
	if r.Trigger.HasTo {
		t.To = toStatusRefJSON(r.Trigger.To)
	}
	conds := make([]conditionJSON, 0, len(r.Conditions))
	for _, c := range r.Conditions {
		j := conditionJSON{
			Kind: string(c.Kind), Op: string(c.Op), Status: toStatusRefJSON(c.Status), Label: uuid.UUID(c.Label),
			Property: uuid.UUID(c.Property), Value: c.Value, Subtask: c.Subtask,
		}
		if !c.Kind.UsesOperator() {
			j.Op = ""
		}
		conds = append(conds, j)
	}
	acts := make([]actionJSON, 0, len(r.Actions))
	for _, a := range r.Actions {
		j := actionJSON{
			Kind: string(a.Kind), Target: string(a.Target), Status: toStatusRefJSON(a.Status), Property: uuid.UUID(a.Property),
			Value: a.Value, Label: uuid.UUID(a.Label), Body: a.Body.String(),
		}
		if a.Assignee != (task.Assignee{}) {
			j.Assignee = &assigneeJSON{Kind: string(a.Assignee.Kind), ID: a.Assignee.ID}
		}
		acts = append(acts, j)
	}
	tb, err := json.Marshal(t)
	if err != nil {
		return ruleRow{}, fmt.Errorf("marshal rule trigger: %w", err)
	}
	cb, err := json.Marshal(conds)
	if err != nil {
		return ruleRow{}, fmt.Errorf("marshal rule conditions: %w", err)
	}
	ab, err := json.Marshal(acts)
	if err != nil {
		return ruleRow{}, fmt.Errorf("marshal rule actions: %w", err)
	}
	row := ruleRow{
		ID: uuid.UUID(r.ID), WorkspaceID: uuid.UUID(r.WorkspaceID), Name: r.Name.String(), Enabled: r.Enabled,
		Position: r.Position, Trigger: tb, Conditions: cb, Actions: ab,
	}
	if pid, ok := r.Scope.Project(); ok {
		u := uuid.UUID(pid)
		row.ProjectID = &u
	}
	return row, nil
}

// compactValue は JSONB から読んだ値の JSON を詰めて返す(JSONB は配列の区切りに空白を入れて返すため、保存した
// 正規の JSON と同じ並びに戻す)。値が無ければ nil。
func compactValue(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, err
	}
	return json.RawMessage(buf.Bytes()), nil
}

// toDomain は行をルールに戻す。カタログは見ず、区分と値の形だけを確かめる(参照先が消えていても読める)。
func (row ruleRow) toDomain() (rule.Rule, error) {
	corrupt := func(err error) (rule.Rule, error) {
		return rule.Rule{}, fmt.Errorf("corrupt rule %s: %v", row.ID, err)
	}
	name, err := rule.NewName(row.Name)
	if err != nil {
		return corrupt(err)
	}
	trig, err := decodeTrigger(row.Trigger)
	if err != nil {
		return corrupt(err)
	}
	conds, err := decodeConditions(row.Conditions)
	if err != nil {
		return corrupt(err)
	}
	acts, err := decodeActions(row.Actions)
	if err != nil {
		return corrupt(err)
	}
	r := rule.Rule{
		ID: rule.ID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), Scope: rule.WorkspaceScope(), Name: name,
		Enabled: row.Enabled, Position: row.Position, Trigger: trig, Conditions: conds, Actions: acts,
	}
	if row.ProjectID != nil {
		r.Scope = rule.ProjectScope(project.ID(*row.ProjectID))
	}
	return r, nil
}

func decodeTrigger(raw []byte) (rule.Trigger, error) {
	var j triggerJSON
	if err := json.Unmarshal(raw, &j); err != nil {
		return rule.Trigger{}, err
	}
	kind, err := rule.ParseTriggerKind(j.Kind)
	if err != nil {
		return rule.Trigger{}, err
	}
	review, err := rule.ParseReviewFilter(j.Review)
	if err != nil {
		return rule.Trigger{}, err
	}
	t := rule.Trigger{Kind: kind, Review: review}
	for _, f := range j.Fields {
		field, err := activity.ParseField(f)
		if err != nil {
			return rule.Trigger{}, err
		}
		t.Fields = append(t.Fields, field)
	}
	if j.From != nil {
		if t.From, err = j.From.toDomain(); err != nil {
			return rule.Trigger{}, err
		}
		t.HasFrom = true
	}
	if j.To != nil {
		if t.To, err = j.To.toDomain(); err != nil {
			return rule.Trigger{}, err
		}
		t.HasTo = true
	}
	return t, nil
}

func decodeConditions(raw []byte) ([]rule.Condition, error) {
	var js []conditionJSON
	if err := json.Unmarshal(raw, &js); err != nil {
		return nil, err
	}
	out := make([]rule.Condition, 0, len(js))
	for _, j := range js {
		kind, err := rule.ParseConditionKind(j.Kind)
		if err != nil {
			return nil, err
		}
		c := rule.Condition{Kind: kind, Label: label.ID(j.Label), Property: property.ID(j.Property), Subtask: j.Subtask}
		if kind.UsesOperator() {
			if c.Op, err = rule.ParseOperator(j.Op); err != nil {
				return nil, err
			}
		}
		if c.Status, err = j.Status.toDomain(); err != nil {
			return nil, err
		}
		if c.Value, err = compactValue(j.Value); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func decodeActions(raw []byte) ([]rule.Action, error) {
	var js []actionJSON
	if err := json.Unmarshal(raw, &js); err != nil {
		return nil, err
	}
	out := make([]rule.Action, 0, len(js))
	for _, j := range js {
		kind, err := rule.ParseActionKind(j.Kind)
		if err != nil {
			return nil, err
		}
		target, err := rule.ParseTarget(j.Target)
		if err != nil {
			return nil, err
		}
		a := rule.Action{Kind: kind, Target: target, Property: property.ID(j.Property), Label: label.ID(j.Label)}
		if a.Status, err = j.Status.toDomain(); err != nil {
			return nil, err
		}
		if a.Value, err = compactValue(j.Value); err != nil {
			return nil, err
		}
		if j.Assignee != nil {
			k, err := task.ParseAssigneeKind(j.Assignee.Kind)
			if err != nil {
				return nil, err
			}
			a.Assignee = task.Assignee{Kind: k, ID: j.Assignee.ID}
		}
		if j.Body != "" {
			if a.Body, err = comment.NewBody(j.Body); err != nil {
				return nil, err
			}
		}
		out = append(out, a)
	}
	return out, nil
}

func toRules(rows []ruleRow) ([]rule.Rule, error) {
	out := make([]rule.Rule, 0, len(rows))
	for _, row := range rows {
		r, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// RuleRepository はルール・実行の記録・処理済みの印・既定のルールの投入の印の永続化。
type RuleRepository struct{ DB *gorm.DB }

func NewRuleRepository(db *gorm.DB) *RuleRepository {
	return &RuleRepository{DB: db}
}

var _ apprule.Repository = (*RuleRepository)(nil)

// workspaceLayer はワークスペース ws の層のルールに絞る。
func workspaceLayer(q *gorm.DB, ws uuid.UUID) *gorm.DB {
	return q.Where("rules.workspace_id = ? AND rules.project_id IS NULL", ws)
}

// projectLayer はプロジェクト p(ワークスペース ws)の層のルールに絞る。
func projectLayer(q *gorm.DB, ws, p uuid.UUID) *gorm.DB {
	return q.Where("rules.workspace_id = ? AND rules.project_id = ?", ws, p)
}

// listRules は q(層で絞り済み)のルールを並び順(同じなら ID 順)に返す。
func listRules(q *gorm.DB) ([]rule.Rule, error) {
	var rows []ruleRow
	if err := q.Order("position, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}
	return toRules(rows)
}

// lockRules は q(層で絞り済み)の行を ID 昇順に FOR UPDATE で押さえてから、並び順(同じなら ID 順)に返す。
func lockRules(q *gorm.DB) ([]rule.Rule, error) {
	var rows []ruleRow
	if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("lock rules: %w", err)
	}
	slices.SortStableFunc(rows, func(a, b ruleRow) int { return a.Position - b.Position })
	return toRules(rows)
}

func (r *RuleRepository) ListWorkspace(ctx context.Context, scope access.WorkspaceScope) ([]rule.Rule, error) {
	return listRules(workspaceLayer(conn(ctx, r.DB), scope.WorkspaceID()))
}

func (r *RuleRepository) ListProject(ctx context.Context, ps access.ProjectScope) ([]rule.Rule, error) {
	return listRules(projectLayer(conn(ctx, r.DB), ps.Workspace().WorkspaceID(), ps.ProjectID()))
}

func (r *RuleRepository) ListWorkspaceForUpdate(ctx context.Context, scope access.WorkspaceScope) ([]rule.Rule, error) {
	return lockRules(workspaceLayer(conn(ctx, r.DB), scope.WorkspaceID()))
}

func (r *RuleRepository) ListProjectForUpdate(ctx context.Context, ps access.ProjectScope) ([]rule.Rule, error) {
	return lockRules(projectLayer(conn(ctx, r.DB), ps.Workspace().WorkspaceID(), ps.ProjectID()))
}

// visibleRules はスコープのワークスペースのルールのうち、ワークスペースの層のものと、行為者が見られるプロジェクトの
// 層のものに絞る。
func (r *RuleRepository) visibleRules(ctx context.Context, scope access.WorkspaceScope) *gorm.DB {
	return conn(ctx, r.DB).Where("rules.workspace_id = ? AND (rules.project_id IS NULL OR rules.project_id IN (?))",
		scope.WorkspaceID(), visibleProjectIDs(conn(ctx, r.DB), scope))
}

func (r *RuleRepository) Find(ctx context.Context, scope access.WorkspaceScope, id rule.ID) (rule.Rule, error) {
	return findRule(r.visibleRules(ctx, scope), id)
}

func (r *RuleRepository) FindForUpdate(ctx context.Context, scope access.WorkspaceScope, id rule.ID) (rule.Rule, error) {
	return findRule(r.visibleRules(ctx, scope).Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "rules"}}), id)
}

func findRule(q *gorm.DB, id rule.ID) (rule.Rule, error) {
	var row ruleRow
	if err := q.Where("rules.id = ?", uuid.UUID(id)).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return rule.Rule{}, fmt.Errorf("%w: rule", domain.ErrNotFound)
		}
		return rule.Rule{}, fmt.Errorf("find rule: %w", err)
	}
	return row.toDomain()
}

// Create は並び順を層の末尾にして挿入する。Service からの作成は層ごとに直列だが、既定のルールの
// 投入(InsertSeed)と同時に走ると並び順が重なることがある。一覧は (並び順, ID) で並べるので順は定まり、並べ替えで
// 振り直せる。
func (r *RuleRepository) Create(ctx context.Context, x rule.Rule) (rule.Rule, error) {
	c := conn(ctx, r.DB)
	group := workspaceLayer(c.Model(&ruleRow{}), uuid.UUID(x.WorkspaceID))
	if pid, ok := x.Scope.Project(); ok {
		group = projectLayer(c.Model(&ruleRow{}), uuid.UUID(x.WorkspaceID), uuid.UUID(pid))
	}
	var next int
	if err := group.Select("COALESCE(MAX(position) + 1, 0)").Scan(&next).Error; err != nil {
		return rule.Rule{}, fmt.Errorf("next rule position: %w", err)
	}
	x.Position = next
	row, err := toRuleRow(x)
	if err != nil {
		return rule.Rule{}, err
	}
	if err := c.Create(&row).Error; err != nil {
		return rule.Rule{}, fmt.Errorf("create rule: %w", err)
	}
	return x, nil
}

// Save は名前・有効・並び順・トリガー・条件・アクションを上書きする。層(ワークスペースとプロジェクト)は変えない。
func (r *RuleRepository) Save(ctx context.Context, scope access.WorkspaceScope, x rule.Rule) error {
	row, err := toRuleRow(x)
	if err != nil {
		return err
	}
	res := conn(ctx, r.DB).Model(&ruleRow{}).Where("id = ? AND workspace_id = ?", row.ID, scope.WorkspaceID()).
		Updates(map[string]any{
			"name": row.Name, "enabled": row.Enabled, "position": row.Position, "trigger": row.Trigger,
			"conditions": row.Conditions, "actions": row.Actions, "updated_at": time.Now(),
		})
	if res.Error != nil {
		return fmt.Errorf("save rule: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: rule", domain.ErrNotFound)
	}
	return nil
}

// Delete はルールの行を消してから、その実行の記録を消す。既定のルールの投入の印は残す(入れ直さないため)。
func (r *RuleRepository) Delete(ctx context.Context, scope access.WorkspaceScope, id rule.ID) error {
	c := conn(ctx, r.DB)
	res := c.Where("id = ? AND workspace_id = ?", uuid.UUID(id), scope.WorkspaceID()).Delete(&ruleRow{})
	if res.Error != nil {
		return fmt.Errorf("delete rule: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: rule", domain.ErrNotFound)
	}
	if err := c.Where("rule_id = ?", uuid.UUID(id)).Delete(&ruleRunRow{}).Error; err != nil {
		return fmt.Errorf("delete rule runs: %w", err)
	}
	return nil
}

// runViewRow は実行の記録に、タスクの今の番号とプロジェクトのキーを付けたもの。
type runViewRow struct {
	Run        ruleRunRow `gorm:"embedded"`
	TaskNumber int
	ProjectKey string
}

func (row ruleRunRow) toDomain() (rule.Run, error) {
	outcome, err := rule.ParseRunOutcome(row.Outcome)
	if err != nil {
		return rule.Run{}, fmt.Errorf("corrupt rule run %s: %v", row.ID, err)
	}
	return rule.Run{
		ID: rule.RunID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), RuleID: rule.ID(row.RuleID),
		OccurrenceID: occurrence.ID(row.OccurrenceID), TaskID: task.ID(row.TaskID), Outcome: outcome, Detail: row.Detail, At: row.At,
	}, nil
}

// Runs はタスクを visibleProjectIDs で絞り、タスクとプロジェクトを JOIN して今のキーを付ける。
func (r *RuleRepository) Runs(ctx context.Context, scope access.WorkspaceScope, id rule.ID, before rule.RunID, hasBefore bool, limit int) ([]apprule.RunView, error) {
	c := conn(ctx, r.DB)
	q := c.Model(&ruleRunRow{}).
		Select("rule_runs.*, tasks.number AS task_number, projects.key AS project_key").
		Joins("JOIN tasks ON tasks.id = rule_runs.task_id").
		Joins("JOIN projects ON projects.id = tasks.project_id").
		Where("rule_runs.workspace_id = ? AND rule_runs.rule_id = ? AND tasks.workspace_id = ? AND tasks.project_id IN (?)",
			scope.WorkspaceID(), uuid.UUID(id), scope.WorkspaceID(), visibleProjectIDs(conn(ctx, r.DB), scope))
	if hasBefore {
		q = q.Where("rule_runs.id < ?", uuid.UUID(before))
	}
	var rows []runViewRow
	if err := q.Order("rule_runs.id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list rule runs: %w", err)
	}
	out := make([]apprule.RunView, 0, len(rows))
	for _, row := range rows {
		run, err := row.Run.toDomain()
		if err != nil {
			return nil, err
		}
		pk, err := project.NewKey(row.ProjectKey)
		if err != nil {
			return nil, fmt.Errorf("corrupt rule run %s: %v", row.Run.ID, err)
		}
		num, err := task.NewNumber(row.TaskNumber)
		if err != nil {
			return nil, fmt.Errorf("corrupt rule run %s: %v", row.Run.ID, err)
		}
		out = append(out, apprule.RunView{Run: run, TaskKey: task.NewKey(pk, num)})
	}
	return out, nil
}

func (r *RuleRepository) EnabledWorkspaceRules(ctx context.Context, ws workspace.ID) ([]rule.Rule, error) {
	return listRules(workspaceLayer(conn(ctx, r.DB), uuid.UUID(ws)).Where("enabled"))
}

func (r *RuleRepository) EnabledProjectRules(ctx context.Context, ws workspace.ID, p project.ID) ([]rule.Rule, error) {
	return listRules(projectLayer(conn(ctx, r.DB), uuid.UUID(ws), uuid.UUID(p)).Where("enabled"))
}

func (r *RuleRepository) AppendRun(ctx context.Context, x rule.Run) error {
	row := ruleRunRow{
		ID: uuid.UUID(x.ID), WorkspaceID: uuid.UUID(x.WorkspaceID), RuleID: uuid.UUID(x.RuleID),
		OccurrenceID: uuid.UUID(x.OccurrenceID), TaskID: uuid.UUID(x.TaskID), Outcome: string(x.Outcome), Detail: x.Detail, At: x.At,
	}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("append rule run: %w", err)
	}
	return nil
}

// MarkProcessed は印を ON CONFLICT DO NOTHING で足し、足せたかで初めてかを返す。
func (r *RuleRepository) MarkProcessed(ctx context.Context, id occurrence.ID, at time.Time) (bool, error) {
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&ruleProcessedRow{OccurrenceID: uuid.UUID(id), ProcessedAt: at})
	if res.Error != nil {
		return false, fmt.Errorf("mark occurrence processed: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

func (r *RuleRepository) PurgeRuns(ctx context.Context, before time.Time) (int64, error) {
	res := conn(ctx, r.DB).Where("at < ?", before).Delete(&ruleRunRow{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge rule runs: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *RuleRepository) PurgeProcessed(ctx context.Context, before time.Time) (int64, error) {
	res := conn(ctx, r.DB).Where("processed_at < ?", before).Delete(&ruleProcessedRow{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge processed occurrences: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// InsertSeed は印を ON CONFLICT DO NOTHING で足し、足せたときだけルールを層の末尾に足す。並行する投入では、印の
// 一意制約で後の方が待ち、先の方がコミットすれば何もしない。
func (r *RuleRepository) InsertSeed(ctx context.Context, ws workspace.ID, s rule.Seed) (bool, error) {
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&ruleSeedRow{WorkspaceID: uuid.UUID(ws), SeedKey: s.Key})
	if res.Error != nil {
		return false, fmt.Errorf("insert rule seed: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	if _, err := r.Create(ctx, s.Rule); err != nil {
		return false, err
	}
	return true, nil
}

func (r *RuleRepository) WorkspacesMissingSeed(ctx context.Context, key string) ([]workspace.ID, error) {
	var ids []uuid.UUID
	err := conn(ctx, r.DB).Model(&workspaceRow{}).
		Where("NOT EXISTS (SELECT 1 FROM rule_seeds WHERE rule_seeds.workspace_id = workspaces.id AND rule_seeds.seed_key = ?)", key).
		Order("id").Pluck("id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list workspaces missing seed: %w", err)
	}
	out := make([]workspace.ID, 0, len(ids))
	for _, id := range ids {
		out = append(out, workspace.ID(id))
	}
	return out, nil
}
