package db_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func (f githubFixture) wantReviewApps(t *testing.T, ws access.WorkspaceScope, want ...github.ReviewApp) {
	t.Helper()
	got, err := f.gh.ReviewApps(context.Background(), wsID(ws))
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || !slices.Equal(got, want) {
		t.Errorf("review apps = %+v, want %+v", got, want)
	}
}

func TestReviewApps_SaveListDelete(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	rabbit, other := github.ReviewApp{UserID: 1, Slug: "coderabbitai"}, github.ReviewApp{UserID: 2, Slug: "another-reviewer"}
	for _, a := range []github.ReviewApp{rabbit, other} {
		if err := f.gh.SaveReviewApp(ctx, wsID(f.a), a, f.alice.ID); err != nil {
			t.Fatal(err)
		}
	}
	f.wantReviewApps(t, f.a, other, rabbit)
	f.wantReviewApps(t, f.b)

	if err := f.gh.DeleteReviewApp(ctx, wsID(f.b), rabbit.UserID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete from another workspace: err = %v, want ErrNotFound", err)
	}
	f.wantReviewApps(t, f.a, other, rabbit)

	if err := f.gh.DeleteReviewApp(ctx, wsID(f.a), rabbit.UserID); err != nil {
		t.Fatal(err)
	}
	f.wantReviewApps(t, f.a, other)
	if err := f.gh.DeleteReviewApp(ctx, wsID(f.a), rabbit.UserID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete twice: err = %v, want ErrNotFound", err)
	}
}

func TestReviewApps_SaveTwice(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	app := github.ReviewApp{UserID: 1, Slug: "coderabbitai"}
	if err := f.gh.SaveReviewApp(ctx, wsID(f.a), app, f.alice.ID); err != nil {
		t.Fatal(err)
	}
	// App の名前が変わっても、同じ Bot なら同じ行。
	if err := f.gh.SaveReviewApp(ctx, wsID(f.a), github.ReviewApp{UserID: 1, Slug: "renamed"}, f.alice.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("save twice: err = %v, want ErrConflict", err)
	}
	if err := f.gh.SaveReviewApp(ctx, wsID(f.b), app, f.bob.ID); err != nil {
		t.Errorf("save in another workspace: %v", err)
	}
	f.wantReviewApps(t, f.a, app)
}
