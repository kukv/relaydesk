package status_test

import (
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type def struct {
	name, color string
	cat         status.Category
	duplicate   bool
}

func setOf(t *testing.T, ws workspace.ID, defs []def) status.Set {
	t.Helper()
	out := make([]status.Status, 0, len(defs))
	for i, d := range defs {
		c, err := color.New(d.color)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, status.Status{ID: status.NewID(), WorkspaceID: ws, Name: name(t, d.name), Color: c, Category: d.cat, Duplicate: d.duplicate, Position: i})
	}
	return status.Set{Statuses: out}
}

// oldDefaults は分類を増やす前の既定のステータス。
func oldDefaults() []def {
	return []def{
		{"Backlog", "#94a3b8", status.CategoryNotStarted, false},
		{"ToDo", "#64748b", status.CategoryNotStarted, false},
		{"実装中", "#2563eb", status.CategoryInProgress, false},
		{"レビュー待ち", "#d97706", status.CategoryInReview, false},
		{"完了", "#16a34a", status.CategoryDone, false},
		{"Cancel", "#9ca3af", status.CategoryCanceled, false},
		{"Duplicate", "#9ca3af", status.CategoryCanceled, true},
	}
}

func findByName(t *testing.T, set status.Set, n string) status.Status {
	t.Helper()
	for _, s := range set.Statuses {
		if s.Name.String() == n {
			return s
		}
	}
	t.Fatalf("status %q not found in %+v", n, set.Statuses)
	return status.Status{}
}

// assertSame は got が want と同じ名前・色・分類・重複扱いを同じ並びで持ち、並び順が振り直されていることを確かめる。
func assertSame(t *testing.T, got, want status.Set) {
	t.Helper()
	if len(got.Statuses) != len(want.Statuses) {
		t.Fatalf("len = %d, want %d: %+v", len(got.Statuses), len(want.Statuses), got.Statuses)
	}
	for i, g := range got.Statuses {
		w := want.Statuses[i]
		if g.Name != w.Name || g.Color != w.Color || g.Category != w.Category || g.Duplicate != w.Duplicate || g.WorkspaceID != w.WorkspaceID || g.Position != i {
			t.Errorf("[%d] = %s %s %s dup %v pos %d, want %s %s %s dup %v", i, g.Name.String(), g.Color.String(), g.Category, g.Duplicate, g.Position, w.Name.String(), w.Color.String(), w.Category, w.Duplicate)
		}
	}
}

func TestUpgradeCategories_OldDefaults(t *testing.T) {
	ws := workspace.NewID()
	old := setOf(t, ws, oldDefaults())
	got := status.UpgradeCategories(old)
	assertSame(t, got, status.Defaults(ws))
	for _, o := range old.Statuses {
		if _, ok := got.Find(o.ID); !ok {
			t.Errorf("%s: id changed", o.Name.String())
		}
	}
	if old.Statuses[0].Category != status.CategoryNotStarted || old.Statuses[2].Name.String() != "実装中" {
		t.Error("original set changed")
	}
}

func TestUpgradeCategories_KeepsCustomColor(t *testing.T) {
	defs := oldDefaults()
	defs[2].color = "#DC2626"
	got := status.UpgradeCategories(setOf(t, workspace.NewID(), defs))
	if s := findByName(t, got, "In Progress"); s.Color.String() != "#dc2626" {
		t.Errorf("color = %s, want #dc2626", s.Color.String())
	}
}

func TestUpgradeCategories_KeepsCustomName(t *testing.T) {
	defs := oldDefaults()
	defs[2].name = "作業中"
	got := status.UpgradeCategories(setOf(t, workspace.NewID(), defs))
	if s := findByName(t, got, "作業中"); s.Color.String() != "#2563eb" || !s.Category.IsInProgress() {
		t.Errorf("作業中 = %s %s, want #2563eb in_progress", s.Color.String(), s.Category)
	}
}

func TestUpgradeCategories_BacklogIsLastToDo(t *testing.T) {
	defs := oldDefaults()
	defs = append(defs[:1], defs[2:]...) // ToDo を外し、not_started は Backlog だけ。
	got := status.UpgradeCategories(setOf(t, workspace.NewID(), defs))
	if s := findByName(t, got, "Backlog"); !s.Category.IsNotStarted() {
		t.Errorf("Backlog category = %s, want not_started", s.Category)
	}
	if s := findByName(t, got, "Backlog 2"); !s.Category.IsBacklog() || s.Color.String() != "#94a3b8" {
		t.Errorf("Backlog 2 = %s %s, want backlog #94a3b8", s.Category, s.Color.String())
	}
	if got.DefaultOf(status.CategoryOnHold).Name.String() != "On Hold" {
		t.Error("On Hold not added")
	}
}

func TestUpgradeCategories_BacklogIgnoresCase(t *testing.T) {
	defs := oldDefaults()
	defs[0].name = "backlog"
	got := status.UpgradeCategories(setOf(t, workspace.NewID(), defs))
	if s := findByName(t, got, "backlog"); !s.Category.IsBacklog() {
		t.Errorf("backlog category = %s, want backlog", s.Category)
	}
	if len(got.Statuses) != 8 {
		t.Errorf("len = %d, want 8 (no extra Backlog)", len(got.Statuses))
	}
}

func TestUpgradeCategories_RenameTargetTaken(t *testing.T) {
	defs := append(oldDefaults(), def{"In Progress", "#000000", status.CategoryDone, false})
	got := status.UpgradeCategories(setOf(t, workspace.NewID(), defs))
	if s := findByName(t, got, "実装中"); s.Color.String() != "#ca8a04" || !s.Category.IsInProgress() {
		t.Errorf("実装中 = %s %s, want #ca8a04 in_progress", s.Color.String(), s.Category)
	}
	if s := findByName(t, got, "In Progress"); !s.Category.IsDone() || s.Color.String() != "#000000" {
		t.Errorf("In Progress = %s %s, want done #000000", s.Category, s.Color.String())
	}
}

func TestUpgradeCategories_AlreadyUpgraded(t *testing.T) {
	set := status.Defaults(workspace.NewID())
	got := status.UpgradeCategories(set)
	assertSame(t, got, set)
	for i, s := range got.Statuses {
		if s.ID != set.Statuses[i].ID {
			t.Errorf("[%d] id changed", i)
		}
	}
}

func TestUpgradeCategories_Empty(t *testing.T) {
	if got := status.UpgradeCategories(status.Set{}); len(got.Statuses) != 0 {
		t.Errorf("got %+v, want empty", got.Statuses)
	}
}
