package rule_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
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
		{"canceled へ: 完了への変更", toCanceled, updated(statusChange(st("ToDo"), st("Done"))), false},
		{"canceled へ: ステータスが変わらない更新", toCanceled, updated(title), false},
		{"canceled へ: 作成", toCanceled, occurrence.Occurrence{Kind: occurrence.KindTaskCreated}, false},
		{"ToDo から: ToDo からの変更", fromToDo, updated(statusChange(st("ToDo"), st("In Progress"))), true},
		{"ToDo から: Backlog からの変更", fromToDo, updated(statusChange(st("Backlog"), st("In Progress"))), false},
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

// PR のトリガーは同じ種類の出来事だけに当たる。レビューのトリガーは Review が空ならどちらの結果にも、指定があれば
// その結果にだけ当たる。
func TestTrigger_PullRequest(t *testing.T) {
	pr := func(k occurrence.Kind, r occurrence.Review) occurrence.Occurrence {
		return occurrence.Occurrence{Kind: k, Review: r}
	}
	opened := pr(occurrence.KindPullRequestOpened, "")
	merged := pr(occurrence.KindPullRequestMerged, "")
	closed := pr(occurrence.KindPullRequestClosed, "")
	approved := pr(occurrence.KindPullRequestReviewed, occurrence.ReviewApproved)
	changes := pr(occurrence.KindPullRequestReviewed, occurrence.ReviewChangesRequested)
	all := []occurrence.Occurrence{opened, merged, closed, approved, changes}

	tests := []struct {
		name    string
		trigger rule.Trigger
		want    []bool // all の順
	}{
		{"作成", rule.Trigger{Kind: rule.TriggerPullRequestOpened}, []bool{true, false, false, false, false}},
		{"マージ", rule.Trigger{Kind: rule.TriggerPullRequestMerged}, []bool{false, true, false, false, false}},
		{"クローズ", rule.Trigger{Kind: rule.TriggerPullRequestClosed}, []bool{false, false, true, false, false}},
		{"レビュー(どちらでも)", rule.Trigger{Kind: rule.TriggerPullRequestReviewed}, []bool{false, false, false, true, true}},
		{"レビュー(承認)", rule.Trigger{Kind: rule.TriggerPullRequestReviewed, Review: rule.ReviewFilterApproved}, []bool{false, false, false, true, false}},
		{"レビュー(変更の要求)", rule.Trigger{Kind: rule.TriggerPullRequestReviewed, Review: rule.ReviewFilterChangesRequested}, []bool{false, false, false, false, true}},
		{"タスクの作成", rule.Trigger{Kind: rule.TriggerTaskCreated}, []bool{false, false, false, false, false}},
		{"タスクの更新", rule.Trigger{Kind: rule.TriggerTaskUpdated}, []bool{false, false, false, false, false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for i, o := range all {
				if got := tt.trigger.Fires(o, statusMap(set)); got != tt.want[i] {
					t.Errorf("Fires(%s %q) = %v, want %v", o.Kind, o.Review, got, tt.want[i])
				}
			}
		})
	}
}

// Review はレビューのトリガーにだけ置ける。値は approved・changes_requested だけ。
func TestTrigger_ReviewOnlyForReviewed(t *testing.T) {
	f := newFixture(t)
	create := func(tr rule.Trigger) error {
		_, err := rule.Create(wsScope(access.RoleAdmin), access.ProjectScope{}, false, rule.Input{
			Name: ruleName(t, "r"), Enabled: true, Trigger: tr,
			Actions: []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByCategory(status.CategoryDone)}},
		}, f.catalog())
		return err
	}
	if err := create(rule.Trigger{Kind: rule.TriggerPullRequestReviewed, Review: rule.ReviewFilterChangesRequested}); err != nil {
		t.Errorf("reviewed with review: %v", err)
	}
	for _, tr := range []rule.Trigger{
		{Kind: rule.TriggerTaskCreated, Review: rule.ReviewFilterApproved},
		{Kind: rule.TriggerPullRequestMerged, Review: rule.ReviewFilterApproved},
		{Kind: rule.TriggerPullRequestReviewed, Review: rule.ReviewFilter("commented")},
	} {
		if err := create(tr); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("trigger %+v: err = %v, want ErrValidation", tr, err)
		}
	}
}

func TestParseReviewFilter(t *testing.T) {
	for _, r := range []rule.ReviewFilter{rule.ReviewFilterAny, rule.ReviewFilterApproved, rule.ReviewFilterChangesRequested} {
		if got, err := rule.ParseReviewFilter(string(r)); err != nil || got != r {
			t.Errorf("ParseReviewFilter(%q) = %q, %v", r, got, err)
		}
	}
	if _, err := rule.ParseReviewFilter("dismissed"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}
