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
	"strings"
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

// Repo は appgithub.Repository のインメモリ実装。App・intent・インストール・受信の箱・プルリクエストの取り込みの
// メソッドだけを持ち、それ以外を呼ぶと埋め込んだ nil の interface で panic する(使うテストが足す)。
//
// Tx は、このフェイクの中身を fn の失敗で巻き戻すトランザクション。取り込みの書き込み(SaveInstallation・DeleteInstallation・
// ReplaceInstallations・MarkDeliveryProcessed・SavePullRequest・SaveReviews・SaveCheck・Link・EnqueueAutomation)と、鍵の入れ替えの FindAppForUpdate・UpdateApp は Tx の中でなければ、MarkDeliveryFailed は Tx の外でなければエラーを返す(取り込みのトランザクションの境界を
// 確かめるため)。ロックは持たない。
type Repo struct {
	appgithub.Repository

	installations map[github.InstallationID]github.Installation
	polledAt      map[github.InstallationID]time.Time
	deliveries    []DeliveryState
	prs           map[github.PullRequestID]github.PullRequest
	reviews       map[github.PullRequestID]map[int64]github.ReviewObservation
	checks        map[checkKey]github.CheckObservation
	links         map[linkKey]linkState
	unlinks       map[linkKey]bool
	taskProjects  map[task.ID]project.ID
	appIntents    map[uuid.UUID]appgithub.AppIntent
	apps          map[appKey]StoredApp
	reviewApps    map[reviewAppKey]github.ReviewApp
	taskKeys      map[task.ID]task.Key
	commentReqs   map[github.PullRequestID]CommentRequestState
	// automation は自動化の依頼を積んだ順に持つ。
	automation []github.AutomationRequest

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

// CommentRequestState はコメントの書き直しの依頼の 1 行。
type CommentRequestState struct {
	appgithub.CommentRequest
}

func NewRepo() *Repo {
	return &Repo{
		installations: map[github.InstallationID]github.Installation{},
		polledAt:      map[github.InstallationID]time.Time{},
		prs:           map[github.PullRequestID]github.PullRequest{},
		reviews:       map[github.PullRequestID]map[int64]github.ReviewObservation{},
		checks:        map[checkKey]github.CheckObservation{},
		links:         map[linkKey]linkState{},
		unlinks:       map[linkKey]bool{},
		taskProjects:  map[task.ID]project.ID{},
		appIntents:    map[uuid.UUID]appgithub.AppIntent{},
		apps:          map[appKey]StoredApp{},
		reviewApps:    map[reviewAppKey]github.ReviewApp{},
		taskKeys:      map[task.ID]task.Key{},
		commentReqs:   map[github.PullRequestID]CommentRequestState{},
	}
}

type checkKey struct {
	ws       workspace.ID
	repo     github.RepositoryID
	sha, key string
}

type appKey struct {
	ws      workspace.ID
	purpose github.AppPurpose
}

type reviewAppKey struct {
	ws     workspace.ID
	userID int64
}

type linkState struct {
	by   activity.ActorKind
	kind github.LinkKind
}

type linkKey struct {
	task task.ID
	pr   github.PullRequestID
}

// Installation はインストール id を返す。
func (f *Repo) Installation(id github.InstallationID) (github.Installation, bool) {
	in, ok := f.installations[id]
	return in, ok
}

// Deliveries は受信の箱の行を受けた順に返す。
func (f *Repo) Deliveries() []DeliveryState {
	return slices.Clone(f.deliveries)
}

// SeedInstallation はインストール in を置く。
func (f *Repo) SeedInstallation(in github.Installation) {
	f.installations[in.ID] = in
}

func (f *Repo) FindInstallation(_ context.Context, reg github.AppRegistrationID, id github.InstallationID) (github.Installation, error) {
	in, ok := f.installations[id]
	if !ok || in.Registration != reg {
		return github.Installation{}, fmt.Errorf("%w: installation", domain.ErrNotFound)
	}
	return in, nil
}

func (f *Repo) SaveInstallation(ctx context.Context, in github.Installation) error {
	if err := requireTx(ctx, "SaveInstallation"); err != nil {
		return err
	}
	if err := f.FailInstallation[in.ID]; err != nil {
		return err
	}
	f.installations[in.ID] = in
	return nil
}

func (f *Repo) ReplaceInstallations(ctx context.Context, reg github.AppRegistrationID, ins []github.Installation) error {
	if err := requireTx(ctx, "ReplaceInstallations"); err != nil {
		return err
	}
	for id, in := range f.installations {
		if in.Registration == reg && !slices.ContainsFunc(ins, func(x github.Installation) bool { return x.ID == id }) {
			f.removeInstallation(id)
		}
	}
	for _, in := range ins {
		f.installations[in.ID] = in
	}
	return nil
}

// AppInstallations は実装と同じく、ワークスペースの今の実装用の App の登録のインストールだけを返す。
func (f *Repo) AppInstallations(_ context.Context, ws access.WorkspaceScope) ([]github.Installation, error) {
	return f.installationsOf(ws, github.PurposeImplementer), nil
}

// ReviewerInstallations は実装と同じく、ワークスペースの今のレビュー用の App の登録のインストールだけを返す。
func (f *Repo) ReviewerInstallations(_ context.Context, ws access.WorkspaceScope) ([]github.Installation, error) {
	return f.installationsOf(ws, github.PurposeReviewer), nil
}

func (f *Repo) installationsOf(ws access.WorkspaceScope, purpose github.AppPurpose) []github.Installation {
	out := []github.Installation{}
	a, ok := f.apps[appKey{workspace.ID(ws.WorkspaceID()), purpose}]
	if !ok {
		return out
	}
	for _, in := range f.installations {
		if in.Registration == a.App.Registration {
			out = append(out, in)
		}
	}
	slices.SortFunc(out, func(a, b github.Installation) int {
		return cmp.Or(cmp.Compare(a.Account, b.Account), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// FindInstallationByAccount は実装と同じく、ワークスペースの今の App の登録のインストールから、アカウント名を大文字
// 小文字を区別せずに探す。
func (f *Repo) FindInstallationByAccount(ctx context.Context, ws access.WorkspaceScope, login string) (github.Installation, error) {
	ins, err := f.AppInstallations(ctx, ws)
	if err != nil {
		return github.Installation{}, err
	}
	for _, in := range ins {
		if strings.EqualFold(in.Account, login) {
			return in, nil
		}
	}
	return github.Installation{}, fmt.Errorf("%w: installation", domain.ErrNotFound)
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
	installations := maps.Clone(f.installations)
	deliveries := slices.Clone(f.deliveries)
	// 内側の map は書き換えずに置き換えるので、外側の複製で巻き戻せる。
	prs, reviews, checks := maps.Clone(f.prs), maps.Clone(f.reviews), maps.Clone(f.checks)
	links, unlinks := maps.Clone(f.links), maps.Clone(f.unlinks)
	appIntents, apps := maps.Clone(f.appIntents), maps.Clone(f.apps)
	commentReqs, reviewApps := maps.Clone(f.commentReqs), maps.Clone(f.reviewApps)
	automation := slices.Clone(f.automation)
	actx, runAfterCommit := app.WithAfterCommit(ctx)
	if err := fn(context.WithValue(actx, txKey{}, true)); err != nil {
		f.installations = installations
		f.deliveries = deliveries
		f.prs, f.reviews, f.checks, f.links, f.unlinks = prs, reviews, checks, links, unlinks
		f.appIntents, f.apps = appIntents, apps
		f.commentReqs, f.reviewApps = commentReqs, reviewApps
		f.automation = automation
		return err
	}
	runAfterCommit()
	return nil
}

// InTx は ctx がこのフェイクのトランザクションの中かを返す(API のフェイクの InTx に渡す)。
func InTx(ctx context.Context) bool { return inTx(ctx) }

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

func (f *Repo) DeleteInstallation(ctx context.Context, reg github.AppRegistrationID, id github.InstallationID) error {
	if err := requireTx(ctx, "DeleteInstallation"); err != nil {
		return err
	}
	if err := f.FailInstallation[id]; err != nil {
		return err
	}
	if in, ok := f.installations[id]; ok && in.Registration == reg {
		f.removeInstallation(id)
	}
	return nil
}

// removeInstallation はインストール id を消す。
func (f *Repo) removeInstallation(id github.InstallationID) {
	delete(f.installations, id)
	delete(f.polledAt, id)
}

// PolledAt はインストール id の前回のポーリングの時刻を返す(無ければゼロ値)。
func (f *Repo) PolledAt(id github.InstallationID) time.Time { return f.polledAt[id] }

// SetPolledAt はインストール id の前回のポーリングの時刻を at にする。
func (f *Repo) SetPolledAt(id github.InstallationID, at time.Time) { f.polledAt[id] = at }

// PolledInstallations は実装と同じく、登録 reg のインストールを ID の順に、前回のポーリングの時刻つきで返す。
func (f *Repo) PolledInstallations(_ context.Context, reg github.AppRegistrationID) ([]appgithub.PolledInstallation, error) {
	out := []appgithub.PolledInstallation{}
	for id, in := range f.installations {
		if in.Registration == reg {
			out = append(out, appgithub.PolledInstallation{Installation: in, PolledAt: f.polledAt[id]})
		}
	}
	slices.SortFunc(out, func(a, b appgithub.PolledInstallation) int { return cmp.Compare(a.Installation.ID, b.Installation.ID) })
	return out, nil
}

// MarkInstallationPolled は登録 reg のインストール id の前回のポーリングの時刻を at にする。無ければ何もしない。
func (f *Repo) MarkInstallationPolled(_ context.Context, reg github.AppRegistrationID, id github.InstallationID, at time.Time) error {
	if in, ok := f.installations[id]; ok && in.Registration == reg {
		f.polledAt[id] = at
	}
	return nil
}

// StoredPullRequestNumbers は実装と同じく、ワークスペース ws のリポジトリ repo の保存済みの PR の番号を昇順に返す。
func (f *Repo) StoredPullRequestNumbers(_ context.Context, ws workspace.ID, repo github.RepositoryID) ([]int, error) {
	out := []int{}
	for _, p := range f.prs {
		if p.WorkspaceID == ws && p.Repository == repo {
			out = append(out, p.Number)
		}
	}
	slices.Sort(out)
	return out, nil
}

// OpenPullRequestRepositories は実装と同じく、ワークスペース ws のオープンの PR があるリポジトリを ID の順に 1 つずつ返す。
func (f *Repo) OpenPullRequestRepositories(_ context.Context, ws workspace.ID) ([]github.Repository, error) {
	out := []github.Repository{}
	for _, p := range f.prs {
		if p.WorkspaceID == ws && p.State.IsOpen() && !slices.ContainsFunc(out, func(r github.Repository) bool { return r.ID == p.Repository }) {
			out = append(out, github.Repository{ID: p.Repository, FullName: p.RepositoryName})
		}
	}
	slices.SortFunc(out, func(a, b github.Repository) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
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

// MarkDeliveryProcessed は、本物(UPDATE)と同じく、配信が無ければ何もしない(処理の間に App の削除が消したとき)。
func (f *Repo) MarkDeliveryProcessed(ctx context.Context, id string, at time.Time) error {
	if err := requireTx(ctx, "MarkDeliveryProcessed"); err != nil {
		return err
	}
	i, err := f.delivery(id)
	if err != nil {
		return nil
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

// StoredApp はワークスペース ws の実装用の App を返す。
func (f *Repo) StoredApp(ws workspace.ID) (StoredApp, bool) {
	a, ok := f.apps[appKey{ws, github.PurposeImplementer}]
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
	k := appKey{a.WorkspaceID, a.Purpose}
	if _, ok := f.apps[k]; ok {
		return fmt.Errorf("%w: github app already registered", domain.ErrConflict)
	}
	if f.appIDRegistered(a.AppID) {
		return fmt.Errorf("%w: github app already registered", domain.ErrConflict)
	}
	f.apps[k] = StoredApp{App: a, By: by, Sealed: bytes.Clone(sealed)}
	return nil
}

// AppIDRegistered は実装と同じく、ワークスペース・用途をまたいで App ID appID の App があるかを返す。
func (f *Repo) AppIDRegistered(_ context.Context, appID int64) (bool, error) {
	return f.appIDRegistered(appID), nil
}

func (f *Repo) appIDRegistered(appID int64) bool {
	for _, a := range f.apps {
		if a.App.AppID == appID {
			return true
		}
	}
	return false
}

// FindAppForUpdate は実装と同じく、ワークスペース ws の用途 purpose の App と封じた秘密を返す。Tx の中でなければエラー。
func (f *Repo) FindAppForUpdate(ctx context.Context, ws workspace.ID, purpose github.AppPurpose) (github.App, []byte, error) {
	if err := requireTx(ctx, "FindAppForUpdate"); err != nil {
		return github.App{}, nil, err
	}
	return f.findApp(ws, purpose)
}

// UpdateApp は実装と同じく、登録 ID の App のスラッグ・名前・URL・client ID・持ち主のログイン名と封じた秘密だけを
// 書き換える。Tx の中でなければエラー。
func (f *Repo) UpdateApp(ctx context.Context, a github.App, sealed []byte) error {
	if err := requireTx(ctx, "UpdateApp"); err != nil {
		return err
	}
	for k, s := range f.apps {
		if s.App.Registration == a.Registration {
			s.App.Slug, s.App.Name, s.App.HTMLURL, s.App.ClientID, s.App.Owner.Login = a.Slug, a.Name, a.HTMLURL, a.ClientID, a.Owner.Login
			s.Sealed = bytes.Clone(sealed)
			f.apps[k] = s
			return nil
		}
	}
	return fmt.Errorf("%w: github app", domain.ErrNotFound)
}

func (f *Repo) FindApp(_ context.Context, ws workspace.ID) (github.App, []byte, error) {
	return f.findApp(ws, github.PurposeImplementer)
}

func (f *Repo) LockAppShared(ctx context.Context, ws workspace.ID) (github.App, error) {
	if err := requireTx(ctx, "LockAppShared"); err != nil {
		return github.App{}, err
	}
	a, _, err := f.FindApp(ctx, ws)
	return a, err
}

func (f *Repo) FindReviewerApp(_ context.Context, ws workspace.ID) (github.App, []byte, error) {
	return f.findApp(ws, github.PurposeReviewer)
}

func (f *Repo) findApp(ws workspace.ID, purpose github.AppPurpose) (github.App, []byte, error) {
	a, ok := f.apps[appKey{ws, purpose}]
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
	for k, a := range f.apps {
		if k.purpose == github.PurposeImplementer {
			out = append(out, a.App)
		}
	}
	slices.SortFunc(out, func(a, b github.App) int {
		return cmp.Compare(a.Registration.String(), b.Registration.String())
	})
	return out, nil
}

func (f *Repo) DeleteApp(_ context.Context, ws workspace.ID) error {
	a, ok := f.apps[appKey{ws, github.PurposeImplementer}]
	if !ok {
		return fmt.Errorf("%w: github app", domain.ErrNotFound)
	}
	f.removeApp(ws, github.PurposeImplementer)
	f.deliveries = slices.DeleteFunc(slices.Clone(f.deliveries), func(d DeliveryState) bool {
		return d.Registration == a.App.Registration && d.ProcessedAt.IsZero() && d.FailedAt.IsZero()
	})
	for id, i := range f.appIntents {
		if i.Workspace == ws {
			delete(f.appIntents, id)
		}
	}
	for id, c := range f.commentReqs {
		if c.Workspace == ws {
			delete(f.commentReqs, id)
		}
	}
	return nil
}

func (f *Repo) DeleteReviewerApp(_ context.Context, ws workspace.ID) error {
	if _, ok := f.apps[appKey{ws, github.PurposeReviewer}]; !ok {
		return fmt.Errorf("%w: github app", domain.ErrNotFound)
	}
	f.removeApp(ws, github.PurposeReviewer)
	return nil
}

// removeApp はワークスペース ws の用途 purpose の App とそのインストールを消す。無ければ何もしない。
func (f *Repo) removeApp(ws workspace.ID, purpose github.AppPurpose) {
	k := appKey{ws, purpose}
	a, ok := f.apps[k]
	if !ok {
		return
	}
	delete(f.apps, k)
	for id, in := range f.installations {
		if in.Registration == a.App.Registration {
			f.removeInstallation(id)
		}
	}
}

func (f *Repo) ReviewApps(_ context.Context, ws workspace.ID) ([]github.ReviewApp, error) {
	out := []github.ReviewApp{}
	for k, a := range f.reviewApps {
		if k.ws == ws {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b github.ReviewApp) int {
		return cmp.Or(cmp.Compare(a.Slug, b.Slug), cmp.Compare(a.UserID, b.UserID))
	})
	return out, nil
}

func (f *Repo) SaveReviewApp(_ context.Context, ws workspace.ID, a github.ReviewApp, _ user.ID) error {
	k := reviewAppKey{ws: ws, userID: a.UserID}
	if _, ok := f.reviewApps[k]; ok {
		return fmt.Errorf("%w: review app already added", domain.ErrConflict)
	}
	f.reviewApps[k] = a
	return nil
}

func (f *Repo) DeleteReviewApp(_ context.Context, ws workspace.ID, userID int64) error {
	k := reviewAppKey{ws: ws, userID: userID}
	if _, ok := f.reviewApps[k]; !ok {
		return fmt.Errorf("%w: review app", domain.ErrNotFound)
	}
	delete(f.reviewApps, k)
	return nil
}

// Apps は appgithub.Apps のフェイク。ConvertManifest は Code と同じ code にだけ App と Secrets を返し、違えば
// 本物と同じく ErrValidation。ForApp は API(レビュー用の App には、あれば ReviewerAPI)を返し、受けた鍵を PEM に残す。InTx を渡すと、変換がトランザクションの
// 中で呼ばれたかを CalledInTx に残す。OnConvert があれば、変換の中で呼ぶ(変換の間に起きる並行の変更を作るため)。
//
// Inspect は受けた PEM を InspectPEMs に残し、InspectErr があればそれを返す。無ければ Inspected の AppID を入力の appID と
// 比べ、違えば本物と同じ ErrValidation、同じなら Inspected と Grants を返す。SetWebhook は受けた値を Webhooks に残し、
// SetWebhookErr を返す。どちらもエラーを返すときも呼び出しは残す。InTx を渡すと、トランザクションの中で呼ばれたかを
// InspectCalledInTx・WebhookCalledInTx に残す。
type Apps struct {
	Code    string
	App     github.App
	Secrets appgithub.AppSecrets
	API     appgithub.API
	// ReviewerAPI はレビュー用の App の API。
	ReviewerAPI   appgithub.API
	InTx          func(context.Context) bool
	OnConvert     func()
	Inspected     github.App
	Grants        github.AppGrants
	InspectErr    error
	SetWebhookErr error

	mu                sync.Mutex
	Converts          int
	CalledInTx        bool
	PEM               string
	Forgotten         []github.AppRegistrationID
	InspectPEMs       []string
	Webhooks          []WebhookCall
	InspectCalledInTx bool
	WebhookCalledInTx bool
}

// WebhookCall は SetWebhook の 1 回の呼び出し。
type WebhookCall struct {
	AppID            int64
	PEM, URL, Secret string
}

func (a *Apps) ForApp(app github.App, privateKeyPEM string) (appgithub.API, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.PEM = privateKeyPEM
	api := a.API
	if app.Purpose.IsReviewer() && a.ReviewerAPI != nil {
		api = a.ReviewerAPI
	}
	// *API を埋め込んだフェイクにも、どの App の API かを教える(API.App が返す)。
	if r, ok := api.(interface{ setRegistered(github.App) }); ok {
		r.setRegistered(app)
	}
	return api, nil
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

func (a *Apps) Inspect(ctx context.Context, appID int64, privateKeyPEM string) (github.App, github.AppGrants, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.InspectPEMs = append(a.InspectPEMs, privateKeyPEM)
	if a.InTx != nil && a.InTx(ctx) {
		a.InspectCalledInTx = true
	}
	if a.InspectErr != nil {
		return github.App{}, github.AppGrants{}, a.InspectErr
	}
	if a.Inspected.AppID != appID {
		return github.App{}, github.AppGrants{}, fmt.Errorf("%w: app id and private key do not match", domain.ErrValidation)
	}
	return a.Inspected, a.Grants, nil
}

func (a *Apps) SetWebhook(ctx context.Context, appID int64, privateKeyPEM string, url, secret string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Webhooks = append(a.Webhooks, WebhookCall{AppID: appID, PEM: privateKeyPEM, URL: url, Secret: secret})
	if a.InTx != nil && a.InTx(ctx) {
		a.WebhookCalledInTx = true
	}
	return a.SetWebhookErr
}

// ---- プルリクエストの取り込み

func (f *Repo) FindPullRequestForUpdate(_ context.Context, ws workspace.ID, repo github.RepositoryID, number int) (github.PullRequest, error) {
	for _, p := range f.prs {
		if p.WorkspaceID == ws && p.Repository == repo && p.Number == number {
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
		if x.WorkspaceID == p.WorkspaceID && x.Repository == p.Repository && x.Number == p.Number && x.ID != p.ID {
			return fmt.Errorf("%w: pull request already exists", domain.ErrConflict)
		}
	}
	// 実装と同じく、すでにある PR の CommentID は書き換えない(SavePullRequestComment だけが書く)。
	if cur, ok := f.prs[p.ID]; ok {
		p.CommentID = cur.CommentID
	}
	f.prs[p.ID] = p
	return nil
}

// SeedPullRequest は保存済みのプルリクエスト p を置く。
func (f *Repo) SeedPullRequest(p github.PullRequest) { f.prs[p.ID] = p }

// PullRequest はワークスペース ws のリポジトリ repo の番号 number のプルリクエストを返す。
func (f *Repo) PullRequest(ws workspace.ID, repo github.RepositoryID, number int) (github.PullRequest, bool) {
	p, err := f.FindPullRequestForUpdate(context.Background(), ws, repo, number)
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

func (f *Repo) SaveCheck(ctx context.Context, ws workspace.ID, c github.CheckObservation) error {
	if err := requireTx(ctx, "SaveCheck"); err != nil {
		return err
	}
	k := checkKey{ws: ws, repo: c.Repository, sha: c.SHA, key: c.Key}
	if cur, ok := f.checks[k]; ok && c.UpdatedAt.Before(cur.UpdatedAt) {
		return nil
	}
	f.checks[k] = c
	return nil
}

func (f *Repo) ChecksFor(_ context.Context, ws workspace.ID, repo github.RepositoryID, sha string) ([]github.CheckObservation, error) {
	out := []github.CheckObservation{}
	for k, c := range f.checks {
		if k.ws == ws && k.repo == repo && k.sha == sha {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b github.CheckObservation) int { return cmp.Compare(a.Key, b.Key) })
	return out, nil
}

func (f *Repo) PullRequestsWithHead(_ context.Context, ws workspace.ID, repo github.RepositoryID, sha string) ([]github.PullRequest, error) {
	out := []github.PullRequest{}
	for _, p := range f.prs {
		if p.WorkspaceID == ws && p.Repository == repo && p.HeadSHA == sha {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b github.PullRequest) int { return cmp.Compare(a.Number, b.Number) })
	return out, nil
}

// SetTaskKey はタスク t の今のキーを k にする(CommentLinks が返す)。
func (f *Repo) SetTaskKey(t task.ID, k task.Key) { f.taskKeys[t] = k }

// CommentRequests は積まれたコメントの書き直しの依頼を、プルリクエスト ID の順に返す(時刻で絞らない)。
func (f *Repo) CommentRequests() []CommentRequestState {
	out := make([]CommentRequestState, 0, len(f.commentReqs))
	for _, c := range f.commentReqs {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b CommentRequestState) int { return bytes.Compare(a.PullRequest[:], b.PullRequest[:]) })
	return out
}

func (f *Repo) FindPullRequest(_ context.Context, pr github.PullRequestID) (github.PullRequest, error) {
	p, ok := f.prs[pr]
	if !ok {
		return github.PullRequest{}, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	return p, nil
}

func (f *Repo) SavePullRequestComment(_ context.Context, pr github.PullRequestID, commentID int64) error {
	if p, ok := f.prs[pr]; ok {
		p.CommentID = commentID
		f.prs[pr] = p
	}
	return nil
}

func (f *Repo) RequestComment(_ context.Context, ws workspace.ID, pr github.PullRequestID, at time.Time) error {
	f.commentReqs[pr] = CommentRequestState{CommentRequest: appgithub.CommentRequest{PullRequest: pr, Workspace: ws, NextAttemptAt: at}}
	return nil
}

func (f *Repo) TouchCommentRequest(_ context.Context, pr github.PullRequestID, at time.Time) error {
	if c, ok := f.commentReqs[pr]; ok {
		c.Attempts, c.NextAttemptAt = 0, at
		f.commentReqs[pr] = c
	}
	return nil
}

func (f *Repo) ReadyCommentRequests(_ context.Context, now time.Time, limit int) ([]appgithub.CommentRequest, error) {
	ready := []CommentRequestState{}
	for _, c := range f.commentReqs {
		if !c.NextAttemptAt.After(now) {
			ready = append(ready, c)
		}
	}
	slices.SortFunc(ready, func(a, b CommentRequestState) int {
		if c := a.NextAttemptAt.Compare(b.NextAttemptAt); c != 0 {
			return c
		}
		return bytes.Compare(a.PullRequest[:], b.PullRequest[:])
	})
	out := []appgithub.CommentRequest{}
	for _, c := range ready {
		if len(out) == limit {
			break
		}
		out = append(out, c.CommentRequest)
	}
	return out, nil
}

// FinishCommentRequest・RetryCommentRequest は実装と同じく、読んだときの失敗の回数と次の時刻が変わっていない依頼だけを
// 対象にする。
func (f *Repo) FinishCommentRequest(_ context.Context, req appgithub.CommentRequest) error {
	if c, ok := f.commentReqs[req.PullRequest]; ok && sameCommentRequest(c.CommentRequest, req) {
		delete(f.commentReqs, req.PullRequest)
	}
	return nil
}

func (f *Repo) RetryCommentRequest(_ context.Context, req appgithub.CommentRequest, attempts int, next time.Time) error {
	if c, ok := f.commentReqs[req.PullRequest]; ok && sameCommentRequest(c.CommentRequest, req) {
		c.Attempts, c.NextAttemptAt = attempts, next
		f.commentReqs[req.PullRequest] = c
	}
	return nil
}

func sameCommentRequest(a, b appgithub.CommentRequest) bool {
	return a.Attempts == b.Attempts && a.NextAttemptAt.Equal(b.NextAttemptAt)
}

// AutomationRequests は積まれた自動化の依頼を積んだ順に返す(時刻と状態で絞らない)。
func (f *Repo) AutomationRequests() []github.AutomationRequest {
	return slices.Clone(f.automation)
}

// EnqueueAutomation は実装と同じく、同じプルリクエスト・SHA・種類の依頼があれば何もしない。
func (f *Repo) EnqueueAutomation(ctx context.Context, r github.AutomationRequest) error {
	if err := requireTx(ctx, "EnqueueAutomation"); err != nil {
		return err
	}
	if slices.ContainsFunc(f.automation, func(x github.AutomationRequest) bool {
		return x.PullRequest == r.PullRequest && x.HeadSHA == r.HeadSHA && x.Kind == r.Kind
	}) {
		return nil
	}
	f.automation = append(slices.Clip(f.automation), r)
	return nil
}

func (f *Repo) ReadyAutomation(_ context.Context, now time.Time, limit int) ([]github.AutomationRequest, error) {
	out := []github.AutomationRequest{}
	for _, r := range f.automation {
		if r.State.IsPending() && !r.NextAttemptAt.After(now) {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b github.AutomationRequest) int {
		return cmp.Or(a.NextAttemptAt.Compare(b.NextAttemptAt), bytes.Compare(a.ID[:], b.ID[:]))
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *Repo) FindAutomationForUpdate(_ context.Context, id github.AutomationRequestID) (github.AutomationRequest, error) {
	for _, r := range f.automation {
		if r.ID == id {
			return r, nil
		}
	}
	return github.AutomationRequest{}, fmt.Errorf("%w: automation request", domain.ErrNotFound)
}

func (f *Repo) SaveAutomation(_ context.Context, r github.AutomationRequest) error {
	i := slices.IndexFunc(f.automation, func(x github.AutomationRequest) bool { return x.ID == r.ID })
	if i < 0 {
		return fmt.Errorf("%w: automation request", domain.ErrNotFound)
	}
	// 積んだ値(PR・SHA・種類・時刻)は変えず、処理で変わる値だけを書く。
	next := slices.Clone(f.automation)
	next[i].State, next[i].Reason, next[i].NextAttemptAt, next[i].FinishedAt = r.State, r.Reason, r.NextAttemptAt, r.FinishedAt
	next[i].MainPendingSince = r.MainPendingSince
	f.automation = next
	return nil
}

// PurgeAutomation は実装と同じく、済み・見送りにした時刻が before より前の依頼だけを消す。
func (f *Repo) PurgeAutomation(_ context.Context, before time.Time) (int64, error) {
	kept := []github.AutomationRequest{}
	for _, r := range f.automation {
		if r.State.IsPending() || !r.FinishedAt.Before(before) {
			kept = append(kept, r)
		}
	}
	n := int64(len(f.automation) - len(kept))
	f.automation = kept
	return n, nil
}

func (f *Repo) CommentLinks(_ context.Context, pr github.PullRequestID) ([]github.CommentLink, error) {
	out := []github.CommentLink{}
	for k, st := range f.links {
		if key, ok := f.taskKeys[k.task]; ok && k.pr == pr {
			out = append(out, github.CommentLink{Key: key, Kind: st.kind})
		}
	}
	slices.SortFunc(out, func(a, b github.CommentLink) int { return cmp.Compare(a.Key.String(), b.Key.String()) })
	return out, nil
}

// SetTaskProject はタスク t の今のプロジェクトを p にする(LinkedTaskIDs が返す)。
func (f *Repo) SetTaskProject(t task.ID, p project.ID) {
	f.taskProjects[t] = p
}

func (f *Repo) LinkedTaskIDs(_ context.Context, id github.PullRequestID) ([]appgithub.LinkedTask, error) {
	out := []appgithub.LinkedTask{}
	for k, st := range f.links {
		if p, ok := f.taskProjects[k.task]; ok && k.pr == id {
			out = append(out, appgithub.LinkedTask{Task: k.task, Project: p, Kind: st.kind, Manual: st.by != activity.ActorGitHub})
		}
	}
	slices.SortFunc(out, func(a, b appgithub.LinkedTask) int { return bytes.Compare(a.Task[:], b.Task[:]) })
	return out, nil
}

func (f *Repo) Link(ctx context.Context, _ workspace.ID, t task.ID, pr github.PullRequestID, by activity.ActorKind, kind github.LinkKind) (bool, error) {
	if err := requireTx(ctx, "Link"); err != nil {
		return false, err
	}
	k := linkKey{task: t, pr: pr}
	if _, ok := f.links[k]; ok {
		return false, nil
	}
	f.links[k] = linkState{by: by, kind: kind}
	return true, nil
}

func (f *Repo) SetLinkKind(ctx context.Context, _ workspace.ID, t task.ID, pr github.PullRequestID, kind github.LinkKind) error {
	if err := requireTx(ctx, "SetLinkKind"); err != nil {
		return err
	}
	k := linkKey{task: t, pr: pr}
	if st, ok := f.links[k]; ok {
		st.kind = kind
		f.links[k] = st
	}
	return nil
}

// LinkedBy はタスク t とプルリクエスト pr の紐づけの行為者の種類を返す。紐づいていなければ false。
func (f *Repo) LinkedBy(t task.ID, pr github.PullRequestID) (activity.ActorKind, bool) {
	st, ok := f.links[linkKey{task: t, pr: pr}]
	return st.by, ok
}

// MarkUnlinked はタスク t とプルリクエスト pr の紐づけを消し、手で外した印を書く。
func (f *Repo) MarkUnlinked(t task.ID, pr github.PullRequestID) {
	delete(f.links, linkKey{task: t, pr: pr})
	f.unlinks[linkKey{task: t, pr: pr}] = true
}

func (f *Repo) IsUnlinked(_ context.Context, t task.ID, pr github.PullRequestID) (bool, error) {
	return f.unlinks[linkKey{task: t, pr: pr}], nil
}

func (f *Repo) ClearUnlink(ctx context.Context, t task.ID, pr github.PullRequestID) error {
	if err := requireTx(ctx, "ClearUnlink"); err != nil {
		return err
	}
	delete(f.unlinks, linkKey{task: t, pr: pr})
	return nil
}

// TaskPullRequests はタスク t に紐づいたプルリクエストを、リポジトリ・番号の順に CI の結果つきで返す(プロジェクトは
// 見ない)。
func (f *Repo) TaskPullRequests(ctx context.Context, ps access.ProjectScope, t task.ID) ([]appgithub.PullRequestView, error) {
	ws := workspace.ID(ps.Workspace().WorkspaceID())
	out := []appgithub.PullRequestView{}
	for k, st := range f.links {
		p, ok := f.prs[k.pr]
		if k.task != t || !ok || p.WorkspaceID != ws {
			continue
		}
		checks, err := f.ChecksFor(ctx, ws, p.Repository, p.HeadSHA)
		if err != nil {
			return nil, err
		}
		out = append(out, appgithub.PullRequestView{PullRequest: p, CI: github.AggregateCI(checks), Kind: st.kind})
	}
	slices.SortFunc(out, func(a, b appgithub.PullRequestView) int {
		return cmp.Or(cmp.Compare(a.PullRequest.Repository, b.PullRequest.Repository), cmp.Compare(a.PullRequest.Number, b.PullRequest.Number))
	})
	return out, nil
}

// Tasks は appgithub.TaskLinker のフェイク。AddTask で足したタスクをキーで探す(ワークスペースは 1 つとみなす)。紐づけの履歴と出来事は
// コミットしたときだけ(app.AfterCommit で)記録する。
type Tasks struct {
	repo  *Repo
	byKey map[string]appgithub.LinkedTask

	mu          sync.Mutex
	links       []LinkRecord
	occurrences []OccurrenceRecord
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
	return &Tasks{repo: repo, byKey: map[string]appgithub.LinkedTask{}}
}

// AddTask はプロジェクト p にキー key(TM-1 の形)のタスクを足し、その ID を返す。
func (f *Tasks) AddTask(p project.ID, key string) task.ID {
	id := task.ID(uuid.Must(uuid.NewV7()))
	f.byKey[key] = appgithub.LinkedTask{Task: id, Project: p}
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

func (f *Tasks) FindForPullRequest(_ context.Context, _ workspace.ID, key task.Key) (appgithub.LinkedTask, bool, error) {
	l, ok := f.byKey[key.String()]
	return l, ok, nil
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

// KeyLinks は appgithub.KeyLinkPolicy のフェイク。SetPrivate で非公開にしたプロジェクトは、その作業するリポジトリの PR だけを
// 通す。ほかのプロジェクトは公開とみなして、いつも通す。
type KeyLinks struct {
	private map[project.ID][]github.RepositoryID
}

func NewKeyLinks() *KeyLinks {
	return &KeyLinks{private: map[project.ID][]github.RepositoryID{}}
}

// SetPrivate はプロジェクト p を、作業するリポジトリが workRepos の非公開のプロジェクトにする。
func (f *KeyLinks) SetPrivate(p project.ID, workRepos ...github.RepositoryID) {
	f.private[p] = workRepos
}

func (f *KeyLinks) LinksByKeyFrom(_ context.Context, _ workspace.ID, p project.ID, repo github.RepositoryID) (bool, error) {
	repos, private := f.private[p]
	return !private || slices.Contains(repos, repo), nil
}

// API は appgithub.API のフェイク。Installation は Installs から引き(無ければ ErrNotFound)、InstallationErr が
// あればそれで失敗する。AppInstallations は AppInstalls を返し、AppInstallsErr があればそれで失敗する。
// InTx を渡すと、呼ばれたときにトランザクションの中だったかを CalledInTx に残す。OnCall があれば、呼ばれるたびに
// 呼ぶ(API を呼ぶ間に起きる並行の変更を作るため)。
type API struct {
	Installs        map[github.InstallationID]github.Installation
	InstallationErr error
	AppInstalls     []github.Installation
	AppInstallsErr  error
	Repos           map[github.InstallationID][]github.Repository
	RepositoryErr   error
	// RepositoriesErr にあるインストールの InstallationRepositories は、その値のエラーで失敗する。
	RepositoriesErr map[github.InstallationID]error
	// ポーリング用。Recent・RecentErr はリポジトリ ID、ReviewsOf は PR の番号、ChecksOf は head の SHA で引く。
	Recent    map[github.RepositoryID][]github.PullRequestObservation
	RecentErr map[github.RepositoryID]error
	ReviewsOf map[int][]github.ReviewObservation
	ChecksOf  map[string][]github.CheckObservation
	// Pulls は PullRequestByName が返すプルリクエストを番号で引く(無ければ ErrNotFound)。PullsRead は
	// PullRequestByName を呼んだ「インストール:名前#番号」を呼んだ順に残す。
	Pulls     map[int]github.PullRequestObservation
	PullsRead []string
	// RecentRead は RecentPullRequests を呼んだリポジトリを呼んだ順に残す。ReviewsRead は Reviews を呼んだ PR の番号を
	// 呼んだ順に残す。
	RecentRead  []github.RepositoryID
	ReviewsRead []int
	// IssuesOf は OpenIssues が返す Issue(開いていて PR でないものだけを返す)、IssueByNumber は Issue が返す 1 件を
	// 番号で引く(無ければ ErrNotFound)。IssuesErr があれば、どちらもそのエラーで失敗する。
	IssuesOf      []github.IssueObservation
	IssueByNumber map[int]github.IssueObservation
	IssuesErr     error
	// IssuesRead は OpenIssues を呼んだ「インストール:名前」と、Issue を呼んだ「インストール:名前#番号」を呼んだ順に残す。
	IssuesRead []string
	// CreatedComments・UpdatedComments は CreateIssueComment・UpdateIssueComment の呼び出しを呼んだ順に残す。
	// CreateCommentErr・UpdateCommentErr があれば、その呼び出しはそのエラーで失敗する(残さない)。UpdateCommentErrs に
	// あるコメント ID の UpdateIssueComment は、その値のエラーで失敗する(残さない)。
	// CreateCommentID は作ったコメントの ID(0 なら 1000 から数える)。LinkCommentID は FindLinkComment が返す、PR に
	// ある relaydesk のコメントの ID(0 なら ErrNotFound)。LinkCommentErr があれば FindLinkComment はそれで失敗する。
	// LinkCommentReads は FindLinkComment を呼んだ「インストール:名前#番号」を呼んだ順に残す。
	CreatedComments   []CommentWrite
	UpdatedComments   []CommentWrite
	CreateCommentErr  error
	UpdateCommentErr  error
	UpdateCommentErrs map[int64]error
	CreateCommentID   int64
	LinkCommentID     int64
	LinkCommentErr    error
	LinkCommentReads  []string
	InTx              func(context.Context) bool
	OnCall            func()
	// Git はエージェントの push と PR の作成のメソッドの状態(nil なら最初の呼び出しで空のものを作る)。
	Git *Git
	// エージェントの PR の読み取り用。Heads・ReviewDetailsOf・ReviewCommentsOf は PR の番号、CheckRunsOf は SHA、JobLogs は
	// ジョブの ID で引く(無いキーは ErrNotFound)。JobLog は maxBytes で切らずにそのまま返す。
	Heads map[int]github.PullRequestHead
	// RulesOf は BranchRules が返す規則の type をブランチ名で引く(無ければ空)。
	RulesOf          map[string][]string
	CheckRunsOf      map[string][]github.CheckRun
	ReviewDetailsOf  map[int][]github.ReviewDetail
	ReviewCommentsOf map[int][]github.ReviewComment
	JobLogs          map[int64]string
	// JobsOf は Job が返すジョブをジョブの ID で引く(無いキーは ErrNotFound)。
	JobsOf map[int64]github.Job
	// WritersOf は Writers が返す人の ID(WritersErr があればそれで失敗する)。ReviewDetails・ReviewComments は絞り込まずに
	// 返し、渡された Reviewers を呼んだ順に ReviewersSeen に残す。渡さなかった件数は WithheldReviews・WithheldComments。
	WritersOf  []int64
	WritersErr error
	// Collaborators は Collaborator が返す値をログイン名で引く(無ければ権限なし)。CollaboratorErr があればそれで失敗し、
	// CollaboratorHang なら ctx が終わるまで待って、そのエラーで失敗する。CollaboratorsRead は呼んだ
	// 「インストール:リポジトリ:ログイン名」を呼んだ順に残す。
	Collaborators     map[string]github.Collaborator
	CollaboratorErr   error
	CollaboratorHang  bool
	CollaboratorsRead []string
	WithheldReviews   int
	WithheldComments  int
	ReviewersSeen     []github.Reviewers
	// Bots は ReviewBot が返す Bot を App のスラッグで引く(無ければ ErrNotFound。BotErrs にあればそれで失敗する)。
	Bots    map[string]github.ReviewApp
	BotErrs map[string]error
	// Renamed は App が返す、GitHub で今の App(改名した後の値)。ゼロ値なら、Apps.ForApp に最後に渡された登録のまま
	// (改名していない)。AppErr があれば App はそれで失敗する。
	Renamed github.App
	AppErr  error
	// レビューを書く API 用。LinesOf は ReviewableLines が返す行を PR の番号で引く(無ければ ErrNotFound)。CreatedReviews は
	// CreateReview の呼び出しを呼んだ順に残す(CreateReviewErr があればそれで失敗して残さない)。CreateReviewID は作った
	// レビューの ID(0 なら 5000 から数える)。FoundReviews は FindReview が返すレビューの ID を PR の番号で引く(無ければ
	// ErrNotFound。FindReviewErr があればそれで失敗する)。
	LinesOf         map[int]map[string]map[int]bool
	CreatedReviews  []ReviewWrite
	CreateReviewErr error
	CreateReviewID  int64
	FoundReviews    map[int]int64
	FindReviewErr   error

	reposRead []github.InstallationID
	// registered は Apps.ForApp に最後に渡された App の登録。
	registered github.App

	mu         sync.Mutex
	Calls      int
	CalledInTx bool
}

func (a *API) called(ctx context.Context) {
	if a.OnCall != nil {
		a.OnCall()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Calls++
	if a.InTx != nil && a.InTx(ctx) {
		a.CalledInTx = true
	}
}

func (a *API) setRegistered(app github.App) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.registered = app
}

func (a *API) App(ctx context.Context) (github.App, error) {
	a.called(ctx)
	if a.AppErr != nil {
		return github.App{}, a.AppErr
	}
	if a.Renamed != (github.App{}) {
		return a.Renamed, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.registered, nil
}

func (a *API) AppInstallations(ctx context.Context) ([]github.Installation, error) {
	a.called(ctx)
	if a.AppInstallsErr != nil {
		return nil, a.AppInstallsErr
	}
	return slices.Clone(a.AppInstalls), nil
}

func (a *API) Installation(ctx context.Context, id int64) (github.Installation, error) {
	a.called(ctx)
	if a.InstallationErr != nil {
		return github.Installation{}, a.InstallationErr
	}
	in, ok := a.Installs[github.InstallationID(id)]
	if !ok {
		return github.Installation{}, fmt.Errorf("%w: get installation", domain.ErrNotFound)
	}
	return in, nil
}

func (a *API) ReviewBot(ctx context.Context, _ int64, slug string) (github.ReviewApp, error) {
	a.called(ctx)
	if err := a.BotErrs[slug]; err != nil {
		return github.ReviewApp{}, err
	}
	b, ok := a.Bots[slug]
	if !ok {
		return github.ReviewApp{}, fmt.Errorf("%w: review bot", domain.ErrNotFound)
	}
	return b, nil
}

// RepositoriesRead は InstallationRepositories を呼んだインストールを呼んだ順に返す。
func (a *API) RepositoriesRead() []github.InstallationID {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.reposRead)
}

func (a *API) InstallationRepositories(ctx context.Context, installation int64) ([]github.Repository, error) {
	a.called(ctx)
	a.mu.Lock()
	a.reposRead = append(a.reposRead, github.InstallationID(installation))
	a.mu.Unlock()
	if a.RepositoryErr != nil {
		return nil, a.RepositoryErr
	}
	if err := a.RepositoriesErr[github.InstallationID(installation)]; err != nil {
		return nil, err
	}
	return slices.Clone(a.Repos[github.InstallationID(installation)]), nil
}

func (a *API) PullRequestByName(ctx context.Context, installation int64, fullName string, number int) (github.PullRequestObservation, error) {
	a.called(ctx)
	a.mu.Lock()
	a.PullsRead = append(a.PullsRead, fmt.Sprintf("%d:%s#%d", installation, fullName, number))
	a.mu.Unlock()
	o, ok := a.Pulls[number]
	if !ok {
		return github.PullRequestObservation{}, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	return o, nil
}

func (a *API) OpenIssues(ctx context.Context, installation int64, fullName string) ([]github.IssueObservation, error) {
	a.called(ctx)
	a.mu.Lock()
	a.IssuesRead = append(a.IssuesRead, fmt.Sprintf("%d:%s", installation, fullName))
	a.mu.Unlock()
	if a.IssuesErr != nil {
		return nil, a.IssuesErr
	}
	var out []github.IssueObservation
	for _, i := range a.IssuesOf {
		if i.Open && !i.PullRequest {
			out = append(out, i)
		}
	}
	return out, nil
}

func (a *API) Issue(ctx context.Context, installation int64, fullName string, number int) (github.IssueObservation, error) {
	a.called(ctx)
	a.mu.Lock()
	a.IssuesRead = append(a.IssuesRead, fmt.Sprintf("%d:%s#%d", installation, fullName, number))
	a.mu.Unlock()
	if a.IssuesErr != nil {
		return github.IssueObservation{}, a.IssuesErr
	}
	i, ok := a.IssueByNumber[number]
	if !ok {
		return github.IssueObservation{}, fmt.Errorf("%w: issue", domain.ErrNotFound)
	}
	return i, nil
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
	a.mu.Lock()
	a.ReviewsRead = append(a.ReviewsRead, number)
	a.mu.Unlock()
	return slices.Clone(a.ReviewsOf[number]), nil
}

func (a *API) Checks(ctx context.Context, _ int64, _ github.Repository, sha string) ([]github.CheckObservation, error) {
	a.called(ctx)
	return slices.Clone(a.ChecksOf[sha]), nil
}

// CommentWrite はコメントの作成か更新の 1 回の呼び出し。作成では CommentID が作ったコメントの ID、Number が PR の番号。
// 更新では CommentID が更新したコメントの ID。
type CommentWrite struct {
	Installation int64
	FullName     string
	Number       int
	CommentID    int64
	Body         string
}

func (a *API) FindLinkComment(ctx context.Context, installation int64, fullName string, number int) (int64, error) {
	a.called(ctx)
	a.mu.Lock()
	a.LinkCommentReads = append(a.LinkCommentReads, fmt.Sprintf("%d:%s#%d", installation, fullName, number))
	a.mu.Unlock()
	if a.LinkCommentErr != nil {
		return 0, a.LinkCommentErr
	}
	if a.LinkCommentID == 0 {
		return 0, fmt.Errorf("%w: link comment", domain.ErrNotFound)
	}
	return a.LinkCommentID, nil
}

func (a *API) CreateIssueComment(ctx context.Context, installation int64, fullName string, number int, body string) (int64, error) {
	a.called(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.CreateCommentErr != nil {
		return 0, a.CreateCommentErr
	}
	id := a.CreateCommentID
	if id == 0 {
		id = 1000 + int64(len(a.CreatedComments))
	}
	a.CreatedComments = append(a.CreatedComments, CommentWrite{Installation: installation, FullName: fullName, Number: number, CommentID: id, Body: body})
	return id, nil
}

func (a *API) UpdateIssueComment(ctx context.Context, installation int64, fullName string, commentID int64, body string) error {
	a.called(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.UpdateCommentErr != nil {
		return a.UpdateCommentErr
	}
	if err := a.UpdateCommentErrs[commentID]; err != nil {
		return err
	}
	a.UpdatedComments = append(a.UpdatedComments, CommentWrite{Installation: installation, FullName: fullName, CommentID: commentID, Body: body})
	return nil
}

// Git は API のうちエージェントの push と PR の作成のメソッドのフェイクの状態(API.Git)。Repos は名前で、Branches は
// 「名前:ブランチ」で、OpenPulls は「名前:ブランチ」で引く(無ければ ErrNotFound)。CommitTrees はコミットの SHA から
// ツリーの SHA を引く。作ったもの(blob・tree・commit・PR)の SHA と番号は呼んだ順に数える。CreateRef・UpdateRef は
// Branches を書き換え、Refs に呼び出しを残す。Err があれば、どのメソッドもそのエラーで失敗する。UpdateRefErr があれば
// UpdateRef はそのエラーで失敗する。Ancestors は「祖先...子孫」で IsAncestor の答えを引く(無ければ偽)。
type Git struct {
	Repos        map[string]github.RepoInfo
	Branches     map[string]github.BranchInfo
	CommitTrees  map[string]string
	Ancestors    map[string]bool
	OpenPulls    map[string]PullRef
	Err          error
	UpdateRefErr error

	Tokens  []github.TokenScope
	Blobs   [][]byte
	Trees   []TreeWrite
	Commits []github.NewCommit
	Refs    []RefWrite
	Pulls   []PullWrite
}

// PullRef は PR の番号と URL。
type PullRef struct {
	Number int
	URL    string
}

// TreeWrite は CreateTree の 1 回の呼び出し。
type TreeWrite struct {
	FullName, BaseTree string
	Entries            []github.TreeEntry
}

// RefWrite は CreateRef・UpdateRef の 1 回の呼び出し。Create は CreateRef なら真。
type RefWrite struct {
	FullName, Branch, SHA string
	Create                bool
}

// PullWrite は CreatePullRequest の 1 回の呼び出し。
type PullWrite struct {
	FullName, Head, Base, Title, Body string
}

func (a *API) git(ctx context.Context) (*Git, error) {
	a.called(ctx)
	a.mu.Lock()
	if a.Git == nil {
		a.Git = &Git{}
	}
	g, err := a.Git, a.Git.Err
	a.mu.Unlock()
	return g, err
}

func (a *API) ScopedToken(ctx context.Context, _ int64, scope github.TokenScope) (string, time.Time, error) {
	g, err := a.git(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	g.Tokens = append(g.Tokens, scope)
	return fmt.Sprintf("token-%d", len(g.Tokens)), time.Time{}, nil
}

func (a *API) Repo(ctx context.Context, _ int64, fullName string) (github.RepoInfo, error) {
	g, err := a.git(ctx)
	if err != nil {
		return github.RepoInfo{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := g.Repos[fullName]
	if !ok {
		return github.RepoInfo{}, fmt.Errorf("%w: repository", domain.ErrNotFound)
	}
	return r, nil
}

func (a *API) Branch(ctx context.Context, _ int64, fullName, branch string) (github.BranchInfo, error) {
	g, err := a.git(ctx)
	if err != nil {
		return github.BranchInfo{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	b, ok := g.Branches[fullName+":"+branch]
	if !ok {
		return github.BranchInfo{}, fmt.Errorf("%w: branch", domain.ErrNotFound)
	}
	return b, nil
}

func (a *API) CreateBlob(ctx context.Context, _ int64, _ string, content []byte) (string, error) {
	g, err := a.git(ctx)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	g.Blobs = append(g.Blobs, bytes.Clone(content))
	return fmt.Sprintf("blob-%d", len(g.Blobs)), nil
}

func (a *API) CreateTree(ctx context.Context, _ int64, fullName, baseTree string, entries []github.TreeEntry) (string, error) {
	g, err := a.git(ctx)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	g.Trees = append(g.Trees, TreeWrite{FullName: fullName, BaseTree: baseTree, Entries: slices.Clone(entries)})
	return fmt.Sprintf("tree-%d", len(g.Trees)), nil
}

func (a *API) IsAncestor(ctx context.Context, _ int64, _, ancestor, descendant string) (bool, error) {
	g, err := a.git(ctx)
	if err != nil {
		return false, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return g.Ancestors[ancestor+"..."+descendant], nil
}

func (a *API) CommitTree(ctx context.Context, _ int64, _, sha string) (string, error) {
	g, err := a.git(ctx)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := g.CommitTrees[sha]
	if !ok {
		return "", fmt.Errorf("%w: commit", domain.ErrNotFound)
	}
	return t, nil
}

func (a *API) CreateCommit(ctx context.Context, _ int64, _ string, c github.NewCommit) (string, error) {
	g, err := a.git(ctx)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	g.Commits = append(g.Commits, c)
	return fmt.Sprintf("commit-%d", len(g.Commits)), nil
}

func (a *API) CreateRef(ctx context.Context, _ int64, fullName, branch, sha string) error {
	g, err := a.git(ctx)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := g.Branches[fullName+":"+branch]; ok {
		return fmt.Errorf("%w: reference already exists", domain.ErrValidation)
	}
	g.setBranch(fullName, branch, sha)
	g.Refs = append(g.Refs, RefWrite{FullName: fullName, Branch: branch, SHA: sha, Create: true})
	return nil
}

func (a *API) UpdateRef(ctx context.Context, _ int64, fullName, branch, sha string) error {
	g, err := a.git(ctx)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if g.UpdateRefErr != nil {
		return g.UpdateRefErr
	}
	if _, ok := g.Branches[fullName+":"+branch]; !ok {
		return fmt.Errorf("%w: reference", domain.ErrNotFound)
	}
	g.setBranch(fullName, branch, sha)
	g.Refs = append(g.Refs, RefWrite{FullName: fullName, Branch: branch, SHA: sha})
	return nil
}

func (g *Git) setBranch(fullName, branch, sha string) {
	if g.Branches == nil {
		g.Branches = map[string]github.BranchInfo{}
	}
	b := g.Branches[fullName+":"+branch]
	b.Name, b.HeadSHA = branch, sha
	g.Branches[fullName+":"+branch] = b
}

func (a *API) OpenPullRequestForHead(ctx context.Context, _ int64, fullName, branch string) (int, string, error) {
	g, err := a.git(ctx)
	if err != nil {
		return 0, "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := g.OpenPulls[fullName+":"+branch]
	if !ok {
		return 0, "", fmt.Errorf("%w: open pull request", domain.ErrNotFound)
	}
	return p.Number, p.URL, nil
}

func (a *API) CreatePullRequest(ctx context.Context, _ int64, fullName, head, base, title, body string) (int, string, error) {
	g, err := a.git(ctx)
	if err != nil {
		return 0, "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	g.Pulls = append(g.Pulls, PullWrite{FullName: fullName, Head: head, Base: base, Title: title, Body: body})
	n := len(g.Pulls)
	p := PullRef{Number: n, URL: fmt.Sprintf("https://github.example/%s/pull/%d", fullName, n)}
	if g.OpenPulls == nil {
		g.OpenPulls = map[string]PullRef{}
	}
	g.OpenPulls[fullName+":"+head] = p
	return p.Number, p.URL, nil
}

func (a *API) PullRequestHead(ctx context.Context, _ int64, _ string, number int) (github.PullRequestHead, error) {
	a.called(ctx)
	h, ok := a.Heads[number]
	if !ok {
		return github.PullRequestHead{}, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	return h, nil
}

func (a *API) BranchRules(ctx context.Context, _ int64, _, branch string) ([]string, error) {
	a.called(ctx)
	return slices.Clone(a.RulesOf[branch]), nil
}

func (a *API) CheckRuns(ctx context.Context, _ int64, _, sha string) ([]github.CheckRun, error) {
	a.called(ctx)
	runs, ok := a.CheckRunsOf[sha]
	if !ok {
		return nil, fmt.Errorf("%w: commit", domain.ErrNotFound)
	}
	return slices.Clone(runs), nil
}

func (a *API) Writers(ctx context.Context, _ int64, _ string) ([]int64, error) {
	a.called(ctx)
	if a.WritersErr != nil {
		return nil, a.WritersErr
	}
	return slices.Clone(a.WritersOf), nil
}

func (a *API) Collaborator(ctx context.Context, installation int64, fullName, login string) (github.Collaborator, error) {
	a.called(ctx)
	a.CollaboratorsRead = append(a.CollaboratorsRead, fmt.Sprintf("%d:%s:%s", installation, fullName, login))
	if a.CollaboratorHang {
		<-ctx.Done()
		return github.Collaborator{}, ctx.Err()
	}
	if a.CollaboratorErr != nil {
		return github.Collaborator{}, a.CollaboratorErr
	}
	if c, ok := a.Collaborators[login]; ok {
		return c, nil
	}
	return github.Collaborator{Permission: github.RepositoryPermissionNone}, nil
}

func (a *API) ReviewDetails(ctx context.Context, _ int64, _ string, number, _, _ int, from github.Reviewers) ([]github.ReviewDetail, int, error) {
	a.called(ctx)
	a.sawReviewers(from)
	rs, ok := a.ReviewDetailsOf[number]
	if !ok {
		return nil, 0, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	return slices.Clone(rs), a.WithheldReviews, nil
}

func (a *API) ReviewComments(ctx context.Context, _ int64, _ string, number, _, _ int, from github.Reviewers) ([]github.ReviewComment, int, error) {
	a.called(ctx)
	a.sawReviewers(from)
	cs, ok := a.ReviewCommentsOf[number]
	if !ok {
		return nil, 0, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	return slices.Clone(cs), a.WithheldComments, nil
}

// ReviewWrite は CreateReview の呼び出し 1 回分。
type ReviewWrite struct {
	Installation int64
	FullName     string
	Number       int
	SHA, Body    string
	Comments     []github.NewReviewComment
}

func (a *API) ReviewableLines(ctx context.Context, _ int64, _ string, number int) (map[string]map[int]bool, error) {
	a.called(ctx)
	lines, ok := a.LinesOf[number]
	if !ok {
		return nil, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	return maps.Clone(lines), nil
}

func (a *API) CreateReview(ctx context.Context, installation int64, fullName string, number int, sha, body string, cs []github.NewReviewComment) (int64, error) {
	a.called(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.CreateReviewErr != nil {
		return 0, a.CreateReviewErr
	}
	a.CreatedReviews = append(a.CreatedReviews, ReviewWrite{
		Installation: installation, FullName: fullName, Number: number, SHA: sha, Body: body, Comments: slices.Clone(cs),
	})
	if a.CreateReviewID != 0 {
		return a.CreateReviewID, nil
	}
	return 5000 + int64(len(a.CreatedReviews)) - 1, nil
}

func (a *API) FindReview(ctx context.Context, _ int64, _ string, number int, _ int64, _ string) (int64, error) {
	a.called(ctx)
	if a.FindReviewErr != nil {
		return 0, a.FindReviewErr
	}
	id, ok := a.FoundReviews[number]
	if !ok {
		return 0, fmt.Errorf("%w: review", domain.ErrNotFound)
	}
	return id, nil
}

func (a *API) sawReviewers(from github.Reviewers) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ReviewersSeen = append(a.ReviewersSeen, from)
}

func (a *API) JobLog(ctx context.Context, _ int64, _ string, jobID int64, _ int) (string, error) {
	a.called(ctx)
	log, ok := a.JobLogs[jobID]
	if !ok {
		return "", fmt.Errorf("%w: job", domain.ErrNotFound)
	}
	return log, nil
}

func (a *API) Job(ctx context.Context, _ int64, _ string, jobID int64) (github.Job, error) {
	a.called(ctx)
	job, ok := a.JobsOf[jobID]
	if !ok {
		return github.Job{}, fmt.Errorf("%w: job", domain.ErrNotFound)
	}
	return job, nil
}

// Resolver は appgithub.AppResolver のフェイク。Apps から登録の App を引き(無ければ ErrNotFound)、API を返す。
type Resolver struct {
	Apps interface {
		FindAppByRegistration(ctx context.Context, id github.AppRegistrationID) (github.App, []byte, error)
	}
	API appgithub.API
}

func (r Resolver) APIForRegistration(ctx context.Context, id github.AppRegistrationID) (appgithub.API, github.App, error) {
	a, _, err := r.Apps.FindAppByRegistration(ctx, id)
	if err != nil {
		return nil, github.App{}, err
	}
	return r.API, a, nil
}

// SyncInstallations は使わない(取り込みは呼ばない。ポーリングのテストは本物の Service を使う)。
func (r Resolver) SyncInstallations(context.Context, github.AppRegistrationID) error {
	return errors.New("githubtest.Resolver does not sync installations")
}

var (
	_ appgithub.AppResolver = Resolver{}
	_ appgithub.Repository  = (*Repo)(nil)
	_ appgithub.API         = (*API)(nil)
	_ appgithub.TaskLinker  = (*Tasks)(nil)
	_ appgithub.Apps        = (*Apps)(nil)
)

// Autofix は appgithub.AutofixTargets のフェイク。Enable したワークスペースとリポジトリの設定だけを返す。
type Autofix struct {
	settings map[autofixKey]project.AutofixSettings
	reads    int
}

type autofixKey struct {
	ws   workspace.ID
	repo github.RepositoryID
}

func NewAutofix() *Autofix {
	return &Autofix{settings: map[autofixKey]project.AutofixSettings{}}
}

// Enable はワークスペース ws のリポジトリ repo の自動修正を、時刻 at にオンにしたことにする。
func (f *Autofix) Enable(ws workspace.ID, repo github.RepositoryID, at time.Time) {
	f.settings[autofixKey{ws, repo}] = project.AutofixSettings{ProjectID: project.NewID(), Enabled: true, EnabledAt: at}
}

// Reads は AutofixSettingsFor を呼んだ回数を返す。
func (f *Autofix) Reads() int { return f.reads }

func (f *Autofix) AutofixSettingsFor(_ context.Context, ws workspace.ID, githubRepo int64) (project.AutofixSettings, error) {
	f.reads++
	s, ok := f.settings[autofixKey{ws, github.RepositoryID(githubRepo)}]
	if !ok {
		return project.AutofixSettings{}, fmt.Errorf("%w: autofix settings", domain.ErrNotFound)
	}
	return s, nil
}
