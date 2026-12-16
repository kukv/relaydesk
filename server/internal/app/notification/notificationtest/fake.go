// Package notificationtest は通知と購読のユースケースのテストで使うフェイクを提供する。
package notificationtest

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type subscription struct {
	ws   workspace.ID
	task task.ID
	user user.ID
}

// Repository は appnotification.Repository のインメモリ実装。購読はスコープを見ない(見られるかは Service が作る
// ProjectScope が判定する。本物はタスクの表を介してスコープのプロジェクトのタスクに絞る)。受信箱はスコープの
// ワークスペースと行為者で絞るが、プロジェクトの可視性は見ない。トランザクションは持たない。
type Repository struct {
	subs          []subscription
	notifications []notification.Notification
}

var _ appnotification.Repository = (*Repository)(nil)

func NewRepository() *Repository {
	return &Repository{}
}

func (f *Repository) Subscribe(_ context.Context, ws workspace.ID, t task.ID, users []user.ID) error {
	for _, u := range users {
		s := subscription{ws: ws, task: t, user: u}
		if !slices.Contains(f.subs, s) {
			f.subs = append(f.subs, s)
		}
	}
	return nil
}

func (f *Repository) Unsubscribe(_ context.Context, _ access.ProjectScope, t task.ID, u user.ID) error {
	f.subs = slices.DeleteFunc(f.subs, func(s subscription) bool { return s.task == t && s.user == u })
	return nil
}

func (f *Repository) IsSubscribed(_ context.Context, _ access.ProjectScope, t task.ID, u user.ID) (bool, error) {
	return slices.ContainsFunc(f.subs, func(s subscription) bool { return s.task == t && s.user == u }), nil
}

func (f *Repository) Subscribers(_ context.Context, _ access.ProjectScope, t task.ID) ([]user.ID, error) {
	return f.SubscribersOf(t), nil
}

func (f *Repository) Insert(_ context.Context, ns []notification.Notification) error {
	f.notifications = append(f.notifications, ns...)
	return nil
}

func (f *Repository) RemoveUser(_ context.Context, ws workspace.ID, u user.ID) error {
	f.subs = slices.DeleteFunc(f.subs, func(s subscription) bool { return s.ws == ws && s.user == u })
	f.notifications = slices.DeleteFunc(f.notifications, func(n notification.Notification) bool {
		return n.WorkspaceID == ws && n.Recipient == u
	})
	return nil
}

// mine は scope のワークスペースで scope の行為者に宛てた通知か。
func mine(scope access.WorkspaceScope, n notification.Notification) bool {
	return uuid.UUID(n.WorkspaceID) == scope.WorkspaceID() && n.Recipient.Principal() == scope.Principal()
}

// List は受信箱の通知を返す。可視性は見ず、タスクのキーとタイトルは空のまま返す。
func (f *Repository) List(_ context.Context, scope access.WorkspaceScope, filter appnotification.InboxFilter, now time.Time) ([]appnotification.InboxItem, error) {
	out := []appnotification.InboxItem{}
	for _, n := range f.notifications {
		if !mine(scope, n) || n.IsSnoozed(now) != filter.Snoozed || (filter.UnreadOnly && !n.IsUnread()) || (filter.Waiting && !n.Kind.IsAgentQuestion()) ||
			(filter.HasBefore && cmp.Compare(n.ID.String(), filter.Before.String()) >= 0) {
			continue
		}
		out = append(out, appnotification.InboxItem{Notification: n})
	}
	slices.SortFunc(out, func(a, b appnotification.InboxItem) int {
		return cmp.Compare(b.Notification.ID.String(), a.Notification.ID.String())
	})
	return out[:min(len(out), filter.Limit)], nil
}

func (f *Repository) UnreadCount(_ context.Context, scope access.WorkspaceScope, now time.Time) (int, error) {
	c := 0
	for _, n := range f.notifications {
		if mine(scope, n) && n.IsUnread() && !n.IsSnoozed(now) {
			c++
		}
	}
	return c, nil
}

func (f *Repository) FindForUpdate(_ context.Context, scope access.WorkspaceScope, id notification.ID) (notification.Notification, error) {
	for _, n := range f.notifications {
		if n.ID == id && mine(scope, n) {
			return n, nil
		}
	}
	return notification.Notification{}, fmt.Errorf("%w: notification", domain.ErrNotFound)
}

// FindItem は通知を返す。タスクのキーとタイトルは空のまま返す。
func (f *Repository) FindItem(ctx context.Context, scope access.WorkspaceScope, id notification.ID) (appnotification.InboxItem, error) {
	n, err := f.FindForUpdate(ctx, scope, id)
	if err != nil {
		return appnotification.InboxItem{}, err
	}
	return appnotification.InboxItem{Notification: n}, nil
}

func (f *Repository) Save(_ context.Context, scope access.WorkspaceScope, n notification.Notification) error {
	for i, x := range f.notifications {
		if x.ID == n.ID && mine(scope, x) {
			f.notifications[i].ReadAt, f.notifications[i].SnoozedUntil = n.ReadAt, n.SnoozedUntil
			return nil
		}
	}
	return fmt.Errorf("%w: notification", domain.ErrNotFound)
}

func (f *Repository) MarkAllRead(_ context.Context, scope access.WorkspaceScope, now time.Time) error {
	for i, n := range f.notifications {
		if mine(scope, n) && n.IsUnread() {
			f.notifications[i].ReadAt = now
		}
	}
	return nil
}

// SubscribersOf はタスク t の購読者を購読した順に返す。無ければ空のスライス。
func (f *Repository) SubscribersOf(t task.ID) []user.ID {
	out := []user.ID{}
	for _, s := range f.subs {
		if s.task == t {
			out = append(out, s.user)
		}
	}
	return out
}

// Notifications は保存した通知を保存した順に返す。
func (f *Repository) Notifications() []notification.Notification {
	return slices.Clone(f.notifications)
}

// Noop は通知を作らない Notifier(apptask.Notifier と appcomment.Notifier を満たす)。通知を見ないテストで使う。
type Noop struct{}

func (Noop) TaskCreated(context.Context, access.ProjectScope, activity.Actor, task.Task) error {
	return nil
}

func (Noop) TaskUpdated(context.Context, access.ProjectScope, activity.Actor, task.Task, task.Task) error {
	return nil
}

func (Noop) CommentPosted(context.Context, access.ProjectScope, activity.Actor, task.Task, comment.Comment) error {
	return nil
}

func (Noop) QuestionPosted(context.Context, access.ProjectScope, activity.Actor, task.Task, comment.Comment, []mention.Mention) error {
	return nil
}

func (Noop) CommentEdited(context.Context, access.ProjectScope, activity.Actor, task.Task, comment.Comment, comment.Comment) error {
	return nil
}
