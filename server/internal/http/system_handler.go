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
	a := api.SystemAdmin{Id: uuid.UUID(u.ID), DisplayName: u.Profile.DisplayName.String(), Disabled: u.Disabled()}
	if u.Profile.HasEmail {
		e := u.Profile.Email.String()
		a.Email = &e
	}
	return a
}

func (h *Handler) ListDisabledUsers(ctx context.Context, _ api.ListDisabledUsersRequestObject) (api.ListDisabledUsersResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	users, err := h.admins.ListDisabledUsers(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	out := make(api.ListDisabledUsers200JSONResponse, 0, len(users))
	for _, u := range users {
		out = append(out, toAPIDisabledUser(u))
	}
	return out, nil
}

func (h *Handler) DisableUser(ctx context.Context, req api.DisableUserRequestObject) (api.DisableUserResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	email, err := user.NewEmail(req.Body.Email)
	if err != nil {
		return nil, err
	}
	disabled, err := h.admins.DisableUser(ctx, actor.ID, email)
	if err != nil {
		return nil, err
	}
	return api.DisableUser201JSONResponse(toAPIDisabledUser(disabled)), nil
}

func (h *Handler) EnableUser(ctx context.Context, req api.EnableUserRequestObject) (api.EnableUserResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := h.admins.EnableUser(ctx, actor.ID, user.ID(req.UserId)); err != nil {
		return nil, err
	}
	return api.EnableUser204Response{}, nil
}

func toAPIDisabledUser(u user.User) api.DisabledUser {
	d := api.DisabledUser{Id: uuid.UUID(u.ID), DisplayName: u.Profile.DisplayName.String(), DisabledAt: u.DisabledAt}
	if u.Profile.HasEmail {
		e := u.Profile.Email.String()
		d.Email = &e
	}
	return d
}
