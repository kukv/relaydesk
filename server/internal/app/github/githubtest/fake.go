// Package githubtest は GitHub 連携のユースケースのテストで使うインメモリのフェイクを提供する。
package githubtest

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repo は appgithub.Repository のインメモリ実装。intent とインストールのメソッドだけを持ち、それ以外を呼ぶと
// 埋め込んだ nil の interface で panic する(使うテストが足す)。トランザクションは持たない。
type Repo struct {
	appgithub.Repository

	intents       map[uuid.UUID]appgithub.Intent
	installations map[github.InstallationID]github.Installation
	repos         map[github.InstallationID][]github.Repository
	projectRepos  map[uuid.UUID][]appgithub.ProjectRepository
}

func NewRepo() *Repo {
	return &Repo{
		intents:       map[uuid.UUID]appgithub.Intent{},
		installations: map[github.InstallationID]github.Installation{},
		repos:         map[github.InstallationID][]github.Repository{},
		projectRepos:  map[uuid.UUID][]appgithub.ProjectRepository{},
	}
}

// Intents はすべての intent を返す。
func (f *Repo) Intents() []appgithub.Intent {
	out := []appgithub.Intent{}
	for _, i := range f.intents {
		out = append(out, i)
	}
	return out
}

// Repositories はインストール id のリポジトリを返す。
func (f *Repo) Repositories(id github.InstallationID) []github.Repository {
	return slices.Clone(f.repos[id])
}

func (f *Repo) CreateIntent(_ context.Context, i appgithub.Intent) error {
	i.Verified = slices.Clone(i.Verified)
	f.intents[i.ID] = i
	return nil
}

func (f *Repo) LatestIntent(_ context.Context, u user.ID, now time.Time) (appgithub.Intent, error) {
	var latest appgithub.Intent
	found := false
	for _, i := range f.intents {
		if i.User == u && i.ExpiresAt.After(now) && (!found || i.ExpiresAt.After(latest.ExpiresAt)) {
			latest, found = i, true
		}
	}
	if !found {
		return appgithub.Intent{}, fmt.Errorf("%w: install intent", domain.ErrNotFound)
	}
	latest.Verified = slices.Clone(latest.Verified)
	return latest, nil
}

func (f *Repo) SetVerified(_ context.Context, id uuid.UUID, ins []github.Installation) error {
	i, ok := f.intents[id]
	if !ok {
		return fmt.Errorf("%w: install intent", domain.ErrNotFound)
	}
	i.Verified = slices.Clone(ins)
	f.intents[id] = i
	return nil
}

func (f *Repo) TakeIntent(_ context.Context, id uuid.UUID) error {
	if _, ok := f.intents[id]; !ok {
		return fmt.Errorf("%w: install intent", domain.ErrNotFound)
	}
	delete(f.intents, id)
	return nil
}

func (f *Repo) InstallationWorkspaces(_ context.Context, ids []github.InstallationID) (map[github.InstallationID]workspace.ID, error) {
	out := map[github.InstallationID]workspace.ID{}
	for _, id := range ids {
		if in, ok := f.installations[id]; ok {
			out[id] = in.WorkspaceID
		}
	}
	return out, nil
}

func (f *Repo) BindInstallation(_ context.Context, in github.Installation, repos []github.Repository) error {
	if cur, ok := f.installations[in.ID]; ok && cur.WorkspaceID != in.WorkspaceID {
		return fmt.Errorf("%w: installation is bound to another workspace", domain.ErrConflict)
	}
	f.installations[in.ID] = in
	rs := make([]github.Repository, 0, len(repos))
	for _, r := range repos {
		r.WorkspaceID, r.Installation = in.WorkspaceID, in.ID
		rs = append(rs, r)
	}
	f.repos[in.ID] = rs
	return nil
}

func (f *Repo) Installations(_ context.Context, ws access.WorkspaceScope) ([]appgithub.InstallationView, error) {
	out := []appgithub.InstallationView{}
	for _, in := range f.installations {
		if in.WorkspaceID == workspace.ID(ws.WorkspaceID()) {
			out = append(out, appgithub.InstallationView{Installation: in, RepositoryCount: len(f.repos[in.ID])})
		}
	}
	slices.SortFunc(out, func(a, b appgithub.InstallationView) int {
		return cmp.Or(cmp.Compare(a.Installation.Account, b.Installation.Account), cmp.Compare(a.Installation.ID, b.Installation.ID))
	})
	return out, nil
}

func (f *Repo) WorkspaceRepositories(_ context.Context, ws access.WorkspaceScope) ([]github.Repository, error) {
	out := []github.Repository{}
	for _, rs := range f.repos {
		for _, r := range rs {
			if r.WorkspaceID == workspace.ID(ws.WorkspaceID()) {
				out = append(out, r)
			}
		}
	}
	slices.SortFunc(out, func(a, b github.Repository) int {
		return cmp.Or(cmp.Compare(a.FullName, b.FullName), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (f *Repo) ProjectRepositories(_ context.Context, ps access.ProjectScope) ([]appgithub.ProjectRepository, error) {
	out := slices.Clone(f.projectRepos[ps.ProjectID()])
	slices.SortFunc(out, func(a, b appgithub.ProjectRepository) int {
		return cmp.Or(cmp.Compare(a.Repository.FullName, b.Repository.FullName), cmp.Compare(a.Repository.ID, b.Repository.ID))
	})
	return out, nil
}

func (f *Repo) SetProjectRepositories(_ context.Context, ps access.ProjectScope, rs []appgithub.ProjectRepository) error {
	f.projectRepos[ps.ProjectID()] = slices.Clone(rs)
	return nil
}

// API は appgithub.API のフェイク。Code と違う code の交換は、本物と同じく ErrValidation。UserInstallations は
// 換えたトークンにだけ User を返す。
// InTx を渡すと、呼ばれたときにトランザクションの中だったかを CalledInTx に残す。
type API struct {
	Code          string
	User          []github.Installation
	Installs      map[github.InstallationID]github.Installation
	Repos         map[github.InstallationID][]github.Repository
	RepositoryErr error
	InTx          func(context.Context) bool

	mu         sync.Mutex
	Exchanges  int
	Calls      int
	CalledInTx bool
}

const userToken = "user-token"

func (a *API) called(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Calls++
	if a.InTx != nil && a.InTx(ctx) {
		a.CalledInTx = true
	}
}

func (a *API) ExchangeCode(ctx context.Context, code string) (string, error) {
	a.called(ctx)
	a.mu.Lock()
	a.Exchanges++
	a.mu.Unlock()
	if code != a.Code {
		return "", fmt.Errorf("%w: invalid or expired oauth code (bad_verification_code)", domain.ErrValidation)
	}
	return userToken, nil
}

func (a *API) UserInstallations(ctx context.Context, token string) ([]github.Installation, error) {
	a.called(ctx)
	if token != userToken {
		return nil, fmt.Errorf("list user installations: bad token")
	}
	return slices.Clone(a.User), nil
}

func (a *API) Installation(ctx context.Context, id int64) (github.Installation, error) {
	a.called(ctx)
	in, ok := a.Installs[github.InstallationID(id)]
	if !ok {
		return github.Installation{}, fmt.Errorf("%w: get installation", domain.ErrNotFound)
	}
	return in, nil
}

func (a *API) InstallationRepositories(ctx context.Context, installation int64) ([]github.Repository, error) {
	a.called(ctx)
	if a.RepositoryErr != nil {
		return nil, a.RepositoryErr
	}
	return slices.Clone(a.Repos[github.InstallationID(installation)]), nil
}

func (a *API) PullRequest(ctx context.Context, _ int64, _ github.Repository, _ int) (github.PullRequestObservation, error) {
	a.called(ctx)
	return github.PullRequestObservation{}, fmt.Errorf("%w: pull request", domain.ErrNotFound)
}

func (a *API) RecentPullRequests(ctx context.Context, _ int64, _ github.Repository) ([]github.PullRequestObservation, error) {
	a.called(ctx)
	return nil, nil
}

func (a *API) Reviews(ctx context.Context, _ int64, _ github.Repository, _ int) ([]github.ReviewObservation, error) {
	a.called(ctx)
	return nil, nil
}

func (a *API) Checks(ctx context.Context, _ int64, _ github.Repository, _ string) ([]github.CheckObservation, error) {
	a.called(ctx)
	return nil, nil
}

var (
	_ appgithub.Repository = (*Repo)(nil)
	_ appgithub.API        = (*API)(nil)
)
