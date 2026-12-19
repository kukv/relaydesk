package mcpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

type fakeTokens struct{ id user.ID }

func (f fakeTokens) Authenticate(context.Context, string) (user.ID, error) { return f.id, nil }

type fakeUsers struct {
	u   user.User
	err error
}

func (f fakeUsers) Find(context.Context, user.ID) (user.User, error) { return f.u, f.err }

const metadataURL = "https://relaydesk.example/.well-known/oauth-protected-resource"

func postMCP(h http.Handler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer rdk_at_x")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// トークンは正しくても利用者の行が無ければ 401、利用者の読み取りが内部のエラーなら 500 で、本文は固定の文
// (内部のエラーの中身を出さない)。
func TestNewHandler_UserResolution(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantBody   string
	}{
		{"利用者の行が無い", fmt.Errorf("%w: user", domain.ErrNotFound), http.StatusUnauthorized, "invalid token: invalid or missing token\n"},
		{"内部のエラー", errors.New("pq: password authentication failed for user relaydesk"), http.StatusInternalServerError, "internal error\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(Deps{Tokens: fakeTokens{id: user.NewID()}, Users: fakeUsers{err: tc.err}, ResourceMetadataURL: metadataURL})
			w := postMCP(h)
			if w.Code != tc.wantStatus || w.Body.String() != tc.wantBody {
				t.Errorf("got %d %q, want %d %q", w.Code, w.Body.String(), tc.wantStatus, tc.wantBody)
			}
			if tc.wantStatus == http.StatusUnauthorized {
				if got, want := w.Header().Get("WWW-Authenticate"), `Bearer error="invalid_token", resource_metadata="`+metadataURL+`"`; got != want {
					t.Errorf("WWW-Authenticate = %q, want %q", got, want)
				}
			}
		})
	}
}
