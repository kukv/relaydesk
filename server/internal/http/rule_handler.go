package httpapi

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// RuleManager は自動化ルールの管理のユースケース。メンバーでない人の操作と、見られないプロジェクトのルールの操作は
// 実装側が ErrNotFound にする。
type RuleManager interface {
	ListWorkspaceRules(ctx context.Context, actor user.ID, ws workspace.ID) ([]apprule.RuleView, error)
	ListProjectRules(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) ([]apprule.RuleView, error)
	Get(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID) (apprule.RuleView, error)
	CreateWorkspaceRule(ctx context.Context, actor user.ID, ws workspace.ID, in rule.Input) (apprule.RuleView, error)
	CreateProjectRule(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, in rule.Input) (apprule.RuleView, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID, in rule.Input) (apprule.RuleView, error)
	SetEnabled(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID, enabled bool) (apprule.RuleView, error)
	Delete(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID) error
	ReorderWorkspaceRules(ctx context.Context, actor user.ID, ws workspace.ID, ids []rule.ID) ([]apprule.RuleView, error)
	ReorderProjectRules(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, ids []rule.ID) ([]apprule.RuleView, error)
	Runs(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID, before rule.RunID, hasBefore bool, limit int) ([]apprule.RunView, error)
}

func (h *Handler) ListWorkspaceRules(ctx context.Context, req api.ListWorkspaceRulesRequestObject) (api.ListWorkspaceRulesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	vs, err := h.rules.ListWorkspaceRules(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.ListWorkspaceRules200JSONResponse(toAPIRules(vs)), nil
}

func (h *Handler) CreateWorkspaceRule(ctx context.Context, req api.CreateWorkspaceRuleRequestObject) (api.CreateWorkspaceRuleResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in, err := parseRuleCreate(*req.Body)
	if err != nil {
		return nil, err
	}
	v, err := h.rules.CreateWorkspaceRule(ctx, actor.ID, workspace.ID(req.WorkspaceId), in)
	if err != nil {
		return nil, err
	}
	return api.CreateWorkspaceRule201JSONResponse(toAPIRule(v)), nil
}

func (h *Handler) ReorderWorkspaceRules(ctx context.Context, req api.ReorderWorkspaceRulesRequestObject) (api.ReorderWorkspaceRulesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	vs, err := h.rules.ReorderWorkspaceRules(ctx, actor.ID, workspace.ID(req.WorkspaceId), toRuleIDs(req.Body.Ids))
	if err != nil {
		return nil, err
	}
	return api.ReorderWorkspaceRules200JSONResponse(toAPIRules(vs)), nil
}

func (h *Handler) ListProjectRules(ctx context.Context, req api.ListProjectRulesRequestObject) (api.ListProjectRulesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	vs, err := h.rules.ListProjectRules(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	return api.ListProjectRules200JSONResponse(toAPIRules(vs)), nil
}

func (h *Handler) CreateProjectRule(ctx context.Context, req api.CreateProjectRuleRequestObject) (api.CreateProjectRuleResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in, err := parseRuleCreate(*req.Body)
	if err != nil {
		return nil, err
	}
	v, err := h.rules.CreateProjectRule(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), in)
	if err != nil {
		return nil, err
	}
	return api.CreateProjectRule201JSONResponse(toAPIRule(v)), nil
}

func (h *Handler) ReorderProjectRules(ctx context.Context, req api.ReorderProjectRulesRequestObject) (api.ReorderProjectRulesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	vs, err := h.rules.ReorderProjectRules(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), toRuleIDs(req.Body.Ids))
	if err != nil {
		return nil, err
	}
	return api.ReorderProjectRules200JSONResponse(toAPIRules(vs)), nil
}

func (h *Handler) GetRule(ctx context.Context, req api.GetRuleRequestObject) (api.GetRuleResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.rules.Get(ctx, actor.ID, workspace.ID(req.WorkspaceId), rule.ID(req.RuleId))
	if err != nil {
		return nil, err
	}
	return api.GetRule200JSONResponse(toAPIRule(v)), nil
}

// UpdateRule は本文が enabled だけなら SetEnabled(壊れたルールでも止められる)、それ以外は 5 項目すべてを受けて
// Update に回す。
func (h *Handler) UpdateRule(ctx context.Context, req api.UpdateRuleRequestObject) (api.UpdateRuleResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	ws, id, b := workspace.ID(req.WorkspaceId), rule.ID(req.RuleId), *req.Body
	if b.Name == nil && b.Trigger == nil && b.Conditions == nil && b.Actions == nil {
		if b.Enabled == nil {
			return nil, fmt.Errorf("%w: enabled or the whole rule is required", domain.ErrValidation)
		}
		v, err := h.rules.SetEnabled(ctx, actor.ID, ws, id, *b.Enabled)
		if err != nil {
			return nil, err
		}
		return api.UpdateRule200JSONResponse(toAPIRule(v)), nil
	}
	if b.Name == nil || b.Enabled == nil || b.Trigger == nil || b.Conditions == nil || b.Actions == nil {
		return nil, fmt.Errorf("%w: name, enabled, trigger, conditions and actions are all required", domain.ErrValidation)
	}
	in, err := parseRuleInput(*b.Name, *b.Enabled, *b.Trigger, *b.Conditions, *b.Actions)
	if err != nil {
		return nil, err
	}
	v, err := h.rules.Update(ctx, actor.ID, ws, id, in)
	if err != nil {
		return nil, err
	}
	return api.UpdateRule200JSONResponse(toAPIRule(v)), nil
}

func (h *Handler) DeleteRule(ctx context.Context, req api.DeleteRuleRequestObject) (api.DeleteRuleResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.rules.Delete(ctx, actor.ID, workspace.ID(req.WorkspaceId), rule.ID(req.RuleId)); err != nil {
		return nil, err
	}
	return api.DeleteRule204Response{}, nil
}

// ListRuleRuns は明示した limit=0(app では既定の 50 を意味する)をここで ErrValidation にする。
func (h *Handler) ListRuleRuns(ctx context.Context, req api.ListRuleRunsRequestObject) (api.ListRuleRunsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	var before rule.RunID
	if req.Params.Before != nil {
		before = rule.RunID(*req.Params.Before)
	}
	limit := 0
	if req.Params.Limit != nil {
		if *req.Params.Limit == 0 {
			return nil, fmt.Errorf("%w: limit must be between 1 and 100", domain.ErrValidation)
		}
		limit = *req.Params.Limit
	}
	runs, err := h.rules.Runs(ctx, actor.ID, workspace.ID(req.WorkspaceId), rule.ID(req.RuleId), before, req.Params.Before != nil, limit)
	if err != nil {
		return nil, err
	}
	out := make(api.ListRuleRuns200JSONResponse, 0, len(runs))
	for _, r := range runs {
		out = append(out, api.RuleRun{
			Id: uuid.UUID(r.Run.ID), RuleId: uuid.UUID(r.Run.RuleID), TaskId: uuid.UUID(r.Run.TaskID), TaskKey: r.TaskKey.String(),
			Outcome: api.RuleRunOutcome(r.Run.Outcome), Detail: r.Run.Detail, At: r.Run.At,
		})
	}
	return out, nil
}

func toRuleIDs(raw []uuid.UUID) []rule.ID {
	out := make([]rule.ID, 0, len(raw))
	for _, id := range raw {
		out = append(out, rule.ID(id))
	}
	return out
}

// parseRuleCreate は作成の本文を読む。enabled を省けば有効、conditions を省けば条件なし。
func parseRuleCreate(b api.RuleInput) (rule.Input, error) {
	enabled := true
	if b.Enabled != nil {
		enabled = *b.Enabled
	}
	var conds []api.RuleCondition
	if b.Conditions != nil {
		conds = *b.Conditions
	}
	return parseRuleInput(b.Name, enabled, b.Trigger, conds, b.Actions)
}

func parseRuleInput(rawName string, enabled bool, t api.RuleTrigger, conds []api.RuleCondition, acts []api.RuleAction) (rule.Input, error) {
	name, err := rule.NewName(rawName)
	if err != nil {
		return rule.Input{}, err
	}
	in := rule.Input{Name: name, Enabled: enabled, Conditions: make([]rule.Condition, 0, len(conds)), Actions: make([]rule.Action, 0, len(acts))}
	if in.Trigger, err = parseRuleTrigger(t); err != nil {
		return rule.Input{}, err
	}
	for _, c := range conds {
		x, err := parseRuleCondition(c)
		if err != nil {
			return rule.Input{}, err
		}
		in.Conditions = append(in.Conditions, x)
	}
	for _, a := range acts {
		x, err := parseRuleAction(a)
		if err != nil {
			return rule.Input{}, err
		}
		in.Actions = append(in.Actions, x)
	}
	return in, nil
}

// parseStatusRef はステータスの指定を読む。分類と個別のステータスのどちらか一方だけでなければ ErrValidation。
func parseStatusRef(r api.StatusRef) (rule.StatusRef, error) {
	switch {
	case r.Category != nil && r.StatusId == nil:
		c, err := status.ParseCategory(string(*r.Category))
		if err != nil {
			return rule.StatusRef{}, err
		}
		return rule.ByCategory(c), nil
	case r.Category == nil && r.StatusId != nil:
		return rule.ByStatus(status.ID(*r.StatusId)), nil
	}
	return rule.StatusRef{}, fmt.Errorf("%w: status must have exactly one of category or statusId", domain.ErrValidation)
}

func parseRuleTrigger(t api.RuleTrigger) (rule.Trigger, error) {
	kind, err := rule.ParseTriggerKind(string(t.Kind))
	if err != nil {
		return rule.Trigger{}, err
	}
	out := rule.Trigger{Kind: kind}
	if t.Fields != nil {
		for _, raw := range *t.Fields {
			f, err := activity.ParseField(raw)
			if err != nil {
				return rule.Trigger{}, err
			}
			out.Fields = append(out.Fields, f)
		}
	}
	if t.From != nil {
		if out.From, err = parseStatusRef(*t.From); err != nil {
			return rule.Trigger{}, err
		}
		out.HasFrom = true
	}
	if t.To != nil {
		if out.To, err = parseStatusRef(*t.To); err != nil {
			return rule.Trigger{}, err
		}
		out.HasTo = true
	}
	if t.Review != nil {
		if out.Review, err = rule.ParseReviewFilter(string(*t.Review)); err != nil {
			return rule.Trigger{}, err
		}
	}
	return out, nil
}

// parseRuleCondition は条件を読む。演算子と値の組み合わせは domain が確かめる。is_subtask・all_pull_requests_merged の
// op は使わないので捨てる。
func parseRuleCondition(c api.RuleCondition) (rule.Condition, error) {
	kind, err := rule.ParseConditionKind(string(c.Kind))
	if err != nil {
		return rule.Condition{}, err
	}
	out := rule.Condition{Kind: kind}
	if c.Op != nil && kind.UsesOperator() {
		if out.Op, err = rule.ParseOperator(string(*c.Op)); err != nil {
			return rule.Condition{}, err
		}
	}
	if c.Status != nil {
		if out.Status, err = parseStatusRef(*c.Status); err != nil {
			return rule.Condition{}, err
		}
	}
	if c.LabelId != nil {
		out.Label = label.ID(*c.LabelId)
	}
	if c.PropertyId != nil {
		out.Property = property.ID(*c.PropertyId)
	}
	if c.Value != nil {
		out.Value = *c.Value
	}
	if c.Subtask != nil {
		out.Subtask = *c.Subtask
	}
	return out, nil
}

func parseRuleAction(a api.RuleAction) (rule.Action, error) {
	kind, err := rule.ParseActionKind(string(a.Kind))
	if err != nil {
		return rule.Action{}, err
	}
	target, err := rule.ParseTarget(string(a.Target))
	if err != nil {
		return rule.Action{}, err
	}
	out := rule.Action{Kind: kind, Target: target}
	if a.Status != nil {
		if out.Status, err = parseStatusRef(*a.Status); err != nil {
			return rule.Action{}, err
		}
	}
	if a.PropertyId != nil {
		out.Property = property.ID(*a.PropertyId)
	}
	if a.Value != nil {
		out.Value = *a.Value
	}
	if a.LabelId != nil {
		out.Label = label.ID(*a.LabelId)
	}
	if a.Assignee != nil {
		k, err := task.ParseAssigneeKind(string(a.Assignee.Kind))
		if err != nil {
			return rule.Action{}, err
		}
		out.Assignee = task.Assignee{Kind: k, ID: a.Assignee.Id}
	}
	if a.Body != nil {
		if out.Body, err = comment.NewBody(*a.Body); err != nil {
			return rule.Action{}, err
		}
	}
	return out, nil
}

func toAPIRules(vs []apprule.RuleView) []api.Rule {
	out := make([]api.Rule, 0, len(vs))
	for _, v := range vs {
		out = append(out, toAPIRule(v))
	}
	return out
}

func toAPIRule(v apprule.RuleView) api.Rule {
	r := v.Rule
	out := api.Rule{
		Id: uuid.UUID(r.ID), Name: r.Name.String(), Enabled: r.Enabled, Position: r.Position, CanEdit: v.CanEdit,
		Trigger:    toAPIRuleTrigger(r.Trigger),
		Conditions: make([]api.RuleCondition, 0, len(r.Conditions)),
		Actions:    make([]api.RuleAction, 0, len(r.Actions)),
		Problems:   make([]api.RuleProblem, 0, len(v.Problems)),
	}
	if pid, ok := r.Scope.Project(); ok {
		u := uuid.UUID(pid)
		out.ProjectId = &u
	}
	for _, c := range r.Conditions {
		out.Conditions = append(out.Conditions, toAPIRuleCondition(c))
	}
	for _, a := range r.Actions {
		out.Actions = append(out.Actions, toAPIRuleAction(a))
	}
	for _, p := range v.Problems {
		out.Problems = append(out.Problems, api.RuleProblem(p))
	}
	return out
}

// toAPIStatusRef は指定をレスポンスの形にする。指定が無ければ nil。
func toAPIStatusRef(r rule.StatusRef) *api.StatusRef {
	if c, ok := r.Category(); ok {
		cat := api.StatusCategory(c)
		return &api.StatusRef{Category: &cat}
	}
	if id, ok := r.Status(); ok {
		u := uuid.UUID(id)
		return &api.StatusRef{StatusId: &u}
	}
	return nil
}

func toAPIRuleTrigger(t rule.Trigger) api.RuleTrigger {
	out := api.RuleTrigger{Kind: api.RuleTriggerKind(t.Kind)}
	if len(t.Fields) > 0 {
		fields := make([]string, 0, len(t.Fields))
		for _, f := range t.Fields {
			fields = append(fields, string(f))
		}
		out.Fields = &fields
	}
	if t.HasFrom {
		out.From = toAPIStatusRef(t.From)
	}
	if t.HasTo {
		out.To = toAPIStatusRef(t.To)
	}
	if !t.Review.IsAny() {
		r := api.RuleTriggerReview(t.Review)
		out.Review = &r
	}
	return out
}

// optionalID はゼロ値でない ID だけをレスポンスに入れる。
func optionalID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

func optionalValue(v json.RawMessage) *json.RawMessage {
	if v == nil {
		return nil
	}
	return &v
}

func toAPIRuleCondition(c rule.Condition) api.RuleCondition {
	out := api.RuleCondition{
		Kind: api.RuleConditionKind(c.Kind), Status: toAPIStatusRef(c.Status), LabelId: optionalID(uuid.UUID(c.Label)),
		PropertyId: optionalID(uuid.UUID(c.Property)), Value: optionalValue(c.Value),
	}
	switch {
	case c.Kind.IsSubtask():
		sub := c.Subtask
		out.Subtask = &sub
	case c.Kind.UsesOperator():
		op := api.RuleOperator(c.Op)
		out.Op = &op
	}
	return out
}

func toAPIRuleAction(a rule.Action) api.RuleAction {
	out := api.RuleAction{
		Kind: api.RuleActionKind(a.Kind), Target: api.RuleActionTarget(a.Target), Status: toAPIStatusRef(a.Status),
		PropertyId: optionalID(uuid.UUID(a.Property)), Value: optionalValue(a.Value), LabelId: optionalID(uuid.UUID(a.Label)),
	}
	if a.Assignee != (task.Assignee{}) {
		out.Assignee = &api.TaskAssignee{Kind: api.AssigneeKind(a.Assignee.Kind), Id: a.Assignee.ID}
	}
	if body := a.Body.String(); body != "" {
		out.Body = &body
	}
	return out
}
