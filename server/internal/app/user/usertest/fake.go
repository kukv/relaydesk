// Package usertest は利用者ユースケースと HTTP のテストで共有するインメモリのフェイクを提供する。
package usertest

import (
	"context"
	"fmt"
	"sort"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// Tx は fn を呼ぶだけの app.TxRunner。app.AfterCommit で登録した処理は、fn が成功したときだけ呼ぶ。
type Tx struct{}

func (Tx) InTx(ctx context.Context, fn func(context.Context) error) error {
	actx, runAfterCommit := app.WithAfterCommit(ctx)
	if err := fn(actx); err != nil {
		return err
	}
	runAfterCommit()
	return nil
}

// Users は appuser.Repository のインメモリ実装。
type Users struct {
	byID map[user.ID]user.User
	seq  map[user.ID]int // 最後に保存された順
	n    int
}

func NewUsers() *Users {
	return &Users{byID: map[user.ID]user.User{}, seq: map[user.ID]int{}}
}

func (f *Users) FindBySubject(_ context.Context, sub user.AuthSubject) (user.User, error) {
	for _, u := range f.byID {
		if u.Subject == sub {
			return u, nil
		}
	}
	return user.User{}, fmt.Errorf("%w: user", domain.ErrNotFound)
}

func (f *Users) FindBySubjectForUpdate(ctx context.Context, sub user.AuthSubject) (user.User, error) {
	return f.FindBySubject(ctx, sub)
}

func (f *Users) FindByID(_ context.Context, id user.ID) (user.User, error) {
	u, ok := f.byID[id]
	if !ok {
		return user.User{}, fmt.Errorf("%w: user", domain.ErrNotFound)
	}
	return u, nil
}

func (f *Users) FindByVerifiedEmail(_ context.Context, email user.Email) (user.User, error) {
	var found user.User
	best := -1
	for id, u := range f.byID {
		if e, ok := u.Profile.VerifiedEmail(); ok && e == email && f.seq[id] > best {
			found, best = u, f.seq[id]
		}
	}
	if best < 0 {
		return user.User{}, fmt.Errorf("%w: user", domain.ErrNotFound)
	}
	return found, nil
}

func (f *Users) Save(_ context.Context, u user.User) error {
	for id, other := range f.byID {
		if other.Subject == u.Subject && id != u.ID {
			return fmt.Errorf("%w: subject already registered", domain.ErrConflict)
		}
	}
	// 保存先と同じく、サービスアカウントの印は作るときだけ書く。
	if old, ok := f.byID[u.ID]; ok {
		u.ServiceAccount = old.ServiceAccount
	}
	f.n++
	f.byID[u.ID] = u
	f.seq[u.ID] = f.n
	return nil
}

// CreateIfSubjectAbsent は同じ subject の利用者がいなければ u を足す。
func (f *Users) CreateIfSubjectAbsent(ctx context.Context, u user.User) (bool, error) {
	if _, err := f.FindBySubject(ctx, u.Subject); err == nil {
		return false, nil
	}
	return true, f.Save(ctx, u)
}

func (f *Users) CountSystemAdmins(ctx context.Context) (int, error) {
	admins, _ := f.ListSystemAdmins(ctx)
	return len(admins), nil
}

func (f *Users) ListSystemAdmins(_ context.Context) ([]user.User, error) {
	out := []user.User{}
	for _, u := range f.byID {
		if u.SystemAdmin {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return f.seq[out[i].ID] < f.seq[out[j].ID] })
	return out, nil
}

func (f *Users) ListDisabled(_ context.Context) ([]user.User, error) {
	out := []user.User{}
	for _, u := range f.byID {
		if u.Disabled() {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return f.seq[out[i].ID] < f.seq[out[j].ID] })
	return out, nil
}

func (f *Users) LockSystemAdmins(ctx context.Context) ([]user.User, error) {
	return f.ListSystemAdmins(ctx)
}
