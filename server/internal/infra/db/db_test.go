package db_test

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// txProbeRow はトランザクションの挙動を確かめるためだけのテスト専用テーブル。
type txProbeRow struct {
	ID   uint `gorm:"primaryKey"`
	Name string
}

var errRollback = errors.New("rollback")

func setup(t *testing.T) (*gorm.DB, db.Tx) {
	t.Helper()
	gdb := dbtest.New(t)
	if err := gdb.AutoMigrate(&txProbeRow{}); err != nil {
		t.Fatalf("migrate probe: %v", err)
	}
	// dbtest.New は呼び出しの先頭で TRUNCATE するので、AutoMigrate 後にもう一度空にする。
	if err := gdb.Exec("TRUNCATE tx_probe_rows RESTART IDENTITY").Error; err != nil {
		t.Fatalf("truncate probe: %v", err)
	}
	return gdb, db.Tx{DB: gdb}
}

func count(t *testing.T, gdb *gorm.DB) int64 {
	t.Helper()
	var n int64
	if err := gdb.Model(&txProbeRow{}).Count(&n).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

func insert(ctx context.Context, gdb *gorm.DB, name string) error {
	return db.Conn(ctx, gdb).Create(&txProbeRow{Name: name}).Error
}

func TestTx_RollsBackOnError(t *testing.T) {
	gdb, tx := setup(t)

	err := tx.InTx(context.Background(), func(ctx context.Context) error {
		if err := insert(ctx, gdb, "a"); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("err = %v, want errRollback", err)
	}
	if n := count(t, gdb); n != 0 {
		t.Fatalf("rows = %d, want 0", n)
	}
}

func TestTx_NestedJoinsOuter(t *testing.T) {
	gdb, tx := setup(t)

	err := tx.InTx(context.Background(), func(ctx context.Context) error {
		if err := tx.InTx(ctx, func(ctx context.Context) error {
			return insert(ctx, gdb, "inner")
		}); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("err = %v, want errRollback", err)
	}
	if n := count(t, gdb); n != 0 {
		t.Fatalf("rows = %d, want 0 (inner must join outer)", n)
	}
}
