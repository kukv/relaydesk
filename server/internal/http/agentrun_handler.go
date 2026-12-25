package httpapi

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// AgentRunManager はタスクのエージェントの run の一覧・中止・子タスクの提案の承認と、エージェントの設定(トークンの上限・同時実行数・月の予算)、トークンの使用量、
// 自動レビューの設定と流れ。権限の確認は実装側が行う。
type AgentRunManager interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID) ([]appagentrun.RunRecord, error)
	Cancel(ctx context.Context, actor user.ID, ws workspace.ID, id agentrun.ID) error
	ApproveProposal(ctx context.Context, actor user.ID, ws workspace.ID, id agentrun.ID, proposal comment.ID) error
	Settings(ctx context.Context, actor user.ID, ws workspace.ID) (appagentrun.SettingsView, error)
	UpdateSettings(ctx context.Context, actor user.ID, ws workspace.ID, s agentrun.Settings) (appagentrun.SettingsView, error)
	Usage(ctx context.Context, actor user.ID, ws workspace.ID, month time.Time) (appagentrun.UsageView, error)
	ReviewSettings(ctx context.Context, actor user.ID, ws workspace.ID) (appagentrun.ReviewSettingsView, error)
	UpdateReviewSettings(ctx context.Context, actor user.ID, ws workspace.ID, reviewer agent.ID, lines agentrun.MaxReviewLines) (appagentrun.ReviewSettingsView, error)
	ReviewFlows(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID) ([]agentrun.ReviewFlow, error)
	CancelReviewFlow(ctx context.Context, actor user.ID, ws workspace.ID, id agentrun.ReviewFlowID) error
}

// ListAgentRuns はタスクの run を返す。エージェントの名前はワークスペースのエージェントの一覧から引き、消えた
// エージェントの run は agent を省く。手はツールの結果の要約だけで、中身・モデルとのやり取り・キーは返さない。
// 質問は書いた順に、選択肢と、run が今その返事を待っているかと、子タスクの提案ならその中身と承認の様子を返す。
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

// ApproveAgentRunProposal は提案を承認する。commentId の無い本文は、生成コードがゼロ値の ID にするので、ここで断る。
func (h *Handler) ApproveAgentRunProposal(ctx context.Context, req api.ApproveAgentRunProposalRequestObject) (api.ApproveAgentRunProposalResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body.CommentId == uuid.Nil {
		return nil, fmt.Errorf("%w: commentId is required", domain.ErrValidation)
	}
	err = h.agentRuns.ApproveProposal(ctx, actor.ID, workspace.ID(req.WorkspaceId), agentrun.ID(req.RunId), comment.ID(req.Body.CommentId))
	if err != nil {
		return nil, err
	}
	return api.ApproveAgentRunProposal204Response{}, nil
}

func (h *Handler) GetAgentSettings(ctx context.Context, req api.GetAgentSettingsRequestObject) (api.GetAgentSettingsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.agentRuns.Settings(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.GetAgentSettings200JSONResponse(toAPIAgentSettings(v)), nil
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
	c, err := agentrun.NewMaxConcurrentRuns(req.Body.MaxConcurrentRuns)
	if err != nil {
		return nil, err
	}
	b, err := agentrun.NewMonthlyTokenBudget(req.Body.MonthlyTokenBudget)
	if err != nil {
		return nil, err
	}
	v, err := h.agentRuns.UpdateSettings(ctx, actor.ID, workspace.ID(req.WorkspaceId),
		agentrun.Settings{RunTokenLimit: l, MaxConcurrentRuns: c, MonthlyTokenBudget: b})
	if err != nil {
		return nil, err
	}
	return api.UpdateAgentSettings200JSONResponse(toAPIAgentSettings(v)), nil
}

func toAPIAgentSettings(v appagentrun.SettingsView) api.AgentSettings {
	return api.AgentSettings{
		RunTokenLimit: v.Settings.RunTokenLimit.Int64(), MaxConcurrentRuns: v.Settings.MaxConcurrentRuns.Int(),
		MonthlyTokenBudget: v.Settings.MonthlyTokenBudget.Int64(), MonthlyTokenUsage: v.MonthlyUsage, CanManage: v.CanManage,
	}
}

// GetAgentUsage は 1 か月のトークンの使用量の集計を返す。month を省くと今月。予算は今月のときだけ返す。
func (h *Handler) GetAgentUsage(ctx context.Context, req api.GetAgentUsageRequestObject) (api.GetAgentUsageResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	var month time.Time
	if req.Params.Month != nil {
		if month, err = agentrun.ParseUsageMonth(*req.Params.Month); err != nil {
			return nil, err
		}
	}
	v, err := h.agentRuns.Usage(ctx, actor.ID, workspace.ID(req.WorkspaceId), month)
	if err != nil {
		return nil, err
	}
	return api.GetAgentUsage200JSONResponse(toAPIAgentUsage(v)), nil
}

func toAPIAgentUsage(v appagentrun.UsageView) api.AgentUsageReport {
	out := api.AgentUsageReport{
		Month: v.Month.Format("2006-01"), Total: toAPIUsageSpend(v.Report.Total), OtherTasks: toAPIUsageSpend(v.Report.OtherTasks),
		Agents: make([]api.AgentUsageByAgent, 0, len(v.Report.Agents)), Tasks: make([]api.AgentUsageByTask, 0, len(v.Report.Tasks)),
	}
	if v.Current {
		b := v.Budget.Int64()
		out.MonthlyTokenBudget = &b
	}
	for _, a := range v.Report.Agents {
		row := api.AgentUsageByAgent{Spend: toAPIUsageSpend(a.Spend)}
		if a.Agent.ID != (agent.ID{}) {
			row.Agent = &api.AgentRunAgent{Name: string(a.Agent.Name), DisplayName: a.Agent.DisplayName.String()}
		}
		out.Agents = append(out.Agents, row)
	}
	for _, t := range v.Report.Tasks {
		out.Tasks = append(out.Tasks, api.AgentUsageByTask{
			TaskId: uuid.UUID(t.Task.ID), Key: t.Task.Key.String(), Title: t.Task.Title.String(), Spend: toAPIUsageSpend(t.Spend),
		})
	}
	return out
}

func toAPIUsageSpend(s agentrun.Spend) api.AgentUsageSpend {
	return api.AgentUsageSpend{Tokens: s.Tokens, Runs: s.Runs}
}

func toAPIAgentRun(rec appagentrun.RunRecord, names map[agent.ID]api.AgentRunAgent) api.AgentRun {
	r := rec.Run
	out := api.AgentRun{
		Id: uuid.UUID(r.ID), AgentId: uuid.UUID(r.AgentID), RequesterId: uuid.UUID(r.Requester), State: api.AgentRunState(r.State),
		Model: api.AgentModel(r.Model), Effort: api.AgentEffort(r.Effort), Mode: api.AgentRunMode(r.Mode),
		Origin: api.AgentRunOrigin(rec.Origin), CreatedAt: rec.CreatedAt, TokenLimit: r.TokenLimit.Int64(), Steps: make([]api.AgentRunStep, 0, len(rec.Steps)),
		Questions: make([]api.AgentRunQuestion, 0, len(rec.Questions)),
		Usage: api.AgentRunUsage{
			Input: r.Usage.Input, CacheWrite: r.Usage.CacheWrite, CacheRead: r.Usage.CacheRead, Output: r.Usage.Output, Weighted: r.Usage.Weighted(),
		},
	}
	if a, ok := names[r.AgentID]; ok {
		out.Agent = &a
	}
	if rec.Reviewed {
		out.Review = &api.AgentRunReview{MustFix: rec.MustFix, Optional: rec.Optional}
	}
	if r.EndReason != "" {
		reason := api.AgentRunEndReason(r.EndReason)
		if r.EndReason.IsTaskMoved() {
			// 応答の enum に値を足すと契約の破壊的変更になるので、同じ中止の task_unavailable で返す(わけは終わりのコメントにある)。
			reason = api.AgentRunEndReasonTaskUnavailable
		}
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
	for _, q := range rec.Questions {
		// 選択肢が無い質問も options は null でなく空の配列で返す
		options := append(make([]string, 0, len(q.Options)), q.Options...)
		out.Questions = append(out.Questions, api.AgentRunQuestion{
			CommentId: uuid.UUID(q.CommentID), Options: options, Waiting: r.AwaitsReplyTo(q.CommentID), Proposal: toAPIProposal(q),
		})
	}
	return out
}

// toAPIProposal は質問 q の提案を返す。提案でなければ nil(応答では省く)。
func toAPIProposal(q agentrun.Question) *api.AgentRunProposal {
	if !q.IsProposal() {
		return nil
	}
	out := api.AgentRunProposal{
		Subtasks:       make([]api.AgentRunProposedSubtask, 0, len(q.Subtasks)),
		ApprovedBy:     optionalID(uuid.UUID(q.ApprovedBy)),
		CreatedTaskIds: make([]uuid.UUID, 0, len(q.ApprovedTasks)),
	}
	for _, s := range q.Subtasks {
		after := append(make([]int, 0, len(s.After)), s.After...)
		out.Subtasks = append(out.Subtasks, api.AgentRunProposedSubtask{Title: s.Title.String(), Body: s.Body.String(), After: after})
	}
	for _, id := range q.ApprovedTasks {
		out.CreatedTaskIds = append(out.CreatedTaskIds, uuid.UUID(id))
	}
	return &out
}
