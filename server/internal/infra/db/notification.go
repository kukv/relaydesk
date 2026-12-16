package db

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// taskSubscriptionRow はタスクの購読 1 件。プロジェクトは持たず、可視性は tasks を介して見る。
type taskSubscriptionRow struct {
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null;index:idx_task_subscriptions_user,priority:1"`
	TaskID      uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID      uuid.UUID `gorm:"type:uuid;primaryKey;index:idx_task_subscriptions_user,priority:2"`
	CreatedAt   time.Time
}

func (taskSubscriptionRow) TableName() string { return "task_subscriptions" }

// notificationRow は受信箱の通知 1 件。プロジェクトは持たず、可視性は tasks を介して見る。行為者の列は
// task_activities と同じ形。read_at・snoozed_until の NULL は未読・スヌーズなし。
type notificationRow struct {
	ID                 uuid.UUID  `gorm:"type:uuid;primaryKey;index:idx_notifications_recipient,priority:3"`
	WorkspaceID        uuid.UUID  `gorm:"type:uuid;not null;index:idx_notifications_recipient,priority:1"`
	RecipientID        uuid.UUID  `gorm:"type:uuid;not null;index:idx_notifications_recipient,priority:2"`
	Kind               string     `gorm:"type:text;not null"`
	TaskID             uuid.UUID  `gorm:"type:uuid;not null;index:idx_notifications_task"`
	CommentID          *uuid.UUID `gorm:"type:uuid"`
	ActorKind          string     `gorm:"type:text;not null"`
	ActorPrincipalKind *string    `gorm:"type:text"`
	ActorPrincipalID   *uuid.UUID `gorm:"type:uuid"`
	OnBehalfKind       *string    `gorm:"type:text"`
	OnBehalfID         *uuid.UUID `gorm:"type:uuid"`
	RuleID             *uuid.UUID `gorm:"type:uuid"`
	CreatedAt          time.Time  `gorm:"not null"`
	ReadAt             *time.Time
	SnoozedUntil       *time.Time
}

func (notificationRow) TableName() string { return "notifications" }

func toNotificationRow(n notification.Notification) notificationRow {
	row := notificationRow{
		ID:           uuid.UUID(n.ID),
		WorkspaceID:  uuid.UUID(n.WorkspaceID),
		RecipientID:  uuid.UUID(n.Recipient),
		Kind:         string(n.Kind),
		TaskID:       uuid.UUID(n.TaskID),
		CommentID:    optionalUUID(uuid.UUID(n.CommentID), n.HasComment),
		ActorKind:    string(n.Actor.Kind),
		RuleID:       optionalUUID(n.Actor.RuleID, n.Actor.RuleID != uuid.Nil),
		CreatedAt:    n.At,
		ReadAt:       optionalTime(n.ReadAt),
		SnoozedUntil: optionalTime(n.SnoozedUntil),
	}
	row.ActorPrincipalKind, row.ActorPrincipalID = principalColumns(n.Actor.Principal)
	row.OnBehalfKind, row.OnBehalfID = principalColumns(n.Actor.OnBehalfOf)
	return row
}

func (row notificationRow) toDomain() (notification.Notification, error) {
	corrupt := func(err error) (notification.Notification, error) {
		return notification.Notification{}, fmt.Errorf("corrupt notification %s: %v", row.ID, err)
	}
	kind, err := notification.ParseKind(row.Kind)
	if err != nil {
		return corrupt(err)
	}
	actorKind, err := activity.ParseActorKind(row.ActorKind)
	if err != nil {
		return corrupt(err)
	}
	who, err := principalFromColumns(row.ActorPrincipalKind, row.ActorPrincipalID)
	if err != nil {
		return corrupt(err)
	}
	onBehalf, err := principalFromColumns(row.OnBehalfKind, row.OnBehalfID)
	if err != nil {
		return corrupt(err)
	}
	n := notification.Notification{
		ID:          notification.ID(row.ID),
		WorkspaceID: workspace.ID(row.WorkspaceID),
		Recipient:   user.ID(row.RecipientID),
		Kind:        kind,
		TaskID:      task.ID(row.TaskID),
		Actor:       activity.Actor{Kind: actorKind, Principal: who, OnBehalfOf: onBehalf},
		At:          row.CreatedAt,
	}
	if row.CommentID != nil {
		n.CommentID, n.HasComment = comment.ID(*row.CommentID), true
	}
	if row.RuleID != nil {
		n.Actor.RuleID = *row.RuleID
	}
	if row.ReadAt != nil {
		n.ReadAt = *row.ReadAt
	}
	if row.SnoozedUntil != nil {
		n.SnoozedUntil = *row.SnoozedUntil
	}
	return n, nil
}

// inboxItemRow は通知の行に、タスクの今の番号とタイトル、プロジェクトのキーを付けたもの。GORM は小文字の型の埋め込みを
// 読まないので、名前を付けて embedded にする。
type inboxItemRow struct {
	Notification notificationRow `gorm:"embedded"`
	TaskNumber   int
	TaskTitle    string
	ProjectKey   string
}

func (row inboxItemRow) toDomain() (appnotification.InboxItem, error) {
	n, err := row.Notification.toDomain()
	if err != nil {
		return appnotification.InboxItem{}, err
	}
	corrupt := func(err error) (appnotification.InboxItem, error) {
		return appnotification.InboxItem{}, fmt.Errorf("corrupt notification %s: %v", row.Notification.ID, err)
	}
	pk, err := project.NewKey(row.ProjectKey)
	if err != nil {
		return corrupt(err)
	}
	num, err := task.NewNumber(row.TaskNumber)
	if err != nil {
		return corrupt(err)
	}
	title, err := task.NewTitle(row.TaskTitle)
	if err != nil {
		return corrupt(err)
	}
	return appnotification.InboxItem{Notification: n, TaskKey: task.NewKey(pk, num), TaskTitle: title}, nil
}

type NotificationRepository struct{ DB *gorm.DB }

func NewNotificationRepository(db *gorm.DB) *NotificationRepository {
	return &NotificationRepository{DB: db}
}

var _ appnotification.Repository = (*NotificationRepository)(nil)

// inSubscriptionProject はスコープのプロジェクトのタスク t の購読に絞る。
func (r *NotificationRepository) inSubscriptionProject(ctx context.Context, ps access.ProjectScope, t task.ID) *gorm.DB {
	tasks := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}).Select("tasks.id"), ps)
	return conn(ctx, r.DB).Model(&taskSubscriptionRow{}).
		Where("task_subscriptions.workspace_id = ? AND task_subscriptions.task_id = ? AND task_subscriptions.task_id IN (?)",
			ps.Workspace().WorkspaceID(), uuid.UUID(t), tasks)
}

// Subscribe は (task_id, user_id) の一意制約にぶつかった行を飛ばして足す(再試行・同時の購読でも重ならない)。
// 同じタスクへの同時の購読が一意索引の上で互いを待たないよう、人の ID 昇順に足す。
func (r *NotificationRepository) Subscribe(ctx context.Context, ws workspace.ID, t task.ID, users []user.ID) error {
	if len(users) == 0 {
		return nil
	}
	ids := slices.Clone(users)
	slices.SortFunc(ids, func(a, b user.ID) int { return slices.Compare(a[:], b[:]) })
	rows := make([]taskSubscriptionRow, 0, len(ids))
	for _, u := range slices.Compact(ids) {
		rows = append(rows, taskSubscriptionRow{WorkspaceID: uuid.UUID(ws), TaskID: uuid.UUID(t), UserID: uuid.UUID(u)})
	}
	if err := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
		return fmt.Errorf("subscribe task: %w", err)
	}
	return nil
}

func (r *NotificationRepository) Unsubscribe(ctx context.Context, ps access.ProjectScope, t task.ID, u user.ID) error {
	if err := r.inSubscriptionProject(ctx, ps, t).Where("task_subscriptions.user_id = ?", uuid.UUID(u)).
		Delete(&taskSubscriptionRow{}).Error; err != nil {
		return fmt.Errorf("unsubscribe task: %w", err)
	}
	return nil
}

func (r *NotificationRepository) IsSubscribed(ctx context.Context, ps access.ProjectScope, t task.ID, u user.ID) (bool, error) {
	var n int64
	if err := r.inSubscriptionProject(ctx, ps, t).Where("task_subscriptions.user_id = ?", uuid.UUID(u)).Count(&n).Error; err != nil {
		return false, fmt.Errorf("find task subscription: %w", err)
	}
	return n > 0, nil
}

func (r *NotificationRepository) Subscribers(ctx context.Context, ps access.ProjectScope, t task.ID) ([]user.ID, error) {
	var ids []uuid.UUID
	if err := r.inSubscriptionProject(ctx, ps, t).Order("task_subscriptions.user_id").
		Pluck("task_subscriptions.user_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("list task subscribers: %w", err)
	}
	out := make([]user.ID, 0, len(ids))
	for _, id := range ids {
		out = append(out, user.ID(id))
	}
	return out, nil
}

func (r *NotificationRepository) Insert(ctx context.Context, ns []notification.Notification) error {
	if len(ns) == 0 {
		return nil
	}
	rows := make([]notificationRow, 0, len(ns))
	for _, n := range ns {
		rows = append(rows, toNotificationRow(n))
	}
	if err := conn(ctx, r.DB).Create(&rows).Error; err != nil {
		return fmt.Errorf("insert notifications: %w", err)
	}
	return nil
}

func (r *NotificationRepository) RemoveUser(ctx context.Context, ws workspace.ID, u user.ID) error {
	c := conn(ctx, r.DB)
	if err := c.Where("workspace_id = ? AND user_id = ?", uuid.UUID(ws), uuid.UUID(u)).Delete(&taskSubscriptionRow{}).Error; err != nil {
		return fmt.Errorf("remove user's task subscriptions: %w", err)
	}
	if err := c.Where("workspace_id = ? AND recipient_id = ?", uuid.UUID(ws), uuid.UUID(u)).Delete(&notificationRow{}).Error; err != nil {
		return fmt.Errorf("remove user's notifications: %w", err)
	}
	return nil
}

// inInbox は scope の行為者に宛てた通知のうち、見られるプロジェクトのタスクのものに絞る。タスクの表は副問い合わせで
// 見るだけで JOIN しないので、FOR UPDATE や UPDATE でもタスクの行を押さえない。
func (r *NotificationRepository) inInbox(ctx context.Context, scope access.WorkspaceScope) *gorm.DB {
	tasks := conn(ctx, r.DB).Model(&taskRow{}).Select("tasks.id").
		Where("tasks.workspace_id = ? AND tasks.project_id IN (?)", scope.WorkspaceID(), visibleProjectIDs(conn(ctx, r.DB), scope))
	return conn(ctx, r.DB).Model(&notificationRow{}).
		Where("notifications.workspace_id = ? AND notifications.recipient_id = ? AND notifications.task_id IN (?)",
			scope.WorkspaceID(), scope.Principal().ID, tasks)
}

// inboxItems は inInbox にタスクの番号とタイトル、プロジェクトのキーを付けて読む(読むときだけ使う)。
func (r *NotificationRepository) inboxItems(ctx context.Context, scope access.WorkspaceScope) *gorm.DB {
	return r.inInbox(ctx, scope).
		Select("notifications.*, tasks.number AS task_number, tasks.title AS task_title, projects.key AS project_key").
		Joins("JOIN tasks ON tasks.id = notifications.task_id").
		Joins("JOIN projects ON projects.id = tasks.project_id")
}

// notSnoozed はスヌーズ中でない(期限が無いか、now 以前の)通知に絞る。期限ちょうどは終わったものとして扱う。
func notSnoozed(q *gorm.DB, now time.Time) *gorm.DB {
	return q.Where("(notifications.snoozed_until IS NULL OR notifications.snoozed_until <= ?)", now)
}

// awaitingReply はまだ返事を待っている質問の通知に絞る。run が確認待ちで、待っている質問がその通知のコメントのもの。
func awaitingReply(q *gorm.DB) *gorm.DB {
	return q.Where("notifications.kind = ?", string(notification.KindAgentQuestion)).
		Where("EXISTS (SELECT 1 FROM agent_runs WHERE agent_runs.state = ? AND agent_runs.reply_wait_comment_id = notifications.comment_id)",
			string(agentrun.StateWaitingReply))
}

func (r *NotificationRepository) List(ctx context.Context, scope access.WorkspaceScope, f appnotification.InboxFilter, now time.Time) ([]appnotification.InboxItem, error) {
	q := r.inboxItems(ctx, scope)
	if f.Snoozed {
		q = q.Where("notifications.snoozed_until > ?", now)
	} else {
		q = notSnoozed(q, now)
	}
	if f.UnreadOnly {
		q = q.Where("notifications.read_at IS NULL")
	}
	if f.Waiting {
		q = awaitingReply(q)
	}
	if f.HasBefore {
		q = q.Where("notifications.id < ?", uuid.UUID(f.Before))
	}
	var rows []inboxItemRow
	if err := q.Order("notifications.id DESC").Limit(f.Limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	out := make([]appnotification.InboxItem, 0, len(rows))
	for _, row := range rows {
		item, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func (r *NotificationRepository) UnreadCount(ctx context.Context, scope access.WorkspaceScope, now time.Time) (int, error) {
	var n int64
	if err := notSnoozed(r.inInbox(ctx, scope), now).Where("notifications.read_at IS NULL").Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count unread notifications: %w", err)
	}
	return int(n), nil
}

func (r *NotificationRepository) FindForUpdate(ctx context.Context, scope access.WorkspaceScope, id notification.ID) (notification.Notification, error) {
	var rows []notificationRow
	if err := r.inInbox(ctx, scope).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("notifications.id = ?", uuid.UUID(id)).Find(&rows).Error; err != nil {
		return notification.Notification{}, fmt.Errorf("find notification: %w", err)
	}
	if len(rows) == 0 {
		return notification.Notification{}, fmt.Errorf("%w: notification", domain.ErrNotFound)
	}
	return rows[0].toDomain()
}

func (r *NotificationRepository) FindItem(ctx context.Context, scope access.WorkspaceScope, id notification.ID) (appnotification.InboxItem, error) {
	var rows []inboxItemRow
	if err := r.inboxItems(ctx, scope).Where("notifications.id = ?", uuid.UUID(id)).Find(&rows).Error; err != nil {
		return appnotification.InboxItem{}, fmt.Errorf("find notification: %w", err)
	}
	if len(rows) == 0 {
		return appnotification.InboxItem{}, fmt.Errorf("%w: notification", domain.ErrNotFound)
	}
	return rows[0].toDomain()
}

// Save は既読とスヌーズの列だけを書く。ゼロ値は NULL(未読・スヌーズなし)として書く。
func (r *NotificationRepository) Save(ctx context.Context, scope access.WorkspaceScope, n notification.Notification) error {
	res := r.inInbox(ctx, scope).Where("notifications.id = ?", uuid.UUID(n.ID)).
		Updates(map[string]any{"read_at": optionalTime(n.ReadAt), "snoozed_until": optionalTime(n.SnoozedUntil)})
	if res.Error != nil {
		return fmt.Errorf("save notification: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: notification", domain.ErrNotFound)
	}
	return nil
}

func (r *NotificationRepository) MarkAllRead(ctx context.Context, scope access.WorkspaceScope, now time.Time) error {
	if err := r.inInbox(ctx, scope).Where("notifications.read_at IS NULL").Update("read_at", now).Error; err != nil {
		return fmt.Errorf("mark all notifications read: %w", err)
	}
	return nil
}
