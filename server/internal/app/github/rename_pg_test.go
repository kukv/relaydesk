package appgithub_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

// 鍵の入れ替えがコミットする前に、改名の保存が登録をロックしに来たら、入れ替えを待ち、入れ替えた鍵と値を上書きしない。
func TestAppBots_RenamedDuringRotation(t *testing.T) {
	e := newIngestPG(t)
	ctx := context.Background()
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	aad := uuid.UUID(e.reg)
	sealed, err := box.Seal([]byte(`{"client_secret":"cs","private_key":"old","webhook_secret":"wold"}`), aad[:])
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := e.gh.FindApp(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.gh.UpdateApp(ctx, before, sealed); err != nil {
		t.Fatal(err)
	}
	api := &githubtest.API{Renamed: renamedTo(before, "new-app"), Bots: map[string]github.ReviewApp{"new-app": {UserID: 100}}}
	rotated := renamedTo(before, "newer-app")
	rotated.ClientID = "Iv1.rotated"
	service := func(tx app.TxRunner) *appgithub.Service {
		return appgithub.NewService(appgithub.Deps{
			Repo: e.gh, Scopes: e.workspaces, Tx: tx, Events: &apptest.Recorder{}, Sealer: box, Now: time.Now,
			Apps:   &githubtest.Apps{API: api, Inspected: rotated},
			Config: appgithub.Settings{WebURL: "https://github.example", PublicURL: "https://relaydesk.example"},
		})
	}
	type result struct {
		bot int64
		err error
	}
	looked := make(chan result, 1)
	holding := service(holdTx{TxRunner: e.tx, beforeCommit: func() {
		go func() {
			bot, _, err := service(e.tx).AppBots(ctx, e.ws, 1)
			looked <- result{bot, err}
		}()
		e.waitBlocked(t)
	}})
	if _, _, err := holding.RotatePrivateKey(ctx, e.owner.ID, e.ws, github.PurposeImplementer, newPEM); err != nil {
		t.Fatal(err)
	}
	if r := <-looked; r.err != nil || r.bot != 100 {
		t.Errorf("AppBots = %+v, want 100", r)
	}
	got, sealed, err := e.gh.FindApp(ctx, e.ws)
	if err != nil || got.Slug != "newer-app" || got.ClientID != "Iv1.rotated" {
		t.Errorf("app = %+v, %v, want the rotated one", got, err)
	}
	plain, err := box.Open(sealed, aad[:])
	if err != nil {
		t.Fatal(err)
	}
	var secrets map[string]string
	if err := json.Unmarshal(plain, &secrets); err != nil {
		t.Fatal(err)
	}
	if secrets["private_key"] == "old" || secrets["webhook_secret"] == "wold" {
		t.Error("入れ替えた秘密が古い値に戻った")
	}
}
