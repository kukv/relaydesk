package workspace

import (
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

const maxServiceAccountDescriptionLength = 500

// ServiceAccountDescription はサービスアカウントの用途の説明。空でもよい。
type ServiceAccountDescription struct {
	v string
}

func NewServiceAccountDescription(raw string) (ServiceAccountDescription, error) {
	if utf8.RuneCountInString(raw) > maxServiceAccountDescriptionLength {
		return ServiceAccountDescription{}, fmt.Errorf("%w: service account description must be at most %d characters", domain.ErrValidation, maxServiceAccountDescriptionLength)
	}
	return ServiceAccountDescription{v: raw}, nil
}

func (d ServiceAccountDescription) String() string {
	return d.v
}

// ServiceAccount は手で作ったサービスアカウント。削除しても、過去のタスクや履歴に名前を出せるように残る。
// 自動化のサービスアカウントは含まない。
type ServiceAccount struct {
	ID          user.ID
	WorkspaceID ID
	Name        user.DisplayName
	Description ServiceAccountDescription
	// DeletedAt は削除した日時。零値なら今いる。
	DeletedAt time.Time
}

// IsDeleted は削除済みかを返す。
func (a ServiceAccount) IsDeleted() bool {
	return !a.DeletedAt.IsZero()
}

// Describe は説明を変えたコピーを返す。
func (a ServiceAccount) Describe(d ServiceAccountDescription) ServiceAccount {
	a.Description = d
	return a
}

// Delete は削除済みにしたコピーを返す。
func (a ServiceAccount) Delete(now time.Time) ServiceAccount {
	a.DeletedAt = now
	return a
}

// AddServiceAccount はサービスアカウント u を member として加えたコピーを返す。PermMemberManage が要る。
// 今いるサービスアカウントと同じ名前・自動化の名前は ErrConflict。
func (w Workspace) AddServiceAccount(scope access.WorkspaceScope, u user.User) (Workspace, error) {
	if err := w.require(scope, access.PermMemberManage); err != nil {
		return Workspace{}, err
	}
	if err := w.requireServiceAccountName(u.ID, u.Profile.DisplayName); err != nil {
		return Workspace{}, err
	}
	return w.AddMember(Member{Principal: u.ID.Principal(), DisplayName: u.Profile.DisplayName, Role: access.RoleMember, ServiceAccount: true})
}

// RenameServiceAccount はサービスアカウント id の名前を変えたコピーを返す。PermMemberManage が要る。
// サービスアカウントでなければ ErrNotFound、自動化なら ErrForbidden、名前の重複は ErrConflict。
func (w Workspace) RenameServiceAccount(scope access.WorkspaceScope, id user.ID, name user.DisplayName) (Workspace, error) {
	i, err := w.manageableServiceAccount(scope, id)
	if err != nil {
		return Workspace{}, err
	}
	if err := w.requireServiceAccountName(id, name); err != nil {
		return Workspace{}, err
	}
	w.Members = slices.Clone(w.Members)
	w.Members[i].DisplayName = name
	return w, nil
}

// RemoveServiceAccount はサービスアカウント id を外したコピーを返す。PermMemberManage が要る。
// サービスアカウントでなければ ErrNotFound、自動化なら ErrForbidden。
func (w Workspace) RemoveServiceAccount(scope access.WorkspaceScope, id user.ID) (Workspace, error) {
	i, err := w.manageableServiceAccount(scope, id)
	if err != nil {
		return Workspace{}, err
	}
	w.Members = slices.Delete(slices.Clone(w.Members), i, i+1)
	return w, nil
}

// manageableServiceAccount は権限を確かめ、手で変えられるサービスアカウント id の位置を返す。
func (w Workspace) manageableServiceAccount(scope access.WorkspaceScope, id user.ID) (int, error) {
	if err := w.require(scope, access.PermMemberManage); err != nil {
		return 0, err
	}
	i := w.indexOf(id.Principal())
	if i < 0 || !w.Members[i].IsServiceAccount() {
		return 0, fmt.Errorf("%w: service account", domain.ErrNotFound)
	}
	if w.Members[i].IsAutomation() {
		return 0, fmt.Errorf("%w: the automation service account cannot be changed by hand", domain.ErrForbidden)
	}
	return i, nil
}

// requireServiceAccountName は name を id 以外のサービスアカウントが使っているか、自動化の名前なら ErrConflict を返す。
// 自動化は後から用意されるので、まだいなくても名前を空けておく。
func (w Workspace) requireServiceAccountName(id user.ID, name user.DisplayName) error {
	taken := slices.ContainsFunc(w.Members, func(m Member) bool {
		return m.IsServiceAccount() && m.Principal != id.Principal() && m.DisplayName == name
	})
	if taken || name == user.AutomationDisplayName() {
		return fmt.Errorf("%w: service account name already in use", domain.ErrConflict)
	}
	return nil
}
