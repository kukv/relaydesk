// Package workspace はワークスペースとそのメンバーのドメインモデル。
package workspace

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

const (
	maxNameLength        = 100
	maxDescriptionLength = 2000
)

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid workspace id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

type Name struct {
	v string
}

func NewName(raw string) (Name, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxNameLength {
		return Name{}, fmt.Errorf("%w: workspace name must be 1-%d characters", domain.ErrValidation, maxNameLength)
	}
	return Name{v: v}, nil
}

func (n Name) String() string {
	return n.v
}

type Description struct {
	v string
}

func NewDescription(raw string) (Description, error) {
	if utf8.RuneCountInString(raw) > maxDescriptionLength {
		return Description{}, fmt.Errorf("%w: workspace description must be at most %d characters", domain.ErrValidation, maxDescriptionLength)
	}
	return Description{v: raw}, nil
}

func (d Description) String() string {
	return d.v
}

// Workspace はメンバーを持つ作業の単位。admin が常に 1 人以上いる。
type Workspace struct {
	ID          ID
	Name        Name
	Description Description
	Members     []Member
}

// Create は新しいワークスペースを作る。作れるのはシステム管理者だけで、作成者が唯一の admin になる。
func Create(creator user.User, name Name, desc Description) (Workspace, error) {
	if !creator.SystemAdmin {
		return Workspace{}, fmt.Errorf("%w: system admin required to create a workspace", domain.ErrForbidden)
	}
	return Workspace{
		ID:          NewID(),
		Name:        name,
		Description: desc,
		Members:     []Member{{Principal: creator.ID.Principal(), DisplayName: creator.Profile.DisplayName, Role: access.RoleAdmin}},
	}, nil
}

// MemberOf は p がメンバーならそのメンバーを返す。
func (w Workspace) MemberOf(p principal.Principal) (Member, bool) {
	i := w.indexOf(p)
	if i < 0 {
		return Member{}, false
	}
	return w.Members[i], true
}

// Update は名前と説明を変えたコピーを返す。PermWorkspaceUpdate が要る。
func (w Workspace) Update(scope access.WorkspaceScope, name Name, desc Description) (Workspace, error) {
	if err := w.require(scope, access.PermWorkspaceUpdate); err != nil {
		return Workspace{}, err
	}
	w.Name, w.Description = name, desc
	return w, nil
}

// ChangeRole は target のロールを変えたコピーを返す。PermMemberManage が要る。
// 割り当てられないロールは ErrValidation、サービスアカウントは ErrForbidden、最後の admin の降格は ErrConflict。
func (w Workspace) ChangeRole(scope access.WorkspaceScope, target principal.Principal, role access.WorkspaceRole) (Workspace, error) {
	if err := w.require(scope, access.PermMemberManage); err != nil {
		return Workspace{}, err
	}
	if !role.Assignable() {
		return Workspace{}, fmt.Errorf("%w: role %s cannot be assigned", domain.ErrValidation, role)
	}
	i := w.indexOf(target)
	if i < 0 {
		return Workspace{}, fmt.Errorf("%w: member", domain.ErrNotFound)
	}
	if w.Members[i].IsServiceAccount() {
		// 参加は、サービスアカウントの操作か自動修正の設定だけで変わる。
		return Workspace{}, fmt.Errorf("%w: service account membership cannot be changed by hand", domain.ErrForbidden)
	}
	if w.Members[i].Role.IsAdmin() && !role.IsAdmin() && w.adminCount() <= 1 {
		return Workspace{}, fmt.Errorf("%w: cannot demote the last admin", domain.ErrConflict)
	}
	w.Members = slices.Clone(w.Members)
	w.Members[i].Role = role
	return w, nil
}

// RemoveMember は target を外したコピーを返す。本人の脱退なら権限は要らず、他人を外すなら PermMemberManage が要る。
// サービスアカウントは ErrForbidden、最後の admin を外す操作は ErrConflict。
func (w Workspace) RemoveMember(scope access.WorkspaceScope, target principal.Principal) (Workspace, error) {
	if target == scope.Principal() {
		if _, err := w.actor(scope); err != nil {
			return Workspace{}, err
		}
	} else if err := w.require(scope, access.PermMemberManage); err != nil {
		return Workspace{}, err
	}
	i := w.indexOf(target)
	if i < 0 {
		return Workspace{}, fmt.Errorf("%w: member", domain.ErrNotFound)
	}
	if w.Members[i].IsServiceAccount() {
		// 参加は、サービスアカウントの操作か自動修正の設定だけで変わる。
		return Workspace{}, fmt.Errorf("%w: service account membership cannot be changed by hand", domain.ErrForbidden)
	}
	if w.Members[i].Role.IsAdmin() && w.adminCount() <= 1 {
		return Workspace{}, fmt.Errorf("%w: cannot remove the last admin", domain.ErrConflict)
	}
	w.Members = slices.Delete(slices.Clone(w.Members), i, i+1)
	return w, nil
}

// AddMember は m を加えたコピーを返す。すでにメンバーなら ErrConflict。招待の承認から呼ぶ。
func (w Workspace) AddMember(m Member) (Workspace, error) {
	if w.indexOf(m.Principal) >= 0 {
		return Workspace{}, fmt.Errorf("%w: already a member", domain.ErrConflict)
	}
	w.Members = append(slices.Clone(w.Members), m)
	return w, nil
}

// actor はスコープの行為者を、このワークスペースのメンバーから引く。別のワークスペースのスコープや、
// すでに外れた行為者は ErrNotFound(非メンバーと同じ扱い)。
func (w Workspace) actor(scope access.WorkspaceScope) (Member, error) {
	if scope.WorkspaceID() != uuid.UUID(w.ID) {
		return Member{}, fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}
	m, ok := w.MemberOf(scope.Principal())
	if !ok {
		return Member{}, fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}
	return m, nil
}

// require は行為者が権限を持つかを、スコープのロールではなく集約の中の現在のロールで判定する。
// スコープはロックの前に作られるので、ロックして読んだ集約の方が新しい。
func (w Workspace) require(scope access.WorkspaceScope, p access.Permission) error {
	m, err := w.actor(scope)
	if err != nil {
		return err
	}
	if !m.Role.Can(p) {
		return fmt.Errorf("%w: permission %s required", domain.ErrForbidden, p)
	}
	return nil
}

func (w Workspace) indexOf(p principal.Principal) int {
	return slices.IndexFunc(w.Members, func(m Member) bool { return m.Principal == p })
}

func (w Workspace) adminCount() int {
	n := 0
	for _, m := range w.Members {
		if m.Role.IsAdmin() {
			n++
		}
	}
	return n
}
