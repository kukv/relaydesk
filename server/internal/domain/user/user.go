// Package user は利用者のドメインモデル。
package user

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
)

const (
	maxDisplayNameLength = 100
	maxEmailLength       = 320

	// serviceAccountSubjectPrefix は IdP が発行しない形の sub の接頭辞。
	serviceAccountSubjectPrefix = "relaydesk:automation:"
	serviceAccountDisplayName   = "自動化"

	// namedServiceAccountSubjectPrefix は手で作ったサービスアカウントの sub の接頭辞。後ろに利用者の ID を続ける。
	namedServiceAccountSubjectPrefix = "relaydesk:service-account:"
)

type AuthSubject struct {
	v string
}

func NewAuthSubject(raw string) (AuthSubject, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return AuthSubject{}, fmt.Errorf("%w: auth subject must not be blank", domain.ErrValidation)
	}
	return AuthSubject{v: v}, nil
}

func (s AuthSubject) String() string {
	return s.v
}

// ServiceAccountSubject はワークスペース ws のサービスアカウントの sub を返す。サービスアカウントを引くためだけに使い、
// サービスアカウントかどうかの判定には使わない(User.IsServiceAccount で判定する)。
func ServiceAccountSubject(ws uuid.UUID) AuthSubject {
	return AuthSubject{v: serviceAccountSubjectPrefix + ws.String()}
}

type Email struct {
	v string
}

func NewEmail(raw string) (Email, error) {
	v := lowerASCII(strings.TrimSpace(raw))
	if utf8.RuneCountInString(v) > maxEmailLength {
		return Email{}, fmt.Errorf("%w: email must be at most %d characters", domain.ErrValidation, maxEmailLength)
	}
	local, host, ok := strings.Cut(v, "@")
	if !ok || local == "" || host == "" || strings.Contains(host, "@") {
		return Email{}, fmt.Errorf("%w: invalid email", domain.ErrValidation)
	}
	return Email{v: v}, nil
}

func (e Email) String() string {
	return e.v
}

type DisplayName struct {
	v string
}

func NewDisplayName(raw string) (DisplayName, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxDisplayNameLength {
		return DisplayName{}, fmt.Errorf("%w: display name must be 1-%d characters", domain.ErrValidation, maxDisplayNameLength)
	}
	return DisplayName{v: v}, nil
}

func (n DisplayName) String() string {
	return n.v
}

// User は登録済みの利用者。ServiceAccount は人ではない利用者(自動化と、手で作ったサービスアカウント)の印で、作るときに
// 決まり、後から変わらない。
type User struct {
	ID             ID
	Subject        AuthSubject
	Profile        Profile
	SystemAdmin    bool
	ServiceAccount bool
	// DisabledAt は無効にした日時。零値なら有効。
	DisabledAt time.Time
}

// Register は IdP の subject と属性から新しい利用者を作る。システム管理者ではない。
func Register(subject AuthSubject, p Profile) User {
	return User{ID: NewID(), Subject: subject, Profile: p}
}

// RegisterServiceAccount はワークスペース ws の自動化のサービスアカウント(1 つだけ)を作る。ログインできず、メールアドレスを
// 持たない。
func RegisterServiceAccount(ws uuid.UUID) User {
	return User{
		ID:             NewID(),
		Subject:        ServiceAccountSubject(ws),
		Profile:        Profile{DisplayName: AutomationDisplayName()},
		ServiceAccount: true,
	}
}

// RegisterNamedServiceAccount は name のサービスアカウントを作る。ログインできず、メールアドレスを持たない。
func RegisterNamedServiceAccount(name DisplayName) User {
	id := NewID()
	return User{
		ID:             id,
		Subject:        AuthSubject{v: namedServiceAccountSubjectPrefix + id.String()},
		Profile:        Profile{DisplayName: name},
		ServiceAccount: true,
	}
}

// AutomationDisplayName は自動化のサービスアカウントの表示名を返す。
func AutomationDisplayName() DisplayName {
	return DisplayName{v: serviceAccountDisplayName}
}

// IsServiceAccount はサービスアカウント(人ではない利用者)かを返す。
func (u User) IsServiceAccount() bool {
	return u.ServiceAccount
}

// UpdateProfile は IdP から得た最新の属性に差し替えたコピーを返す。
func (u User) UpdateProfile(p Profile) User {
	u.Profile = p
	return u
}

// Rename は表示名だけを変えたコピーを返す。
func (u User) Rename(name DisplayName) User {
	u.Profile.DisplayName = name
	return u
}

// GrantSystemAdmin はシステム管理者にしたコピーを返す。
func (u User) GrantSystemAdmin() User {
	u.SystemAdmin = true
	return u
}

// RevokeSystemAdmin はシステム管理者を外したコピーを返す。remainingAdmins は自分を除いた残りの有効な管理者数で、
// 0 なら最後の管理者を外すことになるため ErrConflict を返す。
func (u User) RevokeSystemAdmin(remainingAdmins int) (User, error) {
	if remainingAdmins <= 0 {
		return User{}, fmt.Errorf("%w: cannot remove the last system admin", domain.ErrConflict)
	}
	u.SystemAdmin = false
	return u, nil
}

// Disabled は無効にされていれば真。無効の利用者は API を使えない。
func (u User) Disabled() bool {
	return !u.DisabledAt.IsZero()
}

// RequireEnabled は無効にされていれば ErrForbidden を返す。無効の利用者は新しい認可(MCP の接続)を作れない。
func (u User) RequireEnabled() error {
	if u.Disabled() {
		return fmt.Errorf("%w: user disabled", domain.ErrForbidden)
	}
	return nil
}

// Disable は by が u を無効にしたコピーを返す。remainingAdmins は u を除いた残りの有効なシステム管理者数。
// 自分自身を無効にしようとしたら ErrValidation、システム管理者の u を無効にして 0 になるなら ErrConflict。
// すでに無効なら無効にした日時を変えない。
func (u User) Disable(by ID, remainingAdmins int, now time.Time) (User, error) {
	if u.ID == by {
		return User{}, fmt.Errorf("%w: cannot disable yourself", domain.ErrValidation)
	}
	if u.SystemAdmin && remainingAdmins <= 0 {
		return User{}, fmt.Errorf("%w: cannot disable the last system admin", domain.ErrConflict)
	}
	if !u.Disabled() {
		u.DisabledAt = now
	}
	return u, nil
}

// Enable は有効に戻したコピーを返す。
func (u User) Enable() User {
	u.DisabledAt = time.Time{}
	return u
}

// Profile は IdP の userinfo から得た利用者の属性。
type Profile struct {
	Email         Email
	HasEmail      bool
	EmailVerified bool
	DisplayName   DisplayName
}

// VerifiedEmail は確認済みのメールアドレスだけを返す。
func (p Profile) VerifiedEmail() (Email, bool) {
	if p.HasEmail && p.EmailVerified {
		return p.Email, true
	}
	return Email{}, false
}

// lowerASCII は ASCII の A-Z だけを小文字にする。strings.ToLower は KELVIN SIGN(U+212A)などを
// ASCII に畳み込み、別のアドレスを同一視してしまうため使わない。
func lowerASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}
