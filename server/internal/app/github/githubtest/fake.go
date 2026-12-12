// Package githubtest は GitHub 連携のユースケースのテストで使うインメモリのフェイクを提供する。
package githubtest

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repo は appgithub.Repository のインメモリ実装。intent・インストール・受信の箱のメソッドだけを持ち、それ以外を
// 呼ぶと埋め込んだ nil の interface で panic する(使うテストが足す)。
//
// Tx は、このフェイクの中身を fn の失敗で巻き戻すトランザクション。取り込みの書き込み(DeleteInstallation・
// AddRepositories・RemoveRepositories・MarkDeliveryProcessed)は Tx の中でなければ、MarkDeliveryFailed は
// Tx の外でなければエラーを返す(取り込みのトランザクションの境界を確かめるため)。
type Repo struct {
	appgithub.Repository

	intents       map[uuid.UUID]appgithub.Intent
	installations map[github.InstallationID]github.Installation
	repos         map[github.InstallationID][]github.Repository
	projectRepos  map[uuid.UUID][]appgithub.ProjectRepository
	deliveries    []DeliveryState

	// FailInstallation にあるインストールの取り込みの書き込みは、その値のエラーで失敗する。
	FailInstallation map[github.InstallationID]error
}

// DeliveryState は受信の箱の 1 行。
type DeliveryState struct {
	appgithub.Delivery
	NextAttemptAt, ProcessedAt, FailedAt time.Time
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

// Installation はインストール id を返す。
func (f *Repo) Installation(id github.InstallationID) (github.Installation, bool) {
	in, ok := f.installations[id]
	return in, ok
}

// ProjectRepositoriesOf はプロジェクト p に紐づけたリポジトリを返す。
func (f *Repo) ProjectRepositoriesOf(p uuid.UUID) []appgithub.ProjectRepository {
	return slices.Clone(f.projectRepos[p])
}

// Deliveries は受信の箱の行を受けた順に返す。
func (f *Repo) Deliveries() []DeliveryState {
	return slices.Clone(f.deliveries)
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

// Tx は fn がエラーを返したらこのフェイクの中身を呼び出し前に戻す app.TxRunner を返す。ネストした呼び出しは
// 外側に参加する。app.AfterCommit で登録した処理は、fn が成功したときだけ呼ぶ。
func (f *Repo) Tx() app.TxRunner { return repoTx{f: f} }

type repoTx struct{ f *Repo }

type txKey struct{}

func (t repoTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	if inTx(ctx) {
		return fn(ctx)
	}
	f := t.f
	installations, repos, projectRepos := maps.Clone(f.installations), maps.Clone(f.repos), maps.Clone(f.projectRepos)
	deliveries, intents := slices.Clone(f.deliveries), maps.Clone(f.intents)
	actx, runAfterCommit := app.WithAfterCommit(ctx)
	if err := fn(context.WithValue(actx, txKey{}, true)); err != nil {
		f.installations, f.repos, f.projectRepos = installations, repos, projectRepos
		f.deliveries, f.intents = deliveries, intents
		return err
	}
	runAfterCommit()
	return nil
}

func inTx(ctx context.Context) bool {
	in, _ := ctx.Value(txKey{}).(bool)
	return in
}

func requireTx(ctx context.Context, op string) error {
	if !inTx(ctx) {
		return fmt.Errorf("%s must be called inside a transaction", op)
	}
	return nil
}

func (f *Repo) DeleteInstallation(ctx context.Context, id github.InstallationID) error {
	if err := requireTx(ctx, "DeleteInstallation"); err != nil {
		return err
	}
	if err := f.FailInstallation[id]; err != nil {
		return err
	}
	f.unlinkProjects(f.repos[id])
	delete(f.installations, id)
	delete(f.repos, id)
	return nil
}

func (f *Repo) AddRepositories(ctx context.Context, id github.InstallationID, repos []github.Repository) error {
	if err := requireTx(ctx, "AddRepositories"); err != nil {
		return err
	}
	if err := f.FailInstallation[id]; err != nil {
		return err
	}
	in, ok := f.installations[id]
	if !ok {
		return fmt.Errorf("%w: installation", domain.ErrNotFound)
	}
	rs := slices.Clone(f.repos[id])
	for _, r := range repos {
		r.WorkspaceID, r.Installation = in.WorkspaceID, in.ID
		if i := slices.IndexFunc(rs, func(x github.Repository) bool { return x.ID == r.ID }); i >= 0 {
			rs[i] = r
		} else {
			rs = append(rs, r)
		}
	}
	f.repos[id] = rs
	return nil
}

func (f *Repo) RemoveRepositories(ctx context.Context, id github.InstallationID, ids []github.RepositoryID) error {
	if err := requireTx(ctx, "RemoveRepositories"); err != nil {
		return err
	}
	if err := f.FailInstallation[id]; err != nil {
		return err
	}
	var removed, kept []github.Repository
	for _, r := range f.repos[id] {
		if slices.Contains(ids, r.ID) {
			removed = append(removed, r)
		} else {
			kept = append(kept, r)
		}
	}
	if _, ok := f.repos[id]; ok {
		f.repos[id] = kept
	}
	f.unlinkProjects(removed)
	return nil
}

// unlinkProjects はリポジトリ rs のプロジェクトの紐づけを消す。
func (f *Repo) unlinkProjects(rs []github.Repository) {
	out := map[uuid.UUID][]appgithub.ProjectRepository{}
	for p, prs := range f.projectRepos {
		out[p] = slices.DeleteFunc(slices.Clone(prs), func(pr appgithub.ProjectRepository) bool {
			return slices.ContainsFunc(rs, func(r github.Repository) bool { return r.ID == pr.Repository.ID })
		})
	}
	f.projectRepos = out
}

func (f *Repo) InsertDelivery(_ context.Context, d appgithub.Delivery) (bool, error) {
	if slices.ContainsFunc(f.deliveries, func(x DeliveryState) bool { return x.ID == d.ID }) {
		return false, nil
	}
	f.deliveries = append(f.deliveries, DeliveryState{Delivery: d, NextAttemptAt: d.ReceivedAt})
	return true, nil
}

func (f *Repo) ReadyDeliveries(_ context.Context, now time.Time, limit int) ([]appgithub.Delivery, error) {
	out := []appgithub.Delivery{}
	for _, d := range f.deliveries {
		if len(out) == limit {
			break
		}
		if d.ProcessedAt.IsZero() && d.FailedAt.IsZero() && !d.NextAttemptAt.After(now) {
			out = append(out, d.Delivery)
		}
	}
	return out, nil
}

func (f *Repo) delivery(id string) (int, error) {
	i := slices.IndexFunc(f.deliveries, func(x DeliveryState) bool { return x.ID == id })
	if i < 0 {
		return 0, fmt.Errorf("delivery %s does not exist", id)
	}
	return i, nil
}

func (f *Repo) MarkDeliveryProcessed(ctx context.Context, id string, at time.Time) error {
	if err := requireTx(ctx, "MarkDeliveryProcessed"); err != nil {
		return err
	}
	i, err := f.delivery(id)
	if err != nil {
		return err
	}
	f.deliveries = slices.Clone(f.deliveries)
	f.deliveries[i].ProcessedAt = at
	return nil
}

func (f *Repo) MarkDeliveryFailed(ctx context.Context, id string, attempts int, next time.Time, final bool, at time.Time) error {
	if inTx(ctx) {
		return fmt.Errorf("MarkDeliveryFailed must be called outside the processing transaction")
	}
	i, err := f.delivery(id)
	if err != nil {
		return err
	}
	f.deliveries = slices.Clone(f.deliveries)
	f.deliveries[i].Attempts, f.deliveries[i].NextAttemptAt = attempts, next
	if final {
		f.deliveries[i].FailedAt = at
	}
	return nil
}

func (f *Repo) PurgeDeliveries(_ context.Context, before time.Time) (int64, error) {
	n := len(f.deliveries)
	f.deliveries = slices.DeleteFunc(slices.Clone(f.deliveries), func(d DeliveryState) bool {
		return (!d.ProcessedAt.IsZero() && d.ProcessedAt.Before(before)) || (!d.FailedAt.IsZero() && d.FailedAt.Before(before))
	})
	return int64(n - len(f.deliveries)), nil
}

func (f *Repo) PurgeChecks(context.Context, time.Time) (int64, error) { return 0, nil }

func (f *Repo) PurgeIntents(_ context.Context, now time.Time) (int64, error) {
	var n int64
	for id, i := range f.intents {
		if !i.ExpiresAt.After(now) {
			delete(f.intents, id)
			n++
		}
	}
	return n, nil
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
