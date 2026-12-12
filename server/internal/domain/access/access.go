// Package access は権限(Permission)とロールの対応表、およびワークスペースのスコープを定義する。
// 許可の判断は対応表の参照だけで行い、ロール名による分岐は書かない。
package access

import (
	"fmt"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
)

type Permission string

const (
	PermWorkspaceRead   Permission = "workspace:read"
	PermWorkspaceUpdate Permission = "workspace:update"
	PermMemberManage    Permission = "member:manage"
	PermTeamCreate      Permission = "team:create"
	PermTeamManageAny   Permission = "team:manage_any"
	PermProjectCreate   Permission = "project:create"
	// PermWorkspaceConfigure はステータス・ラベル・ワークスペース共通のプロパティ定義を管理する権限。
	PermWorkspaceConfigure Permission = "workspace:configure"
)

type WorkspaceRole string

const (
	RoleAdmin  WorkspaceRole = "admin"
	RoleMember WorkspaceRole = "member"
	RoleViewer WorkspaceRole = "viewer"
)

var rolePermissions = map[WorkspaceRole]map[Permission]bool{
	RoleAdmin: {
		PermWorkspaceRead:      true,
		PermWorkspaceUpdate:    true,
		PermMemberManage:       true,
		PermTeamCreate:         true,
		PermTeamManageAny:      true,
		PermProjectCreate:      true,
		PermWorkspaceConfigure: true,
	},
	RoleMember: {
		PermWorkspaceRead: true,
		PermProjectCreate: true,
	},
	RoleViewer: {
		PermWorkspaceRead: true,
	},
}

func ParseWorkspaceRole(raw string) (WorkspaceRole, error) {
	r := WorkspaceRole(raw)
	if _, ok := rolePermissions[r]; ok {
		return r, nil
	}
	return "", fmt.Errorf("%w: invalid workspace role %q", domain.ErrValidation, raw)
}

func (r WorkspaceRole) IsAdmin() bool  { return r == RoleAdmin }
func (r WorkspaceRole) IsMember() bool { return r == RoleMember }
func (r WorkspaceRole) IsViewer() bool { return r == RoleViewer }

// Can はロールが権限を持つかを対応表で調べる。
func (r WorkspaceRole) Can(p Permission) bool { return rolePermissions[r][p] }

// Assignable は新しくメンバーへ割り当てられるロールかを返す。Viewer は割り当てられない。
func (r WorkspaceRole) Assignable() bool { return r == RoleAdmin || r == RoleMember }

type TeamRole string

const (
	TeamRoleAdmin  TeamRole = "admin"
	TeamRoleMember TeamRole = "member"
)

func ParseTeamRole(raw string) (TeamRole, error) {
	switch r := TeamRole(raw); r {
	case TeamRoleAdmin, TeamRoleMember:
		return r, nil
	}
	return "", fmt.Errorf("%w: invalid team role %q", domain.ErrValidation, raw)
}

func (r TeamRole) CanManageMembers() bool { return r == TeamRoleAdmin }

// WorkspaceScope は「どのワークスペースで、誰が、どのロールで」操作しているかを表す。
// ワークスペース ID は workspace パッケージを import しないよう uuid.UUID で持つ。
type WorkspaceScope struct {
	workspaceID uuid.UUID
	principal   principal.Principal
	role        WorkspaceRole
	automation  bool
}

func GrantWorkspace(ws uuid.UUID, who principal.Principal, role WorkspaceRole) WorkspaceScope {
	return WorkspaceScope{workspaceID: ws, principal: who, role: role}
}

func (s WorkspaceScope) WorkspaceID() uuid.UUID         { return s.workspaceID }
func (s WorkspaceScope) Principal() principal.Principal { return s.principal }
func (s WorkspaceScope) Role() WorkspaceRole            { return s.role }

// IsAutomation は自動化(ルール)のスコープかを返す。自動化のスコープは主体を持たない。
func (s WorkspaceScope) IsAutomation() bool { return s.automation }

// Require は権限が無ければ ErrForbidden を包んだエラーを返す。
func (s WorkspaceScope) Require(p Permission) error {
	if s.role.Can(p) {
		return nil
	}
	return fmt.Errorf("%w: permission %s required", domain.ErrForbidden, p)
}

// ProjectPermission はプロジェクトの中での操作の権限。
type ProjectPermission string

const (
	PermProjectRead ProjectPermission = "project:read"
	// PermProjectManage は設定・参加者・オーナーの移譲・プロパティの選択と専用プロパティ・コンテキストを変える権限。
	PermProjectManage ProjectPermission = "project:manage"
	// PermTaskWrite はタスク・マイルストーン・関連を作成・変更・削除する権限。
	PermTaskWrite ProjectPermission = "task:write"
)

// ProjectRole はプロジェクトでの実効ロール。保存せず、プロジェクトとワークスペースのロールから求める。
// viewer は定義だけで、プロジェクトの中で割り当てることはない(ワークスペースの Viewer がこれになる)。
type ProjectRole string

const (
	ProjectRoleOwner       ProjectRole = "owner"
	ProjectRoleParticipant ProjectRole = "participant"
	ProjectRoleViewer      ProjectRole = "viewer"
)

var projectRolePermissions = map[ProjectRole]map[ProjectPermission]bool{
	ProjectRoleOwner: {
		PermProjectRead:   true,
		PermProjectManage: true,
		PermTaskWrite:     true,
	},
	ProjectRoleParticipant: {
		PermProjectRead: true,
		PermTaskWrite:   true,
	},
	ProjectRoleViewer: {
		PermProjectRead: true,
	},
}

func (r ProjectRole) IsOwner() bool       { return r == ProjectRoleOwner }
func (r ProjectRole) IsParticipant() bool { return r == ProjectRoleParticipant }
func (r ProjectRole) IsViewer() bool      { return r == ProjectRoleViewer }

// Can はロールが権限を持つかを対応表で調べる。
func (r ProjectRole) Can(p ProjectPermission) bool { return projectRolePermissions[r][p] }

// ProjectScope は「どのワークスペースのどのプロジェクトで、誰が、どの実効ロールで」操作しているかを表す。
// プロジェクト ID は project パッケージを import しないよう uuid.UUID で持つ。
type ProjectScope struct {
	workspace WorkspaceScope
	projectID uuid.UUID
	role      ProjectRole
}

func GrantProject(ws WorkspaceScope, project uuid.UUID, role ProjectRole) ProjectScope {
	return ProjectScope{workspace: ws, projectID: project, role: role}
}

func (s ProjectScope) Workspace() WorkspaceScope { return s.workspace }
func (s ProjectScope) ProjectID() uuid.UUID      { return s.projectID }
func (s ProjectScope) Role() ProjectRole         { return s.role }

// IsAutomation は自動化(ルール)のスコープかを返す。
func (s ProjectScope) IsAutomation() bool { return s.workspace.automation }

// GrantAutomation は自動化(ルール)がプロジェクトの中で書くためのスコープを作る。ワークスペースの役割は member、
// プロジェクトの役割は participant 相当(PermTaskWrite を持つ)で、主体を持たない。作ってよいのは
// appproject.Service.AutomationScope だけ。
func GrantAutomation(ws uuid.UUID, project uuid.UUID) ProjectScope {
	w := WorkspaceScope{workspaceID: ws, role: RoleMember, automation: true}
	return ProjectScope{workspace: w, projectID: project, role: ProjectRoleParticipant}
}

// Require は権限が無ければ ErrForbidden を包んだエラーを返す。
func (s ProjectScope) Require(p ProjectPermission) error {
	if s.role.Can(p) {
		return nil
	}
	return fmt.Errorf("%w: permission %s required", domain.ErrForbidden, p)
}
