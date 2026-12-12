package appgithub_test

import (
	"testing"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
)

// 未知のレビュー・CI の状態の poll 配信は、試し直さずに失敗にする。
func TestIngest_CorruptPollStates(t *testing.T) {
	e := newIngestEnv(t)
	base := func(extra string) string {
		return `{"observation":{"repository":10,"number":1,"state":"open","updated_at":"2026-01-01T00:00:00Z"}` + extra + `}`
	}
	e.deliver(t, "r", appgithub.PollEvent, base(`,"reviews":[{"reviewer":1,"review_id":1,"state":"weird","submitted_at":"2026-01-01T00:00:00Z"}]`))
	e.deliver(t, "c", appgithub.PollEvent, base(`,"checks":[{"repository":10,"sha":"x","key":"k","state":"weird","updated_at":"2026-01-01T00:00:00Z"}]`))
	e.drain(t)
	for _, id := range []string{"r", "c"} {
		if d := e.state(t, id); d.FailedAt.IsZero() || d.Attempts != 1 {
			t.Errorf("delivery %s = %+v, want failed at once", id, d)
		}
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 1); ok {
		t.Error("a corrupt delivery stored a pull request")
	}
}
