package github_test

import (
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestParsePullRequestURL(t *testing.T) {
	const web = "https://github.com"
	ok := []string{
		"https://github.com/o/r/pull/12",
		"https://github.com/o/r/pull/12/files",
		"https://github.com/o/r/pull/12?x=1",
		"https://github.com/o/r/pull/12#y",
		"https://github.com/o/r/pull/12/",
	}
	for _, raw := range ok {
		name, n, err := github.ParsePullRequestURL(web, raw)
		if err != nil || name != "o/r" || n != 12 {
			t.Errorf("%s: (%q,%d,%v)", raw, name, n, err)
		}
	}
	bad := []string{
		"https://github.com/o/r/issues/12",
		"https://example.com/o/r/pull/12",
		"https://github.com/o/r/pull/0",
		"https://github.com/o/r/pull/x",
		"https://github.com/o/r/pull/+1",
		"https://github.com/o/pull/12",
		"https://github.com//r/pull/12",
		"",
		"://bad",
	}
	for _, raw := range bad {
		if _, _, err := github.ParsePullRequestURL(web, raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%q: want ErrValidation, got %v", raw, err)
		}
	}
}
