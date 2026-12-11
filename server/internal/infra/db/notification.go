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
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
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
