package db_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

func saveUser(t *testing.T, repo *db.UserRepository, sub, name string, admin bool) user.User {
	t.Helper()
	u := newUser(t, sub, name, "", false)
	if admin {
		u = u.GrantSystemAdmin()
	}
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func createWorkspace(t *testing.T, repo *db.WorkspaceRepository, creator user.User, name string) workspace.Workspace {
	t.Helper()
	n, err := workspace.NewName(name)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Create(creator, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	return ws
}

func memberOf(u user.User, role access.WorkspaceRole) workspace.Member {
	return workspace.Member{Principal: u.ID.Principal(), DisplayName: u.Profile.DisplayName, Role: role}
}

func TestWorkspaceRepository_ListByPrincipal(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	repo := db.NewWorkspaceRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	bob := saveUser(t, users, "b", "Bob", true)
	mine := createWorkspace(t, repo, alice, "A の")
	createWorkspace(t, repo, bob, "B の")

	got, err := repo.ListByPrincipal(ctx, alice.ID.Principal())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != mine.ID || got[0].Name != mine.Name {
		t.Fatalf("got %+v, want only %+v", got, mine)
	}
	if !slices.Equal(got[0].Members, []workspace.Member{memberOf(alice, access.RoleAdmin)}) {
		t.Errorf("members = %+v", got[0].Members)
	}

	none, err := repo.ListByPrincipal(ctx, principal.Principal{Kind: principal.KindUser, ID: uuid.New()})
	if err != nil || none == nil || len(none) != 0 {
		t.Errorf("stranger: got %+v, %v; want empty", none, err)
	}
}

func TestWorkspaceRepository_FindMembership_NotMember(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	repo := db.NewWorkspaceRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	bob := saveUser(t, users, "b", "Bob", false)
	ws := createWorkspace(t, repo, alice, "開発")

	if _, err := repo.FindMembership(ctx, ws.ID, bob.ID.Principal()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("non member: err = %v, want ErrNotFound", err)
	}
	if _, err := repo.FindMembership(ctx, workspace.NewID(), alice.ID.Principal()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown workspace: err = %v, want ErrNotFound", err)
	}
	role, err := repo.FindMembership(ctx, ws.ID, alice.ID.Principal())
	if err != nil || !role.IsAdmin() {
		t.Errorf("member: role = %s, %v", role, err)
	}
}

// Save は名前・説明を更新し、メンバーの追加・ロール変更・削除を反映する。
func TestWorkspaceRepository_SaveRoundTrip(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	repo := db.NewWorkspaceRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	bob := saveUser(t, users, "b", "Bob", false)
	carol := saveUser(t, users, "c", "Carol", false)
	ws := createWorkspace(t, repo, alice, "開発")

	ws.Name, _ = workspace.NewName("運用")
	ws.Description, _ = workspace.NewDescription("説明")
	ws.Members = []workspace.Member{memberOf(alice, access.RoleAdmin), memberOf(bob, access.RoleMember), memberOf(carol, access.RoleMember)}
	if err := repo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	ws.Members = []workspace.Member{memberOf(alice, access.RoleAdmin), memberOf(carol, access.RoleAdmin)}
	if err := repo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}

	got, err := repo.FindByIDForUpdate(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name.String() != "運用" || got.Description.String() != "説明" {
		t.Errorf("name/description = %q/%q", got.Name.String(), got.Description.String())
	}
	if !slices.Equal(got.Members, ws.Members) {
		t.Errorf("members = %+v, want %+v", got.Members, ws.Members)
	}

	missing := ws
	missing.ID = workspace.NewID()
	if err := repo.Save(ctx, missing); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("save unknown workspace: err = %v, want ErrNotFound", err)
	}
}
