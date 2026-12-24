package mcpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/http/inflight"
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

// JSON-RPC のバッチ(JSON 配列)は、版のヘッダの有無にかかわらず 400 で断り、道具を呼ばない。
func TestNewHandler_RejectsBatch(t *testing.T) {
	f := &fakes{view: sampleView()}
	h := NewHandler(Deps{Tokens: fakeTokens{id: testUser.ID}, Users: fakeUsers{u: testUser}, Tasks: tasksFake{f}, ResourceMetadataURL: metadataURL})
	batch := `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"ping"}]`
	for name, tc := range map[string]struct{ version, body string }{
		"版のヘッダ無し": {"", batch},
		"版のヘッダ有り": {"2025-03-26", batch},
		"先頭に空白":   {"", " \n\t" + batch},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer rdk_at_x")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if tc.version != "" {
				req.Header.Set("MCP-Protocol-Version", tc.version)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Errorf("got %d %q, want 400", w.Code, w.Body.String())
			}
		})
	}
	// 単一の要求は通る。
	if w := postMCP(h); w.Code != http.StatusOK {
		t.Errorf("single request: %d %s", w.Code, w.Body.String())
	}
}

// 同時に処理する要求は、プロセスごと・利用者ごとの上限までで、超えた要求は待たせず 429 にする。終わった要求の枠は戻る。
func TestLimitConcurrency(t *testing.T) {
	const maxTotal, maxPerUser = 4, 2
	a, b, c := user.NewID(), user.NewID(), user.NewID()
	release := make(chan struct{})
	entered := make(chan struct{}, 16)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
	})
	h := auth.RequireBearerToken(func(ctx context.Context, _ string, r *http.Request) (*auth.TokenInfo, error) {
		id, _ := user.ParseID(r.Header.Get("X-User"))
		return &auth.TokenInfo{UserID: id.String(), Expiration: time.Now().Add(time.Minute), Extra: map[string]any{userKey: user.User{ID: id}}}, nil
	}, nil)(limitConcurrency(inflight.NewLimiter(maxTotal, maxPerUser), inner))

	do := func(id user.ID) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer x")
		req.Header.Set("X-User", id.String())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	var wg sync.WaitGroup
	start := func(id user.ID) {
		wg.Add(1)
		go func() { defer wg.Done(); do(id) }()
		<-entered
	}
	start(a)
	start(a)
	if w := do(a); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("3rd request of one user: %d, want 429 with Retry-After", w.Code)
	}
	start(b)
	start(b)
	// プロセスの上限(4)に達したので、枠の余っている利用者も断る。
	if w := do(c); w.Code != http.StatusTooManyRequests {
		t.Errorf("over the process limit: %d, want 429", w.Code)
	}
	close(release)
	wg.Wait()
	// 終わったあとは、また通る。
	release = make(chan struct{})
	close(release)
	if w := do(c); w.Code != http.StatusOK {
		t.Errorf("after release: %d, want 200", w.Code)
	}
}

// 要求を一斉に送っても、処理中の数がプロセスの上限を超えない。
func TestLimitConcurrency_NeverExceedsLimit(t *testing.T) {
	const maxTotal = 3
	var inFlight, peak atomic.Int32
	inner := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			continue
		}
		time.Sleep(5 * time.Millisecond)
	})
	l := inflight.NewLimiter(maxTotal, maxTotal)
	h := auth.RequireBearerToken(func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{Expiration: time.Now().Add(time.Minute), Extra: map[string]any{userKey: user.User{ID: user.NewID()}}}, nil
	}, nil)(limitConcurrency(l, inner))
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			req.Header.Set("Authorization", "Bearer x")
			h.ServeHTTP(httptest.NewRecorder(), req)
		}()
	}
	wg.Wait()
	if got := peak.Load(); got > maxTotal || got == 0 {
		t.Errorf("peak in flight = %d, want 1..%d", got, maxTotal)
	}
	// 終わった要求の枠はすべて戻っている(1 人で全部取れる)。
	id := user.NewID()
	for i := range maxTotal {
		if !l.Acquire(id) {
			t.Fatalf("slot %d is still taken after all requests finished", i)
		}
	}
}
