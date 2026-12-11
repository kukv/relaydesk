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
	for _, raw := range []string{"not_started", "in_progress", "in_review", "done", "canceled"} {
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
	wantNames := []string{"Backlog", "ToDo", "実装中", "レビュー待ち", "完了", "Cancel", "Duplicate"}
	if len(set.Statuses) != len(wantNames) {
		t.Fatalf("len = %d, want %d", len(set.Statuses), len(wantNames))
	}
	for i, s := range set.Statuses {
		if s.Name.String() != wantNames[i] || s.Position != i || s.WorkspaceID != ws {
			t.Errorf("[%d] = %s pos %d ws %v", i, s.Name.String(), s.Position, s.WorkspaceID)
		}
		if s.Duplicate != (s.Name.String() == "Duplicate") {
			t.Errorf("%s: duplicate = %v", s.Name.String(), s.Duplicate)
		}
	}
	for cat, want := range map[status.Category]string{
		status.CategoryNotStarted: "Backlog",
		status.CategoryInProgress: "実装中",
		status.CategoryInReview:   "レビュー待ち",
		status.CategoryDone:       "完了",
		status.CategoryCanceled:   "Cancel",
	} {
		if got := set.DefaultOf(cat); got.Name.String() != want || got.Category != cat {
			t.Errorf("DefaultOf(%s) = %s (%s), want %s", cat, got.Name.String(), got.Category, want)
		}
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
	if len(set2.Statuses) != 8 || set2.Statuses[7].ID != added.ID || added.Position != 7 || added.WorkspaceID != ws {
		t.Errorf("added = %+v", added)
	}
	if len(set.Statuses) != 7 {
		t.Error("original set changed")
	}
	if _, _, err := set.Add(admin, name(t, "実装中"), gray(t), status.CategoryInProgress, false); !errors.Is(err, domain.ErrConflict) {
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
	todo := set.Statuses[1]

	if _, err := set.Remove(admin, todo.ID, true); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("in use: err = %v, want ErrConflict", err)
	}
	if _, err := set.Remove(admin, set.DefaultOf(status.CategoryInProgress).ID, false); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("last of category: err = %v, want ErrConflict", err)
	}
	if _, err := set.Remove(scopeOf(ws, access.RoleMember), todo.ID, false); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	if _, err := set.Remove(admin, status.NewID(), false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
	set2, err := set.Remove(admin, todo.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := set2.Find(todo.ID); ok || len(set2.Statuses) != 6 {
		t.Errorf("not removed: %+v", set2.Statuses)
	}
	for i, s := range set2.Statuses {
		if s.Position != i {
			t.Errorf("%s: position %d, want %d", s.Name.String(), s.Position, i)
		}
	}
	if len(set.Statuses) != 7 {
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
		"duplicate": append(append([]status.ID{}, all[:6]...), all[0]),
		"extra":     append(append([]status.ID{}, all...), status.NewID()),
		"foreign":   append(append([]status.ID{}, all[:6]...), status.NewID()),
	} {
		if _, err := set.Reorder(admin, bad); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}
	if _, err := set.Reorder(scopeOf(ws, access.RoleMember), all); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}

	// ToDo を Backlog の前にすると、not_started の既定が ToDo になる。
	reordered := append([]status.ID{all[1], all[0]}, all[2:]...)
	set2, err := set.Reorder(admin, reordered)
	if err != nil {
		t.Fatal(err)
	}
	if got := set2.DefaultOf(status.CategoryNotStarted); got.Name.String() != "ToDo" {
		t.Errorf("DefaultOf(not_started) = %s, want ToDo", got.Name.String())
	}
	for i, s := range set2.Statuses {
		if s.ID != reordered[i] || s.Position != i {
			t.Errorf("[%d] = %s pos %d", i, s.Name.String(), s.Position)
		}
	}
	if set.DefaultOf(status.CategoryNotStarted).Name.String() != "Backlog" {
		t.Error("original set changed")
	}
}
