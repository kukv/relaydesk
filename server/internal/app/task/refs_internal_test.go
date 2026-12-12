package apptask

import (
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// sameCloneRefs は、ラベル・担当者・マイルストーン・プロパティの定義 ID・親のどれか 1 つでも違えば false。
// ラベルと担当者は並びを問わない。
func TestSameCloneRefs(t *testing.T) {
	l1, l2 := label.NewID(), label.NewID()
	a1 := task.Assignee{Kind: task.AssigneeUser, ID: uuid.New()}
	a2 := task.Assignee{Kind: task.AssigneeTeam, ID: uuid.New()}
	p1 := property.ID(uuid.New())
	base := task.Task{
		Labels:       []label.ID{l1, l2},
		Assignees:    []task.Assignee{a1, a2},
		MilestoneID:  project.MilestoneID(uuid.New()),
		HasMilestone: true,
		ParentID:     task.NewID(),
		HasParent:    true,
		Properties:   map[property.ID]property.Value{p1: {}},
	}
	same := base
	same.Labels = []label.ID{l2, l1}
	same.Assignees = []task.Assignee{a2, a1}
	if !sameCloneRefs(base, same) {
		t.Error("same refs in another order: got false")
	}
	if !sameCloneRefs(task.Task{Labels: nil}, task.Task{Labels: []label.ID{}}) {
		t.Error("nil and empty labels: got false")
	}
	for name, change := range map[string]func(*task.Task){
		"labels":       func(x *task.Task) { x.Labels = []label.ID{l1} },
		"assignees":    func(x *task.Task) { x.Assignees = []task.Assignee{a1} },
		"milestone id": func(x *task.Task) { x.MilestoneID = project.MilestoneID(uuid.New()) },
		"no milestone": func(x *task.Task) { x.HasMilestone = false },
		"properties":   func(x *task.Task) { x.Properties = map[property.ID]property.Value{property.ID(uuid.New()): {}} },
		"parent id":    func(x *task.Task) { x.ParentID = task.NewID() },
		"no parent":    func(x *task.Task) { x.HasParent = false },
	} {
		other := base
		change(&other)
		if sameCloneRefs(base, other) {
			t.Errorf("%s differs: got true", name)
		}
	}
}
