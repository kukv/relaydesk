package db

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// taskActivityRow はタスクの履歴 1 行。相手のタスクは related_task_id の ID だけを持ち、キーやタイトルを写さない。
// 行為者の人・エージェント、依頼した人、自動化ルールは、その種類の行為者のときだけ値を持つ(他は NULL)。
type taskActivityRow struct {
	ID                 uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WorkspaceID        uuid.UUID  `gorm:"type:uuid;not null"`
	TaskID             uuid.UUID  `gorm:"type:uuid;not null;index:idx_task_activities_task_at,priority:1"`
	Kind               string     `gorm:"type:text;not null"`
	ActorKind          string     `gorm:"type:text;not null"`
	ActorPrincipalKind *string    `gorm:"type:text"`
	ActorPrincipalID   *uuid.UUID `gorm:"type:uuid"`
	OnBehalfKind       *string    `gorm:"type:text"`
	OnBehalfID         *uuid.UUID `gorm:"type:uuid"`
	RuleID             *uuid.UUID `gorm:"type:uuid"`
	Changes            []byte     `gorm:"type:jsonb;not null"`
	RelatedTaskID      *uuid.UUID `gorm:"type:uuid"`
	// プルリクエストの紐づけ・外しの行だけが持つ、プルリクエストの参照(owner/repo の名前・番号・URL)。
	PullRequestRepository *string `gorm:"type:text"`
	PullRequestNumber     *int
	PullRequestURL        *string   `gorm:"column:pull_request_url;type:text"`
	At                    time.Time `gorm:"not null;index:idx_task_activities_task_at,priority:2"`
}

func (taskActivityRow) TableName() string { return "task_activities" }

// changeJSON は changes 列(JSONB の配列)の要素。
type changeJSON struct {
	Field string          `json:"field"`
	From  json.RawMessage `json:"from"`
	To    json.RawMessage `json:"to"`
}

// principalColumns は行為者の人・エージェントを列の値にする。無ければ NULL。
func principalColumns(p principal.Principal) (*string, *uuid.UUID) {
	if !p.Kind.IsUser() && !p.Kind.IsAgent() {
		return nil, nil
	}
	kind, id := string(p.Kind), p.ID
	return &kind, &id
}

func principalFromColumns(kind *string, id *uuid.UUID) (principal.Principal, error) {
	if kind == nil || id == nil {
		return principal.Principal{}, nil
	}
	k, err := principal.ParseKind(*kind)
	if err != nil {
		return principal.Principal{}, err
	}
	return principal.Principal{Kind: k, ID: *id}, nil
}

func toActivityRow(ws workspace.ID, e activity.Entry) (taskActivityRow, error) {
	changes := make([]changeJSON, 0, len(e.Changes))
	for _, c := range e.Changes {
		changes = append(changes, changeJSON{Field: string(c.Field), From: c.From, To: c.To})
	}
	b, err := json.Marshal(changes)
	if err != nil {
		return taskActivityRow{}, fmt.Errorf("marshal activity changes: %w", err)
	}
	row := taskActivityRow{
		ID:            uuid.UUID(e.ID),
		WorkspaceID:   uuid.UUID(ws),
		TaskID:        e.TaskID,
		Kind:          string(e.Kind),
		ActorKind:     string(e.Actor.Kind),
		Changes:       b,
		RelatedTaskID: optionalUUID(e.RelatedTaskID, e.RelatedTaskID != uuid.Nil),
		RuleID:        optionalUUID(e.Actor.RuleID, e.Actor.RuleID != uuid.Nil),
		At:            e.At,
	}
	if e.PullRequest != (activity.PullRequestRef{}) {
		ref := e.PullRequest
		row.PullRequestRepository, row.PullRequestNumber, row.PullRequestURL = &ref.Repository, &ref.Number, &ref.URL
	}
	row.ActorPrincipalKind, row.ActorPrincipalID = principalColumns(e.Actor.Principal)
	row.OnBehalfKind, row.OnBehalfID = principalColumns(e.Actor.OnBehalfOf)
	return row, nil
}

func (row taskActivityRow) toDomain() (activity.Entry, error) {
	corrupt := func(err error) (activity.Entry, error) {
		return activity.Entry{}, fmt.Errorf("corrupt task activity %s: %v", row.ID, err)
	}
	kind, err := activity.ParseEntryKind(row.Kind)
	if err != nil {
		return corrupt(err)
	}
	actorKind, err := activity.ParseActorKind(row.ActorKind)
	if err != nil {
		return corrupt(err)
	}
	who, err := principalFromColumns(row.ActorPrincipalKind, row.ActorPrincipalID)
	if err != nil {
		return corrupt(err)
	}
	onBehalf, err := principalFromColumns(row.OnBehalfKind, row.OnBehalfID)
	if err != nil {
		return corrupt(err)
	}
	var raw []changeJSON
	if err := json.Unmarshal(row.Changes, &raw); err != nil {
		return corrupt(err)
	}
	changes := make([]activity.Change, 0, len(raw))
	for _, c := range raw {
		f, err := activity.ParseField(c.Field)
		if err != nil {
			return corrupt(err)
		}
		changes = append(changes, activity.Change{Field: f, From: c.From, To: c.To})
	}
	e := activity.Entry{
		ID:      activity.ID(row.ID),
		TaskID:  row.TaskID,
		Kind:    kind,
		Actor:   activity.Actor{Kind: actorKind, Principal: who, OnBehalfOf: onBehalf},
		Changes: changes,
		At:      row.At,
	}
	if row.RuleID != nil {
		e.Actor.RuleID = *row.RuleID
	}
	if row.RelatedTaskID != nil {
		e.RelatedTaskID = *row.RelatedTaskID
	}
	if row.PullRequestRepository != nil && row.PullRequestNumber != nil && row.PullRequestURL != nil {
		e.PullRequest = activity.PullRequestRef{Repository: *row.PullRequestRepository, Number: *row.PullRequestNumber, URL: *row.PullRequestURL}
	}
	return e, nil
}

func (r *TaskRepository) AppendActivity(ctx context.Context, ws workspace.ID, e activity.Entry) error {
	row, err := toActivityRow(ws, e)
	if err != nil {
		return err
	}
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("append task activity: %w", err)
	}
	return nil
}

// activityListColumns は一覧で読む列。changes は本文(body)の変更の from / to を DB の中で null にしてから受け取る
// (本文の全文は大きく、一覧では返さないので、アプリに読み込まない)。
const activityListColumns = `id, workspace_id, task_id, kind, actor_kind, actor_principal_kind, actor_principal_id,
	on_behalf_kind, on_behalf_id, rule_id, related_task_id, pull_request_repository, pull_request_number, pull_request_url, at,
	(SELECT COALESCE(jsonb_agg(CASE WHEN e.change->>'field' = 'body' THEN e.change || '{"from": null, "to": null}'::jsonb ELSE e.change END ORDER BY e.ord), '[]'::jsonb)
		FROM jsonb_array_elements(task_activities.changes) WITH ORDINALITY AS e(change, ord)) AS changes`

// ListActivities はスコープのプロジェクトのタスクの履歴だけを返す。相手のタスクがあるときは、visibleProjectIDs に
// 入るプロジェクトのタスクの行だけを返す(見えないタスクの存在を漏らさない)。親の変更の値も同じく、見えないタスクの ID を
// null に置き換える(maskHiddenParents)。
func (r *TaskRepository) ListActivities(ctx context.Context, ps access.ProjectScope, id task.ID, before activity.Cursor, size task.PageSize) ([]activity.Entry, bool, error) {
	ws := ps.Workspace().WorkspaceID()
	inProject := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}).Select("tasks.id"), ps)
	q := conn(ctx, r.DB).Select(activityListColumns).
		Where("workspace_id = ? AND task_id = ? AND task_id IN (?)", ws, uuid.UUID(id), inProject).
		Where("(related_task_id IS NULL OR related_task_id IN (?))", r.visibleTasks(ctx, ps.Workspace()))
	if !before.IsZero() {
		q = q.Where("(at, id) < (?, ?)", before.At(), uuid.UUID(before.ID()))
	}
	var rows []taskActivityRow
	// 1 件多く読んで、古い行が残っているかを確かめる。
	if err := q.Order("at DESC, id DESC").Limit(size.Int() + 1).Find(&rows).Error; err != nil {
		return nil, false, fmt.Errorf("list task activities: %w", err)
	}
	more := len(rows) > size.Int()
	if more {
		rows = rows[:size.Int()]
	}
	slices.Reverse(rows)
	out := make([]activity.Entry, 0, len(rows))
	for _, row := range rows {
		e, err := row.toDomain()
		if err != nil {
			return nil, false, err
		}
		out = append(out, e)
	}
	out, err := r.maskHiddenParents(ctx, ps.Workspace(), out)
	if err != nil {
		return nil, false, err
	}
	return out, more, nil
}

// maskHiddenParents は履歴の親(parent)の変更の From / To のうち、行為者が見られない(visibleTasks に入らない)タスクの
// ID を null に置き換える。親から外してから見えるプロジェクトへ移したタスクの履歴に、見えない元の親の ID を出さないため。
func (r *TaskRepository) maskHiddenParents(ctx context.Context, scope access.WorkspaceScope, entries []activity.Entry) ([]activity.Entry, error) {
	ids := []uuid.UUID{}
	for _, e := range entries {
		for _, c := range e.Changes {
			if c.Field != activity.FieldParent {
				continue
			}
			for _, raw := range []json.RawMessage{c.From, c.To} {
				if id, ok := parentID(raw); ok {
					ids = append(ids, id)
				}
			}
		}
	}
	if len(ids) == 0 {
		return entries, nil
	}
	var visible []uuid.UUID
	err := conn(ctx, r.DB).Model(&taskRow{}).Where("id IN (?) AND id IN (?)", ids, r.visibleTasks(ctx, scope)).Pluck("id", &visible).Error
	if err != nil {
		return nil, fmt.Errorf("find visible parents: %w", err)
	}
	mask := func(raw json.RawMessage) json.RawMessage {
		if id, ok := parentID(raw); ok && !slices.Contains(visible, id) {
			return json.RawMessage("null")
		}
		return raw
	}
	for i, e := range entries {
		for j, c := range e.Changes {
			if c.Field == activity.FieldParent {
				entries[i].Changes[j].From, entries[i].Changes[j].To = mask(c.From), mask(c.To)
			}
		}
	}
	return entries, nil
}

// parentID は親の変更の値(ID の文字列か null)をタスクの ID として読む。null なら false。
func parentID(raw json.RawMessage) (uuid.UUID, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return uuid.UUID{}, false
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.UUID{}, false
	}
	return id, true
}
