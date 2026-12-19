// Package dbtest はテスト専用の DB ヘルパ。テストからのみ import する。
package dbtest

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/infra/db"
)

var (
	once    sync.Once
	shared  *gorm.DB
	dsn     string
	initErr error
)

// start は postgres:18-alpine を起動し、AutoMigrate 済みの DB を shared に入れる。
// コンテナはテストバイナリが終了するまで残り、testcontainers の Ryuk が回収する
// (CI は Ryuk を止めているので、ランナーごと捨てる)。
func start() error {
	ctx := context.Background()
	ctr, err := tcpostgres.Run(ctx, "postgres:18-alpine",
		tcpostgres.WithDatabase("relaydesk"),
		tcpostgres.WithUsername("relaydesk"),
		tcpostgres.WithPassword("relaydesk"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		return fmt.Errorf("start postgres container: %w", err)
	}
	dsn, err = ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		_ = testcontainers.TerminateContainer(ctr)
		return fmt.Errorf("connection string: %w", err)
	}
	gdb, err := db.Open(dsn)
	if err != nil {
		_ = testcontainers.TerminateContainer(ctr)
		return fmt.Errorf("open db: %w", err)
	}
	shared = gdb
	return nil
}

// New はテストバイナリで共有する DB を返す。コンテナは最初の呼び出しで 1 度だけ起動し、
// 呼び出すたびに全テーブルを TRUNCATE して空の状態にする。
// 同じ DB を使い回すため t.Parallel() との併用は不可。
func New(t *testing.T) *gorm.DB {
	t.Helper()
	once.Do(func() { initErr = start() })
	if initErr != nil {
		t.Fatalf("dbtest: %v", initErr)
	}
	tables, err := shared.Migrator().GetTables()
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	if len(tables) == 0 {
		return shared
	}
	quoted := make([]string, len(tables))
	for i, name := range tables {
		quoted[i] = `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	}
	if err := shared.Exec("TRUNCATE " + strings.Join(quoted, ", ") + " RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("truncate: %v", err)
	}
	return shared
}

// emptySeq は EmptyDSN が作る DB の名前の連番。
var emptySeq atomic.Int64

// EmptyDSN は共有のコンテナに表の無い DB を新しく作り、その接続文字列を返す。DB はテストの終わりに消す
// (接続が残っていても消す)。migrate を流さない接続を確かめるためのもの。
func EmptyDSN(t *testing.T) string {
	t.Helper()
	once.Do(func() { initErr = start() })
	if initErr != nil {
		t.Fatalf("dbtest: %v", initErr)
	}
	name := fmt.Sprintf("empty_%d", emptySeq.Add(1))
	if err := shared.Exec(`CREATE DATABASE "` + name + `"`).Error; err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		if err := shared.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`).Error; err != nil {
			t.Errorf("drop database: %v", err)
		}
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

var (
	mcpOnce sync.Once
	mcpDB   *gorm.DB
	mcpErr  error
)

// openMCP は共有のコンテナに mcp モードのロール(db.MCPRole)が無ければ作り、そのロールで migrate を流さずに接続する。
// ロールはクラスタ全体のものなので、作った後は同じコンテナのどの DB にもある。
func openMCP() error {
	var exists bool
	if err := shared.Raw("SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = ?)", db.MCPRole).Scan(&exists).Error; err != nil {
		return fmt.Errorf("find role: %w", err)
	}
	if !exists {
		if err := shared.Exec(`CREATE ROLE "` + db.MCPRole + `" LOGIN PASSWORD '` + db.MCPRole + `'`).Error; err != nil {
			return fmt.Errorf("create role: %w", err)
		}
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return fmt.Errorf("parse dsn: %w", err)
	}
	u.User = url.UserPassword(db.MCPRole, db.MCPRole)
	gdb, err := db.Open(u.String(), db.WithoutMigrate())
	if err != nil {
		return fmt.Errorf("open mcp db: %w", err)
	}
	mcpDB = gdb
	return nil
}

// NewMCP は New と同じ空の共有の DB(所有者の接続)と、同じ DB に mcp モードのロールで接続した、付与を絞った接続を返す。
// 呼ぶたびに付与を一覧どおりに揃え直す(前のテストが付与を変えていても戻る)。絞った接続はテストバイナリで共有する。
func NewMCP(t *testing.T) (owner, restricted *gorm.DB) {
	t.Helper()
	owner = New(t)
	mcpOnce.Do(func() { mcpErr = openMCP() })
	if mcpErr != nil {
		t.Fatalf("dbtest: %v", mcpErr)
	}
	if err := db.ApplyMCPGrantsForTest(owner); err != nil {
		t.Fatalf("apply mcp grants: %v", err)
	}
	return owner, mcpDB
}
