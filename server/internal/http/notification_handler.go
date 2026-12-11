package httpapi

import (
	"context"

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
