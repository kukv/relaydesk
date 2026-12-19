// Package appuser は利用者の登録とセッション同期のユースケース。
package appuser

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

type Service struct {
	repo            Repository
	tx              app.TxRunner
	bootstrapAdmins []user.AuthSubject
}

func NewService(repo Repository, tx app.TxRunner, bootstrapAdmins []user.AuthSubject) *Service {
	return &Service{repo: repo, tx: tx, bootstrapAdmins: slices.Clone(bootstrapAdmins)}
}

// Resolve は subject に対応する利用者を返す。未登録は domain.ErrNotFound をそのまま返す。
// サービスアカウントはログインできないので ErrForbidden。
func (s *Service) Resolve(ctx context.Context, sub user.AuthSubject) (user.User, error) {
	u, err := s.repo.FindBySubject(ctx, sub)
	if err != nil {
		return user.User{}, err
	}
	if u.IsServiceAccount() {
		return user.User{}, fmt.Errorf("%w: service account cannot sign in", domain.ErrForbidden)
	}
	return u, nil
}

// SyncSession は未登録なら登録し、登録済みならプロフィールを更新する。サービスアカウントは ErrForbidden(何も書かない)。
// システム管理者が 1 人もいないときだけ、bootstrap の subject をシステム管理者にする。
// 同じ subject の初回ログインが同時に来て一意制約に負けたときは、トランザクションを張り直して更新に回る。
func (s *Service) SyncSession(ctx context.Context, sub user.AuthSubject, p user.Profile) (user.User, error) {
	u, err := s.syncOnce(ctx, sub, p)
	if errors.Is(err, domain.ErrConflict) {
		// 失敗したトランザクションは使えないので、新しいトランザクションで引き直す。
		return s.syncOnce(ctx, sub, p)
	}
	return u, err
}

func (s *Service) syncOnce(ctx context.Context, sub user.AuthSubject, p user.Profile) (user.User, error) {
	var synced user.User
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		u, err := s.repo.FindBySubjectForUpdate(ctx, sub)
		switch {
		case err == nil && u.IsServiceAccount():
			return fmt.Errorf("%w: service account cannot sign in", domain.ErrForbidden)
		case err == nil:
			u = u.UpdateProfile(p)
		case errors.Is(err, domain.ErrNotFound):
			u = user.Register(sub, p)
		default:
			return err
		}
		if !u.SystemAdmin && slices.Contains(s.bootstrapAdmins, sub) {
			n, err := s.repo.CountSystemAdmins(ctx)
			if err != nil {
				return err
			}
			if n == 0 {
				u = u.GrantSystemAdmin()
			}
		}
		if err := s.repo.Save(ctx, u); err != nil {
			return err
		}
		synced = u
		return nil
	})
	if err != nil {
		return user.User{}, err
	}
	return synced, nil
}

// ListSystemAdmins はシステム管理者の一覧を返す。actor がシステム管理者でなければ ErrForbidden。
func (s *Service) ListSystemAdmins(ctx context.Context, actor user.ID) ([]user.User, error) {
	if err := s.requireAdmin(ctx, actor); err != nil {
		return nil, err
	}
	return s.repo.ListSystemAdmins(ctx)
}

// AddSystemAdmin は確認済みのメールアドレスを持つ利用者をシステム管理者にする。いなければ ErrNotFound。
// すでに管理者なら何もせずその利用者を返す。
func (s *Service) AddSystemAdmin(ctx context.Context, actor user.ID, email user.Email) (user.User, error) {
	var added user.User
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		// 管理者の行をロックして読み、権限の確認から書き込みまでの間に actor が外されないようにする。
		admins, err := s.repo.LockSystemAdmins(ctx)
		if err != nil {
			return err
		}
		if !containsUser(admins, actor) {
			return fmt.Errorf("%w: system admin required", domain.ErrForbidden)
		}
		found, err := s.repo.FindByVerifiedEmail(ctx, email)
		if err != nil {
			return err
		}
		// プロフィール同期との競合で古い値を書き戻さないよう、行をロックして読み直す。
		target, err := s.repo.FindBySubjectForUpdate(ctx, found.Subject)
		if err != nil {
			return err
		}
		if !target.SystemAdmin {
			target = target.GrantSystemAdmin()
			if err := s.repo.Save(ctx, target); err != nil {
				return err
			}
		}
		added = target
		return nil
	})
	if err != nil {
		return user.User{}, err
	}
	return added, nil
}

// RemoveSystemAdmin は target からシステム管理者の権限を外す。最後の 1 人を外そうとすると ErrConflict。
// 管理者の行を FOR UPDATE で読んでから残り人数を数えるので、2 人が同時に互いを外しても 0 人にならない。
func (s *Service) RemoveSystemAdmin(ctx context.Context, actor, target user.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		admins, err := s.repo.LockSystemAdmins(ctx)
		if err != nil {
			return err
		}
		if !containsUser(admins, actor) {
			return fmt.Errorf("%w: system admin required", domain.ErrForbidden)
		}
		i := slices.IndexFunc(admins, func(u user.User) bool { return u.ID == target })
		if i < 0 {
			return fmt.Errorf("%w: system admin", domain.ErrNotFound)
		}
		revoked, err := admins[i].RevokeSystemAdmin(len(admins) - 1)
		if err != nil {
			return err
		}
		return s.repo.Save(ctx, revoked)
	})
}

// requireAdmin は actor を保存先から読み直し、システム管理者でなければ ErrForbidden を返す。
func (s *Service) requireAdmin(ctx context.Context, actor user.ID) error {
	u, err := s.repo.FindByID(ctx, actor)
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: system admin required", domain.ErrForbidden)
	}
	if err != nil {
		return err
	}
	if !u.SystemAdmin {
		return fmt.Errorf("%w: system admin required", domain.ErrForbidden)
	}
	return nil
}

func containsUser(users []user.User, id user.ID) bool {
	return slices.ContainsFunc(users, func(u user.User) bool { return u.ID == id })
}
