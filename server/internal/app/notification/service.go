package appnotification

import (
	"context"
	"fmt"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Deps は Service が使う Repository と、他のコンテキストの読み取り。
type Deps struct {
	Repo     Repository
	Scopes   Scoper
	Projects ProjectScoper
	Tasks    TaskLocator
	Tx       app.TxRunner
	Events   app.Publisher
	Now      func() time.Time
}

// Service はタスクの購読と受信箱を本人が見る・変えるユースケース。購読はタスクを見られる人(PermProjectRead)なら
// 誰でも使え、見られないプロジェクトのタスクは ErrNotFound。受信箱はワークスペースのメンバーなら使え、本人宛ての
// 見られるプロジェクトのタスクの通知だけを扱う。
type Service struct {
	repo     Repository
	scopes   Scoper
	projects ProjectScoper
	tasks    TaskLocator
	tx       app.TxRunner
	events   app.Publisher
	now      func() time.Time
}

func NewService(d Deps) *Service {
	return &Service{
		repo: d.Repo, scopes: d.Scopes, projects: d.Projects, tasks: d.Tasks, tx: d.Tx, events: d.Events, now: d.Now,
	}
}

const (
	defaultInboxLimit = 50
	maxInboxLimit     = 100
)

// Change は通知 1 件への変更。SetRead なら Read(true で既読、false で未読)にする。SetSnooze なら、HasSnooze のとき
// SnoozeUntil までスヌーズし、そうでなければスヌーズを解く。
type Change struct {
	SetRead     bool
	Read        bool
	SetSnooze   bool
	SnoozeUntil time.Time
	HasSnooze   bool
}

// Inbox は行為者の受信箱(f.Snoozed ならスヌーズの一覧)を新しい順に返す。f.Limit は 1〜100 で、0 なら 50。
// それ以外は ErrValidation。
func (s *Service) Inbox(ctx context.Context, actor user.ID, ws workspace.ID, f InboxFilter) ([]InboxItem, error) {
	switch {
	case f.Limit == 0:
		f.Limit = defaultInboxLimit
	case f.Limit < 1 || f.Limit > maxInboxLimit:
		return nil, fmt.Errorf("%w: limit must be between 1 and %d", domain.ErrValidation, maxInboxLimit)
	}
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	return s.repo.List(ctx, scope, f, s.now())
}

// UnreadCount は行為者の受信箱の未読の数を返す(スヌーズ中は数えない)。
func (s *Service) UnreadCount(ctx context.Context, actor user.ID, ws workspace.ID) (int, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return 0, err
	}
	return s.repo.UnreadCount(ctx, scope, s.now())
}

// Update は行為者の通知 id を ch のとおりに変える。他人の通知と見られないものは ErrNotFound、スヌーズの期限が今以前か
// 30 日より先なら ErrValidation。変えたら本人に NotificationChanged を出す。
func (s *Service) Update(ctx context.Context, actor user.ID, ws workspace.ID, id notification.ID, ch Change) (InboxItem, error) {
	var out InboxItem
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		n, err := s.repo.FindForUpdate(ctx, scope, id)
		if err != nil {
			return err
		}
		if n, err = apply(n, actor, ch, s.now()); err != nil {
			return err
		}
		if err := s.repo.Save(ctx, scope, n); err != nil {
			return err
		}
		item, err := s.repo.FindItem(ctx, scope, id)
		if err != nil {
			return err
		}
		s.events.Publish(ctx, app.NotificationChanged{WorkspaceID: ws, Recipient: actor})
		out = item
		return nil
	})
	if err != nil {
		return InboxItem{}, err
	}
	return out, nil
}

// apply は ch を n に当てる。宛先でなければ ErrNotFound。
func apply(n notification.Notification, actor user.ID, ch Change, now time.Time) (notification.Notification, error) {
	var err error
	if ch.SetRead {
		if ch.Read {
			n, err = n.MarkRead(actor, now)
		} else {
			n, err = n.MarkUnread(actor)
		}
		if err != nil {
			return notification.Notification{}, err
		}
	}
	if ch.SetSnooze {
		if ch.HasSnooze {
			n, err = n.Snooze(actor, ch.SnoozeUntil, now)
		} else {
			n, err = n.Unsnooze(actor)
		}
		if err != nil {
			return notification.Notification{}, err
		}
	}
	return n, nil
}

// ReadAll は行為者の見られる未読の通知を(スヌーズ中も含めて)すべて既読にし、本人に NotificationChanged を出す。
// 見られない通知は未読のまま残す。
func (s *Service) ReadAll(ctx context.Context, actor user.ID, ws workspace.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := s.repo.MarkAllRead(ctx, scope, s.now()); err != nil {
			return err
		}
		s.events.Publish(ctx, app.NotificationChanged{WorkspaceID: ws, Recipient: actor})
		return nil
	})
}

// Subscription は行為者がタスク id を購読しているかを返す。
func (s *Service) Subscription(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (bool, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return false, err
	}
	pid, err := s.tasks.Locate(ctx, scope, id)
	if err != nil {
		return false, err
	}
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return false, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return false, err
	}
	return s.repo.IsSubscribed(ctx, ps, id, actor)
}

// Subscribe は行為者をタスク id の購読者にする。既に購読していても成功する。
func (s *Service) Subscribe(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.lockTask(ctx, actor, ws, id); err != nil {
			return err
		}
		return s.repo.Subscribe(ctx, ws, id, []user.ID{actor})
	})
}

// Unsubscribe は行為者のタスク id の購読を外す。購読していなくても成功する。
func (s *Service) Unsubscribe(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.lockTask(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		return s.repo.Unsubscribe(ctx, ps, id, actor)
	})
}

// lockTask はワークスペース(FOR SHARE)→ タスク id(FOR SHARE)の順に押さえ、タスクの ProjectScope を返す。
// トランザクションの中で呼ぶ。タスクの行を押さえるのは、削除・移動と直列にして、消えたタスクに購読を残さないため。
func (s *Service) lockTask(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (access.ProjectScope, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return access.ProjectScope{}, err
	}
	pid, err := s.tasks.Locate(ctx, scope, id)
	if err != nil {
		return access.ProjectScope{}, err
	}
	ps, err := s.projects.LockedProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return access.ProjectScope{}, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return access.ProjectScope{}, err
	}
	if _, err := s.tasks.FindShared(ctx, ps, id); err != nil {
		return access.ProjectScope{}, err
	}
	return ps, nil
}
