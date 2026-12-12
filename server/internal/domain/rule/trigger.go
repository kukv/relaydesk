package rule

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/status"
)

// StatusRef はステータスの指定。分類(ByCategory)か個別のステータス(ByStatus)のどちらか。ゼロ値は指定なし。
type StatusRef struct {
	category   status.Category
	id         status.ID
	byCategory bool
	byStatus   bool
}

// ByCategory は分類 c の指定を返す。
func ByCategory(c status.Category) StatusRef {
	return StatusRef{category: c, byCategory: true}
}

// ByStatus は個別のステータス id の指定を返す。
func ByStatus(id status.ID) StatusRef {
	return StatusRef{id: id, byStatus: true}
}

// Category は分類の指定ならその分類を返す。
func (r StatusRef) Category() (status.Category, bool) {
	return r.category, r.byCategory
}

// Status は個別のステータスの指定ならその ID を返す。
func (r StatusRef) Status() (status.ID, bool) {
	return r.id, r.byStatus
}

// Matches はステータス s が指定に当たるかを返す。
func (r StatusRef) Matches(s status.Status) bool {
	switch {
	case r.byCategory:
		return s.Category == r.category
	case r.byStatus:
		return s.ID == r.id
	}
	return false
}

// matchesID は ID が id のステータスが指定に当たるかを返す。statuses に無い(消えた)ステータスは当たらない。
func (r StatusRef) matchesID(id status.ID, statuses map[status.ID]status.Status) bool {
	s, ok := statuses[id]
	return ok && r.Matches(s)
}

// validate は指定があり、分類なら正しい分類であることを確かめる。
func (r StatusRef) validate() error {
	switch {
	case r.byCategory:
		_, err := status.ParseCategory(string(r.category))
		return err
	case r.byStatus:
		return nil
	}
	return fmt.Errorf("%w: status must be specified", domain.ErrValidation)
}

// TriggerKind はルールを動かす出来事の種類。
type TriggerKind string

const (
	TriggerTaskCreated   TriggerKind = "task_created"
	TriggerTaskUpdated   TriggerKind = "task_updated"
	TriggerStatusChanged TriggerKind = "status_changed"
	TriggerCommentAdded  TriggerKind = "comment_added"
	// 紐づいたプルリクエストの変化。値は出来事の種類と同じ。
	TriggerPullRequestOpened   TriggerKind = "pull_request_opened"
	TriggerPullRequestMerged   TriggerKind = "pull_request_merged"
	TriggerPullRequestClosed   TriggerKind = "pull_request_closed"
	TriggerPullRequestReviewed TriggerKind = "pull_request_reviewed"
)

func ParseTriggerKind(raw string) (TriggerKind, error) {
	switch k := TriggerKind(raw); k {
	case TriggerTaskCreated, TriggerTaskUpdated, TriggerStatusChanged, TriggerCommentAdded,
		TriggerPullRequestOpened, TriggerPullRequestMerged, TriggerPullRequestClosed, TriggerPullRequestReviewed:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid trigger kind %q", domain.ErrValidation, raw)
}

func (k TriggerKind) IsTaskCreated() bool         { return k == TriggerTaskCreated }
func (k TriggerKind) IsTaskUpdated() bool         { return k == TriggerTaskUpdated }
func (k TriggerKind) IsStatusChanged() bool       { return k == TriggerStatusChanged }
func (k TriggerKind) IsCommentAdded() bool        { return k == TriggerCommentAdded }
func (k TriggerKind) IsPullRequestOpened() bool   { return k == TriggerPullRequestOpened }
func (k TriggerKind) IsPullRequestMerged() bool   { return k == TriggerPullRequestMerged }
func (k TriggerKind) IsPullRequestClosed() bool   { return k == TriggerPullRequestClosed }
func (k TriggerKind) IsPullRequestReviewed() bool { return k == TriggerPullRequestReviewed }

// ReviewFilter はレビューのトリガーが見る結果。ゼロ値(ReviewFilterAny)はどちらの結果でも当たる。
type ReviewFilter string

const (
	ReviewFilterAny              ReviewFilter = ""
	ReviewFilterApproved         ReviewFilter = "approved"
	ReviewFilterChangesRequested ReviewFilter = "changes_requested"
)

func ParseReviewFilter(raw string) (ReviewFilter, error) {
	switch f := ReviewFilter(raw); f {
	case ReviewFilterAny, ReviewFilterApproved, ReviewFilterChangesRequested:
		return f, nil
	}
	return "", fmt.Errorf("%w: invalid review filter %q", domain.ErrValidation, raw)
}

func (f ReviewFilter) IsAny() bool              { return f == ReviewFilterAny }
func (f ReviewFilter) IsApproved() bool         { return f == ReviewFilterApproved }
func (f ReviewFilter) IsChangesRequested() bool { return f == ReviewFilterChangesRequested }

// Matches はレビューの結果 r がこの指定に当たるかを返す。
func (f ReviewFilter) Matches(r occurrence.Review) bool {
	switch {
	case f.IsAny():
		return true
	case f.IsApproved():
		return r.IsApproved()
	case f.IsChangesRequested():
		return r.IsChangesRequested()
	}
	return false
}

// Trigger はルールを動かす出来事。Fields は task_updated で見る項目(空ならどの項目でも)。From・To は
// status_changed の変更前・変更後の指定で、HasFrom・HasTo が false なら問わない。Review は
// pull_request_reviewed で見る結果(空ならどちらでも)。
type Trigger struct {
	Kind           TriggerKind
	Fields         []activity.Field
	From, To       StatusRef
	HasFrom, HasTo bool
	Review         ReviewFilter
}

// Fires は出来事 o にこのトリガーが当たるかを返す。statuses はステータスの変更前・変更後の分類を引くのに使い、
// そこに無いステータスは指定に当たらない。
func (t Trigger) Fires(o occurrence.Occurrence, statuses map[status.ID]status.Status) bool {
	switch {
	case t.Kind.IsTaskCreated():
		return o.Kind.IsTaskCreated()
	case t.Kind.IsCommentAdded():
		return o.Kind.IsCommentAdded()
	case t.Kind.IsPullRequestOpened():
		return o.Kind.IsPullRequestOpened()
	case t.Kind.IsPullRequestMerged():
		return o.Kind.IsPullRequestMerged()
	case t.Kind.IsPullRequestClosed():
		return o.Kind.IsPullRequestClosed()
	case t.Kind.IsPullRequestReviewed():
		return o.Kind.IsPullRequestReviewed() && t.Review.Matches(o.Review)
	case t.Kind.IsTaskUpdated():
		if !o.Kind.IsTaskUpdated() {
			return false
		}
		if len(t.Fields) == 0 {
			return len(o.Changes) > 0
		}
		return slices.ContainsFunc(t.Fields, func(f activity.Field) bool {
			_, ok := o.Changed(f)
			return ok
		})
	case t.Kind.IsStatusChanged():
		if !o.Kind.IsTaskUpdated() {
			return false
		}
		c, ok := o.Changed(activity.FieldStatus)
		if !ok {
			return false
		}
		return endMatches(t.HasFrom, t.From, c.From, statuses) && endMatches(t.HasTo, t.To, c.To, statuses)
	}
	return false
}

// endMatches は変更の片側 raw(ステータス ID の JSON 文字列)が指定 ref に当たるかを返す。指定が無ければ当たる。
func endMatches(has bool, ref StatusRef, raw json.RawMessage, statuses map[status.ID]status.Status) bool {
	if !has {
		return true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return false
	}
	id, err := status.ParseID(s)
	if err != nil {
		return false
	}
	return ref.matchesID(id, statuses)
}

// validate は種類と、種類に合った指定だけがあることを確かめる。
func (t Trigger) validate() error {
	if _, err := ParseTriggerKind(string(t.Kind)); err != nil {
		return err
	}
	if len(t.Fields) > 0 && !t.Kind.IsTaskUpdated() {
		return fmt.Errorf("%w: only a task_updated trigger can have fields", domain.ErrValidation)
	}
	for _, f := range t.Fields {
		if _, err := activity.ParseField(string(f)); err != nil {
			return err
		}
	}
	if (t.HasFrom || t.HasTo) && !t.Kind.IsStatusChanged() {
		return fmt.Errorf("%w: only a status_changed trigger can have from or to", domain.ErrValidation)
	}
	if _, err := ParseReviewFilter(string(t.Review)); err != nil {
		return err
	}
	if !t.Review.IsAny() && !t.Kind.IsPullRequestReviewed() {
		return fmt.Errorf("%w: only a pull_request_reviewed trigger can have review", domain.ErrValidation)
	}
	if t.HasFrom {
		if err := t.From.validate(); err != nil {
			return err
		}
	}
	if t.HasTo {
		if err := t.To.validate(); err != nil {
			return err
		}
	}
	return nil
}

// statusRefs はトリガーが使うステータスの指定を返す。
func (t Trigger) statusRefs() []StatusRef {
	var out []StatusRef
	if t.HasFrom {
		out = append(out, t.From)
	}
	if t.HasTo {
		out = append(out, t.To)
	}
	return out
}

func (t Trigger) clone() Trigger {
	t.Fields = slices.Clone(t.Fields)
	return t
}
