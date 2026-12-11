package appuser_test

import (
	"context"
	"errors"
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
