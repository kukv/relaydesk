package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

type fakeVerifier struct{}

func (fakeVerifier) Verify(_ context.Context, raw string) (user.AuthSubject, error) {
	if raw != "good" {
		return user.AuthSubject{}, domain.ErrUnauthenticated
	}
	return user.NewAuthSubject("sub-1")
}

type fakeResolver struct{ err error }

func (f fakeResolver) Resolve(_ context.Context, sub user.AuthSubject) (user.User, error) {
	if f.err != nil {
		return user.User{}, f.err
	}
	return user.User{ID: user.NewID(), Subject: sub}, nil
}

var testSPA = fstest.MapFS{"index.html": {Data: []byte("<html>spa</html>")}}

func newTestRouter(t *testing.T, resolverErr error) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	authCfg := config.AuthConfig{Issuer: "https://issuer", ClientID: "cid", RedirectURI: "http://localhost/cb", ExtraScopes: []string{"extra"}}
	return NewRouter(RouterDeps{
		API:  NewHandler(nil, nil, nil, nil, nil),
		Auth: Authenticate(fakeVerifier{}, fakeResolver{err: resolverErr}),
		SPA:  testSPA,
		PublicConfig: PublicConfig{
			Issuer:      authCfg.Issuer,
			ClientID:    authCfg.ClientID,
			RedirectURI: authCfg.RedirectURI,
			Scope:       authCfg.Scope(),
		},
	})
}

func do(r http.Handler, path, authorization string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	r.ServeHTTP(w, req)
	return w
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return body.Code
}

func TestRouter_Healthz(t *testing.T) {
	w := do(newTestRouter(t, nil), "/healthz", "")
	if w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
}

func TestRouter_ConfigJSON(t *testing.T) {
	w := do(newTestRouter(t, nil), "/config.json", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q", got)
	}
	var got PublicConfig
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := config.AuthConfig{ExtraScopes: []string{"extra"}}.Scope()
	if got.Scope != want || got.ClientID != "cid" || got.Issuer != "https://issuer" {
		t.Fatalf("got %+v, want scope %q", got, want)
	}
}

func TestRouter_APIRequiresToken(t *testing.T) {
	r := newTestRouter(t, nil)
	for _, authorization := range []string{"", "Bearer", "Bearer ", "Bearer bad"} {
		w := do(r, "/api/me", authorization)
		if w.Code != http.StatusUnauthorized || errorCode(t, w) != "unauthorized" {
			t.Errorf("%q: got %d %s", authorization, w.Code, w.Body.String())
		}
	}
}

func TestRouter_RegisteredUser(t *testing.T) {
	w := do(newTestRouter(t, nil), "/api/me", "Bearer good")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var me struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if _, err := user.ParseID(me.ID); err != nil {
		t.Errorf("id %q: %v", me.ID, err)
	}
}

func TestRouter_UnregisteredUser(t *testing.T) {
	w := do(newTestRouter(t, domain.ErrNotFound), "/api/me", "Bearer good")
	if w.Code != http.StatusForbidden || errorCode(t, w) != "not_registered" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestRouter_ResolverFailure(t *testing.T) {
	w := do(newTestRouter(t, errors.New("db down")), "/api/me", "Bearer good")
	if w.Code != http.StatusInternalServerError || errorCode(t, w) != "internal" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestRouter_UnknownAPI(t *testing.T) {
	w := do(newTestRouter(t, nil), "/api/nope", "")
	if w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestRouter_SPAFallback(t *testing.T) {
	w := do(newTestRouter(t, nil), "/some/page", "")
	if w.Code != http.StatusOK || w.Body.String() != "<html>spa</html>" {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
}
