package appteam_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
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
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx, nil,
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo)}, time.Now, &apptest.Recorder{})
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx, nil)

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
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx, nil,
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo)}, time.Now, &apptest.Recorder{})
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx, nil)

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

	putErr := raceWithRemoval(t, tx, func(ctx context.Context) error {
		return workspaces.RemoveMember(ctx, admin.ID, ws.ID, bob.ID.Principal())
	}, func() error {
		_, err := teams.PutMember(context.Background(), admin.ID, ws.ID, tm.ID, bob.ID, access.TeamRoleMember)
		return err
	})
	if err := putErr; !errors.Is(err, domain.ErrValidation) {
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

// raceWithRemoval は外側のトランザクションで remove(ワークスペースからメンバーを外す。ワークスペースの行を
// FOR UPDATE で押さえ、フックでチームからも外す)を呼び、コミットする前に別の goroutine で op を走らせる。
// op がロック待ちに入る時間を取ってからコミットし、op の結果を返す。
func raceWithRemoval(t *testing.T, tx db.Tx, remove func(context.Context) error, op func() error) error {
	t.Helper()
	opErr := make(chan error, 1)
	started := false
	err := tx.InTx(context.Background(), func(ctx context.Context) error {
		if err := remove(ctx); err != nil {
			return err
		}
		started = true
		go func() { opErr <- op() }()
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if err != nil {
		if started {
			t.Fatalf("%v (op: %v)", err, <-opErr)
		}
		t.Fatal(err)
	}
	return <-opErr
}

// pgFixture は admin・admin2(どちらもワークスペースの admin)・bob(member)がいるワークスペースと、
// admin が作り bob が一般メンバーとして入っているチームを持つ。
type pgFixture struct {
	tx                 db.Tx
	workspaces         *appworkspace.Service
	teams              *appteam.Service
	teamRepo           *db.TeamRepository
	admin, admin2, bob user.User
	ws                 workspace.ID
	team               team.Team
}

func newPGFixture(t *testing.T) pgFixture {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	f := pgFixture{tx: db.Tx{DB: gdb}, teamRepo: db.NewTeamRepository(gdb)}
	f.workspaces = appworkspace.NewService(wsRepo, userRepo, f.tx, nil,
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(f.teamRepo)}, time.Now, &apptest.Recorder{})
	f.teams = appteam.NewService(f.teamRepo, f.workspaces, wsRepo, f.tx, nil)
	f.admin = savePGUser(t, userRepo, "admin", true)
	f.admin2 = savePGUser(t, userRepo, "admin2", false)
	f.bob = savePGUser(t, userRepo, "bob", false)
	wn, _ := workspace.NewName("A")
	ws, err := f.workspaces.Create(ctx, f.admin.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct {
		u    user.User
		role access.WorkspaceRole
	}{{f.admin2, access.RoleAdmin}, {f.bob, access.RoleMember}} {
		if ws, err = ws.AddMember(workspace.Member{Principal: m.u.ID.Principal(), DisplayName: m.u.Profile.DisplayName, Role: m.role}); err != nil {
			t.Fatal(err)
		}
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	f.ws = ws.ID
	tn, _ := team.NewName("開発")
	if f.team, err = f.teams.Create(ctx, f.admin.ID, f.ws, tn); err != nil {
		t.Fatal(err)
	}
	if f.team, err = f.teams.PutMember(ctx, f.admin.ID, f.ws, f.team.ID, f.bob.ID, access.TeamRoleMember); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f pgFixture) scope() access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(f.ws), f.admin.ID.Principal(), access.RoleAdmin)
}

// ワークスペースから外す操作がコミットされる前にチームの名前を変えても、外した人がチームに戻らない
// (メンバーの集合を書き直す Save が、外す前の読み取りで上書きしない)。
func TestRename_ConcurrentWorkspaceRemoval(t *testing.T) {
	f := newPGFixture(t)
	renameErr := raceWithRemoval(t, f.tx, func(ctx context.Context) error {
		return f.workspaces.RemoveMember(ctx, f.admin.ID, f.ws, f.bob.ID.Principal())
	}, func() error {
		n, _ := team.NewName("運用")
		_, err := f.teams.Rename(context.Background(), f.admin.ID, f.ws, f.team.ID, n)
		return err
	})
	if renameErr != nil {
		t.Fatalf("Rename: %v", renameErr)
	}
	got, err := f.teamRepo.Find(context.Background(), f.scope(), f.team.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name.String() != "運用" {
		t.Errorf("name = %q", got.Name.String())
	}
	for _, m := range got.Members {
		if m.UserID == f.bob.ID {
			t.Errorf("removed user reappeared in the team: %+v", got.Members)
		}
	}
}

// ワークスペースから外される途中の人がチームを作ろうとしても、外された後の所属で判定されて ErrNotFound になり、
// チームは作られない。
func TestCreate_ConcurrentWorkspaceRemoval(t *testing.T) {
	f := newPGFixture(t)
	createErr := raceWithRemoval(t, f.tx, func(ctx context.Context) error {
		return f.workspaces.RemoveMember(ctx, f.admin.ID, f.ws, f.admin2.ID.Principal())
	}, func() error {
		n, _ := team.NewName("運用")
		_, err := f.teams.Create(context.Background(), f.admin2.ID, f.ws, n)
		return err
	})
	if !errors.Is(createErr, domain.ErrNotFound) {
		t.Errorf("Create: got %v, want ErrNotFound", createErr)
	}
	list, err := f.teamRepo.List(context.Background(), f.scope())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Errorf("teams = %+v, want only the original", list)
	}
	if got, _ := f.teamRepo.ListByMember(context.Background(), f.scope(), f.admin2.ID); len(got) != 0 {
		t.Errorf("removed user is in a team: %+v", got)
	}
}
