package httpapi

import (
	"context"

	"github.com/google/uuid"

	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// InvitationManager は招待のユースケース。管理者向けの操作は、パスのワークスペースのメンバーでなければ、
// またはそのワークスペースの招待でなければ、実装側が ErrNotFound にする。
type InvitationManager interface {
	Invite(ctx context.Context, actor user.ID, ws workspace.ID, email user.Email) (workspace.Invitation, error)
	ListInvitations(ctx context.Context, actor user.ID, ws workspace.ID) ([]appworkspace.InvitationEntry, error)
	ResendInvitation(ctx context.Context, actor user.ID, ws workspace.ID, id workspace.InvitationID) (workspace.Invitation, error)
	RevokeInvitation(ctx context.Context, actor user.ID, ws workspace.ID, id workspace.InvitationID) error
	MyInvitations(ctx context.Context, actor user.ID) ([]appworkspace.InvitationWithWorkspace, error)
	AcceptInvitation(ctx context.Context, actor user.ID, id workspace.InvitationID) (workspace.Workspace, error)
	DeclineInvitation(ctx context.Context, actor user.ID, id workspace.InvitationID) error
}

func (h *Handler) ListInvitations(ctx context.Context, req api.ListInvitationsRequestObject) (api.ListInvitationsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.workspaces.ListInvitations(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListInvitations200JSONResponse, 0, len(list))
	for _, e := range list {
		inv := toAPIInvitation(e.Invitation)
		if e.Expired {
			inv.Status = api.InvitationStatusExpired
		}
		out = append(out, inv)
	}
	return out, nil
}

func (h *Handler) CreateInvitation(ctx context.Context, req api.CreateInvitationRequestObject) (api.CreateInvitationResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	email, err := user.NewEmail(req.Body.Email)
	if err != nil {
		return nil, err
	}
	inv, err := h.workspaces.Invite(ctx, actor.ID, workspace.ID(req.WorkspaceId), email)
	if err != nil {
		return nil, err
	}
	return api.CreateInvitation201JSONResponse(toAPIInvitation(inv)), nil
}

func (h *Handler) ResendInvitation(ctx context.Context, req api.ResendInvitationRequestObject) (api.ResendInvitationResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	inv, err := h.workspaces.ResendInvitation(ctx, actor.ID, workspace.ID(req.WorkspaceId), workspace.InvitationID(req.InvitationId))
	if err != nil {
		return nil, err
	}
	return api.ResendInvitation200JSONResponse(toAPIInvitation(inv)), nil
}

func (h *Handler) RevokeInvitation(ctx context.Context, req api.RevokeInvitationRequestObject) (api.RevokeInvitationResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.workspaces.RevokeInvitation(ctx, actor.ID, workspace.ID(req.WorkspaceId), workspace.InvitationID(req.InvitationId)); err != nil {
		return nil, err
	}
	return api.RevokeInvitation204Response{}, nil
}

func (h *Handler) ListMyInvitations(ctx context.Context, _ api.ListMyInvitationsRequestObject) (api.ListMyInvitationsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.workspaces.MyInvitations(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	out := make(api.ListMyInvitations200JSONResponse, 0, len(list))
	for _, x := range list {
		out = append(out, api.MyInvitation{
			Id:            uuid.UUID(x.Invitation.ID),
			WorkspaceId:   uuid.UUID(x.Invitation.WorkspaceID),
			WorkspaceName: x.WorkspaceName.String(),
			ExpiresAt:     x.Invitation.ExpiresAt,
		})
	}
	return out, nil
}

func (h *Handler) AcceptInvitation(ctx context.Context, req api.AcceptInvitationRequestObject) (api.AcceptInvitationResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	ws, err := h.workspaces.AcceptInvitation(ctx, actor.ID, workspace.InvitationID(req.InvitationId))
	if err != nil {
		return nil, err
	}
	return api.AcceptInvitation200JSONResponse(toAPIWorkspace(ws)), nil
}

func (h *Handler) DeclineInvitation(ctx context.Context, req api.DeclineInvitationRequestObject) (api.DeclineInvitationResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.workspaces.DeclineInvitation(ctx, actor.ID, workspace.InvitationID(req.InvitationId)); err != nil {
		return nil, err
	}
	return api.DeclineInvitation204Response{}, nil
}

func toAPIInvitation(inv workspace.Invitation) api.Invitation {
	return api.Invitation{
		Id:        uuid.UUID(inv.ID),
		Email:     inv.Email.String(),
		InvitedBy: uuid.UUID(inv.InvitedBy),
		ExpiresAt: inv.ExpiresAt,
		Status:    api.InvitationStatus(inv.Status),
	}
}
