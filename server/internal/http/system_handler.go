package httpapi

import (
	"context"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

func (h *Handler) ListSystemAdmins(ctx context.Context, _ api.ListSystemAdminsRequestObject) (api.ListSystemAdminsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	admins, err := h.admins.ListSystemAdmins(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	out := make(api.ListSystemAdmins200JSONResponse, 0, len(admins))
	for _, u := range admins {
		out = append(out, toAPISystemAdmin(u))
	}
	return out, nil
}

func (h *Handler) AddSystemAdmin(ctx context.Context, req api.AddSystemAdminRequestObject) (api.AddSystemAdminResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	email, err := user.NewEmail(req.Body.Email)
	if err != nil {
		return nil, err
	}
	added, err := h.admins.AddSystemAdmin(ctx, actor.ID, email)
	if err != nil {
		return nil, err
	}
	return api.AddSystemAdmin201JSONResponse(toAPISystemAdmin(added)), nil
}

func (h *Handler) RemoveSystemAdmin(ctx context.Context, req api.RemoveSystemAdminRequestObject) (api.RemoveSystemAdminResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.admins.RemoveSystemAdmin(ctx, actor.ID, user.ID(req.UserId)); err != nil {
		return nil, err
	}
	return api.RemoveSystemAdmin204Response{}, nil
}

func toAPISystemAdmin(u user.User) api.SystemAdmin {
	a := api.SystemAdmin{Id: uuid.UUID(u.ID), DisplayName: u.Profile.DisplayName.String()}
	if u.Profile.HasEmail {
		e := u.Profile.Email.String()
		a.Email = &e
	}
	return a
}
