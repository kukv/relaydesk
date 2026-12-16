package githubapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// レビュー用の App がプルリクエストにレビューを書くための API。失敗は gitErr で分類する。

// ReviewableLines はプルリクエストの差分で右側にコメントできる行を、ファイルのパスごとに全ページ読む。patch の無い
// ファイル(バイナリ・大きすぎる差分)は空の集まりになる。
func (c *Client) ReviewableLines(ctx context.Context, installation int64, fullName string, number int) (map[string]map[int]bool, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, gitErr("list pull request files", err)
	}
	type file struct {
		Filename string `json:"filename"`
		Patch    string `json:"patch"`
	}
	out := map[string]map[int]bool{}
	u := fmt.Sprintf("%s/repos/%s/pulls/%d/files?per_page=%d", c.apiURL, fullName, number, perPage)
	err = eachItem(ctx, c, auth, u, func(f file) error {
		out[f.Filename] = github.RightLines(f.Patch)
		return nil
	})
	if err != nil {
		return nil, gitErr("list pull request files", err)
	}
	return out, nil
}

// reviewCommentJSON はレビューに付ける行のコメント。差分の右側(変更後)だけに付ける。
type reviewCommentJSON struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side"`
	Body string `json:"body"`
}

// CreateReview はコミット sha のプルリクエストに、コメントのレビュー(event は COMMENT だけ)を作り、その ID を返す。
// トークンは pull_requests の書き込みと metadata の読み取りだけを、そのリポジトリ 1 つに絞って取る。差分の外の行が
// 1 件でもあると GitHub は全体を断る(422。どの指摘かは分からない)ので、呼び出し側が ReviewableLines で絞る。
func (c *Client) CreateReview(ctx context.Context, installation int64, fullName string, number int, sha, body string, cs []github.NewReviewComment) (int64, error) {
	comments := make([]reviewCommentJSON, 0, len(cs))
	for _, rc := range cs {
		comments = append(comments, reviewCommentJSON{Path: rc.Path, Line: rc.Line, Side: "RIGHT", Body: rc.Body})
	}
	in := map[string]any{"commit_id": sha, "event": "COMMENT", "body": body, "comments": comments}
	var out struct {
		ID int64 `json:"id"`
	}
	path := fmt.Sprintf("/pulls/%d/reviews", number)
	if err := c.writeWith(ctx, installation, fullName, github.TokenScope{Review: true}, http.MethodPost, path, in, &out); err != nil {
		return 0, gitErr("create review", err)
	}
	return out.ID, nil
}

// FindReview はプルリクエストのレビューのうち、投稿者の user.id が author で、本文に marker を含むものの ID を返す。
// 無ければ(author が 0 のときも)domain.ErrNotFound。
func (c *Client) FindReview(ctx context.Context, installation int64, fullName string, number int, author int64, marker string) (int64, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return 0, gitErr("list reviews", err)
	}
	type review struct {
		ID   int64 `json:"id"`
		User struct {
			ID int64 `json:"id"` // 投稿者が無ければ(user が null)0
		} `json:"user"`
		Body string `json:"body"`
	}
	var found int64
	u := fmt.Sprintf("%s/repos/%s/pulls/%d/reviews?per_page=%d", c.apiURL, fullName, number, perPage)
	err = eachItem(ctx, c, auth, u, func(r review) error {
		if found == 0 && author != 0 && r.User.ID == author && strings.Contains(r.Body, marker) {
			found = r.ID
		}
		return nil
	})
	if err != nil {
		return 0, gitErr("list reviews", err)
	}
	if found == 0 {
		return 0, fmt.Errorf("%w: review with marker", domain.ErrNotFound)
	}
	return found, nil
}
