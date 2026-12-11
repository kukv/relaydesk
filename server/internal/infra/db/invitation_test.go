package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// Postgres はマイクロ秒までしか持たないので、比較できるよう丸めておく。
var invNow = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

func adminScope(ws workspace.Workspace, admin user.User) access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(ws.ID), admin.ID.Principal(), access.RoleAdmin)
}

func invite(t *testing.T, repo *db.WorkspaceRepository, ws workspace.Workspace, admin user.User, email string) workspace.Invitation {
	t.Helper()
	e, err := user.NewEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := ws.Invite(adminScope(ws, admin), e, workspace.InviteeState{}, invNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateInvitation(context.Background(), inv); err != nil {
		t.Fatal(err)
	}
	return inv
}

func TestHasPendingInvitation_CaseInsensitive(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewWorkspaceRepository(gdb)
	admin := saveUser(t, db.NewUserRepository(gdb), "a", "Admin", true)
	ws := createWorkspace(t, repo, admin, "A")
	invite(t, repo, ws, admin, "Alice@x.com")

	lower, _ := user.NewEmail("alice@x.com")
	got, err := repo.HasPendingInvitation(ctx, ws.ID, lower)
	if err != nil || !got {
		t.Errorf("got %v, %v; want true", got, err)
	}
	other, _ := user.NewEmail("bob@x.com")
	if got, err := repo.HasPendingInvitation(ctx, ws.ID, other); err != nil || got {
		t.Errorf("other email: got %v, %v; want false", got, err)
	}
}

// 同じワークスペース・同じメールアドレス宛ての未処理の招待は 1 件だけ(部分一意インデックス)。処理済みになれば改めて作れる。
func TestCreateInvitation_UniquePending(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewWorkspaceRepository(gdb)
	admin := saveUser(t, db.NewUserRepository(gdb), "a", "Admin", true)
	ws := createWorkspace(t, repo, admin, "A")
	first := invite(t, repo, ws, admin, "alice@x.com")

	dup := first
	dup.ID = workspace.NewInvitationID()
	if err := repo.CreateInvitation(ctx, dup); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate pending: err = %v, want ErrConflict", err)
	}
	revoked, err := first.Revoke(adminScope(ws, admin))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveInvitation(ctx, revoked); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateInvitation(ctx, dup); err != nil {
		t.Errorf("after revoke: %v", err)
	}
	// 別のワークスペースなら同じメールアドレスでも作れる。
	other := createWorkspace(t, repo, admin, "B")
	invite(t, repo, other, admin, "alice@x.com")
}

func TestFindInvitationForUpdate_ScopedToWorkspace(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewWorkspaceRepository(gdb)
	admin := saveUser(t, db.NewUserRepository(gdb), "a", "Admin", true)
	a := createWorkspace(t, repo, admin, "A")
	b := createWorkspace(t, repo, admin, "B")
	invB := invite(t, repo, b, admin, "alice@x.com")

	err := db.Tx{DB: gdb}.InTx(ctx, func(ctx context.Context) error {
		if _, err := repo.FindInvitationForUpdate(ctx, adminScope(a, admin), invB.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("other workspace: err = %v, want ErrNotFound", err)
		}
		got, err := repo.FindInvitationForUpdate(ctx, adminScope(b, admin), invB.ID)
		if err != nil || got != invB {
			t.Errorf("own workspace: got %+v, %v; want %+v", got, err, invB)
		}
		if _, err := repo.FindInvitationForInviteeForUpdate(ctx, workspace.NewInvitationID()); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("unknown: err = %v, want ErrNotFound", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveInvitation(ctx, workspace.Invitation{ID: workspace.NewInvitationID(), Status: workspace.InvitationRevoked}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("save unknown: err = %v, want ErrNotFound", err)
	}
}

func TestListInvitations(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewWorkspaceRepository(gdb)
	admin := saveUser(t, db.NewUserRepository(gdb), "a", "Admin", true)
	a := createWorkspace(t, repo, admin, "A")
	b := createWorkspace(t, repo, admin, "B")
	first := invite(t, repo, a, admin, "alice@x.com")
	second := invite(t, repo, a, admin, "bob@x.com")
	onB := invite(t, repo, b, admin, "alice@x.com")
	revoked, _ := second.Revoke(adminScope(a, admin))
	if err := repo.SaveInvitation(ctx, revoked); err != nil {
		t.Fatal(err)
	}

	got, err := repo.ListInvitations(ctx, adminScope(a, admin))
	if err != nil || len(got) != 2 || got[0] != first || got[1] != revoked {
		t.Errorf("list A: %+v, %v", got, err)
	}
	empty := createWorkspace(t, repo, admin, "C")
	if got, err := repo.ListInvitations(ctx, adminScope(empty, admin)); err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty: %+v, %v", got, err)
	}

	alice, _ := user.NewEmail("alice@x.com")
	mine, err := repo.ListPendingInvitationsFor(ctx, alice)
	if err != nil || len(mine) != 2 || mine[0].Invitation != first || mine[0].WorkspaceName != a.Name ||
		mine[1].Invitation != onB || mine[1].WorkspaceName != b.Name {
		t.Errorf("pending for alice: %+v, %v", mine, err)
	}
	bob, _ := user.NewEmail("bob@x.com")
	if mine, err := repo.ListPendingInvitationsFor(ctx, bob); err != nil || mine == nil || len(mine) != 0 {
		t.Errorf("revoked is not pending: %+v, %v", mine, err)
	}
}
