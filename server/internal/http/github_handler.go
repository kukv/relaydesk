package httpapi

import (
	"context"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain/github"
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
	return api.GetGitHubIntegration200JSONResponse(out), nil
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
