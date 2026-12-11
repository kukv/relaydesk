// Package appuser は利用者の登録とセッション同期のユースケース。
package appuser

import (
	"context"
	"errors"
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
func (s *Service) Resolve(ctx context.Context, sub user.AuthSubject) (user.User, error) {
	return s.repo.FindBySubject(ctx, sub)
}

// SyncSession は未登録なら登録し、登録済みならプロフィールを更新する。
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
