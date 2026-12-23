package db_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// seedLabels は A・B の 2 つのワークスペースを作る。
func seedLabels(t *testing.T) (repo *db.LabelRepository, a, b access.WorkspaceScope) {
	t.Helper()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo = db.NewLabelRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	wsA, wsB := createWorkspace(t, wsRepo, alice, "A"), createWorkspace(t, wsRepo, alice, "B")
	return repo, adminScope(wsA, alice), adminScope(wsB, alice)
}

func newLabel(t *testing.T, repo *db.LabelRepository, scope access.WorkspaceScope, raw string) label.Label {
	t.Helper()
	n, err := label.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := color.New("#112233")
	l, err := label.Create(scope, n, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLabelRepository_NameUniquePerWorkspace(t *testing.T) {
	ctx := context.Background()
	repo, a, b := seedLabels(t)
	first := newLabel(t, repo, a, "バグ")
	other := newLabel(t, repo, a, "機能")
	newLabel(t, repo, b, "バグ") // 別のワークスペースなら同名でよい

	n, _ := label.NewName("バグ")
	c, _ := color.New("#000000")
	dup, _ := label.Create(a, n, c)
	if err := repo.Create(ctx, dup); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("create same name: got %v, want ErrConflict", err)
	}
	other.Name = first.Name
	if err := repo.Save(ctx, a, other); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("rename to same name: got %v, want ErrConflict", err)
	}
}

func TestLabelRepository_ScopedToWorkspace(t *testing.T) {
	ctx := context.Background()
	repo, a, b := seedLabels(t)
	inB := newLabel(t, repo, b, "B のラベル")

	if _, err := repo.FindForUpdate(ctx, a, inB.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindForUpdate: got %v, want ErrNotFound", err)
	}
	if err := repo.Save(ctx, a, inB); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Save: got %v, want ErrNotFound", err)
	}
	if err := repo.Delete(ctx, a, inB.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Delete: got %v, want ErrNotFound", err)
	}
	if list, err := repo.List(ctx, b); err != nil || len(list) != 1 || list[0].ID != inB.ID {
		t.Errorf("B's labels changed: %+v, %v", list, err)
	}
	if list, err := repo.List(ctx, a); err != nil || len(list) != 0 {
		t.Errorf("A's labels: %+v, %v", list, err)
	}
}

func TestLabelRepository_FindSharedMany_OtherWorkspace(t *testing.T) {
	ctx := context.Background()
	repo, a, b := seedLabels(t)
	mine1, mine2 := newLabel(t, repo, a, "1"), newLabel(t, repo, a, "2")
	theirs := newLabel(t, repo, b, "3")

	err := db.Tx{DB: repo.DB}.InTx(ctx, func(ctx context.Context) error {
		got, err := repo.FindSharedMany(ctx, a, []label.ID{mine2.ID, mine1.ID, mine1.ID})
		if err != nil || len(got) != 2 {
			t.Errorf("own labels: %+v, %v", got, err)
		}
		if _, err := repo.FindSharedMany(ctx, a, []label.ID{mine1.ID, theirs.ID}); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("other workspace: got %v, want ErrValidation", err)
		}
		if _, err := repo.FindSharedMany(ctx, a, []label.ID{mine1.ID, label.NewID()}); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("missing: got %v, want ErrValidation", err)
		}
		if got, err := repo.FindSharedMany(ctx, a, nil); err != nil || len(got) != 0 {
			t.Errorf("empty: %+v, %v", got, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLabelRepository_ListOrderedByName(t *testing.T) {
	repo, a, _ := seedLabels(t)
	for _, n := range []string{"c", "a", "b"} {
		newLabel(t, repo, a, n)
	}
	list, err := repo.List(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range list {
		names = append(names, l.Name.String())
	}
	if !slices.Equal(names, []string{"a", "b", "c"}) {
		t.Errorf("names = %v", names)
	}
}

// 上限を置く前のデータで件数が上限を超えていても、一覧は失敗せず全件を返す。
func TestLabelRepository_ListOverLimit(t *testing.T) {
	repo, a, _ := seedLabels(t)
	for i := range label.MaxPerWorkspace + 1 {
		newLabel(t, repo, a, strconv.Itoa(i))
	}
	list, err := repo.List(context.Background(), a)
	if err != nil || len(list) != label.MaxPerWorkspace+1 {
		t.Errorf("List: %d 件, %v", len(list), err)
	}
}
