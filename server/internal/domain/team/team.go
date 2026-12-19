// Package team はワークスペースの中のチームのドメインモデル。チームのメンバーは人だけ。
package team

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const maxNameLength = 100

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid team id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Name はチームの名前。trim 後 1〜100 文字。ワークスペースの中での一意性は保存先が守る。
type Name struct {
	v string
}

func NewName(raw string) (Name, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxNameLength {
		return Name{}, fmt.Errorf("%w: team name must be 1-%d characters", domain.ErrValidation, maxNameLength)
	}
	return Name{v: v}, nil
}

func (n Name) String() string {
	return n.v
}

// Member はチームに属する人とそのチーム内のロール。表示名は読み出し時に埋まる。
type Member struct {
	UserID      user.ID
	DisplayName user.DisplayName
	Role        access.TeamRole
}

// Team はワークスペースの中の人の集まり。
type Team struct {
	ID          ID
	WorkspaceID workspace.ID
	Name        Name
	Members     []Member
}

// Create はスコープのワークスペースにチームを作る。PermTeamCreate が要り、作成者がチームの管理者になる。
func Create(scope access.WorkspaceScope, name Name) (Team, error) {
	if err := scope.Require(access.PermTeamCreate); err != nil {
		return Team{}, err
	}
	who := scope.Principal()
	if !who.Kind.IsUser() {
		return Team{}, fmt.Errorf("%w: only a user can create a team", domain.ErrForbidden)
	}
	return Team{
		ID:          NewID(),
		WorkspaceID: workspace.ID(scope.WorkspaceID()),
		Name:        name,
		Members:     []Member{{UserID: user.ID(who.ID), Role: access.TeamRoleAdmin}},
	}, nil
}

// PutMember は uid をチームに入れる(すでにメンバーならロールを付け替える)。PermTeamManageAny を持つか、
// 操作者がこのチームの管理者であることが要る。wsMember は uid がワークスペースのメンバーかどうかで、
// false なら ErrValidation。権限の判定を先に行い、権限の無い人には相手の所属を漏らさない。
func (t Team) PutMember(scope access.WorkspaceScope, wsMember bool, uid user.ID, role access.TeamRole) (Team, error) {
	if err := t.requireManage(scope); err != nil {
		return Team{}, err
	}
	if !wsMember {
		return Team{}, fmt.Errorf("%w: user is not a member of the workspace", domain.ErrValidation)
	}
	t.Members = slices.Clone(t.Members)
	if i := t.indexOf(uid); i >= 0 {
		t.Members[i].Role = role
		return t, nil
	}
	t.Members = append(t.Members, Member{UserID: uid, Role: role})
	return t, nil
}

// RequireManualMember は、チームに入れる相手がワークスペースのサービスアカウント(serviceAccount が真)なら
// ErrForbidden を返す。サービスアカウントは自動化の run の依頼者で、チームのメンバーにはしない。
func RequireManualMember(serviceAccount bool) error {
	if serviceAccount {
		return fmt.Errorf("%w: the service account cannot join a team", domain.ErrForbidden)
	}
	return nil
}

// RemoveMember は uid をチームから外す。本人の脱退なら権限は要らず、他人を外すなら PutMember と同じ権限が要る。
func (t Team) RemoveMember(scope access.WorkspaceScope, uid user.ID) (Team, error) {
	if uid.Principal() == scope.Principal() {
		if err := t.requireSameWorkspace(scope); err != nil {
			return Team{}, err
		}
	} else if err := t.requireManage(scope); err != nil {
		return Team{}, err
	}
	i := t.indexOf(uid)
	if i < 0 {
		return Team{}, fmt.Errorf("%w: team member", domain.ErrNotFound)
	}
	t.Members = slices.Delete(slices.Clone(t.Members), i, i+1)
	return t, nil
}

// Rename は名前を変えたコピーを返す。PutMember と同じ権限が要る。
func (t Team) Rename(scope access.WorkspaceScope, name Name) (Team, error) {
	if err := t.requireManage(scope); err != nil {
		return Team{}, err
	}
	t.Name = name
	return t, nil
}

// CanDelete はチームを削除できるかを返す。PermTeamManageAny だけが削除できる(チームの管理者でも不可)。
func (t Team) CanDelete(scope access.WorkspaceScope) error {
	if err := t.requireSameWorkspace(scope); err != nil {
		return err
	}
	return scope.Require(access.PermTeamManageAny)
}

// requireManage はメンバーを管理する権限(PermTeamManageAny か、このチームの管理者であること)を確かめる。
func (t Team) requireManage(scope access.WorkspaceScope) error {
	if err := t.requireSameWorkspace(scope); err != nil {
		return err
	}
	if scope.Role().Can(access.PermTeamManageAny) {
		return nil
	}
	who := scope.Principal()
	if who.Kind.IsUser() {
		if i := t.indexOf(user.ID(who.ID)); i >= 0 && t.Members[i].Role.CanManageMembers() {
			return nil
		}
	}
	return fmt.Errorf("%w: team admin or permission %s required", domain.ErrForbidden, access.PermTeamManageAny)
}

// requireSameWorkspace は別のワークスペースのスコープを、存在を漏らさないよう ErrNotFound で拒む。
func (t Team) requireSameWorkspace(scope access.WorkspaceScope) error {
	if scope.WorkspaceID() != uuid.UUID(t.WorkspaceID) {
		return fmt.Errorf("%w: team", domain.ErrNotFound)
	}
	return nil
}

func (t Team) indexOf(uid user.ID) int {
	return slices.IndexFunc(t.Members, func(m Member) bool { return m.UserID == uid })
}
