package rule_test

import (
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

func TestDefaultRules(t *testing.T) {
	seeds := rule.DefaultRules(wsID)
	if len(seeds) != 1 || seeds[0].Key != rule.SeedCancelChildren {
		t.Fatalf("seeds = %+v", seeds)
	}
	r := seeds[0].Rule
	if r.WorkspaceID != wsID || r.Scope.IsProject() || !r.Enabled || r.Name.String() != "親タスクがキャンセルされたら子タスクもキャンセルにする" || len(r.Conditions) != 0 {
		t.Errorf("rule = %+v", r)
	}
	f := newFixture(t)
	if p := r.Problems(f.catalog()); len(p) != 0 {
		t.Errorf("Problems = %v", p)
	}
	if !r.Trigger.Fires(updated(statusChange(st("実装中"), st("Cancel"))), statusMap(set)) {
		t.Error("default rule does not fire on a change to Cancel")
	}
	if r.Trigger.Fires(updated(statusChange(st("実装中"), st("完了"))), statusMap(set)) {
		t.Error("default rule fires on a change to 完了")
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
