package githubapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/infra/githubapi"
)

func TestPullRequestHead(t *testing.T) {
	_, pemStr := newKey(t)
	pulls := map[string]map[string]any{
		// マージ済み。head のリポジトリは消されている(null)
		"/repos/o/r/pulls/5": {
			"number": 5, "title": "直す", "html_url": "https://github.com/o/r/pull/5", "state": "closed", "merged": true, "draft": false,
			"head": map[string]any{"ref": "fix/x", "sha": "s5", "repo": nil},
			"base": map[string]any{"repo": map[string]any{"id": 11}},
			// 投稿者が消されている(null)
			"user": nil, "additions": 3, "deletions": 4,
		},
		// 同じリポジトリのブランチの、開いているドラフト
		"/repos/o/r/pulls/6": {
			"number": 6, "title": "足す", "html_url": "https://github.com/o/r/pull/6", "state": "open", "merged": false, "draft": true,
			"head": map[string]any{"ref": "feat/y", "sha": "s6", "repo": map[string]any{"id": 11}},
			"base": map[string]any{"repo": map[string]any{"id": 11}},
			"user": map[string]any{"id": 77, "login": "relaydesk[bot]"}, "additions": 100, "deletions": 20,
		},
		// フォークからの、マージせずに閉じたもの
		"/repos/o/r/pulls/7": {
			"number": 7, "title": "外から", "html_url": "https://github.com/o/r/pull/7", "state": "closed", "merged": false, "draft": false,
			"head": map[string]any{"ref": "main", "sha": "s7", "repo": map[string]any{"id": 12}},
			"base": map[string]any{"repo": map[string]any{"id": 11}},
		},
	}
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		p, ok := pulls[r.URL.Path]
		if !ok || r.Header.Get("Authorization") != "token itok" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, p)
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	tests := []struct {
		number   int
		want     github.PullRequestHead
		fromFork bool
	}{
		{5, github.PullRequestHead{
			Number: 5, Title: "直す", URL: "https://github.com/o/r/pull/5", State: github.PRStateMerged,
			HeadRef: "fix/x", HeadSHA: "s5", HeadRepositoryID: 0, BaseRepositoryID: 11,
			AuthorID: 0, Additions: 3, Deletions: 4,
		}, true},
		{6, github.PullRequestHead{
			Number: 6, Title: "足す", URL: "https://github.com/o/r/pull/6", State: github.PRStateOpen, Draft: true,
			HeadRef: "feat/y", HeadSHA: "s6", HeadRepositoryID: 11, BaseRepositoryID: 11,
			AuthorID: 77, Additions: 100, Deletions: 20,
		}, false},
		{7, github.PullRequestHead{
			Number: 7, Title: "外から", URL: "https://github.com/o/r/pull/7", State: github.PRStateClosed,
			HeadRef: "main", HeadSHA: "s7", HeadRepositoryID: 12, BaseRepositoryID: 11,
		}, true},
	}
	for _, tt := range tests {
		got, err := c.PullRequestHead(t.Context(), 9, "o/r", tt.number)
		if err != nil {
			t.Fatalf("#%d: %v", tt.number, err)
		}
		if got != tt.want {
			t.Errorf("#%d: got %+v\nwant %+v", tt.number, got, tt.want)
		}
		if got.FromFork() != tt.fromFork {
			t.Errorf("#%d: FromFork() = %v, want %v", tt.number, got.FromFork(), tt.fromFork)
		}
	}
}

func TestCheckRuns_Paged(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *httptest.Server
	var path, perPage string
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, map[string]any{"total_count": 3, "check_runs": []map[string]any{
				{"id": 102, "name": "renovate/stability-days", "status": "completed", "conclusion": "success", "app": map[string]any{"slug": "renovate"}},
				{"id": 103, "name": "lint", "status": "in_progress", "conclusion": nil, "app": map[string]any{"slug": "github-actions"}},
			}})
			return
		}
		path, perPage = r.URL.Path, r.URL.Query().Get("per_page")
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/commits/sha1/check-runs?per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, map[string]any{"total_count": 3, "check_runs": []map[string]any{
			{"id": 101, "name": "test", "status": "completed", "conclusion": "failure", "app": map[string]any{"slug": "github-actions"}},
		}})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, err := c.CheckRuns(t.Context(), 9, "o/r", "sha1")
	if err != nil {
		t.Fatal(err)
	}
	want := []github.CheckRun{
		{ID: 101, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"},
		{ID: 102, Name: "renovate/stability-days", Status: "completed", Conclusion: "success", App: "renovate"},
		{ID: 103, Name: "lint", Status: "in_progress", App: "github-actions"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if path != "/repos/o/r/commits/sha1/check-runs" || perPage != "100" {
		t.Errorf("request = %s per_page=%s", path, perPage)
	}
}

func TestReviewDetails(t *testing.T) {
	_, pemStr := newKey(t)
	var path string
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		writeJSON(w, []map[string]any{
			{"id": 1, "user": map[string]any{"id": 1, "login": "alice"}, "state": "CHANGES_REQUESTED", "body": "直してください", "submitted_at": "2026-12-12T09:00:00Z"},
			{"id": 2, "user": map[string]any{"id": 2, "login": "bob"}, "state": "APPROVED", "body": "", "submitted_at": "2026-12-12T09:10:00Z"},
		})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, withheld, err := c.ReviewDetails(t.Context(), 9, "o/r", 5, 100, 2000, writers(1, 2))
	if err != nil {
		t.Fatal(err)
	}
	want := []github.ReviewDetail{
		{Author: "alice", State: "changes_requested", Body: "直してください", SubmittedAt: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)},
		{Author: "bob", State: "approved", SubmittedAt: time.Date(2026, 12, 12, 9, 10, 0, 0, time.UTC)},
	}
	if !reflect.DeepEqual(got, want) || withheld != 0 {
		t.Errorf("got %+v, withheld %d\nwant %+v, withheld 0", got, withheld, want)
	}
	if path != "/repos/o/r/pulls/5/reviews" {
		t.Errorf("path = %s", path)
	}
}

// GitHub はレビューを古い順にしか返さないので、全ページを読んで新しい limit 件を残す。本文は文字の数で切る。
func TestReviewDetails_KeepsNewest(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *httptest.Server
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, []map[string]any{{"user": map[string]any{"id": 3, "login": "carol"}, "state": "COMMENTED", "body": "さんばんめ", "submitted_at": "2026-12-12T09:20:00Z"}})
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/pulls/5/reviews?per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, []map[string]any{
			{"user": map[string]any{"id": 1, "login": "alice"}, "state": "COMMENTED", "body": "いちばんめ", "submitted_at": "2026-12-12T09:00:00Z"},
			{"user": map[string]any{"id": 2, "login": "bob"}, "state": "COMMENTED", "body": "に", "submitted_at": "2026-12-12T09:10:00Z"},
		})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, withheld, err := c.ReviewDetails(t.Context(), 9, "o/r", 5, 2, 3, writers(1, 2, 3))
	if err != nil {
		t.Fatal(err)
	}
	want := []github.ReviewDetail{
		{Author: "bob", State: "commented", Body: "に", SubmittedAt: time.Date(2026, 12, 12, 9, 10, 0, 0, time.UTC)},
		{Author: "carol", State: "commented", Body: "さんば", SubmittedAt: time.Date(2026, 12, 12, 9, 20, 0, 0, time.UTC)},
	}
	if !reflect.DeepEqual(got, want) || withheld != 0 {
		t.Errorf("got %+v, withheld %d\nwant %+v, withheld 0", got, withheld, want)
	}
}

// 新しい順に読み、limit 件で止める。
func TestReviewComments(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *httptest.Server
	var path, sort, direction string
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("page") == "2" {
			writeJSON(w, []map[string]any{
				{"id": 201, "user": map[string]any{"id": 2, "login": "bob"}, "path": "a.go", "line": 10, "original_line": 8, "body": "ここは?", "created_at": "2026-12-12T09:00:00Z"},
				{"id": 200, "user": map[string]any{"id": 2, "login": "bob"}, "path": "a.go", "line": 1, "body": "古い", "created_at": "2026-12-12T08:00:00Z"},
			})
			return
		}
		path, sort, direction = r.URL.Path, q.Get("sort"), q.Get("direction")
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/pulls/5/comments?per_page=100&page=2>; rel="next"`, srv.URL))
		// 返信。今の差分に行が無い(null)ので元の差分の行を使う
		writeJSON(w, []map[string]any{
			{"id": 202, "in_reply_to_id": 201, "user": map[string]any{"id": 1, "login": "alice"}, "path": "a.go", "line": nil, "original_line": 8, "body": "直しました", "created_at": "2026-12-12T09:05:00Z"},
		})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, withheld, err := c.ReviewComments(t.Context(), 9, "o/r", 5, 2, 4, writers(1, 2))
	if err != nil {
		t.Fatal(err)
	}
	want := []github.ReviewComment{
		{ID: 202, InReplyTo: 201, Author: "alice", Path: "a.go", Line: 8, Body: "直しまし", CreatedAt: time.Date(2026, 12, 12, 9, 5, 0, 0, time.UTC)},
		{ID: 201, Author: "bob", Path: "a.go", Line: 10, Body: "ここは?", CreatedAt: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)},
	}
	if !reflect.DeepEqual(got, want) || withheld != 0 {
		t.Errorf("got %+v, withheld %d\nwant %+v, withheld 0", got, withheld, want)
	}
	if path != "/repos/o/r/pulls/5/comments" || sort != "created" || direction != "desc" {
		t.Errorf("request = %s sort=%s direction=%s", path, sort, direction)
	}
}

// writers は ids の人だけを通す。
func writers(ids ...int64) github.Reviewers { return github.NewReviewers(ids, nil) }

// 書き込める人(write・maintain・admin)は全ページ読む。1 ページ目だけでは、後ろの人のレビューが渡らなくなる。
func TestWriters_Paged(t *testing.T) {
	_, pemStr := newKey(t)
	var path, permission, perPage string
	var srv *httptest.Server
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("page") == "2" {
			writeJSON(w, []map[string]any{{"id": 3, "login": "carol"}})
			return
		}
		path, permission, perPage = r.URL.Path, q.Get("permission"), q.Get("per_page")
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/collaborators?permission=push&per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, []map[string]any{{"id": 1, "login": "alice"}, {"id": 2, "login": "bob"}})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, err := c.Writers(t.Context(), 9, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if path != "/repos/o/r/collaborators" || permission != "push" || perPage != "100" {
		t.Errorf("request = %s permission=%s per_page=%s", path, permission, perPage)
	}
}

// 道具は失敗の種類で、呼び直すか、レビューを渡さずに続けるかを分ける。
func TestWriters_Failures(t *testing.T) {
	read := func(t *testing.T, status int) error {
		t.Helper()
		_, pemStr := newKey(t)
		srv := installationServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Accepted-GitHub-Permissions", "metadata=read")
			w.WriteHeader(status)
		})
		defer srv.Close()
		_, err := newClient(t, srv, pemStr, func() time.Time { return t0 }).Writers(t.Context(), 9, "o/r")
		return err
	}
	var perm appgithub.PermissionError
	if err := read(t, http.StatusForbidden); !errors.As(err, &perm) || perm.Needed != "metadata=read" {
		t.Errorf("403: err = %v, want PermissionError{metadata=read}", err)
	}
	if err := read(t, http.StatusNotFound); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("404: err = %v, want ErrNotFound", err)
	}
	if err := read(t, http.StatusInternalServerError); !errors.Is(err, appgithub.ErrTransient) {
		t.Errorf("500: err = %v, want ErrTransient", err)
	}
}

// 外部の人のレビューが関係者のものより新しく limit 件以上あっても、関係者の分は押し出されない。
func TestReviewDetails_FiltersBeforeLimit(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, _ *http.Request) {
		reviews := []map[string]any{
			{"user": map[string]any{"id": 1, "login": "alice"}, "state": "CHANGES_REQUESTED", "body": "関係者", "submitted_at": "2026-12-12T09:00:00Z"},
		}
		for range 3 {
			reviews = append(reviews, map[string]any{
				"user": map[string]any{"id": 2, "login": "mallory"}, "state": "COMMENTED", "body": "外部", "submitted_at": "2026-12-12T09:10:00Z",
			})
		}
		reviews = append(reviews, map[string]any{"user": nil, "state": "COMMENTED", "body": "投稿者なし", "submitted_at": "2026-12-12T09:20:00Z"})
		writeJSON(w, reviews)
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, withheld, err := c.ReviewDetails(t.Context(), 9, "o/r", 5, 2, 2000, writers(1))
	if err != nil {
		t.Fatal(err)
	}
	want := []github.ReviewDetail{{Author: "alice", State: "changes_requested", Body: "関係者", SubmittedAt: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}}
	if !reflect.DeepEqual(got, want) || withheld != 4 {
		t.Errorf("got %+v, withheld %d\nwant %+v, withheld 4", got, withheld, want)
	}
}

// 行ごとのコメントも、外部の人の分は limit に数えず、次のページの関係者の分まで読む。
func TestReviewComments_FiltersBeforeLimit(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *httptest.Server
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, []map[string]any{
				{"id": 200, "user": map[string]any{"id": 1, "login": "alice"}, "path": "a.go", "line": 1, "body": "関係者", "created_at": "2026-12-12T09:00:00Z"},
			})
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/pulls/5/comments?per_page=100&page=2>; rel="next"`, srv.URL))
		var comments []map[string]any
		for i := range 3 {
			comments = append(comments, map[string]any{
				"id": 203 - i, "user": map[string]any{"id": 2, "login": "mallory"}, "path": "a.go", "line": 1, "body": "外部", "created_at": "2026-12-12T09:10:00Z",
			})
		}
		writeJSON(w, comments)
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, withheld, err := c.ReviewComments(t.Context(), 9, "o/r", 5, 1, 2000, writers(1))
	if err != nil {
		t.Fatal(err)
	}
	want := []github.ReviewComment{{ID: 200, Author: "alice", Path: "a.go", Line: 1, Body: "関係者", CreatedAt: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}}
	if !reflect.DeepEqual(got, want) || withheld != 3 {
		t.Errorf("got %+v, withheld %d\nwant %+v, withheld 3", got, withheld, want)
	}
}

// 渡せるものが 1 件も無くてもエラーにせず、件数だけを返す。投稿者の無い(アカウントが消えた)コメントも渡さない。
func TestReviewComments_AllWithheld(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{
			{"id": 202, "user": map[string]any{"id": 2, "login": "mallory"}, "path": "a.go", "line": 1, "body": "外部", "created_at": "2026-12-12T09:10:00Z"},
			{"id": 201, "user": nil, "path": "a.go", "line": 1, "body": "投稿者なし", "created_at": "2026-12-12T09:00:00Z"},
		})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, withheld, err := c.ReviewComments(t.Context(), 9, "o/r", 5, 100, 2000, writers(1))
	if err != nil || len(got) != 0 || withheld != 2 {
		t.Errorf("got %+v, withheld %d, err %v, want none, withheld 2", got, withheld, err)
	}
}

// 読めない応答にも分類を付ける。分類が無いと、run が時間の上限(2 時間)まで同じ道具を動かし直す。呼び直しても
// 変わらないものは ErrRejected、途中で切れた本文は ErrTransient。
func TestAgentRead_ClassifiesUnreadableResponses(t *testing.T) {
	checkRuns := func(t *testing.T, c *githubapi.Client) error {
		_, err := c.CheckRuns(t.Context(), 9, "o/r", "s1")
		return err
	}
	head := func(t *testing.T, c *githubapi.Client) error {
		_, err := c.PullRequestHead(t.Context(), 9, "o/r", 5)
		return err
	}
	comments := func(t *testing.T, c *githubapi.Client) error {
		_, _, err := c.ReviewComments(t.Context(), 9, "o/r", 5, 100, 2000, writers(1))
		return err
	}
	body := func(s string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, s) }
	}
	cut := func(s string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1000")
			_, _ = io.WriteString(w, s)
		}
	}
	for _, tt := range []struct {
		name    string
		handler http.HandlerFunc
		read    func(*testing.T, *githubapi.Client) error
		want    error
	}{
		{"broken JSON", body(`{"number":}`), head, github.ErrRejected},
		{"broken JSON in pages", body(`{"check_runs":}`), checkRuns, github.ErrRejected},
		{"broken JSON in items", body(`[{"id":}]`), comments, github.ErrRejected},
		{"wrong JSON type", body(`[{"id":"x"}]`), comments, github.ErrRejected},
		{"not an array", body(`{"id":1}`), comments, github.ErrRejected},
		{"304", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotModified) }, head, github.ErrRejected},
		{"next page on another host", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Link", `<https://evil.example/x>; rel="next"`)
			_, _ = io.WriteString(w, `{"check_runs":[]}`)
		}, checkRuns, github.ErrRejected},
		{"cut body", cut(`{"number":5`), head, appgithub.ErrTransient},
		{"cut body in pages", cut(`{"check_runs":[`), checkRuns, appgithub.ErrTransient},
		{"cut body in items", cut(`[{"id":1},`), comments, appgithub.ErrTransient},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := installationServer(t, tt.handler)
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })
			if err := tt.read(t, c); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

// jobLogServer は、ジョブ 77 のログを 302 で location へ送る API の偽物。
func jobLogServer(t *testing.T, location string) *httptest.Server {
	t.Helper()
	return installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/actions/jobs/77/logs" || r.Header.Get("Authorization") != "token itok" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusFound)
	})
}

// API の 302 の転送先を、トークンを付けない別の要求で読み、末尾 maxBytes バイトだけを返す。転送先は API と同じ
// ホスト名の別のポートにする(Go の http.Client は転送先のホスト名が違うと自分で Authorization を外すので、ホスト名を
// 変えるとトークンを付けたまま転送をたどる実装でもこの検査が通ってしまう)。
func TestJobLog_FollowsRedirectWithoutToken(t *testing.T) {
	_, pemStr := newKey(t)
	log := strings.Repeat("x", 60) + strings.Repeat("y", 40)
	var dlAuth []string
	dl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dlAuth = append(dlAuth, r.Header.Get("Authorization"))
		if r.URL.Path != "/logs/77" || r.URL.Query().Get("sig") != "s1" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(log))
	}))
	defer dl.Close()
	srv := jobLogServer(t, dl.URL+"/logs/77?sig=s1")
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, err := c.JobLog(t.Context(), 9, "o/r", 77, 40)
	if err != nil {
		t.Fatal(err)
	}
	if want := "…(先頭の 60 バイトを省略)\n" + strings.Repeat("y", 40); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
	// 上限に収まれば省略の行を付けない
	got, err = c.JobLog(t.Context(), 9, "o/r", 77, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got != log {
		t.Errorf("got %q, want the whole log", got)
	}
	if len(dlAuth) != 2 || dlAuth[0] != "" || dlAuth[1] != "" {
		t.Errorf("転送先が受けた Authorization = %q, want 無し", dlAuth)
	}
}

// 保存期限を過ぎたログ(410)は ErrRejected。
func TestJobLog_Gone(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
		writeJSON(w, map[string]any{"message": "Gone"})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	_, err := c.JobLog(t.Context(), 9, "o/r", 77, 40)
	if !errors.Is(err, github.ErrRejected) {
		t.Fatalf("err = %v, want ErrRejected", err)
	}
	if errors.Is(err, appgithub.ErrTransient) || errors.Is(err, appgithub.ErrJobLogUnavailable) {
		t.Errorf("err = %v, 一時的な失敗・転送先の失敗にしない", err)
	}
}

// 転送先に繋がらない・転送先が 2xx を返さないなら、呼び直さない ErrJobLogUnavailable にし、文に転送先のホスト名を入れる。
// 転送先の URL は署名つきなので、文に入れない。
func TestJobLog_DownloadUnreachable(t *testing.T) {
	cases := map[string]func(t *testing.T) string{
		"繋がらない": func(t *testing.T) string {
			dl := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			dl.Close()
			return dl.URL
		},
		"500": func(t *testing.T) string {
			dl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(dl.Close)
			return dl.URL
		},
	}
	for name, start := range cases {
		t.Run(name, func(t *testing.T) {
			_, pemStr := newKey(t)
			dlURL := start(t)
			u, err := url.Parse(dlURL)
			if err != nil {
				t.Fatal(err)
			}
			srv := jobLogServer(t, dlURL+"/logs/77?sig=secret-signature")
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })

			_, err = c.JobLog(t.Context(), 9, "o/r", 77, 40)
			if !errors.Is(err, appgithub.ErrJobLogUnavailable) {
				t.Fatalf("err = %v, want ErrJobLogUnavailable", err)
			}
			if errors.Is(err, appgithub.ErrTransient) {
				t.Errorf("err = %v, 一時的な失敗にしない(呼び直さない)", err)
			}
			if !strings.Contains(err.Error(), u.Host) {
				t.Errorf("err = %v, 転送先のホスト %s を含まない", err, u.Host)
			}
			if strings.Contains(err.Error(), "secret-signature") {
				t.Errorf("err = %v, 署名つきの URL を文に入れない", err)
			}
		})
	}
}

// API と同じホストへの 301・307・308(名前の変わったリポジトリの古い名前への要求など)は、トークンを付けて 1 回だけ
// たどり、その答え(ここでは 302 のログの転送先)を普通に読む。
func TestJobLog_FollowsRedirectOnAPIHost(t *testing.T) {
	for _, code := range []int{http.StatusMovedPermanently, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			_, pemStr := newKey(t)
			dl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("ログ"))
			}))
			defer dl.Close()
			var srv *httptest.Server
			srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Header.Get("Authorization") != "token itok":
					http.NotFound(w, r)
				case r.URL.Path == "/repos/o/r/actions/jobs/77/logs":
					w.Header().Set("Location", srv.URL+"/repositories/11/actions/jobs/77/logs")
					w.WriteHeader(code)
				case r.URL.Path == "/repositories/11/actions/jobs/77/logs":
					w.Header().Set("Location", dl.URL+"/logs/77")
					w.WriteHeader(http.StatusFound)
				default:
					http.NotFound(w, r)
				}
			})
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })

			got, err := c.JobLog(t.Context(), 9, "o/r", 77, 40)
			if err != nil || got != "ログ" {
				t.Fatalf("got %q, %v, want the log", got, err)
			}
		})
	}
}

// たどらない答え(API と別のホストへの転送・2 回目の転送・ほかの 3xx)は、呼び直しても変わらないので ErrRejected にする。
// 別のホストへは要求を送らない(トークンを渡さない)。
func TestJobLog_UnfollowedAnswerIsRejected(t *testing.T) {
	cases := map[string]func(w http.ResponseWriter, r *http.Request, api, other string){
		"別のホストへの 301": func(w http.ResponseWriter, _ *http.Request, _, other string) {
			w.Header().Set("Location", other+"/repositories/11/actions/jobs/77/logs")
			w.WriteHeader(http.StatusMovedPermanently)
		},
		"別のホストへの 307": func(w http.ResponseWriter, _ *http.Request, _, other string) {
			w.Header().Set("Location", other+"/logs/77")
			w.WriteHeader(http.StatusTemporaryRedirect)
		},
		"2 回目の転送": func(w http.ResponseWriter, r *http.Request, api, _ string) {
			w.Header().Set("Location", api+r.URL.Path+"x")
			w.WriteHeader(http.StatusMovedPermanently)
		},
		"Location の無い 302": func(w http.ResponseWriter, _ *http.Request, _, _ string) {
			w.WriteHeader(http.StatusFound)
		},
		"304": func(w http.ResponseWriter, _ *http.Request, _, _ string) {
			w.WriteHeader(http.StatusNotModified)
		},
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			_, pemStr := newKey(t)
			var otherCalls atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				otherCalls.Add(1)
				_, _ = w.Write([]byte("ログ"))
			}))
			defer other.Close()
			var srv *httptest.Server
			srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
				answer(w, r, srv.URL, other.URL)
			})
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })

			_, err := c.JobLog(t.Context(), 9, "o/r", 77, 40)
			if !errors.Is(err, github.ErrRejected) {
				t.Fatalf("err = %v, want ErrRejected", err)
			}
			if errors.Is(err, appgithub.ErrTransient) || errors.Is(err, appgithub.ErrJobLogUnavailable) {
				t.Errorf("err = %v, 一時的な失敗・転送先の失敗にしない", err)
			}
			if n := otherCalls.Load(); n != 0 {
				t.Errorf("別のホストへ %d 回要求を送った", n)
			}
		})
	}
}

// API が 2xx で直に返したログを読み切れなければ(接続が途中で切れた)、呼び直し続けない ErrJobLogUnavailable にする。
func TestJobLog_DirectBodyReadFailure(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("途中まで"))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	_, err := c.JobLog(t.Context(), 9, "o/r", 77, 40)
	if !errors.Is(err, appgithub.ErrJobLogUnavailable) {
		t.Fatalf("err = %v, want ErrJobLogUnavailable", err)
	}
	if errors.Is(err, appgithub.ErrTransient) {
		t.Errorf("err = %v, 一時的な失敗にしない(呼び直さない)", err)
	}
}

func TestJobLog_Forbidden(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Accepted-GitHub-Permissions", "actions=read")
		w.WriteHeader(http.StatusForbidden)
		writeJSON(w, map[string]any{"message": "Resource not accessible by integration"})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	_, err := c.JobLog(t.Context(), 9, "o/r", 77, 40)
	var perm appgithub.PermissionError
	if !errors.As(err, &perm) || perm.Needed != "actions=read" {
		t.Fatalf("err = %v, want PermissionError{actions=read}", err)
	}
}

// Checks の失敗も、エージェントの道具(read_pull_request)が呼び直すかを決められるよう分類する: 5xx・呼び出しの上限は
// 一時的な失敗(上限はポーリングが見分ける ErrRateLimited のまま)、上限でない 403 は権限の不足。
func TestChecks_ClassifiesFailures(t *testing.T) {
	cases := map[string]struct {
		path   string
		answer func(w http.ResponseWriter)
		check  func(t *testing.T, err error)
	}{
		"check suite の 502": {
			path:   "/repos/o/r/commits/sha1/check-suites",
			answer: func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
			check: func(t *testing.T, err error) {
				if !errors.Is(err, appgithub.ErrTransient) {
					t.Errorf("err = %v, want ErrTransient", err)
				}
			},
		},
		"commit status の 429": {
			path:   "/repos/o/r/commits/sha1/status",
			answer: func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) },
			check: func(t *testing.T, err error) {
				if !errors.Is(err, appgithub.ErrTransient) || !errors.Is(err, github.ErrRateLimited) {
					t.Errorf("err = %v, want ErrTransient and ErrRateLimited", err)
				}
			},
		},
		"check suite の 403": {
			path: "/repos/o/r/commits/sha1/check-suites",
			answer: func(w http.ResponseWriter) {
				w.Header().Set("X-Accepted-GitHub-Permissions", "checks=read")
				w.WriteHeader(http.StatusForbidden)
			},
			check: func(t *testing.T, err error) {
				var perm appgithub.PermissionError
				if !errors.As(err, &perm) || perm.Needed != "checks=read" {
					t.Errorf("err = %v, want PermissionError{checks=read}", err)
				}
			},
		},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case tt.path:
					tt.answer(w)
				case "/repos/o/r/commits/sha1/check-suites":
					writeJSON(w, map[string]any{"check_suites": []map[string]any{}})
				default:
					http.NotFound(w, r)
				}
			})
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })

			_, err := c.Checks(t.Context(), 9, github.Repository{ID: 11, FullName: "o/r"}, "sha1")
			if err == nil {
				t.Fatal("err = nil")
			}
			tt.check(t, err)
		})
	}
}

func TestBranchRules_Paged(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *httptest.Server
	var path, perPage string
	srv = installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, []map[string]any{{"type": "pull_request", "ruleset_id": 2}})
			return
		}
		path, perPage = r.URL.EscapedPath(), r.URL.Query().Get("per_page")
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/rules/branches/renovate/x?per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, []map[string]any{{"type": "required_signatures", "ruleset_id": 1}, {"type": "deletion", "ruleset_id": 1}})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, err := c.BranchRules(t.Context(), 9, "o/r", "renovate/x")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"required_signatures", "deletion", "pull_request"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if path != "/repos/o/r/rules/branches/renovate/x" || perPage != "100" {
		t.Errorf("request = %s per_page=%s", path, perPage)
	}
}

// スラッグは入力ではなく、応答のログイン名から [bot] を除いたもの。
func TestReviewBot(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/CodeRabbitAI[bot]" || r.Header.Get("Authorization") != "token itok" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"id": 136622811, "login": "coderabbitai[bot]", "type": "Bot"})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, err := c.ReviewBot(t.Context(), 9, "CodeRabbitAI")
	if err != nil {
		t.Fatal(err)
	}
	if want := (github.ReviewApp{UserID: 136622811, Slug: "coderabbitai"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// ログイン名が [bot] で終わらない Bot は、入力のスラッグを返す。Copilot のレビューの App はログイン名が Copilot で、
// そのままでは Copilot のほかの App と見分けられない。
func TestReviewBot_LoginWithoutSuffix(t *testing.T) {
	_, pemStr := newKey(t)
	srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/copilot-pull-request-reviewer[bot]" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"id": 175728472, "login": "Copilot", "type": "Bot"})
	})
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	got, err := c.ReviewBot(t.Context(), 9, "copilot-pull-request-reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if want := (github.ReviewApp{UserID: 175728472, Slug: "copilot-pull-request-reviewer"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestReviewBot_Failures(t *testing.T) {
	cases := map[string]struct {
		answer func(w http.ResponseWriter)
		want   error
	}{
		"Bot でない": {func(w http.ResponseWriter) { writeJSON(w, map[string]any{"id": 1, "login": "someone", "type": "User"}) }, domain.ErrValidation},
		"404":     {func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) }, domain.ErrNotFound},
		"500":     {func(w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) }, appgithub.ErrTransient},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := installationServer(t, func(w http.ResponseWriter, _ *http.Request) { tt.answer(w) })
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })

			if _, err := c.ReviewBot(t.Context(), 9, "someone"); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

// Job は steps の数と runner_name から、ジョブが実際に動き出したかを見分けられるようにする(Actions の課金の失敗などは
// steps が空・runner_name が空のまま failure になる)。
func TestClient_Job(t *testing.T) {
	cases := map[string]struct {
		body        map[string]any
		wantSteps   int
		wantRunner  string
		wantStarted bool
	}{
		"動かなかった":       {map[string]any{"id": 77, "steps": []any{}, "runner_name": ""}, 0, "", false},
		"steps が null": {map[string]any{"id": 77, "steps": nil, "runner_name": nil}, 0, "", false},
		"steps がある":    {map[string]any{"id": 77, "steps": make([]map[string]any, 9), "runner_name": "GitHub Actions 1"}, 9, "GitHub Actions 1", true},
		"runner だけ":    {map[string]any{"id": 77, "steps": []any{}, "runner_name": "r1"}, 0, "r1", true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, pemStr := newKey(t)
			var path string
			srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				writeJSON(w, tc.body)
			})
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })

			got, err := c.Job(t.Context(), 9, "o/r", 77)
			if err != nil {
				t.Fatal(err)
			}
			if path != "/repos/o/r/actions/jobs/77" {
				t.Errorf("path = %q", path)
			}
			if got.ID != 77 || got.Steps != tc.wantSteps || got.RunnerName != tc.wantRunner || got.Started() != tc.wantStarted {
				t.Errorf("got = %+v, Started = %v", got, got.Started())
			}
		})
	}
}

// Job の失敗は他の読み取りと同じく分類する: 404 は ErrNotFound、5xx は一時的な失敗。
func TestClient_Job_ClassifiesFailures(t *testing.T) {
	cases := map[string]struct {
		status int
		check  func(err error) bool
	}{
		"404": {http.StatusNotFound, func(err error) bool { return errors.Is(err, domain.ErrNotFound) }},
		"502": {http.StatusBadGateway, func(err error) bool { return errors.Is(err, appgithub.ErrTransient) }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status) })
			defer srv.Close()
			c := newClient(t, srv, pemStr, func() time.Time { return t0 })

			if _, err := c.Job(t.Context(), 9, "o/r", 77); !tc.check(err) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

// 権限はログイン名で 1 回だけ引き、user.id と一緒に返す。404 は権限なしで、ほかの失敗と、知らない権限は分けて返す。
func TestCollaborator(t *testing.T) {
	for name, tt := range map[string]struct {
		status  int
		body    any
		want    github.Collaborator
		wantErr error
	}{
		"write": {200, map[string]any{"permission": "write", "role_name": "maintain", "user": map[string]any{"id": 5}}, github.Collaborator{UserID: 5, Permission: github.RepositoryPermissionWrite}, nil},
		"none":  {200, map[string]any{"permission": "none", "user": map[string]any{"id": 6}}, github.Collaborator{UserID: 6, Permission: github.RepositoryPermissionNone}, nil},
		"404":   {404, map[string]any{"message": "Not Found"}, github.Collaborator{Permission: github.RepositoryPermissionNone}, nil},
		"未知の値":  {200, map[string]any{"permission": "owner", "user": map[string]any{"id": 5}}, github.Collaborator{}, github.ErrRejected},
		"503":   {503, map[string]any{}, github.Collaborator{}, appgithub.ErrTransient},
	} {
		t.Run(name, func(t *testing.T) {
			_, pemStr := newKey(t)
			var paths []string
			srv := installationServer(t, func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.EscapedPath())
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_ = json.NewEncoder(w).Encode(tt.body)
			})
			defer srv.Close()
			got, err := newClient(t, srv, pemStr, func() time.Time { return t0 }).Collaborator(t.Context(), 9, "o/r", "a/b[bot]")
			if got != tt.want || !errors.Is(err, tt.wantErr) {
				t.Errorf("got %+v, %v; want %+v, %v", got, err, tt.want, tt.wantErr)
			}
			if want := []string{"/repos/o/r/collaborators/a%2Fb%5Bbot%5D/permission"}; !reflect.DeepEqual(paths, want) {
				t.Errorf("paths = %v, want %v", paths, want)
			}
		})
	}
}

// トークンを取るときの 404(インストールが無い)は、権限なしと取り違えない。
func TestCollaborator_InstallationNotFound(t *testing.T) {
	_, pemStr := newKey(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, err := newClient(t, srv, pemStr, func() time.Time { return t0 }).Collaborator(t.Context(), 9, "o/r", "alice"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
