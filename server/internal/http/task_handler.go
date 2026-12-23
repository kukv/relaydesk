package httpapi

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/oapi-codegen/nullable"
	openapi_types "github.com/oapi-codegen/runtime/types"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
	"github.com/kukv/relaydesk/server/internal/http/listbudget"
)

// TaskManager はタスクと履歴のユースケース。メンバーでない人の操作と、見られないプロジェクトのタスクの操作は
// 実装側が ErrNotFound にする。
type TaskManager interface {
	Create(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, in apptask.NewTask) (apptask.TaskView, error)
	Get(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (apptask.TaskView, error)
	GetByKey(ctx context.Context, actor user.ID, ws workspace.ID, key task.Key) (apptask.TaskView, error)
	MyTasks(ctx context.Context, actor user.ID, ws workspace.ID, page apptask.PageRequest) (apptask.SummaryPage, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, p apptask.Patch) (apptask.TaskView, error)
	Delete(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) error
	Move(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, to project.ID) (apptask.TaskView, error)
	Clone(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (apptask.TaskView, error)
	ListByProject(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, page apptask.PageRequest) (apptask.SummaryPage, error)
	Activities(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, page apptask.ActivityPageRequest) (apptask.ActivityPage, error)
	AddRelation(ctx context.Context, actor user.ID, ws workspace.ID, from, to task.ID, kind task.RelationKind) (task.Relation, error)
	RemoveRelation(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, rid task.RelationID) error
	Relations(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]task.Relation, error)
	ListIssues(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, repo project.WorkRepositoryID) ([]apptask.IssueChoice, error)
	ImportIssue(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, repo project.WorkRepositoryID, number int) (apptask.TaskView, error)
}

func (h *Handler) ListTasks(ctx context.Context, req api.ListTasksRequestObject) (api.ListTasksResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	page, err := toPageRequest(req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	res, err := h.tasks.ListByProject(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), page)
	if err != nil {
		return nil, err
	}
	items, next, err := toAPITaskPage(res)
	if err != nil {
		return nil, err
	}
	return api.ListTasks200JSONResponse{Body: items, Headers: api.ListTasks200ResponseHeaders{XNextCursor: next}}, nil
}

func (h *Handler) CreateTask(ctx context.Context, req api.CreateTaskRequestObject) (api.CreateTaskResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in, err := toNewTask(*req.Body)
	if err != nil {
		return nil, err
	}
	v, err := h.tasks.Create(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), in)
	if err != nil {
		return nil, err
	}
	return api.CreateTask201JSONResponse(toAPITask(v)), nil
}

func (h *Handler) GetTask(ctx context.Context, req api.GetTaskRequestObject) (api.GetTaskResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.tasks.Get(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId))
	if err != nil {
		return nil, err
	}
	return api.GetTask200JSONResponse(toAPITask(v)), nil
}

func (h *Handler) GetTaskByKey(ctx context.Context, req api.GetTaskByKeyRequestObject) (api.GetTaskByKeyResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	key, err := task.ParseKey(req.Key)
	if err != nil {
		return nil, err
	}
	v, err := h.tasks.GetByKey(ctx, actor.ID, workspace.ID(req.WorkspaceId), key)
	if err != nil {
		return nil, err
	}
	return api.GetTaskByKey200JSONResponse(toAPITask(v)), nil
}

func (h *Handler) ListMyTasks(ctx context.Context, req api.ListMyTasksRequestObject) (api.ListMyTasksResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	page, err := toPageRequest(req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	res, err := h.tasks.MyTasks(ctx, actor.ID, workspace.ID(req.WorkspaceId), page)
	if err != nil {
		return nil, err
	}
	items, next, err := toAPITaskPage(res)
	if err != nil {
		return nil, err
	}
	return api.ListMyTasks200JSONResponse{Body: items, Headers: api.ListMyTasks200ResponseHeaders{XNextCursor: next}}, nil
}

func (h *Handler) UpdateTask(ctx context.Context, req api.UpdateTaskRequestObject) (api.UpdateTaskResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	p, err := toPatch(*req.Body)
	if err != nil {
		return nil, err
	}
	v, err := h.tasks.Update(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), p)
	if err != nil {
		return nil, err
	}
	return api.UpdateTask200JSONResponse(toAPITask(v)), nil
}

func (h *Handler) DeleteTask(ctx context.Context, req api.DeleteTaskRequestObject) (api.DeleteTaskResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.tasks.Delete(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId)); err != nil {
		return nil, err
	}
	return api.DeleteTask204Response{}, nil
}

func (h *Handler) MoveTask(ctx context.Context, req api.MoveTaskRequestObject) (api.MoveTaskResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.tasks.Move(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), project.ID(req.Body.ProjectId))
	if err != nil {
		return nil, err
	}
	return api.MoveTask200JSONResponse(toAPITask(v)), nil
}

func (h *Handler) CloneTask(ctx context.Context, req api.CloneTaskRequestObject) (api.CloneTaskResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.tasks.Clone(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId))
	if err != nil {
		return nil, err
	}
	return api.CloneTask201JSONResponse(toAPITask(v)), nil
}

func (h *Handler) ListTaskActivities(ctx context.Context, req api.ListTaskActivitiesRequestObject) (api.ListTaskActivitiesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	page, err := toActivityPageRequest(req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	res, err := h.tasks.Activities(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), page)
	if err != nil {
		return nil, err
	}
	items := make([]api.Activity, 0, len(res.Items))
	for _, e := range res.Items {
		items = append(items, toAPIActivity(e))
	}
	n, err := listbudget.FitLatest(items, activityListBudget)
	if err != nil {
		return nil, err
	}
	out := api.ListTaskActivities200JSONResponse{Body: items[len(items)-n:]}
	if next := res.Latest(n).Next(); !next.IsZero() {
		cursor := next.String()
		out.Headers.XNextCursor = &cursor
	}
	return out, nil
}

// activityListBudget は履歴の一覧の 1 回の応答に入れる行のバイト数の上限。
const activityListBudget = 1 << 20

func toActivityPageRequest(cursor *string, limit *int) (apptask.ActivityPageRequest, error) {
	var page apptask.ActivityPageRequest
	var err error
	if cursor != nil {
		if page.Before, err = activity.ParseCursor(*cursor); err != nil {
			return apptask.ActivityPageRequest{}, err
		}
	}
	if limit != nil {
		if page.Size, err = task.NewPageSize(*limit); err != nil {
			return apptask.ActivityPageRequest{}, err
		}
	}
	return page, nil
}

func (h *Handler) ListTaskRelations(ctx context.Context, req api.ListTaskRelationsRequestObject) (api.ListTaskRelationsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	id := task.ID(req.TaskId)
	list, err := h.tasks.Relations(ctx, actor.ID, workspace.ID(req.WorkspaceId), id)
	if err != nil {
		return nil, err
	}
	out := make(api.ListTaskRelations200JSONResponse, 0, len(list))
	for _, r := range list {
		out = append(out, toAPIRelation(r, id))
	}
	return out, nil
}

func (h *Handler) CreateTaskRelation(ctx context.Context, req api.CreateTaskRelationRequestObject) (api.CreateTaskRelationResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	kind, err := task.ParseRelationKind(string(req.Body.Kind))
	if err != nil {
		return nil, err
	}
	id := task.ID(req.TaskId)
	r, err := h.tasks.AddRelation(ctx, actor.ID, workspace.ID(req.WorkspaceId), id, task.ID(req.Body.TargetTaskId), kind)
	if err != nil {
		return nil, err
	}
	return api.CreateTaskRelation201JSONResponse(toAPIRelation(r, id)), nil
}

func (h *Handler) DeleteTaskRelation(ctx context.Context, req api.DeleteTaskRelationRequestObject) (api.DeleteTaskRelationResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.tasks.RemoveRelation(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), task.RelationID(req.RelationId)); err != nil {
		return nil, err
	}
	return api.DeleteTaskRelation204Response{}, nil
}

func toNewTask(b api.TaskCreateInput) (apptask.NewTask, error) {
	title, err := task.NewTitle(b.Title)
	if err != nil {
		return apptask.NewTask{}, err
	}
	var rawBody string
	if b.Body != nil {
		rawBody = *b.Body
	}
	body, err := task.NewBody(rawBody)
	if err != nil {
		return apptask.NewTask{}, err
	}
	in := apptask.NewTask{Title: title, Body: body}
	if b.ParentId != nil {
		in.Parent, in.HasParent = task.ID(*b.ParentId), true
	}
	f := &in.Fields
	if b.StatusId != nil {
		f.Status, f.SetStatus = status.ID(*b.StatusId), true
	}
	if f.Start, f.HasStart, err = toDate(b.StartDate); err != nil {
		return apptask.NewTask{}, err
	}
	f.SetStart = f.HasStart
	if f.Due, f.HasDue, err = toDate(b.DueDate); err != nil {
		return apptask.NewTask{}, err
	}
	f.SetDue = f.HasDue
	if b.MilestoneId != nil {
		f.Milestone, f.HasMilestone, f.SetMilestone = project.MilestoneID(*b.MilestoneId), true, true
	}
	if err := setCollections(f, b.LabelIds, b.Assignees, b.Properties); err != nil {
		return apptask.NewTask{}, err
	}
	return in, nil
}

func toPatch(b api.TaskUpdateInput) (apptask.Patch, error) {
	var p apptask.Patch
	var err error
	if b.Title != nil {
		if p.Title, err = task.NewTitle(*b.Title); err != nil {
			return apptask.Patch{}, err
		}
		p.SetTitle = true
	}
	if b.Body != nil {
		if p.Body, err = task.NewBody(*b.Body); err != nil {
			return apptask.Patch{}, err
		}
		p.SetBody = true
	}
	if b.ParentId.IsSpecified() {
		p.SetParent = true
		if !b.ParentId.IsNull() {
			p.Parent, p.HasParent = task.ID(b.ParentId.MustGet()), true
		}
	}
	if b.DuplicateOf != nil {
		p.DuplicateOf, p.HasDuplicateOf = task.ID(*b.DuplicateOf), true
	}
	f := &p.Fields
	if b.StatusId != nil {
		f.Status, f.SetStatus = status.ID(*b.StatusId), true
	}
	if f.Start, f.HasStart, f.SetStart, err = nullableDate(b.StartDate); err != nil {
		return apptask.Patch{}, err
	}
	if f.Due, f.HasDue, f.SetDue, err = nullableDate(b.DueDate); err != nil {
		return apptask.Patch{}, err
	}
	if b.MilestoneId.IsSpecified() {
		f.SetMilestone = true
		if !b.MilestoneId.IsNull() {
			f.Milestone, f.HasMilestone = project.MilestoneID(b.MilestoneId.MustGet()), true
		}
	}
	if err := setCollections(f, b.LabelIds, b.Assignees, b.Properties); err != nil {
		return apptask.Patch{}, err
	}
	return p, nil
}

// nullableDate は省略(set=false)・null(has=false)・日付を読み分ける。
func nullableDate(n nullable.Nullable[openapi_types.Date]) (d calendar.Date, has, set bool, err error) {
	if !n.IsSpecified() {
		return calendar.Date{}, false, false, nil
	}
	if n.IsNull() {
		return calendar.Date{}, false, true, nil
	}
	v := n.MustGet()
	d, has, err = toDate(&v)
	return d, has, true, err
}

// setCollections はラベル・担当者・プロパティの値を f に詰める。省いた項目は指定しないままにする。
func setCollections(f *apptask.Fields, labels *[]openapi_types.UUID, assignees *[]api.TaskAssignee, props *[]api.TaskPropertyInput) error {
	if labels != nil {
		f.Labels, f.SetLabels = make([]label.ID, 0, len(*labels)), true
		for _, id := range *labels {
			f.Labels = append(f.Labels, label.ID(id))
		}
	}
	if assignees != nil {
		f.Assignees, f.SetAssignees = make([]task.Assignee, 0, len(*assignees)), true
		for _, a := range *assignees {
			kind, err := task.ParseAssigneeKind(string(a.Kind))
			if err != nil {
				return err
			}
			f.Assignees = append(f.Assignees, task.Assignee{Kind: kind, ID: a.Id})
		}
	}
	if props != nil {
		f.Properties = make(map[property.ID]apptask.PropertyInput, len(*props))
		for _, in := range *props {
			id := property.ID(in.PropertyId)
			if _, dup := f.Properties[id]; dup {
				return fmt.Errorf("%w: duplicate property", domain.ErrValidation)
			}
			switch {
			case !in.Value.IsSpecified():
				return fmt.Errorf("%w: property value is required", domain.ErrValidation)
			case in.Value.IsNull():
				f.Properties[id] = apptask.PropertyInput{Clear: true}
			default:
				f.Properties[id] = apptask.PropertyInput{Raw: in.Value.MustGet()}
			}
		}
	}
	return nil
}

// toAPITask は本文を含む 1 件の形。本文のほかは一覧の形(toAPITaskSummary)と同じに詰める。
func toAPITask(v apptask.TaskView) api.Task {
	s := toAPITaskSummary(apptask.SummaryView{
		Task: task.Summary(v.Task), Key: v.Key, Properties: v.Properties, PullRequests: v.PullRequests,
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	})
	return api.Task{
		Id: s.Id, Key: s.Key, ProjectId: s.ProjectId, Title: s.Title, Body: v.Task.Body.String(), StatusId: s.StatusId,
		StartDate: s.StartDate, DueDate: s.DueDate, LabelIds: s.LabelIds, Assignees: s.Assignees, MilestoneId: s.MilestoneId,
		ParentId: s.ParentId, Properties: s.Properties, PullRequests: s.PullRequests, Issue: s.Issue, CreatedBy: s.CreatedBy,
		CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
}

func toAPITaskSummary(v apptask.SummaryView) api.TaskSummary {
	t := v.Task
	labels := make([]openapi_types.UUID, 0, len(t.Labels))
	for _, id := range t.Labels {
		labels = append(labels, uuid.UUID(id))
	}
	assignees := make([]api.TaskAssignee, 0, len(t.Assignees))
	for _, a := range t.Assignees {
		assignees = append(assignees, api.TaskAssignee{Kind: api.AssigneeKind(a.Kind), Id: a.ID})
	}
	props := make([]api.TaskPropertyValue, 0, len(v.Properties))
	for _, p := range v.Properties {
		props = append(props, api.TaskPropertyValue{PropertyId: uuid.UUID(p.Definition.ID), Value: p.Value.JSON()})
	}
	out := api.TaskSummary{
		Id:         uuid.UUID(t.ID),
		Key:        v.Key.String(),
		ProjectId:  uuid.UUID(t.ProjectID),
		Title:      t.Title.String(),
		StatusId:   uuid.UUID(t.StatusID),
		StartDate:  fromDate(t.Period.Start()),
		DueDate:    fromDate(t.Period.End()),
		LabelIds:   labels,
		Assignees:  assignees,
		Properties: props,
		PullRequests: api.PullRequestCounts{
			Open: v.PullRequests.Open, Draft: v.PullRequests.Draft, Merged: v.PullRequests.Merged, Closed: v.PullRequests.Closed,
		},
		CreatedBy: toAPIPrincipal(t.CreatedBy),
		CreatedAt: v.CreatedAt,
		UpdatedAt: v.UpdatedAt,
	}
	if t.HasMilestone {
		id := uuid.UUID(t.MilestoneID)
		out.MilestoneId = &id
	}
	if t.HasParent {
		id := uuid.UUID(t.ParentID)
		out.ParentId = &id
	}
	if t.HasIssue {
		out.Issue = &api.TaskIssue{RepositoryFullName: t.Issue.RepositoryName(), Number: t.Issue.Number(), Url: t.Issue.URL()}
	}
	return out
}

// taskListBudget はタスクの一覧の 1 回の応答に入れるタスクのバイト数の上限。
const taskListBudget = 1 << 20

func toPageRequest(cursor *string, limit *int) (apptask.PageRequest, error) {
	var page apptask.PageRequest
	var err error
	if cursor != nil {
		if page.After, err = task.ParseCursor(*cursor); err != nil {
			return apptask.PageRequest{}, err
		}
	}
	if limit != nil {
		if page.Size, err = task.NewPageSize(*limit); err != nil {
			return apptask.PageRequest{}, err
		}
	}
	return page, nil
}

// toAPITaskPage はページを、応答の一覧と次のページのカーソル(続きが無ければ nil で、ヘッダを付けない)にする。
// taskListBudget を超える分は次のページに回す。
func toAPITaskPage(page apptask.SummaryPage) ([]api.TaskSummary, *string, error) {
	items := make([]api.TaskSummary, 0, len(page.Items))
	for _, v := range page.Items {
		items = append(items, toAPITaskSummary(v))
	}
	n, err := listbudget.Fit(items, taskListBudget)
	if err != nil {
		return nil, nil, err
	}
	_, next := page.Head(n)
	if next.IsZero() {
		return items, nil, nil
	}
	cursor := next.String()
	return items[:n], &cursor, nil
}

// toAPIRelation は関連を、タスク id から見た向きと相手の ID で表す。
func toAPIRelation(r task.Relation, id task.ID) api.TaskRelation {
	other, outgoing := r.CounterpartOf(id)
	dir := api.TaskRelationDirectionIncoming
	if outgoing {
		dir = api.TaskRelationDirectionOutgoing
	}
	return api.TaskRelation{Id: uuid.UUID(r.ID), Kind: api.TaskRelationKind(r.Kind), Direction: dir, TaskId: uuid.UUID(other)}
}

func toAPIActivity(e activity.Entry) api.Activity {
	changes := make([]api.ActivityChange, 0, len(e.Changes))
	for _, c := range e.Changes {
		changes = append(changes, api.ActivityChange{Field: string(c.Field), From: nullableJSON(c.From), To: nullableJSON(c.To)})
	}
	out := api.Activity{
		Id:      uuid.UUID(e.ID),
		Kind:    api.ActivityKind(e.Kind),
		Actor:   toAPIActor(e.Actor),
		Changes: changes,
		At:      e.At,
	}
	if e.RelatedTaskID != uuid.Nil {
		id := e.RelatedTaskID
		out.RelatedTaskId = &id
	}
	if e.Kind.IsPullRequestLinked() || e.Kind.IsPullRequestUnlinked() {
		out.PullRequest = &api.ActivityPullRequest{Repository: e.PullRequest.Repository, Number: e.PullRequest.Number, Url: e.PullRequest.URL}
	}
	return out
}

// nullableJSON は JSON の null を null の値に、それ以外をその値にする。
func nullableJSON(raw json.RawMessage) nullable.Nullable[json.RawMessage] {
	if len(raw) == 0 || string(raw) == "null" {
		return nullable.NewNullNullable[json.RawMessage]()
	}
	return nullable.NewNullableWithValue(raw)
}

// toAPIActor は履歴と通知の行為者を API の形にする。
func toAPIActor(a activity.Actor) api.ActivityActor {
	actor := api.ActivityActor{Kind: api.ActivityActorKind(a.Kind)}
	if p, ok := optionalPrincipal(a.Principal); ok {
		actor.Principal = &p
	}
	if p, ok := optionalPrincipal(a.OnBehalfOf); ok {
		actor.OnBehalfOf = &p
	}
	if a.RuleID != uuid.Nil {
		id := a.RuleID
		actor.RuleId = &id
	}
	return actor
}

func optionalPrincipal(p principal.Principal) (api.Principal, bool) {
	if !p.Kind.IsUser() && !p.Kind.IsAgent() {
		return api.Principal{}, false
	}
	return toAPIPrincipal(p), true
}

func toAPIPrincipal(p principal.Principal) api.Principal {
	return api.Principal{Kind: api.PrincipalKind(p.Kind), Id: p.ID}
}
