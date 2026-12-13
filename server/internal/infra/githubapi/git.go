package githubapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// エージェントがブランチを push して PR を作るための API。失敗は gitErr で分類する。書き込み(blob・tree・commit・ref・
// PR)は、installationAuth の使い回しのトークンではなく、呼ぶたびにそのリポジトリ 1 つに絞って取った書き込みの
// トークンで呼ぶ。

// ScopedToken はリポジトリを scope に絞ったインストールのトークンを App の JWT で取る。使い回さない。
func (c *Client) ScopedToken(ctx context.Context, installation int64, scope github.TokenScope) (string, time.Time, error) {
	token, expiresAt, err := c.scopedToken(ctx, installation, scope)
	if err != nil {
		return "", time.Time{}, gitErr("create scoped installation token", err)
	}
	return token, expiresAt, nil
}

func (c *Client) scopedToken(ctx context.Context, installation int64, scope github.TokenScope) (string, time.Time, error) {
	jwtStr, err := c.appJWT()
	if err != nil {
		return "", time.Time{}, err
	}
	in := map[string]any{"repository_ids": scope.RepositoryIDs, "permissions": scope.Permissions()}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	u := fmt.Sprintf("%s/app/installations/%d/access_tokens", c.apiURL, installation)
	if err := c.call(ctx, "Bearer "+jwtStr, http.MethodPost, u, in, &out); err != nil {
		return "", time.Time{}, err
	}
	return out.Token, out.ExpiresAt, nil
}

// Repo はリポジトリを名前(owner/repo)で読む。
func (c *Client) Repo(ctx context.Context, installation int64, fullName string) (github.RepoInfo, error) {
	r, err := c.repo(ctx, installation, fullName)
	if err != nil {
		return github.RepoInfo{}, gitErr("get repository", err)
	}
	return r, nil
}

func (c *Client) repo(ctx context.Context, installation int64, fullName string) (github.RepoInfo, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return github.RepoInfo{}, err
	}
	var out struct {
		ID            int64  `json:"id"`
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Fork          bool   `json:"fork"`
	}
	if err := c.get(ctx, auth, c.apiURL+"/repos/"+fullName, &out); err != nil {
		return github.RepoInfo{}, err
	}
	return github.RepoInfo{ID: out.ID, FullName: out.FullName, DefaultBranch: out.DefaultBranch, Fork: out.Fork}, nil
}

// Branch はブランチを読む。無ければ domain.ErrNotFound。
func (c *Client) Branch(ctx context.Context, installation int64, fullName, branch string) (github.BranchInfo, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return github.BranchInfo{}, gitErr("get branch", err)
	}
	var out struct {
		Name      string `json:"name"`
		Protected bool   `json:"protected"`
		Commit    struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/branches/%s", c.apiURL, fullName, escapeRef(branch)), &out); err != nil {
		return github.BranchInfo{}, gitErr("get branch", err)
	}
	return github.BranchInfo{Name: out.Name, HeadSHA: out.Commit.SHA, Protected: out.Protected}, nil
}

// CreateBlob は content の blob を base64 で送って作り、その SHA を返す。
func (c *Client) CreateBlob(ctx context.Context, installation int64, fullName string, content []byte) (string, error) {
	in := map[string]string{"content": base64.StdEncoding.EncodeToString(content), "encoding": "base64"}
	var out struct {
		SHA string `json:"sha"`
	}
	if err := c.write(ctx, installation, fullName, http.MethodPost, "/git/blobs", in, &out); err != nil {
		return "", gitErr("create blob", err)
	}
	return out.SHA, nil
}

// treeEntryJSON はツリーの 1 項目。SHA が nil なら JSON の null を送り、そのパスを消す(omitempty にしない)。
type treeEntryJSON struct {
	Path string  `json:"path"`
	Mode string  `json:"mode"`
	Type string  `json:"type"`
	SHA  *string `json:"sha"`
}

// CreateTree は baseTree に entries を重ねたツリーを作り、その SHA を返す。項目はファイル(blob)として送り、BlobSHA が
// 空の項目は sha: null でそのパスを消す。
func (c *Client) CreateTree(ctx context.Context, installation int64, fullName, baseTree string, entries []github.TreeEntry) (string, error) {
	tree := make([]treeEntryJSON, 0, len(entries))
	for _, e := range entries {
		item := treeEntryJSON{Path: e.Path, Mode: e.Mode, Type: "blob"}
		if e.BlobSHA != "" {
			item.SHA = &e.BlobSHA
		}
		tree = append(tree, item)
	}
	in := map[string]any{"base_tree": baseTree, "tree": tree}
	var out struct {
		SHA string `json:"sha"`
	}
	if err := c.write(ctx, installation, fullName, http.MethodPost, "/git/trees", in, &out); err != nil {
		return "", gitErr("create tree", err)
	}
	return out.SHA, nil
}

// CommitTree はコミット sha のツリーの SHA を返す。
func (c *Client) CommitTree(ctx context.Context, installation int64, fullName, sha string) (string, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return "", gitErr("get commit", err)
	}
	var out struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/git/commits/%s", c.apiURL, fullName, url.PathEscape(sha)), &out); err != nil {
		return "", gitErr("get commit", err)
	}
	return out.Tree.SHA, nil
}

// CreateCommit はコミットを作り、その SHA を返す。コミッターは GitHub が書き手と同じにする。
func (c *Client) CreateCommit(ctx context.Context, installation int64, fullName string, nc github.NewCommit) (string, error) {
	in := map[string]any{
		"message": nc.Message, "tree": nc.TreeSHA, "parents": nc.Parents,
		"author": map[string]string{"name": nc.AuthorName, "email": nc.AuthorEmail, "date": nc.AuthoredAt.UTC().Format(time.RFC3339)},
	}
	var out struct {
		SHA string `json:"sha"`
	}
	if err := c.write(ctx, installation, fullName, http.MethodPost, "/git/commits", in, &out); err != nil {
		return "", gitErr("create commit", err)
	}
	return out.SHA, nil
}

// CreateRef はブランチ branch を sha で作る。
func (c *Client) CreateRef(ctx context.Context, installation int64, fullName, branch, sha string) error {
	in := map[string]string{"ref": "refs/heads/" + branch, "sha": sha}
	if err := c.write(ctx, installation, fullName, http.MethodPost, "/git/refs", in, nil); err != nil {
		return gitErr("create ref", err)
	}
	return nil
}

// UpdateRef はブランチ branch を sha へ force にせず進める。早送りでなければ(GitHub の 422)domain.ErrConflict。
func (c *Client) UpdateRef(ctx context.Context, installation int64, fullName, branch, sha string) error {
	in := map[string]any{"sha": sha, "force": false}
	err := c.write(ctx, installation, fullName, http.MethodPatch, "/git/refs/heads/"+escapeRef(branch), in, nil)
	var se *statusError
	if errors.As(err, &se) && se.status == http.StatusUnprocessableEntity && strings.Contains(strings.ToLower(se.message), "not a fast forward") {
		return fmt.Errorf("update ref: %w: %s: %w", domain.ErrConflict, se.message, err)
	}
	if err != nil {
		return gitErr("update ref", err)
	}
	return nil
}

// OpenPullRequestForHead は同じリポジトリのブランチ branch を head にした開いている PR を返す。無ければ
// domain.ErrNotFound。
func (c *Client) OpenPullRequestForHead(ctx context.Context, installation int64, fullName, branch string) (int, string, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return 0, "", gitErr("list pull requests", err)
	}
	owner, _, _ := strings.Cut(fullName, "/")
	q := url.Values{"head": {owner + ":" + branch}, "state": {"open"}}
	var out []struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
		Head    struct {
			Ref string `json:"ref"`
		} `json:"head"`
	}
	if err := c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/pulls?%s", c.apiURL, fullName, q.Encode()), &out); err != nil {
		return 0, "", gitErr("list pull requests", err)
	}
	for _, p := range out {
		if p.Head.Ref == branch {
			return p.Number, p.HTMLURL, nil
		}
	}
	return 0, "", fmt.Errorf("%w: open pull request for %s", domain.ErrNotFound, branch)
}

// CreatePullRequest は head を base へ入れる PR を作る。
func (c *Client) CreatePullRequest(ctx context.Context, installation int64, fullName, head, base, title, body string) (int, string, error) {
	in := map[string]string{"head": head, "base": base, "title": title, "body": body}
	var out struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := c.write(ctx, installation, fullName, http.MethodPost, "/pulls", in, &out); err != nil {
		return 0, "", gitErr("create pull request", err)
	}
	return out.Number, out.HTMLURL, nil
}

// write はリポジトリ fullName の書き込みの API(path は /repos/{fullName} の後ろ)を、そのリポジトリ 1 つに絞って取った
// 書き込みのトークンで呼ぶ。
func (c *Client) write(ctx context.Context, installation int64, fullName, method, path string, in, out any) error {
	repo, err := c.repo(ctx, installation, fullName)
	if err != nil {
		return err
	}
	token, _, err := c.scopedToken(ctx, installation, github.TokenScope{RepositoryIDs: []int64{repo.ID}, Write: true})
	if err != nil {
		return fmt.Errorf("create scoped installation token: %w", err)
	}
	return c.call(ctx, "token "+token, method, c.apiURL+"/repos/"+fullName+path, in, out)
}

// call は in を JSON の本文にして送り、応答を out に読む。
func (c *Client) call(ctx context.Context, auth, method, rawURL string, in, out any) error {
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	_, err = c.send(req, out)
	return err
}

// gitErr は失敗を分類して op を前に付ける。5xx・呼び出しの上限(429 など)・接続の失敗は appgithub.ErrTransient、
// それ以外の 403 は appgithub.PermissionError、422 は GitHub の文つきの domain.ErrValidation で包む。404 は send が
// domain.ErrNotFound で包んでいる。
func gitErr(op string, err error) error {
	var se *statusError
	if errors.As(err, &se) {
		switch {
		case se.status >= 500, errors.Is(err, github.ErrRateLimited):
			return fmt.Errorf("%s: %w: %w", op, appgithub.ErrTransient, err)
		case se.status == http.StatusForbidden:
			return fmt.Errorf("%s: %w: %w", op, appgithub.PermissionError{Needed: se.accepted}, err)
		case se.status == http.StatusUnprocessableEntity:
			return fmt.Errorf("%s: %w: %s: %w", op, domain.ErrValidation, se.message, err)
		}
		return fmt.Errorf("%s: %w", op, err)
	}
	var ue *url.Error
	if errors.As(err, &ue) && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w: %w", op, appgithub.ErrTransient, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// errorMessage は GitHub の失敗の本文の文を返す。errors[] に詳しい文があれば後ろに足す。読めなければ空。
func errorMessage(body []byte) string {
	var e struct {
		Message string            `json:"message"`
		Errors  []json.RawMessage `json:"errors"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	var parts []string
	if e.Message != "" {
		parts = append(parts, e.Message)
	}
	for _, raw := range e.Errors {
		var detail struct {
			Message string `json:"message"`
		}
		var s string
		switch {
		case json.Unmarshal(raw, &detail) == nil && detail.Message != "":
			parts = append(parts, detail.Message)
		case json.Unmarshal(raw, &s) == nil && s != "":
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ": ")
}

// escapeRef はブランチの名前を、/ の区切りを残して URL のパスに入れられる形にする。
func escapeRef(branch string) string {
	segs := strings.Split(branch, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}
