package httpapi

import (
	"context"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// GitHubManager は GitHub 連携のユースケース。メンバーでない人の操作と、連携が無効なときの開始・完了は実装側が
// ErrNotFound にする。
type GitHubManager interface {
	Integration(ctx context.Context, actor user.ID, ws workspace.ID) (appgithub.Integration, error)
	Repositories(ctx context.Context, actor user.ID, ws workspace.ID) ([]appgithub.RepositoryChoice, error)
	StartAppManifest(ctx context.Context, actor user.ID, ws workspace.ID, in appgithub.AppManifestInput) (string, string, error)
	CompleteAppManifest(ctx context.Context, actor user.ID, code, state string) (workspace.ID, error)
	DeleteApp(ctx context.Context, actor user.ID, ws workspace.ID) error
	StartReviewerAppManifest(ctx context.Context, actor user.ID, ws workspace.ID, name string) (url, manifest string, err error)
	DeleteReviewerApp(ctx context.Context, actor user.ID, ws workspace.ID) error
	RegisterExistingApp(ctx context.Context, actor user.ID, ws workspace.ID, purpose github.AppPurpose, in appgithub.ExistingAppInput) (github.App, string, error)
	RotatePrivateKey(ctx context.Context, actor user.ID, ws workspace.ID, purpose github.AppPurpose, privateKey string) (github.App, string, error)
	AddReviewApp(ctx context.Context, actor user.ID, ws workspace.ID, slug string) (github.ReviewApp, error)
	RemoveReviewApp(ctx context.Context, actor user.ID, ws workspace.ID, userID int64) error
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
	out := api.GitHubIntegration{
		Enabled: in.Enabled, CanManage: in.CanManage,
		Installations: toAPIInstallations(in.Installations), ReviewerInstallations: toAPIInstallations(in.ReviewerInstallations),
		ReviewerAppOwnerMismatch: in.ReviewerOwnerMismatch,
		ReviewApps:               make([]api.GitHubReviewApp, 0, len(in.ReviewApps)),
	}
	for _, v := range in.ReviewApps {
		out.ReviewApps = append(out.ReviewApps, toAPIReviewApp(v))
	}
	if a := in.App; a != nil {
		v := toAPIApp(*a, in.InstallURL)
		out.App = &v
	}
	if a := in.ReviewerApp; a != nil {
		v := toAPIApp(*a, in.ReviewerInstallURL)
		out.ReviewerApp = &v
	}
	return api.GetGitHubIntegration200JSONResponse(out), nil
}

func toAPIInstallations(ins []github.Installation) []api.GitHubInstallation {
	out := make([]api.GitHubInstallation, 0, len(ins))
	for _, v := range ins {
		out = append(out, api.GitHubInstallation{Id: int64(v.ID), Account: v.Account, AccountType: api.GitHubAccountType(v.AccountType)})
	}
	return out
}

func toAPIApp(a github.App, installURL string) api.GitHubApp {
	return api.GitHubApp{
		Name: a.Name, Slug: a.Slug, Url: a.HTMLURL, Owner: a.Owner.Login, OwnerType: api.GitHubAccountType(a.Owner.Type),
		InstallUrl: installURL,
	}
}

func (h *Handler) ListGithubRepositories(ctx context.Context, req api.ListGithubRepositoriesRequestObject) (api.ListGithubRepositoriesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	repos, err := h.github.Repositories(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListGithubRepositories200JSONResponse, 0, len(repos))
	for _, r := range repos {
		out = append(out, api.GithubRepository{Id: r.ID, FullName: r.FullName, Private: r.Private})
	}
	return out, nil
}

func (h *Handler) StartGitHubAppManifest(ctx context.Context, req api.StartGitHubAppManifestRequestObject) (api.StartGitHubAppManifestResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	// アカウントの種類は Service が権限を確かめてから検証する。
	in := appgithub.AppManifestInput{AccountType: github.AccountType(req.Body.AccountType), Name: req.Body.Name}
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

func (h *Handler) StartGitHubReviewerAppManifest(ctx context.Context, req api.StartGitHubReviewerAppManifestRequestObject) (api.StartGitHubReviewerAppManifestResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	u, manifest, err := h.github.StartReviewerAppManifest(ctx, actor.ID, workspace.ID(req.WorkspaceId), req.Body.Name)
	if err != nil {
		return nil, err
	}
	return api.StartGitHubReviewerAppManifest200JSONResponse{Url: u, Manifest: manifest}, nil
}

func (h *Handler) DeleteGitHubReviewerApp(ctx context.Context, req api.DeleteGitHubReviewerAppRequestObject) (api.DeleteGitHubReviewerAppResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.github.DeleteReviewerApp(ctx, actor.ID, workspace.ID(req.WorkspaceId)); err != nil {
		return nil, err
	}
	return api.DeleteGitHubReviewerApp204Response{}, nil
}

func (h *Handler) RegisterGitHubApp(ctx context.Context, req api.RegisterGitHubAppRequestObject) (api.RegisterGitHubAppResponseObject, error) {
	app, installURL, err := h.registerExistingApp(ctx, workspace.ID(req.WorkspaceId), github.PurposeImplementer, req.Body)
	if err != nil {
		return nil, err
	}
	return api.RegisterGitHubApp201JSONResponse(toAPIApp(app, installURL)), nil
}

func (h *Handler) RotateGitHubAppPrivateKey(ctx context.Context, req api.RotateGitHubAppPrivateKeyRequestObject) (api.RotateGitHubAppPrivateKeyResponseObject, error) {
	app, installURL, err := h.rotatePrivateKey(ctx, workspace.ID(req.WorkspaceId), github.PurposeImplementer, req.Body)
	if err != nil {
		return nil, err
	}
	return api.RotateGitHubAppPrivateKey200JSONResponse(toAPIApp(app, installURL)), nil
}

func (h *Handler) RegisterGitHubReviewerApp(ctx context.Context, req api.RegisterGitHubReviewerAppRequestObject) (api.RegisterGitHubReviewerAppResponseObject, error) {
	app, installURL, err := h.registerExistingApp(ctx, workspace.ID(req.WorkspaceId), github.PurposeReviewer, req.Body)
	if err != nil {
		return nil, err
	}
	return api.RegisterGitHubReviewerApp201JSONResponse(toAPIApp(app, installURL)), nil
}

func (h *Handler) RotateGitHubReviewerAppPrivateKey(ctx context.Context, req api.RotateGitHubReviewerAppPrivateKeyRequestObject) (api.RotateGitHubReviewerAppPrivateKeyResponseObject, error) {
	app, installURL, err := h.rotatePrivateKey(ctx, workspace.ID(req.WorkspaceId), github.PurposeReviewer, req.Body)
	if err != nil {
		return nil, err
	}
	return api.RotateGitHubReviewerAppPrivateKey200JSONResponse(toAPIApp(app, installURL)), nil
}

// registerExistingApp と rotatePrivateKey は、用途だけが違う 2 組の handler の共通部分。
func (h *Handler) registerExistingApp(ctx context.Context, ws workspace.ID, purpose github.AppPurpose, body *api.GitHubExistingAppInput) (github.App, string, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return github.App{}, "", err
	}
	return h.github.RegisterExistingApp(ctx, actor.ID, ws, purpose, appgithub.ExistingAppInput{AppID: body.AppId, PrivateKey: body.PrivateKey})
}

func (h *Handler) rotatePrivateKey(ctx context.Context, ws workspace.ID, purpose github.AppPurpose, body *api.GitHubPrivateKeyInput) (github.App, string, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return github.App{}, "", err
	}
	return h.github.RotatePrivateKey(ctx, actor.ID, ws, purpose, body.PrivateKey)
}

func toAPIReviewApp(a github.ReviewApp) api.GitHubReviewApp {
	return api.GitHubReviewApp{UserId: a.UserID, Slug: a.Slug}
}

func (h *Handler) AddGitHubReviewApp(ctx context.Context, req api.AddGitHubReviewAppRequestObject) (api.AddGitHubReviewAppResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.github.AddReviewApp(ctx, actor.ID, workspace.ID(req.WorkspaceId), req.Body.Slug)
	if err != nil {
		return nil, err
	}
	return api.AddGitHubReviewApp201JSONResponse(toAPIReviewApp(a)), nil
}

func (h *Handler) RemoveGitHubReviewApp(ctx context.Context, req api.RemoveGitHubReviewAppRequestObject) (api.RemoveGitHubReviewAppResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.github.RemoveReviewApp(ctx, actor.ID, workspace.ID(req.WorkspaceId), req.UserId); err != nil {
		return nil, err
	}
	return api.RemoveGitHubReviewApp204Response{}, nil
}

// toAPIPullRequest はプルリクエストを API の形にする。紐づいた他のタスクは載せない。
func toAPIPullRequest(v appgithub.PullRequestView) api.PullRequest {
	p := v.PullRequest
	state := api.PullRequestState(p.State)
	if p.State.IsOpen() && p.Draft {
		state = api.PullRequestStateDraft
	}
	return api.PullRequest{
		Id: uuid.UUID(p.ID), Repository: p.RepositoryName, Number: p.Number, Title: p.Title, Url: p.URL,
		State: state, Kind: api.PullRequestLinkKind(v.Kind), Review: api.PullRequestReview(p.Review), Ci: api.PullRequestCI(v.CI), UpdatedAt: p.UpdatedAt,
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
