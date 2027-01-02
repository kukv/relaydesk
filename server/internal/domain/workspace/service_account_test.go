package workspace_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func mustDisplayName(t *testing.T, raw string) user.DisplayName {
	t.Helper()
	n, err := user.NewDisplayName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// withNamed は admin が name のサービスアカウントを足したワークスペースを返す。
func withNamed(t *testing.T, ws workspace.Workspace, admin user.User, name string) (workspace.Workspace, user.User) {
	t.Helper()
	sa := user.RegisterNamedServiceAccount(mustDisplayName(t, name))
	ws, err := ws.AddServiceAccount(scopeOf(ws, admin, access.RoleAdmin), sa)
	if err != nil {
		t.Fatal(err)
	}
	return ws, sa
}

func TestNewServiceAccountDescription(t *testing.T) {
	for _, n := range []int{0, 500} {
		if _, err := workspace.NewServiceAccountDescription(strings.Repeat("あ", n)); err != nil {
			t.Errorf("%d chars: %v", n, err)
		}
	}
	if _, err := workspace.NewServiceAccountDescription(strings.Repeat("あ", 501)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("501 chars: err = %v, want ErrValidation", err)
	}
}

func TestAddServiceAccount(t *testing.T) {
	ws, admin, member := fixture(t)
	ws, _ = withServiceAccount(t, ws) // 「自動化」
	before := len(ws.Members)
	got, sa := withNamed(t, ws, admin, "脆弱性検知")
	m, ok := got.MemberOf(sa.ID.Principal())
	if !ok || !m.Role.IsMember() || !m.IsServiceAccount() || m.IsAutomation() {
		t.Errorf("member = %+v, %v", m, ok)
	}
	if len(ws.Members) != before {
		t.Error("receiver was mutated")
	}

	add := func(w workspace.Workspace, actor user.User, name string) error {
		_, err := w.AddServiceAccount(scopeOf(w, actor, access.RoleMember), user.RegisterNamedServiceAccount(mustDisplayName(t, name)))
		return err
	}
	if err := add(got, member, "別の用途"); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	for _, name := range []string{"脆弱性検知", "自動化"} {
		if err := add(got, admin, name); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("duplicate %s: err = %v, want ErrConflict", name, err)
		}
	}
	// 自動化がまだいなくても、その名前は使えない。
	fresh, freshAdmin, _ := fixture(t)
	if err := add(fresh, freshAdmin, "自動化"); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("reserved name: err = %v, want ErrConflict", err)
	}
	if err := add(got, admin, "Member"); err != nil {
		t.Errorf("same name as a person: %v", err)
	}
}

func TestRenameServiceAccount(t *testing.T) {
	ws, admin, member := fixture(t)
	ws, auto := withServiceAccount(t, ws)
	ws, a := withNamed(t, ws, admin, "A")
	ws, _ = withNamed(t, ws, admin, "B")
	unknown := user.RegisterNamedServiceAccount(mustDisplayName(t, "X"))

	for _, tt := range []struct {
		label  string
		actor  user.User
		target user.User
		name   string
		want   error
	}{
		{"own name", admin, a, "A", nil},
		{"new name", admin, a, "C", nil},
		{"taken", admin, a, "B", domain.ErrConflict},
		{"member", member, a, "C", domain.ErrForbidden},
		{"automation", admin, auto, "C", domain.ErrForbidden},
		{"person", admin, member, "C", domain.ErrNotFound},
		{"unknown", admin, unknown, "C", domain.ErrNotFound},
	} {
		got, err := ws.RenameServiceAccount(scopeOf(ws, tt.actor, access.RoleMember), tt.target.ID, mustDisplayName(t, tt.name))
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: err = %v, want %v", tt.label, err, tt.want)
			continue
		}
		if tt.want == nil {
			if m, _ := got.MemberOf(tt.target.ID.Principal()); m.DisplayName.String() != tt.name {
				t.Errorf("%s: name = %q", tt.label, m.DisplayName)
			}
		}
	}
	if m, _ := ws.MemberOf(a.ID.Principal()); m.DisplayName.String() != "A" {
		t.Error("receiver was mutated")
	}
}

func TestRemoveServiceAccount(t *testing.T) {
	ws, admin, member := fixture(t)
	ws, auto := withServiceAccount(t, ws)
	ws, a := withNamed(t, ws, admin, "A")

	got, err := ws.RemoveServiceAccount(scopeOf(ws, admin, access.RoleAdmin), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.MemberOf(a.ID.Principal()); ok {
		t.Error("still a member")
	}
	for _, tt := range []struct {
		label         string
		actor, target user.User
		want          error
	}{
		{"member", member, a, domain.ErrForbidden},
		{"automation", admin, auto, domain.ErrForbidden},
		{"person", admin, member, domain.ErrNotFound},
	} {
		if _, err := ws.RemoveServiceAccount(scopeOf(ws, tt.actor, access.RoleAdmin), tt.target.ID); !errors.Is(err, tt.want) {
			t.Errorf("%s: err = %v, want %v", tt.label, err, tt.want)
		}
	}
}
