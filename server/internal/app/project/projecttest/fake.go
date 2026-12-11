// Package projecttest はプロジェクトのユースケースのテストで使うインメモリのフェイクを提供する。
package projecttest

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// TeamLister は行為者のチームを返す(teamtest.Teams が満たす)。List の可視性の判定に使う。
type TeamLister interface {
	ListByMember(ctx context.Context, scope access.WorkspaceScope, uid user.ID) ([]team.Team, error)
}

// Projects は appproject.Repository のインメモリ実装。作成順に並べて返す。List の可視性は domain の RoleFor で
// 判定する(本物は SQL の visibleProjectIDs)。トランザクションは持たないので、ロールバックを確かめるテストでは使わない。
type Projects struct {
	teams   TeamLister
	byID    map[project.ID]project.Project
	order   []project.ID
	numbers map[project.ID]int
}

func NewProjects(teams TeamLister) *Projects {
	return &Projects{teams: teams, byID: map[project.ID]project.Project{}, numbers: map[project.ID]int{}}
}

func (f *Projects) Create(_ context.Context, p project.Project) error {
	if _, ok := f.byID[p.ID]; ok || f.keyTaken(p) {
		return fmt.Errorf("%w: project already exists", domain.ErrConflict)
	}
	f.byID[p.ID] = clone(p)
	f.order = append(f.order, p.ID)
	f.numbers[p.ID] = 1
	return nil
}

func (f *Projects) Find(_ context.Context, scope access.WorkspaceScope, id project.ID) (project.Project, error) {
	p, ok := f.byID[id]
	if !ok || uuid.UUID(p.WorkspaceID) != scope.WorkspaceID() {
		return project.Project{}, fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	return clone(p), nil
}

func (f *Projects) FindForUpdate(ctx context.Context, ps access.ProjectScope) (project.Project, error) {
	return f.Find(ctx, ps.Workspace(), project.ID(ps.ProjectID()))
}

func (f *Projects) Save(ctx context.Context, ps access.ProjectScope, p project.Project) error {
	if p.ID != project.ID(ps.ProjectID()) {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	if _, err := f.FindForUpdate(ctx, ps); err != nil {
		return err
	}
	f.byID[p.ID] = clone(p)
	return nil
}

func (f *Projects) List(ctx context.Context, scope access.WorkspaceScope) ([]project.Project, error) {
	ts, err := f.teams.ListByMember(ctx, scope, user.ID(scope.Principal().ID))
	if err != nil {
		return nil, err
	}
	myTeams := make([]team.ID, 0, len(ts))
	for _, t := range ts {
		myTeams = append(myTeams, t.ID)
	}
	out := []project.Project{}
	for _, id := range f.order {
		p := f.byID[id]
		if _, ok := p.RoleFor(scope, myTeams); ok {
			p = clone(p)
			p.Context = project.Context{}
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *Projects) OwnedBy(_ context.Context, ws workspace.ID, uid user.ID) (bool, error) {
	for _, p := range f.byID {
		if p.WorkspaceID == ws && p.Owner == uid {
			return true, nil
		}
	}
	return false, nil
}

func (f *Projects) RemoveUserParticipant(_ context.Context, ws workspace.ID, uid user.ID) error {
	f.removeParticipant(ws, project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(uid)})
	return nil
}

func (f *Projects) RemoveTeamParticipant(_ context.Context, ws workspace.ID, id team.ID) error {
	f.removeParticipant(ws, project.Participant{Kind: project.ParticipantTeam, ID: uuid.UUID(id)})
	return nil
}

func (f *Projects) NextTaskNumber(ctx context.Context, ps access.ProjectScope) (int, error) {
	if _, err := f.FindForUpdate(ctx, ps); err != nil {
		return 0, err
	}
	id := project.ID(ps.ProjectID())
	n := f.numbers[id]
	f.numbers[id] = n + 1
	return n, nil
}

func (f *Projects) removeParticipant(ws workspace.ID, x project.Participant) {
	for id, p := range f.byID {
		if p.WorkspaceID == ws {
			p.Participants = slices.DeleteFunc(slices.Clone(p.Participants), func(y project.Participant) bool { return y == x })
			f.byID[id] = p
		}
	}
}

func (f *Projects) keyTaken(p project.Project) bool {
	for _, o := range f.byID {
		if o.WorkspaceID == p.WorkspaceID && o.Key == p.Key {
			return true
		}
	}
	return false
}

// clone は Participants を共有しないコピーを返す。
func clone(p project.Project) project.Project {
	p.Participants = slices.Clone(p.Participants)
	return p
}

var _ appproject.Repository = (*Projects)(nil)
