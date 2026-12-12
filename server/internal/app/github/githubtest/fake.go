// Package githubtest は GitHub 連携のユースケースのテストで使うインメモリのフェイクを提供する。
package githubtest

import (
	"bytes"
	"cmp"
	"context"
	"errors"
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
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repo は appgithub.Repository のインメモリ実装。intent・インストール・受信の箱・プルリクエストの取り込みの
// メソッドだけを持ち、それ以外を呼ぶと埋め込んだ nil の interface で panic する(使うテストが足す)。
//
// Tx は、このフェイクの中身を fn の失敗で巻き戻すトランザクション。取り込みの書き込み(DeleteInstallation・
// AddRepositories・RemoveRepositories・MarkDeliveryProcessed・SavePullRequest・SaveReviews・SaveCheck・Link)は
// Tx の中でなければ、MarkDeliveryFailed は Tx の外でなければエラーを返す(取り込みのトランザクションの境界を
// 確かめるため)。ロックは持たない。
type Repo struct {
	appgithub.Repository

	intents       map[uuid.UUID]appgithub.Intent
	installations map[github.InstallationID]github.Installation
	repos         map[github.InstallationID][]github.Repository
	projectRepos  map[uuid.UUID][]appgithub.ProjectRepository
	deliveries    []DeliveryState
	prs           map[github.PullRequestID]github.PullRequest
	reviews       map[github.PullRequestID]map[int64]github.ReviewObservation
	checks        map[checkKey]github.CheckObservation
	links         map[linkKey]activity.ActorKind
	unlinks       map[linkKey]bool
	taskProjects  map[task.ID]project.ID
	polled        map[github.RepositoryID]time.Time
	appIntents    map[uuid.UUID]appgithub.AppIntent
	apps          map[workspace.ID]StoredApp

	// SavePullRequestErr があれば、次の SavePullRequest はそのエラーで失敗する(1 回だけ)。
	SavePullRequestErr error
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
		prs:           map[github.PullRequestID]github.PullRequest{},
		reviews:       map[github.PullRequestID]map[int64]github.ReviewObservation{},
		checks:        map[checkKey]github.CheckObservation{},
		links:         map[linkKey]activity.ActorKind{},
		unlinks:       map[linkKey]bool{},
		taskProjects:  map[task.ID]project.ID{},
		polled:        map[github.RepositoryID]time.Time{},
		appIntents:    map[uuid.UUID]appgithub.AppIntent{},
		apps:          map[workspace.ID]StoredApp{},
	}
}

type checkKey struct {
	repo     github.RepositoryID
	sha, key string
}

type linkKey struct {
	task task.ID
	pr   github.PullRequestID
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

// SetProjectRepositories は実装と同じく、どのプロジェクトにも紐づかなくなったリポジトリの前回のポーリングの時刻を消す。
func (f *Repo) SetProjectRepositories(_ context.Context, ps access.ProjectScope, rs []appgithub.ProjectRepository) error {
	f.projectRepos[ps.ProjectID()] = slices.Clone(rs)
	bound := map[github.RepositoryID]bool{}
	for _, prs := range f.projectRepos {
		for _, pr := range prs {
			bound[pr.Repository.ID] = true
		}
	}
	for id := range f.polled {
		if !bound[id] {
			delete(f.polled, id)
		}
	}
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
	// 内側の map は書き換えずに置き換えるので、外側の複製で巻き戻せる。
	prs, reviews, checks := maps.Clone(f.prs), maps.Clone(f.reviews), maps.Clone(f.checks)
	links, unlinks := maps.Clone(f.links), maps.Clone(f.unlinks)
	appIntents, apps := maps.Clone(f.appIntents), maps.Clone(f.apps)
	actx, runAfterCommit := app.WithAfterCommit(ctx)
	if err := fn(context.WithValue(actx, txKey{}, true)); err != nil {
		f.installations, f.repos, f.projectRepos = installations, repos, projectRepos
		f.deliveries, f.intents = deliveries, intents
		f.prs, f.reviews, f.checks, f.links, f.unlinks = prs, reviews, checks, links, unlinks
		f.appIntents, f.apps = appIntents, apps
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

// PolledRepositories はプロジェクトに紐づいたリポジトリを ID 順に返す。
func (f *Repo) PolledRepositories(context.Context) ([]appgithub.PolledRepository, error) {
	bound := map[github.RepositoryID]bool{}
	for _, prs := range f.projectRepos {
		for _, pr := range prs {
			bound[pr.Repository.ID] = true
		}
	}
	out := []appgithub.PolledRepository{}
	for _, rs := range f.repos {
		for _, r := range rs {
			if bound[r.ID] {
				out = append(out, appgithub.PolledRepository{Repository: r, PolledAt: f.polled[r.ID]})
			}
		}
	}
	slices.SortFunc(out, func(a, b appgithub.PolledRepository) int { return cmp.Compare(a.Repository.ID, b.Repository.ID) })
	return out, nil
}

func (f *Repo) MarkPolled(_ context.Context, id github.RepositoryID, at time.Time) error {
	f.polled[id] = at
	return nil
}

// SetPolledAt はリポジトリ id の前回のポーリングの時刻を決める。
func (f *Repo) SetPolledAt(id github.RepositoryID, at time.Time) { f.polled[id] = at }

// PolledAt はリポジトリ id の前回のポーリングの時刻を返す(まだならゼロ値)。
func (f *Repo) PolledAt(id github.RepositoryID) time.Time { return f.polled[id] }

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

// ---- ワークスペースの GitHub App

// StoredApp は保存した App と、封じた秘密と、登録した人。
type StoredApp struct {
	App    github.App
	By     user.ID
	Sealed []byte
}

// AppIntents はすべての App の登録の intent を返す。
func (f *Repo) AppIntents() []appgithub.AppIntent {
	return slices.Collect(maps.Values(f.appIntents))
}

// StoredApp はワークスペース ws の App を返す。
func (f *Repo) StoredApp(ws workspace.ID) (StoredApp, bool) {
	a, ok := f.apps[ws]
	return a, ok
}

func (f *Repo) CreateAppIntent(_ context.Context, i appgithub.AppIntent) error {
	f.appIntents[i.ID] = i
	return nil
}

func (f *Repo) FindAppIntent(_ context.Context, u user.ID, state string, now time.Time) (appgithub.AppIntent, error) {
	for _, i := range f.appIntents {
		if i.User == u && i.State == state && i.ExpiresAt.After(now) {
			return i, nil
		}
	}
	return appgithub.AppIntent{}, fmt.Errorf("%w: app intent", domain.ErrNotFound)
}

func (f *Repo) TakeAppIntent(_ context.Context, id uuid.UUID) error {
	if _, ok := f.appIntents[id]; !ok {
		return fmt.Errorf("%w: app intent", domain.ErrNotFound)
	}
	delete(f.appIntents, id)
	return nil
}

func (f *Repo) PurgeAppIntents(_ context.Context, now time.Time) (int64, error) {
	var n int64
	for id, i := range f.appIntents {
		if !i.ExpiresAt.After(now) {
			delete(f.appIntents, id)
			n++
		}
	}
	return n, nil
}

func (f *Repo) SaveApp(_ context.Context, a github.App, by user.ID, sealed []byte) error {
	if _, ok := f.apps[a.WorkspaceID]; ok {
		return fmt.Errorf("%w: github app already registered", domain.ErrConflict)
	}
	f.apps[a.WorkspaceID] = StoredApp{App: a, By: by, Sealed: bytes.Clone(sealed)}
	return nil
}

func (f *Repo) FindApp(_ context.Context, ws workspace.ID) (github.App, []byte, error) {
	a, ok := f.apps[ws]
	if !ok {
		return github.App{}, nil, fmt.Errorf("%w: github app", domain.ErrNotFound)
	}
	return a.App, bytes.Clone(a.Sealed), nil
}

func (f *Repo) FindAppByRegistration(_ context.Context, id github.AppRegistrationID) (github.App, []byte, error) {
	for _, a := range f.apps {
		if a.App.Registration == id {
			return a.App, bytes.Clone(a.Sealed), nil
		}
	}
	return github.App{}, nil, fmt.Errorf("%w: github app", domain.ErrNotFound)
}

func (f *Repo) ListApps(context.Context) ([]github.App, error) {
	out := []github.App{}
	for _, a := range f.apps {
		out = append(out, a.App)
	}
	slices.SortFunc(out, func(a, b github.App) int {
		return cmp.Compare(a.Registration.String(), b.Registration.String())
	})
	return out, nil
}

func (f *Repo) DeleteApp(_ context.Context, ws workspace.ID) error {
	if _, ok := f.apps[ws]; !ok {
		return fmt.Errorf("%w: github app", domain.ErrNotFound)
	}
	delete(f.apps, ws)
	for id, i := range f.appIntents {
		if i.Workspace == ws {
			delete(f.appIntents, id)
		}
	}
	return nil
}

// Apps は appgithub.Apps のフェイク。ConvertManifest は Code と同じ code にだけ App と Secrets を返し、違えば
// 本物と同じく ErrValidation。ForApp は API を返し、受けた鍵を PEM に残す。InTx を渡すと、変換がトランザクションの
// 中で呼ばれたかを CalledInTx に残す。OnConvert があれば、変換の中で呼ぶ(変換の間に起きる並行の変更を作るため)。
type Apps struct {
	Code      string
	App       github.App
	Secrets   appgithub.AppSecrets
	API       appgithub.API
	InTx      func(context.Context) bool
	OnConvert func()

	mu         sync.Mutex
	Converts   int
	CalledInTx bool
	PEM        string
	Forgotten  []github.AppRegistrationID
}

func (a *Apps) ForApp(_ github.App, privateKeyPEM string) (appgithub.API, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.PEM = privateKeyPEM
	return a.API, nil
}

func (a *Apps) Forget(reg github.AppRegistrationID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Forgotten = append(a.Forgotten, reg)
}

func (a *Apps) ConvertManifest(ctx context.Context, code string) (github.App, appgithub.AppSecrets, error) {
	if a.OnConvert != nil {
		a.OnConvert()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Converts++
	if a.InTx != nil && a.InTx(ctx) {
		a.CalledInTx = true
	}
	if code != a.Code {
		return github.App{}, appgithub.AppSecrets{}, fmt.Errorf("%w: invalid or expired manifest code", domain.ErrValidation)
	}
	return a.App, a.Secrets, nil
}

// ---- プルリクエストの取り込み

func (f *Repo) BoundRepository(_ context.Context, id github.RepositoryID) (github.Repository, []project.ID, error) {
	for _, rs := range f.repos {
		for _, r := range rs {
			if r.ID != id {
				continue
			}
			pids := []project.ID{}
			for p, prs := range f.projectRepos {
				if slices.ContainsFunc(prs, func(pr appgithub.ProjectRepository) bool { return pr.Repository.ID == id }) {
					pids = append(pids, project.ID(p))
				}
			}
			slices.SortFunc(pids, func(a, b project.ID) int { return bytes.Compare(a[:], b[:]) })
			return r, pids, nil
		}
	}
	return github.Repository{}, nil, fmt.Errorf("%w: repository", domain.ErrNotFound)
}

func (f *Repo) FindPullRequestForUpdate(_ context.Context, repo github.RepositoryID, number int) (github.PullRequest, error) {
	for _, p := range f.prs {
		if p.Repository == repo && p.Number == number {
			return p, nil
		}
	}
	return github.PullRequest{}, fmt.Errorf("%w: pull request", domain.ErrNotFound)
}

func (f *Repo) SavePullRequest(ctx context.Context, p github.PullRequest) error {
	if err := requireTx(ctx, "SavePullRequest"); err != nil {
		return err
	}
	if err := f.SavePullRequestErr; err != nil {
		f.SavePullRequestErr = nil
		return err
	}
	for _, x := range f.prs {
		if x.Repository == p.Repository && x.Number == p.Number && x.ID != p.ID {
			return fmt.Errorf("%w: pull request already exists", domain.ErrConflict)
		}
	}
	f.prs[p.ID] = p
	return nil
}

// PullRequest はリポジトリ repo の番号 number のプルリクエストを返す。
func (f *Repo) PullRequest(repo github.RepositoryID, number int) (github.PullRequest, bool) {
	p, err := f.FindPullRequestForUpdate(context.Background(), repo, number)
	return p, err == nil
}

func (f *Repo) Reviews(_ context.Context, id github.PullRequestID) (map[int64]github.ReviewObservation, error) {
	return maps.Clone(f.reviews[id]), nil
}

func (f *Repo) SaveReviews(ctx context.Context, id github.PullRequestID, latest map[int64]github.ReviewObservation) error {
	if err := requireTx(ctx, "SaveReviews"); err != nil {
		return err
	}
	if _, ok := f.prs[id]; !ok {
		return fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	f.reviews[id] = maps.Clone(latest)
	return nil
}

func (f *Repo) SaveCheck(ctx context.Context, c github.CheckObservation) error {
	if err := requireTx(ctx, "SaveCheck"); err != nil {
		return err
	}
	k := checkKey{repo: c.Repository, sha: c.SHA, key: c.Key}
	if cur, ok := f.checks[k]; ok && c.UpdatedAt.Before(cur.UpdatedAt) {
		return nil
	}
	f.checks[k] = c
	return nil
}

func (f *Repo) ChecksFor(_ context.Context, repo github.RepositoryID, sha string) ([]github.CheckObservation, error) {
	out := []github.CheckObservation{}
	for k, c := range f.checks {
		if k.repo == repo && k.sha == sha {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b github.CheckObservation) int { return cmp.Compare(a.Key, b.Key) })
	return out, nil
}

func (f *Repo) PullRequestsWithHead(_ context.Context, repo github.RepositoryID, sha string) ([]github.PullRequest, error) {
	out := []github.PullRequest{}
	for _, p := range f.prs {
		if p.Repository == repo && p.HeadSHA == sha {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b github.PullRequest) int { return cmp.Compare(a.Number, b.Number) })
	return out, nil
}

// SetTaskProject はタスク t の今のプロジェクトを p にする(LinkedTaskIDs が返す)。
func (f *Repo) SetTaskProject(t task.ID, p project.ID) {
	f.taskProjects[t] = p
}

func (f *Repo) LinkedTaskIDs(_ context.Context, id github.PullRequestID) ([]appgithub.LinkedTask, error) {
	out := []appgithub.LinkedTask{}
	for k := range f.links {
		if p, ok := f.taskProjects[k.task]; ok && k.pr == id {
			out = append(out, appgithub.LinkedTask{Task: k.task, Project: p})
		}
	}
	slices.SortFunc(out, func(a, b appgithub.LinkedTask) int { return bytes.Compare(a.Task[:], b.Task[:]) })
	return out, nil
}

func (f *Repo) Link(ctx context.Context, _ workspace.ID, t task.ID, pr github.PullRequestID, by activity.ActorKind) (bool, error) {
	if err := requireTx(ctx, "Link"); err != nil {
		return false, err
	}
	k := linkKey{task: t, pr: pr}
	if _, ok := f.links[k]; ok {
		return false, nil
	}
	f.links[k] = by
	return true, nil
}

// LinkedBy はタスク t とプルリクエスト pr の紐づけの行為者の種類を返す。紐づいていなければ false。
func (f *Repo) LinkedBy(t task.ID, pr github.PullRequestID) (activity.ActorKind, bool) {
	by, ok := f.links[linkKey{task: t, pr: pr}]
	return by, ok
}

// MarkUnlinked はタスク t とプルリクエスト pr の紐づけを消し、手で外した印を書く。
func (f *Repo) MarkUnlinked(t task.ID, pr github.PullRequestID) {
	delete(f.links, linkKey{task: t, pr: pr})
	f.unlinks[linkKey{task: t, pr: pr}] = true
}

func (f *Repo) IsUnlinked(_ context.Context, t task.ID, pr github.PullRequestID) (bool, error) {
	return f.unlinks[linkKey{task: t, pr: pr}], nil
}

// Tasks は appgithub.TaskLinker のフェイク。AddTask で足したタスクをプロジェクトとキーで探す。紐づけの履歴と出来事は
// コミットしたときだけ(app.AfterCommit で)記録する。
type Tasks struct {
	repo  *Repo
	byKey map[taskKey]task.ID

	mu          sync.Mutex
	links       []LinkRecord
	occurrences []OccurrenceRecord
}

type taskKey struct {
	project project.ID
	key     string
}

// LinkRecord は RecordPullRequestLink の 1 回分。
type LinkRecord struct {
	Task   task.ID
	By     activity.Actor
	Ref    activity.PullRequestRef
	Linked bool
}

// OccurrenceRecord は RecordPullRequestOccurrence の 1 回分。
type OccurrenceRecord struct {
	Project project.ID
	Task    task.ID
	Kind    occurrence.Kind
	Review  occurrence.Review
}

func NewTasks(repo *Repo) *Tasks {
	return &Tasks{repo: repo, byKey: map[taskKey]task.ID{}}
}

// AddTask はプロジェクト p にキー key(TM-1 の形)のタスクを足し、その ID を返す。
func (f *Tasks) AddTask(p project.ID, key string) task.ID {
	id := task.ID(uuid.Must(uuid.NewV7()))
	f.byKey[taskKey{project: p, key: key}] = id
	f.repo.SetTaskProject(id, p)
	return id
}

// Links は記録した紐づけの履歴を記録した順に返す。
func (f *Tasks) Links() []LinkRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.links)
}

// Occurrences は記録した出来事を記録した順に返す。
func (f *Tasks) Occurrences() []OccurrenceRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.occurrences)
}

func (f *Tasks) FindForPullRequest(_ context.Context, _ workspace.ID, pid project.ID, key task.Key) (task.ID, bool, error) {
	id, ok := f.byKey[taskKey{project: pid, key: key.String()}]
	return id, ok, nil
}

// LockShared は手動の紐づけだけが使う(取り込みのテストでは呼ばれない)。
func (f *Tasks) LockShared(context.Context, user.ID, workspace.ID, task.ID) (access.ProjectScope, task.Task, error) {
	return access.ProjectScope{}, task.Task{}, errors.New("LockShared is not supported by the fake")
}

func (f *Tasks) RecordPullRequestLink(ctx context.Context, ps access.ProjectScope, by activity.Actor, id task.ID, ref activity.PullRequestRef, linked bool) error {
	if f.repo.taskProjects[id] != project.ID(ps.ProjectID()) {
		return fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	app.AfterCommit(ctx, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.links = append(f.links, LinkRecord{Task: id, By: by, Ref: ref, Linked: linked})
	})
	return nil
}

func (f *Tasks) RecordPullRequestOccurrence(ctx context.Context, _ workspace.ID, pid project.ID, id task.ID, kind occurrence.Kind, review occurrence.Review) error {
	app.AfterCommit(ctx, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.occurrences = append(f.occurrences, OccurrenceRecord{Project: pid, Task: id, Kind: kind, Review: review})
	})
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
	// ポーリング用。Recent・RecentErr はリポジトリ ID、ReviewsOf は PR の番号、ChecksOf は head の SHA で引く。
	Recent    map[github.RepositoryID][]github.PullRequestObservation
	RecentErr map[github.RepositoryID]error
	ReviewsOf map[int][]github.ReviewObservation
	ChecksOf  map[string][]github.CheckObservation
	// Pulls は PullRequest が返すプルリクエストを番号で引く(無ければ ErrNotFound)。
	Pulls map[int]github.PullRequestObservation
	// RecentRead は RecentPullRequests を呼んだリポジトリを呼んだ順に残す。
	RecentRead []github.RepositoryID
	InTx       func(context.Context) bool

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

func (a *API) PullRequest(ctx context.Context, _ int64, _ github.Repository, number int) (github.PullRequestObservation, error) {
	a.called(ctx)
	o, ok := a.Pulls[number]
	if !ok {
		return github.PullRequestObservation{}, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	return o, nil
}

func (a *API) RecentPullRequests(ctx context.Context, _ int64, repo github.Repository) ([]github.PullRequestObservation, error) {
	a.called(ctx)
	a.mu.Lock()
	a.RecentRead = append(a.RecentRead, repo.ID)
	a.mu.Unlock()
	if err := a.RecentErr[repo.ID]; err != nil {
		return nil, err
	}
	return slices.Clone(a.Recent[repo.ID]), nil
}

func (a *API) Reviews(ctx context.Context, _ int64, _ github.Repository, number int) ([]github.ReviewObservation, error) {
	a.called(ctx)
	return slices.Clone(a.ReviewsOf[number]), nil
}

func (a *API) Checks(ctx context.Context, _ int64, _ github.Repository, sha string) ([]github.CheckObservation, error) {
	a.called(ctx)
	return slices.Clone(a.ChecksOf[sha]), nil
}

var (
	_ appgithub.Repository = (*Repo)(nil)
	_ appgithub.API        = (*API)(nil)
	_ appgithub.TaskLinker = (*Tasks)(nil)
	_ appgithub.Apps       = (*Apps)(nil)
)
