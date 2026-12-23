package property_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

var wsID = workspace.NewID()

func scopeOf(role access.WorkspaceRole) access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(wsID), user.NewID().Principal(), role)
}

func projectScope(p project.ID, role access.ProjectRole) access.ProjectScope {
	return access.GrantProject(scopeOf(access.RoleMember), uuid.UUID(p), role)
}

func name(t *testing.T, raw string) property.Name {
	t.Helper()
	n, err := property.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func red(t *testing.T) color.Color {
	t.Helper()
	c, err := color.New("#ff0000")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newOption(t *testing.T, raw string) property.OptionInput {
	return property.OptionInput{Name: name(t, raw), Color: red(t)}
}

// keep は既存の選択肢をそのまま残す入力を返す。
func keep(o property.Option) property.OptionInput {
	return property.OptionInput{ID: o.ID, HasID: true, Name: o.Name, Color: o.Color, Archived: o.Archived}
}

func sharedSelect(t *testing.T, opts ...string) property.Definition {
	t.Helper()
	in := make([]property.OptionInput, 0, len(opts))
	for _, o := range opts {
		in = append(in, newOption(t, o))
	}
	d, err := property.CreateShared(scopeOf(access.RoleAdmin), name(t, "優先度"), property.TypeSingleSelect, in)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestNewName(t *testing.T) {
	if n, err := property.NewName("  見積もり  "); err != nil || n.String() != "見積もり" {
		t.Errorf("trim: got %q, %v", n.String(), err)
	}
	for _, raw := range []string{"", "   ", strings.Repeat("あ", 51)} {
		if _, err := property.NewName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewName(%q): got %v, want ErrValidation", raw, err)
		}
	}
	if _, err := property.NewName(strings.Repeat("あ", 50)); err != nil {
		t.Errorf("50 chars: %v", err)
	}
}

func TestParseType(t *testing.T) {
	for _, raw := range []string{"text", "number", "date", "single_select", "multi_select", "person", "url", "checkbox"} {
		if _, err := property.ParseType(raw); err != nil {
			t.Errorf("ParseType(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{"", "select", "Text"} {
		if _, err := property.ParseType(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseType(%q): got %v, want ErrValidation", raw, err)
		}
	}
}

// 共通の定義の作成は PermWorkspaceConfigure、専用の定義の作成は PermProjectManage が要る。
func TestCreate_RequiresPermission(t *testing.T) {
	n := name(t, "見積もり")
	if _, err := property.CreateShared(scopeOf(access.RoleMember), n, property.TypeNumber, nil); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("CreateShared by member: got %v, want ErrForbidden", err)
	}
	p := project.NewID()
	if _, err := property.CreateForProject(projectScope(p, access.ProjectRoleParticipant), n, property.TypeNumber, nil); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("CreateForProject by participant: got %v, want ErrForbidden", err)
	}
	d, err := property.CreateForProject(projectScope(p, access.ProjectRoleOwner), n, property.TypeNumber, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !d.ProjectOnly || d.ProjectID != p || d.WorkspaceID != wsID {
		t.Errorf("project-only definition: %+v", d)
	}
}

// 選択肢は select 型だけが持てる。新しい選択肢に ID を付けて渡すことはできない。
func TestCreate_Options(t *testing.T) {
	admin := scopeOf(access.RoleAdmin)
	if _, err := property.CreateShared(admin, name(t, "メモ"), property.TypeText, []property.OptionInput{newOption(t, "A")}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("options on text: got %v, want ErrValidation", err)
	}
	withID := newOption(t, "A")
	withID.ID, withID.HasID = property.NewOptionID(), true
	if _, err := property.CreateShared(admin, name(t, "優先度"), property.TypeMultiSelect, []property.OptionInput{withID}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("option with id on create: got %v, want ErrValidation", err)
	}
	d := sharedSelect(t, "高", "低")
	if len(d.Options) != 2 || d.Options[0].Name.String() != "高" || d.Options[0].ID == d.Options[1].ID {
		t.Errorf("options: %+v", d.Options)
	}
}

// 既存の選択肢は消せない(アーカイブだけ)。ID を欠いた更新は ErrValidation。
func TestUpdate_CannotDropOption(t *testing.T) {
	admin := scopeOf(access.RoleAdmin)
	d := sharedSelect(t, "高", "低")
	if _, err := d.UpdateShared(admin, d.Name, []property.OptionInput{keep(d.Options[0])}, false); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("drop option: got %v, want ErrValidation", err)
	}
	unknown := keep(d.Options[0])
	unknown.ID = property.NewOptionID()
	if _, err := d.UpdateShared(admin, d.Name, []property.OptionInput{unknown, keep(d.Options[0]), keep(d.Options[1])}, false); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("unknown option id: got %v, want ErrValidation", err)
	}
	if _, err := d.UpdateShared(admin, d.Name, []property.OptionInput{keep(d.Options[0]), keep(d.Options[0]), keep(d.Options[1])}, false); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("duplicate option id: got %v, want ErrValidation", err)
	}

	archived := keep(d.Options[1])
	archived.Archived = true
	got, err := d.UpdateShared(admin, name(t, "重要度"), []property.OptionInput{archived, keep(d.Options[0]), newOption(t, "中")}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Options) != 3 || got.Options[0].ID != d.Options[1].ID || !got.Options[0].Archived || got.Options[2].Name.String() != "中" {
		t.Errorf("options after update: %+v", got.Options)
	}
	if got.Name.String() != "重要度" || !got.Archived {
		t.Errorf("updated: %+v", got)
	}
	if d.Options[1].Archived || len(d.Options) != 2 {
		t.Errorf("original changed: %+v", d.Options)
	}

	text, _ := property.CreateShared(admin, name(t, "メモ"), property.TypeText, nil)
	if _, err := text.UpdateShared(admin, text.Name, []property.OptionInput{newOption(t, "A")}, false); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("options on text update: got %v, want ErrValidation", err)
	}
}

// 共通の定義の更新は PermWorkspaceConfigure、専用の定義の更新は PermProjectManage が要る。
func TestUpdate_RequiresPermission(t *testing.T) {
	d := sharedSelect(t)
	if _, err := d.UpdateShared(scopeOf(access.RoleMember), d.Name, nil, false); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("UpdateShared by member: got %v, want ErrForbidden", err)
	}
	p := project.NewID()
	own, _ := property.CreateForProject(projectScope(p, access.ProjectRoleOwner), name(t, "見積もり"), property.TypeNumber, nil)
	if _, err := own.UpdateInProject(projectScope(p, access.ProjectRoleParticipant), own.Name, nil, false); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("UpdateInProject by participant: got %v, want ErrForbidden", err)
	}
}

// 専用の定義を共通の経路で、共通の定義や別のプロジェクトの専用の定義をプロジェクトの経路で更新すると、存在を
// 漏らさないよう ErrNotFound。別のワークスペースの共通の定義も ErrNotFound。
func TestUpdate_ScopeMismatch(t *testing.T) {
	p := project.NewID()
	owner := projectScope(p, access.ProjectRoleOwner)
	own, _ := property.CreateForProject(owner, name(t, "見積もり"), property.TypeNumber, nil)
	if _, err := own.UpdateShared(scopeOf(access.RoleAdmin), own.Name, nil, false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("UpdateShared on project-only: got %v, want ErrNotFound", err)
	}
	if _, err := own.UpdateInProject(projectScope(project.NewID(), access.ProjectRoleOwner), own.Name, nil, false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("UpdateInProject from another project: got %v, want ErrNotFound", err)
	}
	shared := sharedSelect(t)
	if _, err := shared.UpdateInProject(owner, shared.Name, nil, false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("UpdateInProject on shared: got %v, want ErrNotFound", err)
	}
	otherWS := access.GrantWorkspace(uuid.UUID(workspace.NewID()), user.NewID().Principal(), access.RoleAdmin)
	if _, err := shared.UpdateShared(otherWS, shared.Name, nil, false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("UpdateShared from another workspace: got %v, want ErrNotFound", err)
	}
}

func TestUsableIn(t *testing.T) {
	p := project.NewID()
	shared := sharedSelect(t)
	own, _ := property.CreateForProject(projectScope(p, access.ProjectRoleOwner), name(t, "見積もり"), property.TypeNumber, nil)
	archived := shared
	archived.Archived = true
	ownArchived := own
	ownArchived.Archived = true
	cases := []struct {
		name     string
		d        property.Definition
		project  project.ID
		selected bool
		want     bool
	}{
		{"選択された共通の定義", shared, p, true, true},
		{"選択されていない共通の定義", shared, p, false, false},
		{"アーカイブ済みの共通の定義", archived, p, true, false},
		{"そのプロジェクトの専用の定義", own, p, false, true},
		{"別のプロジェクトの専用の定義", own, project.NewID(), true, false},
		{"アーカイブ済みの専用の定義", ownArchived, p, false, false},
	}
	for _, c := range cases {
		if got := c.d.UsableIn(c.project, c.selected); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// 共通の定義の並べ替えは、すべての共通の定義のちょうど並べ替えでなければ ErrValidation。
func TestReorderShared(t *testing.T) {
	admin := scopeOf(access.RoleAdmin)
	a, _ := property.CreateShared(admin, name(t, "A"), property.TypeText, nil)
	b, _ := property.CreateShared(admin, name(t, "B"), property.TypeText, nil)
	defs := []property.Definition{a, b}
	got, err := property.ReorderShared(admin, defs, []property.ID{b.ID, a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ID != b.ID || got[0].Position != 0 || got[1].ID != a.ID || got[1].Position != 1 {
		t.Errorf("reordered: %+v", got)
	}
	for _, ids := range [][]property.ID{{a.ID}, {a.ID, a.ID}, {a.ID, property.NewID()}} {
		if _, err := property.ReorderShared(admin, defs, ids); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ids %v: got %v, want ErrValidation", ids, err)
		}
	}
	if _, err := property.ReorderShared(scopeOf(access.RoleMember), defs, []property.ID{b.ID, a.ID}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("by member: got %v, want ErrForbidden", err)
	}
}

// 専用の定義の並べ替えはオーナー相当だけで、そのプロジェクトのすべての専用の定義のちょうど並べ替えでなければ
// ErrValidation。共通の定義・別のプロジェクトの専用の定義が混ざれば ErrNotFound。
func TestReorderInProject(t *testing.T) {
	p := project.NewID()
	owner := projectScope(p, access.ProjectRoleOwner)
	a, _ := property.CreateForProject(owner, name(t, "A"), property.TypeText, nil)
	b, _ := property.CreateForProject(owner, name(t, "B"), property.TypeText, nil)
	defs := []property.Definition{a, b}
	got, err := property.ReorderInProject(owner, defs, []property.ID{b.ID, a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ID != b.ID || got[0].Position != 0 || got[1].ID != a.ID || got[1].Position != 1 {
		t.Errorf("reordered: %+v", got)
	}
	for _, ids := range [][]property.ID{{a.ID}, {a.ID, a.ID}, {a.ID, property.NewID()}} {
		if _, err := property.ReorderInProject(owner, defs, ids); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ids %v: got %v, want ErrValidation", ids, err)
		}
	}
	if _, err := property.ReorderInProject(projectScope(p, access.ProjectRoleParticipant), defs, []property.ID{b.ID, a.ID}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("by participant: got %v, want ErrForbidden", err)
	}
	other := projectScope(project.NewID(), access.ProjectRoleOwner)
	if _, err := property.ReorderInProject(other, defs, []property.ID{b.ID, a.ID}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project: got %v, want ErrNotFound", err)
	}
	shared := sharedSelect(t)
	if _, err := property.ReorderInProject(owner, []property.Definition{shared}, []property.ID{shared.ID}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("shared: got %v, want ErrNotFound", err)
	}
}

// プロジェクトで使う共通の定義の選択はオーナー相当だけ。共通の定義でないものは unknown property。
func TestSelect(t *testing.T) {
	p := project.NewID()
	owner := projectScope(p, access.ProjectRoleOwner)
	a, b := sharedSelect(t), sharedSelect(t)
	got, err := property.Select(owner, []property.Definition{a, b}, []property.ID{b.ID, a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("selected: %v", got)
	}
	if _, err := property.Select(projectScope(p, access.ProjectRoleParticipant), []property.Definition{a}, []property.ID{a.ID}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("by participant: got %v, want ErrForbidden", err)
	}
	own, _ := property.CreateForProject(owner, name(t, "見積もり"), property.TypeNumber, nil)
	if _, err := property.Select(owner, []property.Definition{own}, []property.ID{own.ID}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("project-only: got %v, want ErrValidation", err)
	}
	if _, err := property.Select(owner, []property.Definition{a}, []property.ID{property.NewID()}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("missing: got %v, want ErrValidation", err)
	}
}

func TestCheckDefinitionCount(t *testing.T) {
	for label, check := range map[string]func(int) error{"shared": property.CheckSharedCount, "project": property.CheckProjectCount} {
		if err := check(property.MaxPerLayer - 1); err != nil {
			t.Errorf("%s: 上限ちょうどになる作成: %v", label, err)
		}
		if err := check(property.MaxPerLayer); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: 上限を超える作成: got %v, want ErrValidation", label, err)
		}
	}
	// web の limitMessage.ts がこの文言を見ている。
	for want, err := range map[string]error{
		"at most 100 shared properties":  property.CheckSharedCount(property.MaxPerLayer),
		"at most 100 project properties": property.CheckProjectCount(property.MaxPerLayer),
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("文言 %q: %v", want, err)
		}
	}
}

func TestOptionLimit(t *testing.T) {
	admin := scopeOf(access.RoleAdmin)
	in := make([]property.OptionInput, 0, property.MaxOptions+1)
	for range property.MaxOptions + 1 {
		in = append(in, newOption(t, "A"))
	}
	// 文言は web の limitMessage.ts が見ている。
	_, err := property.CreateShared(admin, name(t, "優先度"), property.TypeMultiSelect, in)
	if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "at most 100 options") {
		t.Errorf("上限を超える作成: got %v, want ErrValidation", err)
	}
	d, err := property.CreateShared(admin, name(t, "優先度"), property.TypeMultiSelect, in[:property.MaxOptions])
	if err != nil {
		t.Fatalf("上限ちょうどの作成: %v", err)
	}
	keepAll := func(d property.Definition) []property.OptionInput {
		out := make([]property.OptionInput, 0, len(d.Options))
		for _, o := range d.Options {
			out = append(out, keep(o))
		}
		return out
	}
	if _, err := d.UpdateShared(admin, d.Name, append(keepAll(d), newOption(t, "B")), false); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("上限を超える追加: got %v, want ErrValidation", err)
	}

	// 上限を置く前のデータで超えている定義は、増やさなければ変えられる。
	d.Options = append(d.Options, property.Option{ID: property.NewOptionID(), Name: name(t, "C"), Color: red(t)})
	if _, err := d.UpdateShared(admin, name(t, "改名"), keepAll(d), true); err != nil {
		t.Errorf("超えた定義の、増やさない更新: %v", err)
	}
	if _, err := d.UpdateShared(admin, d.Name, append(keepAll(d), newOption(t, "B")), false); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("超えた定義への追加: got %v, want ErrValidation", err)
	}
}
