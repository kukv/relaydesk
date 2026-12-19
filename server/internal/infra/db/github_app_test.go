package db_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

func ghApp(ws access.WorkspaceScope, appID int64) github.App {
	return github.App{
		Registration: github.AppRegistrationID(uuid.Must(uuid.NewV7())), WorkspaceID: wsID(ws), AppID: appID,
		Slug: "your-app", Name: "your-app", HTMLURL: "https://github.example/apps/your-app", ClientID: "Iv1.x",
		Owner:   github.Account{ID: 9, Login: "your-org", Type: github.AccountOrganization},
		Purpose: github.PurposeImplementer,
	}
}

func ghReviewerApp(ws access.WorkspaceScope, appID int64) github.App {
	app := ghApp(ws, appID)
	app.Slug, app.Name, app.Purpose = "your-reviewer", "your-reviewer", github.PurposeReviewer
	return app
}

// saveBothApps はワークスペース a に実装用とレビュー用の App を、同じアカウントのインストールを 1 つずつ付けて保存する。
// インストールの ID はレビュー用(1)を実装用(2)より小さくする(ID の順で読むだけだとレビュー用に当たるように)。
func (f githubFixture) saveBothApps(t *testing.T) (impl, reviewer github.App) {
	t.Helper()
	ctx := context.Background()
	impl, reviewer = ghApp(f.a, 42), ghReviewerApp(f.a, 43)
	for id, app := range map[github.InstallationID]github.App{2: impl, 1: reviewer} {
		if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte(app.Purpose)); err != nil {
			t.Fatal(err)
		}
		if err := f.gh.SaveInstallation(ctx, github.Installation{
			ID: id, WorkspaceID: app.WorkspaceID, Registration: app.Registration, AccountID: 9, Account: "your-org",
			AccountType: github.AccountOrganization,
		}); err != nil {
			t.Fatal(err)
		}
	}
	return impl, reviewer
}

// 1 つのワークスペースに実装用とレビュー用を 1 つずつ登録でき、今までの読み取りは実装用だけを見る。
func TestGitHubApp_ReviewerSeparate(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	if _, _, err := f.gh.FindReviewerApp(ctx, wsID(f.a)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindReviewerApp before save: err = %v, want ErrNotFound", err)
	}
	impl, reviewer := f.saveBothApps(t)

	if got, sealed, err := f.gh.FindApp(ctx, wsID(f.a)); err != nil || got != impl || string(sealed) != "implementer" {
		t.Errorf("FindApp = %+v, %q, %v", got, sealed, err)
	}
	if got, sealed, err := f.gh.FindReviewerApp(ctx, wsID(f.a)); err != nil || got != reviewer || string(sealed) != "reviewer" {
		t.Errorf("FindReviewerApp = %+v, %q, %v", got, sealed, err)
	}
	if _, _, err := f.gh.FindReviewerApp(ctx, wsID(f.b)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindReviewerApp in another workspace: err = %v, want ErrNotFound", err)
	}
	if apps, err := f.gh.ListApps(ctx); err != nil || !slices.Equal(apps, []github.App{impl}) {
		t.Errorf("ListApps = %+v, %v", apps, err)
	}
	for _, app := range []github.App{ghApp(f.a, 44), ghReviewerApp(f.a, 45)} {
		if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte("sealed")); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("second %s: err = %v, want ErrConflict", app.Purpose, err)
		}
	}

	if ins, err := f.gh.AppInstallations(ctx, f.a); err != nil || len(ins) != 1 || ins[0].Registration != impl.Registration {
		t.Errorf("AppInstallations = %+v, %v", ins, err)
	}
	if ins, err := f.gh.ReviewerInstallations(ctx, f.a); err != nil || len(ins) != 1 || ins[0].Registration != reviewer.Registration {
		t.Errorf("ReviewerInstallations = %+v, %v", ins, err)
	}
	if in, err := f.gh.FindInstallationByAccount(ctx, f.a, "your-org"); err != nil || in.Registration != impl.Registration {
		t.Errorf("FindInstallationByAccount = %+v, %v", in, err)
	}
}

// 実装用を消しても、レビュー用の登録(封じた鍵を含む)とインストールは残る。残ったレビュー用は、実装用だけを見る読み取り
// (ポーリングする App・実装用のインストール)に混ざらず、実装用は登録し直せる。
func TestGitHubApp_DeleteImplementerKeepsReviewer(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	impl, reviewer := f.saveBothApps(t)

	if err := f.gh.DeleteApp(ctx, wsID(f.a)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.gh.FindApp(ctx, wsID(f.a)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindApp after delete: err = %v, want ErrNotFound", err)
	}
	if _, err := f.gh.FindInstallation(ctx, impl.Registration, 2); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("implementer installation after delete: err = %v, want ErrNotFound", err)
	}
	wantReviewer := func(when string) {
		t.Helper()
		if got, sealed, err := f.gh.FindReviewerApp(ctx, wsID(f.a)); err != nil || got != reviewer || string(sealed) != "reviewer" {
			t.Errorf("%s: FindReviewerApp = %+v, %q, %v", when, got, sealed, err)
		}
		if ins, err := f.gh.ReviewerInstallations(ctx, f.a); err != nil || len(ins) != 1 || ins[0].ID != 1 {
			t.Errorf("%s: ReviewerInstallations = %+v, %v", when, ins, err)
		}
	}
	wantReviewer("after delete")
	if apps, err := f.gh.ListApps(ctx); err != nil || len(apps) != 0 {
		t.Errorf("ListApps = %+v, %v, want none", apps, err)
	}
	if ins, err := f.gh.AppInstallations(ctx, f.a); err != nil || len(ins) != 0 {
		t.Errorf("AppInstallations = %+v, %v, want none", ins, err)
	}
	if in, err := f.gh.FindInstallationByAccount(ctx, f.a, "your-org"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindInstallationByAccount = %+v, %v, want ErrNotFound", in, err)
	}
	// 実装用が無ければ、レビュー用があっても ErrNotFound で、何も消さない。
	if err := f.gh.DeleteApp(ctx, wsID(f.a)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete without implementer: err = %v, want ErrNotFound", err)
	}
	if err := f.gh.SaveApp(ctx, ghApp(f.a, 44), f.alice.ID, []byte("sealed")); err != nil {
		t.Errorf("register again: %v", err)
	}
	wantReviewer("after registering again")
}

// レビュー用を消しても、実装用の登録・インストール・未処理の配信・コメントの依頼は残る。
func TestGitHubApp_DeleteReviewerKeepsImplementer(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	impl, reviewer := f.saveBothApps(t)
	if _, err := f.gh.InsertDelivery(ctx, appgithub.Delivery{
		ID: "pending", Event: "pull_request", Registration: impl.Registration, Workspace: impl.WorkspaceID, Payload: []byte(`{}`), ReceivedAt: ghT0,
	}); err != nil {
		t.Fatal(err)
	}
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")
	if err := f.gh.RequestComment(ctx, pr.WorkspaceID, pr.ID, ghT0); err != nil {
		t.Fatal(err)
	}

	if err := f.gh.DeleteReviewerApp(ctx, wsID(f.a)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.gh.FindReviewerApp(ctx, wsID(f.a)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindReviewerApp after delete: err = %v, want ErrNotFound", err)
	}
	if _, err := f.gh.FindInstallation(ctx, reviewer.Registration, 1); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("reviewer installation after delete: err = %v, want ErrNotFound", err)
	}
	if got, _, err := f.gh.FindApp(ctx, wsID(f.a)); err != nil || got != impl {
		t.Errorf("FindApp after delete = %+v, %v", got, err)
	}
	if _, err := f.gh.FindInstallation(ctx, impl.Registration, 2); err != nil {
		t.Errorf("implementer installation was deleted: %v", err)
	}
	if ds, err := f.gh.ReadyDeliveries(ctx, ghT0, 10); err != nil || len(ds) != 1 || ds[0].ID != "pending" {
		t.Errorf("deliveries after delete = %+v, %v", ds, err)
	}
	if reqs, err := f.gh.ReadyCommentRequests(ctx, ghT0, 10); err != nil || len(reqs) != 1 || reqs[0].PullRequest != pr.ID {
		t.Errorf("comment requests after delete = %+v, %v", reqs, err)
	}
	if err := f.gh.DeleteReviewerApp(ctx, wsID(f.a)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("second delete: err = %v, want ErrNotFound", err)
	}
}

// 実装用の削除の途中なら、LockAppShared は削除のコミットを待って ErrNotFound を返す(消える実装用の持ち主を
// 見て、レビュー用を登録しないように)。
func TestGitHubApp_LockAppSharedWaitsForDelete(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	f.saveBothApps(t)
	tx := db.Tx{DB: f.gdb}
	locked := make(chan error, 1)
	err := tx.InTx(ctx, func(ctx context.Context) error {
		if err := f.gh.DeleteApp(ctx, wsID(f.a)); err != nil {
			return err
		}
		go func() {
			locked <- tx.InTx(context.Background(), func(ctx context.Context) error {
				_, err := f.gh.LockAppShared(ctx, wsID(f.a))
				return err
			})
		}()
		waitBlocked(t, f.gdb)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-locked; !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("lock after delete: err = %v, want ErrNotFound", err)
	}
}

// App ID はワークスペース・用途をまたいで一意。同じ App ID の 2 件目は ErrConflict。AppIDRegistered は登録の有無だけを返す。
func TestGitHubApp_AppIDUnique(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	if err := f.gh.SaveApp(ctx, ghApp(f.a, 42), f.alice.ID, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.SaveApp(ctx, ghApp(f.b, 42), f.bob.ID, []byte("sealed")); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("same app id in another workspace: err = %v, want ErrConflict", err)
	}
	if err := f.gh.SaveApp(ctx, ghReviewerApp(f.a, 42), f.alice.ID, []byte("sealed")); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("same app id as reviewer: err = %v, want ErrConflict", err)
	}
	if !f.gdb.Migrator().HasIndex("github_apps", "idx_github_apps_app_id") {
		t.Error("idx_github_apps_app_id does not exist")
	}
	for id, want := range map[int64]bool{42: true, 43: false} {
		if got, err := f.gh.AppIDRegistered(ctx, id); err != nil || got != want {
			t.Errorf("AppIDRegistered(%d) = %v, %v, want %v", id, got, err, want)
		}
	}
}

// UpdateApp は登録 ID の行のスラッグ・名前・URL・client ID・持ち主のログイン名・secrets だけを書き換え、持ち主の ID と種類・
// App ID・用途・ワークスペース・登録した人は変えない。無い登録 ID は ErrNotFound。
func TestGitHubApp_UpdateApp(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	app := ghApp(f.a, 42)
	if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte("old")); err != nil {
		t.Fatal(err)
	}
	changed := app
	changed.Slug, changed.Name, changed.HTMLURL, changed.ClientID = "renamed", "Renamed", "https://github.example/apps/renamed", "Iv1.y"
	// 書き換えない値も変えて渡し、行のままであることを確かめる。
	changed.WorkspaceID, changed.AppID, changed.Purpose = wsID(f.b), 99, github.PurposeReviewer
	changed.Owner = github.Account{ID: 10, Login: "other", Type: github.AccountUser}
	if err := f.gh.UpdateApp(ctx, changed, []byte("new")); err != nil {
		t.Fatal(err)
	}

	want := app
	want.Slug, want.Name, want.HTMLURL, want.ClientID = changed.Slug, changed.Name, changed.HTMLURL, changed.ClientID
	want.Owner.Login = changed.Owner.Login
	if got, sealed, err := f.gh.FindApp(ctx, wsID(f.a)); err != nil || got != want || string(sealed) != "new" {
		t.Errorf("FindApp after update = %+v, %q, %v, want %+v", got, sealed, err, want)
	}
	var createdBy uuid.UUID
	if err := f.gdb.Raw("SELECT created_by FROM github_apps WHERE registration_id = ?", uuid.UUID(app.Registration)).Row().Scan(&createdBy); err != nil {
		t.Fatal(err)
	}
	if createdBy != uuid.UUID(f.alice.ID) {
		t.Errorf("created_by = %v, want %v", createdBy, f.alice.ID)
	}

	unknown := ghApp(f.a, 43)
	if err := f.gh.UpdateApp(ctx, unknown, []byte("new")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown registration: err = %v, want ErrNotFound", err)
	}
}

// FindAppForUpdate はその用途の App を読み、無ければ ErrNotFound。行を FOR UPDATE で押さえるので、2 つ目は 1 つ目の
// コミットを待ち、書き換えた後の値を読む。
func TestGitHubApp_FindAppForUpdate(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	app := ghApp(f.a, 42)
	if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte("old")); err != nil {
		t.Fatal(err)
	}
	tx := db.Tx{DB: f.gdb}
	type result struct {
		app    github.App
		sealed []byte
		err    error
	}
	second := make(chan result, 1)
	err := tx.InTx(ctx, func(ctx context.Context) error {
		got, sealed, err := f.gh.FindAppForUpdate(ctx, wsID(f.a), github.PurposeImplementer)
		if err != nil || got != app || string(sealed) != "old" {
			t.Errorf("FindAppForUpdate(implementer) = %+v, %q, %v", got, sealed, err)
		}
		if _, _, err := f.gh.FindAppForUpdate(ctx, wsID(f.a), github.PurposeReviewer); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("FindAppForUpdate(reviewer): err = %v, want ErrNotFound", err)
		}
		go func() {
			var r result
			r.err = tx.InTx(context.Background(), func(ctx context.Context) error {
				var err error
				r.app, r.sealed, err = f.gh.FindAppForUpdate(ctx, wsID(f.a), github.PurposeImplementer)
				return err
			})
			second <- r
		}()
		waitBlocked(t, f.gdb)
		changed := app
		changed.Slug = "renamed"
		return f.gh.UpdateApp(ctx, changed, []byte("new"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := <-second; r.err != nil || r.app.Slug != "renamed" || string(r.sealed) != "new" {
		t.Errorf("second FindAppForUpdate = %+v, %q, %v", r.app, r.sealed, r.err)
	}
}

// 保存した App を読める。同じワークスペース・同じ用途の 2 件目は ErrConflict。secrets は封じたバイト列のまま置く。DeleteApp は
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
		ID: uuid.New(), User: f.alice.ID, Workspace: wsID(f.a), Registration: app.Registration,
		Purpose: github.PurposeImplementer, State: "s", ExpiresAt: ghT0.Add(time.Hour),
	}
	if err := f.gh.CreateAppIntent(ctx, intent); err != nil {
		t.Fatal(err)
	}
	pr := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")
	prB := f.savePR(t, f.b, 10, 1, github.PRStateOpen, false, "sha1")
	for _, r := range []github.PullRequest{pr, prB} {
		if err := f.gh.RequestComment(ctx, r.WorkspaceID, r.ID, ghT0); err != nil {
			t.Fatal(err)
		}
	}

	if err := f.gh.DeleteApp(ctx, wsID(f.a)); err != nil {
		t.Fatal(err)
	}
	if reqs, err := f.gh.ReadyCommentRequests(ctx, ghT0, 10); err != nil || len(reqs) != 1 || reqs[0].PullRequest != prB.ID {
		t.Errorf("comment requests after delete = %+v, %v", reqs, err)
	}
	if _, _, err := f.gh.FindApp(ctx, wsID(f.a)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after delete: err = %v, want ErrNotFound", err)
	}
	if _, err := f.gh.FindAppIntent(ctx, f.alice.ID, "s", ghT0); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("intent after delete: err = %v, want ErrNotFound", err)
	}
	if _, err := f.gh.FindPullRequestForUpdate(ctx, wsID(f.a), pr.Repository, pr.Number); err != nil {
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
		Purpose: github.PurposeReviewer, State: "live", ExpiresAt: ghT0.Add(time.Hour),
	}
	old := live
	old.ID, old.State, old.ExpiresAt = uuid.New(), "old", ghT0
	for _, i := range []appgithub.AppIntent{live, old} {
		if err := f.gh.CreateAppIntent(ctx, i); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.gh.FindAppIntent(ctx, f.alice.ID, "live", ghT0)
	if err != nil || got.ID != live.ID || got.Registration != live.Registration || got.Workspace != live.Workspace ||
		got.Purpose != live.Purpose || !got.ExpiresAt.Equal(live.ExpiresAt) {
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

// DeleteApp は、その登録のインストールと未処理の配信も消す。処理済みの配信と、別の登録のものは残す。
func TestGitHubApp_DeleteCascades(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	app, appB := ghApp(f.a, 42), ghApp(f.b, 43)
	for _, a := range []github.App{app, appB} {
		if err := f.gh.SaveApp(ctx, a, f.alice.ID, []byte("sealed")); err != nil {
			t.Fatal(err)
		}
	}
	for i, a := range []github.App{app, appB} {
		in := github.Installation{
			ID: github.InstallationID(i + 1), WorkspaceID: a.WorkspaceID, Registration: a.Registration, AccountID: 9, Account: "your-org",
			AccountType: github.AccountOrganization,
		}
		if err := f.gh.SaveInstallation(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	deliver := func(id string, a github.App) {
		t.Helper()
		if _, err := f.gh.InsertDelivery(ctx, appgithub.Delivery{
			ID: id, Event: "pull_request", Registration: a.Registration, Workspace: a.WorkspaceID, Payload: []byte(`{}`), ReceivedAt: ghT0,
		}); err != nil {
			t.Fatal(err)
		}
	}
	deliver("done", app)
	deliver("pending", app)
	deliver("other", appB)
	if err := f.gh.MarkDeliveryProcessed(ctx, "done", ghT0); err != nil {
		t.Fatal(err)
	}

	reviewApp := github.ReviewApp{UserID: 1, Slug: "coderabbitai"}
	if err := f.gh.SaveReviewApp(ctx, wsID(f.a), reviewApp, f.alice.ID); err != nil {
		t.Fatal(err)
	}

	if err := f.gh.DeleteApp(ctx, wsID(f.a)); err != nil {
		t.Fatal(err)
	}
	// レビューを読む App の一覧は、App を作り直したときに入れ直さずに済むよう残す。
	f.wantReviewApps(t, f.a, reviewApp)
	if _, err := f.gh.FindInstallation(ctx, app.Registration, 1); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("installation after delete: err = %v, want ErrNotFound", err)
	}
	if _, err := f.gh.FindInstallation(ctx, appB.Registration, 2); err != nil {
		t.Errorf("another registration's installation was deleted: %v", err)
	}
	var ids []string
	if err := f.gdb.Table("github_deliveries").Order("id").Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []string{"done", "other"}) {
		t.Errorf("deliveries after delete = %v, want [done other]", ids)
	}
}

// 2-B の DB(目印の github_install_intents か project_repositories が残るもの)を開くと、2-B の GitHub の表を作り
// 直す。App の表は消さない。開き直しても、もう表は消えない。
func TestMigrate_DropsLegacyGitHubTables(t *testing.T) {
	for name, marker := range map[string]string{
		"github_install_intents": `CREATE TABLE github_install_intents (id uuid PRIMARY KEY, user_id uuid NOT NULL, workspace_id uuid NOT NULL,
			expires_at timestamptz NOT NULL, verified jsonb NOT NULL)`,
		"project_repositories": `CREATE TABLE project_repositories (project_id uuid NOT NULL, repository_id bigint NOT NULL,
			workspace_id uuid NOT NULL, is_default boolean NOT NULL, PRIMARY KEY (project_id, repository_id))`,
	} {
		t.Run(name, func(t *testing.T) { testDropsLegacyGitHubTables(t, name, marker) })
	}
}

func testDropsLegacyGitHubTables(t *testing.T, marker, createMarker string) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	app := ghApp(f.a, 42)
	if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`DROP TABLE github_installations`,
		`CREATE TABLE github_installations (id bigint PRIMARY KEY, workspace_id uuid NOT NULL, account text NOT NULL,
			account_type text NOT NULL, created_at timestamptz)`,
		`INSERT INTO github_installations VALUES (1, gen_random_uuid(), 'acct', 'Organization', now())`,
		// 2-B の形の pull_requests((repository_id, number) で一意)と github_repositories。
		`DROP TABLE pull_requests`,
		`CREATE TABLE pull_requests (id uuid PRIMARY KEY, workspace_id uuid NOT NULL, repository_id bigint NOT NULL,
			number bigint NOT NULL, UNIQUE (repository_id, number))`,
		`INSERT INTO pull_requests VALUES (gen_random_uuid(), gen_random_uuid(), 10, 1)`,
		`CREATE TABLE github_repositories (id bigint PRIMARY KEY, workspace_id uuid NOT NULL)`,
		createMarker,
	} {
		if err := f.gdb.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{marker, "github_repositories", "project_repositories", "github_install_intents"} {
		if f.gdb.Migrator().HasTable(table) {
			t.Errorf("%s remains", table)
		}
	}
	if !f.gdb.Migrator().HasColumn("github_installations", "registration_id") {
		t.Error("github_installations was not recreated")
	}
	if !f.gdb.Migrator().HasColumn("pull_requests", "repository_name") {
		t.Error("pull_requests was not recreated")
	}
	for _, table := range []string{"github_installations", "pull_requests"} {
		var n int64
		if err := f.gdb.Table(table).Count(&n).Error; err != nil || n != 0 {
			t.Errorf("legacy %s = %d, %v", table, n, err)
		}
	}
	if _, _, err := f.gh.FindApp(ctx, wsID(f.a)); err != nil {
		t.Errorf("app was dropped: %v", err)
	}

	in := github.Installation{
		ID: 1, WorkspaceID: wsID(f.a), Registration: app.Registration, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization,
	}
	if err := f.gh.SaveInstallation(ctx, in); err != nil {
		t.Fatal(err)
	}
	f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha")
	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gh.FindInstallation(ctx, app.Registration, 1); err != nil {
		t.Errorf("second migrate dropped installations: %v", err)
	}
	if _, err := f.gh.FindPullRequestForUpdate(ctx, wsID(f.a), 10, 1); err != nil {
		t.Errorf("second migrate dropped pull requests: %v", err)
	}
}

// 2-B の表の掃除はデータ移行として 1 回だけ記録する。2-B の表が無い DB(本番)では何も消さずに記録し、記録の後に
// 目印と同じ名前の表ができても、開き直して消さない。
func TestMigrate_LegacyGitHubCleanupRunsOnce(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	app := ghApp(f.a, 42)
	if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha")
	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := f.gdb.Table("data_migrations").Where("name = ?", "2026-12-drop-legacy-github-tables").Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("cleanup record = %d, %v", n, err)
	}
	if _, err := f.gh.FindPullRequestForUpdate(ctx, wsID(f.a), 10, 1); err != nil {
		t.Errorf("cleanup on a database without legacy tables dropped pull requests: %v", err)
	}

	t.Cleanup(func() { f.gdb.Exec(`DROP TABLE IF EXISTS project_repositories`) })
	if err := f.gdb.Exec(`CREATE TABLE project_repositories (id bigint PRIMARY KEY)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	if !f.gdb.Migrator().HasTable("project_repositories") {
		t.Error("project_repositories was dropped after the cleanup was recorded")
	}
	if _, err := f.gh.FindPullRequestForUpdate(ctx, wsID(f.a), 10, 1); err != nil {
		t.Errorf("pull requests were dropped after the cleanup was recorded: %v", err)
	}
	if _, _, err := f.gh.FindApp(ctx, wsID(f.a)); err != nil {
		t.Errorf("app was dropped: %v", err)
	}
}
