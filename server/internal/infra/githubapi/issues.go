package githubapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// issuesPermissionMessage は App に Issues の権限が無いときに GitHub が 403 で返す文。
const issuesPermissionMessage = "Resource not accessible by integration"

type issueJSON struct {
	Number      int            `json:"number"`
	Title       string         `json:"title"`
	Body        string         `json:"body"`
	State       string         `json:"state"`
	HTMLURL     string         `json:"html_url"`
	CreatedAt   time.Time      `json:"created_at"`
	PullRequest map[string]any `json:"pull_request"`
	User        struct {
		Login string `json:"login"`
	} `json:"user"`
}

func (i issueJSON) toDomain() github.IssueObservation {
	return github.IssueObservation{
		Number: i.Number, Title: i.Title, Body: i.Body, AuthorLogin: i.User.Login, URL: i.HTMLURL,
		CreatedAt: i.CreatedAt, Open: i.State == "open", PullRequest: i.PullRequest != nil,
	}
}

// issuesError は Issue を読む呼び出しの失敗を、Issues の権限が未承認(403 で GitHub の文が
// issuesPermissionMessage。呼び出しの上限は先に分類済みなのでそちらが優先)なら ErrValidation にする。
func issuesError(err error) error {
	var se *statusError
	if errors.As(err, &se) && se.status == http.StatusForbidden && se.message == issuesPermissionMessage && !errors.Is(err, github.ErrRateLimited) {
		return fmt.Errorf("%w: github issues permission not granted: %w", domain.ErrValidation, err)
	}
	return err
}

// OpenIssues はリポジトリの開いている Issue を新しい順に全ページ読む。PR は除く。リポジトリで Issues が無効なとき
// (GitHub は 410)は ErrValidation(issues disabled)。
func (c *Client) OpenIssues(ctx context.Context, installation int64, fullName string) ([]github.IssueObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return nil, err
	}
	var out []github.IssueObservation
	u := fmt.Sprintf("%s/repos/%s/issues?state=open&sort=created&direction=desc&per_page=%d", c.apiURL, fullName, perPage)
	err = eachItem(ctx, c, auth, u, func(i issueJSON) error {
		if i.PullRequest == nil {
			out = append(out, i.toDomain())
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list issues: %w", issuesError(issuesDisabled(err)))
	}
	return out, nil
}

// Issue は Issue 1 件を読む。PR も返りうる(PullRequest が true)。消された Issue(410)は、無い Issue と同じ ErrNotFound。
func (c *Client) Issue(ctx context.Context, installation int64, fullName string, number int) (github.IssueObservation, error) {
	auth, err := c.installationAuth(ctx, installation)
	if err != nil {
		return github.IssueObservation{}, err
	}
	var out issueJSON
	if err := c.get(ctx, auth, fmt.Sprintf("%s/repos/%s/issues/%d", c.apiURL, fullName, number), &out); err != nil {
		return github.IssueObservation{}, fmt.Errorf("get issue: %w", issuesError(goneAsNotFound(err)))
	}
	return out.toDomain(), nil
}

// goneAsNotFound は 410(GitHub で消された)の応答を、無い(404)と同じ domain.ErrNotFound にする。
func goneAsNotFound(err error) error {
	var se *statusError
	if errors.As(err, &se) && se.status == http.StatusGone {
		return fmt.Errorf("%w: %w", domain.ErrNotFound, err)
	}
	return err
}

// issuesDisabled は Issue の一覧の 410(リポジトリで Issues が無効)を ErrValidation(issues disabled)にする。
func issuesDisabled(err error) error {
	var se *statusError
	if errors.As(err, &se) && se.status == http.StatusGone {
		return fmt.Errorf("%w: issues disabled", domain.ErrValidation)
	}
	return err
}
