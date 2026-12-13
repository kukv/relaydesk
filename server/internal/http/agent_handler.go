package httpapi

import (
	"context"

	"github.com/google/uuid"

	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// AgentManager はワークスペースのエージェントの一覧・作成・変更・削除。権限の確認は実装側が行う。
type AgentManager interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID) (appagent.ListView, error)
	Create(ctx context.Context, actor user.ID, ws workspace.ID, in appagent.CreateInput) (agent.Agent, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, id agent.ID, in appagent.UpdateInput) (agent.Agent, error)
	Delete(ctx context.Context, actor user.ID, ws workspace.ID, id agent.ID) error
}

func (h *Handler) ListAgents(ctx context.Context, req api.ListAgentsRequestObject) (api.ListAgentsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.agents.List(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := api.AgentList{Enabled: v.Enabled, CanManage: v.CanManage, Agents: make([]api.Agent, 0, len(v.Agents))}
	for _, a := range v.Agents {
		out.Agents = append(out.Agents, toAPIAgent(a))
	}
	return api.ListAgents200JSONResponse(out), nil
}

func (h *Handler) CreateAgent(ctx context.Context, req api.CreateAgentRequestObject) (api.CreateAgentResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in := appagent.CreateInput{Name: req.Body.Name, DisplayName: req.Body.DisplayName}
	if req.Body.Model != nil {
		in.Model = string(*req.Body.Model)
	}
	if req.Body.Effort != nil {
		in.Effort = string(*req.Body.Effort)
	}
	if req.Body.Instructions != nil {
		in.Instructions = *req.Body.Instructions
	}
	a, err := h.agents.Create(ctx, actor.ID, workspace.ID(req.WorkspaceId), in)
	if err != nil {
		return nil, err
	}
	return api.CreateAgent201JSONResponse(toAPIAgent(a)), nil
}

func (h *Handler) UpdateAgent(ctx context.Context, req api.UpdateAgentRequestObject) (api.UpdateAgentResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in := appagent.UpdateInput{DisplayName: req.Body.DisplayName, Instructions: req.Body.Instructions}
	if req.Body.Model != nil {
		m := string(*req.Body.Model)
		in.Model = &m
	}
	if req.Body.Effort != nil {
		e := string(*req.Body.Effort)
		in.Effort = &e
	}
	a, err := h.agents.Update(ctx, actor.ID, workspace.ID(req.WorkspaceId), agent.ID(req.AgentId), in)
	if err != nil {
		return nil, err
	}
	return api.UpdateAgent200JSONResponse(toAPIAgent(a)), nil
}

func (h *Handler) DeleteAgent(ctx context.Context, req api.DeleteAgentRequestObject) (api.DeleteAgentResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.agents.Delete(ctx, actor.ID, workspace.ID(req.WorkspaceId), agent.ID(req.AgentId)); err != nil {
		return nil, err
	}
	return api.DeleteAgent204Response{}, nil
}

func toAPIAgent(a agent.Agent) api.Agent {
	return api.Agent{
		Id: uuid.UUID(a.ID), Name: string(a.Name), DisplayName: a.DisplayName.String(), Model: api.AgentModel(a.Model),
		Effort: api.AgentEffort(a.Effort), Instructions: string(a.Instructions), CreatedAt: a.CreatedAt,
	}
}
