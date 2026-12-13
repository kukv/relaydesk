package httpapi

import (
	"context"

	"github.com/google/uuid"

	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// WorkRepoManager はプロジェクトの作業するリポジトリの一覧・登録・変更・削除。権限の確認は実装側が行う。
type WorkRepoManager interface {
	ListWorkRepositories(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID) ([]project.WorkRepository, error)
	CreateWorkRepository(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID, in appproject.WorkRepoInput) (project.WorkRepository, error)
	UpdateWorkRepository(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID, id project.WorkRepositoryID,
		in appproject.WorkRepoPatch) (project.WorkRepository, error)
	DeleteWorkRepository(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID, id project.WorkRepositoryID) error
}

func (h *Handler) ListWorkRepositories(ctx context.Context, req api.ListWorkRepositoriesRequestObject) (api.ListWorkRepositoriesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.workRepos.ListWorkRepositories(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListWorkRepositories200JSONResponse, 0, len(list))
	for _, w := range list {
		out = append(out, toAPIWorkRepository(w))
	}
	return out, nil
}

func (h *Handler) CreateWorkRepository(ctx context.Context, req api.CreateWorkRepositoryRequestObject) (api.CreateWorkRepositoryResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in := appproject.WorkRepoInput{FullName: req.Body.FullName, Description: req.Body.Description}
	if req.Body.SandboxImage != nil {
		in.SandboxImage = *req.Body.SandboxImage
	}
	w, err := h.workRepos.CreateWorkRepository(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), in)
	if err != nil {
		return nil, err
	}
	return api.CreateWorkRepository201JSONResponse(toAPIWorkRepository(w)), nil
}

func (h *Handler) UpdateWorkRepository(ctx context.Context, req api.UpdateWorkRepositoryRequestObject) (api.UpdateWorkRepositoryResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in := appproject.WorkRepoPatch{Description: req.Body.Description, SandboxImage: req.Body.SandboxImage}
	w, err := h.workRepos.UpdateWorkRepository(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId),
		project.WorkRepositoryID(req.RepositoryId), in)
	if err != nil {
		return nil, err
	}
	return api.UpdateWorkRepository200JSONResponse(toAPIWorkRepository(w)), nil
}

func (h *Handler) DeleteWorkRepository(ctx context.Context, req api.DeleteWorkRepositoryRequestObject) (api.DeleteWorkRepositoryResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	err = h.workRepos.DeleteWorkRepository(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId),
		project.WorkRepositoryID(req.RepositoryId))
	if err != nil {
		return nil, err
	}
	return api.DeleteWorkRepository204Response{}, nil
}

func toAPIWorkRepository(w project.WorkRepository) api.WorkRepository {
	return api.WorkRepository{Id: uuid.UUID(w.ID), FullName: w.FullName, Description: w.Description, SandboxImage: w.SandboxImage}
}
