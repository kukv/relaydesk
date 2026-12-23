package db_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// seedProperties は A・B の 2 つのワークスペースを作る。プロジェクトの行は作らない(定義の表は外部キーを持たない)。
func seedProperties(t *testing.T) (repo *db.PropertyRepository, a, b access.WorkspaceScope) {
	t.Helper()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	wsA, wsB := createWorkspace(t, wsRepo, alice, "A"), createWorkspace(t, wsRepo, alice, "B")
	return db.NewPropertyRepository(gdb), adminScope(wsA, alice), adminScope(wsB, alice)
}

func projectIn(scope access.WorkspaceScope) access.ProjectScope {
	return access.GrantProject(scope, uuid.UUID(project.NewID()), access.ProjectRoleOwner)
}

func propName(t *testing.T, raw string) property.Name {
	t.Helper()
	n, err := property.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func createShared(t *testing.T, repo *db.PropertyRepository, scope access.WorkspaceScope, raw string, typ property.Type, opts ...string) property.Definition {
	t.Helper()
	d, err := property.CreateShared(scope, propName(t, raw), typ, optionInputs(t, opts))
	if err != nil {
		t.Fatal(err)
	}
	if d, err = repo.Create(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func createProjectOnly(t *testing.T, repo *db.PropertyRepository, ps access.ProjectScope, raw string) property.Definition {
	t.Helper()
	d, err := property.CreateForProject(ps, propName(t, raw), property.TypeNumber, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = repo.Create(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func optionInputs(t *testing.T, names []string) []property.OptionInput {
	t.Helper()
	c, _ := color.New("#112233")
	out := make([]property.OptionInput, 0, len(names))
	for _, n := range names {
		out = append(out, property.OptionInput{Name: propName(t, n), Color: c})
	}
	return out
}

// 共通の定義どうしは同名にできない。専用の定義はプロジェクトが違えば同名でよく、共通の定義と同名でもよい。
func TestPropertyRepository_NameUnique(t *testing.T) {
	ctx := context.Background()
	repo, a, b := seedProperties(t)
	first := createShared(t, repo, a, "見積もり", property.TypeNumber)
	other := createShared(t, repo, a, "メモ", property.TypeText)
	createShared(t, repo, b, "見積もり", property.TypeNumber) // 別のワークスペースなら同名でよい

	dup, _ := property.CreateShared(a, propName(t, "見積もり"), property.TypeText, nil)
	if _, err := repo.Create(ctx, dup); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("create same shared name: got %v, want ErrConflict", err)
	}
	other.Name = first.Name
	if err := repo.Save(ctx, a, other); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("rename to same shared name: got %v, want ErrConflict", err)
	}

	p, q := projectIn(a), projectIn(a)
	createProjectOnly(t, repo, p, "見積もり") // 共通の定義と同名でよい
	createProjectOnly(t, repo, q, "見積もり") // 別のプロジェクトなら同名でよい
	dupOwn, _ := property.CreateForProject(p, propName(t, "見積もり"), property.TypeText, nil)
	if _, err := repo.Create(ctx, dupOwn); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("create same project-only name: got %v, want ErrConflict", err)
	}
}

// 選択肢は JSONB に入り、作成・保存・読み直しで順番・色・アーカイブが保たれる。並び順はそれぞれの範囲の末尾になる。
func TestPropertyRepository_SaveRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo, a, _ := seedProperties(t)
	d := createShared(t, repo, a, "優先度", property.TypeSingleSelect, "高", "低")
	text := createShared(t, repo, a, "メモ", property.TypeText)
	own := createProjectOnly(t, repo, projectIn(a), "見積もり")
	if d.Position != 0 || text.Position != 1 || own.Position != 0 {
		t.Errorf("positions: %d %d %d", d.Position, text.Position, own.Position)
	}

	got, err := repo.FindSharedForUpdate(ctx, a, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Options, d.Options) || got.Type != property.TypeSingleSelect || got.ProjectOnly {
		t.Errorf("read back: %+v, want %+v", got, d)
	}
	textBack, err := repo.FindSharedForUpdate(ctx, a, text.ID)
	if err != nil || textBack.Options == nil || len(textBack.Options) != 0 {
		t.Errorf("text options: %#v, %v", textBack.Options, err)
	}

	c, _ := color.New("#abcdef")
	in := []property.OptionInput{
		{ID: d.Options[1].ID, HasID: true, Name: d.Options[1].Name, Color: c, Archived: true},
		{ID: d.Options[0].ID, HasID: true, Name: d.Options[0].Name, Color: d.Options[0].Color},
		{Name: propName(t, "中"), Color: c},
	}
	updated, err := d.UpdateShared(a, propName(t, "重要度"), in, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, a, updated); err != nil {
		t.Fatal(err)
	}
	list, err := repo.ListShared(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != d.ID || list[0].Name.String() != "重要度" || !list[0].Archived || !slices.Equal(list[0].Options, updated.Options) {
		t.Errorf("list after save: %+v", list)
	}
}

// 共通の経路は共通の定義だけ、プロジェクトの経路はそのプロジェクトの専用の定義だけを読む。範囲の外は ErrNotFound。
func TestPropertyRepository_ScopedReads(t *testing.T) {
	ctx := context.Background()
	repo, a, b := seedProperties(t)
	shared := createShared(t, repo, a, "メモ", property.TypeText)
	p, q := projectIn(a), projectIn(a)
	own := createProjectOnly(t, repo, p, "見積もり")

	if _, err := repo.FindSharedForUpdate(ctx, a, own.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("shared route, project-only id: got %v, want ErrNotFound", err)
	}
	if _, err := repo.FindSharedForUpdate(ctx, b, shared.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("shared route, other workspace: got %v, want ErrNotFound", err)
	}
	if _, err := repo.FindProjectForUpdate(ctx, q, own.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("project route, other project: got %v, want ErrNotFound", err)
	}
	if _, err := repo.FindProjectForUpdate(ctx, p, shared.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("project route, shared id: got %v, want ErrNotFound", err)
	}
	if _, err := repo.FindProjectForUpdate(ctx, p, own.ID); err != nil {
		t.Errorf("project route: %v", err)
	}
	list, err := repo.ListShared(ctx, a)
	if err != nil || len(list) != 1 || list[0].ID != shared.ID {
		t.Errorf("ListShared: %+v, %v", list, err)
	}
	if _, err := repo.FindSharedDefinitions(ctx, a, []property.ID{shared.ID, own.ID}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("FindSharedDefinitions with project-only: got %v, want ErrValidation", err)
	}
	if _, err := repo.FindSharedDefinitions(ctx, b, []property.ID{shared.ID}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("FindSharedDefinitions other workspace: got %v, want ErrValidation", err)
	}
}

// ListProjectForUpdate はそのプロジェクトの専用の定義だけを並び順に返す(共通の定義・別のプロジェクトのものを含めない)。
func TestPropertyRepository_ListProjectForUpdate(t *testing.T) {
	ctx := context.Background()
	repo, a, _ := seedProperties(t)
	createShared(t, repo, a, "メモ", property.TypeText)
	p, q := projectIn(a), projectIn(a)
	x, y := createProjectOnly(t, repo, p, "X"), createProjectOnly(t, repo, p, "Y")
	createProjectOnly(t, repo, q, "Z")
	y.Position, x.Position = 0, 1
	for _, d := range []property.Definition{x, y} {
		if err := repo.Save(ctx, a, d); err != nil {
			t.Fatal(err)
		}
	}
	list, err := repo.ListProjectForUpdate(ctx, p)
	if err != nil || len(list) != 2 || list[0].ID != y.ID || list[1].ID != x.ID {
		t.Errorf("ListProjectForUpdate: %+v, %v", list, err)
	}
}

// 選択すると ListForProject で Selected になり、FindSharedMany で使える。外すと unknown property。
// 選択していない・アーカイブ済み・別のプロジェクトの専用・別のワークスペース・無い定義はすべて ErrValidation。
func TestPropertyRepository_Selection(t *testing.T) {
	ctx := context.Background()
	repo, a, b := seedProperties(t)
	x := createShared(t, repo, a, "X", property.TypeText)
	y := createShared(t, repo, a, "Y", property.TypeText)
	archived := createShared(t, repo, a, "Z", property.TypeText)
	otherWS := createShared(t, repo, b, "X", property.TypeText)
	p, q := projectIn(a), projectIn(a)
	own := createProjectOnly(t, repo, p, "見積もり")
	foreign := createProjectOnly(t, repo, q, "見積もり")
	archived.Archived = true
	if err := repo.Save(ctx, a, archived); err != nil {
		t.Fatal(err)
	}

	if err := repo.SaveSelection(ctx, p, []property.ID{x.ID, archived.ID}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindSharedMany(ctx, p, []property.ID{own.ID, x.ID, x.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("FindSharedMany: %+v", got)
	}
	for name, id := range map[string]property.ID{
		"unselected": y.ID, "archived": archived.ID, "other project": foreign.ID, "other workspace": otherWS.ID, "missing": property.NewID(),
	} {
		if _, err := repo.FindSharedMany(ctx, p, []property.ID{x.ID, id}); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("FindSharedMany %s: got %v, want ErrValidation", name, err)
		}
	}

	// 複製用は使えるかを問わない(選択していない・アーカイブ済み・別のプロジェクトの専用も読める。移したタスクが
	// 持ち続ける値のため)が、別のワークスペース・無い定義は ErrValidation。
	if got, err := repo.FindSharedManyForClone(ctx, p, []property.ID{y.ID, archived.ID, own.ID, foreign.ID, y.ID}); err != nil || len(got) != 4 {
		t.Errorf("FindSharedManyForClone: %+v, %v", got, err)
	}
	for name, id := range map[string]property.ID{
		"other workspace": otherWS.ID, "missing": property.NewID(),
	} {
		if _, err := repo.FindSharedManyForClone(ctx, p, []property.ID{x.ID, id}); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("FindSharedManyForClone %s: got %v, want ErrValidation", name, err)
		}
	}

	if err := repo.SaveSelection(ctx, p, []property.ID{y.ID, archived.ID}); err != nil {
		t.Fatal(err)
	}
	sel, err := repo.Selected(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(sel, func(l, r property.ID) int { return slices.Compare(l[:], r[:]) })
	want := []property.ID{y.ID, archived.ID}
	slices.SortFunc(want, func(l, r property.ID) int { return slices.Compare(l[:], r[:]) })
	if !slices.Equal(sel, want) {
		t.Errorf("Selected = %v, want %v", sel, want)
	}
	if _, err := repo.FindSharedMany(ctx, p, []property.ID{x.ID}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("FindSharedMany after deselect: got %v, want ErrValidation", err)
	}

	list, err := repo.ListForProject(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	var ids []property.ID
	selected := map[property.ID]bool{}
	for _, pp := range list {
		ids = append(ids, pp.Definition.ID)
		selected[pp.Definition.ID] = pp.Selected
	}
	if !slices.Equal(ids, []property.ID{x.ID, y.ID, archived.ID, own.ID}) {
		t.Errorf("ListForProject order: %v", ids)
	}
	if selected[x.ID] || !selected[y.ID] || !selected[archived.ID] || selected[own.ID] {
		t.Errorf("ListForProject selected: %v", selected)
	}
	if other, err := repo.Selected(ctx, q); err != nil || len(other) != 0 {
		t.Errorf("other project selected: %v, %v", other, err)
	}
}

// 上限を置く前のデータで定義と選択肢が上限を超えていても、一覧は失敗せず全件を返す。
func TestPropertyRepository_ListOverLimit(t *testing.T) {
	ctx := context.Background()
	repo, a, _ := seedProperties(t)
	over := createShared(t, repo, a, "選択", property.TypeSingleSelect)
	c, _ := color.New("#112233")
	for i := range property.MaxOptions + 1 {
		over.Options = append(over.Options, property.Option{ID: property.NewOptionID(), Name: propName(t, strconv.Itoa(i)), Color: c})
	}
	if err := repo.Save(ctx, a, over); err != nil {
		t.Fatal(err)
	}
	ps := projectIn(a)
	for i := range property.MaxPerLayer {
		createShared(t, repo, a, strconv.Itoa(i), property.TypeText)
	}
	for i := range property.MaxPerLayer + 1 {
		createProjectOnly(t, repo, ps, strconv.Itoa(i))
	}
	list, err := repo.ListForProject(ctx, ps)
	if want := 2*property.MaxPerLayer + 2; err != nil || len(list) != want {
		t.Fatalf("ListForProject: %d 件(want %d), %v", len(list), want, err)
	}
	if n := len(list[0].Definition.Options); n != property.MaxOptions+1 {
		t.Errorf("options: %d", n)
	}
}
