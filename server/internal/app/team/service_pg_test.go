package appteam_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

func savePGUser(t *testing.T, repo *db.UserRepository, name string, admin bool) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n})
	if admin {
		u = u.GrantSystemAdmin()
	}
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

// 2 つのチームに入っている人をワークスペースから外すと、同じトランザクションでどちらのチームからも外れる。
// 別のワークスペースのチームには残る。
func TestWorkspaceRemoveMember_AlsoLeavesTeams(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	tx := db.Tx{DB: gdb}
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo)}, time.Now)
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx)

	admin := savePGUser(t, userRepo, "admin", true)
	bob := savePGUser(t, userRepo, "bob", false)
	addBob := func(raw string) workspace.ID {
		n, _ := workspace.NewName(raw)
		ws, err := workspaces.Create(ctx, admin.ID, n, workspace.Description{})
		if err != nil {
			t.Fatal(err)
		}
		ws, err = ws.AddMember(workspace.Member{Principal: bob.ID.Principal(), DisplayName: bob.Profile.DisplayName, Role: access.RoleMember})
		if err != nil {
			t.Fatal(err)
		}
		if err := wsRepo.Save(ctx, ws); err != nil {
			t.Fatal(err)
		}
		return ws.ID
	}
	wsA, wsB := addBob("A"), addBob("B")
	putBob := func(ws workspace.ID, raw string) {
		n, _ := team.NewName(raw)
		tm, err := teams.Create(ctx, admin.ID, ws, n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := teams.PutMember(ctx, admin.ID, ws, tm.ID, bob.ID, access.TeamRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	putBob(wsA, "開発")
	putBob(wsA, "運用")
	putBob(wsB, "開発")

	if err := workspaces.RemoveMember(ctx, admin.ID, wsA, bob.ID.Principal()); err != nil {
		t.Fatal(err)
	}

	scopeA := access.GrantWorkspace(uuid.UUID(wsA), admin.ID.Principal(), access.RoleAdmin)
	if got, err := teamRepo.ListByMember(ctx, scopeA, bob.ID); err != nil || len(got) != 0 {
		t.Errorf("still in A's teams: %+v, %v", got, err)
	}
	if got, err := teamRepo.ListByMember(ctx, scopeA, admin.ID); err != nil || len(got) != 2 {
		t.Errorf("admin should stay in A's teams: %+v, %v", got, err)
	}
	scopeB := access.GrantWorkspace(uuid.UUID(wsB), admin.ID.Principal(), access.RoleAdmin)
	if got, err := teamRepo.ListByMember(ctx, scopeB, bob.ID); err != nil || len(got) != 1 {
		t.Errorf("B's team should keep bob: %+v, %v", got, err)
	}
}

// ワークスペースから外す操作がコミットされる前に同じ人をチームに入れようとしても、ワークスペースの行の共有ロックを
// 待ってから所属を読むので ErrValidation になり、外した人がチームに残らない。
func TestPutMember_ConcurrentWorkspaceRemoval(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	tx := db.Tx{DB: gdb}
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo)}, time.Now)
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx)

	admin := savePGUser(t, userRepo, "admin", true)
	bob := savePGUser(t, userRepo, "bob", false)
	wn, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, admin.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	ws, err = ws.AddMember(workspace.Member{Principal: bob.ID.Principal(), DisplayName: bob.Profile.DisplayName, Role: access.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	tn, _ := team.NewName("開発")
	tm, err := teams.Create(ctx, admin.ID, ws.ID, tn)
	if err != nil {
		t.Fatal(err)
	}

	putErr := make(chan error, 1)
	// 外側のトランザクションで bob をワークスペースから外し(ワークスペースの行を FOR UPDATE で押さえ、フックで
	// チームからも外す)、コミットする前に別の goroutine で bob をチームに入れる。
	err = tx.InTx(ctx, func(ctx context.Context) error {
		if err := workspaces.RemoveMember(ctx, admin.ID, ws.ID, bob.ID.Principal()); err != nil {
			return err
		}
		go func() {
			_, err := teams.PutMember(context.Background(), admin.ID, ws.ID, tm.ID, bob.ID, access.TeamRoleMember)
			putErr <- err
		}()
		// PutMember がワークスペースの行のロック待ちに入る時間を取る。
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-putErr; !errors.Is(err, domain.ErrValidation) {
		t.Errorf("PutMember: got %v, want ErrValidation", err)
	}
	scope := access.GrantWorkspace(uuid.UUID(ws.ID), admin.ID.Principal(), access.RoleAdmin)
	got, err := teamRepo.Find(ctx, scope, tm.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range got.Members {
		if m.UserID == bob.ID {
			t.Errorf("removed user is in the team: %+v", got.Members)
		}
	}
}
