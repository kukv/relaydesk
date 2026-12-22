package db_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kukv/relaydesk/server/internal/app"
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

// pgErr は SQLSTATE が code の PostgreSQL のエラーを返す。
func pgErr(code string) error { return &pgconn.PgError{Code: code} }

func TestTx_RetriesDeadlock(t *testing.T) {
	gdb, tx := setup(t)
	if err := gdb.Create(&[]txProbeRow{{Name: "a"}, {Name: "b"}}).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}

	var calls atomic.Int32
	var bothLocked sync.WaitGroup
	bothLocked.Add(2)
	// lockBoth は first → second の順に行を FOR UPDATE する。1 回目の試行では、1 行目を取った後で相手も
	// 1 行目を取るまで待ち、必ずデッドロックにする。
	lockBoth := func(first, second uint) error {
		attempt := 0
		return tx.InTx(context.Background(), func(ctx context.Context) error {
			calls.Add(1)
			attempt++
			var a, b txProbeRow // GORM は読み先の主キーを条件に足すので、行ごとに別の変数で読む。
			if err := db.Conn(ctx, gdb).Clauses(clause.Locking{Strength: "UPDATE"}).First(&a, first).Error; err != nil {
				return err
			}
			if attempt == 1 {
				bothLocked.Done()
				bothLocked.Wait()
			}
			return db.Conn(ctx, gdb).Clauses(clause.Locking{Strength: "UPDATE"}).First(&b, second).Error
		})
	}

	errs := make(chan error, 2)
	go func() { errs <- lockBoth(1, 2) }()
	go func() { errs <- lockBoth(2, 1) }()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
	}
	if n := calls.Load(); n != 3 {
		t.Fatalf("calls = %d, want 3", n)
	}
}

func TestTx_RetriesSerializationFailure(t *testing.T) {
	gdb, tx := setup(t)

	calls := 0
	err := tx.InTx(context.Background(), func(ctx context.Context) error {
		calls++
		name := "attempt" + strconv.Itoa(calls)
		if err := insert(ctx, gdb, name); err != nil {
			return err
		}
		if calls == 1 {
			return pgErr("40001")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	var rows []txProbeRow
	if err := gdb.Find(&rows).Error; err != nil {
		t.Fatalf("find: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "attempt2" {
		t.Fatalf("rows = %+v, want only attempt2", rows)
	}
}

func TestTx_GivesUpAfterThreeAttempts(t *testing.T) {
	_, tx := setup(t)

	calls := 0
	err := tx.InTx(context.Background(), func(context.Context) error {
		calls++
		return pgErr("40P01")
	})
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "40P01" {
		t.Fatalf("err = %v, want PgError 40P01", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestTx_DoesNotRetryOtherErrors(t *testing.T) {
	_, tx := setup(t)

	calls := 0
	err := tx.InTx(context.Background(), func(context.Context) error {
		calls++
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("err = %v, want errRollback", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestTx_NestedRetriesAtOuterOnly(t *testing.T) {
	_, tx := setup(t)

	outer, inner := 0, 0
	err := tx.InTx(context.Background(), func(ctx context.Context) error {
		outer++
		return tx.InTx(ctx, func(context.Context) error {
			inner++
			if inner == 1 {
				return pgErr("40001")
			}
			return nil
		})
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if outer != 2 || inner != 2 {
		t.Fatalf("outer = %d, inner = %d, want 2 and 2", outer, inner)
	}
}

func TestTx_DoesNotRetryAfterCancel(t *testing.T) {
	_, tx := setup(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	err := tx.InTx(ctx, func(context.Context) error {
		calls++
		cancel()
		return pgErr("40001")
	})
	if err == nil {
		t.Fatal("err = nil, want error")
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestTx_AfterCommitRunsOnceAfterCommit(t *testing.T) {
	gdb, tx := setup(t)

	calls, ran := 0, 0
	var seen int64
	err := tx.InTx(context.Background(), func(ctx context.Context) error {
		calls++
		if err := insert(ctx, gdb, "a"); err != nil {
			return err
		}
		app.AfterCommit(ctx, func() {
			ran++
			seen = count(t, gdb) // トランザクションの外の接続から読む。
		})
		if calls == 1 {
			return pgErr("40001")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if ran != 1 {
		t.Fatalf("after-commit ran %d times, want 1", ran)
	}
	if seen != 1 {
		t.Fatalf("rows seen after commit = %d, want 1", seen)
	}
}

func TestTx_AfterCommitSkippedOnRollback(t *testing.T) {
	_, tx := setup(t)

	ran := false
	err := tx.InTx(context.Background(), func(ctx context.Context) error {
		app.AfterCommit(ctx, func() { ran = true })
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("err = %v, want errRollback", err)
	}
	if ran {
		t.Fatal("after-commit ran on rollback")
	}
}

// SAVEPOINT の中の失敗は、その中の書き込みと AfterCommit だけを巻き戻し、外側のトランザクションは続けてコミットできる。
// SQL のエラーで中断した状態からも戻れる。
func TestTx_InSavepoint(t *testing.T) {
	gdb, tx := setup(t)

	var ran []string
	err := tx.InTx(context.Background(), func(ctx context.Context) error {
		if err := insert(ctx, gdb, "outer"); err != nil {
			return err
		}
		if err := tx.InSavepoint(ctx, func(ctx context.Context) error {
			app.AfterCommit(ctx, func() { ran = append(ran, "kept") })
			return insert(ctx, gdb, "kept")
		}); err != nil {
			return err
		}
		err := tx.InSavepoint(ctx, func(ctx context.Context) error {
			app.AfterCommit(ctx, func() { ran = append(ran, "dropped") })
			if err := insert(ctx, gdb, "dropped"); err != nil {
				return err
			}
			// 一意制約違反で、トランザクションを中断の状態にする。
			return db.Conn(ctx, gdb).Exec("INSERT INTO tx_probe_rows (id, name) VALUES (1, 'dup')").Error
		})
		if err == nil {
			t.Error("savepoint: err = nil, want the duplicate key error")
		}
		return insert(ctx, gdb, "after")
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	var names []string
	if err := gdb.Model(&txProbeRow{}).Order("id").Pluck("name", &names).Error; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"outer", "kept", "after"}) {
		t.Errorf("rows = %v, want [outer kept after]", names)
	}
	if !slices.Equal(ran, []string{"kept"}) {
		t.Errorf("after-commit ran = %v, want [kept]", ran)
	}
	if err := tx.InSavepoint(context.Background(), func(context.Context) error { return nil }); err == nil {
		t.Error("outside a transaction: err = nil, want an error")
	}
}

// mcp モードは DDL の権限を持たないので、WithoutMigrate なら表を作らない(AutoMigrate もデータ移行も流さない)。
func TestOpen_WithoutMigrate(t *testing.T) {
	gdb, err := db.Open(dbtest.EmptyDSN(t), db.WithoutMigrate())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := gdb.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	tables, err := gdb.Migrator().GetTables()
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 0 {
		t.Errorf("tables = %v, want none", tables)
	}
}

// 既定の Open は表を作る(WithoutMigrate との違いを確かめる)。
func TestOpen_Migrates(t *testing.T) {
	gdb, err := db.Open(dbtest.EmptyDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := gdb.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if !gdb.Migrator().HasTable("oauth_tokens") || !gdb.Migrator().HasTable("data_migrations") {
		t.Error("migrate が表を作っていない")
	}
}

// WithMaxOpenConns を渡すと、同時に処理する問い合わせが多くても、開く接続の数が上限を超えない(超えた分は空きを待つ)。
func TestOpen_WithMaxOpenConns(t *testing.T) {
	const limit = 3
	gdb, err := db.Open(dbtest.EmptyDSN(t), db.WithoutMigrate(), db.WithMaxOpenConns(limit))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	var peak atomic.Int64
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := gdb.Exec("SELECT pg_sleep(0.02)").Error; err != nil {
				t.Error(err)
			}
			if n := int64(sqlDB.Stats().OpenConnections); n > peak.Load() {
				peak.Store(n)
			}
		}()
	}
	wg.Wait()
	if got := peak.Load(); got > limit {
		t.Errorf("open connections peaked at %d, want <= %d", got, limit)
	}
	if got := sqlDB.Stats().MaxOpenConnections; got != limit {
		t.Errorf("MaxOpenConnections = %d, want %d", got, limit)
	}
}
