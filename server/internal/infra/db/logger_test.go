package db_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func TestLogger_CanceledIsNotError(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantError bool
	}{
		{"canceled", fmt.Errorf("failed to connect: failed SASL auth: %w", context.Canceled), false},
		{"deadline exceeded", fmt.Errorf("query: %w", context.DeadlineExceeded), true},
		{"db down", errors.New("failed to connect: connection refused"), true},
	}
	for _, tt := range tests {
		for _, viaLogMode := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/logMode=%t", tt.name, viaLogMode), func(t *testing.T) {
				var buf bytes.Buffer
				l := db.NewLogger(slog.New(slog.NewJSONHandler(&buf, nil)))
				if viaLogMode {
					// GORM は Session などで LogMode を呼ぶ。その後も同じ扱いになる。
					l = l.LogMode(logger.Warn)
				}

				l.Trace(context.Background(), time.Now(), func() (string, int64) { return "SELECT 1", -1 }, tt.err)

				got := strings.Contains(buf.String(), `"level":"ERROR"`)
				if got != tt.wantError {
					t.Errorf("ERROR logged = %t, want %t; log: %s", got, tt.wantError, buf.String())
				}
			})
		}
	}
}

// SQL のバインド値(auth_subject など)は、失敗したクエリのログにも出さない。Scan は GORM が別のロガー(logger.Recorder)に
// 差し替えて SQL を組み立てるので、分けて確かめる。
func TestLogger_BindValuesAreNotLogged(t *testing.T) {
	conn, err := sql.Open("pgx", "postgres://u@127.0.0.1:1/x") // 繋がらないので、クエリは必ず失敗して記録される。
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	const secret = "secret-subject"
	for name, run := range map[string]func(q *gorm.DB, dest any) error{
		"find": func(q *gorm.DB, dest any) error { return q.Find(dest).Error },
		"scan": func(q *gorm.DB, dest any) error { return q.Scan(dest).Error },
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{
				DisableAutomaticPing: true, Logger: db.NewLogger(slog.New(slog.NewJSONHandler(&buf, nil))),
			})
			if err != nil {
				t.Fatal(err)
			}

			var rows []map[string]any
			if err := run(gdb.Table("users").Where("auth_subject = ?", secret), &rows); err == nil {
				t.Fatal("query succeeded, want a connection error")
			}

			if !strings.Contains(buf.String(), "auth_subject = ") {
				t.Fatalf("query is not logged: %s", buf.String())
			}
			if strings.Contains(buf.String(), secret) {
				t.Errorf("bind value is logged: %s", buf.String())
			}
		})
	}
}
