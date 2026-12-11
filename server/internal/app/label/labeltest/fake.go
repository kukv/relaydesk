// Package labeltest はラベルのユースケースのテストで使うインメモリのフェイクを提供する。
package labeltest

import (
	"context"
	"fmt"
	"slices"
	"strings"

	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Labels は applabel.Repository のインメモリ実装。トランザクションは持たないので、ロールバックを確かめるテストでは使わない。
type Labels struct {
	byWS map[workspace.ID][]label.Label
}

func NewLabels() *Labels {
	return &Labels{byWS: map[workspace.ID][]label.Label{}}
}

func (f *Labels) Create(_ context.Context, l label.Label) error {
	if f.nameTaken(l.WorkspaceID, l.ID, l.Name) {
		return fmt.Errorf("%w: label name already used", domain.ErrConflict)
	}
	f.byWS[l.WorkspaceID] = append(f.byWS[l.WorkspaceID], l)
	return nil
}

func (f *Labels) FindForUpdate(_ context.Context, scope access.WorkspaceScope, id label.ID) (label.Label, error) {
	ws := workspace.ID(scope.WorkspaceID())
	if i := f.indexOf(ws, id); i >= 0 {
		return f.byWS[ws][i], nil
	}
	return label.Label{}, fmt.Errorf("%w: label", domain.ErrNotFound)
}

func (f *Labels) Save(_ context.Context, scope access.WorkspaceScope, l label.Label) error {
	ws := workspace.ID(scope.WorkspaceID())
	i := f.indexOf(ws, l.ID)
	if i < 0 {
		return fmt.Errorf("%w: label", domain.ErrNotFound)
	}
	if f.nameTaken(ws, l.ID, l.Name) {
		return fmt.Errorf("%w: label name already used", domain.ErrConflict)
	}
	f.byWS[ws][i] = l
	return nil
}

func (f *Labels) Delete(_ context.Context, scope access.WorkspaceScope, id label.ID) error {
	ws := workspace.ID(scope.WorkspaceID())
	i := f.indexOf(ws, id)
	if i < 0 {
		return fmt.Errorf("%w: label", domain.ErrNotFound)
	}
	f.byWS[ws] = slices.Delete(f.byWS[ws], i, i+1)
	return nil
}

func (f *Labels) List(_ context.Context, scope access.WorkspaceScope) ([]label.Label, error) {
	out := slices.Clone(f.byWS[workspace.ID(scope.WorkspaceID())])
	slices.SortFunc(out, func(a, b label.Label) int { return strings.Compare(a.Name.String(), b.Name.String()) })
	if out == nil {
		out = []label.Label{}
	}
	return out, nil
}

// FindSharedMany は本物と同じく重複を除いて ID 昇順に返し、1 つでも無ければ ErrValidation を返す。
func (f *Labels) FindSharedMany(_ context.Context, scope access.WorkspaceScope, ids []label.ID) ([]label.Label, error) {
	ws := workspace.ID(scope.WorkspaceID())
	out := make([]label.Label, 0, len(ids))
	for _, id := range ids {
		i := f.indexOf(ws, id)
		if i < 0 {
			return nil, fmt.Errorf("%w: unknown label", domain.ErrValidation)
		}
		if !slices.ContainsFunc(out, func(l label.Label) bool { return l.ID == id }) {
			out = append(out, f.byWS[ws][i])
		}
	}
	slices.SortFunc(out, func(a, b label.Label) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	return out, nil
}

func (f *Labels) indexOf(ws workspace.ID, id label.ID) int {
	return slices.IndexFunc(f.byWS[ws], func(l label.Label) bool { return l.ID == id })
}

func (f *Labels) nameTaken(ws workspace.ID, self label.ID, name label.Name) bool {
	return slices.ContainsFunc(f.byWS[ws], func(l label.Label) bool { return l.ID != self && l.Name == name })
}

var _ applabel.Repository = (*Labels)(nil)
