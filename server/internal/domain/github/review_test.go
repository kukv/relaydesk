package github_test

import (
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func rv(reviewer, id int64, s github.ReviewState, minutes int) github.ReviewObservation {
	return github.ReviewObservation{Reviewer: reviewer, ReviewID: id, State: s, SubmittedAt: t0.Add(time.Duration(minutes) * time.Minute)}
}

func TestDecide(t *testing.T) {
	tests := []struct {
		name string
		in   map[int64]github.ReviewObservation
		want github.ReviewDecision
	}{
		{"approved and changes requested", map[int64]github.ReviewObservation{1: rv(1, 1, github.ReviewStateApproved, 0), 2: rv(2, 2, github.ReviewStateChangesRequested, 0)}, github.ReviewChangesRequested},
		{"approved only", map[int64]github.ReviewObservation{1: rv(1, 1, github.ReviewStateApproved, 0)}, github.ReviewApproved},
		{"commented only", map[int64]github.ReviewObservation{1: rv(1, 1, github.ReviewStateCommented, 0)}, github.ReviewNone},
		{"empty", nil, github.ReviewNone},
	}
	for _, tt := range tests {
		if got := github.Decide(tt.in); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestMergeReview(t *testing.T) {
	t.Run("older is ignored", func(t *testing.T) {
		m := map[int64]github.ReviewObservation{1: rv(1, 10, github.ReviewStateApproved, 5)}
		got, changed := github.MergeReview(m, rv(1, 9, github.ReviewStateChangesRequested, 1))
		if changed || got[1].State != github.ReviewStateApproved {
			t.Fatalf("changed=%v got=%v", changed, got)
		}
	})
	t.Run("newer replaces without mutating input", func(t *testing.T) {
		m := map[int64]github.ReviewObservation{1: rv(1, 10, github.ReviewStateApproved, 5)}
		got, changed := github.MergeReview(m, rv(1, 11, github.ReviewStateChangesRequested, 6))
		if !changed || got[1].State != github.ReviewStateChangesRequested || m[1].State != github.ReviewStateApproved {
			t.Fatalf("changed=%v got=%v in=%v", changed, got, m)
		}
	})
	t.Run("first review is added", func(t *testing.T) {
		got, changed := github.MergeReview(nil, rv(1, 10, github.ReviewStateApproved, 5))
		if !changed || got[1].State != github.ReviewStateApproved {
			t.Fatalf("changed=%v got=%v", changed, got)
		}
	})
	t.Run("commented does not clear approval", func(t *testing.T) {
		m := map[int64]github.ReviewObservation{1: rv(1, 10, github.ReviewStateApproved, 5)}
		got, changed := github.MergeReview(m, rv(1, 11, github.ReviewStateCommented, 9))
		if changed || got[1].State != github.ReviewStateApproved {
			t.Fatalf("changed=%v got=%v", changed, got)
		}
	})
	t.Run("dismissed (newer) removes", func(t *testing.T) {
		m := map[int64]github.ReviewObservation{1: rv(1, 10, github.ReviewStateApproved, 5)}
		got, changed := github.MergeReview(m, rv(1, 10, github.ReviewStateDismissed, 9))
		if !changed {
			t.Fatal("changed")
		}
		if _, ok := got[1]; ok {
			t.Fatalf("not removed: %v", got)
		}
	})
	t.Run("dismissed with same review id and same time removes", func(t *testing.T) {
		m := map[int64]github.ReviewObservation{1: rv(1, 10, github.ReviewStateApproved, 5)}
		got, changed := github.MergeReview(m, rv(1, 10, github.ReviewStateDismissed, 5))
		if !changed {
			t.Fatal("changed")
		}
		if _, ok := got[1]; ok {
			t.Fatalf("not removed: %v", got)
		}
	})
	t.Run("same review id replaces even if older", func(t *testing.T) {
		m := map[int64]github.ReviewObservation{1: rv(1, 10, github.ReviewStateApproved, 5)}
		got, changed := github.MergeReview(m, rv(1, 10, github.ReviewStateDismissed, 1))
		if !changed {
			t.Fatal("changed")
		}
		if _, ok := got[1]; ok {
			t.Fatalf("not removed: %v", got)
		}
	})
	t.Run("dismissed older with another id is ignored", func(t *testing.T) {
		m := map[int64]github.ReviewObservation{1: rv(1, 10, github.ReviewStateApproved, 5)}
		got, changed := github.MergeReview(m, rv(1, 8, github.ReviewStateDismissed, 1))
		if changed || got[1].State != github.ReviewStateApproved {
			t.Fatalf("changed=%v got=%v", changed, got)
		}
	})
	t.Run("dismissed for unknown reviewer is a no-op", func(t *testing.T) {
		got, changed := github.MergeReview(nil, rv(1, 8, github.ReviewStateDismissed, 1))
		if changed || len(got) != 0 {
			t.Fatalf("changed=%v got=%v", changed, got)
		}
	})
}

func TestWithReview_Changes(t *testing.T) {
	ws := workspace.NewID()
	p, _ := github.NewPullRequest(ws, obs(github.PRStateOpen, false, t0), false)
	tests := []struct {
		name string
		from github.ReviewDecision
		to   github.ReviewDecision
		want []github.ChangeKind
	}{
		{"none to approved", github.ReviewNone, github.ReviewApproved, []github.ChangeKind{github.ChangeReviewApproved}},
		{"approved to approved", github.ReviewApproved, github.ReviewApproved, []github.ChangeKind{}},
		{"approved to changes requested", github.ReviewApproved, github.ReviewChangesRequested, []github.ChangeKind{github.ChangeReviewChangesRequested}},
		{"approved to none", github.ReviewApproved, github.ReviewNone, []github.ChangeKind{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p.Review = tt.from
			next, cs := p.WithReview(tt.to)
			if !equalKinds(kinds(cs), tt.want) || next.Review != tt.to {
				t.Fatalf("changes=%v review=%v", kinds(cs), next.Review)
			}
		})
	}
}

func TestReviewStateParse(t *testing.T) {
	for _, s := range []string{"approved", "changes_requested", "commented", "dismissed"} {
		if _, err := github.ParseReviewState(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	if _, err := github.ParseReviewState("x"); err == nil {
		t.Error("want error")
	}
}

// エージェントに渡すのは書き込める人と許可した App のレビューだけ。投稿者の無いもの(ID が 0)と、一覧の無いゼロ値は誰も通さない。
func TestReviewers_Allows(t *testing.T) {
	tests := []struct {
		name string
		from github.Reviewers
		id   int64
		want bool
	}{
		{"writer", github.NewReviewers([]int64{1, 2}, []github.ReviewApp{{UserID: 9, Slug: "bot"}}), 2, true},
		{"allowed app", github.NewReviewers([]int64{1, 2}, []github.ReviewApp{{UserID: 9, Slug: "bot"}}), 9, true},
		{"outsider", github.NewReviewers([]int64{1, 2}, []github.ReviewApp{{UserID: 9, Slug: "bot"}}), 3, false},
		{"no author", github.NewReviewers([]int64{0}, []github.ReviewApp{{UserID: 0}}), 0, false},
		{"zero value", github.Reviewers{}, 1, false},
		{"zero value without author", github.Reviewers{}, 0, false},
	}
	for _, tt := range tests {
		if got := tt.from.Allows(tt.id); got != tt.want {
			t.Errorf("%s: Allows(%d) = %v, want %v", tt.name, tt.id, got, tt.want)
		}
	}
}
