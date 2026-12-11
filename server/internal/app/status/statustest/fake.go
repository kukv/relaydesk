// Package statustest はステータスのユースケースのテストで使うインメモリのフェイクを提供する。
package statustest

import (
	"context"
	"fmt"
	"slices"

	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Statuses は appstatus.Repository のインメモリ実装。ワークスペースごとに並び順のスライスで持つ。
// トランザクションは持たないので、ロールバックを確かめるテストでは使わない。
type Statuses struct {
	byWS  map[workspace.ID][]status.Status
	inUse map[status.ID]bool
}

func NewStatuses() *Statuses {
	return &Statuses{byWS: map[workspace.ID][]status.Status{}, inUse: map[status.ID]bool{}}
}

// MarkInUse は id をタスクが使っていることにする(InUse が true を返す)。
func (f *Statuses) MarkInUse(id status.ID) { f.inUse[id] = true }

func (f *Statuses) LoadSet(_ context.Context, scope access.WorkspaceScope) (status.Set, error) {
	return status.Set{Statuses: slices.Clone(f.byWS[workspace.ID(scope.WorkspaceID())])}, nil
}

func (f *Statuses) LoadSetForUpdate(ctx context.Context, scope access.WorkspaceScope) (status.Set, error) {
	return f.LoadSet(ctx, scope)
}

func (f *Statuses) SaveSet(_ context.Context, scope access.WorkspaceScope, set status.Set) error {
	ws := workspace.ID(scope.WorkspaceID())
	for _, st := range set.Statuses {
		if st.WorkspaceID != ws {
			return fmt.Errorf("%w: status", domain.ErrNotFound)
		}
	}
	f.byWS[ws] = slices.Clone(set.Statuses)
	return nil
}

func (f *Statuses) InsertDefaults(_ context.Context, set status.Set) error {
	for _, st := range set.Statuses {
		f.byWS[st.WorkspaceID] = append(f.byWS[st.WorkspaceID], st)
	}
	return nil
}

func (f *Statuses) InUse(_ context.Context, _ access.WorkspaceScope, id status.ID) (bool, error) {
	return f.inUse[id], nil
}

func (f *Statuses) FindShared(_ context.Context, scope access.WorkspaceScope, id status.ID) (status.Status, error) {
	for _, st := range f.byWS[workspace.ID(scope.WorkspaceID())] {
		if st.ID == id {
			return st, nil
		}
	}
	return status.Status{}, fmt.Errorf("%w: unknown status", domain.ErrValidation)
}

var _ appstatus.Repository = (*Statuses)(nil)
