package appgithub_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

var rabbit = github.ReviewApp{UserID: 136622811, Slug: "coderabbitai"}

// newReviewAppEnv は App を登録し、持ち主のインストール 8 を置き、GitHub に Bot coderabbitai がいる appEnv を作る。
func newReviewAppEnv(t *testing.T) appEnv {
	t.Helper()
	e := newAppEnv(t)
	e.register(t)
	in := github.Installation{ID: 8, AccountID: 9, Account: "your-org", AccountType: github.AccountOrganization}
	e.api.AppInstalls = []github.Installation{in}
	in.Registration, in.WorkspaceID = mustStored(t, e).App.Registration, e.ws
	e.repo.SeedInstallation(in)
	e.api.Bots = map[string]github.ReviewApp{"coderabbitai": rabbit}
	return e
}

func (e appEnv) addRabbit(t *testing.T) {
	t.Helper()
	if _, err := e.appSvc.AddReviewApp(context.Background(), e.admin.ID, e.ws, "coderabbitai"); err != nil {
		t.Fatal(err)
	}
}

// wantReviewApps は、actor が見る連携の様子と、worker が読む一覧の両方が want であることを確かめる。
func (e appEnv) wantReviewApps(t *testing.T, actor user.ID, want ...github.ReviewApp) {
	t.Helper()
	ctx := context.Background()
	in, err := e.appSvc.Integration(ctx, actor, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(in.ReviewApps, want) {
		t.Errorf("integration review apps = %+v, want %+v", in.ReviewApps, want)
	}
	got, err := e.appSvc.ReviewAppsForWorkspace(ctx, e.ws)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("ReviewAppsForWorkspace = %+v, %v, want %+v", got, err, want)
	}
}

func TestAddReviewApp(t *testing.T) {
	e := newReviewAppEnv(t)
	got, err := e.appSvc.AddReviewApp(context.Background(), e.admin.ID, e.ws, " coderabbitai ")
	if err != nil || got != rabbit {
		t.Fatalf("got %+v, %v, want %+v", got, err, rabbit)
	}
	if e.api.Calls != 1 || e.api.CalledInTx {
		t.Errorf("calls = %d, called in tx = %v", e.api.Calls, e.api.CalledInTx)
	}
	e.wantReviewApps(t, e.admin.ID, rabbit)
	if apps, err := e.appSvc.ReviewAppsForWorkspace(context.Background(), e.other); err != nil || len(apps) != 0 {
		t.Errorf("other workspace = %+v, %v", apps, err)
	}
}

func TestAddReviewApp_Failures(t *testing.T) {
	admin := func(e appEnv) user.ID { return e.admin.ID }
	tests := map[string]struct {
		setup func(t *testing.T) appEnv
		actor func(e appEnv) user.ID
		slug  string
		want  error
		calls int // AddReviewApp が GitHub を呼ぶ回数
	}{
		"メンバー": {newReviewAppEnv, func(e appEnv) user.ID { return e.member.ID }, "coderabbitai", domain.ErrForbidden, 0},
		"ワークスペースのメンバーでない人": {newReviewAppEnv, func(appEnv) user.ID { return user.NewID() }, "coderabbitai", domain.ErrNotFound, 0},
		"形の違うスラッグ":         {newReviewAppEnv, admin, "coderabbitai[bot]", domain.ErrValidation, 0},
		"App が無い":          {newAppEnv, admin, "coderabbitai", domain.ErrNotFound, 0},
		"インストールが無い": {func(t *testing.T) appEnv {
			e := newAppEnv(t)
			e.register(t)
			return e
		}, admin, "coderabbitai", domain.ErrValidation, 0},
		"Bot が無い": {newReviewAppEnv, admin, "unknown", domain.ErrValidation, 1},
		"足し済み": {func(t *testing.T) appEnv {
			e := newReviewAppEnv(t)
			e.addRabbit(t)
			return e
		}, admin, "coderabbitai", domain.ErrConflict, 1},
		"GitHub を呼ぶ間に管理者でなくなった": {func(t *testing.T) appEnv {
			e := newReviewAppEnv(t)
			e.api.OnCall = func() { e.demoteAdmin(t) }
			return e
		}, admin, "coderabbitai", domain.ErrForbidden, 1},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e := tt.setup(t)
			before, err := e.appSvc.ReviewAppsForWorkspace(ctx, e.ws)
			if err != nil {
				t.Fatal(err)
			}
			calls := e.api.Calls
			_, err = e.appSvc.AddReviewApp(ctx, tt.actor(e), e.ws, tt.slug)
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			// 404 は App が無い・見えないことだけに使う。
			if !errors.Is(tt.want, domain.ErrNotFound) && errors.Is(err, domain.ErrNotFound) {
				t.Errorf("err = %v must not be ErrNotFound", err)
			}
			if got := e.api.Calls - calls; got != tt.calls {
				t.Errorf("github calls = %d, want %d", got, tt.calls)
			}
			if after, err := e.appSvc.ReviewAppsForWorkspace(ctx, e.ws); err != nil || !slices.Equal(after, before) {
				t.Errorf("review apps = %+v, %v, want %+v", after, err, before)
			}
		})
	}
}

func TestRemoveReviewApp(t *testing.T) {
	ctx := context.Background()
	t.Run("admin", func(t *testing.T) {
		e := newReviewAppEnv(t)
		e.addRabbit(t)
		if err := e.appSvc.RemoveReviewApp(ctx, e.admin.ID, e.ws, rabbit.UserID); err != nil {
			t.Fatal(err)
		}
		e.wantReviewApps(t, e.admin.ID)
	})
	t.Run("member", func(t *testing.T) {
		e := newReviewAppEnv(t)
		e.addRabbit(t)
		if err := e.appSvc.RemoveReviewApp(ctx, e.member.ID, e.ws, rabbit.UserID); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("err = %v, want ErrForbidden", err)
		}
		e.wantReviewApps(t, e.admin.ID, rabbit)
	})
	t.Run("unknown", func(t *testing.T) {
		e := newReviewAppEnv(t)
		e.addRabbit(t)
		if err := e.appSvc.RemoveReviewApp(ctx, e.admin.ID, e.ws, 1); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
		e.wantReviewApps(t, e.admin.ID, rabbit)
	})
	// App の登録を消しても一覧は残り、外すこともできる。
	t.Run("after the app is deleted", func(t *testing.T) {
		e := newReviewAppEnv(t)
		e.addRabbit(t)
		if err := e.appSvc.DeleteApp(ctx, e.admin.ID, e.ws); err != nil {
			t.Fatal(err)
		}
		e.wantReviewApps(t, e.admin.ID, rabbit)
		if err := e.appSvc.RemoveReviewApp(ctx, e.admin.ID, e.ws, rabbit.UserID); err != nil {
			t.Fatal(err)
		}
		e.wantReviewApps(t, e.admin.ID)
	})
	t.Run("disabled", func(t *testing.T) {
		e := newEnv(t)
		if err := e.repo.SaveReviewApp(ctx, e.ws, rabbit, e.admin.ID); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.RemoveReviewApp(ctx, e.admin.ID, e.ws, rabbit.UserID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
		if got, err := e.svc.ReviewAppsForWorkspace(ctx, e.ws); err != nil || !slices.Equal(got, []github.ReviewApp{rabbit}) {
			t.Errorf("review apps = %+v, %v, want %+v", got, err, rabbit)
		}
	})
}

func TestIntegration_ReviewApps(t *testing.T) {
	e := newReviewAppEnv(t)
	e.addRabbit(t)
	e.wantReviewApps(t, e.member.ID, rabbit)

	// 連携が無効でも nil にしない。
	d := newEnv(t)
	if in, err := d.svc.Integration(context.Background(), d.member.ID, d.ws); err != nil || in.ReviewApps == nil || len(in.ReviewApps) != 0 {
		t.Errorf("disabled = %+v, %v", in, err)
	}
}
