package appgithub_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const reviewerName = "relaydesk-reviewer"

// convertTo は、次の変換が AppID と slug の App(持ち主は your-org)を返すようにする。
func (e appEnv) convertTo(appID int64, slug string) {
	e.apps.App.AppID, e.apps.App.Slug, e.apps.App.Name = appID, slug, slug
}

func stateOf(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state")
}

// startReviewer は admin でレビュー用の App の Manifest を始め、intent の state を返す。
func (e appEnv) startReviewer(t *testing.T) string {
	t.Helper()
	u, _, err := e.appSvc.StartReviewerAppManifest(context.Background(), e.admin.ID, e.ws, reviewerName)
	if err != nil {
		t.Fatal(err)
	}
	return stateOf(t, u)
}

// registerReviewer は admin でレビュー用の App(実装用と別の API を持つ)を登録し終え、その App と API を返す。
func (e appEnv) registerReviewer(t *testing.T) (github.App, *githubtest.API) {
	t.Helper()
	ctx := context.Background()
	e.convertTo(43, "your-reviewer")
	if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", e.startReviewer(t)); err != nil {
		t.Fatal(err)
	}
	a, _, err := e.repo.FindReviewerApp(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	api := &githubtest.API{InTx: githubtest.InTx}
	e.apps.ReviewerAPI = api
	return a, api
}

// reregister は実装用の App を消し、持ち主の ID が owner の App(アカウント名は変わらず your-org)を登録し直す。
func (e appEnv) reregister(t *testing.T, owner int64) {
	t.Helper()
	if err := e.appSvc.DeleteApp(context.Background(), e.admin.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	e.convertTo(44, "your-new-app")
	e.apps.App.Owner.ID = owner
	e.register(t)
}

func (e appEnv) wantNoReviewer(t *testing.T, ws workspace.ID) {
	t.Helper()
	if a, _, err := e.repo.FindReviewerApp(context.Background(), ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("reviewer app = %+v, %v, want ErrNotFound", a, err)
	}
}

func TestStartReviewerAppManifest(t *testing.T) {
	ctx := context.Background()
	t.Run("admin", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		u, manifest, err := e.appSvc.StartReviewerAppManifest(ctx, e.admin.ID, e.ws, " "+reviewerName+" ")
		if err != nil {
			t.Fatal(err)
		}
		is := e.repo.AppIntents()
		if len(is) != 1 {
			t.Fatalf("intents = %+v", is)
		}
		i := is[0]
		if !i.Purpose.IsReviewer() || i.User != e.admin.ID || i.Workspace != e.ws || !i.ExpiresAt.Equal(t0.Add(time.Hour)) {
			t.Errorf("intent = %+v", i)
		}
		if want := "https://github.example/organizations/your-org/settings/apps/new?state=" + url.QueryEscape(i.State); u != want {
			t.Errorf("url = %q, want %q", u, want)
		}
		want, err := json.Marshal(github.NewReviewerManifest("https://relaydesk.example", i.Registration, reviewerName))
		if err != nil {
			t.Fatal(err)
		}
		if manifest != string(want) {
			t.Errorf("manifest = %s\nwant %s", manifest, want)
		}
	})
	t.Run("user account", func(t *testing.T) {
		e := newAppEnv(t)
		e.apps.App.Owner = github.Account{ID: 9, Login: "hanako", Type: github.AccountUser}
		e.register(t)
		u, _, err := e.appSvc.StartReviewerAppManifest(ctx, e.admin.ID, e.ws, reviewerName)
		if err != nil || !strings.HasPrefix(u, "https://github.example/settings/apps/new?state=") {
			t.Errorf("url = %q, %v", u, err)
		}
	})
	t.Run("rejected", func(t *testing.T) {
		e := newAppEnv(t)
		start := func(actor string, ws workspace.ID, name string, want error) {
			t.Helper()
			before := len(e.repo.AppIntents())
			u := e.admin.ID
			if actor == "member" {
				u = e.member.ID
			}
			if _, _, err := e.appSvc.StartReviewerAppManifest(ctx, u, ws, name); !errors.Is(err, want) {
				t.Errorf("%s %q: err = %v, want %v", actor, name, err, want)
			}
			if len(e.repo.AppIntents()) != before {
				t.Errorf("%s %q: intent was written", actor, name)
			}
		}
		start("admin", e.ws, reviewerName, domain.ErrValidation) // 実装用が無い
		e.register(t)
		start("member", e.ws, reviewerName, domain.ErrForbidden)
		start("member", e.other, reviewerName, domain.ErrNotFound)
		start("admin", e.ws, strings.Repeat("a", 35), domain.ErrValidation)
		// 権限の確かめは入力の検証より先。
		start("member", e.ws, "", domain.ErrForbidden)
		e.registerReviewer(t)
		start("admin", e.ws, reviewerName, domain.ErrConflict)
		if _, _, err := e.svc.StartReviewerAppManifest(ctx, e.admin.ID, e.ws, reviewerName); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("disabled: err = %v, want ErrNotFound", err)
		}
	})
}

// App の用途は state の intent で決まる。
func TestCompleteAppManifest_Purpose(t *testing.T) {
	ctx := context.Background()
	t.Run("reviewer intent", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		impl := mustStored(t, e)
		state := e.startReviewer(t)
		reg := e.repo.AppIntents()[0].Registration
		e.convertTo(43, "your-reviewer")
		if ws, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state); err != nil || ws != e.ws {
			t.Fatalf("ws = %v, err = %v", ws, err)
		}
		a, sealed, err := e.repo.FindReviewerApp(ctx, e.ws)
		if err != nil || a.Registration != reg || a.AppID != 43 || a.WorkspaceID != e.ws || !a.Purpose.IsReviewer() {
			t.Errorf("reviewer = %+v, %v", a, err)
		}
		aad := uuid.UUID(reg)
		if _, err := e.sealer.Open(sealed, aad[:]); err != nil {
			t.Errorf("open reviewer secrets: %v", err)
		}
		if got := mustStored(t, e); got.App != impl.App || !slices.Equal(got.Sealed, impl.Sealed) {
			t.Errorf("implementer = %+v, want unchanged", got.App)
		}
	})
	// 実装用とレビュー用を 2 つのタブで同時に始めても、それぞれの戻りが自分の用途で登録される。
	t.Run("interleaved", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		reviewerState := e.startReviewer(t)
		u, _, err := e.appSvc.StartAppManifest(ctx, e.admin.ID, e.other, orgInput())
		if err != nil {
			t.Fatal(err)
		}
		e.convertTo(44, "other-app")
		if ws, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", stateOf(t, u)); err != nil || ws != e.other {
			t.Fatalf("implementer: ws = %v, err = %v", ws, err)
		}
		e.convertTo(43, "your-reviewer")
		if ws, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", reviewerState); err != nil || ws != e.ws {
			t.Fatalf("reviewer: ws = %v, err = %v", ws, err)
		}
		if s, ok := e.repo.StoredApp(e.other); !ok || s.App.AppID != 44 {
			t.Errorf("other workspace's implementer = %+v, %v", s.App, ok)
		}
		e.wantNoReviewer(t, e.other)
		if a, _, err := e.repo.FindReviewerApp(ctx, e.ws); err != nil || a.AppID != 43 {
			t.Errorf("reviewer = %+v, %v", a, err)
		}
		if a := mustStored(t, e).App; a.AppID != 42 {
			t.Errorf("implementer = %+v", a)
		}
	})
	// 持ち主が実装用と違えば(名前が同じでも ID で比べる)登録しない。
	t.Run("another owner", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		state := e.startReviewer(t)
		e.convertTo(43, "your-reviewer")
		e.apps.App.Owner.ID = 10
		if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("err = %v, want ErrValidation", err)
		}
		e.wantNoReviewer(t, e.ws)
		if len(e.repo.AppIntents()) != 1 {
			t.Error("intent was taken")
		}
	})
	t.Run("already registered", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		state := e.startReviewer(t)
		e.registerReviewer(t)
		converts := e.apps.Converts
		if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("err = %v, want ErrConflict", err)
		}
		if e.apps.Converts != converts {
			t.Error("ConvertManifest was called")
		}
	})
	// 変換の間に実装用が消えたら、持ち主を確かめられないので、レビュー用を新しく登録しない。
	t.Run("implementer deleted during conversion", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		state := e.startReviewer(t)
		e.apps.OnConvert = func() {
			if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("err = %v, want ErrValidation", err)
		}
		e.wantNoReviewer(t, e.ws)
	})
}

// Webhook を使わないレビュー用の App では、GitHub が秘密を返さないことがある。実装用では配信を確かめられないので断る。
func TestCompleteAppManifest_WebhookSecret(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	secret := e.apps.Secrets.WebhookSecret
	e.apps.Secrets.WebhookSecret = ""
	if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", e.start(t)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("implementer: err = %v, want ErrValidation", err)
	}
	if _, ok := e.repo.StoredApp(e.ws); ok {
		t.Error("implementer was saved without a webhook secret")
	}
	if len(e.repo.AppIntents()) != 1 {
		t.Error("intent was taken")
	}

	e.apps.Secrets.WebhookSecret = secret
	e.register(t)
	e.apps.Secrets.WebhookSecret = ""
	e.registerReviewer(t)
}

func ownerInstallation(id github.InstallationID) github.Installation {
	return github.Installation{ID: id, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}
}

func installationIDs(ins []github.Installation) []github.InstallationID {
	out := []github.InstallationID{}
	for _, in := range ins {
		out = append(out, in.ID)
	}
	return out
}

// レビュー用とそのインストールは、実装用と分けて返す。GitHub からの読み直しの間隔は App ごとに数える。
func TestIntegration_ReviewerApp(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.register(t)
	e.api.AppInstalls = []github.Installation{ownerInstallation(1)}
	get := func() appgithub.Integration {
		t.Helper()
		in, err := e.appSvc.Integration(ctx, e.member.ID, e.ws)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	if in := get(); in.ReviewerApp != nil || in.ReviewerInstallURL != "" || in.ReviewerInstallations == nil || len(in.ReviewerInstallations) != 0 {
		t.Errorf("without reviewer = %+v", in)
	}

	_, reviewerAPI := e.registerReviewer(t)
	stranger := github.Installation{ID: 3, AccountID: 10, Account: "stranger", AccountType: github.AccountUser}
	reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2), stranger}
	e.api.AppInstalls = []github.Installation{ownerInstallation(1), ownerInstallation(4)}
	// 実装用は 1 分以内に読み直したばかりでも、レビュー用は読む。
	in := get()
	if in.App == nil || in.App.Slug != "your-app" || in.ReviewerApp == nil || in.ReviewerApp.Slug != "your-reviewer" ||
		in.ReviewerInstallURL != "https://github.example/apps/your-reviewer/installations/new" {
		t.Errorf("apps = %+v, %+v, %q", in.App, in.ReviewerApp, in.ReviewerInstallURL)
	}
	if a, r := installationIDs(in.Installations), installationIDs(in.ReviewerInstallations); !slices.Equal(a, []github.InstallationID{1}) || !slices.Equal(r, []github.InstallationID{2}) {
		t.Errorf("installations = %v, reviewer = %v, want [1] and [2]", a, r)
	}
	reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2), ownerInstallation(5)}
	if r := installationIDs(get().ReviewerInstallations); !slices.Equal(r, []github.InstallationID{2}) {
		t.Errorf("reviewer installations within a minute = %v, want [2]", r)
	}
	*e.now = e.now.Add(time.Minute)
	in = get()
	if a, r := installationIDs(in.Installations), installationIDs(in.ReviewerInstallations); !slices.Equal(a, []github.InstallationID{1, 4}) || !slices.Equal(r, []github.InstallationID{2, 5}) {
		t.Errorf("after a minute installations = %v, reviewer = %v, want [1 4] and [2 5]", a, r)
	}
	if reviewerAPI.CalledInTx {
		t.Error("GitHub API was called inside a transaction")
	}

	if in, err := e.svc.Integration(ctx, e.member.ID, e.ws); err != nil || in.ReviewerApp != nil || in.ReviewerInstallations == nil || len(in.ReviewerInstallations) != 0 {
		t.Errorf("disabled = %+v, %v", in, err)
	}
}

// 実装用を消しても、レビュー用とそのインストールは返す。実装用を登録し直したときは、持ち主が違うかを ID で比べて返す。
func TestIntegration_ReviewerAppLeft(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.register(t)
	e.api.AppInstalls = []github.Installation{ownerInstallation(1)}
	_, reviewerAPI := e.registerReviewer(t)
	reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2)}
	check := func(when string, hasApp, mismatch bool) {
		t.Helper()
		in, err := e.appSvc.Integration(ctx, e.member.ID, e.ws)
		if err != nil {
			t.Fatal(err)
		}
		if (in.App != nil) != hasApp || in.ReviewerApp == nil || in.ReviewerOwnerMismatch != mismatch {
			t.Errorf("%s: app = %+v, reviewer = %+v, mismatch = %v, want %v", when, in.App, in.ReviewerApp, in.ReviewerOwnerMismatch, mismatch)
		}
		if r := installationIDs(in.ReviewerInstallations); !slices.Equal(r, []github.InstallationID{2}) {
			t.Errorf("%s: reviewer installations = %v, want [2]", when, r)
		}
		if !hasApp && len(in.Installations) != 0 {
			t.Errorf("%s: installations = %+v, want none", when, in.Installations)
		}
	}
	check("both", true, false)
	if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	check("implementer deleted", false, false)
	e.convertTo(44, "your-new-app")
	e.register(t)
	check("same owner", true, false)
	e.reregister(t, 10)
	check("another owner", true, true)
}

// レビュー用の App は Webhook もポーリングも無いので、記録が 0 件の間は 1 分以内でも毎回読み直し、GitHub で入れた直後に
// 出るようにする。1 件以上になれば、1 分に 1 回までに戻る。
func TestIntegration_ReviewerAppWithoutInstallations(t *testing.T) {
	e := newAppEnv(t)
	e.register(t)
	_, reviewerAPI := e.registerReviewer(t)
	get := func() []github.InstallationID {
		t.Helper()
		in, err := e.appSvc.Integration(context.Background(), e.member.ID, e.ws)
		if err != nil {
			t.Fatal(err)
		}
		return installationIDs(in.ReviewerInstallations)
	}
	if got := get(); len(got) != 0 {
		t.Fatalf("before installing = %v, want none", got)
	}
	reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2)}
	*e.now = e.now.Add(30 * time.Second)
	if got := get(); !slices.Equal(got, []github.InstallationID{2}) {
		t.Errorf("just after installing = %v, want [2]", got)
	}
	// 0 件の間の読み直しも 1 回と数え、その時刻から 1 分は読み直さない。
	reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2), ownerInstallation(5)}
	*e.now = e.now.Add(59 * time.Second)
	if got := get(); !slices.Equal(got, []github.InstallationID{2}) {
		t.Errorf("within a minute with an installation = %v, want [2]", got)
	}
}

func TestDeleteReviewerApp(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.register(t)
	if err := e.appSvc.DeleteReviewerApp(ctx, e.admin.ID, e.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("none: err = %v, want ErrNotFound", err)
	}
	a, _ := e.registerReviewer(t)
	if err := e.appSvc.DeleteReviewerApp(ctx, e.member.ID, e.ws); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	if _, _, err := e.repo.FindReviewerApp(ctx, e.ws); err != nil || len(e.apps.Forgotten) != 0 {
		t.Errorf("after rejected deletes: %v, forgotten = %v", err, e.apps.Forgotten)
	}
	if err := e.appSvc.DeleteReviewerApp(ctx, e.admin.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	e.wantNoReviewer(t, e.ws)
	if !slices.Equal(e.apps.Forgotten, []github.AppRegistrationID{a.Registration}) {
		t.Errorf("forgotten = %v, want only the reviewer", e.apps.Forgotten)
	}
	if api, err := e.appSvc.APIForWorkspace(ctx, e.ws); err != nil || api != e.api {
		t.Errorf("implementer api = %v, %v", api, err)
	}
}

// 両方の App に同じリポジトリのインストールがあっても、ポーリングは実装用だけで読み、配信を重ねない。
func TestPoll_SkipsReviewerApp(t *testing.T) {
	e := newPollEnv(t)
	_, reviewerAPI := e.registerReviewer(t)
	reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2)}
	reviewerAPI.Repos = map[github.InstallationID][]github.Repository{2: {{ID: 10, FullName: "your-org/x"}}}
	// レビュー用のインストールも記録済みにする。
	if _, err := e.appSvc.Integration(context.Background(), e.admin.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.repo.Installation(2); !ok {
		t.Fatal("reviewer installation was not recorded")
	}
	e.storePR(e.ws, 10, 1, github.PRStateOpen)
	recent := map[github.RepositoryID][]github.PullRequestObservation{10: {obs(10, 1, *e.now, *e.now)}}
	e.api.Recent, reviewerAPI.Recent = recent, recent
	e.poll(t)
	if got := e.api.RepositoriesRead(); !slices.Equal(got, []github.InstallationID{1}) {
		t.Errorf("implementer listed installations = %v, want [1]", got)
	}
	if got := reviewerAPI.RepositoriesRead(); len(got) != 0 {
		t.Errorf("reviewer listed installations = %v, want none", got)
	}
	if ds, _ := e.polled(t); len(ds) != 1 || ds[0].Registration != e.app.Registration {
		t.Errorf("deliveries = %+v, want 1 of the implementer", ds)
	}
}

// レビュー用だけが残っても、ポーリング・リポジトリの候補・配信の受け口は、レビュー用の登録とインストールを使わない。
func TestReviewerAppLeft_NotIngested(t *testing.T) {
	ctx := context.Background()
	e := newPollEnv(t)
	reviewer, reviewerAPI := e.registerReviewer(t)
	reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2)}
	reviewerAPI.Repos = map[github.InstallationID][]github.Repository{2: {{ID: 10, FullName: "your-org/x"}}}
	reviewerAPI.Recent = map[github.RepositoryID][]github.PullRequestObservation{10: {obs(10, 1, *e.now, *e.now)}}
	if _, err := e.appSvc.Integration(ctx, e.admin.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	e.storePR(e.ws, 10, 1, github.PRStateOpen)
	if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.repo.Installation(2); !ok {
		t.Fatal("reviewer installation does not remain")
	}
	e.poll(t)
	if got, err := e.appSvc.Repositories(ctx, e.admin.ID, e.ws); err != nil || len(got) != 0 {
		t.Errorf("repositories = %+v, %v, want none", got, err)
	}
	if got := reviewerAPI.RepositoriesRead(); len(got) != 0 {
		t.Errorf("reviewer listed installations = %v, want none", got)
	}
	if ds, _ := e.polled(t); len(ds) != 0 {
		t.Errorf("deliveries = %+v, want none", ds)
	}
	if _, _, err := e.appSvc.WebhookKey(ctx, reviewer.Registration); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("webhook key: err = %v, want ErrNotFound", err)
	}
}

// レビュー用の App は Webhook を使わないので、登録 ID を知っていても配信を受けない。
func TestWebhookKey_ReviewerApp(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.register(t)
	a, _ := e.registerReviewer(t)
	if key, _, err := e.appSvc.WebhookKey(ctx, a.Registration); !errors.Is(err, domain.ErrNotFound) || key != nil {
		t.Errorf("reviewer: key returned = %v, err = %v, want ErrNotFound", key != nil, err)
	}
	if key, ws, err := e.appSvc.WebhookKey(ctx, mustStored(t, e).App.Registration); err != nil || ws != e.ws || string(key) != "hook-secret" {
		t.Errorf("implementer: ws = %v, err = %v", ws, err)
	}
}

func TestRepositories_ExcludesReviewerApp(t *testing.T) {
	e := newAppEnv(t)
	e.register(t)
	_, reviewerAPI := e.registerReviewer(t)
	repo := github.Repository{ID: 11, FullName: "your-org/web"}
	e.api.AppInstalls = []github.Installation{ownerInstallation(1)}
	e.api.Repos = map[github.InstallationID][]github.Repository{1: {repo}}
	reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2)}
	reviewerAPI.Repos = map[github.InstallationID][]github.Repository{2: {repo, {ID: 12, FullName: "your-org/api"}}}
	got, err := e.appSvc.Repositories(context.Background(), e.admin.ID, e.ws)
	if want := []appgithub.RepositoryChoice{{ID: 11, FullName: "your-org/web", InstallationID: 1}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("repositories = %+v, %v, want %+v", got, err, want)
	}
}

func repoOf(id github.RepositoryID) github.Repository {
	return github.Repository{ID: id, FullName: "your-org/r"}
}

func TestReviewerForRepository(t *testing.T) {
	ctx := context.Background()
	stranger := github.Installation{ID: 3, AccountID: 10, Account: "stranger", AccountType: github.AccountUser}

	t.Run("レビュー用の App が無ければ ErrNotFound", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		if _, _, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("リポジトリが見えるインストールを選ぶ。DB に記録が無くても GitHub から読む", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		_, reviewerAPI := e.registerReviewer(t)
		scope, err := e.workspaces.Scope(ctx, e.admin.ID, e.ws)
		if err != nil {
			t.Fatal(err)
		}
		recorded, err := e.repo.ReviewerInstallations(ctx, scope)
		if err != nil || len(recorded) != 0 {
			t.Fatalf("recorded = %v, %v, want 記録なし", recorded, err)
		}
		reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2), ownerInstallation(5)}
		reviewerAPI.Repos = map[github.InstallationID][]github.Repository{2: {repoOf(20)}, 5: {repoOf(10), repoOf(11)}}

		api, installation, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10)
		if err != nil || installation != 5 {
			t.Fatalf("installation = %d, err = %v, want 5", installation, err)
		}
		if api != appgithub.API(reviewerAPI) {
			t.Errorf("api = %v, want レビュー用の App の API(実装用で代わりに書かない)", api)
		}
		if _, installation, err = e.appSvc.ReviewerForRepository(ctx, e.ws, 20); err != nil || installation != 2 {
			t.Errorf("installation = %d, err = %v, want 2", installation, err)
		}
	})

	t.Run("App はあるがリポジトリが見えなければ ErrReviewerNotInstalled", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		_, reviewerAPI := e.registerReviewer(t)
		reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2)}
		reviewerAPI.Repos = map[github.InstallationID][]github.Repository{2: {repoOf(20)}}
		_, _, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10)
		if !errors.Is(err, appgithub.ErrReviewerNotInstalled) || errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrReviewerNotInstalled(ErrNotFound ではない)", err)
		}
		// インストールが 1 つも無い場合も同じ。
		reviewerAPI.AppInstalls = nil
		if _, _, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10); !errors.Is(err, appgithub.ErrReviewerNotInstalled) {
			t.Errorf("インストール 0 件: err = %v, want ErrReviewerNotInstalled", err)
		}
	})

	t.Run("持ち主でないアカウントのインストールは、リポジトリが見えても使わない", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		_, reviewerAPI := e.registerReviewer(t)
		reviewerAPI.AppInstalls = []github.Installation{stranger, ownerInstallation(2)}
		reviewerAPI.Repos = map[github.InstallationID][]github.Repository{3: {repoOf(10)}, 2: {repoOf(20)}}
		if _, installation, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10); !errors.Is(err, appgithub.ErrReviewerNotInstalled) {
			t.Errorf("installation = %d, err = %v, want ErrReviewerNotInstalled", installation, err)
		}
		if got := reviewerAPI.RepositoriesRead(); slices.Contains(got, 3) {
			t.Errorf("持ち主でないインストールのリポジトリを読んだ: %v", got)
		}
	})

	// レビュー用のインストールは、どの場合もリポジトリが見えている。使えるかは、今の実装用の App とその持ち主だけで決まる。
	t.Run("実装用を消すと使わず、同じ持ち主で登録し直すとまた使い、違う持ち主なら使わない", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		_, reviewerAPI := e.registerReviewer(t)
		reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2)}
		reviewerAPI.Repos = map[github.InstallationID][]github.Repository{2: {repoOf(10)}}
		if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); err != nil {
			t.Fatal(err)
		}
		if _, installation, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("実装用なし: installation = %d, err = %v, want ErrNotFound", installation, err)
		}
		e.convertTo(44, "your-new-app")
		e.register(t)
		if api, installation, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10); err != nil || installation != 2 || api != appgithub.API(reviewerAPI) {
			t.Errorf("同じ持ち主: installation = %d, err = %v, want 2", installation, err)
		}
		e.reregister(t, 10)
		if _, installation, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10); !errors.Is(err, appgithub.ErrReviewerNotInstalled) {
			t.Errorf("違う持ち主: installation = %d, err = %v, want ErrReviewerNotInstalled", installation, err)
		}
	})

	t.Run("読む間に消えたインストールは見えないものとして扱う(ErrNotFound を返さない)", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		_, reviewerAPI := e.registerReviewer(t)
		reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2), ownerInstallation(5)}
		reviewerAPI.RepositoriesErr = map[github.InstallationID]error{2: fmt.Errorf("list: %w", domain.ErrNotFound)}
		reviewerAPI.Repos = map[github.InstallationID][]github.Repository{5: {repoOf(10)}}
		if _, installation, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10); err != nil || installation != 5 {
			t.Errorf("installation = %d, err = %v, want 5", installation, err)
		}
		if _, _, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 99); !errors.Is(err, appgithub.ErrReviewerNotInstalled) || errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrReviewerNotInstalled", err)
		}
	})

	t.Run("一時的な失敗・権限の不足を ErrReviewerNotInstalled に変えない", func(t *testing.T) {
		perm := appgithub.PermissionError{Needed: "metadata=read"}
		for name, set := range map[string]func(*githubtest.API) error{
			"インストールの一覧": func(a *githubtest.API) error {
				a.AppInstallsErr = fmt.Errorf("list installations: %w", appgithub.ErrTransient)
				return appgithub.ErrTransient
			},
			"リポジトリの一覧(一時的)": func(a *githubtest.API) error {
				a.RepositoriesErr = map[github.InstallationID]error{2: fmt.Errorf("list: %w", appgithub.ErrTransient)}
				return appgithub.ErrTransient
			},
			"リポジトリの一覧(権限)": func(a *githubtest.API) error {
				a.RepositoriesErr = map[github.InstallationID]error{2: perm}
				return perm
			},
		} {
			t.Run(name, func(t *testing.T) {
				e := newAppEnv(t)
				e.register(t)
				_, reviewerAPI := e.registerReviewer(t)
				reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(2)}
				want := set(reviewerAPI)
				_, _, err := e.appSvc.ReviewerForRepository(ctx, e.ws, 10)
				if !errors.Is(err, want) || errors.Is(err, appgithub.ErrReviewerNotInstalled) {
					t.Errorf("err = %v, want %v のまま", err, want)
				}
			})
		}
	})
}

func TestAppBots(t *testing.T) {
	ctx := context.Background()
	t.Run("実装用とレビュー用の Bot の user.id を実装用のインストールで引く", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		e.registerReviewer(t)
		e.api.Bots = map[string]github.ReviewApp{
			"your-app": {UserID: 100, Slug: "your-app"}, "your-reviewer": {UserID: 200, Slug: "your-reviewer"},
		}
		implementer, reviewer, err := e.appSvc.AppBots(ctx, e.ws, 1)
		if err != nil || implementer != 100 || reviewer != 200 {
			t.Errorf("AppBots = %d, %d, %v, want 100, 200", implementer, reviewer, err)
		}
	})
	t.Run("レビュー用が無ければ reviewer は 0", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		e.api.Bots = map[string]github.ReviewApp{"your-app": {UserID: 100, Slug: "your-app"}}
		implementer, reviewer, err := e.appSvc.AppBots(ctx, e.ws, 1)
		if err != nil || implementer != 100 || reviewer != 0 {
			t.Errorf("AppBots = %d, %d, %v, want 100, 0", implementer, reviewer, err)
		}
	})
	t.Run("GitHub の失敗は返す", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		e.registerReviewer(t)
		// 実装用の Bot が引けない(フェイクは無いスラッグを ErrNotFound にする)
		e.api.Bots = map[string]github.ReviewApp{"your-reviewer": {UserID: 200}}
		if _, _, err := e.appSvc.AppBots(ctx, e.ws, 1); err == nil {
			t.Error("実装用の Bot が引けないのに成功した")
		}
	})
}

// ReviewerBot は read_pull_request が毎回呼ぶので、レビュー用の App の登録が無ければ GitHub を 1 度も呼ばず、あっても実装用の
// Bot は引かない。
func TestReviewerBot(t *testing.T) {
	ctx := context.Background()
	t.Run("登録が無ければ GitHub を呼ばずに 0", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		e.api.Bots = map[string]github.ReviewApp{"your-app": {UserID: 100, Slug: "your-app"}}
		before := e.api.Calls
		if bot, err := e.appSvc.ReviewerBot(ctx, e.ws, 1); err != nil || bot != 0 {
			t.Errorf("ReviewerBot = %d, %v, want 0", bot, err)
		}
		if got := e.api.Calls - before; got != 0 {
			t.Errorf("GitHub を %d 回呼んだ, want 0", got)
		}
	})
	t.Run("登録があればレビュー用の Bot だけを引く", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		e.registerReviewer(t)
		e.api.Bots = map[string]github.ReviewApp{"your-reviewer": {UserID: 200, Slug: "your-reviewer"}}
		before := e.api.Calls
		if bot, err := e.appSvc.ReviewerBot(ctx, e.ws, 1); err != nil || bot != 200 {
			t.Errorf("ReviewerBot = %d, %v, want 200", bot, err)
		}
		if got := e.api.Calls - before; got != 1 {
			t.Errorf("GitHub を %d 回呼んだ, want 1", got)
		}
	})
}

// レビュー用の Bot が GitHub に無い(404)ときは App が無いものとして 0、ほかの失敗は返す。
func TestReviewerBot_GitHubFailures(t *testing.T) {
	ctx := context.Background()
	perm := appgithub.PermissionError{Needed: "metadata=read"}
	for name, tt := range map[string]struct{ err, want error }{
		"404":      {err: fmt.Errorf("%w: review bot", domain.ErrNotFound)},
		"一時的な失敗":   {err: fmt.Errorf("read review bot: %w", appgithub.ErrTransient), want: appgithub.ErrTransient},
		"403":      {err: perm, want: perm},
		"Bot でない人": {err: fmt.Errorf("%w: not a bot", domain.ErrValidation), want: domain.ErrValidation},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAppEnv(t)
			e.register(t)
			e.registerReviewer(t)
			e.api.Bots = map[string]github.ReviewApp{"your-app": {UserID: 100, Slug: "your-app"}}
			e.api.BotErrs = map[string]error{"your-reviewer": tt.err}
			if bot, err := e.appSvc.ReviewerBot(ctx, e.ws, 1); bot != 0 || !errors.Is(err, tt.want) {
				t.Errorf("ReviewerBot = %d, %v, want 0, %v", bot, err, tt.want)
			}
			implementer, reviewer, err := e.appSvc.AppBots(ctx, e.ws, 1)
			if reviewer != 0 || !errors.Is(err, tt.want) || (tt.want == nil) != (implementer == 100) {
				t.Errorf("AppBots = %d, %d, %v, want err %v", implementer, reviewer, err, tt.want)
			}
		})
	}
}
