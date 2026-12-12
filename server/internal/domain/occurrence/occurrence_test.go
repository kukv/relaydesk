package occurrence_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// 写しは、ステータス・ラベル(ID 昇順)・プロパティ・親の有無を写し、元のタスクとスライス・map を共有しない。
func TestSnapshotOf(t *testing.T) {
	lo := label.ID(uuid.MustParse("00000000-0000-7000-8000-000000000001"))
	hi := label.ID(uuid.MustParse("00000000-0000-7000-8000-000000000002"))
	pid := property.NewID()
	val, err := property.Definition{Type: property.TypeText}.DecodeStored(json.RawMessage(`"値"`))
	if err != nil {
		t.Fatal(err)
	}
	tk := task.Task{
		StatusID:   status.NewID(),
		Labels:     []label.ID{hi, lo},
		Properties: map[property.ID]property.Value{pid: val},
		HasParent:  true,
	}

	got := occurrence.SnapshotOf(tk)

	want := occurrence.Snapshot{
		Status:     tk.StatusID,
		Labels:     []label.ID{lo, hi},
		Properties: map[property.ID]property.Value{pid: val},
		HasParent:  true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SnapshotOf = %+v, want %+v", got, want)
	}
	if tk.Labels[0] != hi {
		t.Errorf("task labels were reordered: %v", tk.Labels)
	}
	delete(got.Properties, pid)
	if _, ok := tk.Properties[pid]; !ok {
		t.Error("snapshot shares the properties map with the task")
	}
}

func TestOccurrence_Changed(t *testing.T) {
	o := occurrence.Occurrence{Changes: []activity.Change{
		{Field: activity.FieldTitle, From: json.RawMessage(`"a"`), To: json.RawMessage(`"b"`)},
		{Field: activity.FieldStatus, From: json.RawMessage(`"x"`), To: json.RawMessage(`"y"`)},
	}}
	c, ok := o.Changed(activity.FieldStatus)
	if !ok || string(c.To) != `"y"` {
		t.Errorf("Changed(status) = %+v, %v", c, ok)
	}
	if _, ok := o.Changed(activity.FieldLabels); ok {
		t.Error("Changed(labels) = true, want false")
	}
}

func TestOccurrence_Exhausted(t *testing.T) {
	if (occurrence.Occurrence{Depth: 4}).Exhausted() {
		t.Error("depth 4 is exhausted")
	}
	if !(occurrence.Occurrence{Depth: 5}).Exhausted() {
		t.Error("depth 5 is not exhausted")
	}
}

func TestParseKind(t *testing.T) {
	for _, k := range []occurrence.Kind{occurrence.KindTaskCreated, occurrence.KindTaskUpdated, occurrence.KindCommentAdded} {
		if got, err := occurrence.ParseKind(string(k)); err != nil || got != k {
			t.Errorf("ParseKind(%q) = %q, %v", k, got, err)
		}
	}
	if _, err := occurrence.ParseKind("task_moved"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}
