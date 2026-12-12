// Package propertytest はカスタムプロパティのユースケースのテストで使うインメモリのフェイクを提供する。
package propertytest

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
)

// Properties は appproperty.Repository のインメモリ実装。トランザクションとロックは持たないので、ロールバックや
// 同時実行を確かめるテストでは使わない。
type Properties struct {
	defs     []property.Definition
	selected map[project.ID][]property.ID
}

func NewProperties() *Properties {
	return &Properties{selected: map[project.ID][]property.ID{}}
}

func (f *Properties) Create(_ context.Context, d property.Definition) (property.Definition, error) {
	if f.nameTaken(d) {
		return property.Definition{}, fmt.Errorf("%w: property name already used", domain.ErrConflict)
	}
	d.Position = 0
	for _, x := range f.defs {
		if sameGroup(x, d) && x.Position >= d.Position {
			d.Position = x.Position + 1
		}
	}
	f.defs = append(f.defs, d)
	return d, nil
}

func (f *Properties) FindSharedForUpdate(_ context.Context, scope access.WorkspaceScope, id property.ID) (property.Definition, error) {
	for _, d := range f.shared(scope) {
		if d.ID == id {
			return d, nil
		}
	}
	return property.Definition{}, fmt.Errorf("%w: property", domain.ErrNotFound)
}

func (f *Properties) FindProjectForUpdate(_ context.Context, ps access.ProjectScope, id property.ID) (property.Definition, error) {
	for _, d := range f.projectOnly(ps) {
		if d.ID == id {
			return d, nil
		}
	}
	return property.Definition{}, fmt.Errorf("%w: property", domain.ErrNotFound)
}

func (f *Properties) Save(_ context.Context, scope access.WorkspaceScope, d property.Definition) error {
	i := slices.IndexFunc(f.defs, func(x property.Definition) bool {
		return x.ID == d.ID && uuid.UUID(x.WorkspaceID) == scope.WorkspaceID()
	})
	if i < 0 {
		return fmt.Errorf("%w: property", domain.ErrNotFound)
	}
	if f.nameTaken(d) {
		return fmt.Errorf("%w: property name already used", domain.ErrConflict)
	}
	f.defs[i] = d
	return nil
}

func (f *Properties) ListShared(_ context.Context, scope access.WorkspaceScope) ([]property.Definition, error) {
	return f.shared(scope), nil
}

func (f *Properties) ListSharedForUpdate(_ context.Context, scope access.WorkspaceScope) ([]property.Definition, error) {
	return f.shared(scope), nil
}

func (f *Properties) ListProjectForUpdate(_ context.Context, ps access.ProjectScope) ([]property.Definition, error) {
	return f.projectOnly(ps), nil
}

func (f *Properties) ListForProject(_ context.Context, ps access.ProjectScope) ([]appproperty.ProjectProperty, error) {
	sel := f.selected[project.ID(ps.ProjectID())]
	out := []appproperty.ProjectProperty{}
	for _, d := range f.shared(ps.Workspace()) {
		out = append(out, appproperty.ProjectProperty{Definition: d, Selected: slices.Contains(sel, d.ID)})
	}
	for _, d := range f.projectOnly(ps) {
		out = append(out, appproperty.ProjectProperty{Definition: d})
	}
	return out, nil
}

func (f *Properties) FindSharedDefinitions(_ context.Context, scope access.WorkspaceScope, ids []property.ID) ([]property.Definition, error) {
	out := []property.Definition{}
	for _, id := range ids {
		i := slices.IndexFunc(f.shared(scope), func(d property.Definition) bool { return d.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("%w: unknown property", domain.ErrValidation)
		}
		out = append(out, f.shared(scope)[i])
	}
	return out, nil
}

func (f *Properties) SaveSelection(_ context.Context, ps access.ProjectScope, ids []property.ID) error {
	f.selected[project.ID(ps.ProjectID())] = slices.Clone(ids)
	return nil
}

func (f *Properties) Selected(_ context.Context, ps access.ProjectScope) ([]property.ID, error) {
	out := slices.Clone(f.selected[project.ID(ps.ProjectID())])
	if out == nil {
		out = []property.ID{}
	}
	return out, nil
}

func (f *Properties) FindSharedMany(ctx context.Context, ps access.ProjectScope, ids []property.ID) ([]property.Definition, error) {
	defs, err := f.FindSharedManyForClone(ctx, ps, ids)
	if err != nil {
		return nil, err
	}
	sel, _ := f.Selected(ctx, ps)
	for _, d := range defs {
		if !d.UsableIn(project.ID(ps.ProjectID()), slices.Contains(sel, d.ID)) {
			return nil, fmt.Errorf("%w: unknown property", domain.ErrValidation)
		}
	}
	return defs, nil
}

// FindSharedManyForClone は使えるかを確かめない FindSharedMany。無い・別のワークスペース・別のプロジェクトの専用の
// 定義は ErrValidation(unknown property)。
func (f *Properties) FindSharedManyForClone(_ context.Context, ps access.ProjectScope, ids []property.ID) ([]property.Definition, error) {
	out := []property.Definition{}
	for _, id := range ids {
		i := slices.IndexFunc(f.defs, func(d property.Definition) bool {
			return d.ID == id && uuid.UUID(d.WorkspaceID) == ps.Workspace().WorkspaceID() &&
				(!d.ProjectOnly || uuid.UUID(d.ProjectID) == ps.ProjectID())
		})
		if i < 0 {
			return nil, fmt.Errorf("%w: unknown property", domain.ErrValidation)
		}
		out = append(out, f.defs[i])
	}
	return out, nil
}

// shared はスコープのワークスペースの共通の定義を並び順に返す。
func (f *Properties) shared(scope access.WorkspaceScope) []property.Definition {
	return f.filter(func(d property.Definition) bool {
		return !d.ProjectOnly && uuid.UUID(d.WorkspaceID) == scope.WorkspaceID()
	})
}

// projectOnly はスコープのプロジェクトの専用の定義を並び順に返す。
func (f *Properties) projectOnly(ps access.ProjectScope) []property.Definition {
	return f.filter(func(d property.Definition) bool {
		return d.ProjectOnly && uuid.UUID(d.ProjectID) == ps.ProjectID() && uuid.UUID(d.WorkspaceID) == ps.Workspace().WorkspaceID()
	})
}

func (f *Properties) filter(keep func(property.Definition) bool) []property.Definition {
	out := []property.Definition{}
	for _, d := range f.defs {
		if keep(d) {
			out = append(out, d)
		}
	}
	slices.SortStableFunc(out, func(a, b property.Definition) int { return a.Position - b.Position })
	return out
}

func (f *Properties) nameTaken(d property.Definition) bool {
	return slices.ContainsFunc(f.defs, func(x property.Definition) bool {
		return x.ID != d.ID && sameGroup(x, d) && x.Name == d.Name
	})
}

// sameGroup は a と b が名前の一意性と並び順を共有する範囲(同じワークスペースの共通の定義どうし、同じプロジェクトの
// 専用の定義どうし)にあるかを返す。
func sameGroup(a, b property.Definition) bool {
	return a.WorkspaceID == b.WorkspaceID && a.ProjectOnly == b.ProjectOnly && a.ProjectID == b.ProjectID
}

var _ appproperty.Repository = (*Properties)(nil)
