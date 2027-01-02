package user_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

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

func TestUser_UpdateProfile(t *testing.T) {
	sub, _ := user.NewAuthSubject("sub-1")
	old, _ := user.NewDisplayName("old")
	next, _ := user.NewDisplayName("new")
	u := user.Register(sub, user.Profile{DisplayName: old}).GrantSystemAdmin()
	got := u.UpdateProfile(user.Profile{DisplayName: next})
	if got.ID != u.ID || got.Subject != u.Subject || !got.SystemAdmin {
		t.Errorf("identity or admin changed: %+v", got)
	}
	if got.Profile.DisplayName.String() != "new" || u.Profile.DisplayName.String() != "old" {
		t.Errorf("profile: got %q, original %q", got.Profile.DisplayName, u.Profile.DisplayName)
	}
	if user.Register(sub, user.Profile{}).SystemAdmin {
		t.Error("Register must not grant admin")
	}
}

func TestUserID_Principal(t *testing.T) {
	id := user.NewID()
	p := id.Principal()
	if !p.Kind.IsUser() || p.Kind.IsAgent() || p.ID.String() != id.String() {
		t.Errorf("got %+v", p)
	}
}

func TestRevokeSystemAdmin_LastAdmin(t *testing.T) {
	u := user.User{ID: user.NewID(), SystemAdmin: true}
	if _, err := u.RevokeSystemAdmin(0); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	got, err := u.RevokeSystemAdmin(1)
	if err != nil || got.SystemAdmin {
		t.Fatalf("got %+v, %v", got, err)
	}
	if !u.SystemAdmin {
		t.Error("receiver was mutated")
	}
}

func TestRegisterServiceAccount(t *testing.T) {
	ws := uuid.New()
	u := user.RegisterServiceAccount(ws)
	if got, want := u.Subject.String(), "relaydesk:automation:"+ws.String(); got != want {
		t.Errorf("Subject = %q, want %q", got, want)
	}
	if u.Subject != user.ServiceAccountSubject(ws) {
		t.Errorf("Subject = %q, want ServiceAccountSubject", u.Subject)
	}
	if !u.IsServiceAccount() || !u.ServiceAccount {
		t.Error("IsServiceAccount() = false, want true")
	}
	if u.Profile.HasEmail || u.Profile.EmailVerified {
		t.Errorf("service account must not have an email: %+v", u.Profile)
	}
	if u.Profile.DisplayName.String() != "自動化" {
		t.Errorf("DisplayName = %q", u.Profile.DisplayName)
	}
	if u.SystemAdmin {
		t.Error("service account must not be a system admin")
	}
	sub, _ := user.NewAuthSubject("sub-1")
	if user.Register(sub, user.Profile{}).IsServiceAccount() {
		t.Error("Register must not make a service account")
	}
	// 表示名などを変えても印は残る。
	if !u.UpdateProfile(user.Profile{}).IsServiceAccount() {
		t.Error("UpdateProfile dropped the service account flag")
	}
}

func TestUser_Disable(t *testing.T) {
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	admin := user.User{ID: user.NewID(), SystemAdmin: true}
	member := user.User{ID: user.NewID()}

	got, err := member.Disable(admin.ID, 1, now)
	if err != nil || !got.Disabled() || !got.DisabledAt.Equal(now) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if member.Disabled() {
		t.Error("receiver was mutated")
	}
	if got.Enable().Disabled() {
		t.Error("Enable did not re-enable")
	}
	if err := got.RequireEnabled(); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("RequireEnabled(disabled) = %v, want ErrForbidden", err)
	}
	if err := member.RequireEnabled(); err != nil {
		t.Errorf("RequireEnabled(enabled) = %v", err)
	}
	// 管理者でない利用者は、残りの管理者の数に関係なく無効にできる。
	if _, err := member.Disable(admin.ID, 0, now); err != nil {
		t.Errorf("member with no remaining admins: %v", err)
	}

	// 自分自身は無効にできない。最後の管理者でも ErrConflict より先に判定する。
	for _, remaining := range []int{0, 1} {
		if _, err := admin.Disable(admin.ID, remaining, now); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("self (remaining %d): err = %v, want ErrValidation", remaining, err)
		}
	}
	// 最後の有効なシステム管理者は、他人からも無効にできない。
	if _, err := admin.Disable(member.ID, 0, now); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("last admin: err = %v, want ErrConflict", err)
	}
	if _, err := admin.Disable(member.ID, 1, now); err != nil {
		t.Errorf("other admin: %v", err)
	}
}

func TestRegisterNamedServiceAccount(t *testing.T) {
	name, err := user.NewDisplayName("脆弱性検知")
	if err != nil {
		t.Fatal(err)
	}
	a, b := user.RegisterNamedServiceAccount(name), user.RegisterNamedServiceAccount(name)
	if a.Subject == b.Subject {
		t.Errorf("subjects must differ: %q", a.Subject)
	}
	if got, want := a.Subject.String(), "relaydesk:service-account:"+a.ID.String(); got != want {
		t.Errorf("Subject = %q, want %q", got, want)
	}
	if !a.IsServiceAccount() || a.SystemAdmin || a.Profile.HasEmail || a.Profile.DisplayName != name {
		t.Errorf("user = %+v", a)
	}
}
