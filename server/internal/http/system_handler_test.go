package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// tokenVerifier はトークン文字列をそのまま subject にする。
type tokenVerifier struct{}

func (tokenVerifier) Verify(_ context.Context, raw string) (user.AuthSubject, error) {
	if raw == "" {
		return user.AuthSubject{}, domain.ErrUnauthenticated
	}
	return user.NewAuthSubject(raw)
}

func seedUser(t *testing.T, repo *usertest.Users, sub, name, email string, admin bool) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject(sub)
	n, _ := user.NewDisplayName(name)
	e, _ := user.NewEmail(email)
	u := user.Register(s, user.Profile{DisplayName: n, Email: e, HasEmail: true, EmailVerified: true})
	if admin {
		u = u.GrantSystemAdmin()
	}
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func newSystemRouter(t *testing.T) (http.Handler, map[string]user.User) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := usertest.NewUsers()
	users := map[string]user.User{
		"admin":  seedUser(t, repo, "admin", "Admin", "admin@example.com", true),
		"admin2": seedUser(t, repo, "admin2", "Admin2", "admin2@example.com", true),
		"member": seedUser(t, repo, "member", "Member", "member@example.com", false),
	}
	svc := appuser.NewService(repo, usertest.Tx{}, nil)
	return NewRouter(RouterDeps{
		API:  NewHandler(HandlerDeps{Users: svc, Admins: svc}),
		Auth: Authenticate(tokenVerifier{}, svc),
		SPA:  testSPA,
	}), users
}

func request(r http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	r.ServeHTTP(w, req)
	return w
}

func TestSystemAdmins_List(t *testing.T) {
	r, _ := newSystemRouter(t)
	w := request(r, http.MethodGet, "/api/system/admins", "admin", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var list []struct {
		DisplayName string `json:"displayName"`
		Email       string `json:"email"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 2 || list[0].Email != "admin@example.com" {
		t.Errorf("got %s, %v", w.Body.String(), err)
	}
	if w := request(r, http.MethodGet, "/api/system/admins", "member", ""); w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
		t.Errorf("member: got %d %s", w.Code, w.Body.String())
	}
	if w := request(r, http.MethodGet, "/api/system/admins", "stranger", ""); w.Code != http.StatusForbidden || errorCode(t, w) != "not_registered" {
		t.Errorf("unregistered: got %d %s", w.Code, w.Body.String())
	}
}

func TestSystemAdmins_Add(t *testing.T) {
	r, _ := newSystemRouter(t)
	w := request(r, http.MethodPost, "/api/system/admins", "admin", `{"email":"Member@Example.com"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var got struct {
		DisplayName string `json:"displayName"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.DisplayName != "Member" {
		t.Errorf("got %s, %v", w.Body.String(), err)
	}
	cases := []struct {
		name, token, body string
		status            int
	}{
		{"unknown email", "admin", `{"email":"nobody@example.com"}`, http.StatusNotFound},
		{"invalid email", "admin", `{"email":"nope"}`, http.StatusBadRequest},
		{"missing body", "admin", ``, http.StatusBadRequest},
		{"not admin", "stranger", `{"email":"admin@example.com"}`, http.StatusForbidden},
	}
	for _, c := range cases {
		if w := request(r, http.MethodPost, "/api/system/admins", c.token, c.body); w.Code != c.status {
			t.Errorf("%s: got %d %s, want %d", c.name, w.Code, w.Body.String(), c.status)
		}
	}
}

func TestSystemAdmins_Remove(t *testing.T) {
	r, users := newSystemRouter(t)
	path := func(u user.User) string { return "/api/system/admins/" + u.ID.String() }

	if w := request(r, http.MethodDelete, path(users["member"]), "admin", ""); w.Code != http.StatusNotFound {
		t.Errorf("non-admin target: got %d", w.Code)
	}
	if w := request(r, http.MethodDelete, path(users["admin2"]), "member", ""); w.Code != http.StatusForbidden {
		t.Errorf("member actor: got %d", w.Code)
	}
	if w := request(r, http.MethodDelete, "/api/system/admins/not-a-uuid", "admin", ""); w.Code != http.StatusBadRequest {
		t.Errorf("bad id: got %d", w.Code)
	}
	if w := request(r, http.MethodDelete, path(users["admin2"]), "admin", ""); w.Code != http.StatusNoContent {
		t.Fatalf("remove: got %d %s", w.Code, w.Body.String())
	}
	w := request(r, http.MethodDelete, path(users["admin"]), "admin", "")
	if w.Code != http.StatusConflict || errorCode(t, w) != "conflict" {
		t.Errorf("last admin: got %d %s", w.Code, w.Body.String())
	}
}

func TestAuthenticate_DisabledUserIs403(t *testing.T) {
	r, _ := newSystemRouter(t)
	if w := request(r, http.MethodPost, "/api/system/disabled-users", "admin", `{"email":"member@example.com"}`); w.Code != http.StatusCreated {
		t.Fatalf("disable: got %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/me", "/api/workspaces", "/api/system/admins"} {
		w := request(r, http.MethodGet, path, "member", "")
		if w.Code != http.StatusForbidden || errorCode(t, w) != "account_disabled" {
			t.Errorf("%s: got %d %s", path, w.Code, w.Body.String())
		}
	}
	// 無効の利用者はセッションの同期(POST /api/session)もできない。
	if w := request(r, http.MethodPost, "/api/session", "member", ""); w.Code != http.StatusForbidden || errorCode(t, w) != "account_disabled" {
		t.Errorf("POST /api/session: got %d %s", w.Code, w.Body.String())
	}
	// 無効にした管理者も同じく 403。管理者の一覧では disabled で見分けられる。
	if w := request(r, http.MethodPost, "/api/system/disabled-users", "admin", `{"email":"admin2@example.com"}`); w.Code != http.StatusCreated {
		t.Fatalf("disable admin2: got %d %s", w.Code, w.Body.String())
	}
	w := request(r, http.MethodGet, "/api/system/admins", "admin", "")
	var admins []struct {
		Email    string `json:"email"`
		Disabled bool   `json:"disabled"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &admins); err != nil || len(admins) != 2 ||
		admins[0].Email != "admin@example.com" || admins[0].Disabled || !admins[1].Disabled {
		t.Errorf("admins: got %s, %v", w.Body.String(), err)
	}
	if w := request(r, http.MethodGet, "/api/system/admins", "admin2", ""); w.Code != http.StatusForbidden || errorCode(t, w) != "account_disabled" {
		t.Errorf("disabled admin: got %d %s", w.Code, w.Body.String())
	}
}

func TestSystemAPI_DisabledUsers(t *testing.T) {
	r, users := newSystemRouter(t)
	const path = "/api/system/disabled-users"

	if w := request(r, http.MethodGet, path, "member", ""); w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
		t.Errorf("member list: got %d %s", w.Code, w.Body.String())
	}
	w := request(r, http.MethodPost, path, "admin", `{"email":"Member@Example.com"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("disable: got %d %s", w.Code, w.Body.String())
	}
	var got struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
		Email       string `json:"email"`
		DisabledAt  string `json:"disabledAt"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.ID != users["member"].ID.String() || got.DisabledAt == "" {
		t.Errorf("got %s, %v", w.Body.String(), err)
	}

	w = request(r, http.MethodGet, path, "admin", "")
	var list []struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	}
	if w.Code != http.StatusOK {
		t.Fatalf("list: got %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Email != "member@example.com" {
		t.Errorf("list: got %s, %v", w.Body.String(), err)
	}

	cases := []struct {
		name, method, target, token, body string
		status                            int
		code                              string
	}{
		{"self", http.MethodPost, path, "admin", `{"email":"admin@example.com"}`, http.StatusBadRequest, "validation"},
		{"unknown email", http.MethodPost, path, "admin", `{"email":"nobody@example.com"}`, http.StatusNotFound, "not_found"},
		{"invalid email", http.MethodPost, path, "admin", `{"email":"nope"}`, http.StatusBadRequest, "validation"},
		{"enable unknown", http.MethodDelete, path + "/" + user.NewID().String(), "admin", "", http.StatusNotFound, "not_found"},
		{"enable bad id", http.MethodDelete, path + "/not-a-uuid", "admin", "", http.StatusBadRequest, "validation"},
	}
	for _, c := range cases {
		w := request(r, c.method, c.target, c.token, c.body)
		if w.Code != c.status || errorCode(t, w) != c.code {
			t.Errorf("%s: got %d %s, want %d %s", c.name, w.Code, w.Body.String(), c.status, c.code)
		}
	}

	if w := request(r, http.MethodDelete, path+"/"+users["member"].ID.String(), "admin", ""); w.Code != http.StatusNoContent {
		t.Fatalf("enable: got %d %s", w.Code, w.Body.String())
	}
	if w := request(r, http.MethodGet, "/api/me", "member", ""); w.Code != http.StatusOK {
		t.Errorf("enabled member /api/me: got %d %s", w.Code, w.Body.String())
	}
	w = request(r, http.MethodGet, path, "admin", "")
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 0 {
		t.Errorf("list after enable: got %s, %v", w.Body.String(), err)
	}
}
