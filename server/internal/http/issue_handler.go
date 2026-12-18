package httpapi

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

func (h *Handler) ListWorkRepositoryIssues(ctx context.Context, req api.ListWorkRepositoryIssuesRequestObject) (api.ListWorkRepositoryIssuesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.tasks.ListIssues(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), project.WorkRepositoryID(req.RepositoryId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListWorkRepositoryIssues200JSONResponse, 0, len(list))
	for _, c := range list {
		i := api.GitHubIssue{
			Number: c.Issue.Number, Title: c.Issue.Title, Author: c.Issue.AuthorLogin, Url: c.Issue.URL,
			CreatedAt: c.Issue.CreatedAt, Imported: c.Imported,
		}
		// 取り込んだタスクは、見られるときだけ ID とキーを返す(見られないタスクの存在以上は漏らさない)。
		if c.Imported && c.Visible {
			id, key := uuid.UUID(c.Task), c.Key.String()
			i.ImportedTaskId, i.ImportedTaskKey = &id, &key
		}
		out = append(out, i)
	}
	return out, nil
}

func (h *Handler) ImportIssue(ctx context.Context, req api.ImportIssueRequestObject) (api.ImportIssueResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body.IssueNumber < 1 {
		return nil, fmt.Errorf("%w: invalid issue number", domain.ErrValidation)
	}
	v, err := h.tasks.ImportIssue(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId),
		project.WorkRepositoryID(req.Body.WorkRepositoryId), req.Body.IssueNumber)
	if err != nil {
		return nil, err
	}
	return api.ImportIssue201JSONResponse(toAPITask(v)), nil
}
