package github

import (
	"fmt"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// IssueObservation は GitHub の Issue を読んだ値(タスクの取り込み元)。PullRequest は、GitHub が Issue の一覧や
// 1 件に PR も混ぜて返すため、PR かどうかを持つ。RepositoryName は読むのに使ったリポジトリの名前(owner/name)で、
// 登録の後にリポジトリの名前が変わっていれば今の名前になる。
type IssueObservation struct {
	RepositoryName string
	Number         int
	Title, Body    string
	AuthorLogin    string
	URL            string
	CreatedAt      time.Time
	Open           bool
	PullRequest    bool
}

// Importable はタスクに取り込める Issue かを確かめる。閉じている・PR のときは ErrValidation。
func (o IssueObservation) Importable() error {
	if o.PullRequest {
		return fmt.Errorf("%w: issue is a pull request", domain.ErrValidation)
	}
	if !o.Open {
		return fmt.Errorf("%w: issue is not open", domain.ErrValidation)
	}
	return nil
}
