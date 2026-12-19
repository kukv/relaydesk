package appgithub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// pollOverlap は前回のポーリングの時刻からさかのぼって取り直す幅(更新の時刻のずれと取りこぼしの余裕)。
const pollOverlap = 10 * time.Minute

// Poller は Webhook の予備として、App のインストールごとにプルリクエストを GitHub の API から取り直し、`poll` の配信
// として受信の箱に書く。プルリクエストの行は変えない(取り込みの 1 本の列が処理する)。
type Poller struct {
	repo    Repository
	apps    AppResolver
	autofix AutofixTargets
	now     func() time.Time
}

// NewPoller はポーリングを作る。autofix は、保存の無いキーの無い PR を読むか(自動化の入口に当てはまるか)の判定に使う。
func NewPoller(repo Repository, apps AppResolver, autofix AutofixTargets, now func() time.Time) *Poller {
	return &Poller{repo: repo, apps: apps, autofix: autofix, now: now}
}

// Poll は App ごとにインストールを同期してから、記録済みのインストールごとにポーリングする。GitHub の API は
// トランザクションの外で呼ぶ。1 つの App・インストールの失敗はログに出して次へ進む。
func (p *Poller) Poll(ctx context.Context) error {
	apps, err := p.repo.ListApps(ctx)
	if err != nil {
		return fmt.Errorf("list github apps: %w", err)
	}
	for _, a := range apps {
		if err := p.pollApp(ctx, a.Registration); err != nil {
			return err
		}
	}
	return nil
}

// pollApp は登録 reg の App のインストールを同期し(失敗しても記録済みのものでポーリングする)、インストールごとに
// ポーリングする。止める合図と、DB の失敗だけを返す。
func (p *Poller) pollApp(ctx context.Context, reg github.AppRegistrationID) error {
	if err := p.apps.SyncInstallations(ctx, reg); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.WarnContext(ctx, "sync github app installations before polling", "registration", reg.String(), "error", err)
	}
	api, app, err := p.apps.APIForRegistration(ctx, reg)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.ErrorContext(ctx, "resolve github app for polling", "registration", reg.String(), "error", err)
		return nil
	}
	ins, err := p.repo.PolledInstallations(ctx, reg)
	if err != nil {
		return fmt.Errorf("list polled installations: %w", err)
	}
	for _, in := range ins {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// 読んでいる間の更新を次回に拾えるよう、polled_at はポーリングを始めた時刻にする。
		started := p.now()
		if err := p.pollInstallation(ctx, api, app, in, started); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.ErrorContext(ctx, "poll github installation", "registration", reg.String(), "installation", int64(in.Installation.ID), "error", err)
			continue
		}
		if err := p.repo.MarkInstallationPolled(ctx, reg, in.Installation.ID, started); err != nil {
			return fmt.Errorf("mark installation polled: %w", err)
		}
	}
	return nil
}

// pollInstallation はインストールで見えるリポジトリのうち対象のものを読む。1 つのリポジトリの失敗はログに出して
// 次へ進み、最後にエラーを返す(そのインストールの polled_at を進めないため)。GitHub の呼び出しの上限に達したら、
// 残りのリポジトリを読まずにすぐ返す。
func (p *Poller) pollInstallation(ctx context.Context, api API, app github.App, in PolledInstallation, started time.Time) error {
	installation := int64(in.Installation.ID)
	visible, err := api.InstallationRepositories(ctx, installation)
	if err != nil {
		return fmt.Errorf("installation repositories: %w", err)
	}
	open, err := p.repo.OpenPullRequestRepositories(ctx, app.WorkspaceID)
	if err != nil {
		return fmt.Errorf("open pull request repositories: %w", err)
	}
	var failed error
	for _, r := range pollTargets(visible, open, in.PolledAt) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := p.pollRepository(ctx, api, app, installation, r, in.PolledAt, started); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, github.ErrRateLimited) {
				return errors.Join(failed, fmt.Errorf("repository %d: %w", int64(r.ID), err))
			}
			slog.ErrorContext(ctx, "poll github repository", "installation", installation, "repository", r.FullName, "error", err)
			failed = errors.Join(failed, fmt.Errorf("repository %d: %w", int64(r.ID), err))
		}
	}
	return failed
}

// pollTargets はインストールで見えるリポジトリ visible のうち、ポーリングの対象を返す。対象は、保存済みでオープンの PR が
// あるリポジトリ(open)と、前回のポーリング polledAt があれば pushed_at が polledAt − 10 分より後のリポジトリの和。
// インストールで見えないリポジトリは対象にしない(他のインストールのものや、外されたものを読んで失敗しないため)。
func pollTargets(visible, open []github.Repository, polledAt time.Time) []github.Repository {
	stored := make(map[github.RepositoryID]bool, len(open))
	for _, r := range open {
		stored[r.ID] = true
	}
	seen := make(map[github.RepositoryID]bool, len(visible))
	var out []github.Repository
	for _, r := range visible {
		if seen[r.ID] {
			continue
		}
		pushed := !polledAt.IsZero() && r.PushedAt.After(polledAt.Add(-pollOverlap))
		if stored[r.ID] || pushed {
			seen[r.ID] = true
			out = append(out, r)
		}
	}
	return out
}

// pollRepository はリポジトリの 1 ページ目を読み、前回のポーリング − 10 分より後に更新したプルリクエスト(前回が
// 無ければすべて)を、レビューと head の SHA の CI つきで、App の登録とワークスペースの配信にする。保存が無く、
// タイトル・ブランチ名・本文にタスクのキーも無いプルリクエストは、自動化の入口(github.AcceptsUnkeyed。作者が Renovate で、
// リポジトリの自動修正がオン)に当てはまらなければ、取り込んでも何もしないので読み飛ばす(自動修正の設定は、作者が対象に
// なりうる(github.IsAutomationAuthor)そういう PR があったときに、リポジトリごとに 1 度だけ読む)。配信 ID は
// 登録・ポーリングを始めた時刻の時・本文の SHA-256 から決め、同じ時間のうちは同じ観測を何度読んでも配信を 1 件に
// する(登録で分けて別の App の同じ観測とぶつけない。時で分けて、失敗した配信も次の時間には取り直す)。
func (p *Poller) pollRepository(ctx context.Context, api API, app github.App, installation int64, repo github.Repository, polledAt, started time.Time) error {
	recent, err := api.RecentPullRequests(ctx, installation, repo)
	if err != nil {
		return fmt.Errorf("recent pull requests: %w", err)
	}
	stored, err := p.repo.StoredPullRequestNumbers(ctx, app.WorkspaceID, repo.ID)
	if err != nil {
		return fmt.Errorf("stored pull request numbers: %w", err)
	}
	var autofixRead, autofixEnabled bool
	for _, o := range recent {
		if !polledAt.IsZero() && !o.UpdatedAt.After(polledAt.Add(-pollOverlap)) {
			continue
		}
		if _, ok := slices.BinarySearch(stored, o.Number); !ok && len(github.ExtractKeys(o.Title, o.HeadRef, o.Body)) == 0 {
			if !github.IsAutomationAuthor(o.Author) {
				continue
			}
			if !autofixRead {
				if _, autofixEnabled, err = autofixFor(ctx, p.autofix, app.WorkspaceID, repo.ID); err != nil {
					return fmt.Errorf("autofix settings: %w", err)
				}
				autofixRead = true
			}
			if !github.AcceptsUnkeyed(o.Author, autofixEnabled) {
				continue
			}
		}
		o.Repository = repo.ID
		reviews, err := api.Reviews(ctx, installation, repo, o.Number)
		if err != nil {
			return fmt.Errorf("reviews of #%d: %w", o.Number, err)
		}
		var checks []github.CheckObservation
		if o.HeadSHA != "" {
			if checks, err = api.Checks(ctx, installation, repo, o.HeadSHA); err != nil {
				return fmt.Errorf("checks of #%d: %w", o.Number, err)
			}
		}
		// 前回のポーリングがあり、その − 10 分より後に作られた PR は、まだ保存が無ければ(Webhook を取りこぼした)変化を
		// 出す。インストールの初回のポーリングは基準線にするので出さない。
		announce := !polledAt.IsZero() && o.CreatedAt.After(polledAt.Add(-pollOverlap))
		body, err := json.Marshal(PollPayload{Observation: o, Reviews: reviews, Checks: checks, Announce: announce})
		if err != nil {
			return fmt.Errorf("encode poll payload: %w", err)
		}
		sum := sha256.Sum256(body)
		d := Delivery{
			ID: fmt.Sprintf("poll:%s:%d:%s", app.Registration, started.Truncate(time.Hour).Unix(), hex.EncodeToString(sum[:])), Event: PollEvent, Registration: app.Registration, Workspace: app.WorkspaceID,
			Payload: body, ReceivedAt: started,
		}
		if _, err := p.repo.InsertDelivery(ctx, d); err != nil {
			return fmt.Errorf("insert poll delivery: %w", err)
		}
	}
	return nil
}
