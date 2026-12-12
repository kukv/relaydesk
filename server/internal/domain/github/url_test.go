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
	for raw, want := range map[string]string{
		"https://github.com/Your-Org/my_repo.v2/pull/1": "Your-Org/my_repo.v2",
		"https://github.com/user_shortcode/r/pull/1":    "user_shortcode/r",
	} {
		if name, _, err := github.ParsePullRequestURL(web, raw); err != nil || name != want {
			t.Errorf("%s: (%q,%v)", raw, name, err)
		}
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
		// owner/repo は API の URL の道に入れるので、GitHub の名前に使えない文字は通さない。
		"https://github.com/o%3Fx/r/pull/12",
		"https://github.com/o/r%2F..%2Fx/pull/12",
		"https://github.com/o/../pull/12",
		"https://github.com/o.o/r/pull/12",
		"",
		"://bad",
	}
	for _, raw := range bad {
		if _, _, err := github.ParsePullRequestURL(web, raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%q: want ErrValidation, got %v", raw, err)
		}
	}
}
