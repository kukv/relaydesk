package httpapi

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// WorkspaceManager はワークスペースとメンバー・招待のユースケース。メンバーでない人の操作は実装側が ErrNotFound にする。
type WorkspaceManager interface {
	InvitationManager
	ServiceAccountManager

	Create(ctx context.Context, actor user.ID, name workspace.Name, desc workspace.Description) (workspace.Workspace, error)
	ListMine(ctx context.Context, actor user.ID) ([]workspace.Workspace, error)
	Get(ctx context.Context, actor user.ID, ws workspace.ID) (workspace.Workspace, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, name workspace.Name, desc workspace.Description) (workspace.Workspace, error)
	ChangeRole(ctx context.Context, actor user.ID, ws workspace.ID, target principal.Principal, role access.WorkspaceRole) (workspace.Workspace, error)
	RemoveMember(ctx context.Context, actor user.ID, ws workspace.ID, target principal.Principal) error
}

func (h *Handler) ListWorkspaces(ctx context.Context, _ api.ListWorkspacesRequestObject) (api.ListWorkspacesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.workspaces.ListMine(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	out := make(api.ListWorkspaces200JSONResponse, 0, len(list))
	for _, ws := range list {
		out = append(out, toAPIWorkspace(ws))
	}
	return out, nil
}

func (h *Handler) CreateWorkspace(ctx context.Context, req api.CreateWorkspaceRequestObject) (api.CreateWorkspaceResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	var rawDesc string
	if req.Body.Description != nil {
		rawDesc = *req.Body.Description
	}
	name, desc, err := parseWorkspaceFields(req.Body.Name, rawDesc)
	if err != nil {
		return nil, err
	}
	ws, err := h.workspaces.Create(ctx, actor.ID, name, desc)
	if err != nil {
		return nil, err
	}
	return api.CreateWorkspace201JSONResponse(toAPIWorkspace(ws)), nil
}

func (h *Handler) GetWorkspace(ctx context.Context, req api.GetWorkspaceRequestObject) (api.GetWorkspaceResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	ws, err := h.workspaces.Get(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.GetWorkspace200JSONResponse(toAPIWorkspace(ws)), nil
}

func (h *Handler) UpdateWorkspace(ctx context.Context, req api.UpdateWorkspaceRequestObject) (api.UpdateWorkspaceResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, desc, err := parseWorkspaceFields(req.Body.Name, req.Body.Description)
	if err != nil {
		return nil, err
	}
	ws, err := h.workspaces.Update(ctx, actor.ID, workspace.ID(req.WorkspaceId), name, desc)
	if err != nil {
		return nil, err
	}
	return api.UpdateWorkspace200JSONResponse(toAPIWorkspace(ws)), nil
}

func (h *Handler) ListWorkspaceMembers(ctx context.Context, req api.ListWorkspaceMembersRequestObject) (api.ListWorkspaceMembersResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	ws, err := h.workspaces.Get(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListWorkspaceMembers200JSONResponse, 0, len(ws.Members))
	for _, m := range ws.Members {
		out = append(out, toAPIMember(m))
	}
	return out, nil
}

func (h *Handler) UpdateWorkspaceMember(ctx context.Context, req api.UpdateWorkspaceMemberRequestObject) (api.UpdateWorkspaceMemberResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	role, err := access.ParseWorkspaceRole(string(req.Body.Role))
	if err != nil {
		return nil, err
	}
	target := memberPrincipal(req.PrincipalId)
	ws, err := h.workspaces.ChangeRole(ctx, actor.ID, workspace.ID(req.WorkspaceId), target, role)
	if err != nil {
		return nil, err
	}
	m, ok := ws.MemberOf(target)
	if !ok {
		// ChangeRole が成功したなら target はメンバーのはず。404 にしないよう %v で包む。
		return nil, fmt.Errorf("changed member missing from workspace: %v", domain.ErrNotFound)
	}
	return api.UpdateWorkspaceMember200JSONResponse(toAPIMember(m)), nil
}

func (h *Handler) RemoveWorkspaceMember(ctx context.Context, req api.RemoveWorkspaceMemberRequestObject) (api.RemoveWorkspaceMemberResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.workspaces.RemoveMember(ctx, actor.ID, workspace.ID(req.WorkspaceId), memberPrincipal(req.PrincipalId)); err != nil {
		return nil, err
	}
	return api.RemoveWorkspaceMember204Response{}, nil
}

// memberPrincipal はパスの principalId を行為者にする。いまメンバーになれるのは人だけなので、利用者の ID として扱う。
func memberPrincipal(id uuid.UUID) principal.Principal {
	return user.ID(id).Principal()
}

func parseWorkspaceFields(rawName, rawDesc string) (workspace.Name, workspace.Description, error) {
	name, err := workspace.NewName(rawName)
	if err != nil {
		return workspace.Name{}, workspace.Description{}, err
	}
	desc, err := workspace.NewDescription(rawDesc)
	if err != nil {
		return workspace.Name{}, workspace.Description{}, err
	}
	return name, desc, nil
}

func toAPIWorkspace(ws workspace.Workspace) api.Workspace {
	return api.Workspace{Id: uuid.UUID(ws.ID), Name: ws.Name.String(), Description: ws.Description.String()}
}

func toAPIMember(m workspace.Member) api.Member {
	return api.Member{
		Principal:      api.Principal{Kind: api.PrincipalKind(m.Principal.Kind), Id: m.Principal.ID},
		DisplayName:    m.DisplayName.String(),
		Role:           api.WorkspaceRole(m.Role),
		ServiceAccount: m.IsServiceAccount(),
		Automation:     m.IsAutomation(),
	}
}
