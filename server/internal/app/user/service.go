// Package appuser は利用者の登録とセッション同期のユースケース。
package appuser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

type Service struct {
	repo            Repository
	tx              app.TxRunner
	bootstrapAdmins []user.AuthSubject
	onDisabled      []UserDisabledHook
	now             func() time.Time
}

// NewService は onDisabled を、利用者を無効にする操作と同じトランザクションの中で順に呼ぶ。
func NewService(repo Repository, tx app.TxRunner, bootstrapAdmins []user.AuthSubject, onDisabled ...UserDisabledHook) *Service {
	return &Service{repo: repo, tx: tx, bootstrapAdmins: slices.Clone(bootstrapAdmins), onDisabled: slices.Clone(onDisabled), now: time.Now}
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

// Find は ID の利用者を返す。無ければ domain.ErrNotFound。MCP の認証が、アクセストークンの利用者が無効でないかを
// 確かめるのに使う。
func (s *Service) Find(ctx context.Context, id user.ID) (user.User, error) {
	return s.repo.FindByID(ctx, id)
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
		if !containsActiveUser(admins, actor) {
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
		if !containsActiveUser(admins, actor) {
			return fmt.Errorf("%w: system admin required", domain.ErrForbidden)
		}
		i := slices.IndexFunc(admins, func(u user.User) bool { return u.ID == target })
		if i < 0 {
			return fmt.Errorf("%w: system admin", domain.ErrNotFound)
		}
		revoked, err := admins[i].RevokeSystemAdmin(activeAdminsExcept(admins, target))
		if err != nil {
			return err
		}
		return s.repo.Save(ctx, revoked)
	})
}

// ListDisabledUsers は無効の利用者の一覧を返す。actor がシステム管理者でなければ ErrForbidden。
func (s *Service) ListDisabledUsers(ctx context.Context, actor user.ID) ([]user.User, error) {
	if err := s.requireAdmin(ctx, actor); err != nil {
		return nil, err
	}
	return s.repo.ListDisabled(ctx)
}

// DisableUser は確認済みのメールアドレスを持つ利用者を無効にし、同じトランザクションの中でフックを呼ぶ。
// いなければ ErrNotFound、自分自身は ErrValidation、最後の有効なシステム管理者は ErrConflict。
// 管理者の行を FOR UPDATE で読んでから残りの有効な管理者を数えるので、2 人が同時に互いを無効にしても 0 人にならない。
func (s *Service) DisableUser(ctx context.Context, actor user.ID, email user.Email) (user.User, error) {
	var disabled user.User
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		admins, err := s.repo.LockSystemAdmins(ctx)
		if err != nil {
			return err
		}
		if !containsActiveUser(admins, actor) {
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
		target, err = target.Disable(actor, activeAdminsExcept(admins, target.ID), s.now())
		if err != nil {
			return err
		}
		if err := s.repo.Save(ctx, target); err != nil {
			return err
		}
		for _, h := range s.onDisabled {
			if err := h(ctx, target.ID); err != nil {
				return err
			}
		}
		disabled = target
		return nil
	})
	if err != nil {
		return user.User{}, err
	}
	return disabled, nil
}

// EnableUser は無効の利用者を有効に戻す。いなければ ErrNotFound。すでに有効なら何もせずその利用者を返す。
func (s *Service) EnableUser(ctx context.Context, actor, target user.ID) (user.User, error) {
	var enabled user.User
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		// 管理者の行をロックして読み、権限の確認から書き込みまでの間に actor が外されないようにする。
		admins, err := s.repo.LockSystemAdmins(ctx)
		if err != nil {
			return err
		}
		if !containsActiveUser(admins, actor) {
			return fmt.Errorf("%w: system admin required", domain.ErrForbidden)
		}
		found, err := s.repo.FindByID(ctx, target)
		if err != nil {
			return err
		}
		u, err := s.repo.FindBySubjectForUpdate(ctx, found.Subject)
		if err != nil {
			return err
		}
		u = u.Enable()
		if err := s.repo.Save(ctx, u); err != nil {
			return err
		}
		enabled = u
		return nil
	})
	if err != nil {
		return user.User{}, err
	}
	return enabled, nil
}

// requireAdmin は actor を保存先から読み直し、有効なシステム管理者でなければ ErrForbidden を返す。
func (s *Service) requireAdmin(ctx context.Context, actor user.ID) error {
	u, err := s.repo.FindByID(ctx, actor)
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: system admin required", domain.ErrForbidden)
	}
	if err != nil {
		return err
	}
	if !u.SystemAdmin || u.Disabled() {
		return fmt.Errorf("%w: system admin required", domain.ErrForbidden)
	}
	return nil
}

// containsActiveUser は users に id の有効な利用者がいれば真。無効の管理者は権限を持たない。
func containsActiveUser(users []user.User, id user.ID) bool {
	return slices.ContainsFunc(users, func(u user.User) bool { return u.ID == id && !u.Disabled() })
}

// activeAdminsExcept は admins のうち、except を除いた有効な管理者の数を返す。無効の管理者は API を使えないので数えない。
func activeAdminsExcept(admins []user.User, except user.ID) int {
	n := 0
	for _, a := range admins {
		if a.ID != except && !a.Disabled() {
			n++
		}
	}
	return n
}
