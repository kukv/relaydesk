package appgithub_test

import (
	"bytes"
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

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

var t0 = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

type env struct {
	svc           *appgithub.Service
	repo          *githubtest.Repo
	api           *githubtest.API
	wsRepo        *workspacetest.Workspaces
	workspaces    *appworkspace.Service
	admin, member user.User
	ws, other     workspace.ID
	now           *time.Time
}

func seedUser(t *testing.T, users *usertest.Users, name string) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n}).GrantSystemAdmin()
	if err := users.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

// newEnv は admin(管理者)と member がいるワークスペース ws と、admin だけの別のワークスペース other を作る。svc は
// GitHub 連携が無効な Service(Apps と Sealer が無い)。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(), nil, nil, time.Now, &apptest.Recorder{})
	e := env{
		repo: githubtest.NewRepo(), api: &githubtest.API{InTx: workspacetest.InTx}, wsRepo: wsRepo, workspaces: workspaces,
		admin: seedUser(t, users, "admin"), member: seedUser(t, users, "member"),
	}
	n, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, e.admin.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: e.member.ID.Principal(), DisplayName: e.member.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	n, _ = workspace.NewName("B")
	other, err := workspaces.Create(ctx, e.admin.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.other = other.ID
	now := t0
	e.now = &now
	e.svc = appgithub.NewService(appgithub.Deps{
		Repo: e.repo, Scopes: workspaces, Tx: wsRepo.Tx(), Events: &apptest.Recorder{},
		Config: appgithub.Settings{WebURL: "https://github.example"},
		Now:    func() time.Time { return *e.now },
	})
	return e
}

const testPEM = "-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY-----\n"

type appEnv struct {
	env
	apps   *githubtest.Apps
	sealer *secretbox.Box
	appSvc *appgithub.Service
}

// newAppEnv は newEnv に、App ごとの連携(公開 URL・封じる鍵・App のクライアント)を足した Service を作る。
// GitHub の変換は code "good" にだけ App を返す。
func newAppEnv(t *testing.T) appEnv {
	t.Helper()
	e := newEnv(t)
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	apps := &githubtest.Apps{
		Code: "good",
		App: github.App{
			AppID: 42, Slug: "your-app", Name: "your-app", HTMLURL: "https://github.example/apps/your-app", ClientID: "Iv1.x",
			Owner: github.Account{ID: 9, Login: "your-org", Type: github.AccountOrganization},
		},
		Secrets: appgithub.AppSecrets{ClientSecret: "client-secret", PrivateKey: testPEM, WebhookSecret: "hook-secret"},
		API:     e.api,
		InTx:    workspacetest.InTx,
	}
	return appEnv{env: e, apps: apps, sealer: box, appSvc: newAppService(e, e.repo, apps, box)}
}

// newAppService は、App ごとの連携が有効な Service を repo で組む(newAppEnv と、Repository を包むテストで同じ組み立てを使う)。
// トランザクションは repo によらず、e の GitHub とワークスペースのフェイクのもの。
func newAppService(e env, repo appgithub.Repository, apps *githubtest.Apps, box *secretbox.Box) *appgithub.Service {
	return appgithub.NewService(appgithub.Deps{
		Repo: repo, Scopes: e.workspaces, Tx: bothTx{e.repo.Tx(), e.wsRepo.Tx()}, Events: &apptest.Recorder{},
		Apps: apps, Sealer: box,
		Config: appgithub.Settings{WebURL: "https://github.example", PublicURL: "https://relaydesk.example"},
		Now:    func() time.Time { return *e.now },
	})
}

// bothTx は GitHub とワークスペースのフェイクを 1 つのトランザクションで巻き戻す(実 DB と同じく、どちらの書き込みも
// fn の失敗で戻る)。
type bothTx struct{ outer, inner app.TxRunner }

func (b bothTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	return b.outer.InTx(ctx, func(ctx context.Context) error { return b.inner.InTx(ctx, fn) })
}

func orgInput() appgithub.AppManifestInput {
	return appgithub.AppManifestInput{AccountType: github.AccountOrganization, Organization: "your-org", Name: " relaydesk-your-org "}
}

// start は admin で Manifest を始め、intent の state を返す。
func (e appEnv) start(t *testing.T) string {
	t.Helper()
	u, _, err := e.appSvc.StartAppManifest(context.Background(), e.admin.ID, e.ws, orgInput())
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Query().Get("state")
}

// register は admin で App を登録し終える。
func (e appEnv) register(t *testing.T) {
	t.Helper()
	if _, err := e.appSvc.CompleteAppManifest(context.Background(), e.admin.ID, "good", e.start(t)); err != nil {
		t.Fatal(err)
	}
}

func TestStartAppManifest(t *testing.T) {
	ctx := context.Background()
	t.Run("admin", func(t *testing.T) {
		e := newAppEnv(t)
		u, manifest, err := e.appSvc.StartAppManifest(ctx, e.admin.ID, e.ws, orgInput())
		if err != nil {
			t.Fatal(err)
		}
		is := e.repo.AppIntents()
		if len(is) != 1 {
			t.Fatalf("intents = %+v", is)
		}
		i := is[0]
		if i.User != e.admin.ID || i.Workspace != e.ws || !i.ExpiresAt.Equal(t0.Add(time.Hour)) || i.State == "" ||
			i.Purpose != github.PurposeImplementer {
			t.Errorf("intent = %+v", i)
		}
		if want := "https://github.example/organizations/your-org/settings/apps/new?state=" + url.QueryEscape(i.State); u != want {
			t.Errorf("url = %q, want %q", u, want)
		}
		var m github.Manifest
		if err := json.Unmarshal([]byte(manifest), &m); err != nil {
			t.Fatal(err)
		}
		hook := "https://relaydesk.example/webhooks/github/" + i.Registration.String()
		if m.Name != "relaydesk-your-org" || m.HookAttributes.URL != hook || m.RedirectURL != "https://relaydesk.example/github/app-created" {
			t.Errorf("manifest = %+v", m)
		}
	})
	t.Run("user account", func(t *testing.T) {
		e := newAppEnv(t)
		u, _, err := e.appSvc.StartAppManifest(ctx, e.admin.ID, e.ws, appgithub.AppManifestInput{AccountType: github.AccountUser, Name: "mine"})
		if err != nil || !strings.HasPrefix(u, "https://github.example/settings/apps/new?state=") {
			t.Errorf("url = %q, %v", u, err)
		}
	})
	t.Run("member", func(t *testing.T) {
		e := newAppEnv(t)
		if _, _, err := e.appSvc.StartAppManifest(ctx, e.member.ID, e.ws, orgInput()); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("err = %v, want ErrForbidden", err)
		}
		if len(e.repo.AppIntents()) != 0 {
			t.Error("intent was written")
		}
	})
	t.Run("already registered", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		if _, _, err := e.appSvc.StartAppManifest(ctx, e.admin.ID, e.ws, orgInput()); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("err = %v, want ErrConflict", err)
		}
	})
	t.Run("invalid input", func(t *testing.T) {
		e := newAppEnv(t)
		for _, in := range []appgithub.AppManifestInput{
			{AccountType: github.AccountOrganization, Organization: "your-org", Name: "  "},
			{AccountType: github.AccountOrganization, Organization: "your-org", Name: strings.Repeat("a", 35)},
			{AccountType: github.AccountOrganization, Organization: "", Name: "x"},
			{AccountType: github.AccountOrganization, Organization: "-bad", Name: "x"},
		} {
			if _, _, err := e.appSvc.StartAppManifest(ctx, e.admin.ID, e.ws, in); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("%+v: err = %v, want ErrValidation", in, err)
			}
		}
	})
	// 権限の確かめは入力の検証より先(メンバーでなければ 404、管理者でなければ 403 で、400 にしない)。
	t.Run("scope before input", func(t *testing.T) {
		e := newAppEnv(t)
		bad := appgithub.AppManifestInput{AccountType: "Enterprise", Name: "  "}
		if _, _, err := e.appSvc.StartAppManifest(ctx, e.member.ID, e.other, bad); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("non-member: err = %v, want ErrNotFound", err)
		}
		if _, _, err := e.appSvc.StartAppManifest(ctx, e.member.ID, e.ws, bad); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("member: err = %v, want ErrForbidden", err)
		}
		if _, _, err := e.appSvc.StartAppManifest(ctx, e.admin.ID, e.ws, bad); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("admin: err = %v, want ErrValidation", err)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		e := newAppEnv(t)
		if _, _, err := e.svc.StartAppManifest(ctx, e.admin.ID, e.ws, orgInput()); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestCompleteAppManifest(t *testing.T) {
	ctx := context.Background()
	t.Run("valid state", func(t *testing.T) {
		e := newAppEnv(t)
		state := e.start(t)
		reg := e.repo.AppIntents()[0].Registration
		ws, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state)
		if err != nil || ws != e.ws {
			t.Fatalf("ws = %v, err = %v", ws, err)
		}
		if e.apps.CalledInTx {
			t.Error("ConvertManifest was called inside a transaction")
		}
		stored, ok := e.repo.StoredApp(e.ws)
		if !ok || stored.App.Registration != reg || stored.App.WorkspaceID != e.ws || stored.App.AppID != 42 || stored.By != e.admin.ID ||
			stored.App.Purpose != github.PurposeImplementer {
			t.Fatalf("stored = %+v, %v", stored.App, ok)
		}
		if bytes.Contains(stored.Sealed, []byte("BEGIN")) || bytes.Contains(stored.Sealed, []byte("hook-secret")) {
			t.Error("secrets are stored in plain text")
		}
		aad := uuid.UUID(reg)
		plain, err := e.sealer.Open(stored.Sealed, aad[:])
		if err != nil {
			t.Fatal(err)
		}
		var secrets map[string]string
		if err := json.Unmarshal(plain, &secrets); err != nil {
			t.Fatal(err)
		}
		if secrets["client_secret"] != "client-secret" || secrets["private_key"] != testPEM || secrets["webhook_secret"] != "hook-secret" {
			t.Errorf("secrets = %v", secrets)
		}
		other := uuid.New()
		if _, err := e.sealer.Open(stored.Sealed, other[:]); err == nil {
			t.Error("opened with another registration id")
		}
		if len(e.repo.AppIntents()) != 0 {
			t.Error("intent was not taken")
		}
		// 2 回目は intent が無いので 400。
		if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("second: err = %v, want ErrValidation", err)
		}
	})
	t.Run("other user's state", func(t *testing.T) {
		e := newAppEnv(t)
		state := e.start(t)
		if _, err := e.appSvc.CompleteAppManifest(ctx, e.member.ID, "good", state); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("err = %v, want ErrValidation", err)
		}
		if e.apps.Converts != 0 {
			t.Error("ConvertManifest was called")
		}
	})
	t.Run("expired state", func(t *testing.T) {
		e := newAppEnv(t)
		state := e.start(t)
		*e.now = t0.Add(time.Hour)
		if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("err = %v, want ErrValidation", err)
		}
	})
	t.Run("no longer admin", func(t *testing.T) {
		e := newAppEnv(t)
		state := e.start(t)
		e.demoteAdmin(t)
		if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("err = %v, want ErrForbidden", err)
		}
		if e.apps.Converts != 0 {
			t.Error("ConvertManifest was called")
		}
		if _, ok := e.repo.StoredApp(e.ws); ok {
			t.Error("app was saved")
		}
	})
	t.Run("already registered", func(t *testing.T) {
		e := newAppEnv(t)
		state := e.start(t)
		e.register(t)
		converts := e.apps.Converts
		if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("err = %v, want ErrConflict", err)
		}
		if e.apps.Converts != converts {
			t.Error("ConvertManifest was called")
		}
	})
	// 変換の間に別の登録が済んだ(または管理者でなくなった)ら、トランザクションの中の確かめ直しで負ける。
	// 何も保存せず、intent も残す。
	t.Run("lost race during conversion", func(t *testing.T) {
		for _, tt := range []struct {
			name   string
			during func(t *testing.T, e appEnv)
			want   error
		}{
			{"registered elsewhere", func(t *testing.T, e appEnv) {
				competing := github.App{Registration: github.AppRegistrationID(uuid.New()), WorkspaceID: e.ws, AppID: 7, Slug: "competing", Purpose: github.PurposeImplementer}
				if err := e.repo.SaveApp(context.Background(), competing, e.admin.ID, []byte("x")); err != nil {
					t.Fatal(err)
				}
			}, domain.ErrConflict},
			{"demoted", func(t *testing.T, e appEnv) { e.demoteAdmin(t) }, domain.ErrForbidden},
		} {
			t.Run(tt.name, func(t *testing.T) {
				e := newAppEnv(t)
				state := e.start(t)
				e.apps.OnConvert = func() { tt.during(t, e) }
				if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "good", state); !errors.Is(err, tt.want) {
					t.Fatalf("err = %v, want %v", err, tt.want)
				}
				if stored, ok := e.repo.StoredApp(e.ws); ok && stored.App.AppID == 42 {
					t.Error("converted app was saved")
				}
				if len(e.repo.AppIntents()) != 1 {
					t.Error("intent was taken")
				}
			})
		}
	})
	t.Run("conversion rejected", func(t *testing.T) {
		e := newAppEnv(t)
		state := e.start(t)
		if _, err := e.appSvc.CompleteAppManifest(ctx, e.admin.ID, "bad", state); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("err = %v, want ErrValidation", err)
		}
		if len(e.repo.AppIntents()) != 1 {
			t.Error("intent was taken")
		}
		if _, ok := e.repo.StoredApp(e.ws); ok {
			t.Error("app was saved")
		}
	})
}

// demoteAdmin は ws に別の管理者を足してから、admin をメンバーにする。
func (e appEnv) demoteAdmin(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	ws, err := e.wsRepo.FindByIDForUpdate(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range ws.Members {
		if m.Principal == e.member.ID.Principal() {
			ws.Members[i].Role = access.RoleAdmin
		}
		if m.Principal == e.admin.ID.Principal() {
			ws.Members[i].Role = access.RoleMember
		}
	}
	if err := e.wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteApp(t *testing.T) {
	ctx := context.Background()
	t.Run("admin", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		reg := mustStored(t, e).App.Registration
		if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); err != nil {
			t.Fatal(err)
		}
		if _, ok := e.repo.StoredApp(e.ws); ok {
			t.Error("app remains")
		}
		if len(e.apps.Forgotten) != 1 || e.apps.Forgotten[0] != reg {
			t.Errorf("forgotten = %v", e.apps.Forgotten)
		}
	})
	t.Run("with reviewer app", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		impl := mustStored(t, e).App
		reviewer, _ := e.registerReviewer(t)
		if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); err != nil {
			t.Fatal(err)
		}
		if a, _, err := e.repo.FindReviewerApp(ctx, e.ws); err != nil || a != reviewer {
			t.Errorf("reviewer after delete = %+v, %v, want unchanged", a, err)
		}
		if f := e.apps.Forgotten; !slices.Equal(f, []github.AppRegistrationID{impl.Registration}) {
			t.Errorf("forgotten = %v, want only the implementer", f)
		}
	})
	t.Run("member", func(t *testing.T) {
		e := newAppEnv(t)
		e.register(t)
		if err := e.appSvc.DeleteApp(ctx, e.member.ID, e.ws); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("err = %v, want ErrForbidden", err)
		}
		if _, ok := e.repo.StoredApp(e.ws); !ok {
			t.Error("app was deleted")
		}
	})
	t.Run("none", func(t *testing.T) {
		e := newAppEnv(t)
		if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
		if len(e.apps.Forgotten) != 0 {
			t.Errorf("forgotten = %v", e.apps.Forgotten)
		}
	})
}

func mustStored(t *testing.T, e appEnv) githubtest.StoredApp {
	t.Helper()
	s, ok := e.repo.StoredApp(e.ws)
	if !ok {
		t.Fatal("no app")
	}
	return s
}

func TestIntegration_App(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	in, err := e.appSvc.Integration(ctx, e.admin.ID, e.ws)
	if err != nil || !in.Enabled || !in.CanManage || in.App != nil {
		t.Fatalf("before = %+v, %v", in, err)
	}
	e.register(t)
	in, err = e.appSvc.Integration(ctx, e.member.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if !in.Enabled || in.CanManage || in.App == nil || in.App.Slug != "your-app" {
		t.Errorf("member = %+v", in)
	}
	if in.InstallURL != "https://github.example/apps/your-app/installations/new" {
		t.Errorf("install url = %q", in.InstallURL)
	}
	// 別のワークスペースには App が無い。
	other, err := e.appSvc.Integration(ctx, e.admin.ID, e.other)
	if err != nil || other.App != nil {
		t.Errorf("other = %+v, %v", other, err)
	}
}

// 連携の様子を読むと、GitHub から App のインストールを取り直し、持ち主のものだけを記録して返す。取り直しに失敗しても
// エラーにせず、保存済みのものを返す。GitHub の API はトランザクションの外で呼ぶ。
func TestIntegration_SyncsInstallations(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.register(t)
	reg := mustStored(t, e).App.Registration
	e.api.AppInstalls = []github.Installation{
		{ID: 1, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization},
		{ID: 2, AccountID: 10, Account: "stranger", AccountType: github.AccountUser},
	}
	in, err := e.appSvc.Integration(ctx, e.member.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Installations) != 1 || in.Installations[0].ID != 1 {
		t.Fatalf("installations = %+v, want only the owner's", in.Installations)
	}
	got, ok := e.repo.Installation(1)
	if !ok || got.Registration != reg || got.WorkspaceID != e.ws || got.Account != "your-org" {
		t.Errorf("recorded = %+v, %v", got, ok)
	}
	if _, ok := e.repo.Installation(2); ok {
		t.Error("another account's installation was recorded")
	}
	if e.api.CalledInTx {
		t.Error("GitHub API was called inside a transaction")
	}

	e.api.AppInstallsErr = errors.New("rate limited")
	in, err = e.appSvc.Integration(ctx, e.member.ID, e.ws)
	if err != nil {
		t.Fatalf("err = %v, want the stored installations", err)
	}
	if len(in.Installations) != 1 || in.Installations[0].ID != 1 {
		t.Errorf("installations after failure = %+v", in.Installations)
	}
	// 無効な連携では読まない。
	if in, err := e.svc.Integration(ctx, e.admin.ID, e.ws); err != nil || in.Enabled || len(in.Installations) != 0 {
		t.Errorf("disabled = %+v, %v", in, err)
	}
}

// インストールの同期で GitHub を読む間に登録が消えたら、インストールを書かない。
func TestSyncInstallations_AppDeletedDuringCall(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.register(t)
	reg := mustStored(t, e).App.Registration
	e.api.AppInstalls = []github.Installation{{ID: 1, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}}
	e.api.OnCall = func() {
		if err := e.repo.DeleteApp(ctx, e.ws); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.appSvc.SyncInstallations(ctx, reg); err != nil {
		t.Fatalf("err = %v", err)
	}
	if _, ok := e.repo.Installation(1); ok {
		t.Error("recorded an installation of a deleted registration")
	}
}

// apiFor は封を開けて、秘密鍵で App のクライアントを作る。App が無ければ ErrNotFound。
func TestAPIFor(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	if _, _, err := e.appSvc.APIFor(ctx, e.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("none: err = %v, want ErrNotFound", err)
	}
	e.register(t)
	api, a, err := e.appSvc.APIFor(ctx, e.ws)
	if err != nil || api == nil || a.WorkspaceID != e.ws || e.apps.PEM != testPEM {
		t.Errorf("api = %v, app = %+v, pem = %q, err = %v", api, a, e.apps.PEM, err)
	}
	e.apps.PEM = ""
	_, a2, err := e.appSvc.APIForRegistration(ctx, a.Registration)
	if err != nil || a2.Registration != a.Registration || e.apps.PEM != testPEM {
		t.Errorf("by registration: app = %+v, err = %v", a2, err)
	}
	if _, _, err := e.appSvc.APIForRegistration(ctx, github.AppRegistrationID(uuid.New())); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown registration: err = %v, want ErrNotFound", err)
	}
	if _, _, err := e.appSvc.APIFor(ctx, workspace.ID(uuid.New())); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown workspace: err = %v, want ErrNotFound", err)
	}
}

// 画面からの取得で GitHub からインストールを読み直すのは、同じ App で 1 分に 1 回まで。
func TestIntegration_SyncAtMostOncePerMinute(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.register(t)
	one := github.Installation{ID: 1, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}
	two := github.Installation{ID: 2, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}
	e.api.AppInstalls = []github.Installation{one}
	if _, err := e.appSvc.Integration(ctx, e.member.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	e.api.AppInstalls = []github.Installation{one, two}
	*e.now = e.now.Add(59 * time.Second)
	in, err := e.appSvc.Integration(ctx, e.member.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Installations) != 1 {
		t.Fatalf("within a minute installations = %+v, want the stored one", in.Installations)
	}
	*e.now = e.now.Add(2 * time.Second)
	if in, err = e.appSvc.Integration(ctx, e.member.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	if len(in.Installations) != 2 {
		t.Errorf("after a minute installations = %+v, want both", in.Installations)
	}
}

// 候補の一覧は、ワークスペースの App の持ち主のインストールすべてのリポジトリをまとめて、名前の順に返す。App が無い・
// 連携が無効なら空。GitHub の API はトランザクションの外で呼ぶ。
func TestRepositories_AllInstallations(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	if got, err := e.appSvc.Repositories(ctx, e.member.ID, e.ws); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no app = %+v, %v, want an empty list", got, err)
	}
	if got, err := e.svc.Repositories(ctx, e.member.ID, e.ws); err != nil || got == nil || len(got) != 0 {
		t.Errorf("disabled = %+v, %v, want an empty list", got, err)
	}
	e.register(t)
	e.api.AppInstalls = []github.Installation{
		{ID: 1, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization},
		{ID: 2, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization},
		{ID: 3, AccountID: 10, Account: "stranger", AccountType: github.AccountUser},
	}
	e.api.Repos = map[github.InstallationID][]github.Repository{
		1: {{ID: 11, FullName: "your-org/web"}},
		2: {{ID: 21, FullName: "your-org/api", Private: true}},
		3: {{ID: 31, FullName: "stranger/x"}},
	}
	got, err := e.appSvc.Repositories(ctx, e.member.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	want := []appgithub.RepositoryChoice{
		{ID: 21, FullName: "your-org/api", Private: true, InstallationID: 2},
		{ID: 11, FullName: "your-org/web", InstallationID: 1},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if e.api.CalledInTx {
		t.Error("GitHub API was called inside a transaction")
	}
	// メンバーでなければ 404。
	if _, err := e.appSvc.Repositories(ctx, e.member.ID, e.other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("non-member err = %v, want ErrNotFound", err)
	}
}

// ResolveRepository は名前(大文字小文字を区別しない)でリポジトリを探し、GitHub の名前で返す。権限は見ない。
func TestResolveRepository(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	if _, err := e.appSvc.ResolveRepository(ctx, e.ws, "your-org/api"); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "github not configured") {
		t.Errorf("no app err = %v, want github not configured", err)
	}
	if _, err := e.svc.ResolveRepository(ctx, e.ws, "your-org/api"); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "github not configured") {
		t.Errorf("disabled err = %v, want github not configured", err)
	}
	e.register(t)
	e.api.AppInstalls = []github.Installation{
		{ID: 1, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization},
		{ID: 2, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization},
	}
	e.api.Repos = map[github.InstallationID][]github.Repository{
		1: {{ID: 11, FullName: "your-org/web"}},
		2: {{ID: 21, FullName: "Your-Org/API", Private: true}},
	}
	got, err := e.appSvc.ResolveRepository(ctx, e.ws, "your-org/api")
	if err != nil {
		t.Fatal(err)
	}
	if want := (appgithub.RepositoryChoice{ID: 21, FullName: "Your-Org/API", Private: true, InstallationID: 2}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if _, err := e.appSvc.ResolveRepository(ctx, e.ws, "your-org/none"); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown repository") {
		t.Errorf("unknown err = %v, want unknown repository", err)
	}
	// 読む間に消えたインストール(GitHub の 404)は飛ばし、残りから探す。
	e.api.RepositoriesErr = map[github.InstallationID]error{2: fmt.Errorf("%w: list repositories", domain.ErrNotFound)}
	if got, err := e.appSvc.ResolveRepository(ctx, e.ws, "your-org/web"); err != nil || got.ID != 11 {
		t.Errorf("after an installation vanished = %+v, %v", got, err)
	}
	if _, err := e.appSvc.ResolveRepository(ctx, e.ws, "your-org/api"); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown repository") {
		t.Errorf("vanished installation's repository err = %v, want unknown repository", err)
	}
	// GitHub の失敗はそのまま返す(unknown repository・github not configured にせず、404 も ErrNotFound にしない)。
	for _, apiErr := range []error{errors.New("rate limited"), fmt.Errorf("%w: app", domain.ErrNotFound)} {
		e.api.AppInstallsErr = apiErr
		_, err := e.appSvc.ResolveRepository(ctx, e.ws, "your-org/api")
		if err == nil || errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrNotFound) {
			t.Errorf("resolve with api failure %v: err = %v", apiErr, err)
		}
		got, err := e.appSvc.Repositories(ctx, e.member.ID, e.ws)
		if err == nil || errors.Is(err, domain.ErrNotFound) {
			t.Errorf("list with api failure %v: %+v, %v", apiErr, got, err)
		}
	}
}

// ResolveRepositoryByID は名前によらずリポジトリの ID で探す。App が GitHub に無い(404)ことは、エージェントの道具が
// 呼び直し続けないよう、一時的でない失敗(ErrRejected)で返す。
func TestResolveRepositoryByID(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	if _, err := e.appSvc.ResolveRepositoryByID(ctx, e.ws, 21); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("no app err = %v, want ErrValidation", err)
	}
	e.register(t)
	e.api.AppInstalls = []github.Installation{{ID: 2, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}}
	e.api.Repos = map[github.InstallationID][]github.Repository{2: {{ID: 999, FullName: "your-org/api"}, {ID: 21, FullName: "your-org/renamed"}}}
	if got, err := e.appSvc.ResolveRepositoryByID(ctx, e.ws, 21); err != nil || got.FullName != "your-org/renamed" || got.InstallationID != 2 {
		t.Errorf("got %+v, %v, want your-org/renamed", got, err)
	}
	if _, err := e.appSvc.ResolveRepositoryByID(ctx, e.ws, 22); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("unknown err = %v, want ErrValidation", err)
	}
	e.api.AppInstallsErr = fmt.Errorf("%w: app", domain.ErrNotFound)
	if _, err := e.appSvc.ResolveRepositoryByID(ctx, e.ws, 21); !errors.Is(err, github.ErrRejected) || errors.Is(err, domain.ErrNotFound) {
		t.Errorf("app missing on github err = %v, want ErrRejected", err)
	}
}

// HasInstallation は記録した、今の実装用の App のインストールだけを認め、GitHub を呼ばない。ほかの App の登録の
// ものは違う。
func TestHasInstallation(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	has := func(id int64, want bool) {
		t.Helper()
		if got, err := e.appSvc.HasInstallation(ctx, e.ws, id); err != nil || got != want {
			t.Errorf("HasInstallation(%d) = %v, %v, want %v", id, got, err, want)
		}
	}
	e.repo.SeedInstallation(github.Installation{ID: 1, Registration: github.AppRegistrationID(uuid.New()), WorkspaceID: e.ws})
	has(1, false) // App が無い。
	e.register(t)
	app, _, err := e.repo.FindApp(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	e.repo.SeedInstallation(github.Installation{ID: 2, Registration: app.Registration, WorkspaceID: e.ws})
	has(1, false)
	has(2, true)
	if e.api.Calls != 0 {
		t.Errorf("GitHub を %d 回呼んだ", e.api.Calls)
	}
}

// OpenIssues・Issue は作業するリポジトリの Issue を、ワークスペースの App で読む。App が無い・連携が無効なら
// github not configured、GitHub の 404 は unknown repository(一覧)・unknown issue(1 件)にし、ほかの失敗は素通しする。
func TestIssues(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	w := project.WorkRepository{ID: project.NewWorkRepositoryID(), GitHubRepositoryID: 21, FullName: "your-org/api", InstallationID: 2}
	notConfigured := func(label string, err error) {
		t.Helper()
		if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "github not configured") {
			t.Errorf("%s err = %v, want github not configured", label, err)
		}
	}
	for label, svc := range map[string]*appgithub.Service{"disabled": e.svc, "no app": e.appSvc} {
		_, err := svc.OpenIssues(ctx, e.ws, w)
		notConfigured(label+" list", err)
		_, err = svc.Issue(ctx, e.ws, w, 7)
		notConfigured(label+" issue", err)
	}
	e.registerInstallation(t, 2)
	seven := github.IssueObservation{Number: 7, Title: "七", URL: "https://github.example/your-org/api/issues/7", Open: true}
	// 移された Issue は GitHub が転送先を返す(番号が違う)。頼んだ Issue ではないので、無い Issue と同じに扱う。
	moved := github.IssueObservation{Number: 12, Title: "移した", URL: "https://github.example/your-org/web/issues/12", Open: true}
	e.api.IssuesOf = []github.IssueObservation{seven}
	e.api.IssueByNumber = map[int]github.IssueObservation{7: seven, 9: moved}
	// 返す Issue には、読むのに使ったリポジトリの名前を入れる。
	want := seven
	want.RepositoryName = "your-org/api"
	if got, err := e.appSvc.OpenIssues(ctx, e.ws, w); err != nil || len(got) != 1 || got[0] != want {
		t.Errorf("list = %+v, %v", got, err)
	}
	if got, err := e.appSvc.Issue(ctx, e.ws, w, 7); err != nil || got != want {
		t.Errorf("issue = %+v, %v", got, err)
	}
	// 記録済みのインストールなら、登録のインストールと名前で読み、GitHub のリポジトリの一覧は読まない。
	if want := []string{"2:your-org/api", "2:your-org/api#7"}; !slices.Equal(e.api.IssuesRead, want) {
		t.Errorf("reads = %v, want %v", e.api.IssuesRead, want)
	}
	for _, n := range []int{8, 9} {
		if _, err := e.appSvc.Issue(ctx, e.ws, w, n); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown issue") {
			t.Errorf("issue #%d err = %v, want unknown issue", n, err)
		}
	}
	e.api.IssuesErr = fmt.Errorf("%w: repository", domain.ErrNotFound)
	if _, err := e.appSvc.OpenIssues(ctx, e.ws, w); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown repository") {
		t.Errorf("missing repository err = %v, want unknown repository", err)
	}
	for _, apiErr := range []error{fmt.Errorf("%w: github issues permission not granted", domain.ErrValidation), errors.New("rate limited")} {
		e.api.IssuesErr = apiErr
		if _, err := e.appSvc.OpenIssues(ctx, e.ws, w); !errors.Is(err, apiErr) {
			t.Errorf("list with %v: err = %v", apiErr, err)
		}
		if _, err := e.appSvc.Issue(ctx, e.ws, w, 7); !errors.Is(err, apiErr) {
			t.Errorf("issue with %v: err = %v", apiErr, err)
		}
	}
}

// registerInstallation は App を登録し、そのインストール id を記録する。
func (e appEnv) registerInstallation(t *testing.T, id int64) {
	t.Helper()
	e.register(t)
	app, _, err := e.repo.FindApp(context.Background(), e.ws)
	if err != nil {
		t.Fatal(err)
	}
	e.repo.SeedInstallation(github.Installation{ID: github.InstallationID(id), Registration: app.Registration, WorkspaceID: e.ws})
}

// 登録のインストールが今の App のものとして記録されていない(App を入れ直した)ときは、GitHub のリポジトリの ID で今の
// インストールと名前を引いて読む(登録は書き換えない)。App で見えなくなったリポジトリは unknown repository。
func TestIssues_StaleInstallation(t *testing.T) {
	ctx := context.Background()
	e := newAppEnv(t)
	e.registerInstallation(t, 3)
	w := project.WorkRepository{ID: project.NewWorkRepositoryID(), GitHubRepositoryID: 21, FullName: "your-org/api", InstallationID: 2}
	seven := github.IssueObservation{Number: 7, Title: "七", URL: "https://github.example/your-org/renamed/issues/7", Open: true}
	e.api.IssuesOf = []github.IssueObservation{seven}
	e.api.IssueByNumber = map[int]github.IssueObservation{7: seven}
	e.api.AppInstalls = []github.Installation{{ID: 3, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}}
	e.api.Repos = map[github.InstallationID][]github.Repository{3: {{ID: 21, FullName: "your-org/renamed"}}}
	// 返す Issue のリポジトリの名前は、登録の名前でなく、引き直した今の名前。
	want := seven
	want.RepositoryName = "your-org/renamed"
	if got, err := e.appSvc.OpenIssues(ctx, e.ws, w); err != nil || len(got) != 1 || got[0] != want {
		t.Errorf("list = %+v, %v", got, err)
	}
	if got, err := e.appSvc.Issue(ctx, e.ws, w, 7); err != nil || got != want {
		t.Errorf("issue = %+v, %v", got, err)
	}
	if want := []string{"3:your-org/renamed", "3:your-org/renamed#7"}; !slices.Equal(e.api.IssuesRead, want) {
		t.Errorf("reads = %v, want %v", e.api.IssuesRead, want)
	}

	e.api.Repos = map[github.InstallationID][]github.Repository{3: {{ID: 22, FullName: "your-org/other"}}}
	e.api.IssuesRead = nil
	if _, err := e.appSvc.OpenIssues(ctx, e.ws, w); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown repository") {
		t.Errorf("invisible repository list err = %v, want unknown repository", err)
	}
	if _, err := e.appSvc.Issue(ctx, e.ws, w, 7); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown repository") {
		t.Errorf("invisible repository issue err = %v, want unknown repository", err)
	}
	if len(e.api.IssuesRead) != 0 {
		t.Errorf("reads = %v, want none", e.api.IssuesRead)
	}
}
