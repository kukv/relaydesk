package reqcancel_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/http/reqcancel"
)

func TestByClient(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancelExpired()

	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"canceled", canceled, fmt.Errorf("find user: %w", context.Canceled), true},
		{"canceled but cause is another error", canceled, errors.New("connection refused"), false},
		{"live context", context.Background(), context.Canceled, false},
		{"server timeout", expired, fmt.Errorf("find user: %w", context.DeadlineExceeded), false},
		{"timeout error under canceled context", canceled, context.DeadlineExceeded, false},
		{"deadline context with canceled error", expired, context.Canceled, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := reqcancel.ByClient(tt.ctx, tt.err); got != tt.want {
				t.Errorf("ByClient = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestLogError(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancelExpired()

	tests := []struct {
		name      string
		ctx       context.Context
		err       error
		wantLevel string
	}{
		{"client canceled", canceled, fmt.Errorf("resolve user: %w", context.Canceled), "DEBUG"},
		{"server timeout", expired, fmt.Errorf("resolve user: %w", context.DeadlineExceeded), "ERROR"},
		{"db down", context.Background(), errors.New("connection refused"), "ERROR"},
		{"canceled context but db down", canceled, errors.New("connection refused"), "ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
			defer slog.SetDefault(prev)

			reqcancel.LogError(tt.ctx, "internal error", tt.err, "path", "/x")

			if want := `"level":"` + tt.wantLevel + `"`; !strings.Contains(buf.String(), want) {
				t.Errorf("log = %s, want %s", buf.String(), want)
			}
			if !strings.Contains(buf.String(), `"path":"/x"`) {
				t.Errorf("log lacks attrs: %s", buf.String())
			}
		})
	}
}
