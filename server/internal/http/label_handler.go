package httpapi

import (
	"context"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// LabelManager はラベルのユースケース。メンバーでない人の操作と、別のワークスペースのラベルの操作は実装側が ErrNotFound にする。
type LabelManager interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID) ([]label.Label, error)
	Create(ctx context.Context, actor user.ID, ws workspace.ID, name label.Name, c color.Color) (label.Label, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, id label.ID, name label.Name, c color.Color) (label.Label, error)
	Delete(ctx context.Context, actor user.ID, ws workspace.ID, id label.ID) error
}

func (h *Handler) ListLabels(ctx context.Context, req api.ListLabelsRequestObject) (api.ListLabelsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.labels.List(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := make([]api.Label, 0, len(list))
	for _, l := range list {
		out = append(out, toAPILabel(l))
	}
	return api.ListLabels200JSONResponse(out), nil
}

func (h *Handler) CreateLabel(ctx context.Context, req api.CreateLabelRequestObject) (api.CreateLabelResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, c, err := parseLabelInput(req.Body.Name, req.Body.Color)
	if err != nil {
		return nil, err
	}
	l, err := h.labels.Create(ctx, actor.ID, workspace.ID(req.WorkspaceId), name, c)
	if err != nil {
		return nil, err
	}
	return api.CreateLabel201JSONResponse(toAPILabel(l)), nil
}

func (h *Handler) UpdateLabel(ctx context.Context, req api.UpdateLabelRequestObject) (api.UpdateLabelResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, c, err := parseLabelInput(req.Body.Name, req.Body.Color)
	if err != nil {
		return nil, err
	}
	l, err := h.labels.Update(ctx, actor.ID, workspace.ID(req.WorkspaceId), label.ID(req.LabelId), name, c)
	if err != nil {
		return nil, err
	}
	return api.UpdateLabel200JSONResponse(toAPILabel(l)), nil
}

func (h *Handler) DeleteLabel(ctx context.Context, req api.DeleteLabelRequestObject) (api.DeleteLabelResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.labels.Delete(ctx, actor.ID, workspace.ID(req.WorkspaceId), label.ID(req.LabelId)); err != nil {
		return nil, err
	}
	return api.DeleteLabel204Response{}, nil
}

func parseLabelInput(rawName, rawColor string) (label.Name, color.Color, error) {
	name, err := label.NewName(rawName)
	if err != nil {
		return label.Name{}, color.Color{}, err
	}
	c, err := color.New(rawColor)
	if err != nil {
		return label.Name{}, color.Color{}, err
	}
	return name, c, nil
}

func toAPILabel(l label.Label) api.Label {
	return api.Label{Id: uuid.UUID(l.ID), Name: l.Name.String(), Color: l.Color.String()}
}
