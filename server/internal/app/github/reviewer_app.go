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

// requireSameOwner は、レビュー用として登録する App app のワークスペースに実装用の App があり、持ち主が同じであることを
// 確かめ、実装用の行をコミットまで押さえる(無い・違うなら ErrValidation)。ロック順は、実装用の App → intent
// (Repository.DeleteApp と同じ)なので、トランザクションの最初に呼ぶ。
func (s *Service) requireSameOwner(ctx context.Context, app github.App) error {
	implementer, err := s.repo.LockAppShared(ctx, app.WorkspaceID)
	if err != nil {
		return noImplementerApp(err)
	}
	if app.Owner.ID != implementer.Owner.ID {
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
