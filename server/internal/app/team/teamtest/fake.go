// Package teamtest はチームのユースケースのテストで使うインメモリのフェイクを提供する。
package teamtest

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Teams は appteam.Repository のインメモリ実装。作成順に並べて返す。表示名は保存したままの値を返す。
// トランザクションは持たないので、ロールバックを確かめるテストでは使わない。
type Teams struct {
	byID  map[team.ID]team.Team
	order []team.ID
}

func NewTeams() *Teams {
	return &Teams{byID: map[team.ID]team.Team{}}
}

func (f *Teams) Create(_ context.Context, t team.Team) error {
	if _, ok := f.byID[t.ID]; ok || f.nameTaken(t) {
		return fmt.Errorf("%w: team already exists", domain.ErrConflict)
	}
	f.byID[t.ID] = clone(t)
	f.order = append(f.order, t.ID)
	return nil
}

func (f *Teams) Find(_ context.Context, scope access.WorkspaceScope, id team.ID) (team.Team, error) {
	t, ok := f.byID[id]
	if !ok || uuid.UUID(t.WorkspaceID) != scope.WorkspaceID() {
		return team.Team{}, fmt.Errorf("%w: team", domain.ErrNotFound)
	}
	return clone(t), nil
}

func (f *Teams) FindForUpdate(ctx context.Context, scope access.WorkspaceScope, id team.ID) (team.Team, error) {
	return f.Find(ctx, scope, id)
}

func (f *Teams) Save(ctx context.Context, scope access.WorkspaceScope, t team.Team) error {
	if _, err := f.Find(ctx, scope, t.ID); err != nil {
		return err
	}
	if f.nameTaken(t) {
		return fmt.Errorf("%w: team name already used", domain.ErrConflict)
	}
	f.byID[t.ID] = clone(t)
	return nil
}

func (f *Teams) Delete(ctx context.Context, scope access.WorkspaceScope, id team.ID) error {
	if _, err := f.Find(ctx, scope, id); err != nil {
		return err
	}
	delete(f.byID, id)
	f.order = slices.DeleteFunc(f.order, func(x team.ID) bool { return x == id })
	return nil
}

func (f *Teams) List(_ context.Context, scope access.WorkspaceScope) ([]team.Team, error) {
	return f.filter(func(t team.Team) bool { return uuid.UUID(t.WorkspaceID) == scope.WorkspaceID() }), nil
}

// FindSharedMany は本物と同じく重複を除いて ID 昇順に返し、1 つでも無ければ ErrValidation を返す。
func (f *Teams) FindSharedMany(ctx context.Context, scope access.WorkspaceScope, ids []team.ID) ([]team.Team, error) {
	sorted := slices.Clone(ids)
	slices.SortFunc(sorted, func(a, b team.ID) int { return slices.Compare(a[:], b[:]) })
	sorted = slices.Compact(sorted)
	out := make([]team.Team, 0, len(sorted))
	for _, id := range sorted {
		t, err := f.Find(ctx, scope, id)
		if err != nil {
			return nil, fmt.Errorf("%w: unknown team", domain.ErrValidation)
		}
		out = append(out, t)
	}
	return out, nil
}

func (f *Teams) ListByMember(_ context.Context, scope access.WorkspaceScope, uid user.ID) ([]team.Team, error) {
	return f.filter(func(t team.Team) bool {
		return uuid.UUID(t.WorkspaceID) == scope.WorkspaceID() && hasMember(t, uid)
	}), nil
}

func (f *Teams) RemoveUserFromAll(_ context.Context, ws workspace.ID, uid user.ID) error {
	for id, t := range f.byID {
		if t.WorkspaceID == ws {
			t.Members = slices.DeleteFunc(slices.Clone(t.Members), func(m team.Member) bool { return m.UserID == uid })
			f.byID[id] = t
		}
	}
	return nil
}

func (f *Teams) filter(keep func(team.Team) bool) []team.Team {
	out := []team.Team{}
	for _, id := range f.order {
		if t := f.byID[id]; keep(t) {
			out = append(out, clone(t))
		}
	}
	return out
}

func (f *Teams) nameTaken(t team.Team) bool {
	for _, o := range f.byID {
		if o.ID != t.ID && o.WorkspaceID == t.WorkspaceID && o.Name == t.Name {
			return true
		}
	}
	return false
}

func hasMember(t team.Team, uid user.ID) bool {
	return slices.ContainsFunc(t.Members, func(m team.Member) bool { return m.UserID == uid })
}

// clone は Members を共有しないコピーを返す。
func clone(t team.Team) team.Team {
	t.Members = slices.Clone(t.Members)
	return t
}

var _ appteam.Repository = (*Teams)(nil)
