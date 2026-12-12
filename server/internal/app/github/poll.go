package appgithub

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// pollOverlap は前回のポーリングの時刻からさかのぼって取り直す幅(更新の時刻のずれと取りこぼしの余裕)。
const pollOverlap = 10 * time.Minute

// Poller は Webhook の予備として、プロジェクトに紐づいたリポジトリのプルリクエストを GitHub の API から取り直し、
// `poll` の配信として受信の箱に書く。プルリクエストの行は変えない(取り込みの 1 本の列が処理する)。
type Poller struct {
	repo Repository
	api  API
	now  func() time.Time
}

func NewPoller(repo Repository, api API, now func() time.Time) *Poller {
	return &Poller{repo: repo, api: api, now: now}
}

// Poll はリポジトリごとに 1 ページ目を読み、前回のポーリング − 10 分より後に更新したプルリクエスト(前回が無ければ
// すべて)を、レビューと head の SHA の CI つきで配信にする。前回 − 10 分より後に作られたものには Announce を立てる。API はトランザクションの外で呼ぶ。1 つのリポジトリの
// 失敗は記録して(polled_at は進めずに)次へ進む。
func (p *Poller) Poll(ctx context.Context) error {
	repos, err := p.repo.PolledRepositories(ctx)
	if err != nil {
		return fmt.Errorf("list polled repositories: %w", err)
	}
	for _, r := range repos {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// 読んでいる間の更新を次回に拾えるよう、polled_at はポーリングを始めた時刻にする。
		started := p.now()
		if err := p.pollRepository(ctx, r, started); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Error("poll github repository", "repository", r.Repository.FullName, "error", err)
			continue
		}
		if err := p.repo.MarkPolled(ctx, r.Repository.ID, started); err != nil {
			return fmt.Errorf("mark repository polled: %w", err)
		}
	}
	return nil
}

func (p *Poller) pollRepository(ctx context.Context, r PolledRepository, started time.Time) error {
	installation := int64(r.Repository.Installation)
	recent, err := p.api.RecentPullRequests(ctx, installation, r.Repository)
	if err != nil {
		return fmt.Errorf("recent pull requests: %w", err)
	}
	for _, o := range recent {
		if !r.PolledAt.IsZero() && !o.UpdatedAt.After(r.PolledAt.Add(-pollOverlap)) {
			continue
		}
		o.Repository = r.Repository.ID
		reviews, err := p.api.Reviews(ctx, installation, r.Repository, o.Number)
		if err != nil {
			return fmt.Errorf("reviews of #%d: %w", o.Number, err)
		}
		var checks []github.CheckObservation
		if o.HeadSHA != "" {
			if checks, err = p.api.Checks(ctx, installation, r.Repository, o.HeadSHA); err != nil {
				return fmt.Errorf("checks of #%d: %w", o.Number, err)
			}
		}
		// 前回のポーリングがあり、その − 10 分より後に作られた PR は、まだ保存が無ければ(Webhook を取りこぼした)変化を
		// 出す。リポジトリの初回のポーリングは基準線にするので出さない。
		announce := !r.PolledAt.IsZero() && o.CreatedAt.After(r.PolledAt.Add(-pollOverlap))
		body, err := json.Marshal(PollPayload{Observation: o, Reviews: reviews, Checks: checks, Announce: announce})
		if err != nil {
			return fmt.Errorf("encode poll payload: %w", err)
		}
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("new delivery id: %w", err)
		}
		// App の登録は Task 7 でインストールから入れる。取り込みはポーリングの配信の登録を見ない。
		d := Delivery{ID: "poll:" + id.String(), Event: PollEvent, Workspace: r.Repository.WorkspaceID, Payload: body, ReceivedAt: started}
		if _, err := p.repo.InsertDelivery(ctx, d); err != nil {
			return fmt.Errorf("insert poll delivery: %w", err)
		}
	}
	return nil
}
