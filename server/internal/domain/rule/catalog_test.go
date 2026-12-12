package rule_test

import (
	"maps"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

func TestRule_Problems(t *testing.T) {
	f := newFixture(t)
	// すべての種類の参照を持つルール。
	r := rule.Rule{
		Trigger: rule.Trigger{Kind: rule.TriggerStatusChanged, From: rule.ByStatus(st("ToDo").ID), HasFrom: true},
		Conditions: []rule.Condition{
			{Kind: rule.ConditionLabel, Op: rule.OpContains, Label: f.label.ID},
			{Kind: rule.ConditionProperty, Op: rule.OpEq, Property: f.single.ID, Value: raw(t, optionID(f.single, 0))},
		},
		Actions: []rule.Action{
			{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByStatus(st("Cancel").ID)},
			{Kind: rule.ActionSetProperty, Target: rule.TargetSelf, Property: f.number.ID, Value: raw(t, 1)},
			{Kind: rule.ActionAddAssignee, Target: rule.TargetSelf, Assignee: task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(alice)}},
			{Kind: rule.ActionAddAssignee, Target: rule.TargetSelf, Assignee: task.Assignee{Kind: task.AssigneeTeam, ID: uuid.UUID(f.teamID)}},
			{Kind: rule.ActionAddAssignee, Target: rule.TargetSelf, Assignee: task.Assignee{Kind: task.AssigneeAgent, ID: f.agent.ID}},
		},
	}

	tests := []struct {
		name string
		edit func(*rule.Catalog)
		want []rule.Problem
	}{
		{"全部ある", func(*rule.Catalog) {}, []rule.Problem{}},
		{"消えたステータス(トリガー)", func(c *rule.Catalog) { delete(c.Statuses, st("ToDo").ID) }, []rule.Problem{rule.ProblemMissingStatus}},
		{"消えたステータス(アクション)", func(c *rule.Catalog) { delete(c.Statuses, st("Cancel").ID) }, []rule.Problem{rule.ProblemMissingStatus}},
		{"アクションのステータスが後から重複扱いに", func(c *rule.Catalog) {
			s := c.Statuses[st("Cancel").ID]
			s.Duplicate = true
			c.Statuses[s.ID] = s
		}, []rule.Problem{rule.ProblemMissingStatus}},
		{"消えたラベル", func(c *rule.Catalog) { delete(c.Labels, f.label.ID) }, []rule.Problem{rule.ProblemMissingLabel}},
		{"消えたプロパティ", func(c *rule.Catalog) { delete(c.Properties, f.number.ID) }, []rule.Problem{rule.ProblemMissingProperty}},
		{"アーカイブしたプロパティ", func(c *rule.Catalog) {
			d := c.Properties[f.number.ID]
			d.Archived = true
			c.Properties[d.ID] = d
		}, []rule.Problem{rule.ProblemMissingProperty}},
		{"アーカイブした選択肢", func(c *rule.Catalog) {
			d := c.Properties[f.single.ID]
			d.Options = append([]property.Option(nil), d.Options...)
			d.Options[0].Archived = true
			c.Properties[d.ID] = d
		}, []rule.Problem{rule.ProblemArchivedOption}},
		{"メンバーでない担当者(人)", func(c *rule.Catalog) { delete(c.Members, alice.Principal()) }, []rule.Problem{rule.ProblemMissingAssignee}},
		{"メンバーでない担当者(エージェント)", func(c *rule.Catalog) { delete(c.Members, f.agent) }, []rule.Problem{rule.ProblemMissingAssignee}},
		{"消えたチーム", func(c *rule.Catalog) { delete(c.Teams, f.teamID) }, []rule.Problem{rule.ProblemMissingAssignee}},
		{"複数(同じ種類は 1 つ)", func(c *rule.Catalog) {
			delete(c.Statuses, st("ToDo").ID)
			delete(c.Statuses, st("Cancel").ID)
			delete(c.Labels, f.label.ID)
		}, []rule.Problem{rule.ProblemMissingStatus, rule.ProblemMissingLabel}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := f.catalog()
			c.Statuses = maps.Clone(c.Statuses)
			tt.edit(&c)
			if got := r.Problems(c); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Problems = %v, want %v", got, tt.want)
			}
		})
	}
}

// 分類の指定は、その分類に重複扱いでないステータスが無ければ解決できないので missing_status。
func TestRule_Problems_CategoryWithoutTarget(t *testing.T) {
	f := newFixture(t)
	r := rule.Rule{
		Trigger: rule.Trigger{Kind: rule.TriggerTaskCreated},
		Actions: []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByCategory(status.CategoryCanceled)}},
	}
	c := f.catalog()
	c.Statuses = maps.Clone(c.Statuses)
	delete(c.Statuses, st("Cancel").ID)
	if got := r.Problems(c); !reflect.DeepEqual(got, []rule.Problem{rule.ProblemMissingStatus}) {
		t.Errorf("Problems = %v", got)
	}
}

func TestRule_UsesOnly(t *testing.T) {
	f := newFixture(t)
	r := rule.Rule{
		Conditions: []rule.Condition{{Kind: rule.ConditionProperty, Op: rule.OpEmpty, Property: f.text.ID}},
		Actions:    []rule.Action{{Kind: rule.ActionSetProperty, Target: rule.TargetSelf, Property: f.number.ID, Value: raw(t, 1)}},
	}
	both := map[property.ID]bool{f.text.ID: true, f.number.ID: true}
	if !r.UsesOnly(both) {
		t.Error("UsesOnly(both) = false")
	}
	if r.UsesOnly(map[property.ID]bool{f.text.ID: true}) {
		t.Error("UsesOnly without the action property = true")
	}
	if r.UsesOnly(map[property.ID]bool{f.number.ID: true}) {
		t.Error("UsesOnly without the condition property = true")
	}
	noProps := rule.Rule{Actions: []rule.Action{{Kind: rule.ActionAddLabel, Target: rule.TargetSelf, Label: label.NewID()}}}
	if !noProps.UsesOnly(map[property.ID]bool{}) {
		t.Error("a rule without properties must be usable everywhere")
	}
}
