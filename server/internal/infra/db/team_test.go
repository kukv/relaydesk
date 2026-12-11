package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

func createTeam(t *testing.T, repo *db.TeamRepository, scope access.WorkspaceScope, raw string) team.Team {
	t.Helper()
	tm, err := team.Create(scope, teamName(t, raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), tm); err != nil {
		t.Fatal(err)
	}
	return tm
}

func teamName(t *testing.T, raw string) team.Name {
	t.Helper()
	n, err := team.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTeamRepository_NameUniquePerWorkspace(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewTeamRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	a := adminScope(createWorkspace(t, wsRepo, alice, "A"), alice)
	b := adminScope(createWorkspace(t, wsRepo, alice, "B"), alice)

	createTeam(t, repo, a, "開発")
	dup, _ := team.Create(a, teamName(t, "開発"))
	if err := repo.Create(ctx, dup); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("same workspace: got %v, want ErrConflict", err)
	}
	createTeam(t, repo, b, "開発")

	// 名前の変更でも同名は ErrConflict。
	ops := createTeam(t, repo, a, "運用")
	renamed, err := ops.Rename(a, teamName(t, "開発"))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, a, renamed); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("rename: got %v, want ErrConflict", err)
	}
}

// 読み出しで表示名が埋まり、メンバーの追加・ロール変更・削除が保存される。
func TestTeamRepository_SaveAndFind(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewTeamRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	bob := saveUser(t, users, "b", "Bob", false)
	scope := adminScope(createWorkspace(t, wsRepo, alice, "A"), alice)
	tm := createTeam(t, repo, scope, "開発")
	createTeam(t, repo, scope, "運用")

	tm, _ = tm.PutMember(scope, true, bob.ID, access.TeamRoleMember)
	tm, _ = tm.Rename(scope, teamName(t, "開発2"))
	if err := repo.Save(ctx, scope, tm); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Find(ctx, scope, tm.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []team.Member{
		{UserID: alice.ID, DisplayName: alice.Profile.DisplayName, Role: access.TeamRoleAdmin},
		{UserID: bob.ID, DisplayName: bob.Profile.DisplayName, Role: access.TeamRoleMember},
	}
	if got.Name.String() != "開発2" || len(got.Members) != 2 || got.Members[0] != want[0] || got.Members[1] != want[1] {
		t.Fatalf("got %+v", got)
	}

	tm, _ = tm.PutMember(scope, true, bob.ID, access.TeamRoleAdmin)
	tm, _ = tm.RemoveMember(scope, alice.ID)
	if err := repo.Save(ctx, scope, tm); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.Find(ctx, scope, tm.ID)
	if len(got.Members) != 1 || got.Members[0].UserID != bob.ID || !got.Members[0].Role.CanManageMembers() {
		t.Errorf("after update: %+v", got.Members)
	}

	list, err := repo.List(ctx, scope)
	if err != nil || len(list) != 2 {
		t.Errorf("list: %+v, %v", list, err)
	}
	mine, err := repo.ListByMember(ctx, scope, bob.ID)
	if err != nil || len(mine) != 1 || mine[0].ID != tm.ID {
		t.Errorf("list by member: %+v, %v", mine, err)
	}
	none, err := repo.ListByMember(ctx, scope, user.NewID())
	if err != nil || none == nil || len(none) != 0 {
		t.Errorf("list by stranger: %+v, %v", none, err)
	}
}

// 別のワークスペースのスコープでは、B のチームを読めず、変えも消しもできない。
func TestTeamRepository_ScopedToWorkspace(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewTeamRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	bob := saveUser(t, users, "b", "Bob", true)
	a := adminScope(createWorkspace(t, wsRepo, alice, "A"), alice)
	b := adminScope(createWorkspace(t, wsRepo, bob, "B"), bob)
	bt := createTeam(t, repo, b, "B の")

	if _, err := repo.Find(ctx, a, bt.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Find: %v", err)
	}
	err := db.Tx{DB: gdb}.InTx(ctx, func(ctx context.Context) error {
		_, err := repo.FindForUpdate(ctx, a, bt.ID)
		return err
	})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindForUpdate: %v", err)
	}
	// Go 側の WorkspaceID の確認ではなく、SQL の workspace_id の条件で弾かれることを確かめる。
	changed := bt
	changed.WorkspaceID = workspace.ID(a.WorkspaceID())
	changed.Name = teamName(t, "乗っ取り")
	changed.Members = []team.Member{{UserID: alice.ID, Role: access.TeamRoleAdmin}}
	if err := repo.Save(ctx, a, changed); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Save: %v", err)
	}
	if err := repo.Delete(ctx, a, bt.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Delete: %v", err)
	}
	if list, _ := repo.List(ctx, a); len(list) != 0 {
		t.Errorf("List: %+v", list)
	}
	if list, _ := repo.ListByMember(ctx, a, bob.ID); len(list) != 0 {
		t.Errorf("ListByMember: %+v", list)
	}

	got, err := repo.Find(ctx, b, bt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name.String() != "B の" || len(got.Members) != 1 || got.Members[0].UserID != bob.ID {
		t.Errorf("B's team changed: %+v", got)
	}

	if err := repo.Delete(ctx, b, bt.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Find(ctx, b, bt.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
}

func TestTeamRepository_RemoveUserFromAll(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewTeamRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	bob := saveUser(t, users, "b", "Bob", false)
	wsA := createWorkspace(t, wsRepo, alice, "A")
	a := adminScope(wsA, alice)
	b := adminScope(createWorkspace(t, wsRepo, alice, "B"), alice)
	var teams []team.Team
	for _, x := range []struct {
		scope access.WorkspaceScope
		name  string
	}{{a, "1"}, {a, "2"}, {b, "1"}} {
		tm := createTeam(t, repo, x.scope, x.name)
		tm, _ = tm.PutMember(x.scope, true, bob.ID, access.TeamRoleMember)
		if err := repo.Save(ctx, x.scope, tm); err != nil {
			t.Fatal(err)
		}
		teams = append(teams, tm)
	}

	if err := repo.RemoveUserFromAll(ctx, wsA.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.ListByMember(ctx, a, bob.ID); len(got) != 0 {
		t.Errorf("still in A's teams: %+v", got)
	}
	if got, _ := repo.ListByMember(ctx, b, bob.ID); len(got) != 1 || got[0].ID != teams[2].ID {
		t.Errorf("B's team lost the member: %+v", got)
	}
	if got, _ := repo.ListByMember(ctx, a, alice.ID); len(got) != 2 {
		t.Errorf("other members removed: %+v", got)
	}
}

func TestTeamRepository_FindSharedMany(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewTeamRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	bob := saveUser(t, users, "b", "Bob", true)
	a := adminScope(createWorkspace(t, wsRepo, alice, "A"), alice)
	b := adminScope(createWorkspace(t, wsRepo, bob, "B"), bob)
	mine1, mine2 := createTeam(t, repo, a, "1"), createTeam(t, repo, a, "2")
	theirs := createTeam(t, repo, b, "3")

	err := db.Tx{DB: gdb}.InTx(ctx, func(ctx context.Context) error {
		got, err := repo.FindSharedMany(ctx, a, []team.ID{mine2.ID, mine1.ID, mine1.ID})
		if err != nil || len(got) != 2 || len(got[0].Members) != 1 {
			t.Errorf("own teams: %+v, %v", got, err)
		}
		if _, err := repo.FindSharedMany(ctx, a, []team.ID{mine1.ID, theirs.ID}); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("other workspace: got %v, want ErrValidation", err)
		}
		if _, err := repo.FindSharedMany(ctx, a, []team.ID{team.NewID()}); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("missing: got %v, want ErrValidation", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
