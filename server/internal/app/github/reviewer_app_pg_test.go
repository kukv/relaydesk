package appgithub_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

// holdTx は、fn が終わってからコミットするまでの間に beforeCommit を呼ぶ。
type holdTx struct {
	app.TxRunner
	beforeCommit func()
}

func (h holdTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	return h.TxRunner.InTx(ctx, func(ctx context.Context) error {
		if err := fn(ctx); err != nil {
			return err
		}
		h.beforeCommit()
		return nil
	})
}

// レビュー用の登録がコミットする前に実装用の削除が始まっても、削除は登録を待ち、レビュー用も消す。レビュー用だけが
// 残らない。
func TestCompleteReviewerApp_ConcurrentDeleteApp(t *testing.T) {
	e := newIngestPG(t)
	ctx := context.Background()
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	apps := &githubtest.Apps{
		Code: "good",
		App: github.App{
			AppID: 2, Slug: "your-reviewer", Name: "your-reviewer",
			Owner: github.Account{ID: 100, Login: "acct-a", Type: github.AccountOrganization},
		},
		Secrets: appgithub.AppSecrets{ClientSecret: "client-secret", PrivateKey: testPEM},
	}
	service := func(tx app.TxRunner) *appgithub.Service {
		return appgithub.NewService(appgithub.Deps{
			Repo: e.gh, Scopes: e.workspaces, Tx: tx, Events: &apptest.Recorder{}, Apps: apps, Sealer: box, Now: time.Now,
			Config: appgithub.Settings{WebURL: "https://github.example", PublicURL: "https://relaydesk.example"},
		})
	}
	svc := service(e.tx)
	u, _, err := svc.StartReviewerAppManifest(ctx, e.owner.ID, e.ws, reviewerName)
	if err != nil {
		t.Fatal(err)
	}

	deleted := make(chan error, 1)
	holding := service(holdTx{TxRunner: e.tx, beforeCommit: func() {
		go func() { deleted <- svc.DeleteApp(ctx, e.owner.ID, e.ws) }()
		e.waitBlocked(t)
	}})
	if _, err := holding.CompleteAppManifest(ctx, e.owner.ID, "good", stateOf(t, u)); err != nil {
		t.Errorf("complete: %v", err)
	}
	if err := <-deleted; err != nil {
		t.Errorf("delete: %v", err)
	}
	if _, _, err := e.gh.FindApp(ctx, e.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("implementer after delete: err = %v, want ErrNotFound", err)
	}
	if a, _, err := e.gh.FindReviewerApp(ctx, e.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("reviewer without implementer = %+v, %v, want ErrNotFound", a, err)
	}
}

// waitBlocked は、ほかの接続がロックを待つまで待つ。
func (e ingestPG) waitBlocked(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var n int64
		err := e.tx.DB.Raw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").
			Scan(&n).Error
		if err != nil {
			t.Error(err)
			return
		}
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("no transaction is waiting for a lock")
}
