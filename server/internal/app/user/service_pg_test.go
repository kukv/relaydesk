package appuser_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// 管理者権限の剥奪(行ロックを取って更新)と SyncSession が競合しても、剥奪が巻き戻らない。
func TestSyncSession_DoesNotRestoreRevokedAdmin(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewUserRepository(gdb)
	tx := db.Tx{DB: gdb}
	sub := subject(t, "sub-1")
	admin := user.Register(sub, profile(t, "Alice", "a@example.com")).GrantSystemAdmin()
	if err := repo.Save(ctx, admin); err != nil {
		t.Fatal(err)
	}
	svc := appuser.NewService(repo, tx, nil)

	locked := make(chan struct{})
	done := make(chan error, 1)
	err := tx.InTx(ctx, func(ctx context.Context) error {
		if _, err := repo.FindBySubjectForUpdate(ctx, sub); err != nil {
			return err
		}
		close(locked)
		go func() {
			_, err := svc.SyncSession(context.Background(), sub, profile(t, "Alice B", "a@example.com"))
			done <- err
		}()
		// SyncSession が行ロックで待つ時間を取ってから剥奪をコミットする。
		time.Sleep(300 * time.Millisecond)
		revoked := admin
		revoked.SystemAdmin = false
		return repo.Save(ctx, revoked)
	})
	<-locked
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindBySubject(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	if got.SystemAdmin {
		t.Error("revoked admin was restored by SyncSession")
	}
	if got.Profile.DisplayName.String() != "Alice B" {
		t.Errorf("profile not synced: %q", got.Profile.DisplayName)
	}
}

// 管理者 2 人が同時に互いを外しても、ちょうど 1 件だけ成功して管理者が 1 人残る。
func TestRemoveSystemAdmin_ConcurrentMutualRemoval(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewUserRepository(gdb)
	svc := appuser.NewService(repo, db.Tx{DB: gdb}, nil)
	a := user.Register(subject(t, "sub-a"), profile(t, "A", "a@example.com")).GrantSystemAdmin()
	b := user.Register(subject(t, "sub-b"), profile(t, "B", "b@example.com")).GrantSystemAdmin()
	for _, u := range []user.User{a, b} {
		if err := repo.Save(ctx, u); err != nil {
			t.Fatal(err)
		}
	}

	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, p := range [][2]user.ID{{a.ID, b.ID}, {b.ID, a.ID}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- svc.RemoveSystemAdmin(ctx, p[0], p[1])
		}()
	}
	wg.Wait()
	close(errs)

	var ok, rejected int
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrForbidden):
			rejected++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 || rejected != 1 {
		t.Errorf("ok = %d, rejected = %d; want 1 and 1", ok, rejected)
	}
	n, err := repo.CountSystemAdmins(ctx)
	if err != nil || n != 1 {
		t.Errorf("remaining admins = %d, %v; want 1", n, err)
	}
}

func TestService_DisableUser(t *testing.T) {
	ctx := context.Background()
	// seed は管理者 n 人と管理者でない利用者 1 人(member@example.com)を保存する。
	seed := func(t *testing.T, n int, hooks ...appuser.UserDisabledHook) (*appuser.Service, *db.UserRepository, []user.User, user.User) {
		t.Helper()
		gdb := dbtest.New(t)
		repo := db.NewUserRepository(gdb)
		var admins []user.User
		for i := range n {
			a := user.Register(subject(t, fmt.Sprintf("admin-%d", i)), profile(t, "Admin", fmt.Sprintf("admin%d@example.com", i))).GrantSystemAdmin()
			if err := repo.Save(ctx, a); err != nil {
				t.Fatal(err)
			}
			admins = append(admins, a)
		}
		member := user.Register(subject(t, "member"), profile(t, "Member", "member@example.com"))
		if err := repo.Save(ctx, member); err != nil {
			t.Fatal(err)
		}
		return appuser.NewService(repo, db.Tx{DB: gdb}, nil, hooks...), repo, admins, member
	}
	email := func(t *testing.T, raw string) user.Email {
		t.Helper()
		e, err := user.NewEmail(raw)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}

	t.Run("admin disables another user", func(t *testing.T) {
		svc, repo, admins, member := seed(t, 1)
		got, err := svc.DisableUser(ctx, admins[0].ID, email(t, "Member@Example.com"))
		if err != nil || got.ID != member.ID || !got.Disabled() {
			t.Fatalf("got %+v, %v", got, err)
		}
		stored, err := repo.FindByID(ctx, member.ID)
		if err != nil || !stored.Disabled() {
			t.Fatalf("stored %+v, %v", stored, err)
		}
		list, err := svc.ListDisabledUsers(ctx, admins[0].ID)
		if err != nil || len(list) != 1 || list[0].ID != member.ID {
			t.Fatalf("list = %+v, %v", list, err)
		}
		enabled, err := svc.EnableUser(ctx, admins[0].ID, member.ID)
		if err != nil || enabled.Disabled() {
			t.Fatalf("enable: %+v, %v", enabled, err)
		}
		if list, _ := svc.ListDisabledUsers(ctx, admins[0].ID); len(list) != 0 {
			t.Errorf("list after enable = %+v", list)
		}
	})

	t.Run("non admin is forbidden", func(t *testing.T) {
		svc, _, admins, member := seed(t, 1)
		if _, err := svc.DisableUser(ctx, member.ID, email(t, "admin0@example.com")); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("Disable: err = %v, want ErrForbidden", err)
		}
		if _, err := svc.EnableUser(ctx, member.ID, admins[0].ID); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("Enable: err = %v, want ErrForbidden", err)
		}
		if _, err := svc.ListDisabledUsers(ctx, member.ID); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("List: err = %v, want ErrForbidden", err)
		}
	})

	// 最後の有効な管理者の ErrConflict は、有効な管理者が他人を無効にする経路では起きない(actor 自身が残る)。
	// 判定そのものは domain の TestUser_Disable が確かめる。
	t.Run("self is validation error", func(t *testing.T) {
		for _, n := range []int{1, 2} {
			svc, _, admins, _ := seed(t, n)
			if _, err := svc.DisableUser(ctx, admins[0].ID, email(t, "admin0@example.com")); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("admins %d: err = %v, want ErrValidation", n, err)
			}
		}
	})

	t.Run("disabled admin is forbidden", func(t *testing.T) {
		svc, _, admins, _ := seed(t, 2)
		if _, err := svc.DisableUser(ctx, admins[0].ID, email(t, "admin1@example.com")); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.DisableUser(ctx, admins[1].ID, email(t, "member@example.com")); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("Disable: err = %v, want ErrForbidden", err)
		}
		if _, err := svc.EnableUser(ctx, admins[1].ID, admins[1].ID); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("Enable: err = %v, want ErrForbidden", err)
		}
		if _, err := svc.AddSystemAdmin(ctx, admins[1].ID, email(t, "member@example.com")); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("Add: err = %v, want ErrForbidden", err)
		}
		if err := svc.RemoveSystemAdmin(ctx, admins[1].ID, admins[0].ID); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("Remove: err = %v, want ErrForbidden", err)
		}
		if _, err := svc.ListSystemAdmins(ctx, admins[1].ID); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("ListSystemAdmins: err = %v, want ErrForbidden", err)
		}
		if _, err := svc.ListDisabledUsers(ctx, admins[1].ID); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("ListDisabledUsers: err = %v, want ErrForbidden", err)
		}
	})

	t.Run("unknown email is not found", func(t *testing.T) {
		svc, _, admins, _ := seed(t, 1)
		if _, err := svc.DisableUser(ctx, admins[0].ID, email(t, "nobody@example.com")); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
		if _, err := svc.EnableUser(ctx, admins[0].ID, user.NewID()); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("Enable: err = %v, want ErrNotFound", err)
		}
	})

	t.Run("hook runs in the same transaction", func(t *testing.T) {
		var repo *db.UserRepository
		var called []user.ID
		hook := func(ctx context.Context, target user.ID) error {
			// 同じトランザクションの中なら、まだコミットしていない無効化が見える。
			u, err := repo.FindByID(ctx, target)
			if err != nil {
				return err
			}
			if !u.Disabled() {
				return errors.New("hook ran before the user was disabled in this transaction")
			}
			called = append(called[:0], target)
			return nil
		}
		svc, r, admins, member := seed(t, 1, hook)
		repo = r
		if _, err := svc.DisableUser(ctx, admins[0].ID, email(t, "member@example.com")); err != nil {
			t.Fatal(err)
		}
		if len(called) != 1 || called[0] != member.ID {
			t.Errorf("hook called with %v", called)
		}
	})

	t.Run("hook error rolls back the disable", func(t *testing.T) {
		boom := errors.New("boom")
		svc, repo, admins, member := seed(t, 1, func(context.Context, user.ID) error { return boom })
		if _, err := svc.DisableUser(ctx, admins[0].ID, email(t, "member@example.com")); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want boom", err)
		}
		stored, err := repo.FindByID(ctx, member.ID)
		if err != nil || stored.Disabled() {
			t.Errorf("stored %+v, %v; want still enabled", stored, err)
		}
	})
}

// 管理者 2 人が同時に互いを無効にしても、ちょうど 1 件だけ成功して有効な管理者が 1 人残る。
func TestDisableUser_ConcurrentMutualDisable(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewUserRepository(gdb)
	svc := appuser.NewService(repo, db.Tx{DB: gdb}, nil)
	a := user.Register(subject(t, "sub-a"), profile(t, "A", "a@example.com")).GrantSystemAdmin()
	b := user.Register(subject(t, "sub-b"), profile(t, "B", "b@example.com")).GrantSystemAdmin()
	for _, u := range []user.User{a, b} {
		if err := repo.Save(ctx, u); err != nil {
			t.Fatal(err)
		}
	}

	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, p := range []struct {
		actor user.ID
		email string
	}{{a.ID, "b@example.com"}, {b.ID, "a@example.com"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, _ := user.NewEmail(p.email)
			_, err := svc.DisableUser(ctx, p.actor, e)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	var ok, rejected int
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrForbidden):
			rejected++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 || rejected != 1 {
		t.Errorf("ok = %d, rejected = %d; want 1 and 1", ok, rejected)
	}
	admins, err := repo.ListSystemAdmins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	active := 0
	for _, u := range admins {
		if !u.Disabled() {
			active++
		}
	}
	if active != 1 {
		t.Errorf("active admins = %d, want 1", active)
	}
}
