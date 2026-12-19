package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// 同じ PR・SHA・種類の依頼は 1 件だけ(2 件目は何もせずエラーにもしない)。SHA が違えば別の依頼。
func TestAutomationRequests_UniquePerSHA(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	p := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1")
	ws := wsID(f.a)
	first := github.NewAutomationRequest(ws, github.AutomationRenovateCIFix, p.ID, "sha-1", ghT0, ghT0)
	if err := f.gh.EnqueueAutomation(ctx, first); err != nil {
		t.Fatal(err)
	}
	again := github.NewAutomationRequest(ws, github.AutomationRenovateCIFix, p.ID, "sha-1", ghT0.Add(time.Minute), ghT0.Add(time.Minute))
	if err := f.gh.EnqueueAutomation(ctx, again); err != nil {
		t.Fatalf("enqueue the same sha again: %v", err)
	}
	next := github.NewAutomationRequest(ws, github.AutomationRenovateCIFix, p.ID, "sha-2", ghT0, ghT0)
	if err := f.gh.EnqueueAutomation(ctx, next); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.ReadyAutomation(ctx, ghT0.Add(time.Hour), 10)
	if err != nil || len(got) != 2 {
		t.Fatalf("ready = %+v, %v; want 2", got, err)
	}
	if got[0].ID != first.ID || !got[0].FailedAt.Equal(ghT0) {
		t.Errorf("kept = %+v, want the first request", got[0])
	}
	if _, err := f.gh.FindAutomationForUpdate(ctx, again.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("find the ignored request = %v, want ErrNotFound", err)
	}
}

// Ready は次の時刻が過ぎた待ちの依頼だけを、次の時刻の古い順に返す。済み・見送りは出さない。保存した状態と理由は
// FindAutomationForUpdate で読める。
func TestAutomationRequests_ReadyOrder(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	ws := wsID(f.a)
	enqueue := func(number int, at time.Time) github.AutomationRequest {
		t.Helper()
		p := f.savePR(t, f.a, 10, number, github.PRStateOpen, false, "sha")
		r := github.NewAutomationRequest(ws, github.AutomationRenovateCIFix, p.ID, "sha", ghT0, at)
		if err := f.gh.EnqueueAutomation(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	late := enqueue(1, ghT0.Add(2*time.Minute))
	early := enqueue(2, ghT0.Add(time.Minute))
	future := enqueue(3, ghT0.Add(time.Hour))
	done := enqueue(4, ghT0)
	skipped := enqueue(5, ghT0)
	if err := f.gh.SaveAutomation(ctx, done.Done(ghT0.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err := f.gh.SaveAutomation(ctx, skipped.Skip("head moved", ghT0.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.ReadyAutomation(ctx, ghT0.Add(10*time.Minute), 10)
	if err != nil || len(got) != 2 || got[0].ID != early.ID || got[1].ID != late.ID {
		t.Fatalf("ready = %+v, %v; want early then late", got, err)
	}
	if got, err := f.gh.ReadyAutomation(ctx, ghT0.Add(10*time.Minute), 1); err != nil || len(got) != 1 || got[0].ID != early.ID {
		t.Errorf("ready limit 1 = %+v, %v", got, err)
	}

	// 先に送ると、その時刻まで出ない。
	if err := f.gh.SaveAutomation(ctx, early.Defer(ghT0.Add(2*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if got, err := f.gh.ReadyAutomation(ctx, ghT0.Add(90*time.Minute), 10); err != nil || len(got) != 2 || got[0].ID != late.ID || got[1].ID != future.ID {
		t.Errorf("ready after defer = %+v, %v", got, err)
	}

	s, err := f.gh.FindAutomationForUpdate(ctx, skipped.ID)
	if err != nil || !s.State.IsSkipped() || s.Reason != "head moved" || !s.FinishedAt.Equal(ghT0.Add(time.Minute)) || s.HeadSHA != "sha" || s.WorkspaceID != ws {
		t.Errorf("skipped = %+v, %v", s, err)
	}
	if _, err := f.gh.FindAutomationForUpdate(ctx, github.NewAutomationRequestID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("find missing = %v, want ErrNotFound", err)
	}
	if err := f.gh.SaveAutomation(ctx, github.NewAutomationRequest(ws, github.AutomationRenovateCIFix, done.PullRequest, "x", ghT0, ghT0)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("save missing = %v, want ErrNotFound", err)
	}
}

// main を待ち始めた時刻は SaveAutomation で書き、読み戻せる。待っていなければゼロ値のまま。
func TestAutomationRequests_MainPendingSince(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	p := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1")
	r := github.NewAutomationRequest(wsID(f.a), github.AutomationRenovateCIFix, p.ID, "sha-1", ghT0, ghT0)
	if err := f.gh.EnqueueAutomation(ctx, r); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.FindAutomationForUpdate(ctx, r.ID)
	if err != nil || !got.MainPendingSince.IsZero() {
		t.Fatalf("enqueued = %+v, %v", got, err)
	}
	waiting := got.WaitForMain(ghT0.Add(time.Minute)).Defer(ghT0.Add(2 * time.Minute))
	if err := f.gh.SaveAutomation(ctx, waiting); err != nil {
		t.Fatal(err)
	}
	got, err = f.gh.FindAutomationForUpdate(ctx, r.ID)
	if err != nil || !got.MainPendingSince.Equal(ghT0.Add(time.Minute)) || !got.IsSameAttempt(waiting) {
		t.Errorf("saved = %+v, %v", got, err)
	}
}

// PurgeAutomation は、済み・見送りにした時刻が before より前の依頼だけを消す。待ちの依頼は古くても消さない。
func TestAutomationRequests_Purge(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	ws := wsID(f.a)
	enqueue := func(number int) github.AutomationRequest {
		t.Helper()
		p := f.savePR(t, f.a, 10, number, github.PRStateOpen, false, "sha")
		r := github.NewAutomationRequest(ws, github.AutomationRenovateCIFix, p.ID, "sha", ghT0, ghT0)
		if err := f.gh.EnqueueAutomation(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	pending := enqueue(1)
	oldDone, oldSkipped, recent := enqueue(2), enqueue(3), enqueue(4)
	for _, r := range []github.AutomationRequest{
		oldDone.Done(ghT0.Add(time.Minute)), oldSkipped.Skip("head moved", ghT0.Add(time.Minute)), recent.Done(ghT0.Add(2 * time.Hour)),
	} {
		if err := f.gh.SaveAutomation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := f.gh.PurgeAutomation(ctx, ghT0.Add(time.Hour)); err != nil || n != 2 {
		t.Fatalf("purge = %d, %v; want 2", n, err)
	}
	for _, r := range []github.AutomationRequest{oldDone, oldSkipped} {
		if _, err := f.gh.FindAutomationForUpdate(ctx, r.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("purged %s = %v, want ErrNotFound", r.ID, err)
		}
	}
	for _, r := range []github.AutomationRequest{pending, recent} {
		if _, err := f.gh.FindAutomationForUpdate(ctx, r.ID); err != nil {
			t.Errorf("kept %s = %v", r.ID, err)
		}
	}
}
