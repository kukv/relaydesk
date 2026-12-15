package github_test

import (
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestParseReviewAppSlug(t *testing.T) {
	if got, err := github.ParseReviewAppSlug(" coderabbitai "); err != nil || got != "coderabbitai" {
		t.Errorf("got %q, %v, want coderabbitai", got, err)
	}
	for _, raw := range []string{"", "a/b", "x[bot]", "https://github.com/apps/x"} {
		if _, err := github.ParseReviewAppSlug(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%q: err = %v, want ErrValidation", raw, err)
		}
	}
}
