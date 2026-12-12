package rule_test

import (
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// 既定のルールは 3・1・2 の順の 3 件で、どれもワークスペースの層の有効なルール。
func TestDefaultRules(t *testing.T) {
	seeds := rule.DefaultRules(wsID)
	keys := []string{rule.SeedCancelChildren, rule.SeedPullRequestOpened, rule.SeedPullRequestMerged}
	names := []string{
		"親タスクがキャンセルされたら子タスクもキャンセルにする",
		"PR が作られたらレビュー待ちにする",
		"PR がすべてマージされたら完了にする",
	}
	if len(seeds) != len(keys) {
		t.Fatalf("seeds = %+v", seeds)
	}
	f := newFixture(t)
	for i, s := range seeds {
		r := s.Rule
		if s.Key != keys[i] || r.Name.String() != names[i] || r.WorkspaceID != wsID || r.Scope.IsProject() || !r.Enabled {
			t.Errorf("seed %d = %q %+v", i, s.Key, r)
		}
		if p := r.Problems(f.catalog()); len(p) != 0 {
			t.Errorf("seed %d Problems = %v", i, p)
		}
	}
}

// 既定のルール 3: 親タスクがキャンセルされたら子タスクもキャンセルにする。
func TestDefaultRules_CancelChildren(t *testing.T) {
	r := rule.DefaultRules(wsID)[0].Rule
	if len(r.Conditions) != 0 {
		t.Errorf("conditions = %+v", r.Conditions)
	}
	if !r.Trigger.Fires(updated(statusChange(st("In Progress"), st("Cancel"))), statusMap(set)) {
		t.Error("default rule does not fire on a change to Cancel")
	}
	if r.Trigger.Fires(updated(statusChange(st("In Progress"), st("Done"))), statusMap(set)) {
		t.Error("default rule fires on a change to Done")
	}
	effects := r.Plan(set)
	if len(effects) != 1 || !effects[0].Target.IsChildren() {
		t.Fatalf("effects = %+v", effects)
	}
	m := effects[0].Patch.ApplyTo(task.Task{StatusID: st("ToDo").ID}, statusMap(set))
	if !m.SetStatus || m.Status != st("Cancel").ID {
		t.Errorf("mutation = %+v, want Cancel", m)
	}
}

// 既定のルール 1: PR が作られたら自分のステータスを分類 in_review にする。条件なし。
func TestDefaultRules_PullRequestOpened(t *testing.T) {
	r := rule.DefaultRules(wsID)[1].Rule
	if r.Trigger.Kind != rule.TriggerPullRequestOpened || len(r.Conditions) != 0 {
		t.Errorf("trigger = %+v, conditions = %+v", r.Trigger, r.Conditions)
	}
	if !r.Trigger.Fires(occurrence.Occurrence{Kind: occurrence.KindPullRequestOpened}, statusMap(set)) {
		t.Error("default rule 1 does not fire on a pull request opened")
	}
	assertSetsSelfTo(t, r, status.CategoryInReview, "In Review")
}

// 既定のルール 2: PR がマージされ、紐づいた PR がすべてマージ済みなら自分のステータスを分類 done にする。
func TestDefaultRules_PullRequestMerged(t *testing.T) {
	r := rule.DefaultRules(wsID)[2].Rule
	if r.Trigger.Kind != rule.TriggerPullRequestMerged || len(r.Conditions) != 1 || !r.Conditions[0].Kind.IsAllPullRequestsMerged() {
		t.Errorf("trigger = %+v, conditions = %+v", r.Trigger, r.Conditions)
	}
	if !r.Trigger.Fires(occurrence.Occurrence{Kind: occurrence.KindPullRequestMerged}, statusMap(set)) {
		t.Error("default rule 2 does not fire on a pull request merged")
	}
	if r.Conditions[0].Holds(occurrence.Snapshot{PullRequests: github.PullRequestCounts{Merged: 1, Open: 1}}, statusMap(set), nil) {
		t.Error("default rule 2 holds with an open pull request")
	}
	assertSetsSelfTo(t, r, status.CategoryDone, "Done")
}

func assertSetsSelfTo(t *testing.T, r rule.Rule, c status.Category, want string) {
	t.Helper()
	if len(r.Actions) != 1 || !r.Actions[0].Kind.IsSetStatus() || !r.Actions[0].Target.IsSelf() {
		t.Fatalf("actions = %+v", r.Actions)
	}
	if got, ok := r.Actions[0].Status.Category(); !ok || got != c {
		t.Errorf("action status = %+v, want category %s", r.Actions[0].Status, c)
	}
	effects := r.Plan(set)
	m := effects[0].Patch.ApplyTo(task.Task{StatusID: st("In Progress").ID}, statusMap(set))
	if !m.SetStatus || m.Status != st(want).ID {
		t.Errorf("mutation = %+v, want %s", m, want)
	}
}
