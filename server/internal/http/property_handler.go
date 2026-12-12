package httpapi

import (
	"context"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// PropertyManager はカスタムプロパティの定義と、プロジェクトでの選択のユースケース。メンバーでない人の操作と、
// 見られないプロジェクト・範囲の外の定義の操作は実装側が ErrNotFound にする。
type PropertyManager interface {
	ListShared(ctx context.Context, actor user.ID, ws workspace.ID) ([]property.Definition, error)
	CreateShared(ctx context.Context, actor user.ID, ws workspace.ID, name property.Name, typ property.Type, options []property.OptionInput) (property.Definition, error)
	UpdateShared(ctx context.Context, actor user.ID, ws workspace.ID, id property.ID, name property.Name, options []property.OptionInput, archived bool) (property.Definition, error)
	ReorderShared(ctx context.Context, actor user.ID, ws workspace.ID, ids []property.ID) ([]property.Definition, error)
	ListForProject(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) ([]appproperty.ProjectProperty, error)
	CreateForProject(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, name property.Name, typ property.Type, options []property.OptionInput) (property.Definition, error)
	UpdateInProject(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, pid property.ID, name property.Name, options []property.OptionInput, archived bool) (property.Definition, error)
	SetSelection(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, ids []property.ID) ([]appproperty.ProjectProperty, error)
	ReorderInProject(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, ids []property.ID) ([]appproperty.ProjectProperty, error)
}

func (h *Handler) ListProperties(ctx context.Context, req api.ListPropertiesRequestObject) (api.ListPropertiesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.properties.ListShared(ctx, actor.ID, workspace.ID(req.WorkspaceId))
	if err != nil {
		return nil, err
	}
	return api.ListProperties200JSONResponse(toAPIProperties(list)), nil
}

func (h *Handler) CreateProperty(ctx context.Context, req api.CreatePropertyRequestObject) (api.CreatePropertyResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, typ, opts, err := parsePropertyCreate(*req.Body)
	if err != nil {
		return nil, err
	}
	d, err := h.properties.CreateShared(ctx, actor.ID, workspace.ID(req.WorkspaceId), name, typ, opts)
	if err != nil {
		return nil, err
	}
	return api.CreateProperty201JSONResponse(toAPIProperty(d)), nil
}

func (h *Handler) UpdateProperty(ctx context.Context, req api.UpdatePropertyRequestObject) (api.UpdatePropertyResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, opts, err := parsePropertyUpdate(*req.Body)
	if err != nil {
		return nil, err
	}
	d, err := h.properties.UpdateShared(ctx, actor.ID, workspace.ID(req.WorkspaceId), property.ID(req.PropertyId), name, opts, req.Body.Archived)
	if err != nil {
		return nil, err
	}
	return api.UpdateProperty200JSONResponse(toAPIProperty(d)), nil
}

func (h *Handler) ReorderProperties(ctx context.Context, req api.ReorderPropertiesRequestObject) (api.ReorderPropertiesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.properties.ReorderShared(ctx, actor.ID, workspace.ID(req.WorkspaceId), toPropertyIDs(req.Body.Ids))
	if err != nil {
		return nil, err
	}
	return api.ReorderProperties200JSONResponse(toAPIProperties(list)), nil
}

func (h *Handler) ListProjectProperties(ctx context.Context, req api.ListProjectPropertiesRequestObject) (api.ListProjectPropertiesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.properties.ListForProject(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId))
	if err != nil {
		return nil, err
	}
	return api.ListProjectProperties200JSONResponse(toAPIProjectProperties(list)), nil
}

func (h *Handler) CreateProjectProperty(ctx context.Context, req api.CreateProjectPropertyRequestObject) (api.CreateProjectPropertyResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, typ, opts, err := parsePropertyCreate(*req.Body)
	if err != nil {
		return nil, err
	}
	d, err := h.properties.CreateForProject(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), name, typ, opts)
	if err != nil {
		return nil, err
	}
	return api.CreateProjectProperty201JSONResponse(toAPIProperty(d)), nil
}

func (h *Handler) UpdateProjectProperty(ctx context.Context, req api.UpdateProjectPropertyRequestObject) (api.UpdateProjectPropertyResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	name, opts, err := parsePropertyUpdate(*req.Body)
	if err != nil {
		return nil, err
	}
	d, err := h.properties.UpdateInProject(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId),
		property.ID(req.PropertyId), name, opts, req.Body.Archived)
	if err != nil {
		return nil, err
	}
	return api.UpdateProjectProperty200JSONResponse(toAPIProperty(d)), nil
}

func (h *Handler) ReorderProjectProperties(ctx context.Context, req api.ReorderProjectPropertiesRequestObject) (api.ReorderProjectPropertiesResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.properties.ReorderInProject(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), toPropertyIDs(req.Body.Ids))
	if err != nil {
		return nil, err
	}
	return api.ReorderProjectProperties200JSONResponse(toAPIProjectProperties(list)), nil
}

func (h *Handler) PutProjectPropertySelection(ctx context.Context, req api.PutProjectPropertySelectionRequestObject) (api.PutProjectPropertySelectionResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.properties.SetSelection(ctx, actor.ID, workspace.ID(req.WorkspaceId), project.ID(req.ProjectId), toPropertyIDs(req.Body.Ids))
	if err != nil {
		return nil, err
	}
	return api.PutProjectPropertySelection200JSONResponse(toAPIProjectProperties(list)), nil
}

func parsePropertyCreate(body api.PropertyCreateInput) (property.Name, property.Type, []property.OptionInput, error) {
	name, err := property.NewName(body.Name)
	if err != nil {
		return property.Name{}, "", nil, err
	}
	typ, err := property.ParseType(string(body.Type))
	if err != nil {
		return property.Name{}, "", nil, err
	}
	opts, err := parseOptionInputs(body.Options)
	if err != nil {
		return property.Name{}, "", nil, err
	}
	return name, typ, opts, nil
}

func parsePropertyUpdate(body api.PropertyUpdateInput) (property.Name, []property.OptionInput, error) {
	name, err := property.NewName(body.Name)
	if err != nil {
		return property.Name{}, nil, err
	}
	opts, err := parseOptionInputs(body.Options)
	if err != nil {
		return property.Name{}, nil, err
	}
	return name, opts, nil
}

// parseOptionInputs は選択肢の入力を値オブジェクトにする。省略は空。
func parseOptionInputs(raw *[]api.PropertyOptionInput) ([]property.OptionInput, error) {
	if raw == nil {
		return nil, nil
	}
	out := make([]property.OptionInput, 0, len(*raw))
	for _, o := range *raw {
		name, err := property.NewName(o.Name)
		if err != nil {
			return nil, err
		}
		c, err := color.New(o.Color)
		if err != nil {
			return nil, err
		}
		in := property.OptionInput{Name: name, Color: c, Archived: o.Archived != nil && *o.Archived}
		if o.Id != nil {
			in.ID, in.HasID = property.OptionID(*o.Id), true
		}
		out = append(out, in)
	}
	return out, nil
}

func toPropertyIDs(raw []openapi_types.UUID) []property.ID {
	out := make([]property.ID, 0, len(raw))
	for _, id := range raw {
		out = append(out, property.ID(id))
	}
	return out
}

func toAPIProperty(d property.Definition) api.Property {
	opts := make([]api.PropertyOption, 0, len(d.Options))
	for _, o := range d.Options {
		opts = append(opts, api.PropertyOption{Id: uuid.UUID(o.ID), Name: o.Name.String(), Color: o.Color.String(), Archived: o.Archived})
	}
	return api.Property{
		Id:          uuid.UUID(d.ID),
		Name:        d.Name.String(),
		Type:        api.PropertyType(d.Type),
		Options:     opts,
		Position:    d.Position,
		Archived:    d.Archived,
		ProjectOnly: d.ProjectOnly,
	}
}

func toAPIProperties(list []property.Definition) []api.Property {
	out := make([]api.Property, 0, len(list))
	for _, d := range list {
		out = append(out, toAPIProperty(d))
	}
	return out
}

func toAPIProjectProperties(list []appproperty.ProjectProperty) []api.ProjectProperty {
	out := make([]api.ProjectProperty, 0, len(list))
	for _, pp := range list {
		out = append(out, api.ProjectProperty{Property: toAPIProperty(pp.Definition), Selected: pp.Selected})
	}
	return out
}
