package httpapi

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// NotificationManager は通知と購読のユースケース。メンバーでない人の操作と、見られないプロジェクトのタスクの操作は
// 実装側が ErrNotFound にする。
type NotificationManager interface {
	Subscription(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (bool, error)
	Subscribe(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) error
	Unsubscribe(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) error
	Inbox(ctx context.Context, actor user.ID, ws workspace.ID, f appnotification.InboxFilter) ([]appnotification.InboxItem, error)
	UnreadCount(ctx context.Context, actor user.ID, ws workspace.ID) (int, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, id notification.ID, ch appnotification.Change) (appnotification.InboxItem, error)
	ReadAll(ctx context.Context, actor user.ID, ws workspace.ID) error
}

func (h *Handler) GetTaskSubscription(ctx context.Context, req api.GetTaskSubscriptionRequestObject) (api.GetTaskSubscriptionResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	on, err := h.notifications.Subscription(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId))
	if err != nil {
		return nil, err
	}
	return api.GetTaskSubscription200JSONResponse{Subscribed: on}, nil
}

func (h *Handler) SubscribeTask(ctx context.Context, req api.SubscribeTaskRequestObject) (api.SubscribeTaskResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.notifications.Subscribe(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId)); err != nil {
		return nil, err
	}
	return api.SubscribeTask200JSONResponse{Subscribed: true}, nil
}

func (h *Handler) UnsubscribeTask(ctx context.Context, req api.UnsubscribeTaskRequestObject) (api.UnsubscribeTaskResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.notifications.Unsubscribe(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId)); err != nil {
		return nil, err
	}
	return api.UnsubscribeTask200JSONResponse{Subscribed: false}, nil
}

func (h *Handler) ListNotifications(ctx context.Context, req api.ListNotificationsRequestObject) (api.ListNotificationsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	f, err := inboxFilter(req.Params)
	if err != nil {
		return nil, err
	}
	items, err := h.notifications.Inbox(ctx, actor.ID, workspace.ID(req.WorkspaceId), f)
	if err != nil {
		return nil, err
	}
	out := make(api.ListNotifications200JSONResponse, 0, len(items))
	for _, it := range items {
		out = append(out, toAPINotification(it))
	}
	return out, nil
}

// inboxFilter はクエリを読む。生成コードは enum も範囲も確かめないので、不明な view と、明示した limit=0(app では
// 既定の 50 を意味する)はここで ErrValidation にする。
func inboxFilter(p api.ListNotificationsParams) (appnotification.InboxFilter, error) {
	var f appnotification.InboxFilter
	if p.View != nil {
		if !p.View.Valid() {
			return f, fmt.Errorf("%w: view must be inbox, snoozed or waiting", domain.ErrValidation)
		}
		f.Snoozed = *p.View == api.ListNotificationsParamsViewSnoozed
		f.Waiting = *p.View == api.ListNotificationsParamsViewWaiting
	}
	if p.UnreadOnly != nil {
		f.UnreadOnly = *p.UnreadOnly
	}
	if p.Before != nil {
		f.Before, f.HasBefore = notification.ID(*p.Before), true
	}
	if p.Limit != nil {
		if *p.Limit == 0 {
			return f, fmt.Errorf("%w: limit must be between 1 and 100", domain.ErrValidation)
		}
		f.Limit = *p.Limit
	}
	return f, nil
}

func (h *Handler) GetNotificationUnreadCount(ctx context.Context, req api.GetNotificationUnreadCountRequestObject) (api.GetNotificationUnreadCountResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	n, err := h.notifications.UnreadCount(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.GetNotificationUnreadCount200JSONResponse{Count: n}, nil
}

func (h *Handler) UpdateNotification(ctx context.Context, req api.UpdateNotificationRequestObject) (api.UpdateNotificationResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	b := req.Body
	var ch appnotification.Change
	if b.Read != nil {
		ch.SetRead, ch.Read = true, *b.Read
	}
	if b.SnoozedUntil.IsSpecified() {
		ch.SetSnooze = true
		if !b.SnoozedUntil.IsNull() {
			ch.SnoozeUntil, ch.HasSnooze = b.SnoozedUntil.MustGet(), true
		}
	}
	it, err := h.notifications.Update(ctx, actor.ID, workspace.ID(req.WorkspaceId), notification.ID(req.NotificationId), ch)
	if err != nil {
		return nil, err
	}
	return api.UpdateNotification200JSONResponse(toAPINotification(it)), nil
}

func (h *Handler) ReadAllNotifications(ctx context.Context, req api.ReadAllNotificationsRequestObject) (api.ReadAllNotificationsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.notifications.ReadAll(ctx, actor.ID, workspace.ID(req.WorkspaceId)); err != nil {
		return nil, err
	}
	return api.ReadAllNotifications204Response{}, nil
}

func toAPINotification(it appnotification.InboxItem) api.Notification {
	n := it.Notification
	out := api.Notification{
		Id:        uuid.UUID(n.ID),
		Kind:      api.NotificationKind(n.Kind),
		TaskId:    uuid.UUID(n.TaskID),
		TaskKey:   it.TaskKey.String(),
		TaskTitle: it.TaskTitle.String(),
		Actor:     toAPIActor(n.Actor),
		Read:      !n.IsUnread(),
		CreatedAt: n.At,
	}
	if n.HasComment {
		id := uuid.UUID(n.CommentID)
		out.CommentId = &id
	}
	if !n.SnoozedUntil.IsZero() {
		until := n.SnoozedUntil
		out.SnoozedUntil = &until
	}
	return out
}
