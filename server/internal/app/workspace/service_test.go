package appworkspace_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func seedUser(t *testing.T, users *usertest.Users, name string, admin bool) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n})
	if admin {
		u = u.GrantSystemAdmin()
	}
	if err := users.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

type env struct {
	svc            *appworkspace.Service
	repo           *workspacetest.Workspaces
	admin, outside user.User
	member         user.User
	ws             workspace.Workspace
}

func newEnv(t *testing.T, hooks ...appworkspace.MemberRemovedHook) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	repo := workspacetest.NewWorkspaces()
	e := env{
		svc:     appworkspace.NewService(repo, users, repo.Tx(), hooks),
		repo:    repo,
		admin:   seedUser(t, users, "Admin", true),
		member:  seedUser(t, users, "Member", false),
		outside: seedUser(t, users, "Outside", false),
	}
	name, _ := workspace.NewName("開発")
	ws, err := e.svc.Create(ctx, e.admin.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	ws, err = ws.AddMember(workspace.Member{Principal: e.member.ID.Principal(), DisplayName: e.member.Profile.DisplayName, Role: access.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.ws = ws
	return e
}

func TestScope_NonMemberIsNotFound(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.svc.Scope(ctx, e.outside.ID, e.ws.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("non member: err = %v, want ErrNotFound", err)
	}
	if _, err := e.svc.Scope(ctx, e.member.ID, workspace.NewID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown workspace: err = %v, want ErrNotFound", err)
	}
	scope, err := e.svc.Scope(ctx, e.member.ID, e.ws.ID)
	if err != nil || !scope.Role().IsMember() || scope.Principal() != e.member.ID.Principal() {
		t.Errorf("member: scope = %+v, %v", scope, err)
	}
}

func TestCreate_ReReadsActor(t *testing.T) {
	e := newEnv(t)
	name, _ := workspace.NewName("別")
	// セッションの状態ではなく保存先の利用者で判定する。member はシステム管理者ではない。
	if _, err := e.svc.Create(context.Background(), e.member.ID, name, workspace.Description{}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
}

type hookFunc func(ctx context.Context, ws workspace.ID, who principal.Principal) error

func (f hookFunc) MemberRemoved(ctx context.Context, ws workspace.ID, who principal.Principal) error {
	return f(ctx, ws, who)
}

func TestRemoveMember_CallsHooksInTx(t *testing.T) {
	ctx := context.Background()
	var called []principal.Principal
	var inTx bool
	ok := hookFunc(func(ctx context.Context, _ workspace.ID, who principal.Principal) error {
		called = append(called, who)
		inTx = workspacetest.InTx(ctx)
		return nil
	})

	e := newEnv(t, ok)
	if err := e.svc.RemoveMember(ctx, e.admin.ID, e.ws.ID, e.member.ID.Principal()); err != nil {
		t.Fatal(err)
	}
	if len(called) != 1 || called[0] != e.member.ID.Principal() || !inTx {
		t.Errorf("hook called = %+v, inTx = %v", called, inTx)
	}

	failing := hookFunc(func(context.Context, workspace.ID, principal.Principal) error {
		return errors.New("hook failed")
	})
	e = newEnv(t, failing)
	if err := e.svc.RemoveMember(ctx, e.admin.ID, e.ws.ID, e.member.ID.Principal()); err == nil {
		t.Fatal("want error from hook")
	}
	got, err := e.svc.Get(ctx, e.admin.ID, e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.MemberOf(e.member.ID.Principal()); !ok {
		t.Error("member removed despite hook error")
	}
}

func TestListMine(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	got, err := e.svc.ListMine(ctx, e.outside.ID)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("outside: got %+v, %v; want empty", got, err)
	}
	got, err = e.svc.ListMine(ctx, e.member.ID)
	if err != nil || len(got) != 1 || got[0].ID != e.ws.ID {
		t.Errorf("member: got %+v, %v", got, err)
	}
}
