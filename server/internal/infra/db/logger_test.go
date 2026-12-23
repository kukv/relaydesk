package db_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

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
