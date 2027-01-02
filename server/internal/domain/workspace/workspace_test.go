package workspace_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func newUser(t *testing.T, name string, admin bool) user.User {
	t.Helper()
	s, err := user.NewAuthSubject("sub-" + name)
	if err != nil {
		t.Fatal(err)
	}
	n, err := user.NewDisplayName(name)
	if err != nil {
		t.Fatal(err)
	}
	u := user.Register(s, user.Profile{DisplayName: n})
	if admin {
		u = u.GrantSystemAdmin()
	}
	return u
}

func mustName(t *testing.T, raw string) workspace.Name {
	t.Helper()
	n, err := workspace.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// fixture は admin(作成者)と member を 1 人ずつ持つワークスペースを作る。
func fixture(t *testing.T) (ws workspace.Workspace, admin, member user.User) {
	t.Helper()
	admin = newUser(t, "Admin", true)
	member = newUser(t, "Member", false)
	ws, err := workspace.Create(admin, mustName(t, "開発"), workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	ws, err = ws.AddMember(workspace.Member{Principal: member.ID.Principal(), DisplayName: member.Profile.DisplayName, Role: access.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	return ws, admin, member
}

// scopeOf は actor のスコープを作る。ロールは集約側の値で判定されるので、ここでは何でもよい。
func scopeOf(ws workspace.Workspace, actor user.User, role access.WorkspaceRole) access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(ws.ID), actor.ID.Principal(), role)
}

func roleOf(t *testing.T, ws workspace.Workspace, u user.User) access.WorkspaceRole {
	t.Helper()
	m, ok := ws.MemberOf(u.ID.Principal())
	if !ok {
		t.Fatalf("%s is not a member", u.Profile.DisplayName)
	}
	return m.Role
}

func TestNewName(t *testing.T) {
	n, err := workspace.NewName("  開発  ")
	if err != nil || n.String() != "開発" {
		t.Errorf("trim: got %q, %v", n.String(), err)
	}
	if _, err := workspace.NewName(strings.Repeat("あ", 100)); err != nil {
		t.Errorf("100 chars: %v", err)
	}
	for _, raw := range []string{"", "   ", strings.Repeat("あ", 101)} {
		if _, err := workspace.NewName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewName(%d runes) err = %v, want ErrValidation", len([]rune(raw)), err)
		}
	}
}

func TestNewDescription(t *testing.T) {
	if _, err := workspace.NewDescription(""); err != nil {
		t.Errorf("empty: %v", err)
	}
	if _, err := workspace.NewDescription(strings.Repeat("あ", 2000)); err != nil {
		t.Errorf("2000 chars: %v", err)
	}
	if _, err := workspace.NewDescription(strings.Repeat("あ", 2001)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("2001 chars: err = %v, want ErrValidation", err)
	}
}

func TestCreate_RequiresSystemAdmin(t *testing.T) {
	if _, err := workspace.Create(newUser(t, "Alice", false), mustName(t, "開発"), workspace.Description{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("non admin: err = %v, want ErrForbidden", err)
	}
	creator := newUser(t, "Admin", true)
	ws, err := workspace.Create(creator, mustName(t, "開発"), workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	want := []workspace.Member{{Principal: creator.ID.Principal(), DisplayName: creator.Profile.DisplayName, Role: access.RoleAdmin}}
	if !slices.Equal(ws.Members, want) {
		t.Errorf("members = %+v, want %+v", ws.Members, want)
	}
}

func TestUpdate(t *testing.T) {
	ws, admin, member := fixture(t)
	got, err := ws.Update(scopeOf(ws, admin, access.RoleAdmin), mustName(t, "運用"), workspace.Description{})
	if err != nil || got.Name.String() != "運用" {
		t.Fatalf("admin: got %q, %v", got.Name.String(), err)
	}
	if _, err := ws.Update(scopeOf(ws, member, access.RoleMember), mustName(t, "運用"), workspace.Description{}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
}

func TestChangeRole(t *testing.T) {
	t.Run("admin promotes member", func(t *testing.T) {
		ws, admin, member := fixture(t)
		got, err := ws.ChangeRole(scopeOf(ws, admin, access.RoleAdmin), member.ID.Principal(), access.RoleAdmin)
		if err != nil {
			t.Fatal(err)
		}
		if r := roleOf(t, got, member); !r.IsAdmin() {
			t.Errorf("role = %s, want admin", r)
		}
	})
	t.Run("member cannot change roles", func(t *testing.T) {
		ws, admin, member := fixture(t)
		if _, err := ws.ChangeRole(scopeOf(ws, member, access.RoleMember), admin.ID.Principal(), access.RoleMember); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("err = %v, want ErrForbidden", err)
		}
	})
	t.Run("viewer is not assignable", func(t *testing.T) {
		ws, admin, member := fixture(t)
		if _, err := ws.ChangeRole(scopeOf(ws, admin, access.RoleAdmin), member.ID.Principal(), access.RoleViewer); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("err = %v, want ErrValidation", err)
		}
	})
	t.Run("last admin cannot be demoted", func(t *testing.T) {
		ws, admin, _ := fixture(t)
		if _, err := ws.ChangeRole(scopeOf(ws, admin, access.RoleAdmin), admin.ID.Principal(), access.RoleMember); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("err = %v, want ErrConflict", err)
		}
	})
	t.Run("stale admin scope is judged by the current role", func(t *testing.T) {
		ws, admin, member := fixture(t)
		// スコープは admin と言っていても、集約の上では member なので権限が無い。
		if _, err := ws.ChangeRole(scopeOf(ws, member, access.RoleAdmin), admin.ID.Principal(), access.RoleMember); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("err = %v, want ErrForbidden", err)
		}
	})
	t.Run("scope of another workspace", func(t *testing.T) {
		ws, admin, member := fixture(t)
		other := access.GrantWorkspace(uuid.New(), admin.ID.Principal(), access.RoleAdmin)
		if _, err := ws.ChangeRole(other, member.ID.Principal(), access.RoleAdmin); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestRemoveMember(t *testing.T) {
	t.Run("admin removes member", func(t *testing.T) {
		ws, admin, member := fixture(t)
		got, err := ws.RemoveMember(scopeOf(ws, admin, access.RoleAdmin), member.ID.Principal())
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got.MemberOf(member.ID.Principal()); ok {
			t.Error("member still present")
		}
	})
	t.Run("member leaves", func(t *testing.T) {
		ws, _, member := fixture(t)
		got, err := ws.RemoveMember(scopeOf(ws, member, access.RoleMember), member.ID.Principal())
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got.MemberOf(member.ID.Principal()); ok {
			t.Error("member still present")
		}
	})
	t.Run("member cannot remove others", func(t *testing.T) {
		ws, admin, member := fixture(t)
		if _, err := ws.RemoveMember(scopeOf(ws, member, access.RoleMember), admin.ID.Principal()); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("err = %v, want ErrForbidden", err)
		}
	})
	t.Run("last admin cannot leave", func(t *testing.T) {
		ws, admin, _ := fixture(t)
		if _, err := ws.RemoveMember(scopeOf(ws, admin, access.RoleAdmin), admin.ID.Principal()); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("err = %v, want ErrConflict", err)
		}
	})
	t.Run("non member target", func(t *testing.T) {
		ws, admin, _ := fixture(t)
		stranger := principal.Principal{Kind: principal.KindUser, ID: uuid.New()}
		if _, err := ws.RemoveMember(scopeOf(ws, admin, access.RoleAdmin), stranger); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestRemoveMember_DoesNotMutateOriginal(t *testing.T) {
	ws, admin, member := fixture(t)
	before := slices.Clone(ws.Members)
	if _, err := ws.RemoveMember(scopeOf(ws, admin, access.RoleAdmin), member.ID.Principal()); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.ChangeRole(scopeOf(ws, admin, access.RoleAdmin), member.ID.Principal(), access.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ws.Members, before) {
		t.Errorf("original members changed: %+v, want %+v", ws.Members, before)
	}
}

func TestAddMember_AlreadyMember(t *testing.T) {
	ws, _, member := fixture(t)
	if _, err := ws.AddMember(workspace.Member{Principal: member.ID.Principal(), DisplayName: member.Profile.DisplayName, Role: access.RoleMember}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
}

// withServiceAccount は ws にサービスアカウントを member として足す。
func withServiceAccount(t *testing.T, ws workspace.Workspace) (workspace.Workspace, user.User) {
	t.Helper()
	sa := user.RegisterServiceAccount(uuid.UUID(ws.ID))
	ws, err := ws.AddMember(workspace.Member{Principal: sa.ID.Principal(), DisplayName: sa.Profile.DisplayName, Role: access.RoleMember, ServiceAccount: true, Automation: true})
	if err != nil {
		t.Fatal(err)
	}
	return ws, sa
}

func TestWorkspace_ChangeRole_RefusesServiceAccount(t *testing.T) {
	ws, admin, _ := fixture(t)
	ws, sa := withServiceAccount(t, ws)
	if _, err := ws.ChangeRole(scopeOf(ws, admin, access.RoleAdmin), sa.ID.Principal(), access.RoleAdmin); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
}

func TestWorkspace_RemoveMember_RefusesServiceAccount(t *testing.T) {
	ws, admin, _ := fixture(t)
	ws, sa := withServiceAccount(t, ws)
	if _, err := ws.RemoveMember(scopeOf(ws, admin, access.RoleAdmin), sa.ID.Principal()); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("admin removes: err = %v, want ErrForbidden", err)
	}
	// 本人の脱退の形でも外せない。
	if _, err := ws.RemoveMember(scopeOf(ws, sa, access.RoleMember), sa.ID.Principal()); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("leave: err = %v, want ErrForbidden", err)
	}
}
