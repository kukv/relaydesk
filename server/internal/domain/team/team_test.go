package team_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

var wsID = workspace.NewID()

func scopeOf(u user.ID, role access.WorkspaceRole) access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(wsID), u.Principal(), role)
}

func name(t *testing.T, raw string) team.Name {
	t.Helper()
	n, err := team.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestNewName(t *testing.T) {
	if n, err := team.NewName("  開発  "); err != nil || n.String() != "開発" {
		t.Errorf("trim: got %q, %v", n.String(), err)
	}
	for _, raw := range []string{"", "   ", strings.Repeat("あ", 101)} {
		if _, err := team.NewName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewName(%q): got %v, want ErrValidation", raw, err)
		}
	}
	if _, err := team.NewName(strings.Repeat("あ", 100)); err != nil {
		t.Errorf("100 chars: %v", err)
	}
}

func TestCreate_RequiresPermission(t *testing.T) {
	if _, err := team.Create(scopeOf(user.NewID(), access.RoleMember), name(t, "開発")); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("member: got %v, want ErrForbidden", err)
	}
	creator := user.NewID()
	tm, err := team.Create(scopeOf(creator, access.RoleAdmin), name(t, "開発"))
	if err != nil {
		t.Fatal(err)
	}
	if tm.WorkspaceID != wsID || len(tm.Members) != 1 || tm.Members[0].UserID != creator || !tm.Members[0].Role.CanManageMembers() {
		t.Errorf("creator should be the only team admin: %+v", tm)
	}
}

// fixture は ワークスペースの admin が作り、lead(ワークスペースでは member)をチーム管理者に、
// plain をチームの一般メンバーにしたチーム。
type fixture struct {
	team                    team.Team
	wsAdmin, lead, plain, x user.ID
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{wsAdmin: user.NewID(), lead: user.NewID(), plain: user.NewID(), x: user.NewID()}
	admin := scopeOf(f.wsAdmin, access.RoleAdmin)
	tm, err := team.Create(admin, name(t, "開発"))
	if err != nil {
		t.Fatal(err)
	}
	if tm, err = tm.PutMember(admin, true, f.lead, access.TeamRoleAdmin); err != nil {
		t.Fatal(err)
	}
	if tm, err = tm.PutMember(admin, true, f.plain, access.TeamRoleMember); err != nil {
		t.Fatal(err)
	}
	// ワークスペースの admin はチームから抜けても管理できる。
	if tm, err = tm.RemoveMember(admin, f.wsAdmin); err != nil {
		t.Fatal(err)
	}
	f.team = tm
	return f
}

func roleOf(tm team.Team, u user.ID) (access.TeamRole, bool) {
	for _, m := range tm.Members {
		if m.UserID == u {
			return m.Role, true
		}
	}
	return "", false
}

func TestPutMember(t *testing.T) {
	f := newFixture(t)

	// チーム管理者(ワークスペースでは member)は追加できる。
	got, err := f.team.PutMember(scopeOf(f.lead, access.RoleMember), true, f.x, access.TeamRoleMember)
	if err != nil {
		t.Fatalf("team admin: %v", err)
	}
	if r, ok := roleOf(got, f.x); !ok || r.CanManageMembers() {
		t.Errorf("added member: %+v", got.Members)
	}
	if _, ok := roleOf(f.team, f.x); ok {
		t.Error("original team was modified")
	}

	// 既存のメンバーにはロールを付け替える。
	got, err = got.PutMember(scopeOf(f.lead, access.RoleMember), true, f.x, access.TeamRoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := roleOf(got, f.x); !r.CanManageMembers() || len(got.Members) != 3 {
		t.Errorf("role change: %+v", got.Members)
	}

	// チームの一般メンバーは追加できない。
	if _, err := f.team.PutMember(scopeOf(f.plain, access.RoleMember), true, f.x, access.TeamRoleMember); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("plain member: got %v, want ErrForbidden", err)
	}
	// チームに入っていないワークスペースの member も追加できない。
	if _, err := f.team.PutMember(scopeOf(f.x, access.RoleMember), true, f.x, access.TeamRoleAdmin); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("outsider: got %v, want ErrForbidden", err)
	}

	// ワークスペースの admin はチームに入っていなくても追加できる。
	if _, err := f.team.PutMember(scopeOf(f.wsAdmin, access.RoleAdmin), true, f.x, access.TeamRoleMember); err != nil {
		t.Errorf("workspace admin: %v", err)
	}

	// ワークスペースのメンバーでない人は入れられない。
	if _, err := f.team.PutMember(scopeOf(f.lead, access.RoleMember), false, f.x, access.TeamRoleMember); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("not a workspace member: got %v, want ErrValidation", err)
	}
	// 権限の無い人には、相手がワークスペースのメンバーかどうかを返さない(先に ErrForbidden)。
	if _, err := f.team.PutMember(scopeOf(f.plain, access.RoleMember), false, f.x, access.TeamRoleMember); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("plain member, non workspace member target: got %v, want ErrForbidden", err)
	}
}

func TestRemoveMember_Self(t *testing.T) {
	f := newFixture(t)
	got, err := f.team.RemoveMember(scopeOf(f.plain, access.RoleMember), f.plain)
	if err != nil {
		t.Fatalf("leave: %v", err)
	}
	if _, ok := roleOf(got, f.plain); ok {
		t.Errorf("still a member: %+v", got.Members)
	}
}

func TestRemoveMember_Permission(t *testing.T) {
	f := newFixture(t)
	if _, err := f.team.RemoveMember(scopeOf(f.plain, access.RoleMember), f.lead); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("plain removes lead: got %v, want ErrForbidden", err)
	}
	if _, err := f.team.RemoveMember(scopeOf(f.lead, access.RoleMember), f.plain); err != nil {
		t.Errorf("team admin removes plain: %v", err)
	}
	if _, err := f.team.RemoveMember(scopeOf(f.wsAdmin, access.RoleAdmin), f.lead); err != nil {
		t.Errorf("workspace admin removes lead: %v", err)
	}
	if _, err := f.team.RemoveMember(scopeOf(f.lead, access.RoleMember), f.x); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("non team member: got %v, want ErrNotFound", err)
	}
}

func TestRename(t *testing.T) {
	f := newFixture(t)
	if _, err := f.team.Rename(scopeOf(f.plain, access.RoleMember), name(t, "x")); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("plain: got %v, want ErrForbidden", err)
	}
	got, err := f.team.Rename(scopeOf(f.lead, access.RoleMember), name(t, "運用"))
	if err != nil || got.Name.String() != "運用" {
		t.Errorf("team admin: got %q, %v", got.Name.String(), err)
	}
}

func TestCanDelete(t *testing.T) {
	f := newFixture(t)
	if err := f.team.CanDelete(scopeOf(f.lead, access.RoleMember)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("team admin: got %v, want ErrForbidden", err)
	}
	if err := f.team.CanDelete(scopeOf(f.wsAdmin, access.RoleAdmin)); err != nil {
		t.Errorf("workspace admin: %v", err)
	}
}

// 別のワークスペースのスコープではどの操作もできない(存在を漏らさない ErrNotFound)。
func TestOtherWorkspaceScope(t *testing.T) {
	f := newFixture(t)
	other := access.GrantWorkspace(uuid.New(), f.wsAdmin.Principal(), access.RoleAdmin)
	if _, err := f.team.PutMember(other, true, f.x, access.TeamRoleMember); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("PutMember: %v", err)
	}
	if _, err := f.team.RemoveMember(other, f.plain); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("RemoveMember: %v", err)
	}
	if _, err := f.team.Rename(other, name(t, "x")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Rename: %v", err)
	}
	if err := f.team.CanDelete(other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("CanDelete: %v", err)
	}
}
