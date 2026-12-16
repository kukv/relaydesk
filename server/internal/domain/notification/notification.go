// Package notification は受信箱に届く通知のドメインモデル。宛先の決め方は plan.go にある。
package notification

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// maxSnooze はスヌーズできる最長の期間。
const maxSnooze = 30 * 24 * time.Hour

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid notification id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Kind は通知の理由。
type Kind string

const (
	KindMentioned     Kind = "mentioned"
	KindTeamMentioned Kind = "team_mentioned"
	KindAssigned      Kind = "assigned"
	KindStatusChanged Kind = "status_changed"
	KindCommented     Kind = "commented"
	// KindAgentQuestion はエージェントが確認を求めた質問。返事を待っている。
	KindAgentQuestion Kind = "agent_question"
)

func ParseKind(raw string) (Kind, error) {
	switch k := Kind(raw); k {
	case KindMentioned, KindTeamMentioned, KindAssigned, KindStatusChanged, KindCommented, KindAgentQuestion:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid notification kind", domain.ErrValidation)
}

func (k Kind) IsMentioned() bool     { return k == KindMentioned }
func (k Kind) IsTeamMentioned() bool { return k == KindTeamMentioned }
func (k Kind) IsAssigned() bool      { return k == KindAssigned }
func (k Kind) IsStatusChanged() bool { return k == KindStatusChanged }
func (k Kind) IsCommented() bool     { return k == KindCommented }
func (k Kind) IsAgentQuestion() bool { return k == KindAgentQuestion }

// priority は大きいほど優先する。agent_question > mentioned > team_mentioned > assigned > commented > status_changed。
func (k Kind) priority() int {
	switch k {
	case KindAgentQuestion:
		return 6
	case KindMentioned:
		return 5
	case KindTeamMentioned:
		return 4
	case KindAssigned:
		return 3
	case KindCommented:
		return 2
	case KindStatusChanged:
		return 1
	}
	return 0
}

// Notification は 1 人の宛先への通知。ReadAt と SnoozedUntil のゼロ値は、未読・スヌーズなしを表す。
// コメントに由来しない通知(担当やステータスの変更)は HasComment が false で CommentID が空。
type Notification struct {
	ID           ID
	WorkspaceID  workspace.ID
	Recipient    user.ID
	Kind         Kind
	TaskID       task.ID
	CommentID    comment.ID
	HasComment   bool
	Actor        activity.Actor
	At           time.Time
	ReadAt       time.Time
	SnoozedUntil time.Time
}

// New は未読・スヌーズなしの通知を作る。
func New(ws workspace.ID, to user.ID, kind Kind, t task.ID, c comment.ID, hasComment bool, actor activity.Actor, now time.Time) Notification {
	return Notification{
		ID:          NewID(),
		WorkspaceID: ws,
		Recipient:   to,
		Kind:        kind,
		TaskID:      t,
		CommentID:   c,
		HasComment:  hasComment,
		Actor:       actor,
		At:          now,
	}
}

func (n Notification) IsUnread() bool {
	return n.ReadAt.IsZero()
}

// IsSnoozed は now の時点でスヌーズ中か。期限ちょうどは終わったものとして扱う。
func (n Notification) IsSnoozed(now time.Time) bool {
	return n.SnoozedUntil.After(now)
}

// requireRecipient は who が宛先でなければ ErrNotFound を返す(他人の通知の存在を知らせない)。
func (n Notification) requireRecipient(who user.ID) error {
	if n.Recipient != who {
		return fmt.Errorf("%w: notification", domain.ErrNotFound)
	}
	return nil
}

// MarkRead は既読にする。既読なら最初の既読日時を保つ。
func (n Notification) MarkRead(who user.ID, now time.Time) (Notification, error) {
	if err := n.requireRecipient(who); err != nil {
		return Notification{}, err
	}
	if n.IsUnread() {
		n.ReadAt = now
	}
	return n, nil
}

func (n Notification) MarkUnread(who user.ID) (Notification, error) {
	if err := n.requireRecipient(who); err != nil {
		return Notification{}, err
	}
	n.ReadAt = time.Time{}
	return n, nil
}

// Snooze は until までスヌーズする。until は now より後で、now から 30 日以内でなければ ErrValidation。
func (n Notification) Snooze(who user.ID, until, now time.Time) (Notification, error) {
	if err := n.requireRecipient(who); err != nil {
		return Notification{}, err
	}
	if !until.After(now) {
		return Notification{}, fmt.Errorf("%w: snooze must end in the future", domain.ErrValidation)
	}
	if until.After(now.Add(maxSnooze)) {
		return Notification{}, fmt.Errorf("%w: snooze must be within 30 days", domain.ErrValidation)
	}
	n.SnoozedUntil = until
	return n, nil
}

func (n Notification) Unsnooze(who user.ID) (Notification, error) {
	if err := n.requireRecipient(who); err != nil {
		return Notification{}, err
	}
	n.SnoozedUntil = time.Time{}
	return n, nil
}
