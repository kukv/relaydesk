package appgithub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// StartReviewerAppManifest はレビュー用の App の登録を始める(管理者だけ)。StartAppManifest と同じく intent を書き、GitHub で
// App を作る画面の URL と Manifest を返す。実装用の App が無ければ ErrValidation、レビュー用がすでにあれば ErrConflict。
// 持ち主のアカウントは実装用の App のものを使い、入力から取らない。
func (s *Service) StartReviewerAppManifest(ctx context.Context, actor user.ID, ws workspace.ID, name string) (string, string, error) {
	if err := s.requireApps(); err != nil {
		return "", "", err
	}
	// 権限を入力より先に確かめる(StartAppManifest と同じ)。
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return "", "", err
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return "", "", err
	}
	if name, err = github.ParseAppName(name); err != nil {
		return "", "", err
	}
	implementer, _, err := s.repo.FindApp(ctx, ws)
	if err != nil {
		return "", "", noImplementerApp(err)
	}
	return s.startManifest(ctx, actor, ws, github.PurposeReviewer, implementer.Owner.Type, implementer.Owner.Login, name)
}

// DeleteReviewerApp はレビュー用の App の登録を消す(管理者だけ)。無ければ ErrNotFound。実装用の App と、GitHub の App は残る。
func (s *Service) DeleteReviewerApp(ctx context.Context, actor user.ID, ws workspace.ID) error {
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
		app, _, err := s.repo.FindReviewerApp(ctx, ws)
		if err != nil {
			return err
		}
		reg = app.Registration
		return s.repo.DeleteReviewerApp(ctx, ws)
	})
	if err != nil {
		return err
	}
	s.apps.Forget(reg)
	return nil
}

// HasReviewerApp はワークスペース ws にレビュー用の App が登録されているかを返す。DB だけを読み、GitHub は呼ばない。
//
// 読み取りのスコープの例外: 生のワークスペース ID を受ける。appagentrun.Service が、メンバーのスコープで権限を確かめた後に、
// そのワークスペースで呼ぶ(自動レビューの設定の読み書き)。App の中身は返さない。
func (s *Service) HasReviewerApp(ctx context.Context, ws workspace.ID) (bool, error) {
	if !s.appsEnabled() {
		return false, nil
	}
	_, _, err := s.repo.FindReviewerApp(ctx, ws)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// requireSameOwner は、レビュー用として登録する App app のワークスペースに実装用の App があり、持ち主が同じであることを
// 確かめ、実装用の行をコミットまで押さえる(無い・違うなら ErrValidation)。押さえるのは、確かめてから保存するまでの間に、
// 実装用が違う持ち主のものに替わらないようにするため(登録した後で実装用が消え、レビュー用だけが残るのはよい)。ロック順は、
// 実装用の App → intent(Repository.DeleteApp と同じ)なので、トランザクションの最初に呼ぶ。
func (s *Service) requireSameOwner(ctx context.Context, app github.App) error {
	implementer, err := s.repo.LockAppShared(ctx, app.WorkspaceID)
	if err != nil {
		return noImplementerApp(err)
	}
	if !app.SameOwner(implementer) {
		return fmt.Errorf("%w: reviewer app must have the same owner as the workspace's github app", domain.ErrValidation)
	}
	return nil
}

// noImplementerApp は実装用の App の不在を、リクエストの前提の誤り(ErrValidation)にする。
func noImplementerApp(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: register the workspace's github app first", domain.ErrValidation)
	}
	return err
}

// ReviewerForRepository は、リポジトリ repo(GitHub のリポジトリ ID)にレビューを書くための、レビュー用の App の API と
// インストールを返す。インストールは DB の記録ではなく GitHub から読む(レビュー用の App はポーリングしないので、記録は
// 設定の画面を開いたときしか新しくならない)。実装用の App の持ち主でないアカウントのインストールは使わない。
// レビュー用か実装用の App の登録が無ければ domain.ErrNotFound、あってもそのリポジトリが見える、実装用の持ち主の
// インストールが無ければ(2 つの App の持ち主が違うときも)ErrReviewerNotInstalled。GitHub の
// 一時的な失敗・権限の不足は、そのまま(ErrReviewerNotInstalled にしない)返す。
//
// 読み取りのスコープの例外: 生のワークスペース ID で App を読み、権限を確かめない。主体を持たずスコープを作れない agent の
// エージェントの道具(submit_review)とレビューの流れだけが、run のワークスペースで呼ぶ。返した API を利用者に返さない。
func (s *Service) ReviewerForRepository(ctx context.Context, ws workspace.ID, repo int64) (API, int64, error) {
	if err := s.requireApps(); err != nil {
		return nil, 0, err
	}
	reviewer, sealed, err := s.repo.FindReviewerApp(ctx, ws)
	if err != nil {
		return nil, 0, err
	}
	implementer, _, err := s.repo.FindApp(ctx, ws)
	if err != nil {
		return nil, 0, err
	}
	api, _, err := s.clientFor(reviewer, sealed)
	if err != nil {
		return nil, 0, err
	}
	ins, err := api.AppInstallations(ctx)
	if err != nil {
		return nil, 0, err
	}
	for _, in := range ins {
		if !implementer.Owns(in) {
			continue
		}
		repos, err := api.InstallationRepositories(ctx, int64(in.ID))
		if errors.Is(err, domain.ErrNotFound) {
			continue // 読む間に消えたインストール。App が無いこと(ErrNotFound)と取り違えない。
		}
		if err != nil {
			return nil, 0, err
		}
		if slices.ContainsFunc(repos, func(r github.Repository) bool { return int64(r.ID) == repo }) {
			return api, int64(in.ID), nil
		}
	}
	return nil, 0, fmt.Errorf("%w: repository %d", ErrReviewerNotInstalled, repo)
}

// AppBots は実装用の App とレビュー用の App の Bot の user.id を、実装用のインストール installation で引く(Bot の
// ユーザーは GitHub の公開の情報なので、どちらの App のインストールでも引ける)。レビュー用の App が無ければ(GitHub に
// 無いときも)reviewer は 0。GitHub で引けなければ、どちらの App かを持つ AppBotError。
//
// 読み取りのスコープの例外: ReviewerForRepository と同じ。エージェントの道具では、submit_review(PR の投稿者と書いたレビューを
// 確かめる)が、レビューの流れでは、人の頼んだレビューで見る PR の投稿者を確かめるのに呼ぶ。
func (s *Service) AppBots(ctx context.Context, ws workspace.ID, installation int64) (implementer, reviewer int64, err error) {
	api, app, err := s.apiFor(ctx, ws)
	if err != nil {
		return 0, 0, err
	}
	if implementer, err = s.appBot(ctx, api, app, api, installation); err != nil {
		return 0, 0, err
	}
	if reviewer, err = s.reviewerBot(ctx, api, ws, installation); err != nil {
		return 0, 0, err
	}
	return implementer, reviewer, nil
}

// ReviewerBot はレビュー用の App の Bot の user.id だけを、AppBots と同じく実装用のインストール installation で引く。レビュー用の
// App が無ければ(GitHub に無いときも)0。登録が無いワークスペースでは GitHub を呼ばない。
//
// 読み取りのスコープの例外: ReviewerForRepository と同じ。エージェントの道具の read_pull_request(レビュー用の App のレビューを
// 通す)だけが呼ぶ。
func (s *Service) ReviewerBot(ctx context.Context, ws workspace.ID, installation int64) (int64, error) {
	api, _, err := s.apiFor(ctx, ws)
	if err != nil {
		return 0, err
	}
	return s.reviewerBot(ctx, api, ws, installation)
}

// reviewerBot は ws のレビュー用の App の Bot の user.id を、実装用の App の api で引く。App が無ければ 0。
func (s *Service) reviewerBot(ctx context.Context, api API, ws workspace.ID, installation int64) (int64, error) {
	app, sealed, err := s.repo.FindReviewerApp(ctx, ws)
	if errors.Is(err, domain.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	own, _, err := s.clientFor(app, sealed)
	if err != nil {
		return 0, err
	}
	bot, err := s.appBot(ctx, own, app, api, installation)
	if errors.Is(err, domain.ErrNotFound) {
		slog.WarnContext(ctx, "reviewer app not found on github", "registration", app.Registration.String(), "error", err)
		return 0, nil
	}
	return bot, err
}

// appBot は App app の Bot の user.id を、API lookup のインストール installation で引く。own は app の API。Bot はスラッグで
// しか引けず、改名で空いた古いスラッグは他人の App が取りうる(404 にならず別人の Bot が返る)ので、引くたびに GitHub から
// App を読んで今のスラッグを使う。読めなければ、登録のスラッグで代わりに引かずに失敗させる。
func (s *Service) appBot(ctx context.Context, own API, app github.App, lookup API, installation int64) (int64, error) {
	current, err := s.refreshApp(ctx, own, app)
	if err != nil {
		return 0, AppBotError{Purpose: app.Purpose, Slug: app.Slug, Err: err}
	}
	bot, err := lookup.ReviewBot(ctx, installation, current.Slug)
	if err != nil {
		return 0, AppBotError{Purpose: app.Purpose, Slug: current.Slug, Err: err}
	}
	return bot.UserID, nil
}

// refreshApp は App app を GitHub から読み、改名していれば登録のスラッグ・名前・URL を新しくして、新しい値の App を返す。
// GitHub はトランザクションの外で呼び、保存は、登録をロックして読み直し、app のままのときだけ行う(読む間に鍵の入れ替え・
// 消去・再登録・別の読み直しがあれば、古いかもしれない値で上書きしない。次の読み直しで揃う)。封じた秘密は、ロックして
// 読んだものを残す。読んだ値は保存できなくても使えるので、保存の失敗はログに出すだけにする。
func (s *Service) refreshApp(ctx context.Context, api API, app github.App) (github.App, error) {
	read, err := api.App(ctx)
	if err != nil {
		return github.App{}, err
	}
	renamed := app.Renamed(read)
	if renamed == app {
		return app, nil
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		locked, sealed, err := s.repo.FindAppForUpdate(ctx, app.WorkspaceID, app.Purpose)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if locked != app {
			return nil
		}
		return s.repo.UpdateApp(ctx, renamed, sealed)
	})
	if err != nil {
		slog.WarnContext(ctx, "save renamed github app", "registration", app.Registration.String(), "error", err)
	}
	return renamed, nil
}
