package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

// 購読は重ねてもエラーにならず 1 件のまま。購読者はスコープのプロジェクトのタスクのものだけを読め、解除は購読して
// いなくてもエラーにしない。
func TestNotificationRepository_Subscriptions(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewNotificationRepository(f.gdb)
	tk := f.newTask(t, f.pub, 1, "購読")
	f.save(t, f.pub, tk)
	ws := workspace.ID(f.a.WorkspaceID())
	alice, bob := user.NewID(), user.NewID()

	for range 2 {
		if err := repo.Subscribe(ctx, ws, tk.ID, []user.ID{alice, bob}); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.Subscribe(ctx, ws, tk.ID, nil); err != nil {
		t.Fatalf("empty subscribe: %v", err)
	}
	got, err := repo.Subscribers(ctx, ownerScope(f.pub, f.a), tk.ID)
	if err != nil || len(got) != 2 {
		t.Fatalf("subscribers = %v, %v, want 2", got, err)
	}
	// 別のプロジェクトのスコープでは読めない。
	if got, err := repo.Subscribers(ctx, ownerScope(f.priv, f.a), tk.ID); err != nil || len(got) != 0 {
		t.Errorf("other project: %v, %v", got, err)
	}
	if on, err := repo.IsSubscribed(ctx, ownerScope(f.priv, f.a), tk.ID, alice); err != nil || on {
		t.Errorf("other project IsSubscribed: %v, %v", on, err)
	}
	// 別のプロジェクトのスコープでは解除できない。
	if err := repo.Unsubscribe(ctx, ownerScope(f.priv, f.a), tk.ID, alice); err != nil {
		t.Fatal(err)
	}
	if on, err := repo.IsSubscribed(ctx, ownerScope(f.pub, f.a), tk.ID, alice); err != nil || !on {
		t.Errorf("alice after other project's unsubscribe: %v, %v", on, err)
	}
	for range 2 {
		if err := repo.Unsubscribe(ctx, ownerScope(f.pub, f.a), tk.ID, alice); err != nil {
			t.Fatal(err)
		}
	}
	if on, err := repo.IsSubscribed(ctx, ownerScope(f.pub, f.a), tk.ID, alice); err != nil || on {
		t.Errorf("alice after unsubscribe: %v, %v", on, err)
	}
}

// RemoveUser はそのワークスペースでのその人の購読と通知だけを消す。
func TestNotificationRepository_RemoveUser(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewNotificationRepository(f.gdb)
	tk := f.newTask(t, f.pub, 1, "通知")
	f.save(t, f.pub, tk)
	ws := workspace.ID(f.a.WorkspaceID())
	other := workspace.NewID()
	alice, bob := user.NewID(), user.NewID()
	actor := activity.ByPrincipal(bob.Principal())
	now := time.Now()
	ns := []notification.Notification{
		notification.New(ws, alice, notification.KindAssigned, tk.ID, comment.ID{}, false, actor, now),
		notification.New(ws, bob, notification.KindCommented, tk.ID, comment.NewID(), true, actor, now),
		notification.New(other, alice, notification.KindAssigned, task.NewID(), comment.ID{}, false, actor, now),
	}
	if err := repo.Insert(ctx, ns); err != nil {
		t.Fatal(err)
	}
	if err := repo.Insert(ctx, nil); err != nil {
		t.Fatalf("empty insert: %v", err)
	}
	if err := repo.Subscribe(ctx, ws, tk.ID, []user.ID{alice, bob}); err != nil {
		t.Fatal(err)
	}

	if err := repo.RemoveUser(ctx, ws, alice); err != nil {
		t.Fatal(err)
	}
	count := func(table, where string, args ...any) int64 {
		var n int64
		if err := f.gdb.Table(table).Where(where, args...).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count("notifications", "workspace_id = ? AND recipient_id = ?", uuid.UUID(ws), uuid.UUID(alice)); n != 0 {
		t.Errorf("alice's notifications in ws = %d, want 0", n)
	}
	if n := count("notifications", "workspace_id = ? AND recipient_id = ?", uuid.UUID(other), uuid.UUID(alice)); n != 1 {
		t.Errorf("alice's notifications in another workspace = %d, want 1", n)
	}
	if n := count("notifications", "recipient_id = ?", uuid.UUID(bob)); n != 1 {
		t.Errorf("bob's notifications = %d, want 1", n)
	}
	if got, err := repo.Subscribers(ctx, ownerScope(f.pub, f.a), tk.ID); err != nil || len(got) != 1 || got[0] != bob {
		t.Errorf("subscribers = %v, %v, want bob", got, err)
	}
}

// 通知を変えるときは通知の行だけを押さえ、タスクの行は押さえない(ロック順: 通知の行だけを変える操作は通知の行だけ)。
// 既読とスヌーズを解いた状態(ゼロ値)は NULL として書き戻す。
func TestNotificationRepository_UpdateLocksOnlyNotification(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewNotificationRepository(f.gdb)
	tk := f.newTask(t, f.pub, 1, "通知")
	f.save(t, f.pub, tk)
	now := time.Now().Truncate(time.Second)
	n := notification.New(workspace.ID(f.a.WorkspaceID()), f.alice.ID, notification.KindAssigned, tk.ID, comment.ID{}, false,
		activity.ByPrincipal(f.bob.ID.Principal()), now)
	n.ReadAt, n.SnoozedUntil = now, now.Add(time.Hour)
	if err := repo.Insert(ctx, []notification.Notification{n}); err != nil {
		t.Fatal(err)
	}
	nowait := func(table string, id uuid.UUID) error {
		var ids []uuid.UUID
		return f.gdb.Raw("SELECT id FROM "+table+" WHERE id = ? FOR UPDATE NOWAIT", id).Scan(&ids).Error
	}
	err := db.Tx{DB: f.gdb}.InTx(ctx, func(ctx context.Context) error {
		got, err := repo.FindForUpdate(ctx, f.a, n.ID)
		if err != nil {
			return err
		}
		if err := nowait("tasks", uuid.UUID(tk.ID)); err != nil {
			t.Errorf("task row is locked: %v", err)
		}
		var pgErr *pgconn.PgError
		if err := nowait("notifications", uuid.UUID(n.ID)); !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
			t.Errorf("notification row is not locked: %v", err)
		}
		got.ReadAt, got.SnoozedUntil = time.Time{}, time.Time{}
		return repo.Save(ctx, f.a, got)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindItem(ctx, f.a, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Notification.IsUnread() || !got.Notification.SnoozedUntil.IsZero() || got.TaskKey.String() != "PUB-1" {
		t.Errorf("after save = %+v", got)
	}
}
