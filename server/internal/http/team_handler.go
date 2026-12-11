package httpapi

import (
	"context"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// TeamManager はチームのユースケース。メンバーでない人の操作と、別のワークスペースのチームの操作は実装側が ErrNotFound にする。
type TeamManager interface {
	Create(ctx context.Context, actor user.ID, ws workspace.ID, name team.Name) (team.Team, error)
	List(ctx context.Context, actor user.ID, ws workspace.ID) ([]team.Team, error)
	Get(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID) (team.Team, error)
	Rename(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID, name team.Name) (team.Team, error)
	PutMember(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID, uid user.ID, role access.TeamRole) (team.Team, error)
	RemoveMember(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID, uid user.ID) error
	Delete(ctx context.Context, actor user.ID, ws workspace.ID, id team.ID) error
}

func (h *Handler) ListTeams(ctx context.Context, req api.ListTeamsRequestObject) (api.ListTeamsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.teams.List(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListTeams200JSONResponse, 0, len(list))
	for _, t := range list {
		out = append(out, toAPITeam(t))
	}
	return out, nil
}

func (h *Handler) CreateTeam(ctx context.Context, req api.CreateTeamRequestObject) (api.CreateTeamResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, err := team.NewName(req.Body.Name)
	if err != nil {
		return nil, err
	}
	t, err := h.teams.Create(ctx, actor.ID, workspace.ID(req.WorkspaceId), name)
	if err != nil {
		return nil, err
	}
	return api.CreateTeam201JSONResponse(toAPITeam(t)), nil
}

func (h *Handler) GetTeam(ctx context.Context, req api.GetTeamRequestObject) (api.GetTeamResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	t, err := h.teams.Get(ctx, actor.ID, workspace.ID(req.WorkspaceId), team.ID(req.TeamId))
	if err != nil {
		return nil, err
	}
	return api.GetTeam200JSONResponse(toAPITeam(t)), nil
}

func (h *Handler) UpdateTeam(ctx context.Context, req api.UpdateTeamRequestObject) (api.UpdateTeamResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, err := team.NewName(req.Body.Name)
	if err != nil {
		return nil, err
	}
	t, err := h.teams.Rename(ctx, actor.ID, workspace.ID(req.WorkspaceId), team.ID(req.TeamId), name)
	if err != nil {
		return nil, err
	}
	return api.UpdateTeam200JSONResponse(toAPITeam(t)), nil
}

func (h *Handler) DeleteTeam(ctx context.Context, req api.DeleteTeamRequestObject) (api.DeleteTeamResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.teams.Delete(ctx, actor.ID, workspace.ID(req.WorkspaceId), team.ID(req.TeamId)); err != nil {
		return nil, err
	}
	return api.DeleteTeam204Response{}, nil
}

func (h *Handler) PutTeamMember(ctx context.Context, req api.PutTeamMemberRequestObject) (api.PutTeamMemberResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	role, err := access.ParseTeamRole(string(req.Body.Role))
	if err != nil {
		return nil, err
	}
	t, err := h.teams.PutMember(ctx, actor.ID, workspace.ID(req.WorkspaceId), team.ID(req.TeamId), user.ID(req.UserId), role)
	if err != nil {
		return nil, err
	}
	return api.PutTeamMember200JSONResponse(toAPITeam(t)), nil
}

func (h *Handler) RemoveTeamMember(ctx context.Context, req api.RemoveTeamMemberRequestObject) (api.RemoveTeamMemberResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.teams.RemoveMember(ctx, actor.ID, workspace.ID(req.WorkspaceId), team.ID(req.TeamId), user.ID(req.UserId)); err != nil {
		return nil, err
	}
	return api.RemoveTeamMember204Response{}, nil
}

func toAPITeam(t team.Team) api.Team {
	members := make([]api.TeamMember, 0, len(t.Members))
	for _, m := range t.Members {
		members = append(members, api.TeamMember{UserId: uuid.UUID(m.UserID), DisplayName: m.DisplayName.String(), Role: api.TeamRole(m.Role)})
	}
	return api.Team{Id: uuid.UUID(t.ID), Name: t.Name.String(), Members: members}
}
