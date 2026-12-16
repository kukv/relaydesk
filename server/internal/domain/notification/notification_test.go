package notification_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

var now = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func newNotification(to user.ID) notification.Notification {
	return notification.New(workspace.NewID(), to, notification.KindAssigned, task.NewID(), comment.ID{}, false,
		activity.ByPrincipal(uid(9).Principal()), now)
}

func TestSnooze_Bounds(t *testing.T) {
	me := uid(1)
	tests := []struct {
		name  string
		until time.Time
		ok    bool
	}{
		{"now ちょうど", now, false},
		{"過去", now.Add(-time.Second), false},
		{"1 秒後", now.Add(time.Second), true},
		{"30 日ちょうど", now.Add(30 * 24 * time.Hour), true},
		{"30 日 + 1 秒", now.Add(30*24*time.Hour + time.Second), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newNotification(me).Snooze(me, tt.until, now)
			if tt.ok {
				if err != nil || !got.SnoozedUntil.Equal(tt.until) {
					t.Fatalf("got = %v, err = %v", got.SnoozedUntil, err)
				}
				return
			}
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
		})
	}
}

func TestOtherRecipientNotFound(t *testing.T) {
	n := newNotification(uid(1))
	other := uid(2)
	if _, err := n.MarkRead(other, now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("MarkRead err = %v", err)
	}
	if _, err := n.MarkUnread(other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("MarkUnread err = %v", err)
	}
	if _, err := n.Snooze(other, now.Add(time.Hour), now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Snooze err = %v", err)
	}
	if _, err := n.Unsnooze(other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Unsnooze err = %v", err)
	}
}

func TestMarkRead_And_Unread(t *testing.T) {
	me := uid(1)
	n := newNotification(me)
	if !n.IsUnread() {
		t.Fatal("new notification must be unread")
	}
	read, err := n.MarkRead(me, now)
	if err != nil || read.IsUnread() {
		t.Fatalf("err = %v, unread = %v", err, read.IsUnread())
	}
	if !n.IsUnread() {
		t.Error("original must not change")
	}
	again, _ := read.MarkRead(me, now.Add(time.Hour))
	if !again.ReadAt.Equal(now) {
		t.Errorf("ReadAt = %v, want first read time", again.ReadAt)
	}
	back, err := read.MarkUnread(me)
	if err != nil || !back.IsUnread() {
		t.Fatalf("err = %v, unread = %v", err, back.IsUnread())
	}
}

func TestIsSnoozed(t *testing.T) {
	me := uid(1)
	n := newNotification(me)
	if n.IsSnoozed(now) {
		t.Error("no snooze must not be snoozed")
	}
	until := now.Add(time.Hour)
	s, err := n.Snooze(me, until, now)
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsSnoozed(now) {
		t.Error("must be snoozed before until")
	}
	if s.IsSnoozed(until) {
		t.Error("must not be snoozed at until")
	}
	u, err := s.Unsnooze(me)
	if err != nil || u.IsSnoozed(now) {
		t.Fatalf("err = %v, snoozed = %v", err, u.IsSnoozed(now))
	}
}

func TestParseKind(t *testing.T) {
	for _, raw := range []string{"mentioned", "team_mentioned", "assigned", "status_changed", "commented", "agent_question"} {
		if k, err := notification.ParseKind(raw); err != nil || string(k) != raw {
			t.Errorf("%s: k = %v, err = %v", raw, k, err)
		}
	}
	if _, err := notification.ParseKind("other"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}
