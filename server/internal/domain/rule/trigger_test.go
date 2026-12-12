package rule_test

import (
	"encoding/json"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
)

func statusChange(from, to status.Status) activity.Change {
	return activity.Change{
		Field: activity.FieldStatus,
		From:  json.RawMessage(`"` + from.ID.String() + `"`),
		To:    json.RawMessage(`"` + to.ID.String() + `"`),
	}
}

func updated(changes ...activity.Change) occurrence.Occurrence {
	return occurrence.Occurrence{Kind: occurrence.KindTaskUpdated, Changes: changes}
}

func TestTrigger_Fires(t *testing.T) {
	toCanceled := rule.Trigger{Kind: rule.TriggerStatusChanged, To: rule.ByCategory(status.CategoryCanceled), HasTo: true}
	fromToDo := rule.Trigger{Kind: rule.TriggerStatusChanged, From: rule.ByStatus(st("ToDo").ID), HasFrom: true}
	labelsChanged := rule.Trigger{Kind: rule.TriggerTaskUpdated, Fields: []activity.Field{activity.FieldLabels}}
	anyUpdate := rule.Trigger{Kind: rule.TriggerTaskUpdated}
	created := rule.Trigger{Kind: rule.TriggerTaskCreated}
	commented := rule.Trigger{Kind: rule.TriggerCommentAdded}

	title := activity.Change{Field: activity.FieldTitle, From: json.RawMessage(`"a"`), To: json.RawMessage(`"b"`)}
	labels := activity.Change{Field: activity.FieldLabels, From: json.RawMessage(`[]`), To: json.RawMessage(`["x"]`)}
	body := activity.Change{Field: activity.FieldBody, From: json.RawMessage(`null`), To: json.RawMessage(`null`)}

	tests := []struct {
		name    string
		trigger rule.Trigger
		o       occurrence.Occurrence
		want    bool
	}{
		{"canceled へ: Cancel への変更", toCanceled, updated(statusChange(st("ToDo"), st("Cancel"))), true},
		{"canceled へ: Duplicate への変更", toCanceled, updated(statusChange(st("ToDo"), st("Duplicate"))), true},
		{"canceled へ: 完了への変更", toCanceled, updated(statusChange(st("ToDo"), st("完了"))), false},
		{"canceled へ: ステータスが変わらない更新", toCanceled, updated(title), false},
		{"canceled へ: 作成", toCanceled, occurrence.Occurrence{Kind: occurrence.KindTaskCreated}, false},
		{"ToDo から: ToDo からの変更", fromToDo, updated(statusChange(st("ToDo"), st("実装中"))), true},
		{"ToDo から: Backlog からの変更", fromToDo, updated(statusChange(st("Backlog"), st("実装中"))), false},
		{"labels: ラベルの変更", labelsChanged, updated(title, labels), true},
		{"labels: タイトルだけの変更", labelsChanged, updated(title), false},
		{"項目なし: 本文の変更(中身は null)", anyUpdate, updated(body), true},
		{"項目なし: 変更が無い", anyUpdate, updated(), false},
		{"更新: 作成では当たらない", anyUpdate, occurrence.Occurrence{Kind: occurrence.KindTaskCreated}, false},
		{"作成: 作成", created, occurrence.Occurrence{Kind: occurrence.KindTaskCreated}, true},
		{"作成: 更新", created, updated(title), false},
		{"コメント: コメント", commented, occurrence.Occurrence{Kind: occurrence.KindCommentAdded}, true},
		{"コメント: 作成", commented, occurrence.Occurrence{Kind: occurrence.KindTaskCreated}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.trigger.Fires(tt.o, statusMap(set)); got != tt.want {
				t.Errorf("Fires = %v, want %v", got, tt.want)
			}
		})
	}
}

// 写しに無い(消えた)ステータスへの変更は、分類の指定にも個別の指定にも当たらない。
func TestTrigger_Fires_UnknownStatus(t *testing.T) {
	gone := status.Status{ID: status.NewID(), Category: status.CategoryCanceled}
	o := updated(statusChange(st("ToDo"), gone))
	for _, ref := range []rule.StatusRef{rule.ByCategory(status.CategoryCanceled), rule.ByStatus(gone.ID)} {
		tr := rule.Trigger{Kind: rule.TriggerStatusChanged, To: ref, HasTo: true}
		if tr.Fires(o, statusMap(set)) {
			t.Errorf("trigger %+v fired for an unknown status", ref)
		}
	}
}
