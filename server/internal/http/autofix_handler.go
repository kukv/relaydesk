package httpapi

import (
	"context"

	"github.com/google/uuid"

	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// AutofixManager はプロジェクトの自動修正の設定の読み取りと変更。権限の確認は実装側が行う。
type AutofixManager interface {
	Get(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID) (appproject.AutofixView, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, p project.ID, in appproject.AutofixInput) (appproject.AutofixView, error)
}

func (h *Handler) GetAutofixSettings(ctx context.Context, req api.GetAutofixSettingsRequestObject) (api.GetAutofixSettingsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	v, err := h.autofix.Get(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	return api.GetAutofixSettings200JSONResponse(toAPIAutofixSettings(v)), nil
}

func (h *Handler) UpdateAutofixSettings(ctx context.Context, req api.UpdateAutofixSettingsRequestObject) (api.UpdateAutofixSettingsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	// 省いた ID はゼロ値のまま渡し、オンにするときは Service が無い参照として断る。
	in := appproject.AutofixInput{Enabled: req.Body.Enabled}
	if req.Body.WorkRepositoryId != nil {
		in.WorkRepo = project.WorkRepositoryID(*req.Body.WorkRepositoryId)
	}
	if req.Body.AgentId != nil {
		in.Agent = agent.ID(*req.Body.AgentId)
	}
	if req.Body.ContactUserId != nil {
		in.Contact = user.ID(*req.Body.ContactUserId)
	}
	v, err := h.autofix.Update(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), in)
	if err != nil {
		return nil, err
	}
	return api.UpdateAutofixSettings200JSONResponse(toAPIAutofixSettings(v)), nil
}

// toAPIAutofixSettings は設定を API の形にする。まだ選んでいない値(ゼロ値)と、一度もオンにしていない時刻は返さない。
func toAPIAutofixSettings(v appproject.AutofixView) api.AutofixSettings {
	s := v.Settings
	out := api.AutofixSettings{
		Enabled:   s.IsEnabled(),
		CanManage: v.CanManage,
		Warnings:  make([]api.AutofixWarning, 0, len(v.Warnings)),
	}
	for _, w := range v.Warnings {
		out.Warnings = append(out.Warnings, api.AutofixWarning(w))
	}
	if s.WorkRepo != (project.WorkRepositoryID{}) {
		id := uuid.UUID(s.WorkRepo)
		out.WorkRepositoryId = &id
	}
	if s.Agent != (agent.ID{}) {
		id := uuid.UUID(s.Agent)
		out.AgentId = &id
	}
	if s.Contact != (user.ID{}) {
		id := uuid.UUID(s.Contact)
		out.ContactUserId = &id
	}
	if !s.EnabledAt.IsZero() {
		at := s.EnabledAt
		out.EnabledAt = &at
	}
	return out
}
