package rule

import (
	"encoding/json"
	"slices"

	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// MaxEffectsPerOccurrence は出来事 1 件で、当たったルールすべてを合わせて当てる数(アクション × 対象のタスク)の上限。
// 出来事は全ワークスペースで 1 件ずつ処理するので、1 件が後ろの出来事を待たせる時間を抑える。子タスク数十件への
// アクションいくつかは入る値にしている。通知は購読者の数だけ増え、この数には含まない。上限まで当てた時間の実測は、
// 購読者 50 人で 1 秒以内、200 人で 1.4〜3 秒、500 人で 2.6〜5.7 秒。
const MaxEffectsPerOccurrence = 200

// Effect はアクション 1 つを実行の計画にしたもの。Target のタスクに Patch を当て、HasComment なら Comment を投稿する。
type Effect struct {
	Target     Target
	Patch      Change
	Comment    comment.Body
	HasComment bool
}

// EffectBudget は出来事 1 件の中で、ルールが当てた数。ゼロ値から始める。
type EffectBudget struct{ used int }

// Spend は 1 つのルールの effects(子タスクは children 件)を当ててよいかを返す。上限に収まれば、その数を足した
// コピーと true。収まらなければ b のままと false で、そのルールは 1 つも当てない。変わるかは当てるまで分からず、
// 変わらなくてもタスクを読むので、変わった数ではなく当てる数で数える。
func (b EffectBudget) Spend(effects []Effect, children int) (EffectBudget, bool) {
	n := 0
	for _, e := range effects {
		if e.Target.IsChildren() {
			n += children
		} else {
			n++
		}
	}
	if b.used+n > MaxEffectsPerOccurrence {
		return b, false
	}
	b.used += n
	return b, true
}

// Change はタスクへの変更の指定。今のタスクに当てた差分は ApplyTo が求める。
//
//   - SetStatus: Status(解決済みのステータス)にする。StatusRef が分類の指定なら、タスクがすでにその分類のとき変えない
//   - SetProperty: Property の値を Value(定義の型の正規の JSON)にする
//   - AddLabels・RemoveLabels・AddAssignees・RemoveAssignees: 足す・外す
type Change struct {
	Status      status.ID
	StatusRef   StatusRef
	SetStatus   bool
	Property    property.ID
	Value       json.RawMessage
	SetProperty bool

	AddLabels, RemoveLabels       []label.ID
	AddAssignees, RemoveAssignees []task.Assignee
}

// Plan はアクションを順に Effect にする。分類の指定は、その分類の中で並び順が最小の、重複扱いでないステータスに
// 解決する。解決できない指定(Problems が missing_status を返すもの)は、ステータスを変えない Effect になる。
func (r Rule) Plan(statuses status.Set) []Effect {
	byID := make(map[status.ID]status.Status, len(statuses.Statuses))
	for _, s := range statuses.Statuses {
		byID[s.ID] = s
	}
	out := make([]Effect, 0, len(r.Actions))
	for _, a := range r.Actions {
		e := Effect{Target: a.Target}
		switch {
		case a.Kind.IsSetStatus():
			id, ok := resolve(a.Status, byID)
			e.Patch = Change{Status: id, StatusRef: a.Status, SetStatus: ok}
		case a.Kind.IsSetProperty():
			e.Patch = Change{Property: a.Property, Value: slices.Clone(a.Value), SetProperty: true}
		case a.Kind.IsAddLabel():
			e.Patch = Change{AddLabels: []label.ID{a.Label}}
		case a.Kind.IsRemoveLabel():
			e.Patch = Change{RemoveLabels: []label.ID{a.Label}}
		case a.Kind.IsAddAssignee():
			e.Patch = Change{AddAssignees: []task.Assignee{a.Assignee}}
		case a.Kind.IsRemoveAssignee():
			e.Patch = Change{RemoveAssignees: []task.Assignee{a.Assignee}}
		case a.Kind.IsPostComment():
			e.Comment, e.HasComment = a.Body, true
		}
		out = append(out, e)
	}
	return out
}

// resolve は set_status の指定をステータスに解決する。個別の指定は、あって重複扱いでないときだけ。分類の指定は、
// その分類で重複扱いでないステータスのうち並び順が最小のもの。
func resolve(ref StatusRef, statuses map[status.ID]status.Status) (status.ID, bool) {
	if id, ok := ref.Status(); ok {
		s, ok := statuses[id]
		return id, ok && !s.Duplicate
	}
	cat, ok := ref.Category()
	if !ok {
		return status.ID{}, false
	}
	var best status.Status
	found := false
	for _, s := range statuses {
		if s.Category != cat || s.Duplicate {
			continue
		}
		if !found || s.Position < best.Position {
			best, found = s, true
		}
	}
	return best.ID, found
}

// Mutation は今のタスクに Change を当てたときに変わる値。Set* が false の項目は変えない。Labels と Assignees は
// 足し外しした後の全体。
type Mutation struct {
	Status    status.ID
	SetStatus bool

	Labels    []label.ID
	SetLabels bool

	Assignees    []task.Assignee
	SetAssignees bool

	Property    property.ID
	Value       json.RawMessage
	SetProperty bool
}

// Empty は何も変わらないかを返す。
func (m Mutation) Empty() bool {
	return !m.SetStatus && !m.SetLabels && !m.SetAssignees && !m.SetProperty
}

// ApplyTo は今のタスク t に当てたときに変わる値を返す。すでにその値なら、その項目は変えない。statuses は t の
// 今のステータスの分類を引くのに使う(分類の指定は、t がすでにその分類なら変えない)。t は変えない。
func (c Change) ApplyTo(t task.Task, statuses map[status.ID]status.Status) Mutation {
	var m Mutation
	if c.SetStatus && t.StatusID != c.Status {
		cat, byCategory := c.StatusRef.Category()
		cur, ok := statuses[t.StatusID]
		if !byCategory || !ok || cur.Category != cat {
			m.Status, m.SetStatus = c.Status, true
		}
	}
	if labels, changed := addRemove(t.Labels, c.AddLabels, c.RemoveLabels); changed {
		m.Labels, m.SetLabels = labels, true
	}
	if as, changed := addRemove(t.Assignees, c.AddAssignees, c.RemoveAssignees); changed {
		m.Assignees, m.SetAssignees = as, true
	}
	if c.SetProperty {
		cur, has := t.Properties[c.Property]
		if !has || !sameValue(cur.JSON(), c.Value) {
			m.Property, m.Value, m.SetProperty = c.Property, slices.Clone(c.Value), true
		}
	}
	return m
}

// addRemove は cur に add を足し remove を外した新しいスライスと、cur から変わったかを返す。cur は変えない。
func addRemove[T comparable](cur, add, remove []T) ([]T, bool) {
	out := slices.Clone(cur)
	if out == nil {
		out = []T{}
	}
	changed := false
	for _, x := range add {
		if !slices.Contains(out, x) {
			out, changed = append(out, x), true
		}
	}
	for _, x := range remove {
		if i := slices.Index(out, x); i >= 0 {
			out, changed = slices.Delete(out, i, i+1), true
		}
	}
	return out, changed
}
