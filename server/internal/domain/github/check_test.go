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
