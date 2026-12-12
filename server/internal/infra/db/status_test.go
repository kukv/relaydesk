package db_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// seedStatuses は A・B の 2 つのワークスペースを作り、それぞれに既定のステータスを入れる。
func seedStatuses(t *testing.T) (repo *db.StatusRepository, a, b access.WorkspaceScope) {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo = db.NewStatusRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	wsA, wsB := createWorkspace(t, wsRepo, alice, "A"), createWorkspace(t, wsRepo, alice, "B")
	for _, ws := range [...]status.Set{status.Defaults(wsA.ID), status.Defaults(wsB.ID)} {
		if err := repo.InsertDefaults(ctx, ws); err != nil {
			t.Fatal(err)
		}
	}
	return repo, adminScope(wsA, alice), adminScope(wsB, alice)
}

func loadSet(t *testing.T, repo *db.StatusRepository, scope access.WorkspaceScope) status.Set {
	t.Helper()
	set, err := repo.LoadSet(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func TestStatusRepository_NameUniquePerWorkspace(t *testing.T) {
	ctx := context.Background()
	repo, a, b := seedStatuses(t)
	n, _ := status.NewName("保留")
	c, _ := color.New("#000000")

	// 集約の検査を通さずに、同じワークスペースに同名を足す・付け替えると保存先が ErrConflict にする。
	set := loadSet(t, repo, a)
	dup := set.Statuses[2]
	dup.ID, dup.Position = status.NewID(), len(set.Statuses)
	set.Statuses = append(set.Statuses, dup)
	if err := repo.SaveSet(ctx, a, set); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("insert same name: got %v, want ErrConflict", err)
	}
	set = loadSet(t, repo, a)
	set.Statuses[1].Name = set.Statuses[0].Name
	if err := repo.SaveSet(ctx, a, set); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("rename to same name: got %v, want ErrConflict", err)
	}

	// 別のワークスペースなら同名でよい(既定のステータスがすでに同名で入っている)。
	for _, scope := range []access.WorkspaceScope{a, b} {
		set, _, err := loadSet(t, repo, scope).Add(scope, n, c, status.CategoryInProgress, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.SaveSet(ctx, scope, set); err != nil {
			t.Errorf("same name in another workspace: %v", err)
		}
	}
}

// 追加・変更・削除・並べ替えが差分で保存され、並び順どおりに読み戻せる。別のワークスペースは変わらない。
func TestStatusRepository_SaveSetRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo, a, b := seedStatuses(t)
	beforeB := loadSet(t, repo, b)
	n, _ := status.NewName("保留")
	renamed, _ := status.NewName("やること")
	c, _ := color.New("#ABCDEF")

	set := loadSet(t, repo, a)
	set, added, err := set.Add(a, n, c, status.CategoryInProgress, false)
	if err != nil {
		t.Fatal(err)
	}
	todo := set.Statuses[1]
	if set, err = set.Update(a, todo.ID, renamed, c, false); err != nil {
		t.Fatal(err)
	}
	if set, err = set.Remove(a, set.DefaultOf(status.CategoryCanceled).ID, false); err != nil {
		t.Fatal(err)
	}
	ids := make([]status.ID, 0, len(set.Statuses))
	for _, s := range slices.Backward(set.Statuses) {
		ids = append(ids, s.ID)
	}
	if set, err = set.Reorder(a, ids); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveSet(ctx, a, set); err != nil {
		t.Fatal(err)
	}

	got := loadSet(t, repo, a)
	if !slices.Equal(got.Statuses, set.Statuses) {
		t.Errorf("round trip:\n got  %+v\n want %+v", got.Statuses, set.Statuses)
	}
	if got.Statuses[0].ID != added.ID || got.DefaultOf(status.CategoryNotStarted).Name.String() != "やること" {
		t.Errorf("order or update lost: %+v", got.Statuses)
	}
	if after := loadSet(t, repo, b); !slices.Equal(after.Statuses, beforeB.Statuses) {
		t.Errorf("B changed: %+v", after.Statuses)
	}
	// 別のワークスペースのステータスを含む集合はスコープで拒む。
	if err := repo.SaveSet(ctx, a, beforeB); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("foreign set: got %v, want ErrNotFound", err)
	}
}

// 本文で参照するステータスは、無い・別のワークスペースのものなら ErrValidation(404 にしない)。
func TestStatusRepository_FindShared(t *testing.T) {
	ctx := context.Background()
	repo, a, b := seedStatuses(t)
	own := loadSet(t, repo, a).Statuses[2]
	err := db.Tx{DB: repo.DB}.InTx(ctx, func(ctx context.Context) error {
		got, err := repo.FindShared(ctx, a, own.ID)
		if err != nil || got != own {
			t.Errorf("own: %+v, %v", got, err)
		}
		for name, id := range map[string]status.ID{"other workspace": loadSet(t, repo, b).Statuses[2].ID, "unknown": status.NewID()} {
			if _, err := repo.FindShared(ctx, a, id); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("%s: got %v, want ErrValidation", name, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
