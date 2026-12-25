package rule_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// canceledSet は canceled の分類に Duplicate(重複扱い、Position 5)と Cancel(Position 6)を持つステータス。
func canceledSet(t *testing.T) status.Set {
	t.Helper()
	s := status.Defaults(wsID)
	var dup, cancel int
	for i, x := range s.Statuses {
		switch x.Name.String() {
		case "Duplicate":
			dup = i
		case "Cancel":
			cancel = i
		}
	}
	s.Statuses[dup].Position, s.Statuses[cancel].Position = 5, 6
	s.Statuses[dup], s.Statuses[cancel] = s.Statuses[cancel], s.Statuses[dup]
	return s
}

func find(s status.Set, name string) status.Status {
	for _, x := range s.Statuses {
		if x.Name.String() == name {
			return x
		}
	}
	panic("no status " + name)
}

func TestRule_Plan_CategoryResolution(t *testing.T) {
	s := canceledSet(t)
	r := rule.Rule{Actions: []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetChildren, Status: rule.ByCategory(status.CategoryCanceled)}}}
	effects := r.Plan(s)
	if len(effects) != 1 {
		t.Fatalf("effects = %+v", effects)
	}
	e := effects[0]
	if !e.Target.IsChildren() || e.HasComment {
		t.Errorf("effect = %+v", e)
	}
	// Cancel に解決したことは、ToDo のタスクに当てた結果で確かめる。
	m := e.Patch.ApplyTo(task.Task{StatusID: find(s, "ToDo").ID}, statusMap(s))
	if !m.SetStatus || m.Status != find(s, "Cancel").ID {
		t.Errorf("mutation = %+v, want status Cancel", m)
	}
}

func TestRule_Plan_Order(t *testing.T) {
	f := newFixture(t)
	body, err := comment.NewBody("自動でキャンセルしました")
	if err != nil {
		t.Fatal(err)
	}
	r := rule.Rule{Actions: []rule.Action{
		{Kind: rule.ActionAddLabel, Target: rule.TargetSelf, Label: f.label.ID},
		{Kind: rule.ActionPostComment, Target: rule.TargetSelf, Body: body},
	}}
	effects := r.Plan(set)
	if len(effects) != 2 {
		t.Fatalf("effects = %+v", effects)
	}
	if !effects[1].HasComment || effects[1].Comment != body || effects[0].HasComment {
		t.Errorf("effects = %+v", effects)
	}
	m := effects[1].Patch.ApplyTo(task.Task{StatusID: st("ToDo").ID}, statusMap(set))
	if !m.Empty() {
		t.Errorf("comment effect changes the task: %+v", m)
	}
}

func TestChange_ApplyTo_SameCategoryIsNoop(t *testing.T) {
	s := canceledSet(t)
	byCat := rule.Rule{Actions: []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByCategory(status.CategoryCanceled)}}}.Plan(s)[0].Patch
	byID := rule.Rule{Actions: []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByStatus(find(s, "Cancel").ID)}}}.Plan(s)[0].Patch

	tests := []struct {
		name   string
		c      rule.Change
		cur    string
		want   string
		change bool
	}{
		{"分類: Duplicate のタスクは変わらない", byCat, "Duplicate", "", false},
		{"分類: Cancel のタスクは変わらない", byCat, "Cancel", "", false},
		{"分類: ToDo のタスクは Cancel に", byCat, "ToDo", "Cancel", true},
		{"個別: Cancel のタスクは変わらない", byID, "Cancel", "", false},
		{"個別: Duplicate のタスクは Cancel に", byID, "Duplicate", "Cancel", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.c.ApplyTo(task.Task{StatusID: find(s, tt.cur).ID}, statusMap(s))
			if m.SetStatus != tt.change || m.Empty() == tt.change {
				t.Fatalf("mutation = %+v, want change %v", m, tt.change)
			}
			if tt.change && m.Status != find(s, tt.want).ID {
				t.Errorf("status = %v, want %s", m.Status, tt.want)
			}
		})
	}
}

func TestChange_ApplyTo_LabelsAssigneesProperty(t *testing.T) {
	f := newFixture(t)
	other := label.NewID()
	bob := task.Assignee{Kind: task.AssigneeUser, ID: uuid.New()}
	me := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(alice)}
	cur := task.Task{
		StatusID:  st("ToDo").ID,
		Labels:    []label.ID{other},
		Assignees: []task.Assignee{bob},
		Properties: map[property.ID]property.Value{
			f.number.ID: value(t, f.number, 3),
			f.multi.ID:  value(t, f.multi, []string{optionID(f.multi, 0), optionID(f.multi, 1)}),
		},
	}
	patch := func(a rule.Action) rule.Change {
		a.Target = rule.TargetSelf
		return rule.Rule{Actions: []rule.Action{a}}.Plan(set)[0].Patch
	}

	tests := []struct {
		name  string
		a     rule.Action
		check func(t *testing.T, m rule.Mutation)
	}{
		{"ラベルを足す", rule.Action{Kind: rule.ActionAddLabel, Label: f.label.ID}, func(t *testing.T, m rule.Mutation) {
			if !m.SetLabels || !reflect.DeepEqual(m.Labels, []label.ID{other, f.label.ID}) {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"付いているラベルを足すのは何もしない", rule.Action{Kind: rule.ActionAddLabel, Label: other}, func(t *testing.T, m rule.Mutation) {
			if !m.Empty() {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"ラベルを外す", rule.Action{Kind: rule.ActionRemoveLabel, Label: other}, func(t *testing.T, m rule.Mutation) {
			if !m.SetLabels || len(m.Labels) != 0 || m.Labels == nil {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"付いていないラベルを外すのは何もしない", rule.Action{Kind: rule.ActionRemoveLabel, Label: f.label.ID}, func(t *testing.T, m rule.Mutation) {
			if !m.Empty() {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"担当者を足す", rule.Action{Kind: rule.ActionAddAssignee, Assignee: me}, func(t *testing.T, m rule.Mutation) {
			if !m.SetAssignees || !reflect.DeepEqual(m.Assignees, []task.Assignee{bob, me}) {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"担当者を外す", rule.Action{Kind: rule.ActionRemoveAssignee, Assignee: bob}, func(t *testing.T, m rule.Mutation) {
			if !m.SetAssignees || len(m.Assignees) != 0 {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"担当でない人を外すのは何もしない", rule.Action{Kind: rule.ActionRemoveAssignee, Assignee: me}, func(t *testing.T, m rule.Mutation) {
			if !m.Empty() {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"プロパティを変える", rule.Action{Kind: rule.ActionSetProperty, Property: f.number.ID, Value: raw(t, 5)}, func(t *testing.T, m rule.Mutation) {
			if !m.SetProperty || m.Property != f.number.ID || string(m.Value) != "5" {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"同じ値(書き方が違う)は何もしない", rule.Action{Kind: rule.ActionSetProperty, Property: f.number.ID, Value: json.RawMessage(`3.0`)}, func(t *testing.T, m rule.Mutation) {
			if !m.Empty() {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"複数選択の同じ集合は何もしない", rule.Action{Kind: rule.ActionSetProperty, Property: f.multi.ID, Value: raw(t, []string{optionID(f.multi, 1), optionID(f.multi, 0)})}, func(t *testing.T, m rule.Mutation) {
			if !m.Empty() {
				t.Errorf("mutation = %+v", m)
			}
		}},
		{"値の無いプロパティに入れる", rule.Action{Kind: rule.ActionSetProperty, Property: f.text.ID, Value: raw(t, "a")}, func(t *testing.T, m rule.Mutation) {
			if !m.SetProperty || m.Property != f.text.ID {
				t.Errorf("mutation = %+v", m)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, patch(tt.a).ApplyTo(cur, statusMap(set)))
		})
	}
	if len(cur.Labels) != 1 || len(cur.Assignees) != 1 {
		t.Errorf("ApplyTo changed the task: %+v", cur)
	}
}

// 出来事 1 件で当てる数は、アクション × 対象(children は子タスクの数)で数え、MaxEffectsPerOccurrence ちょうどまで入る。
// 入らなかったルールの分は数えないので、後の小さいルールは入る。
func TestEffectBudget_Spend(t *testing.T) {
	self, children := rule.Effect{Target: rule.TargetSelf}, rule.Effect{Target: rule.TargetChildren}
	var b rule.EffectBudget
	spend := func(effects []rule.Effect, n int, want bool) {
		t.Helper()
		next, ok := b.Spend(effects, n)
		if ok != want {
			t.Fatalf("Spend(%d effects, %d children) = %v, want %v", len(effects), n, ok, want)
		}
		b = next
	}
	half := rule.MaxEffectsPerOccurrence / 2
	spend([]rule.Effect{children, children}, half+1, false)
	spend([]rule.Effect{children, self}, half, true)   // half+1
	spend([]rule.Effect{children}, half, false)        // 1 つ超える
	spend([]rule.Effect{self, children}, half-2, true) // ちょうど
	spend([]rule.Effect{self}, 0, false)               // 一杯
	spend([]rule.Effect{children, children}, 0, true)  // 子が無ければ何も当てない
}
