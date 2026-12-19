package appuser_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

func subject(t *testing.T, raw string) user.AuthSubject {
	t.Helper()
	s, err := user.NewAuthSubject(raw)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func profile(t *testing.T, name, email string) user.Profile {
	t.Helper()
	n, err := user.NewDisplayName(name)
	if err != nil {
		t.Fatal(err)
	}
	e, err := user.NewEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	return user.Profile{DisplayName: n, Email: e, HasEmail: true, EmailVerified: true}
}

func TestSyncSession_RegistersNewUser(t *testing.T) {
	ctx := context.Background()
	svc := appuser.NewService(usertest.NewUsers(), usertest.Tx{}, nil)
	sub := subject(t, "sub-1")
	if _, err := svc.Resolve(ctx, sub); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("before sync: err = %v, want ErrNotFound", err)
	}
	synced, err := svc.SyncSession(ctx, sub, profile(t, "Alice", "a@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.Resolve(ctx, sub)
	if err != nil || got != synced {
		t.Errorf("Resolve = %+v, %v; want %+v", got, err, synced)
	}
}

func TestSyncSession_UpdatesProfile(t *testing.T) {
	ctx := context.Background()
	svc := appuser.NewService(usertest.NewUsers(), usertest.Tx{}, nil)
	sub := subject(t, "sub-1")
	first, err := svc.SyncSession(ctx, sub, profile(t, "Alice", "a@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.SyncSession(ctx, sub, profile(t, "Alice B", "b@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID {
		t.Errorf("ID changed: %s -> %s", first.ID, second.ID)
	}
	if second.Profile.DisplayName.String() != "Alice B" || second.Profile.Email.String() != "b@example.com" {
		t.Errorf("profile not updated: %+v", second.Profile)
	}
}

func TestSyncSession_BootstrapAdmin(t *testing.T) {
	ctx := context.Background()
	boot := subject(t, "boot")
	svc := appuser.NewService(usertest.NewUsers(), usertest.Tx{}, []user.AuthSubject{boot})

	other, err := svc.SyncSession(ctx, subject(t, "other"), profile(t, "O", "o@example.com"))
	if err != nil || other.SystemAdmin {
		t.Fatalf("non-bootstrap: %+v, %v", other, err)
	}
	got, err := svc.SyncSession(ctx, boot, profile(t, "B", "b@example.com"))
	if err != nil || !got.SystemAdmin {
		t.Fatalf("bootstrap: %+v, %v", got, err)
	}
}

func TestSyncSession_BootstrapIgnoredWhenAdminExists(t *testing.T) {
	ctx := context.Background()
	repo := usertest.NewUsers()
	existing := user.Register(subject(t, "admin"), profile(t, "Admin", "admin@example.com")).GrantSystemAdmin()
	if err := repo.Save(ctx, existing); err != nil {
		t.Fatal(err)
	}
	boot := subject(t, "boot")
	svc := appuser.NewService(repo, usertest.Tx{}, []user.AuthSubject{boot})

	// 新規登録も、画面で外された既存の管理者の再ログインも、管理者には戻らない。
	got, err := svc.SyncSession(ctx, boot, profile(t, "B", "b@example.com"))
	if err != nil || got.SystemAdmin {
		t.Fatalf("new bootstrap subject: %+v, %v", got, err)
	}
}

// racingRepo は最初の Save の直前に、同じ subject の別 ID の利用者を割り込ませて ErrConflict を起こす。
type racingRepo struct {
	*usertest.Users
	rival user.User
	armed bool
}

func (r *racingRepo) Save(ctx context.Context, u user.User) error {
	if r.armed {
		r.armed = false
		if err := r.Users.Save(ctx, r.rival); err != nil {
			return err
		}
	}
	return r.Users.Save(ctx, u)
}

func TestSyncSession_ConcurrentFirstLoginRetriesAsUpdate(t *testing.T) {
	ctx := context.Background()
	sub := subject(t, "sub-1")
	rival := user.Register(sub, profile(t, "Rival", "r@example.com"))
	repo := &racingRepo{Users: usertest.NewUsers(), rival: rival, armed: true}
	svc := appuser.NewService(repo, usertest.Tx{}, nil)

	got, err := svc.SyncSession(ctx, sub, profile(t, "Alice", "a@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != rival.ID || got.Profile.DisplayName.String() != "Alice" {
		t.Errorf("want rival's ID with updated profile, got %+v", got)
	}
}

func TestSyncSession_BootstrapIgnoredForDemotedExistingAdmin(t *testing.T) {
	ctx := context.Background()
	repo := usertest.NewUsers()
	boot := subject(t, "boot")
	// 画面で管理者を外された、bootstrap の subject の既存利用者。
	demoted := user.Register(boot, profile(t, "B", "b@example.com"))
	other := user.Register(subject(t, "admin"), profile(t, "Admin", "admin@example.com")).GrantSystemAdmin()
	for _, u := range []user.User{demoted, other} {
		if err := repo.Save(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	svc := appuser.NewService(repo, usertest.Tx{}, []user.AuthSubject{boot})
	got, err := svc.SyncSession(ctx, boot, profile(t, "B", "b@example.com"))
	if err != nil || got.SystemAdmin || got.ID != demoted.ID {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// seedAdmins は管理者 n 人と一般の利用者 1 人を登録して返す。
func seedAdmins(t *testing.T, n int) (*appuser.Service, []user.User, user.User) {
	t.Helper()
	ctx := context.Background()
	repo := usertest.NewUsers()
	var admins []user.User
	for i := 0; i < n; i++ {
		u := user.Register(subject(t, fmt.Sprintf("admin-%d", i)), profile(t, "Admin", fmt.Sprintf("admin%d@example.com", i))).GrantSystemAdmin()
		if err := repo.Save(ctx, u); err != nil {
			t.Fatal(err)
		}
		admins = append(admins, u)
	}
	member := user.Register(subject(t, "member"), profile(t, "Member", "member@example.com"))
	if err := repo.Save(ctx, member); err != nil {
		t.Fatal(err)
	}
	return appuser.NewService(repo, usertest.Tx{}, nil), admins, member
}

func TestRemoveSystemAdmin_LastAdmin(t *testing.T) {
	ctx := context.Background()
	svc, admins, _ := seedAdmins(t, 1)
	if err := svc.RemoveSystemAdmin(ctx, admins[0].ID, admins[0].ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	list, err := svc.ListSystemAdmins(ctx, admins[0].ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}

	svc, admins, _ = seedAdmins(t, 2)
	if err := svc.RemoveSystemAdmin(ctx, admins[0].ID, admins[0].ID); err != nil {
		t.Fatalf("with 2 admins: %v", err)
	}
}

func TestRemoveSystemAdmin_TargetNotAdmin(t *testing.T) {
	svc, admins, member := seedAdmins(t, 2)
	if err := svc.RemoveSystemAdmin(context.Background(), admins[0].ID, member.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestSystemAdmin_RequiresAdmin(t *testing.T) {
	ctx := context.Background()
	svc, admins, member := seedAdmins(t, 2)
	if _, err := svc.ListSystemAdmins(ctx, member.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("List: err = %v, want ErrForbidden", err)
	}
	email, _ := user.NewEmail("admin0@example.com")
	if _, err := svc.AddSystemAdmin(ctx, member.ID, email); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Add: err = %v, want ErrForbidden", err)
	}
	if err := svc.RemoveSystemAdmin(ctx, member.ID, admins[0].ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Remove: err = %v, want ErrForbidden", err)
	}
	// 存在しない actor も権限なし。
	if _, err := svc.ListSystemAdmins(ctx, user.NewID()); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("unknown actor: err = %v, want ErrForbidden", err)
	}
}

func TestAddSystemAdmin(t *testing.T) {
	ctx := context.Background()
	svc, admins, _ := seedAdmins(t, 1)
	unknown, _ := user.NewEmail("nobody@example.com")
	if _, err := svc.AddSystemAdmin(ctx, admins[0].ID, unknown); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown email: err = %v, want ErrNotFound", err)
	}
	email, _ := user.NewEmail("member@example.com")
	got, err := svc.AddSystemAdmin(ctx, admins[0].ID, email)
	if err != nil || !got.SystemAdmin {
		t.Fatalf("got %+v, %v", got, err)
	}
	// 二重に追加しても成功する。
	if _, err := svc.AddSystemAdmin(ctx, admins[0].ID, email); err != nil {
		t.Fatalf("re-add: %v", err)
	}
	list, _ := svc.ListSystemAdmins(ctx, admins[0].ID)
	if len(list) != 2 {
		t.Errorf("admins = %d, want 2", len(list))
	}
}

// サービスアカウントはログインできない。プロフィールも書き換えない。
func TestSyncSession_RefusesServiceAccount(t *testing.T) {
	ctx := context.Background()
	repo := usertest.NewUsers()
	sa := user.RegisterServiceAccount(uuid.New())
	if err := repo.Save(ctx, sa); err != nil {
		t.Fatal(err)
	}
	svc := appuser.NewService(repo, usertest.Tx{}, []user.AuthSubject{sa.Subject})
	if _, err := svc.SyncSession(ctx, sa.Subject, profile(t, "Mallory", "m@example.com")); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
	got, err := repo.FindByID(ctx, sa.ID)
	if err != nil || got != sa {
		t.Errorf("service account changed: %+v, %v; want %+v", got, err, sa)
	}
}

func TestResolve_RefusesServiceAccount(t *testing.T) {
	ctx := context.Background()
	repo := usertest.NewUsers()
	sa := user.RegisterServiceAccount(uuid.New())
	if err := repo.Save(ctx, sa); err != nil {
		t.Fatal(err)
	}
	svc := appuser.NewService(repo, usertest.Tx{}, nil)
	if _, err := svc.Resolve(ctx, sa.Subject); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
}

// 無効にした管理者は残りの管理者に数えない。有効な管理者が 0 人になる外し方は ErrConflict。
func TestRemoveSystemAdmin_DisabledAdminDoesNotCount(t *testing.T) {
	ctx := context.Background()
	svc, admins, _ := seedAdmins(t, 2)
	email, _ := user.NewEmail("admin1@example.com")
	if _, err := svc.DisableUser(ctx, admins[0].ID, email); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveSystemAdmin(ctx, admins[0].ID, admins[0].ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
}
