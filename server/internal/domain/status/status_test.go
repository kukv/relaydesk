package status_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func scopeOf(ws workspace.ID, role access.WorkspaceRole) access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(ws), principal.Principal{Kind: principal.KindUser, ID: uuid.New()}, role)
}

func name(t *testing.T, raw string) status.Name {
	t.Helper()
	n, err := status.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func gray(t *testing.T) color.Color {
	t.Helper()
	c, err := color.New("#9ca3af")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ids(set status.Set) []status.ID {
	out := make([]status.ID, 0, len(set.Statuses))
	for _, s := range set.Statuses {
		out = append(out, s.ID)
	}
	return out
}

func TestNewName(t *testing.T) {
	if n := name(t, "  実装中  "); n.String() != "実装中" {
		t.Errorf("trim: %q", n.String())
	}
	long := ""
	for range 51 {
		long += "あ"
	}
	for _, raw := range []string{"", "   ", long} {
		if _, err := status.NewName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewName(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestParseCategory(t *testing.T) {
	for _, raw := range []string{"backlog", "not_started", "in_progress", "on_hold", "in_review", "done", "canceled"} {
		if _, err := status.ParseCategory(raw); err != nil {
			t.Errorf("ParseCategory(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{"", "todo", "Done"} {
		if _, err := status.ParseCategory(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseCategory(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestDefaults(t *testing.T) {
	ws := workspace.NewID()
	set := status.Defaults(ws)
	want := []struct {
		name, color string
		cat         status.Category
	}{
		{"Backlog", "#94a3b8", status.CategoryBacklog},
		{"ToDo", "#64748b", status.CategoryNotStarted},
		{"In Progress", "#ca8a04", status.CategoryInProgress},
		{"On Hold", "#9333ea", status.CategoryOnHold},
		{"In Review", "#16a34a", status.CategoryInReview},
		{"Done", "#2563eb", status.CategoryDone},
		{"Cancel", "#9ca3af", status.CategoryCanceled},
		{"Duplicate", "#9ca3af", status.CategoryCanceled},
	}
	if len(set.Statuses) != len(want) {
		t.Fatalf("len = %d, want %d", len(set.Statuses), len(want))
	}
	for i, s := range set.Statuses {
		w := want[i]
		if s.Name.String() != w.name || s.Color.String() != w.color || s.Category != w.cat || s.Position != i || s.WorkspaceID != ws {
			t.Errorf("[%d] = %s %s %s pos %d ws %v, want %s %s %s", i, s.Name.String(), s.Color.String(), s.Category, s.Position, s.WorkspaceID, w.name, w.color, w.cat)
		}
		if s.Duplicate != (s.Name.String() == "Duplicate") {
			t.Errorf("%s: duplicate = %v", s.Name.String(), s.Duplicate)
		}
	}
	if got := set.DefaultOf(status.CategoryNotStarted); got.Name.String() != "ToDo" {
		t.Errorf("DefaultOf(not_started) = %s, want ToDo", got.Name.String())
	}
}

func TestSet_Add(t *testing.T) {
	ws := workspace.NewID()
	set := status.Defaults(ws)
	admin := scopeOf(ws, access.RoleAdmin)
	set2, added, err := set.Add(admin, name(t, "保留"), gray(t), status.CategoryInProgress, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(set2.Statuses) != 9 || set2.Statuses[8].ID != added.ID || added.Position != 8 || added.WorkspaceID != ws {
		t.Errorf("added = %+v", added)
	}
	if len(set.Statuses) != 8 {
		t.Error("original set changed")
	}
	if _, _, err := set.Add(admin, name(t, "In Progress"), gray(t), status.CategoryInProgress, false); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate name: err = %v, want ErrConflict", err)
	}
	if _, _, err := set.Add(scopeOf(ws, access.RoleMember), name(t, "x"), gray(t), status.CategoryDone, false); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
}

func TestSet_Update(t *testing.T) {
	ws := workspace.NewID()
	set := status.Defaults(ws)
	admin := scopeOf(ws, access.RoleAdmin)
	todo := set.Statuses[1]
	set2, err := set.Update(admin, todo.ID, name(t, "やること"), gray(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := set2.Find(todo.ID); got.Name.String() != "やること" || got.Category != status.CategoryNotStarted || got.Position != 1 {
		t.Errorf("updated = %+v", got)
	}
	if _, err := set.Update(admin, todo.ID, name(t, "Backlog"), gray(t), false); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate name: err = %v, want ErrConflict", err)
	}
	// 自分と同じ名前のままの更新は可。
	if _, err := set.Update(admin, todo.ID, todo.Name, gray(t), false); err != nil {
		t.Errorf("same name: %v", err)
	}
	if _, err := set.Update(admin, status.NewID(), name(t, "x"), gray(t), false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
	// 権限は対象の有無より先に判定する。
	if _, err := set.Update(scopeOf(ws, access.RoleMember), status.NewID(), name(t, "x"), gray(t), false); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
}

func TestSet_DuplicateOnlyCanceled(t *testing.T) {
	ws := workspace.NewID()
	set := status.Defaults(ws)
	admin := scopeOf(ws, access.RoleAdmin)
	if _, _, err := set.Add(admin, name(t, "x"), gray(t), status.CategoryInProgress, true); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("add in_progress duplicate: err = %v, want ErrValidation", err)
	}
	if _, err := set.Update(admin, set.DefaultOf(status.CategoryInProgress).ID, name(t, "実装中"), gray(t), true); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("update in_progress duplicate: err = %v, want ErrValidation", err)
	}
	if _, _, err := set.Add(admin, name(t, "重複2"), gray(t), status.CategoryCanceled, true); err != nil {
		t.Errorf("canceled duplicate: %v", err)
	}
}

func TestSet_Remove(t *testing.T) {
	ws := workspace.NewID()
	set := status.Defaults(ws)
	admin := scopeOf(ws, access.RoleAdmin)
	cancel := set.DefaultOf(status.CategoryCanceled) // canceled には Duplicate もあるので外せる。

	if _, err := set.Remove(admin, cancel.ID, true); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("in use: err = %v, want ErrConflict", err)
	}
	if _, err := set.Remove(admin, set.DefaultOf(status.CategoryInProgress).ID, false); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("last of category: err = %v, want ErrConflict", err)
	}
	if _, err := set.Remove(scopeOf(ws, access.RoleMember), cancel.ID, false); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	if _, err := set.Remove(admin, status.NewID(), false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
	set2, err := set.Remove(admin, cancel.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := set2.Find(cancel.ID); ok || len(set2.Statuses) != 7 {
		t.Errorf("not removed: %+v", set2.Statuses)
	}
	for i, s := range set2.Statuses {
		if s.Position != i {
			t.Errorf("%s: position %d, want %d", s.Name.String(), s.Position, i)
		}
	}
	if len(set.Statuses) != 8 {
		t.Error("original set changed")
	}
}

func TestSet_Reorder(t *testing.T) {
	ws := workspace.NewID()
	set := status.Defaults(ws)
	admin := scopeOf(ws, access.RoleAdmin)
	all := ids(set)

	for name, bad := range map[string][]status.ID{
		"missing":   all[1:],
		"duplicate": append(append([]status.ID{}, all[:7]...), all[0]),
		"extra":     append(append([]status.ID{}, all...), status.NewID()),
		"foreign":   append(append([]status.ID{}, all[:7]...), status.NewID()),
	} {
		if _, err := set.Reorder(admin, bad); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}
	if _, err := set.Reorder(scopeOf(ws, access.RoleMember), all); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}

	// Duplicate を Cancel の前にすると、canceled の既定が Duplicate になる。
	reordered := append(append([]status.ID{}, all[:6]...), all[7], all[6])
	set2, err := set.Reorder(admin, reordered)
	if err != nil {
		t.Fatal(err)
	}
	if got := set2.DefaultOf(status.CategoryCanceled); got.Name.String() != "Duplicate" {
		t.Errorf("DefaultOf(canceled) = %s, want Duplicate", got.Name.String())
	}
	for i, s := range set2.Statuses {
		if s.ID != reordered[i] || s.Position != i {
			t.Errorf("[%d] = %s pos %d", i, s.Name.String(), s.Position)
		}
	}
	if set.DefaultOf(status.CategoryCanceled).Name.String() != "Cancel" {
		t.Error("original set changed")
	}
}

// 進行中より前の分類は backlog と not_started だけ。
func TestCategory_IsBeforeInProgress(t *testing.T) {
	for _, c := range []status.Category{
		status.CategoryBacklog, status.CategoryNotStarted, status.CategoryInProgress, status.CategoryOnHold,
		status.CategoryInReview, status.CategoryDone, status.CategoryCanceled,
	} {
		want := c == status.CategoryBacklog || c == status.CategoryNotStarted
		if got := c.IsBeforeInProgress(); got != want {
			t.Errorf("%s: got %v, want %v", c, got, want)
		}
	}
}

// 終わった分類は done と canceled だけ。
func TestCategory_IsClosed(t *testing.T) {
	for _, c := range []status.Category{
		status.CategoryBacklog, status.CategoryNotStarted, status.CategoryInProgress, status.CategoryOnHold,
		status.CategoryInReview, status.CategoryDone, status.CategoryCanceled,
	} {
		want := c == status.CategoryDone || c == status.CategoryCanceled
		if got := c.IsClosed(); got != want {
			t.Errorf("%s: got %v, want %v", c, got, want)
		}
	}
}
