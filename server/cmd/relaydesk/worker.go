package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app"
	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	appautofix "github.com/kukv/relaydesk/server/internal/app/autofix"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/outbox"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/eventbus"
)

const (
	// relayEvery は送信箱を JetStream へ中継する間隔。
	relayEvery = 500 * time.Millisecond
	// purgeEvery は送信箱・処理済みの印・実行の記録を掃除する間隔。
	purgeEvery = time.Hour
	// 掃除で残す期間。
	sentOutboxRetention = 7 * 24 * time.Hour
	processedRetention  = 7 * 24 * time.Hour
	ruleRunRetention    = 30 * 24 * time.Hour
	// oauthDeadConnectionRetention は、使えるトークンもコードも無い接続を、接続して(最後に使って)から残す期間。
	// 過ぎたら接続中のアプリの一覧から消す。
	oauthDeadConnectionRetention = 24 * time.Hour
	// oauthUnusedClientRetention は、接続も申請も無いクライアントを残す期間。
	oauthUnusedClientRetention = 24 * time.Hour
	// ingestEvery は GitHub の配信を取り込む間隔。
	ingestEvery = time.Second
	// pollEvery は GitHub のプルリクエストをポーリングする間隔。
	pollEvery = 5 * time.Minute
	// handleTimeout は 1 つの出来事の処理と、最後の失敗の記録のそれぞれを待つ上限。処理の間は全ワークスペースの後ろの
	// 出来事が待つので短くする。ルールが当てる数の上限(rule.MaxEffectsPerOccurrence)まで当てても、購読者 500 人で
	// 6 秒以内(実測)。通知は購読者の数だけ増えるので、さらに多ければ延びる。
	handleTimeout = 10 * time.Second
)

// worker は出来事を受けてルールを実行し、送信箱の中継と掃除を回す。
type worker struct {
	workspaces *appworkspace.Service
	projects   *appproject.Service
	tasks      *apptask.Service
	seeder     *apprule.Seeder
	engine     *apprule.Engine
	outboxRepo *db.OutboxRepository
	ruleRepo   *db.RuleRepository
	oauthRepo  *db.OAuthRepository
	relay      *outbox.Relay
	leader     *db.Leader
	stream     *eventbus.OccurrenceStream
	// GitHub 連携が無効なら nil(取り込み・コメントの書き込み・ポーリングのループを回さない)。
	ingestor     *appgithub.Ingestor
	commenter    *appgithub.Commenter
	autofix      *appautofix.AutofixProcessor
	ingestLeader *db.Leader
	poller       *appgithub.Poller
	pollLeader   *db.Leader
}

// workerGitHub は worker が GitHub の配信を取り込み、agent がエージェントの道具と見回りで GitHub を使うための設定(App の
// クライアントと秘密を封じる箱と URL)。
type workerGitHub struct {
	Apps              appgithub.Apps
	Sealer            appgithub.Sealer
	WebURL, PublicURL string
}

// newWorker は worker を配線する。ルールの変更の SSE の合図は events で出す。gh が nil なら GitHub 連携が無効で、
// 配信を取り込まず、ポーリングもしない。
func newWorker(
	gdb *gorm.DB, events app.Publisher, stream *eventbus.OccurrenceStream, objects appattachment.Storage, gh *workerGitHub,
) *worker {
	c := newCore(gdb, events, objects, gh, true)
	var ingestor *appgithub.Ingestor
	var commenter *appgithub.Commenter
	var processor *appautofix.AutofixProcessor
	var poller *appgithub.Poller
	if gh != nil {
		// キーの無い Renovate の PR を保存するかと、自動修正の依頼を積むかは、プロジェクトの自動修正の設定で決める。
		autofix := appproject.NewAutofixService(c.projects, db.NewAutofixRepository(gdb), db.NewWorkRepoRepository(gdb), c.workspaces, c.agentRepo, c.tx)
		ingestor = appgithub.NewIngestor(appgithub.IngestDeps{
			Repo: c.githubRepo, Apps: c.resolver, Tx: c.tx, Events: events, Tasks: c.tasks, Scopes: c.projects, Locks: c.wsRepo,
			Autofix: autofix, KeyLinks: appproject.NewWorkRepoService(c.projects, db.NewWorkRepoRepository(gdb), c.resolver, c.tx),
			Now: time.Now, WebURL: gh.WebURL,
		})
		commenter = appgithub.NewCommenter(c.githubRepo, c.resolver, gh.PublicURL, time.Now)
		// 積まれた自動修正の依頼を処理し、サービスアカウントとしてタスク・紐づけ・run を作る。
		processor = appautofix.NewAutofixProcessor(appautofix.AutofixDeps{
			Requests: c.githubRepo, Targets: autofix, GitHub: c.resolver, Tasks: c.tasks,
			Statuses: appstatus.NewService(c.statusRepo, c.workspaces, c.wsRepo, c.tx), Comments: c.comments,
			Runs: c.dispatcher, RunState: c.agentRunRepo, Tx: c.tx, Now: time.Now,
		})
		poller = appgithub.NewPoller(c.githubRepo, c.resolver, autofix, time.Now)
	}
	return &worker{
		workspaces: c.workspaces, projects: c.projects, tasks: c.tasks,
		seeder: c.seeder,
		engine: apprule.NewEngine(apprule.EngineDeps{
			Repo: c.ruleRepo, Tx: c.tx, Scopes: c.projects, Tasks: c.tasks, Comments: c.comments,
			Statuses: c.statusRepo, Labels: c.labelRepo, Properties: c.propertyRepo, Members: c.wsRepo, Teams: c.teamRepo, Now: time.Now,
		}),
		outboxRepo: c.outboxRepo, ruleRepo: c.ruleRepo, oauthRepo: db.NewOAuthRepository(gdb),
		relay:        outbox.NewRelay(c.outboxRepo, stream, time.Now),
		leader:       db.NewLeader(gdb, db.OutboxLeaderKey),
		stream:       stream,
		ingestor:     ingestor,
		commenter:    commenter,
		autofix:      processor,
		ingestLeader: db.NewLeader(gdb, db.GitHubIngestLeaderKey),
		poller:       poller,
		pollLeader:   db.NewLeader(gdb, db.GitHubPollLeaderKey),
	}
}

// run は既存のワークスペースに既定のルールを入れた後、ctx が終わるまで出来事を受けてルールを実行する。その間、
// ロックを取れた 1 台だけが送信箱の中継と掃除を回す。GitHub 連携が有効なら、別のロックを取れた 1 台だけが配信の
// 取り込みと掃除を回し、さらに別のロックを取れた 1 台だけがポーリングを回す。
func (w *worker) run(ctx context.Context) error {
	if err := w.seeder.Backfill(ctx); err != nil {
		return fmt.Errorf("backfill default rules: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var lastPurge time.Time
	wg.Go(func() {
		w.leader.Run(ctx, relayEvery, func(ctx context.Context) {
			if _, err := w.relay.Flush(ctx); err != nil && ctx.Err() == nil {
				slog.Error("relay outbox", "error", err)
			}
			if time.Since(lastPurge) >= purgeEvery {
				w.purge(ctx)
				lastPurge = time.Now()
			}
		})
	})
	if w.ingestor != nil {
		wg.Go(func() { w.ingest(ctx) })
	}
	if w.poller != nil {
		wg.Go(func() { w.poll(ctx) })
	}
	err := w.stream.Consume(ctx, w.handle)
	cancel()
	wg.Wait()
	return err
}

// ingest は ctx が終わるまで、GitHub の取り込みのロックを取れた間だけ、1 秒ごとに配信を取り込んでから PR のコメントの
// 依頼を書き、自動修正の依頼を処理し、1 時間ごとに受信の箱・CI の行・失効した intent を掃除する。失敗は記録だけして次の回に任せる。
func (w *worker) ingest(ctx context.Context) {
	var lastPurge time.Time
	w.ingestLeader.Run(ctx, ingestEvery, func(ctx context.Context) {
		if _, err := w.ingestor.Drain(ctx); err != nil && ctx.Err() == nil {
			slog.Error("ingest github deliveries", "error", err)
		}
		if _, err := w.commenter.Flush(ctx); err != nil && ctx.Err() == nil {
			slog.Error("write github pull request comments", "error", err)
		}
		if err := w.autofix.Flush(ctx); err != nil && ctx.Err() == nil {
			slog.Error("process automation requests", "error", err)
		}
		if time.Since(lastPurge) >= purgeEvery {
			if err := w.ingestor.Purge(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Error("purge github deliveries", "error", err)
			}
			lastPurge = time.Now()
		}
	})
}

// poll は ctx が終わるまで、GitHub のポーリングのロックを取れた間だけ、5 分ごとにプルリクエストを取り直して配信にする。
// 失敗は記録だけして次の回に任せる。
func (w *worker) poll(ctx context.Context) {
	w.pollLeader.Run(ctx, pollEvery, func(ctx context.Context) {
		if err := w.poller.Poll(ctx); err != nil && ctx.Err() == nil {
			slog.Error("poll github", "error", err)
		}
	})
}

// handle は届いた出来事 1 件でルールを実行する。読めない出来事は届け直しても読めないので、記録して捨てる(Ack)。
// 最後の配信でも失敗したら、当たるルールに failed を記録して捨てる。停止の合図を受けても処理中の出来事は終える
// (途中で止めると、届け直しの回数を 1 回無駄にする)。
func (w *worker) handle(ctx context.Context, d eventbus.Delivery) error {
	o, err := db.DecodeOccurrence(d.Payload)
	if err != nil {
		slog.Error("drop undecodable occurrence", "error", err)
		return nil
	}
	base := context.WithoutCancel(ctx)
	hctx, cancel := context.WithTimeout(base, handleTimeout)
	defer cancel()
	herr := w.engine.Handle(hctx, o)
	if herr == nil {
		return nil
	}
	if !d.Final {
		slog.Warn("retry occurrence", "occurrence", o.ID.String(), "attempt", d.Attempt, "error", herr)
		return herr
	}
	slog.Error("give up occurrence", "occurrence", o.ID.String(), "attempt", d.Attempt, "error", herr)
	// Handle が上限の時間で失敗したときにも記録できるよう、別の上限で呼ぶ。
	fctx, cancelFail := context.WithTimeout(base, handleTimeout)
	defer cancelFail()
	if err := w.engine.Fail(fctx, o, herr); err != nil {
		// Consume は最後の配信の失敗を記録せずに捨てる(Term)ので、ここで残す。
		slog.Error("record failed occurrence", "occurrence", o.ID.String(), "error", err)
		return fmt.Errorf("record failed occurrence %s: %w", o.ID, err)
	}
	return nil
}

// purge は送信済みの送信箱の行・処理済みの印・実行の記録のうち、残す期間を過ぎたものと、OAuth の使えなくなった
// 申請・コード・トークン・接続と使われていないクライアントを消す。失敗は記録だけして次の掃除に任せる。
func (w *worker) purge(ctx context.Context) {
	now := time.Now()
	if _, err := w.outboxRepo.PurgeSent(ctx, now.Add(-sentOutboxRetention)); err != nil {
		slog.Error("purge outbox", "error", err)
	}
	if _, err := w.ruleRepo.PurgeProcessed(ctx, now.Add(-processedRetention)); err != nil {
		slog.Error("purge processed occurrences", "error", err)
	}
	if _, err := w.ruleRepo.PurgeRuns(ctx, now.Add(-ruleRunRetention)); err != nil {
		slog.Error("purge rule runs", "error", err)
	}
	if err := w.oauthRepo.PurgeStale(ctx, now, now.Add(-oauthDeadConnectionRetention),
		now.Add(-oauthUnusedClientRetention)); err != nil {
		slog.Error("purge oauth", "error", err)
	}
}
