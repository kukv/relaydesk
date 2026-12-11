package appuser_test

import (
	"context"
	"testing"
	"time"

	appuser "github.com/kukv/relaydesk/server/internal/app/user"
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
