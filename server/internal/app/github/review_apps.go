package appgithub

import (
	"context"
	"errors"
	"fmt"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// AddReviewApp は、エージェントがレビューを読んでよい App にスラッグ slug の App を足す(管理者だけ)。ワークスペースの
// App が無い・連携が無効なら ErrNotFound、インストールが無い・GitHub にその App の Bot が無いなら ErrValidation、
// すでにあれば ErrConflict。GitHub の API はトランザクションの外で呼び、権限はトランザクションの中で確かめ直す。
func (s *Service) AddReviewApp(ctx context.Context, actor user.ID, ws workspace.ID, slug string) (github.ReviewApp, error) {
	if err := s.requireApps(); err != nil {
		return github.ReviewApp{}, err
	}
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return github.ReviewApp{}, err
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return github.ReviewApp{}, err
	}
	if slug, err = github.ParseReviewAppSlug(slug); err != nil {
		return github.ReviewApp{}, err
	}
	api, _, err := s.apiFor(ctx, ws)
	if err != nil {
		return github.ReviewApp{}, err
	}
	ins, err := s.repo.AppInstallations(ctx, scope)
	if err != nil {
		return github.ReviewApp{}, err
	}
	if len(ins) == 0 {
		return github.ReviewApp{}, fmt.Errorf("%w: github app is not installed", domain.ErrValidation)
	}
	bot, err := api.ReviewBot(ctx, int64(ins[0].ID), slug)
	if errors.Is(err, domain.ErrNotFound) {
		// 入力の誤りなので、ワークスペースの App が無いことの ErrNotFound と分ける。
		return github.ReviewApp{}, fmt.Errorf("%w: unknown github app", domain.ErrValidation)
	}
	if err != nil {
		return github.ReviewApp{}, err
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		return s.repo.SaveReviewApp(ctx, ws, bot, actor)
	})
	if err != nil {
		return github.ReviewApp{}, err
	}
	return bot, nil
}

// RemoveReviewApp は、エージェントがレビューを読んでよい App から Bot の user.id が userID のものを外す(管理者だけ)。
// 無ければ ErrNotFound。一覧は App の登録を消しても残るので、App が無くても外せる。
func (s *Service) RemoveReviewApp(ctx context.Context, actor user.ID, ws workspace.ID, userID int64) error {
	if err := s.requireApps(); err != nil {
		return err
	}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		return s.repo.DeleteReviewApp(ctx, ws, userID)
	})
}

// ReviewAppsForWorkspace はワークスペース ws で、エージェントがレビューを読んでよい App を返す。
//
// 読み取りのスコープの例外: 生のワークスペース ID で読み、権限を確かめない。主体を持たずスコープを作れない worker の
// エージェントの道具(PR のレビューの読み取り)だけが、run のワークスペースで呼ぶ。読んだ値を利用者に返さない。
func (s *Service) ReviewAppsForWorkspace(ctx context.Context, ws workspace.ID) ([]github.ReviewApp, error) {
	return s.repo.ReviewApps(ctx, ws)
}
