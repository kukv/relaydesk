// Package occurrence は自動化ルールが受け取る出来事(タスクの作成・変更、コメントの追加)のドメインモデル。
// 出来事は変更後のタスクの写しと変更の中身を持ち、ルールの条件はこの写しで判定する。
package occurrence

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// MaxDepth は出来事の段数の上限。ルールが起こした変更の出来事は、処理中の出来事の段数 +1 になり、
// この段数に達した出来事ではルールを評価しない。
const MaxDepth = 5

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Kind は出来事の種類。
type Kind string

const (
	KindTaskCreated  Kind = "task_created"
	KindTaskUpdated  Kind = "task_updated"
	KindCommentAdded Kind = "comment_added"
)

func ParseKind(raw string) (Kind, error) {
	switch k := Kind(raw); k {
	case KindTaskCreated, KindTaskUpdated, KindCommentAdded:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid occurrence kind %q", domain.ErrValidation, raw)
}

func (k Kind) IsTaskCreated() bool  { return k == KindTaskCreated }
func (k Kind) IsTaskUpdated() bool  { return k == KindTaskUpdated }
func (k Kind) IsCommentAdded() bool { return k == KindCommentAdded }

// Snapshot は出来事の時点のタスクの写し。ラベルは ID 昇順。
type Snapshot struct {
	Status     status.ID
	Labels     []label.ID
	Properties map[property.ID]property.Value
	HasParent  bool
}

// SnapshotOf は t の写しを返す。t とスライス・map を共有しない。
func SnapshotOf(t task.Task) Snapshot {
	labels := slices.Clone(t.Labels)
	if labels == nil {
		labels = []label.ID{}
	}
	slices.SortFunc(labels, func(a, b label.ID) int { return bytes.Compare(a[:], b[:]) })
	props := maps.Clone(t.Properties)
	if props == nil {
		props = map[property.ID]property.Value{}
	}
	return Snapshot{Status: t.StatusID, Labels: labels, Properties: props, HasParent: t.HasParent}
}

// Occurrence はタスク TaskID に起きた 1 つの出来事。Changes は変更の中身(作成・コメントでは空)、Depth は
// 出来事の段数(人・GitHub 連携の変更は 0)。
type Occurrence struct {
	ID          ID
	WorkspaceID workspace.ID
	ProjectID   project.ID
	TaskID      task.ID
	Kind        Kind
	Actor       activity.Actor
	Changes     []activity.Change
	Snapshot    Snapshot
	Depth       int
	At          time.Time
}

// New は、行為者 actor による変更後のタスク t の出来事を作る。
func New(kind Kind, t task.Task, actor activity.Actor, changes []activity.Change, depth int, at time.Time) Occurrence {
	return Occurrence{
		ID:          NewID(),
		WorkspaceID: t.WorkspaceID,
		ProjectID:   t.ProjectID,
		TaskID:      t.ID,
		Kind:        kind,
		Actor:       actor,
		Changes:     slices.Clone(changes),
		Snapshot:    SnapshotOf(t),
		Depth:       depth,
		At:          at,
	}
}

// Changed は項目 f の変更を返す。f が変わっていなければ false。
func (o Occurrence) Changed(f activity.Field) (activity.Change, bool) {
	i := slices.IndexFunc(o.Changes, func(c activity.Change) bool { return c.Field == f })
	if i < 0 {
		return activity.Change{}, false
	}
	return o.Changes[i], true
}

// Exhausted は段数が上限に達していて、ルールを評価しない出来事かを返す。
func (o Occurrence) Exhausted() bool {
	return o.Depth >= MaxDepth
}
