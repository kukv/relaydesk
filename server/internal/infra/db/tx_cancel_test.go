package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// 最後のクエリの後、コミットの前に ctx が取り消されたときも、原因が context.Canceled だと分かるエラーを返す。
func TestInTx_CanceledBeforeCommit(t *testing.T) {
	gdb := dbtest.New(t)
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err = db.Tx{DB: gdb}.InTx(ctx, func(context.Context) error {
		cancel()
		// database/sql が裏で巻き戻し、接続を返すのを待つ。
		for deadline := time.Now().Add(5 * time.Second); sqlDB.Stats().InUse > 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("transaction is not rolled back")
			}
		}
		return nil
	})

	if !errors.Is(err, context.Canceled) {
		t.Errorf("InTx = %v, want context.Canceled", err)
	}
}
