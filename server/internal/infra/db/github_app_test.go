package db_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

func ghApp(ws access.WorkspaceScope, appID int64) github.App {
	return github.App{
		Registration: github.AppRegistrationID(uuid.Must(uuid.NewV7())), WorkspaceID: wsID(ws), AppID: appID,
		Slug: "your-app", Name: "your-app", HTMLURL: "https://github.example/apps/your-app", ClientID: "Iv1.x",
		Owner: github.Account{ID: 9, Login: "your-org", Type: github.AccountOrganization},
	}
}

// 保存した App を読める。同じワークスペースの 2 件目は ErrConflict。secrets は封じたバイト列のまま置く。DeleteApp は
// そのワークスペースの intent も消し、PR は残す。
func TestGitHubApp_SaveFind(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	box, err := secretbox.New(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	app := ghApp(f.a, 42)
	aad := uuid.UUID(app.Registration)
	sealed, err := box.Seal([]byte(`{"private_key":"-----BEGIN RSA PRIVATE KEY-----"}`), aad[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gh.SaveApp(ctx, app, f.alice.ID, sealed); err != nil {
		t.Fatal(err)
	}

	got, gotSealed, err := f.gh.FindApp(ctx, wsID(f.a))
	if err != nil || got != app || !bytes.Equal(gotSealed, sealed) {
		t.Fatalf("FindApp = %+v, %v", got, err)
	}
	if got, _, err := f.gh.FindAppByRegistration(ctx, app.Registration); err != nil || got != app {
		t.Errorf("FindAppByRegistration = %+v, %v", got, err)
	}
	if _, _, err := f.gh.FindApp(ctx, wsID(f.b)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace: err = %v, want ErrNotFound", err)
	}
	if _, _, err := f.gh.FindAppByRegistration(ctx, github.AppRegistrationID(uuid.New())); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown registration: err = %v, want ErrNotFound", err)
	}

	var raw []byte
	if err := f.gdb.Raw("SELECT secrets FROM github_apps WHERE registration_id = ?", aad).Row().Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || bytes.Contains(raw, []byte("-----BEGIN")) {
		t.Errorf("raw secrets = %q", raw)
	}

	if err := f.gh.SaveApp(ctx, ghApp(f.a, 43), f.alice.ID, sealed); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("second app: err = %v, want ErrConflict", err)
	}
	appB := ghApp(f.b, 44)
	if err := f.gh.SaveApp(ctx, appB, f.bob.ID, sealed); err != nil {
		t.Fatal(err)
	}
	if apps, err := f.gh.ListApps(ctx); err != nil || len(apps) != 2 {
		t.Errorf("ListApps = %+v, %v", apps, err)
	}

	intent := appgithub.AppIntent{
		ID: uuid.New(), User: f.alice.ID, Workspace: wsID(f.a), Registration: app.Registration, State: "s", ExpiresAt: ghT0.Add(time.Hour),
	}
	if err := f.gh.CreateAppIntent(ctx, intent); err != nil {
		t.Fatal(err)
	}
	f.bind(t, f.a, 1, ghRepo(10, "o/a"))
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")

	if err := f.gh.DeleteApp(ctx, wsID(f.a)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.gh.FindApp(ctx, wsID(f.a)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after delete: err = %v, want ErrNotFound", err)
	}
	if _, err := f.gh.FindAppIntent(ctx, f.alice.ID, "s", ghT0); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("intent after delete: err = %v, want ErrNotFound", err)
	}
	if _, err := f.gh.FindPullRequestForUpdate(ctx, pr.Repository, pr.Number); err != nil {
		t.Errorf("pull request after delete: %v", err)
	}
	if _, _, err := f.gh.FindApp(ctx, wsID(f.b)); err != nil {
		t.Errorf("other workspace's app was deleted: %v", err)
	}
	if err := f.gh.DeleteApp(ctx, wsID(f.a)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("second delete: err = %v, want ErrNotFound", err)
	}
}

// intent は本人の・失効していない・state が一致するものだけ読める。1 回だけ消せる。掃除は失効したものだけ消す。
func TestGitHubApp_Intent(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	live := appgithub.AppIntent{
		ID: uuid.New(), User: f.alice.ID, Workspace: wsID(f.a), Registration: github.AppRegistrationID(uuid.New()),
		State: "live", ExpiresAt: ghT0.Add(time.Hour),
	}
	old := live
	old.ID, old.State, old.ExpiresAt = uuid.New(), "old", ghT0
	for _, i := range []appgithub.AppIntent{live, old} {
		if err := f.gh.CreateAppIntent(ctx, i); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.gh.FindAppIntent(ctx, f.alice.ID, "live", ghT0)
	if err != nil || got.ID != live.ID || got.Registration != live.Registration || got.Workspace != live.Workspace || !got.ExpiresAt.Equal(live.ExpiresAt) {
		t.Errorf("FindAppIntent = %+v, %v", got, err)
	}
	for _, c := range []struct {
		name, state string
		user        bool
	}{{"other user", "live", false}, {"wrong state", "x", true}, {"expired", "old", true}} {
		u := f.alice.ID
		if !c.user {
			u = f.bob.ID
		}
		if _, err := f.gh.FindAppIntent(ctx, u, c.state, ghT0); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", c.name, err)
		}
	}
	if n, err := f.gh.PurgeAppIntents(ctx, ghT0); err != nil || n != 1 {
		t.Errorf("purge = %d, %v", n, err)
	}
	if err := f.gh.TakeAppIntent(ctx, live.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.TakeAppIntent(ctx, live.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("second take: err = %v, want ErrNotFound", err)
	}
}
