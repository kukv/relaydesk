package workspace_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

var now = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

func mustEmail(t *testing.T, raw string) user.Email {
	t.Helper()
	e, err := user.NewEmail(raw)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func scopeAs(ws workspace.Workspace, u user.User) access.WorkspaceScope {
	m, _ := ws.MemberOf(u.ID.Principal())
	return access.GrantWorkspace(uuid.UUID(ws.ID), u.ID.Principal(), m.Role)
}

// invitee は確認済み(verified)かどうかを指定したメールアドレスを持つ利用者を作る。
func invitee(t *testing.T, email string, verified bool) user.User {
	t.Helper()
	u := newUser(t, "Invitee", false)
	u.Profile.Email, u.Profile.HasEmail, u.Profile.EmailVerified = mustEmail(t, email), true, verified
	return u
}

func issued(t *testing.T) (workspace.Workspace, user.User, workspace.Invitation) {
	t.Helper()
	ws, admin, _ := fixture(t)
	inv, err := ws.Invite(scopeAs(ws, admin), mustEmail(t, "alice@example.com"), workspace.InviteeState{}, now)
	if err != nil {
		t.Fatal(err)
	}
	return ws, admin, inv
}

func TestInvite(t *testing.T) {
	ws, admin, member := fixture(t)
	email := mustEmail(t, "alice@example.com")

	if _, err := ws.Invite(scopeAs(ws, member), email, workspace.InviteeState{}, now); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	if _, err := ws.Invite(scopeAs(ws, admin), email, workspace.InviteeState{IsMember: true}, now); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("already member: err = %v, want ErrConflict", err)
	}
	if _, err := ws.Invite(scopeAs(ws, admin), email, workspace.InviteeState{HasPending: true}, now); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("pending exists: err = %v, want ErrConflict", err)
	}
	other, _, _ := fixture(t)
	if _, err := ws.Invite(scopeAs(other, admin), email, workspace.InviteeState{}, now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace scope: err = %v, want ErrNotFound", err)
	}

	inv, err := ws.Invite(scopeAs(ws, admin), email, workspace.InviteeState{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !inv.ExpiresAt.Equal(now.Add(24*time.Hour)) || !inv.Status.IsPending() || inv.WorkspaceID != ws.ID ||
		inv.Email != email || inv.InvitedBy != admin.ID {
		t.Errorf("invitation = %+v", inv)
	}
}

func TestInvitation_IsExpired(t *testing.T) {
	inv := workspace.Invitation{ExpiresAt: now}
	if !inv.IsExpired(now) {
		t.Error("now == ExpiresAt: want expired")
	}
	if inv.IsExpired(now.Add(-time.Nanosecond)) {
		t.Error("1ns before ExpiresAt: want not expired")
	}
}

func TestAccept(t *testing.T) {
	_, _, inv := issued(t)

	got, err := inv.Accept(invitee(t, "alice@example.com", true), now)
	if err != nil || !got.Status.IsAccepted() {
		t.Errorf("verified match: got %+v, %v", got, err)
	}
	if !inv.Status.IsPending() {
		t.Error("Accept modified the receiver")
	}
	// NewEmail が大文字を小文字に正規化するので一致する。
	if _, err := inv.Accept(invitee(t, "Alice@Example.COM", true), now); err != nil {
		t.Errorf("case differs: err = %v", err)
	}
	if _, err := inv.Accept(invitee(t, "alice@example.com", false), now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unverified: err = %v, want ErrNotFound", err)
	}
	if _, err := inv.Accept(newUser(t, "NoEmail", false), now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("no email: err = %v, want ErrNotFound", err)
	}
	if _, err := inv.Accept(invitee(t, "bob@example.com", true), now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other email: err = %v, want ErrNotFound", err)
	}
	expiredAt := inv.ExpiresAt
	if _, err := inv.Accept(invitee(t, "alice@example.com", true), expiredAt); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("expired: err = %v, want ErrConflict", err)
	}
	// 本人でなければ、期限切れかどうかも漏らさない。
	if _, err := inv.Accept(invitee(t, "bob@example.com", true), expiredAt); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("expired, other email: err = %v, want ErrNotFound", err)
	}
	revoked := inv
	revoked.Status = workspace.InvitationRevoked
	if _, err := revoked.Accept(invitee(t, "alice@example.com", true), now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoked: err = %v, want ErrNotFound", err)
	}
}

func TestDecline(t *testing.T) {
	_, _, inv := issued(t)
	got, err := inv.Decline(invitee(t, "alice@example.com", true), now)
	if err != nil || !got.Status.IsDeclined() {
		t.Errorf("verified match: got %+v, %v", got, err)
	}
	if _, err := inv.Decline(invitee(t, "bob@example.com", true), now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other email: err = %v, want ErrNotFound", err)
	}
	if _, err := got.Decline(invitee(t, "alice@example.com", true), now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("declined twice: err = %v, want ErrNotFound", err)
	}
}

func TestResend(t *testing.T) {
	ws, admin, inv := issued(t)
	_, _, member := fixture(t)
	later := inv.ExpiresAt.Add(time.Hour)

	got, err := inv.Resend(scopeAs(ws, admin), later)
	if err != nil || !got.ExpiresAt.Equal(later.Add(24*time.Hour)) || !got.Status.IsPending() {
		t.Errorf("expired pending: got %+v, %v", got, err)
	}
	accepted, err := inv.Accept(invitee(t, "alice@example.com", true), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := accepted.Resend(scopeAs(ws, admin), later); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("accepted: err = %v, want ErrConflict", err)
	}
	memberScope := access.GrantWorkspace(uuid.UUID(ws.ID), member.ID.Principal(), access.RoleMember)
	if _, err := inv.Resend(memberScope, later); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	other, otherAdmin, _ := fixture(t)
	if _, err := inv.Resend(scopeAs(other, otherAdmin), later); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace: err = %v, want ErrNotFound", err)
	}
}

func TestRevoke(t *testing.T) {
	ws, admin, inv := issued(t)
	got, err := inv.Revoke(scopeAs(ws, admin))
	if err != nil || !got.Status.IsRevoked() {
		t.Errorf("pending: got %+v, %v", got, err)
	}
	if _, err := got.Revoke(scopeAs(ws, admin)); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("revoked twice: err = %v, want ErrConflict", err)
	}
	other, otherAdmin, _ := fixture(t)
	if _, err := inv.Revoke(scopeAs(other, otherAdmin)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace: err = %v, want ErrNotFound", err)
	}
}

func TestInvitation_PendingExpired(t *testing.T) {
	_, _, inv := issued(t)
	if inv.PendingExpired(now) || !inv.PendingExpired(inv.ExpiresAt) {
		t.Error("pending: want expired only at ExpiresAt")
	}
	revoked := inv
	revoked.Status = workspace.InvitationRevoked
	if revoked.PendingExpired(inv.ExpiresAt) {
		t.Error("revoked: want not expired")
	}
}
