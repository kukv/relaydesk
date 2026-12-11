package httpapi

import (
	"context"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// StatusManager はステータスのユースケース。メンバーでない人の操作と、別のワークスペースのステータスの操作は実装側が ErrNotFound にする。
type StatusManager interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID) ([]status.Status, error)
	Create(ctx context.Context, actor user.ID, ws workspace.ID, name status.Name, c color.Color, cat status.Category, duplicate bool) (status.Status, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, id status.ID, name status.Name, c color.Color, duplicate bool) (status.Status, error)
	Delete(ctx context.Context, actor user.ID, ws workspace.ID, id status.ID) error
	Reorder(ctx context.Context, actor user.ID, ws workspace.ID, ids []status.ID) ([]status.Status, error)
}

func (h *Handler) ListStatuses(ctx context.Context, req api.ListStatusesRequestObject) (api.ListStatusesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.statuses.List(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.ListStatuses200JSONResponse(toAPIStatuses(list)), nil
}

func (h *Handler) CreateStatus(ctx context.Context, req api.CreateStatusRequestObject) (api.CreateStatusResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, err := status.NewName(req.Body.Name)
	if err != nil {
		return nil, err
	}
	c, err := color.New(req.Body.Color)
	if err != nil {
		return nil, err
	}
	cat, err := status.ParseCategory(string(req.Body.Category))
	if err != nil {
		return nil, err
	}
	duplicate := req.Body.Duplicate != nil && *req.Body.Duplicate
	st, err := h.statuses.Create(ctx, actor.ID, workspace.ID(req.WorkspaceId), name, c, cat, duplicate)
	if err != nil {
		return nil, err
	}
	return api.CreateStatus201JSONResponse(toAPIStatus(st)), nil
}

func (h *Handler) UpdateStatus(ctx context.Context, req api.UpdateStatusRequestObject) (api.UpdateStatusResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, err := status.NewName(req.Body.Name)
	if err != nil {
		return nil, err
	}
	c, err := color.New(req.Body.Color)
	if err != nil {
		return nil, err
	}
	st, err := h.statuses.Update(ctx, actor.ID, workspace.ID(req.WorkspaceId), status.ID(req.StatusId), name, c, req.Body.Duplicate)
	if err != nil {
		return nil, err
	}
	return api.UpdateStatus200JSONResponse(toAPIStatus(st)), nil
}

func (h *Handler) DeleteStatus(ctx context.Context, req api.DeleteStatusRequestObject) (api.DeleteStatusResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.statuses.Delete(ctx, actor.ID, workspace.ID(req.WorkspaceId), status.ID(req.StatusId)); err != nil {
		return nil, err
	}
	return api.DeleteStatus204Response{}, nil
}

func (h *Handler) ReorderStatuses(ctx context.Context, req api.ReorderStatusesRequestObject) (api.ReorderStatusesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]status.ID, 0, len(req.Body.Ids))
	for _, id := range req.Body.Ids {
		ids = append(ids, status.ID(id))
	}
	list, err := h.statuses.Reorder(ctx, actor.ID, workspace.ID(req.WorkspaceId), ids)
	if err != nil {
		return nil, err
	}
	return api.ReorderStatuses200JSONResponse(toAPIStatuses(list)), nil
}

func toAPIStatuses(list []status.Status) []api.Status {
	out := make([]api.Status, 0, len(list))
	for _, s := range list {
		out = append(out, toAPIStatus(s))
	}
	return out
}

func toAPIStatus(s status.Status) api.Status {
	return api.Status{
		Id:        uuid.UUID(s.ID),
		Name:      s.Name.String(),
		Color:     s.Color.String(),
		Category:  api.StatusCategory(s.Category),
		Duplicate: s.Duplicate,
		Position:  s.Position,
	}
}
