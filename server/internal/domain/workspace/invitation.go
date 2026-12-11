package workspace

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// InvitationTTL は招待の有効期間。発行・再送の時刻から数える。
const InvitationTTL = 24 * time.Hour

type InvitationID uuid.UUID

// NewInvitationID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewInvitationID() InvitationID {
	return InvitationID(uuid.Must(uuid.NewV7()))
}

func ParseInvitationID(raw string) (InvitationID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return InvitationID{}, fmt.Errorf("%w: invalid invitation id", domain.ErrValidation)
	}
	return InvitationID(u), nil
}

func (id InvitationID) String() string {
	return uuid.UUID(id).String()
}

// InvitationStatus は招待の状態。期限切れは状態ではなく ExpiresAt と現在時刻から判定する。
type InvitationStatus string

const (
	InvitationPending  InvitationStatus = "pending"
	InvitationAccepted InvitationStatus = "accepted"
	InvitationDeclined InvitationStatus = "declined"
	InvitationRevoked  InvitationStatus = "revoked"
)

func ParseInvitationStatus(raw string) (InvitationStatus, error) {
	switch s := InvitationStatus(raw); s {
	case InvitationPending, InvitationAccepted, InvitationDeclined, InvitationRevoked:
		return s, nil
	}
	return "", fmt.Errorf("%w: invalid invitation status %q", domain.ErrValidation, raw)
}

func (s InvitationStatus) IsPending() bool  { return s == InvitationPending }
func (s InvitationStatus) IsAccepted() bool { return s == InvitationAccepted }
func (s InvitationStatus) IsDeclined() bool { return s == InvitationDeclined }
func (s InvitationStatus) IsRevoked() bool  { return s == InvitationRevoked }

// Invitation はメールアドレス宛てのワークスペースへの招待。承認できるのは、IdP が確認済みとした
// 同じメールアドレスを持つ人だけ。
type Invitation struct {
	ID          InvitationID
	WorkspaceID ID
	Email       user.Email
	InvitedBy   user.ID
	ExpiresAt   time.Time
	Status      InvitationStatus
}

// InviteeState は招待するメールアドレスの持ち主の現在の状態。Service が保存先から埋める。
type InviteeState struct {
	// IsMember は、そのメールアドレスを確認済みで持つ人がすでにメンバーであること。
	IsMember bool
	// HasPending は、同じワークスペースで同じメールアドレス宛ての未処理(期限切れを含む)の招待があること。
	HasPending bool
}

// Invite は email 宛ての招待を発行する。PermMemberManage が要る。すでにメンバーである、または
// 未処理の招待がある(再送を使う)なら ErrConflict。
func (w Workspace) Invite(scope access.WorkspaceScope, email user.Email, st InviteeState, now time.Time) (Invitation, error) {
	if err := w.require(scope, access.PermMemberManage); err != nil {
		return Invitation{}, err
	}
	inviter := scope.Principal()
	if !inviter.Kind.IsUser() {
		return Invitation{}, fmt.Errorf("%w: only users can invite", domain.ErrForbidden)
	}
	if st.IsMember {
		return Invitation{}, fmt.Errorf("%w: already a member", domain.ErrConflict)
	}
	if st.HasPending {
		return Invitation{}, fmt.Errorf("%w: pending invitation already exists", domain.ErrConflict)
	}
	return Invitation{
		ID:          NewInvitationID(),
		WorkspaceID: w.ID,
		Email:       email,
		InvitedBy:   user.ID(inviter.ID),
		ExpiresAt:   now.Add(InvitationTTL),
		Status:      InvitationPending,
	}, nil
}

// IsExpired は now が有効期限に達したかを返す(ExpiresAt ちょうどで期限切れ)。
func (i Invitation) IsExpired(now time.Time) bool {
	return !now.Before(i.ExpiresAt)
}

// PendingExpired は未処理のまま期限が切れたかを返す。管理者向けの一覧で「期限切れ」と表示するのに使う。
func (i Invitation) PendingExpired(now time.Time) bool {
	return i.Status.IsPending() && i.IsExpired(now)
}

// Resend は期限を now から InvitationTTL 後に延ばしたコピーを返す。未処理(期限切れを含む)の招待だけが対象で、
// それ以外は ErrConflict。
func (i Invitation) Resend(scope access.WorkspaceScope, now time.Time) (Invitation, error) {
	if err := i.requireManage(scope); err != nil {
		return Invitation{}, err
	}
	if !i.Status.IsPending() {
		return Invitation{}, fmt.Errorf("%w: invitation is not pending", domain.ErrConflict)
	}
	i.ExpiresAt = now.Add(InvitationTTL)
	return i, nil
}

// Revoke は取り消したコピーを返す。未処理の招待だけが対象で、それ以外は ErrConflict。
func (i Invitation) Revoke(scope access.WorkspaceScope) (Invitation, error) {
	if err := i.requireManage(scope); err != nil {
		return Invitation{}, err
	}
	if !i.Status.IsPending() {
		return Invitation{}, fmt.Errorf("%w: invitation is not pending", domain.ErrConflict)
	}
	i.Status = InvitationRevoked
	return i, nil
}

// Accept は u が承認したコピーを返す。
func (i Invitation) Accept(u user.User, now time.Time) (Invitation, error) {
	if err := i.requireUsableBy(u, now); err != nil {
		return Invitation{}, err
	}
	i.Status = InvitationAccepted
	return i, nil
}

// Decline は u が辞退したコピーを返す。
func (i Invitation) Decline(u user.User, now time.Time) (Invitation, error) {
	if err := i.requireUsableBy(u, now); err != nil {
		return Invitation{}, err
	}
	i.Status = InvitationDeclined
	return i, nil
}

// requireUsableBy は u が本人として今この招待に応じられるかを確かめる。本人でない人には、招待の有無も
// 状態も漏らさないよう、期限切れより先に ErrNotFound を返す。処理済みの招待も本人から見えない(ErrNotFound)。
func (i Invitation) requireUsableBy(u user.User, now time.Time) error {
	email, ok := u.Profile.VerifiedEmail()
	if !ok || email != i.Email {
		return fmt.Errorf("%w: invitation", domain.ErrNotFound)
	}
	if !i.Status.IsPending() {
		return fmt.Errorf("%w: invitation", domain.ErrNotFound)
	}
	if i.IsExpired(now) {
		return fmt.Errorf("%w: invitation has expired", domain.ErrConflict)
	}
	return nil
}

// requireManage はスコープがこの招待のワークスペースのもので、招待を管理する権限を持つかを確かめる。
// 別のワークスペースのスコープは ErrNotFound(他のワークスペースの招待の存在を漏らさない)。
func (i Invitation) requireManage(scope access.WorkspaceScope) error {
	if scope.WorkspaceID() != uuid.UUID(i.WorkspaceID) {
		return fmt.Errorf("%w: invitation", domain.ErrNotFound)
	}
	return scope.Require(access.PermMemberManage)
}
