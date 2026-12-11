package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

type fakeFetcher struct {
	profile user.Profile
	err     error
	gotRaw  string
	gotWant user.AuthSubject
}

func (f *fakeFetcher) Fetch(_ context.Context, raw string, want user.AuthSubject) (user.Profile, error) {
	f.gotRaw, f.gotWant = raw, want
	return f.profile, f.err
}

// newSessionRouter は実 Service(インメモリ)で未登録の利用者を扱うルータを返す。
func newSessionRouter(t *testing.T, f *fakeFetcher) http.Handler {
	t.Helper()
	svc := appuser.NewService(usertest.NewUsers(), usertest.Tx{}, nil)
	return NewRouter(RouterDeps{
		API:  NewHandler(HandlerDeps{Profiles: f, Users: svc, Admins: svc}),
		Auth: Authenticate(fakeVerifier{}, svc),
		SPA:  testSPA,
	})
}

func post(r http.Handler, path, authorization string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.Header.Set("Authorization", authorization)
	r.ServeHTTP(w, req)
	return w
}

func TestPostSession_UnregisteredCanCall(t *testing.T) {
	name, _ := user.NewDisplayName("Alice")
	email, _ := user.NewEmail("a@example.com")
	f := &fakeFetcher{profile: user.Profile{DisplayName: name, Email: email, HasEmail: true, EmailVerified: true}}
	r := newSessionRouter(t, f)

	if w := do(r, "/api/me", "Bearer good"); w.Code != http.StatusForbidden {
		t.Fatalf("GET /api/me before session: got %d, want 403", w.Code)
	}
	w := post(r, "/api/session", "Bearer good")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var me struct {
		ID            string `json:"id"`
		DisplayName   string `json:"displayName"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"emailVerified"`
		SystemAdmin   bool   `json:"systemAdmin"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if me.DisplayName != "Alice" || me.Email != "a@example.com" || !me.EmailVerified || me.SystemAdmin {
		t.Errorf("got %+v", me)
	}
	if f.gotRaw != "good" || f.gotWant.String() != "sub-1" {
		t.Errorf("fetch args: raw %q want %q", f.gotRaw, f.gotWant)
	}
	// 登録後は GET /api/me が同じ利用者を返す。
	w = do(r, "/api/me", "Bearer good")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/me after session: got %d %s", w.Code, w.Body.String())
	}
}

func TestPostSession_UserInfoUnauthorized(t *testing.T) {
	r := newSessionRouter(t, &fakeFetcher{err: domain.ErrUnauthenticated})
	w := post(r, "/api/session", "Bearer good")
	if w.Code != http.StatusUnauthorized || errorCode(t, w) != "unauthorized" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}
