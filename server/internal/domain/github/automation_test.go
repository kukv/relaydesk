package github_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func TestShouldRequestFix(t *testing.T) {
	enabled := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	after := enabled.Add(time.Minute)
	tests := []struct {
		name          string
		before, after github.CIState
		failedAt      time.Time
		want          bool
	}{
		{"success to failure", github.CISuccess, github.CIFailure, after, true},
		{"pending to failure", github.CIPending, github.CIFailure, after, true},
		{"none to failure", github.CINone, github.CIFailure, after, true},
		{"failure to failure", github.CIFailure, github.CIFailure, after, false},
		{"success to pending", github.CISuccess, github.CIPending, after, false},
		{"failure to success", github.CIFailure, github.CISuccess, after, false},
		{"failed before enabled", github.CISuccess, github.CIFailure, enabled.Add(-time.Second), false},
		{"failed at enabled", github.CISuccess, github.CIFailure, enabled, false},
	}
	for _, tt := range tests {
		if got := github.ShouldRequestFix(tt.before, tt.after, tt.failedAt, enabled); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestAcceptsUnkeyed(t *testing.T) {
	renovate := github.Author{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true}
	tests := []struct {
		name    string
		author  github.Author
		enabled bool
		want    bool
	}{
		{"renovate enabled", renovate, true, true},
		{"renovate disabled", renovate, false, false},
		{"other bot", github.Author{ID: 49699333, Login: "dependabot[bot]", Bot: true}, true, false},
		{"human", github.Author{ID: 42, Login: "alice"}, true, false},
		{"unknown author", github.Author{}, true, false},
	}
	for _, tt := range tests {
		if got := github.AcceptsUnkeyed(tt.author, tt.enabled); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
		// 積む対象も同じ条件(キーで紐づいた PR にも当てる)。
		if got := github.RequestsAutofix(tt.author, tt.enabled); got != tt.want {
			t.Errorf("RequestsAutofix %s: %v, want %v", tt.name, got, tt.want)
		}
		// 作者だけで対象になりえなければ、設定を読むまでもなく偽。
		if !github.IsAutomationAuthor(tt.author) && (github.AcceptsUnkeyed(tt.author, true) || github.RequestsAutofix(tt.author, true)) {
			t.Errorf("%s: not an automation author but accepted", tt.name)
		}
	}
	if !github.IsAutomationAuthor(renovate) || github.IsAutomationAuthor(github.Author{}) || github.IsAutomationAuthor(github.Author{ID: 42, Bot: true}) {
		t.Error("IsAutomationAuthor must be true only for Renovate")
	}
}

func TestLatestFailureAt(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	checks := []github.CheckObservation{
		{Key: "a", State: github.CheckFailure, UpdatedAt: t0.Add(time.Minute)},
		{Key: "b", State: github.CheckSuccess, UpdatedAt: t0.Add(5 * time.Minute)},
		{Key: "c", State: github.CheckFailure, UpdatedAt: t0.Add(3 * time.Minute)},
		{Key: "d", State: github.CheckPending, UpdatedAt: t0.Add(9 * time.Minute)},
	}
	if got := github.LatestFailureAt(checks); !got.Equal(t0.Add(3 * time.Minute)) {
		t.Errorf("LatestFailureAt = %v, want the latest failed check", got)
	}
	if got := github.LatestFailureAt(checks[1:2]); !got.IsZero() {
		t.Errorf("without failures = %v, want zero", got)
	}
}

func TestAutomationRequest_Transitions(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	ws, pr := workspace.ID(uuid.New()), github.NewPullRequestID()
	r := github.NewAutomationRequest(ws, github.AutomationRenovateCIFix, pr, "abc", t0, t0.Add(time.Minute))
	if !r.State.IsPending() || !r.Kind.IsRenovateCIFix() || r.WorkspaceID != ws || r.PullRequest != pr || r.HeadSHA != "abc" {
		t.Fatalf("new = %+v", r)
	}
	if !r.FailedAt.Equal(t0) || !r.CreatedAt.Equal(t0.Add(time.Minute)) || !r.NextAttemptAt.Equal(r.CreatedAt) || !r.FinishedAt.IsZero() {
		t.Errorf("times = %+v", r)
	}

	deferred := r.Defer(t0.Add(time.Hour))
	if !deferred.State.IsPending() || !deferred.NextAttemptAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("deferred = %+v", deferred)
	}
	done := deferred.Done(t0.Add(2 * time.Hour))
	if !done.State.IsDone() || !done.FinishedAt.Equal(t0.Add(2*time.Hour)) || done.Reason != "" {
		t.Errorf("done = %+v", done)
	}
	skipped := r.Skip("head moved", t0.Add(3*time.Hour))
	if !skipped.State.IsSkipped() || skipped.Reason != "head moved" || !skipped.FinishedAt.Equal(t0.Add(3*time.Hour)) {
		t.Errorf("skipped = %+v", skipped)
	}
	if !r.State.IsPending() {
		t.Errorf("original changed: %+v", r)
	}
}

func TestParseAutomation(t *testing.T) {
	if k, err := github.ParseAutomationKind("renovate_ci_fix"); err != nil || !k.IsRenovateCIFix() {
		t.Errorf("kind = %v, %v", k, err)
	}
	if _, err := github.ParseAutomationKind("other"); err == nil {
		t.Error("unknown kind accepted")
	}
	for _, s := range []string{"pending", "done", "skipped"} {
		if _, err := github.ParseAutomationState(s); err != nil {
			t.Errorf("state %q: %v", s, err)
		}
	}
	if _, err := github.ParseAutomationState("running"); err == nil {
		t.Error("unknown state accepted")
	}
}
