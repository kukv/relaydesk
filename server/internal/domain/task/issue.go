package task

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/status"
)

// IssueSource はタスクの取り込み元の GitHub Issue。リポジトリの ID は名前が変わっても追えるように持つ。
type IssueSource struct {
	repositoryID   int64
	repositoryName string
	number         int
	url            string
}

// NewIssueSource は取り込み元の Issue を作る。repositoryID と number は 1 以上、名前と URL は空でないこと。
func NewIssueSource(repositoryID int64, repositoryName string, number int, url string) (IssueSource, error) {
	if repositoryID < 1 || number < 1 || repositoryName == "" || url == "" {
		return IssueSource{}, fmt.Errorf("%w: invalid issue source", domain.ErrValidation)
	}
	return IssueSource{repositoryID: repositoryID, repositoryName: repositoryName, number: number, url: url}, nil
}

func (s IssueSource) RepositoryID() int64    { return s.repositoryID }
func (s IssueSource) RepositoryName() string { return s.repositoryName }
func (s IssueSource) Number() int            { return s.number }
func (s IssueSource) URL() string            { return s.url }

// TitleFromIssue は Issue のタイトル raw からタスクのタイトルを作る。trim し、空なら #number、
// 上限(200 文字)を超えるなら先頭 199 文字(末尾の空白は除く)+ … にする。
func TitleFromIssue(raw string, number int) Title {
	v := strings.TrimSpace(raw)
	if v == "" {
		v = fmt.Sprintf("#%d", number)
	}
	return Title{v: clip(v)}
}

// ClippedTitle は外から来た文 raw からタスクのタイトルを作る。trim し、上限(200 文字)を超えるなら TitleFromIssue と同じく
// 先頭 199 文字(末尾の空白は除く)+ … にする。空なら ErrValidation。
func ClippedTitle(raw string) (Title, error) {
	return NewTitle(clip(strings.TrimSpace(raw)))
}

// clip は trim 済みの v が上限(200 文字)を超えるなら、先頭 199 文字(末尾の空白は除く)+ … にする。
func clip(v string) string {
	if utf8.RuneCountInString(v) > maxTitleLength {
		return strings.TrimRightFunc(string([]rune(v)[:maxTitleLength-1]), unicode.IsSpace) + "…"
	}
	return v
}

// BodyFromIssue は Issue の本文 raw からタスクの本文を作る。本文のメンションは外部の人が書いたものなので、
// 無効化(mention.Escape)してから検証する。
func BodyFromIssue(raw string) (Body, error) {
	return NewBody(mention.Escape(raw))
}

// Import は GitHub Issue src から取り込んだタスクを、親なしで作る。権限とステータスの確認は Create と同じ。
func Import(ps access.ProjectScope, number Number, title Title, body Body, initial status.Status, src IssueSource) (Task, error) {
	t, err := Create(ps, number, title, body, initial, Task{}, false, false)
	if err != nil {
		return Task{}, err
	}
	t.Issue, t.HasIssue = src, true
	return t, nil
}
