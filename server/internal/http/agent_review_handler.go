package httpapi

import (
	"context"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

func (h *Handler) GetAgentReviewSettings(ctx context.Context, req api.GetAgentReviewSettingsRequestObject) (api.GetAgentReviewSettingsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.agentRuns.ReviewSettings(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.GetAgentReviewSettings200JSONResponse(toAPIAgentReviewSettings(v)), nil
}

// UpdateAgentReviewSettings はレビュー役と行数の上限を変える。reviewerAgentId の省略はレビュー役なし。
func (h *Handler) UpdateAgentReviewSettings(ctx context.Context, req api.UpdateAgentReviewSettingsRequestObject) (api.UpdateAgentReviewSettingsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	lines, err := agentrun.NewMaxReviewLines(req.Body.MaxLines)
	if err != nil {
		return nil, err
	}
	var reviewer agent.ID
	if req.Body.ReviewerAgentId != nil {
		reviewer = agent.ID(*req.Body.ReviewerAgentId)
	}
	v, err := h.agentRuns.UpdateReviewSettings(ctx, actor.ID, workspace.ID(req.WorkspaceId), reviewer, lines)
	if err != nil {
		return nil, err
	}
	return api.UpdateAgentReviewSettings200JSONResponse(toAPIAgentReviewSettings(v)), nil
}

func (h *Handler) ListAgentReviewFlows(ctx context.Context, req api.ListAgentReviewFlowsRequestObject) (api.ListAgentReviewFlowsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	flows, err := h.agentRuns.ReviewFlows(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListAgentReviewFlows200JSONResponse, 0, len(flows))
	for _, f := range flows {
		out = append(out, toAPIAgentReviewFlow(f))
	}
	return out, nil
}

func (h *Handler) CancelAgentReviewFlow(ctx context.Context, req api.CancelAgentReviewFlowRequestObject) (api.CancelAgentReviewFlowResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.agentRuns.CancelReviewFlow(ctx, actor.ID, workspace.ID(req.WorkspaceId), agentrun.ReviewFlowID(req.FlowId)); err != nil {
		return nil, err
	}
	return api.CancelAgentReviewFlow204Response{}, nil
}

func toAPIAgentReviewSettings(v appagentrun.ReviewSettingsView) api.AgentReviewSettings {
	return api.AgentReviewSettings{
		ReviewerAgentId: optionalID(uuid.UUID(v.Settings.Reviewer)), MaxLines: v.Settings.MaxReviewLines.Int(),
		ReviewerAppRegistered: v.ReviewerAppRegistered, CanManage: v.CanManage,
	}
}

// toAPIAgentReviewFlow は流れを表す。runId は動いている run で、無ければ直前に終わった run(どちらも無ければ省く)。
// 外れていない PR は dropReason を、まだ読んでいない PR は lines を省く。
func toAPIAgentReviewFlow(f agentrun.ReviewFlow) api.AgentReviewFlow {
	run := f.Run
	if run == (agentrun.ID{}) {
		run = f.LastRun
	}
	out := api.AgentReviewFlow{
		Id: uuid.UUID(f.ID), Phase: api.AgentReviewFlowPhase(f.Phase), Round: f.Round, Manual: f.Manual,
		RunId: optionalID(uuid.UUID(run)), PullRequests: make([]api.AgentReviewFlowPullRequest, 0, len(f.PRs)),
	}
	if f.End != "" {
		end := api.AgentReviewFlowEnd(f.End)
		if f.End.IsRequesterLostAccess() || f.End.IsTaskMoved() {
			// 応答の enum に値を足すと契約の破壊的変更になるので、画面の扱いが同じ run_ended で返す。
			end = api.AgentReviewFlowEndRunEnded
		}
		out.EndReason = &end
	}
	for _, p := range f.PRs {
		pr := api.AgentReviewFlowPullRequest{Repository: p.FullName, Number: p.Number, Url: p.URL(), MustFix: p.Must, Optional: p.Optional}
		if !p.Drop.IsNone() {
			why := api.AgentReviewFlowDrop(p.Drop)
			pr.DropReason = &why
		}
		if p.Lines > 0 {
			lines := p.Lines
			pr.Lines = &lines
		}
		out.PullRequests = append(out.PullRequests, pr)
	}
	return out
}
