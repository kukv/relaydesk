package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/app/realtime"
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
		{"too many subscriptions", realtime.ErrTooManySubscriptions, http.StatusTooManyRequests, api.ErrorCodeTooManyRequests},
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
