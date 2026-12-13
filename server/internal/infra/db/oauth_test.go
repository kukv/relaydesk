package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// 不在は ErrNotFound、同じ利用者 × クライアントの接続は 1 つ。
func TestOAuthRepository(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo := db.NewOAuthRepository(gdb)
	tx := db.Tx{DB: gdb}

	if _, err := repo.FindClient(ctx, oauth.NewClientID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindClient: err = %v", err)
	}
	if _, err := repo.TakeRequest(ctx, oauth.NewRequestID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("TakeRequest: err = %v", err)
	}
	if _, err := repo.FindCode(ctx, oauth.SecretHash{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindCode: err = %v", err)
	}
	if _, err := repo.FindToken(ctx, oauth.SecretHash{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindToken: err = %v", err)
	}
	if err := repo.DeleteConnection(ctx, oauth.NewConnectionID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("DeleteConnection: err = %v", err)
	}

	name, _ := oauth.NewClientName("Claude Code")
	uri, _ := oauth.NewRedirectURI("http://localhost:1234/cb")
	c, _ := oauth.RegisterClient(name, []oauth.RedirectURI{uri})
	if err := repo.CreateClient(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindClient(ctx, c.ID)
	if err != nil || got.Name != c.Name || len(got.RedirectURIs) != 1 || got.RedirectURIs[0] != uri {
		t.Errorf("FindClient = %+v, %v", got, err)
	}

	u := user.NewID()
	var first, second oauth.Connection
	if err := tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		if first, err = repo.EnsureConnection(ctx, oauth.Connect(u, c.ID, time.Now())); err != nil {
			return err
		}
		second, err = repo.EnsureConnection(ctx, oauth.Connect(u, c.ID, time.Now()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Errorf("接続が 2 つできた: %v %v", first.ID, second.ID)
	}
}
