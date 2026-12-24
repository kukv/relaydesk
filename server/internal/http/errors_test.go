package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

func TestWriteError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   api.ErrorCode
	}{
		{"validation", domain.ErrValidation, http.StatusBadRequest, api.ErrorCodeValidation},
		{"not registered", errNotRegistered, http.StatusForbidden, api.ErrorCodeNotRegistered},
		{"account disabled", errAccountDisabled, http.StatusForbidden, api.ErrorCodeAccountDisabled},
		{"forbidden", domain.ErrForbidden, http.StatusForbidden, api.ErrorCodeForbidden},
		{"not found", domain.ErrNotFound, http.StatusNotFound, api.ErrorCodeNotFound},
		{"conflict", domain.ErrConflict, http.StatusConflict, api.ErrorCodeConflict},
		{"unauthenticated", domain.ErrUnauthenticated, http.StatusUnauthorized, api.ErrorCodeUnauthorized},
		{"internal", errors.New("boom: secret detail"), http.StatusInternalServerError, api.ErrorCodeInternal},
	}
	for _, tt := range tests {
		for _, wrapped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/wrapped=%t", tt.name, wrapped), func(t *testing.T) {
				err := tt.err
				if wrapped {
					err = fmt.Errorf("%w: x", tt.err)
				}
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

				WriteError(c, err)

				if w.Code != tt.wantStatus {
					t.Fatalf("status = %d, want %d", w.Code, tt.wantStatus)
				}
				var got api.Error
				if jerr := json.Unmarshal(w.Body.Bytes(), &got); jerr != nil {
					t.Fatal(jerr)
				}
				if got.Code != tt.wantCode {
					t.Errorf("code = %q, want %q", got.Code, tt.wantCode)
				}
				if tt.wantStatus == http.StatusInternalServerError {
					if got.Message != "internal error" || strings.Contains(w.Body.String(), "secret") {
						t.Errorf("message leaks cause: %q", got.Message)
					}
				}
				if tt.wantStatus == http.StatusBadRequest && !strings.Contains(got.Message, "validation failed") {
					t.Errorf("validation message = %q", got.Message)
				}
			})
		}
	}
}

// クライアントが要求を中断したことによる 500 は ERROR にしない。サーバ側の時間切れや、中断でない原因は ERROR のまま。
func TestWriteError_ClientCanceledIsNotLoggedAsError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancelExpired()

	tests := []struct {
		name      string
		ctx       context.Context
		err       error
		wantError bool
	}{
		{"client canceled", canceled, fmt.Errorf("resolve user: find user: %w", context.Canceled), false},
		{"server timeout", expired, fmt.Errorf("resolve user: %w", context.DeadlineExceeded), true},
		{"db down", context.Background(), errors.New("resolve user: connection refused"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
			defer slog.SetDefault(prev)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(tt.ctx)

			WriteError(c, tt.err)

			if w.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500", w.Code)
			}
			if got := strings.Contains(buf.String(), `"level":"ERROR"`); got != tt.wantError {
				t.Errorf("ERROR logged = %t, want %t; log: %s", got, tt.wantError, buf.String())
			}
		})
	}
}
