package httpapi

import (
	"context"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// GitHubManager は GitHub 連携のユースケース。メンバーでない人の操作と、連携が無効なときの開始・完了は実装側が
// ErrNotFound にする。
type GitHubManager interface {
	Integration(ctx context.Context, actor user.ID, ws workspace.ID) (appgithub.Integration, error)
	StartInstall(ctx context.Context, actor user.ID, ws workspace.ID) (string, error)
	StartConnect(ctx context.Context, actor user.ID, ws workspace.ID) (string, error)
	VerifyOAuth(ctx context.Context, actor user.ID, code string) (workspace.ID, []appgithub.Candidate, error)
	CompleteInstall(ctx context.Context, actor user.ID, id github.InstallationID) (workspace.ID, error)
	StartAppManifest(ctx context.Context, actor user.ID, ws workspace.ID, in appgithub.AppManifestInput) (string, string, error)
	CompleteAppManifest(ctx context.Context, actor user.ID, code, state string) (workspace.ID, error)
	DeleteApp(ctx context.Context, actor user.ID, ws workspace.ID) error
	WorkspaceRepositories(ctx context.Context, actor user.ID, ws workspace.ID) ([]github.Repository, error)
	ProjectRepositories(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID) ([]appgithub.ProjectRepository, bool, error)
	SetProjectRepositories(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, in []appgithub.RepositoryChoice) ([]appgithub.ProjectRepository, error)
	TaskPullRequests(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]appgithub.PullRequestView, error)
	LinkByURL(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, rawURL string) (appgithub.PullRequestView, bool, error)
	Unlink(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, pr github.PullRequestID) error
}

func (h *Handler) GetGitHubIntegration(ctx context.Context, req api.GetGitHubIntegrationRequestObject) (api.GetGitHubIntegrationResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in, err := h.github.Integration(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := api.GitHubIntegration{Enabled: in.Enabled, CanManage: in.CanManage, Installations: make([]api.GitHubInstallation, 0, len(in.Installations))}
	for _, v := range in.Installations {
		out.Installations = append(out.Installations, api.GitHubInstallation{
			Id: int64(v.Installation.ID), Account: v.Installation.Account,
			AccountType: api.GitHubAccountType(v.Installation.AccountType), RepositoryCount: v.RepositoryCount,
		})
	}
	if a := in.App; a != nil {
		out.App = &api.GitHubApp{
			Name: a.Name, Slug: a.Slug, Url: a.HTMLURL, Owner: a.Owner.Login, OwnerType: api.GitHubAccountType(a.Owner.Type),
			InstallUrl: in.InstallURL,
		}
	}
	return api.GetGitHubIntegration200JSONResponse(out), nil
}

func (h *Handler) StartGitHubAppManifest(ctx context.Context, req api.StartGitHubAppManifestRequestObject) (api.StartGitHubAppManifestResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	accountType, err := github.ParseAccountType(string(req.Body.AccountType))
	if err != nil {
		return nil, err
	}
	in := appgithub.AppManifestInput{AccountType: accountType, Name: req.Body.Name}
	if req.Body.Organization != nil {
		in.Organization = *req.Body.Organization
	}
	u, manifest, err := h.github.StartAppManifest(ctx, actor.ID, workspace.ID(req.WorkspaceId), in)
	if err != nil {
		return nil, err
	}
	return api.StartGitHubAppManifest200JSONResponse{Url: u, Manifest: manifest}, nil
}

func (h *Handler) ConvertGitHubAppManifest(ctx context.Context, req api.ConvertGitHubAppManifestRequestObject) (api.ConvertGitHubAppManifestResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	ws, err := h.github.CompleteAppManifest(ctx, actor.ID, req.Body.Code, req.Body.State)
	if err != nil {
		return nil, err
	}
	return api.ConvertGitHubAppManifest200JSONResponse{WorkspaceId: uuid.UUID(ws)}, nil
}

func (h *Handler) DeleteGitHubApp(ctx context.Context, req api.DeleteGitHubAppRequestObject) (api.DeleteGitHubAppResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.github.DeleteApp(ctx, actor.ID, workspace.ID(req.WorkspaceId)); err != nil {
		return nil, err
	}
	return api.DeleteGitHubApp204Response{}, nil
}

func (h *Handler) StartGitHubInstall(ctx context.Context, req api.StartGitHubInstallRequestObject) (api.StartGitHubInstallResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	u, err := h.github.StartInstall(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.StartGitHubInstall200JSONResponse{Url: u}, nil
}

func (h *Handler) StartGitHubConnect(ctx context.Context, req api.StartGitHubConnectRequestObject) (api.StartGitHubConnectResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	u, err := h.github.StartConnect(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.StartGitHubConnect200JSONResponse{Url: u}, nil
}

func (h *Handler) VerifyGitHubOAuth(ctx context.Context, req api.VerifyGitHubOAuthRequestObject) (api.VerifyGitHubOAuthResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	ws, cs, err := h.github.VerifyOAuth(ctx, actor.ID, req.Body.Code)
	if err != nil {
		return nil, err
	}
	out := api.GitHubOAuthResult{WorkspaceId: uuid.UUID(ws), Candidates: make([]api.GitHubInstallCandidate, 0, len(cs))}
	for _, c := range cs {
		out.Candidates = append(out.Candidates, api.GitHubInstallCandidate{
			Id: int64(c.Installation.ID), Account: c.Installation.Account, AccountType: api.GitHubAccountType(c.Installation.AccountType),
			BoundHere: c.BoundHere, BoundElsewhere: c.BoundElsewhere,
		})
	}
	return api.VerifyGitHubOAuth200JSONResponse(out), nil
}

func (h *Handler) CompleteGitHubInstall(ctx context.Context, req api.CompleteGitHubInstallRequestObject) (api.CompleteGitHubInstallResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	ws, err := h.github.CompleteInstall(ctx, actor.ID, github.InstallationID(req.Body.InstallationId))
	if err != nil {
		return nil, err
	}
	return api.CompleteGitHubInstall200JSONResponse{WorkspaceId: uuid.UUID(ws)}, nil
}

func toAPIRepository(r github.Repository) api.GitHubRepository {
	return api.GitHubRepository{Id: int64(r.ID), FullName: r.FullName, Private: r.Private, Url: r.URL}
}

func toAPIProjectRepositories(rs []appgithub.ProjectRepository, canEdit bool) api.ProjectRepositories {
	out := api.ProjectRepositories{CanEdit: canEdit, Repositories: make([]api.ProjectRepository, 0, len(rs))}
	for _, r := range rs {
		out.Repositories = append(out.Repositories, api.ProjectRepository{Repository: toAPIRepository(r.Repository), IsDefault: r.Default})
	}
	return out
}

func (h *Handler) ListGitHubRepositories(ctx context.Context, req api.ListGitHubRepositoriesRequestObject) (api.ListGitHubRepositoriesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	rs, err := h.github.WorkspaceRepositories(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListGitHubRepositories200JSONResponse, 0, len(rs))
	for _, r := range rs {
		out = append(out, toAPIRepository(r))
	}
	return out, nil
}

func (h *Handler) GetProjectRepositories(ctx context.Context, req api.GetProjectRepositoriesRequestObject) (api.GetProjectRepositoriesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	rs, canEdit, err := h.github.ProjectRepositories(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	return api.GetProjectRepositories200JSONResponse(toAPIProjectRepositories(rs, canEdit)), nil
}

func (h *Handler) SetProjectRepositories(ctx context.Context, req api.SetProjectRepositoriesRequestObject) (api.SetProjectRepositoriesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	in := make([]appgithub.RepositoryChoice, 0, len(req.Body.Repositories))
	for _, c := range req.Body.Repositories {
		in = append(in, appgithub.RepositoryChoice{ID: github.RepositoryID(c.Id), Default: c.IsDefault})
	}
	rs, err := h.github.SetProjectRepositories(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), in)
	if err != nil {
		return nil, err
	}
	// 変えられたのは PermProjectManage を持つ人だけ。
	return api.SetProjectRepositories200JSONResponse(toAPIProjectRepositories(rs, true)), nil
}

// toAPIPullRequest はプルリクエストを API の形にする。紐づいた他のタスクは載せない。
func toAPIPullRequest(v appgithub.PullRequestView) api.PullRequest {
	p := v.PullRequest
	state := api.PullRequestState(p.State)
	if p.State.IsOpen() && p.Draft {
		state = api.PullRequestStateDraft
	}
	return api.PullRequest{
		Id: uuid.UUID(p.ID), Repository: v.Repository.FullName, Number: p.Number, Title: p.Title, Url: p.URL,
		State: state, Review: api.PullRequestReview(p.Review), Ci: api.PullRequestCI(v.CI), UpdatedAt: p.UpdatedAt,
	}
}

func (h *Handler) ListTaskPullRequests(ctx context.Context, req api.ListTaskPullRequestsRequestObject) (api.ListTaskPullRequestsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	vs, err := h.github.TaskPullRequests(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListTaskPullRequests200JSONResponse, 0, len(vs))
	for _, v := range vs {
		out = append(out, toAPIPullRequest(v))
	}
	return out, nil
}

func (h *Handler) LinkTaskPullRequest(ctx context.Context, req api.LinkTaskPullRequestRequestObject) (api.LinkTaskPullRequestResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, created, err := h.github.LinkByURL(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), req.Body.Url)
	if err != nil {
		return nil, err
	}
	if created {
		return api.LinkTaskPullRequest201JSONResponse(toAPIPullRequest(v)), nil
	}
	return api.LinkTaskPullRequest200JSONResponse(toAPIPullRequest(v)), nil
}

func (h *Handler) UnlinkTaskPullRequest(ctx context.Context, req api.UnlinkTaskPullRequestRequestObject) (api.UnlinkTaskPullRequestResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	err = h.github.Unlink(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), github.PullRequestID(req.PullRequestId))
	if err != nil {
		return nil, err
	}
	return api.UnlinkTaskPullRequest204Response{}, nil
}
