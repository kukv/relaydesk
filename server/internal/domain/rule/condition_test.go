package rule_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
)

func TestCondition_Holds(t *testing.T) {
	f := newFixture(t)
	snap := occurrence.Snapshot{
		Status: st("Duplicate").ID,
		Labels: []label.ID{f.label.ID},
		Properties: map[property.ID]property.Value{
			f.single.ID: value(t, f.single, optionID(f.single, 0)),
			f.multi.ID:  value(t, f.multi, []string{optionID(f.multi, 0), optionID(f.multi, 1)}),
			f.number.ID: value(t, f.number, 5),
			f.date.ID:   value(t, f.date, "2026-12-12"),
			f.check.ID:  value(t, f.check, true),
			f.person.ID: value(t, f.person, []string{alice.String()}),
		},
		HasParent: true,
	}
	empty := occurrence.Snapshot{Status: st("ToDo").ID, Labels: []label.ID{}, Properties: map[property.ID]property.Value{}}

	prop := func(d property.Definition, op rule.Operator, v any) rule.Condition {
		c := rule.Condition{Kind: rule.ConditionProperty, Op: op, Property: d.ID}
		if v != nil {
			c.Value = raw(t, v)
		}
		return c
	}
	tests := []struct {
		name string
		c    rule.Condition
		snap occurrence.Snapshot
		want bool
	}{
		{"ステータスの分類 eq", rule.Condition{Kind: rule.ConditionStatus, Op: rule.OpEq, Status: rule.ByCategory(status.CategoryCanceled)}, snap, true},
		{"ステータスの分類 eq(違う分類)", rule.Condition{Kind: rule.ConditionStatus, Op: rule.OpEq, Status: rule.ByCategory(status.CategoryDone)}, snap, false},
		{"ステータスの分類 neq", rule.Condition{Kind: rule.ConditionStatus, Op: rule.OpNeq, Status: rule.ByCategory(status.CategoryDone)}, snap, true},
		{"個別のステータス eq", rule.Condition{Kind: rule.ConditionStatus, Op: rule.OpEq, Status: rule.ByStatus(st("Duplicate").ID)}, snap, true},
		{"個別のステータス eq(同じ分類の別のステータス)", rule.Condition{Kind: rule.ConditionStatus, Op: rule.OpEq, Status: rule.ByStatus(st("Cancel").ID)}, snap, false},
		{"ラベルを含む", rule.Condition{Kind: rule.ConditionLabel, Op: rule.OpContains, Label: f.label.ID}, snap, true},
		{"ラベルを含む(無い)", rule.Condition{Kind: rule.ConditionLabel, Op: rule.OpContains, Label: f.label.ID}, empty, false},
		{"ラベルを含まない", rule.Condition{Kind: rule.ConditionLabel, Op: rule.OpNotContains, Label: f.label.ID}, empty, true},
		{"単一選択 eq", prop(f.single, rule.OpEq, optionID(f.single, 0)), snap, true},
		{"単一選択 eq(別の選択肢)", prop(f.single, rule.OpEq, optionID(f.single, 1)), snap, false},
		{"単一選択 neq(値なし)", prop(f.single, rule.OpNeq, optionID(f.single, 0)), empty, true},
		{"単一選択 empty", prop(f.single, rule.OpEmpty, nil), empty, true},
		{"単一選択 empty(値あり)", prop(f.single, rule.OpEmpty, nil), snap, false},
		{"単一選択 not_empty", prop(f.single, rule.OpNotEmpty, nil), snap, true},
		{"複数選択 contains", prop(f.multi, rule.OpContains, optionID(f.multi, 1)), snap, true},
		{"複数選択 not_contains", prop(f.multi, rule.OpNotContains, optionID(f.multi, 1)), snap, false},
		{"複数選択 contains(値なし)", prop(f.multi, rule.OpContains, optionID(f.multi, 1)), empty, false},
		{"複数選択 eq は順序を問わない", prop(f.multi, rule.OpEq, []string{optionID(f.multi, 1), optionID(f.multi, 0)}), snap, true},
		{"人 contains", prop(f.person, rule.OpContains, alice.String()), snap, true},
		{"数値 gt", prop(f.number, rule.OpGt, 3), snap, true},
		{"数値 gt(等しい)", prop(f.number, rule.OpGt, 5), snap, false},
		{"数値 lt", prop(f.number, rule.OpLt, 10), snap, true},
		{"数値 lt(値なし)", prop(f.number, rule.OpLt, 10), empty, false},
		{"日付 gt", prop(f.date, rule.OpGt, "2026-12-01"), snap, true},
		{"日付 gt(後の日)", prop(f.date, rule.OpGt, "2027-01-01"), snap, false},
		{"チェックボックス eq true", prop(f.check, rule.OpEq, true), snap, true},
		{"チェックボックス eq false", prop(f.check, rule.OpEq, false), snap, false},
		{"子タスク", rule.Condition{Kind: rule.ConditionIsSubtask, Subtask: true}, snap, true},
		{"子タスク(親なし)", rule.Condition{Kind: rule.ConditionIsSubtask, Subtask: true}, empty, false},
		{"子タスクでない(親なし)", rule.Condition{Kind: rule.ConditionIsSubtask, Subtask: false}, empty, true},
		{"消えたプロパティは当たらない", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpNotEmpty, Property: property.NewID()}, snap, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.c.Holds(tt.snap, statusMap(set), f.defs()); got != tt.want {
				t.Errorf("Holds = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCondition_Validate(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name string
		c    rule.Condition
		ok   bool
	}{
		{"テキスト eq", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpEq, Property: f.text.ID, Value: raw(t, "a")}, true},
		{"テキストに gt", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpGt, Property: f.text.ID, Value: raw(t, "a")}, false},
		{"テキストに contains", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpContains, Property: f.text.ID, Value: raw(t, "a")}, false},
		{"数値に contains", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpContains, Property: f.number.ID, Value: raw(t, 1)}, false},
		{"数値 gt", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpGt, Property: f.number.ID, Value: raw(t, 1)}, true},
		{"数値 gt に文字列", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpGt, Property: f.number.ID, Value: raw(t, "1")}, false},
		{"日付 lt", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpLt, Property: f.date.ID, Value: raw(t, "2026-12-12")}, true},
		{"チェックボックスに gt", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpGt, Property: f.check.ID, Value: raw(t, true)}, false},
		{"単一選択 contains", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpContains, Property: f.single.ID, Value: raw(t, optionID(f.single, 0))}, true},
		{"単一選択に無い選択肢", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpEq, Property: f.single.ID, Value: raw(t, property.NewOptionID().String())}, false},
		{"人 contains", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpContains, Property: f.person.ID, Value: raw(t, alice.String())}, true},
		{"empty は値を持たない", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpEmpty, Property: f.text.ID}, true},
		{"eq に値が無い", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpEq, Property: f.text.ID}, false},
		{"eq に null", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpEq, Property: f.text.ID, Value: json.RawMessage(`null`)}, false},
		{"知らないプロパティ", rule.Condition{Kind: rule.ConditionProperty, Op: rule.OpEmpty, Property: property.NewID()}, false},
		{"ステータス eq", rule.Condition{Kind: rule.ConditionStatus, Op: rule.OpEq, Status: rule.ByCategory(status.CategoryDone)}, true},
		{"ステータスに contains", rule.Condition{Kind: rule.ConditionStatus, Op: rule.OpContains, Status: rule.ByCategory(status.CategoryDone)}, false},
		{"ステータスの指定が無い", rule.Condition{Kind: rule.ConditionStatus, Op: rule.OpEq}, false},
		{"ラベル contains", rule.Condition{Kind: rule.ConditionLabel, Op: rule.OpContains, Label: f.label.ID}, true},
		{"ラベルに eq", rule.Condition{Kind: rule.ConditionLabel, Op: rule.OpEq, Label: f.label.ID}, false},
		{"子タスク", rule.Condition{Kind: rule.ConditionIsSubtask, Subtask: true}, true},
		{"知らない種類", rule.Condition{Kind: "due", Op: rule.OpEq}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.c.Validate(f.defs())
			if tt.ok && err != nil {
				t.Errorf("Validate = %v, want nil", err)
			}
			if !tt.ok && !errors.Is(err, domain.ErrValidation) {
				t.Errorf("Validate = %v, want ErrValidation", err)
			}
		})
	}
}

// all_pull_requests_merged は紐づいた PR が 1 件以上あり、すべてマージ済みのときだけ満たす。
func TestCondition_AllPullRequestsMerged(t *testing.T) {
	c := rule.Condition{Kind: rule.ConditionAllPullRequestsMerged}
	if err := c.Validate(nil); err != nil {
		t.Fatalf("Validate = %v", err)
	}
	tests := []struct {
		name string
		prs  github.PullRequestCounts
		want bool
	}{
		{"PR なし", github.PullRequestCounts{}, false},
		{"2 件中 1 件マージ", github.PullRequestCounts{Merged: 1, Open: 1}, false},
		{"マージとクローズ", github.PullRequestCounts{Merged: 1, Closed: 1}, false},
		{"2 件ともマージ", github.PullRequestCounts{Merged: 2}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := occurrence.Snapshot{Status: st("ToDo").ID, PullRequests: tt.prs}
			if got := c.Holds(s, statusMap(set), nil); got != tt.want {
				t.Errorf("Holds = %v, want %v", got, tt.want)
			}
		})
	}
}

// text・url の条件(eq・neq・empty・not_empty)は、写しの値が生の値(置き換える前に書いた出来事)でも、ハッシュに
// 置き換えた値でも同じに判定する。
func TestCondition_HoldsHashedText(t *testing.T) {
	f := newFixture(t)
	link, err := property.CreateShared(wsScope(access.RoleAdmin), propName(t, "リンク"), property.TypeURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defs := f.defs()
	defs[link.ID] = link
	filled := map[property.ID]property.Value{
		f.text.ID: value(t, f.text, "メモ\u0001"),
		link.ID:   value(t, link, "https://example.com/a"),
	}
	blankText := map[property.ID]property.Value{f.text.ID: value(t, f.text, "")}
	prop := func(d property.Definition, op rule.Operator, v any) rule.Condition {
		c := rule.Condition{Kind: rule.ConditionProperty, Op: op, Property: d.ID}
		if v != nil {
			c.Value = raw(t, v)
		}
		return c
	}
	tests := []struct {
		name  string
		c     rule.Condition
		props map[property.ID]property.Value
		want  bool
	}{
		{"テキスト eq", prop(f.text, rule.OpEq, "メモ\u0001"), filled, true},
		{"テキスト eq(違う値)", prop(f.text, rule.OpEq, "メモ"), filled, false},
		{"テキスト eq(空の値)", prop(f.text, rule.OpEq, ""), blankText, false},
		{"テキスト eq(値なし)", prop(f.text, rule.OpEq, "メモ\u0001"), map[property.ID]property.Value{}, false},
		{"テキスト neq", prop(f.text, rule.OpNeq, "メモ"), filled, true},
		{"テキスト neq(同じ値)", prop(f.text, rule.OpNeq, "メモ\u0001"), filled, false},
		{"テキスト empty(空の値)", prop(f.text, rule.OpEmpty, nil), blankText, true},
		{"テキスト empty(値あり)", prop(f.text, rule.OpEmpty, nil), filled, false},
		{"テキスト not_empty", prop(f.text, rule.OpNotEmpty, nil), filled, true},
		{"テキスト not_empty(空の値)", prop(f.text, rule.OpNotEmpty, nil), blankText, false},
		{"URL eq", prop(link, rule.OpEq, "https://example.com/a"), filled, true},
		{"URL eq(違う値)", prop(link, rule.OpEq, "https://example.com/b"), filled, false},
		{"URL neq", prop(link, rule.OpNeq, "https://example.com/b"), filled, true},
		{"URL empty(値なし)", prop(link, rule.OpEmpty, nil), map[property.ID]property.Value{}, true},
		{"URL not_empty", prop(link, rule.OpNotEmpty, nil), filled, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hashed := map[property.ID]property.Value{}
			for id, v := range tt.props {
				hashed[id] = v.Hashed()
			}
			for form, props := range map[string]map[property.ID]property.Value{"生の値": tt.props, "ハッシュ": hashed} {
				s := occurrence.Snapshot{Status: st("ToDo").ID, Properties: props}
				if got := tt.c.Holds(s, statusMap(set), defs); got != tt.want {
					t.Errorf("%s: Holds = %v, want %v", form, got, tt.want)
				}
			}
		})
	}
}
