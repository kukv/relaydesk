package httpapi

import (
	"context"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// ProjectManager はプロジェクトのユースケース。メンバーでない人の操作と、見られないプロジェクトの操作は実装側が
// ErrNotFound にする。
type ProjectManager interface {
	Create(ctx context.Context, actor user.ID, ws workspace.ID, key project.Key, name project.Name, desc project.Description, period calendar.Period, vis project.Visibility) (appproject.View, error)
	List(ctx context.Context, actor user.ID, ws workspace.ID) ([]appproject.View, error)
	Get(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (appproject.View, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, name project.Name, desc project.Description, period calendar.Period, status project.Status, vis project.Visibility) (appproject.View, error)
	TransferOwner(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, to user.ID) (appproject.View, error)
	Archive(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (appproject.View, error)
	Unarchive(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (appproject.View, error)
	AddParticipant(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, x project.Participant) (appproject.View, error)
	RemoveParticipant(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, x project.Participant) error
	GetContext(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (project.Context, error)
	EditContext(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, c project.Context) (project.Context, error)
	ListMilestones(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) ([]project.Milestone, error)
	CreateMilestone(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, name project.Name, desc project.Description, period calendar.Period) (project.Milestone, error)
	UpdateMilestone(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, mid project.MilestoneID, name project.Name, desc project.Description, period calendar.Period, status project.Status) (project.Milestone, error)
	DeleteMilestone(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, mid project.MilestoneID) error
	MentionCandidates(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (appproject.MentionCandidates, error)
}

const apiDateLayout = "2006-01-02"

func (h *Handler) ListProjects(ctx context.Context, req api.ListProjectsRequestObject) (api.ListProjectsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.projects.List(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListProjects200JSONResponse, 0, len(list))
	for _, v := range list {
		out = append(out, toAPIProject(v))
	}
	return out, nil
}

func (h *Handler) ListMentionCandidates(ctx context.Context, req api.ListMentionCandidatesRequestObject) (api.ListMentionCandidatesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	mc, err := h.projects.MentionCandidates(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	out := api.MentionCandidates{Members: make([]api.Member, 0, len(mc.Members)), Teams: make([]api.Team, 0, len(mc.Teams))}
	for _, m := range mc.Members {
		out.Members = append(out.Members, toAPIMember(m))
	}
	for _, t := range mc.Teams {
		out.Teams = append(out.Teams, toAPITeam(t))
	}
	return api.ListMentionCandidates200JSONResponse(out), nil
}

func (h *Handler) CreateProject(ctx context.Context, req api.CreateProjectRequestObject) (api.CreateProjectResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	key, err := project.NewKey(req.Body.Key)
	if err != nil {
		return nil, err
	}
	name, err := project.NewName(req.Body.Name)
	if err != nil {
		return nil, err
	}
	var rawDesc string
	if req.Body.Description != nil {
		rawDesc = *req.Body.Description
	}
	desc, err := project.NewDescription(rawDesc)
	if err != nil {
		return nil, err
	}
	period, err := toPeriod(req.Body.StartDate, req.Body.EndDate)
	if err != nil {
		return nil, err
	}
	vis, err := project.ParseVisibility(string(req.Body.Visibility))
	if err != nil {
		return nil, err
	}
	v, err := h.projects.Create(ctx, actor.ID, workspace.ID(req.WorkspaceId), key, name, desc, period, vis)
	if err != nil {
		return nil, err
	}
	return api.CreateProject201JSONResponse(toAPIProject(v)), nil
}

func (h *Handler) GetProject(ctx context.Context, req api.GetProjectRequestObject) (api.GetProjectResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.projects.Get(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	return api.GetProject200JSONResponse(toAPIProject(v)), nil
}

func (h *Handler) UpdateProject(ctx context.Context, req api.UpdateProjectRequestObject) (api.UpdateProjectResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, err := project.NewName(req.Body.Name)
	if err != nil {
		return nil, err
	}
	desc, err := project.NewDescription(req.Body.Description)
	if err != nil {
		return nil, err
	}
	period, err := toPeriod(req.Body.StartDate, req.Body.EndDate)
	if err != nil {
		return nil, err
	}
	status, err := project.ParseStatus(string(req.Body.Status))
	if err != nil {
		return nil, err
	}
	vis, err := project.ParseVisibility(string(req.Body.Visibility))
	if err != nil {
		return nil, err
	}
	v, err := h.projects.Update(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), name, desc, period, status, vis)
	if err != nil {
		return nil, err
	}
	return api.UpdateProject200JSONResponse(toAPIProject(v)), nil
}

func (h *Handler) TransferProjectOwner(ctx context.Context, req api.TransferProjectOwnerRequestObject) (api.TransferProjectOwnerResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.projects.TransferOwner(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), user.ID(req.Body.UserId))
	if err != nil {
		return nil, err
	}
	return api.TransferProjectOwner200JSONResponse(toAPIProject(v)), nil
}

func (h *Handler) ArchiveProject(ctx context.Context, req api.ArchiveProjectRequestObject) (api.ArchiveProjectResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.projects.Archive(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	return api.ArchiveProject200JSONResponse(toAPIProject(v)), nil
}

func (h *Handler) UnarchiveProject(ctx context.Context, req api.UnarchiveProjectRequestObject) (api.UnarchiveProjectResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.projects.Unarchive(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	return api.UnarchiveProject200JSONResponse(toAPIProject(v)), nil
}

func (h *Handler) PutProjectParticipant(ctx context.Context, req api.PutProjectParticipantRequestObject) (api.PutProjectParticipantResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	x, err := toParticipant(req.Kind, req.ParticipantId)
	if err != nil {
		return nil, err
	}
	v, err := h.projects.AddParticipant(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), x)
	if err != nil {
		return nil, err
	}
	return api.PutProjectParticipant200JSONResponse(toAPIProject(v)), nil
}

func (h *Handler) RemoveProjectParticipant(ctx context.Context, req api.RemoveProjectParticipantRequestObject) (api.RemoveProjectParticipantResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	x, err := toParticipant(req.Kind, req.ParticipantId)
	if err != nil {
		return nil, err
	}
	if err := h.projects.RemoveParticipant(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), x); err != nil {
		return nil, err
	}
	return api.RemoveProjectParticipant204Response{}, nil
}

func (h *Handler) GetProjectContext(ctx context.Context, req api.GetProjectContextRequestObject) (api.GetProjectContextResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	c, err := h.projects.GetContext(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	return api.GetProjectContext200JSONResponse{Context: c.String()}, nil
}

func (h *Handler) PutProjectContext(ctx context.Context, req api.PutProjectContextRequestObject) (api.PutProjectContextResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	c, err := project.NewContext(req.Body.Context)
	if err != nil {
		return nil, err
	}
	c, err = h.projects.EditContext(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), c)
	if err != nil {
		return nil, err
	}
	return api.PutProjectContext200JSONResponse{Context: c.String()}, nil
}

func (h *Handler) ListMilestones(ctx context.Context, req api.ListMilestonesRequestObject) (api.ListMilestonesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.projects.ListMilestones(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListMilestones200JSONResponse, 0, len(list))
	for _, m := range list {
		out = append(out, toAPIMilestone(m))
	}
	return out, nil
}

func (h *Handler) CreateMilestone(ctx context.Context, req api.CreateMilestoneRequestObject) (api.CreateMilestoneResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, err := project.NewMilestoneName(req.Body.Name)
	if err != nil {
		return nil, err
	}
	var rawDesc string
	if req.Body.Description != nil {
		rawDesc = *req.Body.Description
	}
	desc, err := project.NewMilestoneDescription(rawDesc)
	if err != nil {
		return nil, err
	}
	period, err := toPeriod(req.Body.StartDate, req.Body.DueDate)
	if err != nil {
		return nil, err
	}
	m, err := h.projects.CreateMilestone(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), name, desc, period)
	if err != nil {
		return nil, err
	}
	return api.CreateMilestone201JSONResponse(toAPIMilestone(m)), nil
}

func (h *Handler) UpdateMilestone(ctx context.Context, req api.UpdateMilestoneRequestObject) (api.UpdateMilestoneResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, err := project.NewMilestoneName(req.Body.Name)
	if err != nil {
		return nil, err
	}
	desc, err := project.NewMilestoneDescription(req.Body.Description)
	if err != nil {
		return nil, err
	}
	period, err := toPeriod(req.Body.StartDate, req.Body.DueDate)
	if err != nil {
		return nil, err
	}
	status, err := project.ParseStatus(string(req.Body.Status))
	if err != nil {
		return nil, err
	}
	m, err := h.projects.UpdateMilestone(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId),
		project.MilestoneID(req.MilestoneId), name, desc, period, status)
	if err != nil {
		return nil, err
	}
	return api.UpdateMilestone200JSONResponse(toAPIMilestone(m)), nil
}

func (h *Handler) DeleteMilestone(ctx context.Context, req api.DeleteMilestoneRequestObject) (api.DeleteMilestoneResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	err = h.projects.DeleteMilestone(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), project.MilestoneID(req.MilestoneId))
	if err != nil {
		return nil, err
	}
	return api.DeleteMilestone204Response{}, nil
}

func toAPIMilestone(m project.Milestone) api.Milestone {
	return api.Milestone{
		Id:          uuid.UUID(m.ID),
		Name:        m.Name.String(),
		Description: m.Description.String(),
		StartDate:   fromDate(m.Period.Start()),
		DueDate:     fromDate(m.Period.End()),
		Status:      api.ProjectStatus(m.Status),
	}
}

func toParticipant(kind string, id uuid.UUID) (project.Participant, error) {
	k, err := project.ParseParticipantKind(kind)
	if err != nil {
		return project.Participant{}, err
	}
	return project.Participant{Kind: k, ID: id}, nil
}

// toPeriod は本文の開始日・終了日を期間にする。省いた端は無し。
func toPeriod(start, end *openapi_types.Date) (calendar.Period, error) {
	s, hasStart, err := toDate(start)
	if err != nil {
		return calendar.Period{}, err
	}
	e, hasEnd, err := toDate(end)
	if err != nil {
		return calendar.Period{}, err
	}
	return calendar.NewPeriod(s, hasStart, e, hasEnd)
}

func toDate(d *openapi_types.Date) (calendar.Date, bool, error) {
	if d == nil {
		return calendar.Date{}, false, nil
	}
	v, err := calendar.ParseDate(d.Format(apiDateLayout))
	if err != nil {
		return calendar.Date{}, false, err
	}
	return v, true, nil
}

func fromDate(d calendar.Date, ok bool) *openapi_types.Date {
	if !ok {
		return nil
	}
	// calendar.Date は検証済みの YYYY-MM-DD なので失敗しない。
	t, _ := time.Parse(apiDateLayout, d.String())
	return &openapi_types.Date{Time: t}
}

func toAPIProject(v appproject.View) api.Project {
	p := v.Project
	participants := make([]api.ProjectParticipant, 0, len(p.Participants))
	for _, x := range p.Participants {
		participants = append(participants, api.ProjectParticipant{Kind: api.ParticipantKind(x.Kind), Id: x.ID})
	}
	return api.Project{
		Id:           uuid.UUID(p.ID),
		Key:          p.Key.String(),
		Name:         p.Name.String(),
		Description:  p.Description.String(),
		StartDate:    fromDate(p.Period.Start()),
		EndDate:      fromDate(p.Period.End()),
		Status:       api.ProjectStatus(p.Status),
		Visibility:   api.ProjectVisibility(p.Visibility),
		Archived:     p.IsArchived(),
		OwnerId:      uuid.UUID(p.Owner),
		Participants: participants,
		MyRole:       api.ProjectRole(v.MyRole),
	}
}
