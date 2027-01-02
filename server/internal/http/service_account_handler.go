package httpapi

import (
	"context"

	"github.com/google/uuid"

	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// ServiceAccountManager は手で作るサービスアカウントの一覧・作成・変更・削除。権限の確認は実装側が行う。
type ServiceAccountManager interface {
	ListServiceAccounts(ctx context.Context, actor user.ID, ws workspace.ID) ([]workspace.ServiceAccount, error)
	CreateServiceAccount(ctx context.Context, actor user.ID, ws workspace.ID, name user.DisplayName, desc workspace.ServiceAccountDescription) (workspace.ServiceAccount, error)
	UpdateServiceAccount(ctx context.Context, actor user.ID, ws workspace.ID, id user.ID, in appworkspace.ServiceAccountUpdate) (workspace.ServiceAccount, error)
	DeleteServiceAccount(ctx context.Context, actor user.ID, ws workspace.ID, id user.ID) error
}

func (h *Handler) ListServiceAccounts(ctx context.Context, req api.ListServiceAccountsRequestObject) (api.ListServiceAccountsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.workspaces.ListServiceAccounts(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListServiceAccounts200JSONResponse, 0, len(list))
	for _, a := range list {
		out = append(out, toAPIServiceAccount(a))
	}
	return out, nil
}

func (h *Handler) CreateServiceAccount(ctx context.Context, req api.CreateServiceAccountRequestObject) (api.CreateServiceAccountResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in, err := parseServiceAccountFields(&req.Body.Name, req.Body.Description)
	if err != nil {
		return nil, err
	}
	var desc workspace.ServiceAccountDescription
	if in.Description != nil {
		desc = *in.Description
	}
	a, err := h.workspaces.CreateServiceAccount(ctx, actor.ID, workspace.ID(req.WorkspaceId), *in.Name, desc)
	if err != nil {
		return nil, err
	}
	return api.CreateServiceAccount201JSONResponse(toAPIServiceAccount(a)), nil
}

func (h *Handler) UpdateServiceAccount(ctx context.Context, req api.UpdateServiceAccountRequestObject) (api.UpdateServiceAccountResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in, err := parseServiceAccountFields(req.Body.Name, req.Body.Description)
	if err != nil {
		return nil, err
	}
	a, err := h.workspaces.UpdateServiceAccount(ctx, actor.ID, workspace.ID(req.WorkspaceId), user.ID(req.ServiceAccountId), in)
	if err != nil {
		return nil, err
	}
	return api.UpdateServiceAccount200JSONResponse(toAPIServiceAccount(a)), nil
}

func (h *Handler) DeleteServiceAccount(ctx context.Context, req api.DeleteServiceAccountRequestObject) (api.DeleteServiceAccountResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.workspaces.DeleteServiceAccount(ctx, actor.ID, workspace.ID(req.WorkspaceId), user.ID(req.ServiceAccountId)); err != nil {
		return nil, err
	}
	return api.DeleteServiceAccount204Response{}, nil
}

// parseServiceAccountFields は渡された項目だけを検証して値オブジェクトにする。
func parseServiceAccountFields(rawName, rawDesc *string) (appworkspace.ServiceAccountUpdate, error) {
	var in appworkspace.ServiceAccountUpdate
	if rawName != nil {
		name, err := user.NewDisplayName(*rawName)
		if err != nil {
			return appworkspace.ServiceAccountUpdate{}, err
		}
		in.Name = &name
	}
	if rawDesc != nil {
		desc, err := workspace.NewServiceAccountDescription(*rawDesc)
		if err != nil {
			return appworkspace.ServiceAccountUpdate{}, err
		}
		in.Description = &desc
	}
	return in, nil
}

func toAPIServiceAccount(a workspace.ServiceAccount) api.ServiceAccount {
	return api.ServiceAccount{Id: uuid.UUID(a.ID), Name: a.Name.String(), Description: a.Description.String(), Deleted: a.IsDeleted()}
}
