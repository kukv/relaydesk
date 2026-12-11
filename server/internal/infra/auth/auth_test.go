package auth_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v4/jwa"
	"github.com/lestrrat-go/jwx/v4/jwk"
	"github.com/lestrrat-go/jwx/v4/jwt"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/auth"
)

const (
	testIssuer   = "https://idp.test"
	testAudience = "relaydesk"
	testKID      = "k1"
)

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func jwksServer(t *testing.T, pub *rsa.PublicKey) *httptest.Server {
	t.Helper()
	key, err := jwk.Import[jwk.Key](pub)
	if err != nil {
		t.Fatal(err)
	}
	_ = key.Set(jwk.KeyIDKey, testKID)
	_ = key.Set(jwk.AlgorithmKey, jwa.RS256())
	set := jwk.NewSet()
	_ = set.AddKey(key)
	body, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type claims struct {
	iss, aud, sub string
	exp           time.Time
	noExp, noSub  bool
}

func validClaims() claims {
	return claims{iss: testIssuer, aud: testAudience, sub: "user-1", exp: time.Now().Add(time.Hour)}
}

func sign(t *testing.T, c claims, alg jwa.SignatureAlgorithm, signer any, kid string) string {
	t.Helper()
	b := jwt.NewBuilder().Issuer(c.iss).Audience([]string{c.aud})
	if !c.noSub {
		b = b.Subject(c.sub)
	}
	if !c.noExp {
		b = b.Expiration(c.exp)
	}
	tok, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	key, err := jwk.Import[jwk.Key](signer)
	if err != nil {
		t.Fatal(err)
	}
	if kid != "" {
		_ = key.Set(jwk.KeyIDKey, kid)
	}
	raw, err := jwt.Sign(tok, jwt.WithKey(alg, key))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestVerify_Valid(t *testing.T) {
	priv := newKey(t)
	srv := jwksServer(t, &priv.PublicKey)
	v, err := auth.NewVerifier(t.Context(), srv.URL, testIssuer, testAudience)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := v.Verify(t.Context(), sign(t, validClaims(), jwa.RS256(), priv, testKID))
	if err != nil {
		t.Fatal(err)
	}
	if sub.String() != "user-1" {
		t.Errorf("sub = %q", sub.String())
	}
}

func TestVerify_Rejects(t *testing.T) {
	priv := newKey(t)
	other := newKey(t)
	srv := jwksServer(t, &priv.PublicKey)
	v, err := auth.NewVerifier(t.Context(), srv.URL, testIssuer, testAudience)
	if err != nil {
		t.Fatal(err)
	}

	mod := func(f func(*claims)) claims { c := validClaims(); f(&c); return c }
	tests := map[string]string{
		"wrong key":   sign(t, validClaims(), jwa.RS256(), other, testKID),
		"hs256":       sign(t, validClaims(), jwa.HS256(), []byte("0123456789abcdef0123456789abcdef"), testKID),
		"wrong iss":   sign(t, mod(func(c *claims) { c.iss = "https://evil.test" }), jwa.RS256(), priv, testKID),
		"wrong aud":   sign(t, mod(func(c *claims) { c.aud = "other" }), jwa.RS256(), priv, testKID),
		"expired":     sign(t, mod(func(c *claims) { c.exp = time.Now().Add(-time.Hour) }), jwa.RS256(), priv, testKID),
		"no exp":      sign(t, mod(func(c *claims) { c.noExp = true }), jwa.RS256(), priv, testKID),
		"no sub":      sign(t, mod(func(c *claims) { c.noSub = true }), jwa.RS256(), priv, testKID),
		"unknown kid": sign(t, validClaims(), jwa.RS256(), priv, "nope"),
		"not a jwt":   "garbage",
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := v.Verify(t.Context(), raw)
			if !errors.Is(err, domain.ErrUnauthenticated) {
				t.Errorf("err = %v, want ErrUnauthenticated", err)
			}
		})
	}
}

func userInfoServer(t *testing.T, status int, body string, gotAuth *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotAuth != nil {
			*gotAuth = r.Header.Get("Authorization")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testSubject(t *testing.T) user.AuthSubject {
	t.Helper()
	s, err := user.NewAuthSubject("user-1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestUserInfo_SubjectMismatch(t *testing.T) {
	for name, body := range map[string]string{
		"different": `{"sub":"someone-else","name":"Bob"}`,
		"missing":   `{"name":"Bob"}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := userInfoServer(t, 200, body, nil)
			_, err := auth.NewUserInfoClient(srv.URL, srv.Client()).Fetch(t.Context(), "t", testSubject(t))
			if !errors.Is(err, domain.ErrUnauthenticated) {
				t.Errorf("err = %v, want ErrUnauthenticated", err)
			}
		})
	}
}

func TestUserInfo_Fetch(t *testing.T) {
	var gotAuth string
	srv := userInfoServer(t, 200, `{"sub":"user-1","email":"Bob@Example.com","email_verified":true,"name":"Bob"}`, &gotAuth)
	p, err := auth.NewUserInfoClient(srv.URL, srv.Client()).Fetch(t.Context(), "tok123", testSubject(t))
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer tok123" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	e, ok := p.VerifiedEmail()
	if !ok || e.String() != "bob@example.com" {
		t.Errorf("VerifiedEmail = %q, %v", e.String(), ok)
	}
	if p.DisplayName.String() != "Bob" {
		t.Errorf("name = %q", p.DisplayName.String())
	}
}

func TestUserInfo_Variants(t *testing.T) {
	tests := []struct {
		name, body, wantName string
		wantHasEmail         bool
		wantVerified         bool
	}{
		{"preferred_username", `{"sub":"user-1","email":"a@b.c","preferred_username":"bobby"}`, "bobby", true, false},
		{"email local part", `{"sub":"user-1","email":"carol@b.c","email_verified":false}`, "carol", true, false},
		{"no email", `{"sub":"user-1","name":"Dave"}`, "Dave", false, false},
		{"invalid email", `{"sub":"user-1","email":"nope","email_verified":true,"name":"Eve"}`, "Eve", false, false},
		{"email_verified 文字列 true", `{"sub":"user-1","email":"a@b.c","email_verified":"true","name":"F"}`, "F", true, true},
		{"email_verified 文字列 false", `{"sub":"user-1","email":"a@b.c","email_verified":"false","name":"F"}`, "F", true, false},
		{"email_verified 不明な文字列", `{"sub":"user-1","email":"a@b.c","email_verified":"yes","name":"F"}`, "F", true, false},
		{"email_verified 数値", `{"sub":"user-1","email":"a@b.c","email_verified":1,"name":"F"}`, "F", true, false},
		{"long name truncated", `{"sub":"user-1","name":"` + strings.Repeat("x", 150) + `"}`, strings.Repeat("x", 100), false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := userInfoServer(t, 200, tt.body, nil)
			p, err := auth.NewUserInfoClient(srv.URL, srv.Client()).Fetch(t.Context(), "t", testSubject(t))
			if err != nil {
				t.Fatal(err)
			}
			if p.DisplayName.String() != tt.wantName || p.HasEmail != tt.wantHasEmail || p.EmailVerified != tt.wantVerified {
				t.Errorf("got %+v", p)
			}
		})
	}
}

func TestUserInfo_NoUsableName(t *testing.T) {
	srv := userInfoServer(t, 200, `{"sub":"user-1"}`, nil)
	_, err := auth.NewUserInfoClient(srv.URL, srv.Client()).Fetch(t.Context(), "t", testSubject(t))
	if err == nil || errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("err = %v, want non-unauthenticated error", err)
	}
}

func TestUserInfo_Unauthorized(t *testing.T) {
	srv := userInfoServer(t, 401, ``, nil)
	_, err := auth.NewUserInfoClient(srv.URL, srv.Client()).Fetch(t.Context(), "secret-token", testSubject(t))
	if !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("401: err = %v", err)
	}

	srv = userInfoServer(t, 500, ``, nil)
	_, err = auth.NewUserInfoClient(srv.URL, srv.Client()).Fetch(t.Context(), "secret-token", testSubject(t))
	if err == nil || errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("500: err = %v, want non-unauthenticated error", err)
	}
}
