package appworkspace_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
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
	rec            *apptest.Recorder
	repo           *workspacetest.Workspaces
	users          *usertest.Users
	now            *time.Time
	admin, outside user.User
	member         user.User
	ws             workspace.Workspace
}

func newEnv(t *testing.T, hooks ...appworkspace.MemberRemovedHook) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	repo := workspacetest.NewWorkspaces()
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	rec := &apptest.Recorder{}
	e := env{
		rec:     rec,
		svc:     appworkspace.NewService(repo, users, repo.Tx(), nil, hooks, func() time.Time { return now }, rec),
		repo:    repo,
		users:   users,
		now:     &now,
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

type createdHookFunc func(ctx context.Context, ws workspace.ID) error

func (f createdHookFunc) WorkspaceCreated(ctx context.Context, ws workspace.ID) error {
	return f(ctx, ws)
}

func TestCreate_CallsCreatedHooksInTx(t *testing.T) {
	ctx := context.Background()
	users := usertest.NewUsers()
	admin := seedUser(t, users, "Admin", true)
	name, _ := workspace.NewName("開発")

	repo := workspacetest.NewWorkspaces()
	var called []workspace.ID
	var inTx bool
	ok := createdHookFunc(func(ctx context.Context, ws workspace.ID) error {
		called = append(called, ws)
		inTx = workspacetest.InTx(ctx)
		return nil
	})
	svc := appworkspace.NewService(repo, users, repo.Tx(), []appworkspace.WorkspaceCreatedHook{ok}, nil, time.Now, &apptest.Recorder{})
	ws, err := svc.Create(ctx, admin.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if len(called) != 1 || called[0] != ws.ID || !inTx {
		t.Errorf("hook called = %+v, inTx = %v", called, inTx)
	}

	// フックがエラーを返すとワークスペースは作られない。
	repo = workspacetest.NewWorkspaces()
	failing := createdHookFunc(func(context.Context, workspace.ID) error { return errors.New("hook failed") })
	svc = appworkspace.NewService(repo, users, repo.Tx(), []appworkspace.WorkspaceCreatedHook{failing}, nil, time.Now, &apptest.Recorder{})
	if _, err := svc.Create(ctx, admin.ID, name, workspace.Description{}); err == nil {
		t.Fatal("want error from hook")
	}
	list, err := svc.ListMine(ctx, admin.ID)
	if err != nil || len(list) != 0 {
		t.Errorf("workspaces after failed hook = %+v, %v", list, err)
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

// verifiedUser は確認済みのメールアドレスを持つ利用者を保存する。
func verifiedUser(t *testing.T, users *usertest.Users, name, email string) user.User {
	t.Helper()
	u := seedUser(t, users, name, false)
	e, err := user.NewEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	u = u.UpdateProfile(user.Profile{Email: e, HasEmail: true, EmailVerified: true, DisplayName: u.Profile.DisplayName})
	if err := users.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func mustEmail(t *testing.T, raw string) user.Email {
	t.Helper()
	e, err := user.NewEmail(raw)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAcceptInvitation_JoinsAsMember(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := verifiedUser(t, e.users, "Alice", "alice@example.com")
	inv, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "Alice@Example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Scope(ctx, alice.ID, e.ws.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("before accept: err = %v, want ErrNotFound", err)
	}

	ws, err := e.svc.AcceptInvitation(ctx, alice.ID, inv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := ws.MemberOf(alice.ID.Principal()); !ok || !m.Role.IsMember() || m.DisplayName != alice.Profile.DisplayName {
		t.Errorf("member = %+v, %v", m, ok)
	}
	scope, err := e.svc.Scope(ctx, alice.ID, e.ws.ID)
	if err != nil || !scope.Role().IsMember() {
		t.Errorf("after accept: scope = %+v, %v", scope, err)
	}
	list, err := e.svc.ListInvitations(ctx, e.admin.ID, e.ws.ID)
	if err != nil || len(list) != 1 || !list[0].Invitation.Status.IsAccepted() {
		t.Errorf("invitations = %+v, %v", list, err)
	}
	// 処理済みの招待は本人からも見えない。
	if _, err := e.svc.AcceptInvitation(ctx, alice.ID, inv.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("accept twice: err = %v, want ErrNotFound", err)
	}
}

func TestAcceptInvitation_AlreadyMember(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := verifiedUser(t, e.users, "Alice", "alice@example.com")
	inv, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "alice@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	// 招待の後で、別の経路でメンバーになった。
	ws, err := e.ws.AddMember(workspace.Member{Principal: alice.ID.Principal(), DisplayName: alice.Profile.DisplayName, Role: access.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.repo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}

	if _, err := e.svc.AcceptInvitation(ctx, alice.ID, inv.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	list, err := e.svc.ListInvitations(ctx, e.admin.ID, e.ws.ID)
	if err != nil || len(list) != 1 || !list[0].Invitation.Status.IsPending() {
		t.Errorf("invitation should stay pending: %+v, %v", list, err)
	}
	scope, err := e.svc.Scope(ctx, alice.ID, e.ws.ID)
	if err != nil || !scope.Role().IsAdmin() {
		t.Errorf("role should stay admin: %+v, %v", scope, err)
	}
}

func TestInvite_State(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	member := verifiedUser(t, e.users, "Member2", "member2@example.com")
	ws, _ := e.ws.AddMember(workspace.Member{Principal: member.ID.Principal(), DisplayName: member.Profile.DisplayName, Role: access.RoleMember})
	if err := e.repo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "member2@example.com")); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("already member: err = %v, want ErrConflict", err)
	}
	if _, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "bob@example.com")); err != nil {
		t.Fatal(err)
	}
	// 期限切れでも未処理の招待があれば、新しい招待ではなく再送を使う。
	*e.now = e.now.Add(48 * time.Hour)
	if _, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "BOB@example.com")); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("pending exists: err = %v, want ErrConflict", err)
	}
	if _, err := e.svc.Invite(ctx, e.member.ID, e.ws.ID, mustEmail(t, "carol@example.com")); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.Invite(ctx, e.outside.ID, e.ws.ID, mustEmail(t, "carol@example.com")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("outside: err = %v, want ErrNotFound", err)
	}
}

func TestInvitationAdmin_PermissionBeforeLookup(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	unknown := workspace.NewInvitationID()
	if _, err := e.svc.ResendInvitation(ctx, e.member.ID, e.ws.ID, unknown); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("resend by member: err = %v, want ErrForbidden", err)
	}
	if err := e.svc.RevokeInvitation(ctx, e.member.ID, e.ws.ID, unknown); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("revoke by member: err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.ListInvitations(ctx, e.member.ID, e.ws.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("list by member: err = %v, want ErrForbidden", err)
	}
}

func TestListInvitations_MarksExpired(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	inv, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "alice@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	list, _ := e.svc.ListInvitations(ctx, e.admin.ID, e.ws.ID)
	if len(list) != 1 || list[0].Expired {
		t.Fatalf("fresh: %+v", list)
	}
	*e.now = inv.ExpiresAt
	list, _ = e.svc.ListInvitations(ctx, e.admin.ID, e.ws.ID)
	if len(list) != 1 || !list[0].Expired {
		t.Fatalf("at ExpiresAt: %+v", list)
	}
	// 再送すると期限が延びて期限切れでなくなる。
	if _, err := e.svc.ResendInvitation(ctx, e.admin.ID, e.ws.ID, inv.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = e.svc.ListInvitations(ctx, e.admin.ID, e.ws.ID)
	if len(list) != 1 || list[0].Expired || !list[0].Invitation.ExpiresAt.Equal(e.now.Add(workspace.InvitationTTL)) {
		t.Fatalf("after resend: %+v", list)
	}
}

func TestMyInvitations(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := verifiedUser(t, e.users, "Alice", "alice@example.com")
	if _, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "alice@example.com")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "bob@example.com")); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.MyInvitations(ctx, alice.ID)
	if err != nil || len(got) != 1 || got[0].Invitation.Email != alice.Profile.Email || got[0].WorkspaceName != e.ws.Name {
		t.Errorf("alice: %+v, %v", got, err)
	}
	// 確認済みのメールアドレスが無い人には空の(nil でない)スライス。
	got, err = e.svc.MyInvitations(ctx, e.member.ID)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("no verified email: %+v, %v", got, err)
	}
	// 期限切れは出さない。
	*e.now = e.now.Add(workspace.InvitationTTL)
	got, err = e.svc.MyInvitations(ctx, alice.ID)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("expired: %+v, %v", got, err)
	}
	if _, err := e.svc.AcceptInvitation(ctx, alice.ID, workspace.NewInvitationID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown invitation: err = %v, want ErrNotFound", err)
	}
}

func TestDeclineInvitation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := verifiedUser(t, e.users, "Alice", "alice@example.com")
	inv, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "alice@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeclineInvitation(ctx, e.member.ID, inv.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("by other: err = %v, want ErrNotFound", err)
	}
	if err := e.svc.DeclineInvitation(ctx, alice.ID, inv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Scope(ctx, alice.ID, e.ws.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("declined: err = %v, want ErrNotFound", err)
	}
	// 辞退した後は、同じメールアドレスに改めて招待できる。
	if _, err := e.svc.Invite(ctx, e.admin.ID, e.ws.ID, mustEmail(t, "alice@example.com")); err != nil {
		t.Errorf("reinvite: %v", err)
	}
}

// 外す・脱退は、外れた本人の MembershipRevoked を出す。権限が無くて失敗した操作と、フックで失敗した操作は出さない。
func TestRemoveMember_PublishesMembershipRevoked(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if err := e.svc.RemoveMember(ctx, e.member.ID, e.ws.ID, e.admin.ID.Principal()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("got %v, want ErrForbidden", err)
	}
	if got := e.rec.Events(); len(got) != 0 {
		t.Fatalf("events after a failed removal = %+v, want none", got)
	}
	// 本人の脱退。
	if err := e.svc.RemoveMember(ctx, e.member.ID, e.ws.ID, e.member.ID.Principal()); err != nil {
		t.Fatal(err)
	}
	want := []app.Event{app.MembershipRevoked{WorkspaceID: e.ws.ID, Principal: e.member.ID.Principal()}}
	if got := e.rec.Events(); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}

	failing := hookFunc(func(context.Context, workspace.ID, principal.Principal) error { return errors.New("hook failed") })
	e = newEnv(t, failing)
	if err := e.svc.RemoveMember(ctx, e.admin.ID, e.ws.ID, e.member.ID.Principal()); err == nil {
		t.Fatal("want error from hook")
	}
	if got := e.rec.Events(); len(got) != 0 {
		t.Errorf("events after a rolled-back removal = %+v, want none", got)
	}
}

// サービスアカウントの sub を人の利用者が持っていたら、その人をメンバーにしない。
func TestEnsureServiceAccount_RefusesHumanWithSameSubject(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	n, _ := user.NewDisplayName("Human")
	human := user.Register(user.ServiceAccountSubject(uuid.UUID(e.ws.ID)), user.Profile{DisplayName: n})
	if err := e.users.Save(ctx, human); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.EnsureServiceAccount(ctx, e.ws.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if _, err := e.repo.FindMembership(ctx, e.ws.ID, human.ID.Principal()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("human became a member: err = %v", err)
	}
}

// ServiceAccount は用意済みのサービスアカウントを引くだけで、無ければ作らずに ErrNotFound。sub を人が持っていても
// サービスアカウントとしては返さない。
func TestServiceAccount_FindsWithoutCreating(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.svc.ServiceAccount(ctx, e.ws.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("before ensure err = %v, want ErrNotFound", err)
	}
	if _, err := e.users.FindBySubject(ctx, user.ServiceAccountSubject(uuid.UUID(e.ws.ID))); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("ServiceAccount created a user: err = %v", err)
	}
	id, err := e.svc.EnsureServiceAccount(ctx, e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.ServiceAccount(ctx, e.ws.ID); err != nil || got != id {
		t.Errorf("ServiceAccount = %v, %v, want %v", got, err, id)
	}

	other := newEnv(t)
	n, _ := user.NewDisplayName("Human")
	human := user.Register(user.ServiceAccountSubject(uuid.UUID(other.ws.ID)), user.Profile{DisplayName: n})
	if err := other.users.Save(ctx, human); err != nil {
		t.Fatal(err)
	}
	if _, err := other.svc.ServiceAccount(ctx, other.ws.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("human with the subject err = %v, want ErrNotFound", err)
	}
}
