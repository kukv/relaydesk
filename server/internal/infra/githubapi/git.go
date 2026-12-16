package githubapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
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
		// 取る時点の 403・422 は、インストールが求めた権限を承認していない・リポジトリが見えないこと。求めた権限を
		// Needed にした PermissionError にする(呼び出しの上限は gitErr が ErrTransient にする)。
		var se *statusError
		if errors.As(err, &se) && !transient(se, err) && (se.status == http.StatusForbidden || se.status == http.StatusUnprocessableEntity) {
			return "", time.Time{}, fmt.Errorf("%w: %w", appgithub.PermissionError{Needed: permissionList(scope.Permissions())}, err)
		}
		return "", time.Time{}, err
	}
	return out.Token, out.ExpiresAt, nil
}

// permissionList は権限を「名前=水準」の名前の順の並びにする(例: contents=write, metadata=read)。
func permissionList(perms map[string]string) string {
	out := make([]string, 0, len(perms))
	for _, k := range slices.Sorted(maps.Keys(perms)) {
		out = append(out, k+"="+perms[k])
	}
	return strings.Join(out, ", ")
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
		// protection.enabled は従来のブランチ保護。ruleset だけのブランチでは false。
		Protection struct {
			Enabled bool `json:"enabled"`
		} `json:"protection"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/branches/%s", c.apiURL, fullName, escapeRef(branch)), &out); err != nil {
		return github.BranchInfo{}, gitErr("get branch", err)
	}
	return github.BranchInfo{Name: out.Name, HeadSHA: out.Commit.SHA, Protected: out.Protected, Classic: out.Protection.Enabled}, nil
}

// BranchRules はブランチ branch に効く ruleset の規則の type を全ページ読む。
func (c *Client) BranchRules(ctx context.Context, installation int64, fullName, branch string) ([]string, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, gitErr("list branch rules", err)
	}
	var out []string
	u := fmt.Sprintf("%s/repos/%s/rules/branches/%s?per_page=%d", c.apiURL, fullName, escapeRef(branch), perPage)
	err = c.paged(ctx, auth, u, func(body []byte) error {
		var page []struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		for _, r := range page {
			out = append(out, r.Type)
		}
		return nil
	})
	if err != nil {
		return nil, gitErr("list branch rules", err)
	}
	return out, nil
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

// IsAncestor はコミット ancestor が descendant の祖先(同じコミットを含む)かを、compare の status で返す。ahead・
// identical なら真、それ以外(behind・diverged・知らない値)なら偽(祖先と分からないものは祖先として扱わない)。
// どちらかのコミットが無ければ(404)domain.ErrNotFound。
func (c *Client) IsAncestor(ctx context.Context, installation int64, fullName, ancestor, descendant string) (bool, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return false, gitErr("compare commits", err)
	}
	var out struct {
		Status string `json:"status"`
	}
	u := fmt.Sprintf("%s/repos/%s/compare/%s...%s?per_page=1", c.apiURL, fullName, url.PathEscape(ancestor), url.PathEscape(descendant))
	if err := c.get(ctx, auth, u, &out); err != nil {
		return false, gitErr("compare commits", err)
	}
	return out.Status == "ahead" || out.Status == "identical", nil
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

// CreateCommit はコミットを作り、その SHA を返す。author・committer・signature は送らない。GitHub は、App として
// 作ったコミットにこれらが無いときだけ App の bot として署名し(Verified)、署名を求めるブランチの規則を通す。
// 書き手と時刻は App の bot と作った時点になる。
func (c *Client) CreateCommit(ctx context.Context, installation int64, fullName string, nc github.NewCommit) (string, error) {
	in := map[string]any{"message": nc.Message, "tree": nc.TreeSHA, "parents": nc.Parents}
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
	return c.writeWith(ctx, installation, fullName, github.TokenScope{Write: true}, method, path, in, out)
}

// writeWith は write のトークンの範囲を scope(RepositoryIDs は呼び出しの中で埋める)にしたもの。
func (c *Client) writeWith(ctx context.Context, installation int64, fullName string, scope github.TokenScope, method, path string, in, out any) error {
	repo, err := c.repo(ctx, installation, fullName)
	if err != nil {
		return err
	}
	scope.RepositoryIDs = []int64{repo.ID}
	token, _, err := c.scopedToken(ctx, installation, scope)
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

// gitErr は失敗を分類して op を前に付ける。5xx・呼び出しの上限(429・2 次の上限を含む)・接続の失敗は
// appgithub.ErrTransient、それ以外の 403 は appgithub.PermissionError、422 は GitHub の文つきの domain.ErrValidation で
// 包む。404 は send が domain.ErrNotFound で包んでいる。すでに PermissionError のもの(トークンを取る時点の失敗)は
// そのまま。3xx と読める形でない応答は、呼び直しても変わらないので github.ErrRejected。残り(途中で切れた本文など)は
// appgithub.ErrTransient にし、分類の無い失敗を run が呼び直し続けないようにする。
func gitErr(op string, err error) error {
	if pe := (appgithub.PermissionError{}); errors.As(err, &pe) {
		return fmt.Errorf("%s: %w", op, err)
	}
	var se *statusError
	if errors.As(err, &se) {
		switch {
		case transient(se, err):
			return fmt.Errorf("%s: %w: %w", op, appgithub.ErrTransient, err)
		case se.status == http.StatusForbidden:
			return fmt.Errorf("%s: %w: %w", op, appgithub.PermissionError{Needed: se.accepted}, err)
		case se.status == http.StatusUnprocessableEntity:
			return fmt.Errorf("%s: %w: %s: %w", op, domain.ErrValidation, se.message, err)
		case se.status < 400:
			return fmt.Errorf("%s: %w: %w", op, github.ErrRejected, err)
		}
		return fmt.Errorf("%s: %w", op, err)
	}
	switch {
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %w", op, err)
	case malformed(err):
		return fmt.Errorf("%s: %w: %w", op, github.ErrRejected, err)
	}
	return fmt.Errorf("%s: %w: %w", op, appgithub.ErrTransient, err)
}

// malformed は GitHub の応答が読める形でなかったことを表すか。
func malformed(err error) bool {
	var (
		syntax *json.SyntaxError
		typ    *json.UnmarshalTypeError
	)
	return errors.Is(err, errUnexpectedResponse) || errors.As(err, &syntax) || errors.As(err, &typ)
}

// transient は GitHub の応答が一時的な失敗か(5xx、呼び出しの上限。2 次の上限は Retry-After や残り 0 を付けずに
// 403 で返ることがあるので文で見分ける)。
func transient(se *statusError, err error) bool {
	return se.status >= 500 || errors.Is(err, github.ErrRateLimited) ||
		(se.status == http.StatusForbidden && strings.Contains(strings.ToLower(se.message), "secondary rate limit"))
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
