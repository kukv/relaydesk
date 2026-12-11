package user_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

func TestNewEmail(t *testing.T) {
	e, err := user.NewEmail(" Alice@Example.COM ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if e.String() != "alice@example.com" {
		t.Errorf("got %q", e.String())
	}

	e, err = user.NewEmail("ALICE@EXAMPLE.COM")
	if err != nil || e.String() != "alice@example.com" {
		t.Errorf("ASCII upper: got %q, %v", e.String(), err)
	}
	// U+212A KELVIN SIGN は ASCII の k に畳み込まれてはならない。
	k, err := user.NewEmail("\u212Aate@corp.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if k.String() == "kate@corp.com" {
		t.Errorf("Kelvin sign address collapsed to ASCII: %q", k.String())
	}

	long := strings.Repeat("a", 321-len("@b.c")) + "@b.c"
	for _, raw := range []string{"", "alice", "@example.com", "alice@", "a@b@c", long} {
		if _, err := user.NewEmail(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewEmail(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestNewDisplayName(t *testing.T) {
	for _, raw := range []string{"  ", strings.Repeat("あ", 101)} {
		if _, err := user.NewDisplayName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewDisplayName(%q) err = %v, want ErrValidation", raw, err)
		}
	}
	if _, err := user.NewDisplayName(strings.Repeat("あ", 100)); err != nil {
		t.Errorf("100 chars should be valid: %v", err)
	}
}

func TestProfile_VerifiedEmail(t *testing.T) {
	e, _ := user.NewEmail("a@b.c")
	if _, ok := (user.Profile{Email: e, HasEmail: true, EmailVerified: false}).VerifiedEmail(); ok {
		t.Error("unverified email must not be returned")
	}
	if _, ok := (user.Profile{Email: e, HasEmail: false, EmailVerified: true}).VerifiedEmail(); ok {
		t.Error("missing email must not be returned")
	}
	got, ok := (user.Profile{Email: e, HasEmail: true, EmailVerified: true}).VerifiedEmail()
	if !ok || got.String() != "a@b.c" {
		t.Errorf("got %v, %v", got, ok)
	}
}
