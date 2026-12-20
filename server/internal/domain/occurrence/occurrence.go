// Package occurrence は自動化ルールが受け取る出来事(タスクの作成・変更、コメントの追加、紐づいたプルリクエストの
// 作成・マージ・クローズ・レビュー)のドメインモデル。
// 出来事は変更後のタスクの写しと変更の中身を持ち、ルールの条件はこの写しで判定する。
package occurrence

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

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
	// 紐づいたプルリクエストの変化。行為者は GitHub 連携で、変更の中身は持たない。
	KindPullRequestOpened   Kind = "pull_request_opened"
	KindPullRequestMerged   Kind = "pull_request_merged"
	KindPullRequestClosed   Kind = "pull_request_closed"
	KindPullRequestReviewed Kind = "pull_request_reviewed"
)

func ParseKind(raw string) (Kind, error) {
	switch k := Kind(raw); k {
	case KindTaskCreated, KindTaskUpdated, KindCommentAdded,
		KindPullRequestOpened, KindPullRequestMerged, KindPullRequestClosed, KindPullRequestReviewed:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid occurrence kind %q", domain.ErrValidation, raw)
}

func (k Kind) IsTaskCreated() bool         { return k == KindTaskCreated }
func (k Kind) IsTaskUpdated() bool         { return k == KindTaskUpdated }
func (k Kind) IsCommentAdded() bool        { return k == KindCommentAdded }
func (k Kind) IsPullRequestOpened() bool   { return k == KindPullRequestOpened }
func (k Kind) IsPullRequestMerged() bool   { return k == KindPullRequestMerged }
func (k Kind) IsPullRequestClosed() bool   { return k == KindPullRequestClosed }
func (k Kind) IsPullRequestReviewed() bool { return k == KindPullRequestReviewed }

// Review はプルリクエストのレビューの出来事の結果。レビュー以外の出来事ではゼロ値。
type Review string

const (
	ReviewApproved         Review = "approved"
	ReviewChangesRequested Review = "changes_requested"
)

func ParseReview(raw string) (Review, error) {
	switch r := Review(raw); r {
	case ReviewApproved, ReviewChangesRequested:
		return r, nil
	}
	return "", fmt.Errorf("%w: invalid review %q", domain.ErrValidation, raw)
}

func (r Review) IsApproved() bool         { return r == ReviewApproved }
func (r Review) IsChangesRequested() bool { return r == ReviewChangesRequested }

// Snapshot は出来事の時点のタスクの写し。ラベルは ID 昇順。PullRequests は紐づいたプルリクエストの状態ごとの数。
// text・url のプロパティの値は、ハッシュに置き換えた値(property.Value の Hashed)。置き換える前に書いた出来事を読んだ
// 写しは生の値を持ち、ルールの条件はどちらでも同じに判定する。
type Snapshot struct {
	Status       status.ID
	Labels       []label.ID
	Properties   map[property.ID]property.Value
	HasParent    bool
	PullRequests github.PullRequestCounts
}

// SnapshotOf は t の写しを返す。t とスライス・map を共有しない。紐づいたプルリクエストの数はタスクが持たないので
// ゼロ値(呼び出し元が入れる)。text・url のプロパティの値はハッシュに置き換える(Snapshot)。
func SnapshotOf(t task.Task) Snapshot {
	labels := slices.Clone(t.Labels)
	if labels == nil {
		labels = []label.ID{}
	}
	slices.SortFunc(labels, func(a, b label.ID) int { return bytes.Compare(a[:], b[:]) })
	props := make(map[property.ID]property.Value, len(t.Properties))
	for id, v := range t.Properties {
		props[id] = v.Hashed()
	}
	return Snapshot{Status: t.StatusID, Labels: labels, Properties: props, HasParent: t.HasParent}
}

// Occurrence はタスク TaskID に起きた 1 つの出来事。Changes は変更の中身(作成・コメント・プルリクエストでは空)、
// Review はレビューの出来事の結果(ほかの出来事ではゼロ値)、Depth は出来事の段数。ルールが起こした変更では出来事を
// 作らない(Records)ので、今は 0。1 以上は、ルールが起こした変更でも出来事を作っていたときに書かれたもの(FromRule)。
type Occurrence struct {
	ID          ID
	WorkspaceID workspace.ID
	ProjectID   project.ID
	TaskID      task.ID
	Kind        Kind
	Actor       activity.Actor
	Changes     []activity.Change
	Review      Review
	Snapshot    Snapshot
	Depth       int
	At          time.Time
}

// Records は行為者 actor の変更で出来事を作るかを返す。ルールが起こした変更では作らない(ルールの変更ではルールを
// 動かさないので、ルールが自分やほかのルールを動かして変更が続くことはない)。
func Records(actor activity.Actor) bool {
	return !actor.Kind.IsRule()
}

// New は、行為者 actor による変更後のタスク t の出来事を作る。prs はその時点で t に紐づいたプルリクエストの数。
func New(kind Kind, t task.Task, prs github.PullRequestCounts, actor activity.Actor, changes []activity.Change, at time.Time) Occurrence {
	snap := SnapshotOf(t)
	snap.PullRequests = prs
	return Occurrence{
		ID:          NewID(),
		WorkspaceID: t.WorkspaceID,
		ProjectID:   t.ProjectID,
		TaskID:      t.ID,
		Kind:        kind,
		Actor:       actor,
		Changes:     slices.Clone(changes),
		Snapshot:    snap,
		At:          at,
	}
}

// NewPullRequest は、タスク t に紐づいたプルリクエストの変化 kind の出来事を作る。行為者は GitHub 連携、段数は 0、
// 変更の中身は空。review はレビューの出来事の結果(ほかの出来事ではゼロ値)、prs は変化を反映した後の数。
func NewPullRequest(kind Kind, t task.Task, review Review, prs github.PullRequestCounts, at time.Time) Occurrence {
	o := New(kind, t, prs, activity.ByGitHub(), []activity.Change{}, at)
	o.Review = review
	return o
}

// Changed は項目 f の変更を返す。f が変わっていなければ false。
func (o Occurrence) Changed(f activity.Field) (activity.Change, bool) {
	i := slices.IndexFunc(o.Changes, func(c activity.Change) bool { return c.Field == f })
	if i < 0 {
		return activity.Change{}, false
	}
	return o.Changes[i], true
}

// FromRule は、ルールが起こした変更でも出来事を作っていたときに書かれた、ルールが起こした変更の出来事(段数 1 以上)かを
// 返す。送信箱や JetStream に残っていても、ルールは評価しない。
func (o Occurrence) FromRule() bool {
	return o.Depth > 0
}

// WithoutTextValues は、before から after への変更 changes(task.Diff)の、text・url のプロパティの変更の前後の値を
// null にしたコピーを返す。値は 2000 字までで、プロパティが多いと出来事が NATS の 1 件の上限を超えうる。ルールの
// トリガーが変更の値を読むのはステータスだけ(ほかは変わったかしか見ない)なので落とす。型は before・after の値で
// 決める(値を消した変更は after に値が無い。定義の型は変わらないので、どちらで決めても同じ)。
func WithoutTextValues(changes []activity.Change, before, after task.Task) []activity.Change {
	text := map[activity.Field]bool{}
	for _, props := range []map[property.ID]property.Value{before.Properties, after.Properties} {
		for id, v := range props {
			text[activity.PropertyField(uuid.UUID(id))] = v.Type().IsText() || v.Type().IsURL()
		}
	}
	out := slices.Clone(changes)
	for i, c := range out {
		if text[c.Field] {
			out[i].From, out[i].To = json.RawMessage(`null`), json.RawMessage(`null`)
		}
	}
	return out
}
