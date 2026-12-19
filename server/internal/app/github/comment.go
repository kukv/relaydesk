package appgithub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

const (
	// commentBatch は Flush が 1 回で処理する依頼の上限。
	commentBatch = 20
	// commentBudget は Flush が次の依頼を取る時間の上限(始めてからこれを過ぎたら、残りは次の Flush に任せる)。
	// GitHub が遅くても、同じ回の配信の取り込みを長く待たせない。
	commentBudget = 5 * time.Second
	// maxCommentAttempts は依頼を諦めるまでの失敗の回数。
	maxCommentAttempts = 10
	// maxCommentBackoff は試し直しの間隔の上限。
	maxCommentBackoff = time.Hour
)

// errCommentDropped は、試し直しても書けない依頼(PR・App・インストールが無い)であること。
var errCommentDropped = errors.New("comment request cannot be written")

// Commenter は積まれた依頼を読み、紐づいたタスクへのリンクを PR のコメントに書く(worker の取り込みのロックを持つ
// 1 台だけが回す)。GitHub の API はトランザクションの外で呼ぶ。
type Commenter struct {
	repo      Repository
	apps      AppResolver
	publicURL string
	now       func() time.Time
}

// NewCommenter は Commenter を作る。publicURL は relaydesk の公開 URL(末尾の / なし)で、コメントのリンクに使う。
func NewCommenter(repo Repository, apps AppResolver, publicURL string, now func() time.Time) *Commenter {
	return &Commenter{repo: repo, apps: apps, publicURL: publicURL, now: now}
}

// Flush は次の時刻が来た依頼を commentBatch 件まで、始めてから commentBudget を過ぎるまで処理し、書いて消した件数を
// 返す。PR・App・インストールが無い、または GitHub が受け付けない(ErrRejected)依頼は、記録して消す。それ以外の失敗は
// 2^回数 分(1 時間まで)後に試し直し、maxCommentAttempts 回目で記録して消す。止める合図と、依頼の記録の失敗だけを返す。
func (c *Commenter) Flush(ctx context.Context) (int, error) {
	start := c.now()
	reqs, err := c.repo.ReadyCommentRequests(ctx, start, commentBatch)
	if err != nil {
		return 0, fmt.Errorf("ready comment requests: %w", err)
	}
	done := 0
	for _, r := range reqs {
		if ctx.Err() != nil {
			return done, ctx.Err()
		}
		if c.now().Sub(start) >= commentBudget {
			break
		}
		werr := c.write(ctx, r)
		if werr != nil && ctx.Err() != nil {
			// 止める合図で失敗したときは、失敗の回数を使わない。
			return done, ctx.Err()
		}
		if err := c.settle(ctx, r, werr); err != nil {
			return done, err
		}
		if werr == nil {
			done++
		}
	}
	return done, nil
}

// settle は依頼 r の結果 werr を記録する。書けたか諦めたら消し、それ以外は試し直しの時刻を入れる。r を読んだ後に
// 積み直された依頼(書いている間の紐づけの変化)は、消さず上書きもしない(次の Flush で書き直す)。
func (c *Commenter) settle(ctx context.Context, r CommentRequest, werr error) error {
	pr := r.PullRequest.String()
	attempts := r.Attempts + 1
	switch {
	case werr == nil:
	case errors.Is(werr, errCommentDropped) || errors.Is(werr, github.ErrRejected):
		slog.WarnContext(ctx, "drop github comment request", "pull_request", pr, "error", werr)
	case attempts >= maxCommentAttempts:
		slog.WarnContext(ctx, "give up github comment request", "pull_request", pr, "attempt", attempts, "error", werr)
	default:
		slog.WarnContext(ctx, "retry github comment request", "pull_request", pr, "attempt", attempts, "error", werr)
		if err := c.repo.RetryCommentRequest(ctx, r, attempts, c.now().Add(commentBackoff(attempts))); err != nil {
			return fmt.Errorf("retry comment request: %w", err)
		}
		return nil
	}
	if err := c.repo.FinishCommentRequest(ctx, r); err != nil {
		return fmt.Errorf("finish comment request: %w", err)
	}
	return nil
}

// commentBackoff は attempts 回目の失敗の後に待つ時間(2^attempts 分。maxCommentBackoff まで)。
func commentBackoff(attempts int) time.Duration {
	if attempts >= 6 {
		// 2^6 分で 1 時間を超える(シフトのあふれも避ける)。
		return maxCommentBackoff
	}
	return time.Duration(1<<attempts) * time.Minute
}

// write は依頼 r の PR のコメントを、紐づいたタスクのリンクの文面で書く。コメントがあれば書き換え、無い(書き換えで
// 404)なら作って ID を保存する。コメントの ID も紐づけも無ければ、PR にこの App の relaydesk のコメントがあるときだけ
// それを書き換えて ID を保存する(新しくは作らない)。PR・App・PR の owner のインストールが無い、または GitHub に PR が
// 無ければ errCommentDropped。
func (c *Commenter) write(ctx context.Context, r CommentRequest) error {
	p, err := c.repo.FindPullRequest(ctx, r.PullRequest)
	if err != nil {
		return dropIfNotFound("pull request", err)
	}
	links, err := c.repo.CommentLinks(ctx, p.ID)
	if err != nil {
		return err
	}
	a, _, err := c.repo.FindApp(ctx, r.Workspace)
	if err != nil {
		return dropIfNotFound("github app", err)
	}
	api, _, err := c.apps.APIForRegistration(ctx, a.Registration)
	if err != nil {
		return dropIfNotFound("github app", err)
	}
	installation, err := c.installation(ctx, a.Registration, p.RepositoryName)
	if err != nil {
		return err
	}
	body := github.RenderLinkComment(c.publicURL, r.Workspace, links)
	if len(links) == 0 && p.CommentID == 0 {
		// 依頼の後に紐づけが全て外れた。「ありません」のコメントを新しく作らず、作った後に ID を保存できなかった
		// コメントがあれば、古いリンクを残さないようにそれだけ書き換える。
		id, err := api.FindLinkComment(ctx, installation, p.RepositoryName, p.Number)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := api.UpdateIssueComment(ctx, installation, p.RepositoryName, id, body); err != nil {
			return err
		}
		return c.repo.SavePullRequestComment(ctx, p.ID, id)
	}
	if p.CommentID != 0 {
		err := api.UpdateIssueComment(ctx, installation, p.RepositoryName, p.CommentID, body)
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		// コメントが消されていれば作り直す。
	}
	id, err := c.create(ctx, api, installation, p, body)
	if err != nil {
		return err
	}
	return c.repo.SavePullRequestComment(ctx, p.ID, id)
}

// create は PR p に本文 body のコメントを作り、その ID を返す。PR にこの App の relaydesk のコメントがすでにあれば
// (作った後に ID を保存できなかった)、作らずにそれを書き換える(コメントを 2 つにしない)。GitHub に PR が無ければ
// errCommentDropped。
func (c *Commenter) create(ctx context.Context, api API, installation int64, p github.PullRequest, body string) (int64, error) {
	id, err := api.FindLinkComment(ctx, installation, p.RepositoryName, p.Number)
	switch {
	case err == nil:
		return id, api.UpdateIssueComment(ctx, installation, p.RepositoryName, id, body)
	case !errors.Is(err, domain.ErrNotFound):
		return 0, err
	}
	// コメントが無い(PR が無いときも 404 で、作るときの 404 で捨てる)。
	id, err = api.CreateIssueComment(ctx, installation, p.RepositoryName, p.Number, body)
	if err != nil {
		return 0, dropIfNotFound("pull request", err)
	}
	return id, nil
}

// installation は登録 reg の記録済みのインストールのうち、リポジトリ fullName(owner/repo)の owner のアカウント
// (大文字小文字を区別しない)のものの ID を返す。無ければ errCommentDropped。
func (c *Commenter) installation(ctx context.Context, reg github.AppRegistrationID, fullName string) (int64, error) {
	id, err := installationByOwner(ctx, c.repo, reg, fullName)
	return id, dropIfNotFound("installation", err)
}

// installationByOwner は登録 reg の記録済みのインストールのうち、リポジトリ fullName(owner/repo)の owner のアカウント
// (大文字小文字を区別しない)のものの ID を返す。名前が無い・インストールが無ければ ErrNotFound。
func installationByOwner(ctx context.Context, repo Repository, reg github.AppRegistrationID, fullName string) (int64, error) {
	owner, _, _ := strings.Cut(fullName, "/")
	if owner == "" {
		return 0, fmt.Errorf("%w: pull request has no repository name", domain.ErrNotFound)
	}
	ins, err := repo.PolledInstallations(ctx, reg)
	if err != nil {
		return 0, err
	}
	for _, in := range ins {
		if strings.EqualFold(in.Installation.Account, owner) {
			return int64(in.Installation.ID), nil
		}
	}
	return 0, fmt.Errorf("%w: no installation for %q", domain.ErrNotFound, owner)
}

// dropIfNotFound は、無いことのエラーを errCommentDropped にする(それ以外はそのまま返す)。
func dropIfNotFound(what string, err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: %s: %w", errCommentDropped, what, err)
	}
	return err
}
