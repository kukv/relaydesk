package githubapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func issueJSON(n int, title string) map[string]any {
	return map[string]any{
		"number": n, "title": title, "body": fmt.Sprintf("本文%d", n), "state": "open",
		"html_url":   fmt.Sprintf("https://github.com/o/r/issues/%d", n),
		"created_at": "2026-12-12T08:00:00Z",
		"user":       map[string]any{"login": "alice"},
	}
}

func TestClient_OpenIssues(t *testing.T) {
	_, pemStr := newKey(t)
	var srv string
	var queries []string
	s := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		if r.URL.Query().Get("page") == "2" {
			pr := issueJSON(2, "PR")
			pr["pull_request"] = map[string]any{"url": "x"}
			writeJSON(w, []map[string]any{pr, issueJSON(3, "三")})
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=2>; rel="next"`, srv, r.URL.Path))
		writeJSON(w, []map[string]any{issueJSON(1, "一")})
	})
	defer s.Close()
	srv = s.URL
	c := newClient(t, s, pemStr, func() time.Time { return t0 })

	got, err := c.OpenIssues(t.Context(), 9, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	want := []github.IssueObservation{
		{Number: 1, Title: "一", Body: "本文1", AuthorLogin: "alice", URL: "https://github.com/o/r/issues/1", CreatedAt: created, Open: true},
		{Number: 3, Title: "三", Body: "本文3", AuthorLogin: "alice", URL: "https://github.com/o/r/issues/3", CreatedAt: created, Open: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] got %+v\nwant %+v", i, got[i], want[i])
		}
	}
	for _, p := range []string{"state=open", "sort=created", "direction=desc", "per_page=100"} {
		if !strings.Contains(queries[0], p) {
			t.Errorf("query %q に %s が無い", queries[0], p)
		}
	}
}

func TestClient_Issue(t *testing.T) {
	_, pemStr := newKey(t)
	s := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/issues/7" {
			t.Errorf("path = %s", r.URL.Path)
		}
		j := issueJSON(7, "閉じた PR")
		j["state"] = "closed"
		j["pull_request"] = map[string]any{"url": "x"}
		writeJSON(w, j)
	})
	defer s.Close()
	c := newClient(t, s, pemStr, func() time.Time { return t0 })
	got, err := c.Issue(t.Context(), 9, "o/r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Open || !got.PullRequest || got.Number != 7 || got.AuthorLogin != "alice" {
		t.Errorf("got %+v", got)
	}
}

func TestClient_Issue_PermissionNotGranted(t *testing.T) {
	_, pemStr := newKey(t)
	s := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		writeJSON(w, map[string]any{"message": "Resource not accessible by integration"})
	})
	defer s.Close()
	c := newClient(t, s, pemStr, func() time.Time { return t0 })

	_, err := c.Issue(t.Context(), 9, "o/r", 1)
	if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "github issues permission not granted") {
		t.Errorf("Issue err = %v", err)
	}
	_, err = c.OpenIssues(t.Context(), 9, "o/r")
	if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "github issues permission not granted") {
		t.Errorf("OpenIssues err = %v", err)
	}
}

func TestClient_Issue_RateLimitedWins(t *testing.T) {
	_, pemStr := newKey(t)
	s := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
		writeJSON(w, map[string]any{"message": "Resource not accessible by integration"})
	})
	defer s.Close()
	c := newClient(t, s, pemStr, func() time.Time { return t0 })
	_, err := c.Issue(t.Context(), 9, "o/r", 1)
	if !errors.Is(err, github.ErrRateLimited) || errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v", err)
	}
}

func TestClient_Issue_NotFound(t *testing.T) {
	_, pemStr := newKey(t)
	s := installationServer(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	defer s.Close()
	c := newClient(t, s, pemStr, func() time.Time { return t0 })
	_, err := c.Issue(t.Context(), 9, "o/r", 1)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

// 消された Issue(410)は、無い Issue と同じ ErrNotFound。
func TestClient_Issue_Gone(t *testing.T) {
	_, pemStr := newKey(t)
	s := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
		writeJSON(w, map[string]any{"message": "This issue was deleted"})
	})
	defer s.Close()
	c := newClient(t, s, pemStr, func() time.Time { return t0 })
	_, err := c.Issue(t.Context(), 9, "o/r", 1)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

// リポジトリで Issues が無効なとき、GitHub は一覧に 410 を返す。ErrValidation(issues disabled)にする。
func TestClient_OpenIssues_Disabled(t *testing.T) {
	_, pemStr := newKey(t)
	s := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
		writeJSON(w, map[string]any{"message": "Issues are disabled for this repo"})
	})
	defer s.Close()
	c := newClient(t, s, pemStr, func() time.Time { return t0 })
	_, err := c.OpenIssues(t.Context(), 9, "o/r")
	if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "issues disabled") {
		t.Errorf("err = %v, want ErrValidation(issues disabled)", err)
	}
}
