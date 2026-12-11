package appproject_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// pgEnv は実 DB で appworkspace・appteam・appproject を main.go と同じフックで配線したもの。ワークスペースには
// admin(管理者)・owner と bob(member)がいる。
type pgEnv struct {
	tx                db.Tx
	userRepo          *db.UserRepository
	wsRepo            *db.WorkspaceRepository
	projectRepo       *db.ProjectRepository
	workspaces        *appworkspace.Service
	teams             *appteam.Service
	projects          *appproject.Service
	admin, owner, bob user.User
	ws                workspace.ID
}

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

func newPGEnv(t *testing.T) pgEnv {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	e := pgEnv{
		tx:          db.Tx{DB: gdb},
		userRepo:    db.NewUserRepository(gdb),
		wsRepo:      db.NewWorkspaceRepository(gdb),
		projectRepo: db.NewProjectRepository(gdb),
	}
	teamRepo := db.NewTeamRepository(gdb)
	e.workspaces = appworkspace.NewService(e.wsRepo, e.userRepo, e.tx, nil,
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(e.projectRepo)}, time.Now, &apptest.Recorder{})
	e.teams = appteam.NewService(teamRepo, e.workspaces, e.wsRepo, e.tx,
		[]appteam.TeamDeletedHook{appproject.NewTeamDeletionHook(e.projectRepo)})
	e.projects = appproject.NewService(e.projectRepo, e.workspaces, e.wsRepo, teamRepo, e.tx, &apptest.Recorder{})

	e.admin = savePGUser(t, e.userRepo, "admin", true)
	e.owner = savePGUser(t, e.userRepo, "owner", false)
	e.bob = savePGUser(t, e.userRepo, "bob", false)
	wn, _ := workspace.NewName("A")
	ws, err := e.workspaces.Create(ctx, e.admin.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	e.addMembers(t, e.owner, e.bob)
	return e
}

func (e pgEnv) addMembers(t *testing.T, users ...user.User) {
	t.Helper()
	ctx := context.Background()
	scope := access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)
	ws, err := e.wsRepo.Find(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if ws, err = ws.AddMember(workspace.Member{Principal: u.ID.Principal(), DisplayName: u.Profile.DisplayName, Role: access.RoleMember}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
}

func (e pgEnv) createProject(t *testing.T, key string) project.Project {
	t.Helper()
	k, _ := project.NewKey(key)
	n, _ := project.NewName(key)
	v, err := e.projects.Create(context.Background(), e.owner.ID, e.ws, k, n, project.Description{}, calendar.Period{}, project.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	return v.Project
}

func (e pgEnv) createTeam(t *testing.T, raw string) team.Team {
	t.Helper()
	n, _ := team.NewName(raw)
	tm, err := e.teams.Create(context.Background(), e.admin.ID, e.ws, n)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}

// participants はプロジェクトの参加者を DB から読み直す(可視性によらない)。
func (e pgEnv) participants(t *testing.T, id project.ID) []project.Participant {
	t.Helper()
	scope := access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)
	p, err := e.projectRepo.Find(context.Background(), scope, id)
	if err != nil {
		t.Fatal(err)
	}
	return p.Participants
}

func userP(uid user.ID) project.Participant {
	return project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(uid)}
}

func teamP(id team.ID) project.Participant {
	return project.Participant{Kind: project.ParticipantTeam, ID: uuid.UUID(id)}
}

// 参加者の人をワークスペースから外すと、どのプロジェクトの参加者にもいない。プロジェクトのオーナーは外せず
// (ErrConflict)、ワークスペースのメンバーのままで、チームからも外れていない(外す操作ごと取り消される)。
func TestRemoveWorkspaceMember_LeavesProjects(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	p1, p2 := e.createProject(t, "AA"), e.createProject(t, "BB")
	for _, p := range []project.Project{p1, p2} {
		if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, userP(e.bob.ID)); err != nil {
			t.Fatal(err)
		}
	}
	tm := e.createTeam(t, "開発")
	if _, err := e.teams.PutMember(ctx, e.admin.ID, e.ws, tm.ID, e.owner.ID, access.TeamRoleMember); err != nil {
		t.Fatal(err)
	}

	if err := e.workspaces.RemoveMember(ctx, e.admin.ID, e.ws, e.bob.ID.Principal()); err != nil {
		t.Fatal(err)
	}
	for _, p := range []project.Project{p1, p2} {
		if slices.Contains(e.participants(t, p.ID), userP(e.bob.ID)) {
			t.Errorf("%s: removed member is still a participant", p.Key.String())
		}
	}

	if err := e.workspaces.RemoveMember(ctx, e.admin.ID, e.ws, e.owner.ID.Principal()); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("remove owner: got %v, want ErrConflict", err)
	}
	if _, err := e.workspaces.Scope(ctx, e.owner.ID, e.ws); err != nil {
		t.Errorf("owner must stay a member: %v", err)
	}
	if got, err := e.teams.Get(ctx, e.admin.ID, e.ws, tm.ID); err != nil || len(got.Members) != 2 {
		t.Errorf("owner must stay in the team: %+v, %v", got, err)
	}
}

// 参加チームを削除すると、参加者から消える。
func TestDeleteTeam_LeavesProjects(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	p := e.createProject(t, "AA")
	tm := e.createTeam(t, "開発")
	if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, teamP(tm.ID)); err != nil {
		t.Fatal(err)
	}
	if err := e.teams.Delete(ctx, e.admin.ID, e.ws, tm.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.participants(t, p.ID); len(got) != 1 || got[0] != userP(e.owner.ID) {
		t.Errorf("participants = %+v, want only the owner", got)
	}
}

// race は a と b を同時に走らせ、両方の結果を返す。
func race(a, b func() error) (error, error) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	var errA, errB error
	wg.Add(2)
	go func() { defer wg.Done(); <-start; errA = a() }()
	go func() { defer wg.Done(); <-start; errB = b() }()
	close(start)
	wg.Wait()
	return errA, errB
}

// ある人を参加者に加える操作と、その人をワークスペースから外す操作を同時に流しても、外れた人が参加者に残らない。
func TestAddParticipantRace(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	p := e.createProject(t, "AA")
	targets := make([]user.User, 20)
	for i := range targets {
		targets[i] = savePGUser(t, e.userRepo, fmt.Sprintf("u%02d", i), false)
	}
	e.addMembers(t, targets...)

	for i, u := range targets {
		addErr, removeErr := race(func() error {
			_, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, userP(u.ID))
			return err
		}, func() error {
			return e.workspaces.RemoveMember(ctx, e.admin.ID, e.ws, u.ID.Principal())
		})
		if removeErr != nil {
			t.Fatalf("#%d remove: %v", i, removeErr)
		}
		if addErr != nil && !errors.Is(addErr, domain.ErrValidation) {
			t.Fatalf("#%d add: %v", i, addErr)
		}
		if slices.Contains(e.participants(t, p.ID), userP(u.ID)) {
			t.Fatalf("#%d: removed user is a participant (add: %v)", i, addErr)
		}
	}
}

// チームを参加者に加える操作とチームの削除を同時に流しても、消えたチームが参加者に残らない。
func TestAddTeamParticipantRace(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	p := e.createProject(t, "AA")

	for i := range 20 {
		tm := e.createTeam(t, fmt.Sprintf("t%02d", i))
		addErr, deleteErr := race(func() error {
			_, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, teamP(tm.ID))
			return err
		}, func() error {
			return e.teams.Delete(ctx, e.admin.ID, e.ws, tm.ID)
		})
		if deleteErr != nil {
			t.Fatalf("#%d delete: %v", i, deleteErr)
		}
		if addErr != nil && !errors.Is(addErr, domain.ErrValidation) {
			t.Fatalf("#%d add: %v", i, addErr)
		}
		if slices.Contains(e.participants(t, p.ID), teamP(tm.ID)) {
			t.Fatalf("#%d: deleted team is a participant (add: %v)", i, addErr)
		}
	}
}

// プロジェクトの行をロックして参加者を読んだ後にチームを削除しても、その後の保存が消えたチームを書き戻さない。
// チームの削除のフックが、参加チームとして持つプロジェクトの行のロックを待つため。
func TestSaveDuringTeamDeletion_DoesNotWriteBack(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	p := e.createProject(t, "AA")
	tm := e.createTeam(t, "開発")
	if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, teamP(tm.ID)); err != nil {
		t.Fatal(err)
	}

	deleteErr := make(chan error, 1)
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := e.projects.LockedProjectScope(ctx, e.owner.ID, e.ws, p.ID)
		if err != nil {
			return err
		}
		cur, err := e.projectRepo.FindForUpdate(ctx, ps)
		if err != nil {
			return err
		}
		go func() { deleteErr <- e.teams.Delete(context.Background(), e.admin.ID, e.ws, tm.ID) }()
		time.Sleep(300 * time.Millisecond)
		name, _ := project.NewName("改名")
		cur, err = cur.Update(ps, name, cur.Description, cur.Period, cur.Status, cur.Visibility)
		if err != nil {
			return err
		}
		return e.projectRepo.Save(ctx, ps, cur)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-deleteErr; err != nil {
		t.Fatalf("delete: %v", err)
	}
	if slices.Contains(e.participants(t, p.ID), teamP(tm.ID)) {
		t.Error("deleted team was written back as a participant")
	}
}

// holdWhile は外側のトランザクションで hold(プロジェクトの行を FOR UPDATE で押さえて変える)を呼び、コミットする
// 前に別の goroutine で op を走らせる。op が古い状態で ProjectScope を作り、プロジェクトの行のロック待ちに入る
// 時間を取ってからコミットし、op の結果を返す。
func holdWhile(t *testing.T, tx db.Tx, hold func(context.Context) error, op func() error) error {
	t.Helper()
	opErr := make(chan error, 1)
	err := tx.InTx(context.Background(), func(ctx context.Context) error {
		if err := hold(ctx); err != nil {
			return err
		}
		go func() { opErr <- op() }()
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return <-opErr
}

func (e pgEnv) createPublic(t *testing.T, key string) project.Project {
	t.Helper()
	k, _ := project.NewKey(key)
	n, _ := project.NewName(key)
	v, err := e.projects.Create(context.Background(), e.owner.ID, e.ws, k, n, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	return v.Project
}

func (e pgEnv) rename(ctx context.Context, actor user.ID, p project.Project, raw string, vis project.Visibility) error {
	n, _ := project.NewName(raw)
	_, err := e.projects.Update(ctx, actor, e.ws, p.ID, n, p.Description, p.Period, p.Status, vis)
	return err
}

// 公開から非公開への変更と同時に、参加者でないワークスペース管理者が変更しても、ロックした後の状態で判定されて
// ErrNotFound になり、見られなくなったプロジェクトを書き換えない。
func TestUpdate_ConcurrentMadePrivate(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	p := e.createPublic(t, "AA")
	adminErr := holdWhile(t, e.tx, func(ctx context.Context) error {
		return e.rename(ctx, e.owner.ID, p, "非公開", project.VisibilityPrivate)
	}, func() error {
		return e.rename(context.Background(), e.admin.ID, p, "乗っ取り", project.VisibilityPublic)
	})
	if !errors.Is(adminErr, domain.ErrNotFound) {
		t.Errorf("admin's update: got %v, want ErrNotFound", adminErr)
	}
	got, err := e.projects.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Project.Name.String() != "非公開" || !got.Project.Visibility.IsPrivate() {
		t.Errorf("project = %+v", got.Project)
	}
}

// オーナーの移譲と同時に元のオーナーが変更しても、ロックした後のロール(participant)で判定されて ErrForbidden になる。
func TestUpdate_ConcurrentOwnerTransfer(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	p := e.createPublic(t, "AA")
	ownerErr := holdWhile(t, e.tx, func(ctx context.Context) error {
		_, err := e.projects.TransferOwner(ctx, e.owner.ID, e.ws, p.ID, e.bob.ID)
		return err
	}, func() error {
		return e.rename(context.Background(), e.owner.ID, p, "元オーナー", project.VisibilityPublic)
	})
	if !errors.Is(ownerErr, domain.ErrForbidden) {
		t.Errorf("ex-owner's update: got %v, want ErrForbidden", ownerErr)
	}
	got, err := e.projects.Get(ctx, e.bob.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Project.Name.String() != "AA" || got.Project.Owner != e.bob.ID {
		t.Errorf("project = %+v", got.Project)
	}
}
