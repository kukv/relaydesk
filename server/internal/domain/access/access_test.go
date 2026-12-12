package access_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
)

func TestWorkspaceRole_Can(t *testing.T) {
	tests := []struct {
		perm                  access.Permission
		admin, member, viewer bool
	}{
		{access.PermWorkspaceRead, true, true, true},
		{access.PermWorkspaceUpdate, true, false, false},
		{access.PermMemberManage, true, false, false},
		{access.PermTeamCreate, true, false, false},
		{access.PermTeamManageAny, true, false, false},
		{access.PermProjectCreate, true, true, false},
		{access.PermWorkspaceConfigure, true, false, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.perm), func(t *testing.T) {
			for role, want := range map[access.WorkspaceRole]bool{
				access.RoleAdmin:  tt.admin,
				access.RoleMember: tt.member,
				access.RoleViewer: tt.viewer,
			} {
				if got := role.Can(tt.perm); got != want {
					t.Errorf("%s.Can(%s) = %v, want %v", role, tt.perm, got, want)
				}
			}
		})
	}
}

func TestWorkspaceRole_Assignable(t *testing.T) {
	if !access.RoleAdmin.Assignable() || !access.RoleMember.Assignable() {
		t.Error("admin and member must be assignable")
	}
	if access.RoleViewer.Assignable() {
		t.Error("viewer must not be assignable")
	}
}

func TestParseWorkspaceRole(t *testing.T) {
	for _, raw := range []string{"admin", "member", "viewer"} {
		if _, err := access.ParseWorkspaceRole(raw); err != nil {
			t.Errorf("ParseWorkspaceRole(%q) error: %v", raw, err)
		}
	}
	for _, raw := range []string{"owner", ""} {
		if _, err := access.ParseWorkspaceRole(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseWorkspaceRole(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestParseTeamRole(t *testing.T) {
	for raw, want := range map[string]access.TeamRole{"admin": access.TeamRoleAdmin, "member": access.TeamRoleMember} {
		got, err := access.ParseTeamRole(raw)
		if err != nil || got != want {
			t.Errorf("ParseTeamRole(%q) = %v, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"owner", ""} {
		if _, err := access.ParseTeamRole(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseTeamRole(%q) err = %v, want ErrValidation", raw, err)
		}
	}
	if !access.TeamRoleAdmin.CanManageMembers() || access.TeamRoleMember.CanManageMembers() {
		t.Error("only team admin can manage members")
	}
}

func TestWorkspaceScope_Require(t *testing.T) {
	ws, id := uuid.New(), uuid.New()
	who := principal.Principal{Kind: principal.KindUser, ID: id}
	s := access.GrantWorkspace(ws, who, access.RoleMember)
	if s.WorkspaceID() != ws || s.Principal() != who || s.Role() != access.RoleMember {
		t.Error("accessors mismatch")
	}
	if err := s.Require(access.PermProjectCreate); err != nil {
		t.Errorf("unexpected: %v", err)
	}
	err := s.Require(access.PermMemberManage)
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
}

func TestProjectRole_Can(t *testing.T) {
	tests := []struct {
		perm                       access.ProjectPermission
		owner, participant, viewer bool
	}{
		{access.PermProjectRead, true, true, true},
		{access.PermProjectManage, true, false, false},
		{access.PermTaskWrite, true, true, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.perm), func(t *testing.T) {
			for role, want := range map[access.ProjectRole]bool{
				access.ProjectRoleOwner:       tt.owner,
				access.ProjectRoleParticipant: tt.participant,
				access.ProjectRoleViewer:      tt.viewer,
			} {
				if got := role.Can(tt.perm); got != want {
					t.Errorf("%s.Can(%s) = %v, want %v", role, tt.perm, got, want)
				}
			}
		})
	}
}

func TestProjectScope_Require(t *testing.T) {
	ws := access.GrantWorkspace(uuid.New(), principal.Principal{Kind: principal.KindUser, ID: uuid.New()}, access.RoleMember)
	s := access.GrantProject(ws, uuid.New(), access.ProjectRoleParticipant)
	if err := s.Require(access.PermTaskWrite); err != nil {
		t.Errorf("unexpected: %v", err)
	}
	if err := s.Require(access.PermProjectManage); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
}

// 自動化のスコープはタスクを書けるが、プロジェクトの設定は変えられない。主体を持たず、IsAutomation で見分ける。
func TestGrantAutomation(t *testing.T) {
	ws, p := uuid.New(), uuid.New()
	s := access.GrantAutomation(ws, p)
	if err := s.Require(access.PermTaskWrite); err != nil {
		t.Errorf("Require(task:write) = %v", err)
	}
	if err := s.Require(access.PermProjectManage); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Require(project:manage) = %v, want ErrForbidden", err)
	}
	if !s.IsAutomation() || !s.Workspace().IsAutomation() {
		t.Error("IsAutomation() = false")
	}
	if s.Workspace().WorkspaceID() != ws || s.ProjectID() != p || s.Workspace().Principal() != (principal.Principal{}) {
		t.Errorf("scope = %+v", s)
	}
	human := access.GrantProject(access.GrantWorkspace(ws, principal.Principal{Kind: principal.KindUser, ID: uuid.New()}, access.RoleMember), p, access.ProjectRoleParticipant)
	if human.IsAutomation() || human.Workspace().IsAutomation() {
		t.Error("人のスコープが IsAutomation() = true")
	}
}
