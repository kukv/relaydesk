package githubapi_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// gitServer は GitHub の偽物。access_tokens は、本文が無ければ使い回しのトークン(itok)を、本文があれば絞った
// トークン(stok)を返し、本文を mints に残す。GET /repos/o/r はリポジトリの ID 11 を返す。それ以外を handler に渡す。
type gitServer struct {
	*httptest.Server
	mu       sync.Mutex
	mints    []map[string]any
	mintAuth []string
}

func newGitServer(t *testing.T, handler http.HandlerFunc) *gitServer {
	t.Helper()
	s := &gitServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			raw, _ := io.ReadAll(r.Body)
			if len(raw) == 0 {
				writeJSON(w, map[string]any{"token": "itok", "expires_at": t0.Add(time.Hour).Format(time.RFC3339)})
				return
			}
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("access_tokens の本文: %v", err)
			}
			s.mu.Lock()
			s.mints = append(s.mints, body)
			s.mintAuth = append(s.mintAuth, r.Header.Get("Authorization"))
			s.mu.Unlock()
			writeJSON(w, map[string]any{"token": "stok", "expires_at": t0.Add(time.Hour).Format(time.RFC3339)})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r":
			writeJSON(w, map[string]any{"id": 11, "full_name": "o/r", "default_branch": "main", "fork": false})
		default:
			handler(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *gitServer) minted() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mints
}

func decodeBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Fatalf("本文: %v", err)
	}
	return body
}

func TestScopedToken_SendsRepositoryIDsAndPermissions(t *testing.T) {
	_, pemStr := newKey(t)
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	tok, exp, err := c.ScopedToken(t.Context(), 9, github.TokenScope{RepositoryIDs: []int64{11}})
	if err != nil {
		t.Fatal(err)
	}
	if tok != "stok" || !exp.Equal(t0.Add(time.Hour)) {
		t.Errorf("token = %q, expiresAt = %v", tok, exp)
	}
	if auth := srv.mintAuth[0]; !strings.HasPrefix(auth, "Bearer ") {
		t.Errorf("Authorization = %q, App の JWT で取る", auth)
	}
	if _, _, err := c.ScopedToken(t.Context(), 9, github.TokenScope{RepositoryIDs: []int64{11}, Write: true}); err != nil {
		t.Fatal(err)
	}
	mints := srv.minted()
	if len(mints) != 2 {
		t.Fatalf("access_tokens の呼び出し = %d, want 2(使い回さない)", len(mints))
	}
	want := []map[string]any{
		{"repository_ids": []any{11.0}, "permissions": map[string]any{"contents": "read", "metadata": "read"}},
		{"repository_ids": []any{11.0}, "permissions": map[string]any{"contents": "write", "pull_requests": "write", "metadata": "read"}},
	}
	if !reflect.DeepEqual(mints, want) {
		t.Errorf("本文 = %v\nwant %v", mints, want)
	}
}

// 書き込みは、使い回しのトークンではなく、そのリポジトリ 1 つに絞った書き込みのトークンで呼ぶ。
func TestGitAPI_WriteUsesRepoScopedToken(t *testing.T) {
	_, pemStr := newKey(t)
	var auth string
	var body map[string]any
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/git/blobs" {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		body = decodeBody(t, r)
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"sha": "blob1"})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	sha, err := c.CreateBlob(t.Context(), 9, "o/r", []byte("こんにちは\n"))
	if err != nil {
		t.Fatal(err)
	}
	if sha != "blob1" {
		t.Errorf("sha = %q", sha)
	}
	if auth != "token stok" {
		t.Errorf("Authorization = %q, want 絞ったトークン", auth)
	}
	mints := srv.minted()
	if len(mints) != 1 || !reflect.DeepEqual(mints[0]["repository_ids"], []any{11.0}) {
		t.Fatalf("access_tokens の本文 = %v, want repository_ids: [11]", mints)
	}
	if p, _ := mints[0]["permissions"].(map[string]any); p["contents"] != "write" {
		t.Errorf("permissions = %v", mints[0]["permissions"])
	}
	if body["encoding"] != "base64" || body["content"] != base64.StdEncoding.EncodeToString([]byte("こんにちは\n")) {
		t.Errorf("本文 = %v", body)
	}
}

func TestUpdateRef_NotFastForwardIsConflict(t *testing.T) {
	_, pemStr := newKey(t)
	var body map[string]any
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/repos/o/r/git/refs/heads/feature/x" {
			http.NotFound(w, r)
			return
		}
		body = decodeBody(t, r)
		w.WriteHeader(http.StatusUnprocessableEntity)
		writeJSON(w, map[string]any{"message": "Update is not a fast forward"})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	err := c.UpdateRef(t.Context(), 9, "o/r", "feature/x", "c2")
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if body["sha"] != "c2" || body["force"] != false {
		t.Errorf("本文 = %v, want force: false", body)
	}
}

// 早送りでないもの以外の 422 は、GitHub の文を付けた ErrValidation。
func TestCreateRef_UnprocessableIsValidation(t *testing.T) {
	_, pemStr := newKey(t)
	var body map[string]any
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		body = decodeBody(t, r)
		w.WriteHeader(http.StatusUnprocessableEntity)
		writeJSON(w, map[string]any{"message": "Reference already exists"})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	err := c.CreateRef(t.Context(), 9, "o/r", "feature/x", "c1")
	if !errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "Reference already exists") {
		t.Fatalf("err = %v, want 文つきの ErrValidation", err)
	}
	if body["ref"] != "refs/heads/feature/x" || body["sha"] != "c1" {
		t.Errorf("本文 = %v", body)
	}
}

func TestCreateTree_DeleteSendsNullSHA(t *testing.T) {
	_, pemStr := newKey(t)
	var raw []byte
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/git/trees" {
			http.NotFound(w, r)
			return
		}
		raw, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"sha": "tree2"})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	sha, err := c.CreateTree(t.Context(), 9, "o/r", "tree1", []github.TreeEntry{
		{Path: "a.txt", Mode: "100644", BlobSHA: "blob1"},
		{Path: "b.txt", Mode: "100644"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sha != "tree2" {
		t.Errorf("sha = %q", sha)
	}
	var body struct {
		BaseTree string                       `json:"base_tree"`
		Tree     []map[string]json.RawMessage `json:"tree"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body.BaseTree != "tree1" || len(body.Tree) != 2 {
		t.Fatalf("本文 = %s", raw)
	}
	if string(body.Tree[0]["sha"]) != `"blob1"` {
		t.Errorf("tree[0].sha = %s", body.Tree[0]["sha"])
	}
	if s, ok := body.Tree[1]["sha"]; !ok || string(s) != "null" {
		t.Errorf("tree[1].sha = %s, want null(削除)", s)
	}
}

func TestBranch(t *testing.T) {
	_, pemStr := newKey(t)
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/branches/feature/x" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"name": "feature/x", "protected": true, "commit": map[string]any{"sha": "c1"}})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	got, err := c.Branch(t.Context(), 9, "o/r", "feature/x")
	if err != nil {
		t.Fatal(err)
	}
	if want := (github.BranchInfo{Name: "feature/x", HeadSHA: "c1", Protected: true}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestBranch_NotFound(t *testing.T) {
	_, pemStr := newKey(t)
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	if _, err := c.Branch(t.Context(), 9, "o/r", "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestRepo(t *testing.T) {
	_, pemStr := newKey(t)
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	got, err := c.Repo(t.Context(), 9, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if want := (github.RepoInfo{ID: 11, FullName: "o/r", DefaultBranch: "main"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestOpenPullRequestForHead(t *testing.T) {
	_, pemStr := newKey(t)
	var query string
	open := true
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/repos/o/r/pulls" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		if !open {
			writeJSON(w, []any{})
			return
		}
		writeJSON(w, []map[string]any{{"number": 7, "html_url": "https://github.example/o/r/pull/7", "head": map[string]any{"ref": "feature/x"}}})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	n, u, err := c.OpenPullRequestForHead(t.Context(), 9, "o/r", "feature/x")
	if err != nil {
		t.Fatal(err)
	}
	if n != 7 || u != "https://github.example/o/r/pull/7" {
		t.Errorf("got %d %q", n, u)
	}
	if !strings.Contains(query, "head=o%3Afeature%2Fx") || !strings.Contains(query, "state=open") {
		t.Errorf("query = %q", query)
	}
	open = false
	if _, _, err := c.OpenPullRequestForHead(t.Context(), 9, "o/r", "feature/x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestCreateCommitAndPullRequest(t *testing.T) {
	_, pemStr := newKey(t)
	bodies := map[string]map[string]any{}
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token stok" {
			t.Errorf("%s の Authorization = %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		bodies[r.URL.Path] = decodeBody(t, r)
		w.WriteHeader(http.StatusCreated)
		switch r.URL.Path {
		case "/repos/o/r/git/commits":
			writeJSON(w, map[string]any{"sha": "c2"})
		case "/repos/o/r/pulls":
			writeJSON(w, map[string]any{"number": 8, "html_url": "https://github.example/o/r/pull/8"})
		}
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	sha, err := c.CreateCommit(t.Context(), 9, "o/r", github.NewCommit{
		Message: "直す", TreeSHA: "tree2", Parents: []string{"c1"}, AuthorName: "agent", AuthorEmail: "agent@example.com", AuthoredAt: t0,
	})
	if err != nil || sha != "c2" {
		t.Fatalf("sha = %q, err = %v", sha, err)
	}
	wantCommit := map[string]any{
		"message": "直す", "tree": "tree2", "parents": []any{"c1"},
		"author": map[string]any{"name": "agent", "email": "agent@example.com", "date": t0.Format(time.RFC3339)},
	}
	if got := bodies["/repos/o/r/git/commits"]; !reflect.DeepEqual(got, wantCommit) {
		t.Errorf("commit の本文 = %v\nwant %v", got, wantCommit)
	}

	n, u, err := c.CreatePullRequest(t.Context(), 9, "o/r", "feature/x", "main", "題", "本文")
	if err != nil || n != 8 || u != "https://github.example/o/r/pull/8" {
		t.Fatalf("got %d %q, err = %v", n, u, err)
	}
	wantPR := map[string]any{"head": "feature/x", "base": "main", "title": "題", "body": "本文"}
	if got := bodies["/repos/o/r/pulls"]; !reflect.DeepEqual(got, wantPR) {
		t.Errorf("PR の本文 = %v\nwant %v", got, wantPR)
	}
}

func TestGitAPI_ForbiddenCarriesNeededPermission(t *testing.T) {
	_, pemStr := newKey(t)
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Accepted-GitHub-Permissions", "contents=write")
		w.WriteHeader(http.StatusForbidden)
		writeJSON(w, map[string]any{"message": "Resource not accessible by integration"})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	_, err := c.CreateBlob(t.Context(), 9, "o/r", []byte("x"))
	var perm appgithub.PermissionError
	if !errors.As(err, &perm) || perm.Needed != "contents=write" {
		t.Fatalf("err = %v, want PermissionError{contents=write}", err)
	}
	if errors.Is(err, appgithub.ErrTransient) {
		t.Errorf("権限の不足は一時的な失敗ではない: %v", err)
	}
}

func TestGitAPI_5xxIsTransient(t *testing.T) {
	cases := map[string]func(w http.ResponseWriter){
		"502": func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
		"429": func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) },
		"2 次の上限の 403": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, map[string]any{"message": "You have exceeded a secondary rate limit. Please wait a few minutes before you try again."})
		},
		"上限の 403": func(w http.ResponseWriter) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(http.StatusForbidden)
		},
	}
	for name, respond := range cases {
		t.Run(name, func(t *testing.T) {
			_, pemStr := newKey(t)
			srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) { respond(w) })
			c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })
			if _, err := c.Branch(t.Context(), 9, "o/r", "main"); !errors.Is(err, appgithub.ErrTransient) {
				t.Fatalf("Branch err = %v, want ErrTransient", err)
			}
			if _, err := c.CreateBlob(t.Context(), 9, "o/r", []byte("x")); !errors.Is(err, appgithub.ErrTransient) {
				t.Fatalf("CreateBlob err = %v, want ErrTransient", err)
			}
		})
	}
	t.Run("接続の失敗", func(t *testing.T) {
		_, pemStr := newKey(t)
		srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {})
		c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })
		srv.Close()
		if _, _, err := c.ScopedToken(t.Context(), 9, github.TokenScope{RepositoryIDs: []int64{11}}); !errors.Is(err, appgithub.ErrTransient) {
			t.Fatalf("err = %v, want ErrTransient", err)
		}
	})
}

// インストールが求めた権限を承認していないと、トークンを取る時点で GitHub が 422 を返す。求めた権限を Needed にした
// PermissionError にする(ErrValidation にしない)。
func TestGitAPI_MintUnprocessableIsPermissionError(t *testing.T) {
	_, pemStr := newKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			if r.ContentLength <= 0 {
				writeJSON(w, map[string]any{"token": "itok", "expires_at": t0.Add(time.Hour).Format(time.RFC3339)})
				return
			}
			w.WriteHeader(http.StatusUnprocessableEntity)
			writeJSON(w, map[string]any{"message": "The permissions requested are not granted to this installation."})
		case r.URL.Path == "/repos/o/r":
			writeJSON(w, map[string]any{"id": 11, "full_name": "o/r", "default_branch": "main"})
		default:
			t.Errorf("トークンが取れないのに %s %s を呼んだ", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newClient(t, srv, pemStr, func() time.Time { return t0 })

	_, err := c.CreateBlob(t.Context(), 9, "o/r", []byte("x"))
	var perm appgithub.PermissionError
	if !errors.As(err, &perm) || perm.Needed != "contents=write, metadata=read, pull_requests=write" {
		t.Fatalf("err = %v, want 求めた権限つきの PermissionError", err)
	}
	if errors.Is(err, domain.ErrValidation) || errors.Is(err, appgithub.ErrTransient) {
		t.Errorf("err = %v, ErrValidation・ErrTransient にしない", err)
	}
	if _, _, err := c.ScopedToken(t.Context(), 9, github.TokenScope{RepositoryIDs: []int64{11}}); !errors.As(err, &perm) || perm.Needed != "contents=read, metadata=read" {
		t.Fatalf("ScopedToken err = %v", err)
	}
}

// 書いた時刻が無ければ author の date を送らない(GitHub が今の時刻にする)。
func TestCreateCommit_OmitsZeroDate(t *testing.T) {
	_, pemStr := newKey(t)
	var body map[string]any
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		body = decodeBody(t, r)
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"sha": "c2"})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	if _, err := c.CreateCommit(t.Context(), 9, "o/r", github.NewCommit{Message: "m", TreeSHA: "t", AuthorName: "a", AuthorEmail: "a@example.com"}); err != nil {
		t.Fatal(err)
	}
	if author, _ := body["author"].(map[string]any); author == nil || author["name"] != "a" {
		t.Fatalf("author = %v", body["author"])
	} else if _, ok := author["date"]; ok {
		t.Errorf("author = %v, date を送らない", author)
	}
}

func TestIsAncestor(t *testing.T) {
	_, pemStr := newKey(t)
	status := ""
	var path, query, auth string
	srv := newGitServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/repos/o/r/compare/") {
			http.NotFound(w, r)
			return
		}
		path, query, auth = r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")
		if status == "" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"status": status})
	})
	c := newClient(t, srv.Server, pemStr, func() time.Time { return t0 })

	for s, want := range map[string]bool{"ahead": true, "identical": true, "behind": false, "diverged": false} {
		status = s
		got, err := c.IsAncestor(t.Context(), 9, "o/r", "aaa", "bbb")
		if err != nil || got != want {
			t.Errorf("status %s: got %v, %v, want %v", s, got, err, want)
		}
	}
	if path != "/repos/o/r/compare/aaa...bbb" || query != "per_page=1" || auth != "token itok" {
		t.Errorf("path = %q, query = %q, auth = %q", path, query, auth)
	}
	status = ""
	if _, err := c.IsAncestor(t.Context(), 9, "o/r", "aaa", "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}
