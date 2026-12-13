package httpapi

import (
	"context"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// AgentRunManager はタスクのエージェントの run の一覧・中止と、トークンの上限の設定。権限の確認は実装側が行う。
type AgentRunManager interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID) ([]appagentrun.RunRecord, error)
	Cancel(ctx context.Context, actor user.ID, ws workspace.ID, id agentrun.ID) error
	Settings(ctx context.Context, actor user.ID, ws workspace.ID) (agentrun.TokenLimit, bool, error)
	UpdateSettings(ctx context.Context, actor user.ID, ws workspace.ID, l agentrun.TokenLimit) (agentrun.TokenLimit, error)
}

// ListAgentRuns はタスクの run を返す。エージェントの名前はワークスペースのエージェントの一覧から引き、消えた
// エージェントの run は agent を省く。手はツールの結果の要約だけで、中身・モデルとのやり取り・キーは返さない。
func (h *Handler) ListAgentRuns(ctx context.Context, req api.ListAgentRunsRequestObject) (api.ListAgentRunsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	ws := workspace.ID(req.WorkspaceId)
	recs, err := h.agentRuns.List(ctx, actor.ID, ws, task.ID(req.TaskId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListAgentRuns200JSONResponse, 0, len(recs))
	if len(recs) == 0 {
		return out, nil
	}
	v, err := h.agents.List(ctx, actor.ID, ws)
	if err != nil {
		return nil, err
	}
	names := make(map[agent.ID]api.AgentRunAgent, len(v.Agents))
	for _, a := range v.Agents {
		names[a.ID] = api.AgentRunAgent{Name: string(a.Name), DisplayName: a.DisplayName.String()}
	}
	for _, rec := range recs {
		out = append(out, toAPIAgentRun(rec, names))
	}
	return out, nil
}

func (h *Handler) CancelAgentRun(ctx context.Context, req api.CancelAgentRunRequestObject) (api.CancelAgentRunResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.agentRuns.Cancel(ctx, actor.ID, workspace.ID(req.WorkspaceId), agentrun.ID(req.RunId)); err != nil {
		return nil, err
	}
	return api.CancelAgentRun204Response{}, nil
}

func (h *Handler) GetAgentSettings(ctx context.Context, req api.GetAgentSettingsRequestObject) (api.GetAgentSettingsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	l, canManage, err := h.agentRuns.Settings(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.GetAgentSettings200JSONResponse{RunTokenLimit: l.Int64(), CanManage: canManage}, nil
}

func (h *Handler) UpdateAgentSettings(ctx context.Context, req api.UpdateAgentSettingsRequestObject) (api.UpdateAgentSettingsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	l, err := agentrun.NewTokenLimit(req.Body.RunTokenLimit)
	if err != nil {
		return nil, err
	}
	l, err = h.agentRuns.UpdateSettings(ctx, actor.ID, workspace.ID(req.WorkspaceId), l)
	if err != nil {
		return nil, err
	}
	return api.UpdateAgentSettings200JSONResponse{RunTokenLimit: l.Int64(), CanManage: true}, nil
}

func toAPIAgentRun(rec appagentrun.RunRecord, names map[agent.ID]api.AgentRunAgent) api.AgentRun {
	r := rec.Run
	out := api.AgentRun{
		Id: uuid.UUID(r.ID), AgentId: uuid.UUID(r.AgentID), RequesterId: uuid.UUID(r.Requester), State: api.AgentRunState(r.State),
		CreatedAt: rec.CreatedAt, TokenLimit: r.TokenLimit.Int64(), Steps: make([]api.AgentRunStep, 0, len(rec.Steps)),
		Usage: api.AgentRunUsage{
			Input: r.Usage.Input, CacheWrite: r.Usage.CacheWrite, CacheRead: r.Usage.CacheRead, Output: r.Usage.Output, Weighted: r.Usage.Weighted(),
		},
	}
	if a, ok := names[r.AgentID]; ok {
		out.Agent = &a
	}
	if r.EndReason != "" {
		reason := api.AgentRunEndReason(r.EndReason)
		out.EndReason = &reason
	}
	if !r.StartedAt.IsZero() {
		t := r.StartedAt
		out.StartedAt = &t
	}
	if !r.EndedAt.IsZero() {
		t := r.EndedAt
		out.EndedAt = &t
	}
	for _, s := range rec.Steps {
		out.Steps = append(out.Steps, api.AgentRunStep{At: s.At, Tool: s.Tool, Summary: s.Summary, IsError: s.IsError})
	}
	return out
}
