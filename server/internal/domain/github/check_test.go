package github_test

import (
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestAggregateCI(t *testing.T) {
	c := func(s github.CheckState) github.CheckObservation { return github.CheckObservation{State: s} }
	tests := []struct {
		name string
		in   []github.CheckObservation
		want github.CIState
	}{
		{"empty", nil, github.CINone},
		{"success and pending", []github.CheckObservation{c(github.CheckSuccess), c(github.CheckPending)}, github.CIPending},
		{"success failure pending", []github.CheckObservation{c(github.CheckSuccess), c(github.CheckFailure), c(github.CheckPending)}, github.CIFailure},
		{"two success", []github.CheckObservation{c(github.CheckSuccess), c(github.CheckSuccess)}, github.CISuccess},
	}
	for _, tt := range tests {
		if got := github.AggregateCI(tt.in); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestSuiteAndStatusCheckState(t *testing.T) {
	suites := []struct {
		status, conclusion string
		want               github.CheckState
	}{
		{"queued", "", github.CheckPending},
		{"in_progress", "", github.CheckPending},
		{"completed", "success", github.CheckSuccess},
		{"completed", "neutral", github.CheckSuccess},
		{"completed", "skipped", github.CheckSuccess},
		{"completed", "failure", github.CheckFailure},
		{"completed", "cancelled", github.CheckFailure},
		{"completed", "timed_out", github.CheckFailure},
	}
	for _, tt := range suites {
		if got := github.SuiteCheckState(tt.status, tt.conclusion); got != tt.want {
			t.Errorf("SuiteCheckState(%q, %q) = %v, want %v", tt.status, tt.conclusion, got, tt.want)
		}
	}
	for raw, want := range map[string]github.CheckState{
		"pending": github.CheckPending, "success": github.CheckSuccess, "failure": github.CheckFailure, "error": github.CheckFailure,
	} {
		if got := github.StatusCheckState(raw); got != want {
			t.Errorf("StatusCheckState(%q) = %v, want %v", raw, got, want)
		}
	}
}
