package appgithub

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// appIntentLifetime は App の登録の開始の記録が失効するまでの長さ。
const appIntentLifetime = time.Hour

// integrationSyncInterval は、画面からの取得で同じ App とそのインストールを GitHub から読み直す間隔の下限。メンバーが
// 画面を開くたびに App の API の呼び出しの上限を使わないようにする(実装用のインストールの変化は Webhook とポーリングでも
// 入る)。レビュー用の App はどちらも無く、画面からの取得でしか入らないので、記録が 0 件の間はこの間隔によらず毎回読み直す
// (入れた直後に「まだインストールされていません」と出さないため)。
const integrationSyncInterval = time.Minute

// Settings は GitHub 連携の設定のうち、Service が使うもの。WebURL は GitHub の Web の URL、PublicURL は relaydesk の
// 公開 URL(末尾の / なし)で、App の Manifest に入れる。
type Settings struct {
	WebURL, PublicURL string
}

// Deps は Service が使うもの。Apps と Sealer は GitHub 連携が無効なら nil で、そのとき連携の様子は enabled: false、
// それ以外の操作は ErrNotFound になる。
type Deps struct {
	Repo     Repository
	Apps     Apps
	Sealer   Sealer
	Scopes   Scoper
	Projects ProjectScoper
	Tasks    TaskLinker
	Tx       app.TxRunner
	Events   app.Publisher
	Config   Settings
	Now      func() time.Time
}

// Service は GitHub 連携のユースケース。GitHub の API はトランザクションの外で呼び、結果を持ってからトランザクションを開く。
type Service struct {
	repo     Repository
	apps     Apps
	sealer   Sealer
	scopes   Scoper
	projects ProjectScoper
	tasks    TaskLinker
	tx       app.TxRunner
	events   app.Publisher
	cfg      Settings
	now      func() time.Time
	// pullRequests はタスクに紐づいたプルリクエストの読み取り(DB だけ)。
	pullRequests *PullRequestReader

	syncMu sync.Mutex
	synced map[github.AppRegistrationID]time.Time // 画面からの取得で最後に読み直しを始めた時刻
}

func NewService(d Deps) *Service {
	return &Service{
		repo: d.Repo, apps: d.Apps, sealer: d.Sealer, scopes: d.Scopes, projects: d.Projects, tasks: d.Tasks, tx: d.Tx, events: d.Events,
		cfg: d.Config, now: d.Now, synced: map[github.AppRegistrationID]time.Time{},
		pullRequests: NewPullRequestReader(d.Repo, d.Tasks, d.Tx, d.Config.WebURL),
	}
}

// Integration はワークスペースの GitHub 連携の様子。App はワークスペースに登録した App(無ければ nil)、InstallURL は
// その App を入れる GitHub の画面の URL(App が無ければ空)。Installations は App の持ち主のインストール。ReviewerApp・
// ReviewerInstallURL・ReviewerInstallations は、レビュー用の App の同じもの(App が無くても、登録が残っていれば返す)。
// ReviewerOwnerMismatch は、App とレビュー用の App の持ち主が違い、レビュー用の App を使わないこと。ReviewApps は
// エージェントがレビューを読んでよい App(App の登録が無くても残っていれば返す)。
type Integration struct {
	Enabled, CanManage    bool
	App                   *github.App
	InstallURL            string
	Installations         []github.Installation
	ReviewerApp           *github.App
	ReviewerInstallURL    string
	ReviewerInstallations []github.Installation
	ReviewerOwnerMismatch bool
	ReviewApps            []github.ReviewApp
}

// Integration はワークスペースの GitHub 連携を返す(メンバーなら誰でも)。無効ならインストールを読まない。App が
// あれば、トランザクションの外で GitHub からインストールと App の名前・URL(改名で変わる)を取り直してから読む(取り直しは同じ App で
// integrationSyncInterval に 1 回まで。ただしレビュー用の App は、インストールの記録が 0 件の間は毎回。失敗はログに出し、
// 保存済みのものを返す)。
func (s *Service) Integration(ctx context.Context, actor user.ID, ws workspace.ID) (Integration, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return Integration{}, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return Integration{}, err
	}
	if !s.appsEnabled() {
		return Integration{
			Installations: []github.Installation{}, ReviewerInstallations: []github.Installation{}, ReviewApps: []github.ReviewApp{},
		}, nil
	}
	out := Integration{Enabled: true, CanManage: scope.Role().Can(access.PermWorkspaceConfigure)}
	app, sealed, err := s.repo.FindApp(ctx, ws)
	switch {
	case err == nil:
		app = s.refreshFromGitHub(ctx, app, sealed, false)
		out.App, out.InstallURL = &app, s.installURL(app)
	case !errors.Is(err, domain.ErrNotFound):
		return Integration{}, err
	}
	reviewer, sealed, err := s.repo.FindReviewerApp(ctx, ws)
	switch {
	case err == nil:
		recorded, err := s.repo.ReviewerInstallations(ctx, scope)
		if err != nil {
			return Integration{}, err
		}
		reviewer = s.refreshFromGitHub(ctx, reviewer, sealed, len(recorded) == 0)
		out.ReviewerApp, out.ReviewerInstallURL = &reviewer, s.installURL(reviewer)
		out.ReviewerOwnerMismatch = out.App != nil && !reviewer.SameOwner(*out.App)
	case !errors.Is(err, domain.ErrNotFound):
		return Integration{}, err
	}
	if out.Installations, err = s.repo.AppInstallations(ctx, scope); err != nil {
		return Integration{}, err
	}
	if out.ReviewerInstallations, err = s.repo.ReviewerInstallations(ctx, scope); err != nil {
		return Integration{}, err
	}
	if out.ReviewApps, err = s.repo.ReviewApps(ctx, ws); err != nil {
		return Integration{}, err
	}
	return out, nil
}

// installURL は App を組織やアカウントに入れる GitHub の画面の URL を返す。
func (s *Service) installURL(app github.App) string {
	return s.webURL() + "/apps/" + url.PathEscape(app.Slug) + "/installations/new"
}

// refreshFromGitHub は画面からの取得で App のインストールと、App 自身(改名していれば登録も新しくする)を読み直し、画面に
// 出す App を返す(claimSync が許すときだけ)。失敗はログに出し、app をそのまま返す。インストールを読めなければ App は
// 読まない(GitHub が落ちている間に、画面を待たせる時間を延ばさない)。
func (s *Service) refreshFromGitHub(ctx context.Context, app github.App, sealed []byte, force bool) github.App {
	if !s.claimSync(app.Registration, force) {
		return app
	}
	if err := s.syncInstallations(ctx, app, sealed); err != nil {
		slog.WarnContext(ctx, "sync github app installations", "registration", app.Registration.String(), "error", err)
		return app
	}
	api, _, err := s.clientFor(app, sealed)
	if err == nil {
		var current github.App
		if current, err = s.refreshApp(ctx, api, app); err == nil {
			return current
		}
	}
	slog.WarnContext(ctx, "refresh github app", "registration", app.Registration.String(), "error", err)
	return app
}

// claimSync は画面からの取得で App id のインストールを読み直してよいかを返し、よければ今の時刻を記録する(失敗した
// 読み直しも 1 回と数える)。force なら integrationSyncInterval によらず許す。
func (s *Service) claimSync(id github.AppRegistrationID, force bool) bool {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	now := s.now()
	if last, ok := s.synced[id]; !force && ok && now.Sub(last) < integrationSyncInterval {
		return false
	}
	s.synced[id] = now
	return true
}

// SyncInstallations は登録 id の App のインストールを GitHub から読み直し、持ち主のものだけに入れ替える(AppResolver。
// ポーリングの始めに呼ぶ)。App が無ければ ErrNotFound。
func (s *Service) SyncInstallations(ctx context.Context, id github.AppRegistrationID) error {
	if err := s.requireApps(); err != nil {
		return err
	}
	app, sealed, err := s.repo.FindAppByRegistration(ctx, id)
	if err != nil {
		return err
	}
	return s.syncInstallations(ctx, app, sealed)
}

// syncInstallations は App のインストールを GitHub から読み直し、持ち主のものだけに入れ替える。GitHub の API は
// トランザクションの外で呼ぶ(エラーの文に秘密は入らない)。読む間に登録が消えていれば、何も書かない。
func (s *Service) syncInstallations(ctx context.Context, app github.App, sealed []byte) error {
	api, _, err := s.clientFor(app, sealed)
	if err != nil {
		return err
	}
	ins, err := api.AppInstallations(ctx)
	if err != nil {
		return err
	}
	owned := ownedInstallations(app, ins)
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		if _, _, err := s.repo.FindAppByRegistration(ctx, app.Registration); errors.Is(err, domain.ErrNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		return s.repo.ReplaceInstallations(ctx, app.Registration, owned)
	})
}

// ownedInstallations は ins のうち App の持ち主のアカウントのものに、App の登録とワークスペースを入れて返す。
func ownedInstallations(app github.App, ins []github.Installation) []github.Installation {
	out := make([]github.Installation, 0, len(ins))
	for _, in := range ins {
		if !app.Owns(in) {
			continue
		}
		in.Registration, in.WorkspaceID = app.Registration, app.WorkspaceID
		out = append(out, in)
	}
	return out
}

func (s *Service) webURL() string { return strings.TrimRight(s.cfg.WebURL, "/") }

// Sealer は秘密を封じる・開ける(infra/secretbox の Box が満たす)。aad は開けるときにも同じ値が要る。
type Sealer interface {
	Seal(plain, aad []byte) ([]byte, error)
	Open(sealed, aad []byte) ([]byte, error)
}

// AppSecrets は Manifest の変換で GitHub が 1 度だけ返す App の秘密。
type AppSecrets struct {
	ClientSecret, PrivateKey, WebhookSecret string
}

// Apps はワークスペースの App ごとの GitHub の API(infra/githubapi の Apps を cmd で包んだものが満たす)。
type Apps interface {
	// ForApp は App の秘密鍵で API のクライアントを返す。
	ForApp(app github.App, privateKeyPEM string) (API, error)
	// Forget は登録 ID のクライアントを捨てる(登録を消したとき)。
	Forget(id github.AppRegistrationID)
	// ConvertManifest は Manifest の流れで受けた code を App の情報と秘密に換える。GitHub が code を受けなければ
	// ErrValidation。返す App の Registration と WorkspaceID は空。Webhook の秘密は、GitHub が返さなければ空のまま返す。
	ConvertManifest(ctx context.Context, code string) (github.App, AppSecrets, error)
	// Inspect は App の ID と秘密鍵の PEM で既存の App を読み、App の情報と与えられた権限・イベントを返す。返す App の
	// Registration・WorkspaceID・Purpose は空。鍵を読めない、ID と鍵が組にならないなら ErrValidation。
	Inspect(ctx context.Context, appID int64, privateKeyPEM string) (github.App, github.AppGrants, error)
	// SetWebhook は App の ID と秘密鍵の PEM で、App の Webhook の URL と秘密を設定する。鍵を読めない、ID と鍵が組に
	// ならないなら ErrValidation。
	SetWebhook(ctx context.Context, appID int64, privateKeyPEM string, url, secret string) error
}

// AppManifestInput は App の Manifest を始める入力。Organization は AccountType が組織のときだけ使う。AccountType は
// 検証前の値で、Service が権限を確かめてから検証する。
type AppManifestInput struct {
	AccountType  github.AccountType
	Organization string
	Name         string
}

// sealedSecrets は封じる秘密の JSON の形。
type sealedSecrets struct {
	ClientSecret  string `json:"client_secret"`
	PrivateKey    string `json:"private_key"`
	WebhookSecret string `json:"webhook_secret"`
}

func (s *Service) appsEnabled() bool { return s.apps != nil && s.sealer != nil }

func (s *Service) requireApps() error {
	if !s.appsEnabled() {
		return fmt.Errorf("%w: github app integration is disabled", domain.ErrNotFound)
	}
	return nil
}

// StartAppManifest はワークスペースの App の登録を始める(管理者だけ)。1 時間で失効する intent を書き、GitHub で
// App を作る画面の URL と Manifest(JSON の文字列)を返す。すでに App があれば ErrConflict。
func (s *Service) StartAppManifest(ctx context.Context, actor user.ID, ws workspace.ID, in AppManifestInput) (string, string, error) {
	if err := s.requireApps(); err != nil {
		return "", "", err
	}
	// 権限を入力より先に確かめる(メンバーでなければ 404、管理者でなければ 403 で、入力の誤りの 400 にしない)。
	// 登録済みかはトランザクションの中で確かめる。
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return "", "", err
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return "", "", err
	}
	if _, err := github.ParseAccountType(string(in.AccountType)); err != nil {
		return "", "", err
	}
	name, err := github.ParseAppName(in.Name)
	if err != nil {
		return "", "", err
	}
	org := ""
	if in.AccountType.IsOrganization() {
		if org, err = github.ParseLogin(in.Organization); err != nil {
			return "", "", err
		}
	}
	return s.startManifest(ctx, actor, ws, github.PurposeImplementer, in.AccountType, org, name)
}

// startManifest は検証済みの入力で用途 purpose の App の intent を書き、GitHub で App を作る画面の URL と Manifest を返す。
// org は accountType が組織のときだけ使う。
func (s *Service) startManifest(
	ctx context.Context, actor user.ID, ws workspace.ID, purpose github.AppPurpose, accountType github.AccountType, org, name string,
) (string, string, error) {
	reg, err := github.NewAppRegistrationID()
	if err != nil {
		return "", "", err
	}
	state, err := newState()
	if err != nil {
		return "", "", err
	}
	newManifest := github.NewManifest
	if purpose.IsReviewer() {
		newManifest = github.NewReviewerManifest
	}
	manifest, err := json.Marshal(newManifest(s.cfg.PublicURL, reg, name))
	if err != nil {
		return "", "", fmt.Errorf("marshal app manifest: %w", err)
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.canRegister(ctx, actor, ws, purpose); err != nil {
			return err
		}
		return s.repo.CreateAppIntent(ctx, AppIntent{
			ID: uuid.Must(uuid.NewV7()), User: actor, Workspace: ws, Registration: reg,
			Purpose: purpose, State: state, ExpiresAt: s.now().Add(appIntentLifetime),
		})
	})
	if err != nil {
		return "", "", err
	}
	return github.ManifestURL(s.webURL(), accountType, org, state), string(manifest), nil
}

// CompleteAppManifest は GitHub から戻った code を App に換え、利用者の state の intent のワークスペースに登録する。
// intent が無い(他人の・失効した・使い終えた)なら ErrValidation。GitHub の変換はトランザクションの外で、管理者で
// あることと同じ用途の App がまだ無いことを確かめてから呼び、失敗したら intent を残す。App の用途は intent のもので、
// レビュー用は実装用の App があり、持ち主が同じときだけ登録する(違えば ErrValidation)。
func (s *Service) CompleteAppManifest(ctx context.Context, actor user.ID, code, state string) (workspace.ID, error) {
	if err := s.requireApps(); err != nil {
		return workspace.ID{}, err
	}
	intent, err := s.repo.FindAppIntent(ctx, actor, state, s.now())
	if err != nil {
		return workspace.ID{}, noAppIntent(err)
	}
	if err := s.canRegister(ctx, actor, intent.Workspace, intent.Purpose); err != nil {
		return workspace.ID{}, err
	}
	if intent.Purpose.IsReviewer() {
		// 登録できない App を GitHub に作らないよう、変換の前にも確かめる。
		if _, _, err := s.repo.FindApp(ctx, intent.Workspace); err != nil {
			return workspace.ID{}, noImplementerApp(err)
		}
	}
	app, secrets, err := s.apps.ConvertManifest(ctx, code)
	if err != nil {
		return workspace.ID{}, err
	}
	app.Registration, app.WorkspaceID, app.Purpose = intent.Registration, intent.Workspace, intent.Purpose
	if err := s.saveConvertedApp(ctx, actor, intent, app, secrets); err != nil {
		// GitHub には App ができている。利用者が GitHub で消せるよう、App の ID とスラッグだけを残す。
		slog.WarnContext(ctx, "github app was created but not registered", "app_id", app.AppID, "slug", app.Slug, "error", err)
		return workspace.ID{}, err
	}
	return intent.Workspace, nil
}

// saveConvertedApp は変換した App を、トランザクションの中で intent を消し、登録してよいことを確かめ直してから保存する。
// Webhook の秘密が無い実装用の App は、配信の署名を確かめられないので ErrValidation(レビュー用は Webhook を使わない)。
func (s *Service) saveConvertedApp(ctx context.Context, actor user.ID, intent AppIntent, app github.App, secrets AppSecrets) error {
	if secrets.WebhookSecret == "" && !app.Purpose.IsReviewer() {
		return fmt.Errorf("%w: conversion result has no webhook secret", domain.ErrValidation)
	}
	sealed, err := s.seal(app.Registration, secrets)
	if err != nil {
		return err
	}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		if app.Purpose.IsReviewer() {
			if err := s.requireSameOwner(ctx, app); err != nil {
				return err
			}
		}
		if err := s.repo.TakeAppIntent(ctx, intent.ID); err != nil {
			return noAppIntent(err)
		}
		if err := s.canRegister(ctx, actor, app.WorkspaceID, app.Purpose); err != nil {
			return err
		}
		return s.repo.SaveApp(ctx, app, actor, sealed)
	})
}

// DeleteApp はワークスペースの実装用の App の登録を消す(管理者だけ)。無ければ ErrNotFound。レビュー用の App の登録と、
// GitHub の App は残る。残ったレビュー用は、同じ持ち主の実装用を登録し直すまで使わない(ReviewerForRepository)。
func (s *Service) DeleteApp(ctx context.Context, actor user.ID, ws workspace.ID) error {
	if err := s.requireApps(); err != nil {
		return err
	}
	var reg github.AppRegistrationID
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		app, _, err := s.repo.FindApp(ctx, ws)
		if err != nil {
			return err
		}
		reg = app.Registration
		return s.repo.DeleteApp(ctx, ws)
	})
	if err != nil {
		return err
	}
	s.apps.Forget(reg)
	return nil
}

// apiFor はワークスペース ws の App の API を返す。App が無ければ ErrNotFound。
func (s *Service) apiFor(ctx context.Context, ws workspace.ID) (API, github.App, error) {
	if err := s.requireApps(); err != nil {
		return nil, github.App{}, err
	}
	app, sealed, err := s.repo.FindApp(ctx, ws)
	if err != nil {
		return nil, github.App{}, err
	}
	return s.clientFor(app, sealed)
}

// APIForWorkspace はワークスペース ws の App の API を返す。App が無い・連携が無効なら ErrNotFound。
//
// 読み取りのスコープの例外: 生のワークスペース ID で App を読み、権限を確かめない。主体を持たずスコープを作れない
// agent のエージェントの道具(clone・push・PR の作成・PR と CI の読み取り)と、CI 待ちの run の見回り(Executor.WatchCI)、
// 人の頼んだレビューの始まり(Executor.manualFlow)、レビューの流れの見回り(Executor.WatchFlows)だけが、run か流れの
// ワークスペースで呼ぶ。ほかに worker の自動修正の処理(appautofix.AutofixProcessor)が、依頼のワークスペースで、PR の head と
// CI と既定のブランチのチェックを読むのに呼ぶ。返した API を利用者に返さない。
func (s *Service) APIForWorkspace(ctx context.Context, ws workspace.ID) (API, error) {
	api, _, err := s.apiFor(ctx, ws)
	return api, err
}

// InstallationForRepository はワークスペース ws の App の記録済みのインストールのうち、リポジトリ fullName(owner/repo)の
// owner のアカウントのものの ID を返す(Commenter と同じ引き方)。App・インストールが無い・連携が無効なら ErrNotFound。
//
// 読み取りのスコープの例外: 生のワークスペース ID で App とインストールを読み、権限を確かめない。主体を持たない worker の
// 自動修正の処理(appautofix.AutofixProcessor)だけが、依頼のワークスペースで、GitHub の API を呼ぶインストールを決めるのに
// 呼ぶ(作業リポジトリの登録のインストールは、App を入れ直した後に古いことがあるため)。読んだ値を利用者に返さない。
func (s *Service) InstallationForRepository(ctx context.Context, ws workspace.ID, fullName string) (int64, error) {
	if err := s.requireApps(); err != nil {
		return 0, err
	}
	app, _, err := s.repo.FindApp(ctx, ws)
	if err != nil {
		return 0, err
	}
	return installationByOwner(ctx, s.repo, app.Registration, fullName)
}

// RepositoryChoice はプロジェクトの作業するリポジトリに選べる GitHub のリポジトリ。InstallationID はそのリポジトリが
// 見えるインストール。
type RepositoryChoice struct {
	ID             int64
	FullName       string
	Private        bool
	InstallationID int64
}

// Repositories はワークスペースの App で見えるリポジトリを名前の順に返す(プロジェクトを作れるメンバー。閲覧者は
// ErrForbidden)。App が無い・連携が無効なら空。GitHub の API はトランザクションの外で呼ぶ。
func (s *Service) Repositories(ctx context.Context, actor user.ID, ws workspace.ID) ([]RepositoryChoice, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	if err := scope.Require(access.PermProjectCreate); err != nil {
		return nil, err
	}
	choices, _, err := s.repositoryChoices(ctx, ws)
	return choices, err
}

// ResolveRepository はワークスペースの App で見えるリポジトリから、名前 fullName(大文字小文字を区別しない)のものを
// 返す。権限は見ない(呼び出し側が確かめる)。App が無い・連携が無効なら ErrValidation(github not configured)、
// 見つからなければ ErrValidation(unknown repository)。GitHub の API を呼ぶので、トランザクションの外で呼ぶ。
func (s *Service) ResolveRepository(ctx context.Context, ws workspace.ID, fullName string) (RepositoryChoice, error) {
	name := strings.TrimSpace(fullName)
	return s.resolveRepository(ctx, ws, func(c RepositoryChoice) bool { return strings.EqualFold(c.FullName, name) })
}

// ResolveRepositoryByID は ResolveRepository と同じ読み方で、名前によらず GitHub のリポジトリの ID が id のものを返す。
//
// 読み取りのスコープの例外: 生のワークスペース ID で App を読み、権限を確かめない。主体を持たずスコープを作れない agent の
// エージェントの道具が登録したリポジトリを使うとき(appproject.WorkRepoService.Relink)が、run のワークスペースで呼ぶ。
// ほかに同じ Service の OpenIssues・Issue が、登録のインストールが古いときに今のインストールを引くのに呼ぶ(呼び出し元の
// 確かめ方は OpenIssues の doc)。返した値を利用者に返さない。
func (s *Service) ResolveRepositoryByID(ctx context.Context, ws workspace.ID, id int64) (RepositoryChoice, error) {
	return s.resolveRepository(ctx, ws, func(c RepositoryChoice) bool { return c.ID == id })
}

// HasInstallation は installation が、ワークスペース ws の今の実装用の App のインストールとして記録されているかを返す。
// App が無ければ false。DB だけを読み、GitHub は呼ばない。
//
// 読み取りのスコープの例外: ResolveRepositoryByID と同じ(OpenIssues・Issue も、登録のインストールが今のものかを見るのに呼ぶ)。
func (s *Service) HasInstallation(ctx context.Context, ws workspace.ID, installation int64) (bool, error) {
	app, _, err := s.repo.FindApp(ctx, ws)
	if err == nil {
		_, err = s.repo.FindInstallation(ctx, app.Registration, github.InstallationID(installation))
	}
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// resolveRepository はワークスペースの App で見えるリポジトリから、match に合う最初のものを返す。
func (s *Service) resolveRepository(ctx context.Context, ws workspace.ID, match func(RepositoryChoice) bool) (RepositoryChoice, error) {
	choices, configured, err := s.repositoryChoices(ctx, ws)
	if err != nil {
		return RepositoryChoice{}, err
	}
	if !configured {
		return RepositoryChoice{}, fmt.Errorf("%w: github not configured", domain.ErrValidation)
	}
	if i := slices.IndexFunc(choices, match); i >= 0 {
		return choices[i], nil
	}
	return RepositoryChoice{}, fmt.Errorf("%w: unknown repository", domain.ErrValidation)
}

// repositoryChoices は GitHub から App の持ち主のインストールを読み、それぞれのリポジトリをまとめて名前の順に返す。
// App が無い・連携が無効なら configured が false で、空の一覧を返す。インストールは保存済みのものではなく GitHub から
// 読む(主体なしでワークスペースの行を読まずに済み、登録の直前の状態で確かめられる)。読む間に消えたインストールは
// 飛ばす。App のインストールの一覧の 404(App が GitHub に無い)は、ErrNotFound のまま返さず(App の登録が無いことや、
// 利用者からは見えないことと区別するため)、github.ErrRejected にする(エージェントの道具が呼び直し続けないため)。
func (s *Service) repositoryChoices(ctx context.Context, ws workspace.ID) ([]RepositoryChoice, bool, error) {
	api, app, err := s.apiFor(ctx, ws)
	if errors.Is(err, domain.ErrNotFound) {
		return []RepositoryChoice{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	ins, err := api.AppInstallations(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, false, fmt.Errorf("%w: list github app installations: %v", github.ErrRejected, err)
	}
	if err != nil {
		return nil, false, err
	}
	out := []RepositoryChoice{}
	for _, in := range ownedInstallations(app, ins) {
		repos, err := api.InstallationRepositories(ctx, int64(in.ID))
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		for _, r := range repos {
			out = append(out, RepositoryChoice{ID: int64(r.ID), FullName: r.FullName, Private: r.Private, InstallationID: int64(in.ID)})
		}
	}
	slices.SortFunc(out, func(a, b RepositoryChoice) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.FullName), strings.ToLower(b.FullName)), cmp.Compare(a.ID, b.ID))
	})
	return out, true, nil
}

// WebhookKey は登録 id の App の Webhook の secret と、App のワークスペースを返す(Webhook の受け口が署名を確かめる)。
// App が無い・Webhook を使わないレビュー用の App・連携が無効なら ErrNotFound。secret は署名を確かめるためだけに使い、
// ログにも応答にも出さない。
func (s *Service) WebhookKey(ctx context.Context, id github.AppRegistrationID) ([]byte, workspace.ID, error) {
	if err := s.requireApps(); err != nil {
		return nil, workspace.ID{}, err
	}
	app, sealed, err := s.repo.FindAppByRegistration(ctx, id)
	if err != nil {
		return nil, workspace.ID{}, err
	}
	if app.Purpose.IsReviewer() {
		return nil, workspace.ID{}, fmt.Errorf("%w: reviewer app has no webhook", domain.ErrNotFound)
	}
	secrets, err := s.open(app.Registration, sealed)
	if err != nil {
		return nil, workspace.ID{}, err
	}
	return []byte(secrets.WebhookSecret), app.WorkspaceID, nil
}

// APIForRegistration は登録 id の App と、その API を返す。App が無ければ ErrNotFound(AppResolver)。
func (s *Service) APIForRegistration(ctx context.Context, id github.AppRegistrationID) (API, github.App, error) {
	if err := s.requireApps(); err != nil {
		return nil, github.App{}, err
	}
	app, sealed, err := s.repo.FindAppByRegistration(ctx, id)
	if err != nil {
		return nil, github.App{}, err
	}
	return s.clientFor(app, sealed)
}

func (s *Service) clientFor(app github.App, sealed []byte) (API, github.App, error) {
	secrets, err := s.open(app.Registration, sealed)
	if err != nil {
		return nil, github.App{}, err
	}
	api, err := s.apps.ForApp(app, secrets.PrivateKey)
	if err != nil {
		return nil, github.App{}, err
	}
	return api, app, nil
}

// canRegister は actor がワークスペース ws の管理者で、ws にまだ用途 purpose の App が無いことを確かめる。
func (s *Service) canRegister(ctx context.Context, actor user.ID, ws workspace.ID, purpose github.AppPurpose) error {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return err
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return err
	}
	find := s.repo.FindApp
	if purpose.IsReviewer() {
		find = s.repo.FindReviewerApp
	}
	_, _, err = find(ctx, ws)
	switch {
	case err == nil:
		return fmt.Errorf("%w: github app is already registered", domain.ErrConflict)
	case errors.Is(err, domain.ErrNotFound):
		return nil
	default:
		return err
	}
}

// seal は秘密を JSON にして封じる。追加データは登録 ID の 16 バイト(別の行に写した封を開けないため)。
func (s *Service) seal(reg github.AppRegistrationID, secrets AppSecrets) ([]byte, error) {
	plain, err := json.Marshal(sealedSecrets(secrets)) //nolint:gosec // G117: 封じる直前の秘密で、ログにも応答にも出さない。
	if err != nil {
		return nil, errors.New("marshal app secrets")
	}
	aad := uuid.UUID(reg)
	return s.sealer.Seal(plain, aad[:])
}

// open は seal で封じた秘密を開ける。エラーの文に秘密は入れない。
func (s *Service) open(reg github.AppRegistrationID, sealed []byte) (AppSecrets, error) {
	aad := uuid.UUID(reg)
	plain, err := s.sealer.Open(sealed, aad[:])
	if err != nil {
		return AppSecrets{}, fmt.Errorf("open app secrets of %s: %w", reg, err)
	}
	var v sealedSecrets
	if err := json.Unmarshal(plain, &v); err != nil {
		return AppSecrets{}, fmt.Errorf("decode app secrets of %s", reg)
	}
	return AppSecrets(v), nil
}

// newState は GitHub から戻ったときに照らし合わせる state(32 バイトの乱数を base64url)を作る。
func newState() (string, error) {
	return randomToken("generate app manifest state")
}

// newWebhookSecret は既存の App に設定する Webhook の秘密(32 バイトの乱数を base64url)を作る。
func newWebhookSecret() (string, error) {
	return randomToken("generate webhook secret")
}

// randomToken は 32 バイトの乱数を base64url(パディングなし)で返す。失敗したら failure を文にしたエラーを返す。
func randomToken(failure string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New(failure)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// noAppIntent は App の登録の intent の不在を、リクエストの前提の誤り(ErrValidation)にする。無いのは開始して
// いない・失効した・使い終えた・別の利用者のため。
func noAppIntent(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: no pending github app registration; start it again", domain.ErrValidation)
	}
	return err
}

// OpenIssues は作業するリポジトリ w の開いている Issue を、ワークスペース ws の App で GitHub から新しい順に読む
// (PR は除く)。App が無い・連携が無効なら ErrValidation(github not configured)、リポジトリが App で見えない・GitHub に
// 無い(404)なら ErrValidation(unknown repository)。Issues の読み取り権限が無いときなど、ほかの失敗は素通しする。
// 読む先は issueTarget が決め、返す Issue の RepositoryName は読むのに使った名前にする。GitHub の API を呼ぶので、
// トランザクションの外で呼ぶ。
//
// 読み取りのスコープの例外: 生のワークスペース ID で App を読み、権限を確かめない。apptask.Service の ListIssues が、
// w のプロジェクトの ProjectScope で PermTaskWrite を確かめ、w をそのスコープで読んだ後にだけ呼ぶ。作業するリポジトリを
// 登録した時点で、そのプロジェクトのタスクを書ける人にはリポジトリの中身(エージェントの作業を含む)を見せることに
// なっているので、その人に Issue を見せても見せる範囲は広がらない。
func (s *Service) OpenIssues(ctx context.Context, ws workspace.ID, w project.WorkRepository) ([]github.IssueObservation, error) {
	api, installation, fullName, err := s.issueTarget(ctx, ws, w)
	if err != nil {
		return nil, err
	}
	issues, err := api.OpenIssues(ctx, installation, fullName)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("%w: unknown repository", domain.ErrValidation)
	}
	if err != nil {
		return nil, err
	}
	for i := range issues {
		issues[i].RepositoryName = fullName
	}
	return issues, nil
}

// Issue は作業するリポジトリ w の Issue number を、ワークスペース ws の App で GitHub から読む(PR のときも返す)。
// App が無い・連携が無効なら ErrValidation(github not configured)、リポジトリが App で見えなければ ErrValidation
// (unknown repository)。Issue が無い・消された(404・410)、または別のリポジトリへ移された(GitHub が転送先の、番号の
// 違う Issue を返す)なら ErrValidation(unknown issue)。ほかの失敗は素通しする。RepositoryName は OpenIssues と同じ。
// GitHub の API を呼ぶので、トランザクションの外で呼ぶ。
//
// 読み取りのスコープの例外: OpenIssues と同じ理由で、apptask.Service の ImportIssue が、w のプロジェクトの ProjectScope で
// PermTaskWrite を確かめ、w をそのスコープで読んだ後にだけ呼ぶ。
func (s *Service) Issue(ctx context.Context, ws workspace.ID, w project.WorkRepository, number int) (github.IssueObservation, error) {
	api, installation, fullName, err := s.issueTarget(ctx, ws, w)
	if err != nil {
		return github.IssueObservation{}, err
	}
	issue, err := api.Issue(ctx, installation, fullName, number)
	if errors.Is(err, domain.ErrNotFound) {
		return github.IssueObservation{}, fmt.Errorf("%w: unknown issue", domain.ErrValidation)
	}
	if err != nil {
		return github.IssueObservation{}, err
	}
	if issue.Number != number {
		return github.IssueObservation{}, fmt.Errorf("%w: unknown issue", domain.ErrValidation)
	}
	issue.RepositoryName = fullName
	return issue, nil
}

// issueTarget は作業するリポジトリ w の Issue を読む API・インストール・名前を返す。App が無い・連携が無効なら
// ErrValidation(github not configured)。登録のインストールが今の App のものとして記録されていれば、登録の
// インストールと名前で読む。記録されていなければ(App を入れ直した後で登録が古い)、GitHub のリポジトリの ID で
// 今のインストールと名前を引く(App で見えなければ ErrValidation の unknown repository)。登録は書き換えない
// (つなぎ直しは agent の appproject.WorkRepoService.Relink だけが行う)。
func (s *Service) issueTarget(ctx context.Context, ws workspace.ID, w project.WorkRepository) (API, int64, string, error) {
	api, _, err := s.apiFor(ctx, ws)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, 0, "", fmt.Errorf("%w: github not configured", domain.ErrValidation)
	}
	if err != nil {
		return nil, 0, "", err
	}
	current, err := s.HasInstallation(ctx, ws, w.InstallationID)
	if err != nil {
		return nil, 0, "", err
	}
	if current {
		return api, w.InstallationID, w.FullName, nil
	}
	repo, err := s.ResolveRepositoryByID(ctx, ws, w.GitHubRepositoryID)
	if err != nil {
		return nil, 0, "", err
	}
	return api, repo.InstallationID, repo.FullName, nil
}
