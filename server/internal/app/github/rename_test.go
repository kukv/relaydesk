package appgithub_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// renamedTo は、GitHub で a を slug に改名した後の GET /app の値(登録 ID などの relaydesk の値は空)。
func renamedTo(a github.App, slug string) github.App {
	return github.App{
		AppID: a.AppID, Slug: slug, Name: "Name of " + slug, HTMLURL: "https://github.example/apps/" + slug,
		ClientID: a.ClientID, Owner: a.Owner,
	}
}

// renamedEnv は実装用(your-app)とレビュー用(your-reviewer)を登録した後に、GitHub で両方を改名した世界。空いた古い
// スラッグは他人の App の Bot(666)が取っている。
func renamedEnv(t *testing.T) (e appEnv, implementer, reviewer github.App, reviewerAPI *githubtest.API) {
	t.Helper()
	e = newAppEnv(t)
	e.register(t)
	implementer = mustStored(t, e).App
	reviewer, reviewerAPI = e.registerReviewer(t)
	e.api.Renamed, reviewerAPI.Renamed = renamedTo(implementer, "new-app"), renamedTo(reviewer, "new-reviewer")
	e.api.Bots = map[string]github.ReviewApp{
		"new-app": {UserID: 100}, "new-reviewer": {UserID: 200}, "your-app": {UserID: 666}, "your-reviewer": {UserID: 666},
	}
	return e, implementer, reviewer, reviewerAPI
}

// wantSaved は用途 purpose の登録が、before のスラッグ・名前・URL だけを slug のものに変えたもので、封じた秘密を開けることを確かめる。
func (e appEnv) wantSaved(t *testing.T, before github.App, slug string) {
	t.Helper()
	find := e.repo.FindApp
	if before.Purpose.IsReviewer() {
		find = e.repo.FindReviewerApp
	}
	got, sealed, err := find(context.Background(), e.ws)
	if err != nil {
		t.Fatal(err)
	}
	want := before
	if slug != before.Slug {
		want.Slug, want.Name, want.HTMLURL = slug, "Name of "+slug, "https://github.example/apps/"+slug
	}
	if got != want {
		t.Errorf("saved = %+v\nwant    %+v", got, want)
	}
	if s := e.openSecrets(t, got, sealed); s["private_key"] == "" {
		t.Error("秘密が消えた")
	}
}

// GitHub で改名した後も、今のスラッグで Bot を引き、登録を新しくする。古いスラッグを他人が取っていても、その Bot を
// 自分のものとしない。
func TestAppBots_Renamed(t *testing.T) {
	e, implementer, reviewer, reviewerAPI := renamedEnv(t)
	i, r, err := e.appSvc.AppBots(context.Background(), e.ws, 1)
	if err != nil || i != 100 || r != 200 {
		t.Errorf("AppBots = %d, %d, %v, want 100, 200", i, r, err)
	}
	e.wantSaved(t, implementer, "new-app")
	e.wantSaved(t, reviewer, "new-reviewer")
	if e.api.CalledInTx || reviewerAPI.CalledInTx {
		t.Error("GitHub をトランザクションの中で呼んだ")
	}
}

func TestReviewerBot_Renamed(t *testing.T) {
	e, _, reviewer, _ := renamedEnv(t)
	if bot, err := e.appSvc.ReviewerBot(context.Background(), e.ws, 1); err != nil || bot != 200 {
		t.Errorf("ReviewerBot = %d, %v, want 200", bot, err)
	}
	e.wantSaved(t, reviewer, "new-reviewer")
}

// レビュー用の App が GitHub に無ければ「無い」(0)として続けるが、原因を追えるよう登録の ID と失敗をログに残す。
func TestReviewerBot_NotFoundLogged(t *testing.T) {
	e, _, reviewer, reviewerAPI := renamedEnv(t)
	reviewerAPI.AppErr = fmt.Errorf("get github app: %w", domain.ErrNotFound)
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	if bot, err := e.appSvc.ReviewerBot(context.Background(), e.ws, 1); err != nil || bot != 0 {
		t.Errorf("ReviewerBot = %d, %v, want 0", bot, err)
	}
	for _, s := range []string{"level=WARN", reviewer.Registration.String(), "get github app"} {
		if !strings.Contains(logs.String(), s) {
			t.Errorf("ログに %q が無い: %s", s, logs.String())
		}
	}
}

// App を読めないときは、古いかもしれないスラッグで引かず(他人の Bot を返しうる)、失敗の種類を残して返す。登録は変えない。
func TestAppBots_AppUnreadable(t *testing.T) {
	e, implementer, _, _ := renamedEnv(t)
	e.api.AppErr = fmt.Errorf("get github app: %w", appgithub.ErrTransient)
	if i, r, err := e.appSvc.AppBots(context.Background(), e.ws, 1); !errors.Is(err, appgithub.ErrTransient) {
		t.Errorf("AppBots = %d, %d, %v, want ErrTransient", i, r, err)
	}
	e.wantSaved(t, implementer, "your-app")
}

// 引けなかった App の用途と、引いたスラッグが分かる。
func TestAppBots_ErrorTellsWhichApp(t *testing.T) {
	ctx := context.Background()
	for purpose, slug := range map[github.AppPurpose]string{github.PurposeImplementer: "new-app", github.PurposeReviewer: "new-reviewer"} {
		t.Run(string(purpose), func(t *testing.T) {
			e, _, _, _ := renamedEnv(t)
			e.api.BotErrs = map[string]error{slug: fmt.Errorf("%w: not a bot", domain.ErrValidation)}
			_, _, err := e.appSvc.AppBots(ctx, e.ws, 1)
			var botErr appgithub.AppBotError
			if !errors.As(err, &botErr) || botErr.Purpose != purpose || botErr.Slug != slug || !errors.Is(err, domain.ErrValidation) {
				t.Errorf("err = %v, want AppBotError{%s, %s}", err, purpose, slug)
			}
		})
	}
	t.Run("実装用の 404", func(t *testing.T) {
		e, _, _, _ := renamedEnv(t)
		delete(e.api.Bots, "new-app")
		_, _, err := e.appSvc.AppBots(ctx, e.ws, 1)
		var botErr appgithub.AppBotError
		if !errors.As(err, &botErr) || botErr.Purpose != github.PurposeImplementer || !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want AppBotError{implementer} (ErrNotFound)", err)
		}
	})
}

// GitHub を読む間に登録が変わっていたら(鍵の入れ替え・消去・再登録)、読んだ値で上書きしない。引いた Bot は返す。
func TestAppBots_RenamedConcurrently(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(*testing.T, appEnv){
		"鍵の入れ替え": func(t *testing.T, e appEnv) {
			e.inspectAs(t, 42, "newer-app", 9, github.PurposeImplementer)
			if _, _, err := e.appSvc.RotatePrivateKey(ctx, e.admin.ID, e.ws, github.PurposeImplementer, newPEM); err != nil {
				t.Error(err)
			}
		},
		"消去": func(t *testing.T, e appEnv) {
			if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); err != nil {
				t.Error(err)
			}
		},
		"再登録": func(t *testing.T, e appEnv) { e.reregister(t, 9) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newAppEnv(t)
			e.register(t)
			before := mustStored(t, e).App
			e.api.Renamed = renamedTo(before, "new-app")
			e.api.Bots = map[string]github.ReviewApp{"new-app": {UserID: 100}}
			var after github.App
			var afterErr error
			e.api.OnCall = func() {
				e.api.OnCall = nil
				change(t, e)
				after, _, afterErr = e.repo.FindApp(ctx, e.ws)
			}
			if i, _, err := e.appSvc.AppBots(ctx, e.ws, 1); err != nil || i != 100 {
				t.Errorf("AppBots = %d, %v, want 100", i, err)
			}
			got, _, err := e.repo.FindApp(ctx, e.ws)
			if got != after || errors.Is(err, domain.ErrNotFound) != errors.Is(afterErr, domain.ErrNotFound) {
				t.Errorf("app = %+v, %v\nwant  %+v, %v", got, err, after, afterErr)
			}
		})
	}
}

// 設定の画面には、GitHub で改名した後の名前・URL・入れる画面の URL を出す。読み直しはインストールと同じ間隔に抑える。
func TestIntegration_Renamed(t *testing.T) {
	ctx := context.Background()
	e, implementer, reviewer, reviewerAPI := renamedEnv(t)
	e.api.AppInstalls, reviewerAPI.AppInstalls = []github.Installation{ownerInstallation(1)}, []github.Installation{ownerInstallation(2)}
	get := func() appgithub.Integration {
		t.Helper()
		in, err := e.appSvc.Integration(ctx, e.member.ID, e.ws)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	want := func(in appgithub.Integration, app, rev string) {
		t.Helper()
		if in.App.Slug != app || in.App.HTMLURL != "https://github.example/apps/"+app || in.InstallURL != "https://github.example/apps/"+app+"/installations/new" {
			t.Errorf("app = %+v, install = %s, want %s", in.App, in.InstallURL, app)
		}
		if in.ReviewerApp.Slug != rev || in.ReviewerInstallURL != "https://github.example/apps/"+rev+"/installations/new" {
			t.Errorf("reviewer = %+v, install = %s, want %s", in.ReviewerApp, in.ReviewerInstallURL, rev)
		}
	}
	want(get(), "new-app", "new-reviewer")
	e.wantSaved(t, implementer, "new-app")
	e.wantSaved(t, reviewer, "new-reviewer")

	e.api.Renamed, reviewerAPI.Renamed = renamedTo(implementer, "newest-app"), renamedTo(reviewer, "newest-reviewer")
	want(get(), "new-app", "new-reviewer")
	*e.now = e.now.Add(time.Minute)
	want(get(), "newest-app", "newest-reviewer")
	if e.api.CalledInTx || reviewerAPI.CalledInTx {
		t.Error("GitHub をトランザクションの中で呼んだ")
	}
}

// App を読めなくても画面は開き、保存してある値を出す。
func TestIntegration_AppUnreadable(t *testing.T) {
	e, implementer, _, reviewerAPI := renamedEnv(t)
	e.api.AppErr, reviewerAPI.AppErr = errors.New("status 502"), errors.New("status 502")
	in, err := e.appSvc.Integration(context.Background(), e.member.ID, e.ws)
	if err != nil || in.App == nil || *in.App != implementer || in.ReviewerApp == nil || in.ReviewerApp.Slug != "your-reviewer" {
		t.Errorf("integration = %+v, %v, want the saved apps", in, err)
	}
}
