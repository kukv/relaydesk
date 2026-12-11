package appteam_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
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
