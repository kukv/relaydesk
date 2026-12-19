package appgithub_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

const newPEM = "-----BEGIN RSA PRIVATE KEY-----\nNEWKEY\n-----END RSA PRIVATE KEY-----\n"

// fullGrants は用途 purpose の Manifest が求める権限とイベントをすべて満たす AppGrants を返す。Manifest から求めるので、
// 権限を足してもテストを直さなくてよい。
func fullGrants(t *testing.T, purpose github.AppPurpose) github.AppGrants {
	t.Helper()
	m := github.NewManifest("", github.AppRegistrationID{}, "")
	if purpose.IsReviewer() {
		m = github.NewReviewerManifest("", github.AppRegistrationID{}, "")
	}
	b, err := json.Marshal(m.DefaultPermissions)
	if err != nil {
		t.Fatal(err)
	}
	perms := map[string]string{}
	if err := json.Unmarshal(b, &perms); err != nil {
		t.Fatal(err)
	}
	return github.AppGrants{Permissions: perms, Events: append([]string{}, m.DefaultEvents...)}
}

// inspectAs は、次の Inspect が App ID appID・スラッグ slug・持ち主の ID owner の App と、用途 purpose に足りる権限を返す
// ようにする。
func (e appEnv) inspectAs(t *testing.T, appID int64, slug string, owner int64, purpose github.AppPurpose) {
	t.Helper()
	e.apps.Inspected = github.App{
		AppID: appID, Slug: slug, Name: slug, HTMLURL: "https://github.example/apps/" + slug, ClientID: "Iv1.inspected",
		Owner: github.Account{ID: owner, Login: "your-org", Type: github.AccountOrganization},
	}
	e.apps.Grants = fullGrants(t, purpose)
}

// openSecrets は App a の封じた秘密 sealed を開ける。
func (e appEnv) openSecrets(t *testing.T, a github.App, sealed []byte) map[string]string {
	t.Helper()
	aad := uuid.UUID(a.Registration)
	plain, err := e.sealer.Open(sealed, aad[:])
	if err != nil {
		t.Fatal(err)
	}
	var secrets map[string]string
	if err := json.Unmarshal(plain, &secrets); err != nil {
		t.Fatal(err)
	}
	return secrets
}

// registerImplementer は、Manifest の流れで App ID 123・持ち主の ID 77・秘密 {cs, old, wold} の実装用の App を登録する。
func (e appEnv) registerImplementer(t *testing.T) githubtest.StoredApp {
	t.Helper()
	e.convertTo(123, "your-app")
	e.apps.App.Owner.ID = 77
	e.apps.Secrets = appgithub.AppSecrets{ClientSecret: "cs", PrivateKey: "old", WebhookSecret: "wold"}
	e.register(t)
	return mustStored(t, e)
}

func TestRegisterExistingApp_Implementer(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
	got, installURL, err := e.appSvc.RegisterExistingApp(ctx, e.admin.ID, e.ws, github.PurposeImplementer,
		appgithub.ExistingAppInput{AppID: 123, PrivateKey: "  " + testPEM + "  "})
	if err != nil {
		t.Fatal(err)
	}
	if got.AppID != 123 || got.WorkspaceID != e.ws || got.Purpose != github.PurposeImplementer {
		t.Errorf("app = %+v", got)
	}
	if want := "https://github.example/apps/your-app/installations/new"; installURL != want {
		t.Errorf("install url = %q, want %q", installURL, want)
	}
	stored := mustStored(t, e)
	if stored.App != got || stored.By != e.admin.ID {
		t.Errorf("stored = %+v by %v, want %+v", stored.App, stored.By, got)
	}
	secrets := e.openSecrets(t, stored.App, stored.Sealed)
	// 前後の空白は除いて保存する
	if secrets["private_key"] != strings.TrimSpace(testPEM) || secrets["webhook_secret"] == "" || secrets["client_secret"] != "" {
		t.Errorf("secrets = %v", secrets)
	}
	wantHook := []githubtest.WebhookCall{{
		AppID: 123, PEM: strings.TrimSpace(testPEM),
		URL: github.WebhookURL("https://relaydesk.example", stored.App.Registration), Secret: secrets["webhook_secret"],
	}}
	if len(e.apps.Webhooks) != 1 || e.apps.Webhooks[0] != wantHook[0] {
		t.Errorf("webhooks = %+v, want %+v", e.apps.Webhooks, wantHook)
	}
	if e.apps.InspectCalledInTx || e.apps.WebhookCalledInTx {
		t.Errorf("github was called inside a transaction: inspect %v, webhook %v", e.apps.InspectCalledInTx, e.apps.WebhookCalledInTx)
	}
}

func TestRegisterExistingApp_Reviewer(t *testing.T) {
	ctx := context.Background()
	register := func(e appEnv) (github.App, string, error) {
		return e.appSvc.RegisterExistingApp(ctx, e.admin.ID, e.ws, github.PurposeReviewer,
			appgithub.ExistingAppInput{AppID: 124, PrivateKey: testPEM})
	}
	t.Run("same owner", func(t *testing.T) {
		e := newAppEnv(t)
		e.registerImplementer(t)
		e.inspectAs(t, 124, "your-reviewer", 77, github.PurposeReviewer)
		got, installURL, err := register(e)
		if err != nil {
			t.Fatal(err)
		}
		if want := "https://github.example/apps/your-reviewer/installations/new"; installURL != want {
			t.Errorf("install url = %q, want %q", installURL, want)
		}
		a, sealed, err := e.repo.FindReviewerApp(ctx, e.ws)
		if err != nil || a != got || !a.Purpose.IsReviewer() || a.AppID != 124 {
			t.Fatalf("reviewer = %+v, %v, want %+v", a, err, got)
		}
		if s := e.openSecrets(t, a, sealed); s["private_key"] != strings.TrimSpace(testPEM) || s["webhook_secret"] != "" || s["client_secret"] != "" {
			t.Errorf("secrets = %v", s)
		}
		if len(e.apps.Webhooks) != 0 {
			t.Errorf("webhooks = %+v, want none", e.apps.Webhooks)
		}
	})
	t.Run("other owner", func(t *testing.T) {
		e := newAppEnv(t)
		e.registerImplementer(t)
		e.inspectAs(t, 124, "your-reviewer", 88, github.PurposeReviewer)
		if _, _, err := register(e); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("err = %v, want ErrValidation", err)
		}
		e.wantNoReviewer(t, e.ws)
	})
	t.Run("no implementer", func(t *testing.T) {
		e := newAppEnv(t)
		e.inspectAs(t, 124, "your-reviewer", 77, github.PurposeReviewer)
		if _, _, err := register(e); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("err = %v, want ErrValidation", err)
		}
		if len(e.apps.InspectPEMs) != 0 {
			t.Error("Inspect was called without the implementer app")
		}
		e.wantNoReviewer(t, e.ws)
	})
}

func TestRegisterExistingApp_MissingPermissions(t *testing.T) {
	e := newAppEnv(t)
	e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
	e.apps.Grants.Permissions["contents"] = "read"
	e.apps.Grants.Events = slices.DeleteFunc(e.apps.Grants.Events, func(ev string) bool { return ev == "status" })
	_, _, err := e.appSvc.RegisterExistingApp(context.Background(), e.admin.ID, e.ws, github.PurposeImplementer,
		appgithub.ExistingAppInput{AppID: 123, PrivateKey: testPEM})
	if want := ": github app lacks permissions: contents:write, event:status"; !errors.Is(err, domain.ErrValidation) || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("err = %v, want ErrValidation ending with %q", err, want)
	}
	if len(e.apps.Webhooks) != 0 {
		t.Errorf("webhooks = %+v, want none", e.apps.Webhooks)
	}
	if _, ok := e.repo.StoredApp(e.ws); ok {
		t.Error("app was saved")
	}
}

func TestRegisterExistingApp_AppIDInUse(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	reg, err := github.NewAppRegistrationID()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.repo.SaveApp(ctx, github.App{Registration: reg, WorkspaceID: e.other, AppID: 123, Purpose: github.PurposeImplementer}, e.admin.ID, nil); err != nil {
		t.Fatal(err)
	}
	e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
	_, _, err = e.appSvc.RegisterExistingApp(ctx, e.admin.ID, e.ws, github.PurposeImplementer,
		appgithub.ExistingAppInput{AppID: 123, PrivateKey: testPEM})
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
	if len(e.apps.Webhooks) != 0 {
		t.Errorf("webhooks = %+v, want none", e.apps.Webhooks)
	}
	if _, ok := e.repo.StoredApp(e.ws); ok {
		t.Error("app was saved")
	}
}

func TestRegisterExistingApp_Permissions(t *testing.T) {
	ctx := context.Background()
	in := appgithub.ExistingAppInput{AppID: 123, PrivateKey: testPEM}
	t.Run("not a member", func(t *testing.T) {
		e := newAppEnv(t)
		e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
		if _, _, err := e.appSvc.RegisterExistingApp(ctx, e.member.ID, e.other, github.PurposeImplementer, in); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
		if len(e.apps.InspectPEMs) != 0 {
			t.Error("Inspect was called")
		}
	})
	t.Run("member", func(t *testing.T) {
		e := newAppEnv(t)
		e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
		if _, _, err := e.appSvc.RegisterExistingApp(ctx, e.member.ID, e.ws, github.PurposeImplementer, in); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("err = %v, want ErrForbidden", err)
		}
		if len(e.apps.InspectPEMs) != 0 {
			t.Error("Inspect was called")
		}
	})
	t.Run("invalid input", func(t *testing.T) {
		e := newAppEnv(t)
		e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
		for _, bad := range []appgithub.ExistingAppInput{{AppID: 0, PrivateKey: testPEM}, {AppID: 123, PrivateKey: "  "}} {
			if _, _, err := e.appSvc.RegisterExistingApp(ctx, e.admin.ID, e.ws, github.PurposeImplementer, bad); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("%d: err = %v, want ErrValidation", bad.AppID, err)
			}
		}
		if len(e.apps.InspectPEMs) != 0 {
			t.Error("Inspect was called")
		}
	})
	t.Run("disabled", func(t *testing.T) {
		e := newAppEnv(t)
		if _, _, err := e.svc.RegisterExistingApp(ctx, e.admin.ID, e.ws, github.PurposeImplementer, in); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("already registered", func(t *testing.T) {
		e := newAppEnv(t)
		before := e.registerImplementer(t)
		e.inspectAs(t, 200, "another-app", 77, github.PurposeImplementer)
		_, _, err := e.appSvc.RegisterExistingApp(ctx, e.admin.ID, e.ws, github.PurposeImplementer,
			appgithub.ExistingAppInput{AppID: 200, PrivateKey: testPEM})
		if !errors.Is(err, domain.ErrConflict) {
			t.Errorf("err = %v, want ErrConflict", err)
		}
		if len(e.apps.Webhooks) != 0 {
			t.Errorf("webhooks = %+v, want none", e.apps.Webhooks)
		}
		if got := mustStored(t, e); got.App != before.App {
			t.Errorf("stored = %+v, want unchanged", got.App)
		}
	})
}

func TestRegisterExistingApp_WebhookFails(t *testing.T) {
	e := newAppEnv(t)
	e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
	e.apps.SetWebhookErr = errors.New("status 500")
	_, _, err := e.appSvc.RegisterExistingApp(context.Background(), e.admin.ID, e.ws, github.PurposeImplementer,
		appgithub.ExistingAppInput{AppID: 123, PrivateKey: testPEM})
	if err == nil || errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want a non-validation error", err)
	}
	if len(e.apps.Webhooks) != 1 {
		t.Errorf("webhooks = %+v, want the failed PATCH only", e.apps.Webhooks)
	}
	if _, ok := e.repo.StoredApp(e.ws); ok {
		t.Error("app was saved")
	}
}

func TestRotatePrivateKey_Implementer(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	before := e.registerImplementer(t)
	e.inspectAs(t, 123, "renamed", 77, github.PurposeImplementer)
	// 持ち主(ID は同じ)のログイン名も GitHub で変えられる。種類は登録のまま残す
	e.apps.Inspected.Owner.Login, e.apps.Inspected.Owner.Type = "renamed-org", github.AccountUser
	got, installURL, err := e.appSvc.RotatePrivateKey(ctx, e.admin.ID, e.ws, github.PurposeImplementer, " "+newPEM+" ")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://github.example/apps/renamed/installations/new"; installURL != want {
		t.Errorf("install url = %q, want %q", installURL, want)
	}
	stored := mustStored(t, e)
	if stored.App != got || got.Registration != before.App.Registration || got.AppID != 123 || got.Slug != "renamed" ||
		got.Name != "renamed" || got.HTMLURL != "https://github.example/apps/renamed" || got.ClientID != "Iv1.inspected" ||
		got.Owner != (github.Account{ID: 77, Login: "renamed-org", Type: before.App.Owner.Type}) {
		t.Errorf("stored = %+v, returned %+v", stored.App, got)
	}
	secrets := e.openSecrets(t, stored.App, stored.Sealed)
	pem := strings.TrimSpace(newPEM)
	if secrets["client_secret"] != "cs" || secrets["private_key"] != pem || secrets["webhook_secret"] == "" || secrets["webhook_secret"] == "wold" {
		t.Errorf("secrets = %v", secrets)
	}
	want := githubtest.WebhookCall{
		AppID: 123, PEM: pem, URL: github.WebhookURL("https://relaydesk.example", before.App.Registration), Secret: secrets["webhook_secret"],
	}
	if len(e.apps.Webhooks) != 1 || e.apps.Webhooks[0] != want {
		t.Errorf("webhooks = %+v, want [%+v]", e.apps.Webhooks, want)
	}
	if len(e.apps.InspectPEMs) != 1 || e.apps.InspectPEMs[0] != pem {
		t.Errorf("inspected with %q", e.apps.InspectPEMs)
	}
	if e.apps.InspectCalledInTx || e.apps.WebhookCalledInTx {
		t.Errorf("github was called inside a transaction: inspect %v, webhook %v", e.apps.InspectCalledInTx, e.apps.WebhookCalledInTx)
	}
	if _, _, err := e.appSvc.APIFor(ctx, e.ws); err != nil || e.apps.PEM != pem {
		t.Errorf("ForApp got PEM %q, %v, want the new key", e.apps.PEM, err)
	}
}

func TestRotatePrivateKey_Reviewer(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	impl := e.registerImplementer(t)
	reviewer, _ := e.registerReviewer(t)
	_, beforeSealed, err := e.repo.FindReviewerApp(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	before := e.openSecrets(t, reviewer, beforeSealed)
	e.inspectAs(t, reviewer.AppID, reviewer.Slug, 77, github.PurposeReviewer)
	got, _, err := e.appSvc.RotatePrivateKey(ctx, e.admin.ID, e.ws, github.PurposeReviewer, newPEM)
	if err != nil {
		t.Fatal(err)
	}
	a, sealed, err := e.repo.FindReviewerApp(ctx, e.ws)
	if err != nil || a != got || a.Registration != reviewer.Registration {
		t.Fatalf("reviewer = %+v, %v, want %+v", a, err, got)
	}
	s := e.openSecrets(t, a, sealed)
	if s["private_key"] != strings.TrimSpace(newPEM) || s["client_secret"] != before["client_secret"] || s["webhook_secret"] != before["webhook_secret"] {
		t.Errorf("secrets = %v, before %v", s, before)
	}
	if len(e.apps.Webhooks) != 0 {
		t.Errorf("webhooks = %+v, want none", e.apps.Webhooks)
	}
	if got := mustStored(t, e); got.App != impl.App || string(got.Sealed) != string(impl.Sealed) {
		t.Errorf("implementer = %+v, want unchanged", got.App)
	}
}

// レビュー用の鍵は、実装用の App の登録を消した後でも入れ替えられる(入れ替えは実装用を見ない)。
func TestRotatePrivateKey_ReviewerWithoutImplementer(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.registerImplementer(t)
	reviewer, _ := e.registerReviewer(t)
	if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	e.inspectAs(t, reviewer.AppID, reviewer.Slug, 77, github.PurposeReviewer)
	if _, _, err := e.appSvc.RotatePrivateKey(ctx, e.admin.ID, e.ws, github.PurposeReviewer, newPEM); err != nil {
		t.Fatal(err)
	}
	a, sealed, err := e.repo.FindReviewerApp(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if s := e.openSecrets(t, a, sealed); s["private_key"] != strings.TrimSpace(newPEM) {
		t.Errorf("private key was not rotated: %v", s)
	}
}

// wantUnchanged は実装用の App の登録と封じた秘密が before のままであることを確かめる。
func (e appEnv) wantUnchanged(t *testing.T, before githubtest.StoredApp) {
	t.Helper()
	got := mustStored(t, e)
	if got.App != before.App {
		t.Errorf("app = %+v, want %+v", got.App, before.App)
	}
	if s := e.openSecrets(t, got.App, got.Sealed); s["private_key"] != "old" || s["webhook_secret"] != "wold" || s["client_secret"] != "cs" {
		t.Errorf("secrets = %v, want unchanged", s)
	}
}

func TestRotatePrivateKey_RejectsOtherApp(t *testing.T) {
	e := newAppEnv(t)
	before := e.registerImplementer(t)
	e.inspectAs(t, 999, "other-app", 77, github.PurposeImplementer)
	if _, _, err := e.appSvc.RotatePrivateKey(context.Background(), e.admin.ID, e.ws, github.PurposeImplementer, newPEM); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
	if len(e.apps.Webhooks) != 0 {
		t.Errorf("webhooks = %+v, want none", e.apps.Webhooks)
	}
	e.wantUnchanged(t, before)
}

func TestRotatePrivateKey_OwnerChanged(t *testing.T) {
	e := newAppEnv(t)
	before := e.registerImplementer(t)
	e.inspectAs(t, 123, "your-app", 88, github.PurposeImplementer)
	_, _, err := e.appSvc.RotatePrivateKey(context.Background(), e.admin.ID, e.ws, github.PurposeImplementer, newPEM)
	if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "github app owner has changed") {
		t.Errorf("err = %v, want ErrValidation (owner has changed)", err)
	}
	if len(e.apps.Webhooks) != 0 {
		t.Errorf("webhooks = %+v, want none", e.apps.Webhooks)
	}
	e.wantUnchanged(t, before)
}

func TestRotatePrivateKey_NoApp(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
	for _, purpose := range []github.AppPurpose{github.PurposeImplementer, github.PurposeReviewer} {
		if _, _, err := e.appSvc.RotatePrivateKey(ctx, e.admin.ID, e.ws, purpose, newPEM); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", purpose, err)
		}
		// App が無いことを、鍵の入力より先に確かめる(権限 → App → 鍵の順)
		if _, _, err := e.appSvc.RotatePrivateKey(ctx, e.admin.ID, e.ws, purpose, " "); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s with an empty key: err = %v, want ErrNotFound", purpose, err)
		}
	}
	if len(e.apps.InspectPEMs) != 0 {
		t.Error("Inspect was called")
	}
}

func TestRotatePrivateKey_Permissions(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	before := e.registerImplementer(t)
	e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
	if _, _, err := e.appSvc.RotatePrivateKey(ctx, e.member.ID, e.ws, github.PurposeImplementer, newPEM); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	if _, _, err := e.appSvc.RotatePrivateKey(ctx, e.member.ID, e.other, github.PurposeImplementer, newPEM); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("not a member: err = %v, want ErrNotFound", err)
	}
	if _, _, err := e.appSvc.RotatePrivateKey(ctx, e.admin.ID, e.ws, github.PurposeImplementer, " "); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("empty key: err = %v, want ErrValidation", err)
	}
	if _, _, err := e.svc.RotatePrivateKey(ctx, e.admin.ID, e.ws, github.PurposeImplementer, newPEM); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("disabled: err = %v, want ErrNotFound", err)
	}
	if len(e.apps.InspectPEMs) != 0 {
		t.Error("Inspect was called")
	}
	e.wantUnchanged(t, before)
}

func TestRotatePrivateKey_WebhookFails(t *testing.T) {
	e := newAppEnv(t)
	before := e.registerImplementer(t)
	e.inspectAs(t, 123, "renamed", 77, github.PurposeImplementer)
	e.apps.SetWebhookErr = errors.New("status 500")
	_, _, err := e.appSvc.RotatePrivateKey(context.Background(), e.admin.ID, e.ws, github.PurposeImplementer, newPEM)
	if err == nil || errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want a non-validation error", err)
	}
	if len(e.apps.Webhooks) != 1 {
		t.Errorf("webhooks = %+v, want the failed PATCH only", e.apps.Webhooks)
	}
	e.wantUnchanged(t, before)
}

// replacedRepo は、鍵の入れ替えの読み直し(FindAppForUpdate)で別の登録 ID の App を返す(入れ替えの間に登録を消して
// 登録し直された状態)。
type replacedRepo struct{ *githubtest.Repo }

func (r replacedRepo) FindAppForUpdate(ctx context.Context, ws workspace.ID, purpose github.AppPurpose) (github.App, []byte, error) {
	a, sealed, err := r.Repo.FindAppForUpdate(ctx, ws, purpose)
	a.Registration = github.AppRegistrationID(uuid.New())
	return a, sealed, err
}

func TestRotatePrivateKey_Replaced(t *testing.T) {
	e := newAppEnv(t)
	before := e.registerImplementer(t)
	e.inspectAs(t, 123, "renamed", 77, github.PurposeImplementer)
	svc := newAppService(e.env, replacedRepo{e.repo}, e.apps, e.sealer)
	if _, _, err := svc.RotatePrivateKey(context.Background(), e.admin.ID, e.ws, github.PurposeImplementer, newPEM); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
	e.wantUnchanged(t, before)
}

// 封じた秘密を開けられない登録では、GitHub を呼ばずに失敗する(Webhook の秘密を書き換えてから保存で失敗しないため)。
func TestRotatePrivateKey_UnreadableSecrets(t *testing.T) {
	e := newAppEnv(t)
	before := e.registerImplementer(t)
	e.inspectAs(t, 123, "renamed", 77, github.PurposeImplementer)
	other, err := secretbox.New(bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc := newAppService(e.env, e.repo, e.apps, other)
	if _, _, err := svc.RotatePrivateKey(context.Background(), e.admin.ID, e.ws, github.PurposeImplementer, newPEM); err == nil {
		t.Error("err = nil, want an error")
	}
	if len(e.apps.InspectPEMs) != 0 || len(e.apps.Webhooks) != 0 {
		t.Errorf("github was called: inspect %d, webhooks %+v", len(e.apps.InspectPEMs), e.apps.Webhooks)
	}
	e.wantUnchanged(t, before)
}

// GitHub が要求を受け付けない(ErrRejected。PUBLIC_URL を受けない 422 など)なら、登録・入れ替えは ErrValidation にして
// 理由を利用者に返す。呼び出しの上限(ErrRateLimited)と、分類の無い失敗(5xx など)は ErrValidation にしない。
func TestExistingApp_GitHubRejects(t *testing.T) {
	ctx := context.Background()
	rejected := fmt.Errorf("set github app webhook: %w: status 422", github.ErrRejected)
	limited := fmt.Errorf("inspect github app: %w: status 429", github.ErrRateLimited)
	register := func(e appEnv) error {
		_, _, err := e.appSvc.RegisterExistingApp(ctx, e.admin.ID, e.ws, github.PurposeImplementer,
			appgithub.ExistingAppInput{AppID: 123, PrivateKey: testPEM})
		return err
	}
	rotate := func(e appEnv) error {
		_, _, err := e.appSvc.RotatePrivateKey(ctx, e.admin.ID, e.ws, github.PurposeImplementer, newPEM)
		return err
	}
	for _, tc := range []struct {
		name           string
		existing       bool
		call           func(appEnv) error
		inspectErr     error
		webhookErr     error
		wantValidation bool
	}{
		{name: "register: webhook rejected", call: register, webhookErr: rejected, wantValidation: true},
		{name: "register: inspect rejected", call: register, inspectErr: rejected, wantValidation: true},
		{name: "register: rate limited", call: register, inspectErr: limited},
		{name: "register: server error", call: register, webhookErr: errors.New("set github app webhook: status 502")},
		{name: "rotate: webhook rejected", existing: true, call: rotate, webhookErr: rejected, wantValidation: true},
		{name: "rotate: inspect rejected", existing: true, call: rotate, inspectErr: rejected, wantValidation: true},
		{name: "rotate: rate limited", existing: true, call: rotate, webhookErr: limited},
		{name: "rotate: server error", existing: true, call: rotate, webhookErr: errors.New("set github app webhook: status 502")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAppEnv(t)
			if tc.existing {
				e.registerImplementer(t)
			}
			e.inspectAs(t, 123, "your-app", 77, github.PurposeImplementer)
			e.apps.InspectErr, e.apps.SetWebhookErr = tc.inspectErr, tc.webhookErr
			err := tc.call(e)
			if err == nil || errors.Is(err, domain.ErrValidation) != tc.wantValidation {
				t.Fatalf("err = %v, want validation %v", err, tc.wantValidation)
			}
			if tc.wantValidation && !strings.Contains(err.Error(), "status 422") {
				t.Errorf("err = %v, want the status", err)
			}
		})
	}
}
