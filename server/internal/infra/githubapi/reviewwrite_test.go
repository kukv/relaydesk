package githubapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

func TestCreateReview(t *testing.T) {
	_, pemStr := newKey(t)
	var auth string
	var body map[string]any
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/pulls/7/reviews" {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		body = decodeBody(t, r)
		writeJSON(w, map[string]any{"id": 555, "state": "COMMENTED"})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	id, err := c.CreateReview(t.Context(), 9, "o/r", 7, "abc123", "全体の所感", []github.NewReviewComment{
		{Path: "a.go", Line: 12, Body: "ここ"},
		{Path: "b/c.go", Line: 3, Body: "あそこ"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if id != 555 {
		t.Errorf("id = %d, want 555", id)
	}
	want := map[string]any{
		"commit_id": "abc123", "event": "COMMENT", "body": "全体の所感",
		"comments": []any{
			map[string]any{"path": "a.go", "line": 12.0, "side": "RIGHT", "body": "ここ"},
			map[string]any{"path": "b/c.go", "line": 3.0, "side": "RIGHT", "body": "あそこ"},
		},
	}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("本文 = %v\nwant %v", body, want)
	}
	if auth != "token stok" {
		t.Errorf("Authorization = %q, want 絞ったトークン", auth)
	}
	// トークンを取る要求: pull_requests: write と metadata: read だけ(contents を求めない)、リポジトリは 1 つ。
	wantMint := []map[string]any{{
		"repository_ids": []any{11.0}, "permissions": map[string]any{"pull_requests": "write", "metadata": "read"},
	}}
	if got := srv.minted(); !reflect.DeepEqual(got, wantMint) {
		t.Errorf("access_tokens の本文 = %v\nwant %v", got, wantMint)
	}
}

// コメントが 0 件でも comments を配列で送る(null にしない)。
func TestCreateReview_NoComments(t *testing.T) {
	_, pemStr := newKey(t)
	var body map[string]any
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		body = decodeBody(t, r)
		writeJSON(w, map[string]any{"id": 1})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	if _, err := c.CreateReview(t.Context(), 9, "o/r", 7, "abc", "本文だけ", nil); err != nil {
		t.Fatal(err)
	}
	if got, ok := body["comments"].([]any); !ok || len(got) != 0 {
		t.Errorf("comments = %#v, want 空の配列", body["comments"])
	}
}

func TestCreateReview_Errors(t *testing.T) {
	_, pemStr := newKey(t)
	tests := []struct {
		name   string
		handle http.HandlerFunc
		check  func(t *testing.T, err error)
	}{
		{"422 は ErrValidation(GitHub の文つき)", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			writeJSON(w, map[string]any{"message": "Unprocessable Entity", "errors": []string{"Line could not be resolved"}})
		}, func(t *testing.T, err error) {
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
			if got := err.Error(); !strings.Contains(got, "Line could not be resolved") {
				t.Errorf("err = %q, GitHub の文を含める", got)
			}
		}},
		{"403 は PermissionError", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Accepted-GitHub-Permissions", "pull_requests=write")
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, map[string]any{"message": "Resource not accessible by integration"})
		}, func(t *testing.T, err error) {
			var perm appgithub.PermissionError
			if !errors.As(err, &perm) || perm.Needed != "pull_requests=write" {
				t.Fatalf("err = %v, want PermissionError{pull_requests=write}", err)
			}
			if errors.Is(err, appgithub.ErrTransient) {
				t.Errorf("権限の不足は一時的な失敗ではない: %v", err)
			}
		}},
		{"502 は ErrTransient", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}, func(t *testing.T, err error) {
			if !errors.Is(err, appgithub.ErrTransient) {
				t.Fatalf("err = %v, want ErrTransient", err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newGitServer(t, tt.handle)
			c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })
			id, err := c.CreateReview(t.Context(), 9, "o/r", 7, "abc", "本文", nil)
			if err == nil || id != 0 {
				t.Fatalf("id = %d, err = %v, want 失敗", id, err)
			}
			tt.check(t, err)
		})
	}
}

func TestFindReview(t *testing.T) {
	_, pemStr := newKey(t)
	const marker = "<!-- relaydesk:review:run-1 -->"
	var srv *gitServer
	srv = newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls/7/reviews" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, []map[string]any{
				{"id": 303, "user": map[string]any{"id": 77}, "body": "所感\n" + marker},
			})
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/pulls/7/reviews?per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, []map[string]any{
			{"id": 301, "user": map[string]any{"id": 77}, "body": "別の run"},
			// 同じ目印を含む別の投稿者のもの(拾わない)
			{"id": 302, "user": map[string]any{"id": 88}, "body": marker},
			// 投稿者が消されている(null)
			{"id": 304, "user": nil, "body": marker},
		})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	id, err := c.FindReview(t.Context(), 9, "o/r", 7, 77, marker)
	if err != nil || id != 303 {
		t.Fatalf("id = %d, err = %v, want 303(2 ページ目の自分のもの)", id, err)
	}
	// 投稿者が消されたもの(null)を author 0 で拾わない。
	if id, err := c.FindReview(t.Context(), 9, "o/r", 7, 0, marker); !errors.Is(err, domain.ErrNotFound) || id != 0 {
		t.Errorf("author 0: id = %d, err = %v, want ErrNotFound", id, err)
	}
	// 目印を含む投稿者が違うものしか無ければ ErrNotFound。
	if id, err := c.FindReview(t.Context(), 9, "o/r", 7, 99, marker); !errors.Is(err, domain.ErrNotFound) || id != 0 {
		t.Errorf("id = %d, err = %v, want ErrNotFound", id, err)
	}
}

func TestReviewableLines(t *testing.T) {
	_, pemStr := newKey(t)
	var srv *gitServer
	srv = newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls/7/files" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("page") == "2" {
			writeJSON(w, []map[string]any{
				{"filename": "img.png", "status": "added"}, // patch が無い
				{"filename": "c.go", "status": "added", "patch": "@@ -0,0 +1,2 @@\n+x\n+y"},
			})
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/pulls/7/files?per_page=100&page=2>; rel="next"`, srv.URL))
		writeJSON(w, []map[string]any{
			{"filename": "a.go", "status": "modified", "patch": "@@ -1,2 +1,3 @@\n a\n+b\n c"},
		})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	got, err := c.ReviewableLines(t.Context(), 9, "o/r", 7)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[int]bool{
		"a.go":    {1: true, 2: true, 3: true},
		"c.go":    {1: true, 2: true},
		"img.png": {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	if lines := got["img.png"]; lines == nil {
		t.Error("patch の無いファイルは nil でなく空の集まり")
	}
}
