package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

func newUser(t *testing.T, sub, name, email string, verified bool) user.User {
	t.Helper()
	s, err := user.NewAuthSubject(sub)
	if err != nil {
		t.Fatal(err)
	}
	n, err := user.NewDisplayName(name)
	if err != nil {
		t.Fatal(err)
	}
	p := user.Profile{DisplayName: n}
	if email != "" {
		e, err := user.NewEmail(email)
		if err != nil {
			t.Fatal(err)
		}
		p.Email, p.HasEmail, p.EmailVerified = e, true, verified
	}
	return user.Register(s, p)
}

func TestUserRepository_FindBySubjectNotFound(t *testing.T) {
	repo := db.NewUserRepository(dbtest.New(t))
	s, _ := user.NewAuthSubject("nobody")
	if _, err := repo.FindBySubject(context.Background(), s); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestUserRepository_SaveAndFind(t *testing.T) {
	ctx := context.Background()
	repo := db.NewUserRepository(dbtest.New(t))
	u := newUser(t, "sub-1", "Alice", "a@example.com", true)
	if err := repo.Save(ctx, u); err != nil {
		t.Fatal(err)
	}
	// 同じ ID の再保存は上書きになり、メールが無くなっても NULL として戻る。
	u = u.UpdateProfile(newUser(t, "x", "Alice B", "", false).Profile).GrantSystemAdmin()
	if err := repo.Save(ctx, u); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindByID(ctx, u.ID)
	if err != nil || got != u {
		t.Fatalf("FindByID = %+v, %v; want %+v", got, err, u)
	}
	if n, err := repo.CountSystemAdmins(ctx); err != nil || n != 1 {
		t.Errorf("CountSystemAdmins = %d, %v", n, err)
	}
}

func TestUserRepository_SubjectUnique(t *testing.T) {
	ctx := context.Background()
	repo := db.NewUserRepository(dbtest.New(t))
	if err := repo.Save(ctx, newUser(t, "sub-1", "Alice", "", false)); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, newUser(t, "sub-1", "Alice2", "", false)); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
}

func TestUserRepository_FindByVerifiedEmail(t *testing.T) {
	ctx := context.Background()
	repo := db.NewUserRepository(dbtest.New(t))
	email, _ := user.NewEmail("shared@example.com")

	if err := repo.Save(ctx, newUser(t, "unverified", "U", "shared@example.com", false)); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FindByVerifiedEmail(ctx, email); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unverified: err = %v, want ErrNotFound", err)
	}

	older := newUser(t, "older", "Older", "shared@example.com", true)
	newer := newUser(t, "newer", "Newer", "shared@example.com", true)
	if err := repo.Save(ctx, older); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := repo.Save(ctx, newer); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindByVerifiedEmail(ctx, email)
	if err != nil || got.ID != newer.ID {
		t.Fatalf("got %+v, %v; want newer", got, err)
	}
	// older を更新すると、最後に更新された older が返る。
	time.Sleep(10 * time.Millisecond)
	if err := repo.Save(ctx, older.GrantSystemAdmin()); err != nil {
		t.Fatal(err)
	}
	got, err = repo.FindByVerifiedEmail(ctx, email)
	if err != nil || got.ID != older.ID {
		t.Fatalf("got %+v, %v; want older", got, err)
	}
}

func TestUserRepository_LockSystemAdmins(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewUserRepository(gdb)
	admin := newUser(t, "admin", "Admin", "", false).GrantSystemAdmin()
	if err := repo.Save(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, newUser(t, "member", "Member", "", false)); err != nil {
		t.Fatal(err)
	}
	err := db.Tx{DB: gdb}.InTx(ctx, func(ctx context.Context) error {
		admins, err := repo.LockSystemAdmins(ctx)
		if err != nil {
			return err
		}
		if len(admins) != 1 || admins[0].ID != admin.ID {
			t.Errorf("admins = %+v", admins)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// サービスアカウントの印は作るときだけ書き、保存し直しても消えない。
func TestUserRepository_ServiceAccountSurvivesSave(t *testing.T) {
	ctx := context.Background()
	repo := db.NewUserRepository(dbtest.New(t))
	ws := uuid.New()
	sa := user.RegisterServiceAccount(ws)
	if err := repo.Save(ctx, sa); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindBySubject(ctx, user.ServiceAccountSubject(ws))
	if err != nil || got != sa {
		t.Fatalf("FindBySubject = %+v, %v; want %+v", got, err, sa)
	}
	// 印を落とした値で保存し直しても、列は上書きしない。
	stripped := sa
	stripped.ServiceAccount = false
	if err := repo.Save(ctx, stripped); err != nil {
		t.Fatal(err)
	}
	got, err = repo.FindByID(ctx, sa.ID)
	if err != nil || !got.IsServiceAccount() {
		t.Fatalf("after re-save: %+v, %v; want a service account", got, err)
	}
	// 人の利用者は印を持たない。
	h := newUser(t, "sub-human", "Human", "", false)
	if err := repo.Save(ctx, h); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.FindByID(ctx, h.ID); err != nil || got.IsServiceAccount() {
		t.Errorf("human: %+v, %v", got, err)
	}
}
