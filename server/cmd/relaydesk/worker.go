package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	"github.com/kukv/relaydesk/server/internal/app/outbox"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/infra/anthropicapi"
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
	// ingestEvery は GitHub の配信を取り込む間隔。
	ingestEvery = time.Second
	// pollEvery は GitHub のプルリクエストをポーリングする間隔。
	pollEvery = 5 * time.Minute
	// agentRunEvery はエージェントの run を拾う間隔。
	agentRunEvery = time.Second
	// maxAgentRuns は 1 台で同時に動かすエージェントの run の上限。
	maxAgentRuns = 4
	// agentRunWatchEvery は動いている run が中止されていないかを読む間隔。
	agentRunWatchEvery = 5 * time.Second
	// sweepEvery は終わった run の作業場所を片付ける間隔。
	sweepEvery = 5 * time.Minute
	// ciWatchEvery は CI 待ちの run とレビューの流れを見回る間隔。
	ciWatchEvery = 30 * time.Second
	// handleTimeout は 1 つの出来事の処理と、最後の失敗の記録のそれぞれを待つ上限。
	handleTimeout = 30 * time.Second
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
	relay      *outbox.Relay
	leader     *db.Leader
	stream     *eventbus.OccurrenceStream
	// GitHub 連携が無効なら nil(取り込み・コメントの書き込み・ポーリングのループを回さない)。
	ingestor     *appgithub.Ingestor
	commenter    *appgithub.Commenter
	ingestLeader *db.Leader
	poller       *appgithub.Poller
	pollLeader   *db.Leader
	// Anthropic の WIF の設定が無ければ nil(エージェントの run のループを回さない。run は待機のまま残る)。
	agentRuns      *appagentrun.Loop
	agentRunLeader *db.Leader
	// agentTools はエージェントに渡す道具(run のループが無ければ nil)。
	agentTools *appagentrun.Tools
	// 作業場所(SANDBOX_NAMESPACE)が無い・run のループが無ければ nil(作業場所を片付けない)。
	sweeper *appagentrun.Sweeper
	// watcher は CI 待ちの run とレビューの流れを見回るもの(Executor)。run のループがあればいつも入れる(作業場所の設定を
	// 外した後に CI 待ちの run が残っても、見回りが終わらせる)。
	watcher interface {
		WatchCI(context.Context)
		WatchFlows(context.Context)
	}
}

// workerGitHub は worker が GitHub の配信を取り込むための設定(App のクライアントと秘密を封じる箱と URL)。
type workerGitHub struct {
	Apps              appgithub.Apps
	Sealer            appgithub.Sealer
	WebURL, PublicURL string
}

// workerSandbox はエージェントがコードを変える作業場所(run ごとの Pod)と、既定のイメージ。
type workerSandbox struct {
	Sandbox      appagentrun.Sandbox
	DefaultImage string
}

// newWorker は worker を配線する。ルールの変更の SSE の合図は events で出す。gh が nil なら GitHub 連携が無効で、
// 配信を取り込まず、ポーリングもしない。anthropic はエージェントが Anthropic に認証する WIF の設定で、無効なら
// エージェントの run を進めない。有効なのにトークンのファイルのパスが無ければエラー。sb が nil ならエージェントに
// コードの道具を渡さない(タスクとコメントの道具だけ)。sb があるのに GitHub 連携が無効ならエラー。
func newWorker(
	gdb *gorm.DB, events app.Publisher, stream *eventbus.OccurrenceStream, objects appattachment.Storage, gh *workerGitHub,
	anthropic config.AnthropicConfig, sb *workerSandbox,
) (*worker, error) {
	if sb != nil && gh == nil {
		return nil, errors.New("SANDBOX_NAMESPACE を使うには GitHub 連携(PUBLIC_URL と SECRET_ENCRYPTION_KEY)も必要")
	}
	tx := db.Tx{DB: gdb}
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	labelRepo := db.NewLabelRepository(gdb)
	propertyRepo := db.NewPropertyRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	notificationRepo := db.NewNotificationRepository(gdb)
	ruleRepo := db.NewRuleRepository(gdb)
	outboxRepo := db.NewOutboxRepository(gdb)
	// 出来事の写しに入れる、タスクに紐づいたプルリクエストの数を数える(GitHub 連携が無効でも使う)。
	githubRepo := db.NewGitHubRepository(gdb)
	seeder := apprule.NewSeeder(ruleRepo, tx)
	// フックは server と同じにする(worker が呼ばない操作でも、配線の違いで振る舞いが変わらないように)。
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo), seeder},
		[]appworkspace.MemberRemovedHook{
			appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo),
			appnotification.NewMemberRemovalHook(notificationRepo),
		}, time.Now, events)
	agentRepo := db.NewAgentRepository(gdb)
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, agentRepo, tx, events)
	notifier := appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: notificationRepo, Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: events, Now: time.Now,
	})
	attachments := appattachment.NewService(appattachment.Deps{
		Repo: db.NewAttachmentRepository(gdb), Storage: objects, Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx,
		Events: events, Now: time.Now,
	})
	agentRunRepo := db.NewAgentRunRepository(gdb)
	// server と同じに配線する(worker の書き込みはルール・エージェントの行為者なので、Dispatcher は run を立てない)。
	dispatcher := appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
		Repo: agentRunRepo, Agents: agentRepo, Projects: projectRepo, Events: events, Now: time.Now,
	})
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Tx: tx, Now: time.Now, Events: events,
		Notifier: notifier, Attachments: attachments, Occurrences: outboxRepo, PullRequests: githubRepo, Agents: dispatcher,
	})
	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: events, Now: time.Now,
		Notifier: notifier, Occurrences: outboxRepo, PullRequests: githubRepo, Agents: dispatcher,
	})
	var resolver *appgithub.Service
	var ingestor *appgithub.Ingestor
	var commenter *appgithub.Commenter
	var poller *appgithub.Poller
	if gh != nil {
		// 取り込みとポーリングは App の登録から App と API を引く(Service が AppResolver を満たす)。
		resolver = appgithub.NewService(appgithub.Deps{
			Repo: githubRepo, Apps: gh.Apps, Sealer: gh.Sealer, Scopes: workspaces, Projects: projects, Tasks: tasks, Tx: tx,
			Events: events, Config: appgithub.Settings{WebURL: gh.WebURL, PublicURL: gh.PublicURL}, Now: time.Now,
		})
		ingestor = appgithub.NewIngestor(appgithub.IngestDeps{
			Repo: githubRepo, Apps: resolver, Tx: tx, Events: events, Tasks: tasks, Scopes: projects, Locks: wsRepo, Now: time.Now,
			WebURL: gh.WebURL,
		})
		commenter = appgithub.NewCommenter(githubRepo, resolver, gh.PublicURL, time.Now)
		poller = appgithub.NewPoller(githubRepo, resolver, time.Now)
	}
	runsEnabled, err := agentRunsEnabled(anthropic)
	if err != nil {
		return nil, err
	}
	var agentRuns *appagentrun.Loop
	var agentTools *appagentrun.Tools
	var sweeper *appagentrun.Sweeper
	var executor *appagentrun.Executor
	if runsEnabled {
		names := db.NewNameResolver(gdb)
		toolsDeps := appagentrun.ToolsDeps{
			Tasks: tasks, Comments: comments, Statuses: statusRepo, Scopes: workspaces, Names: names,
		}
		// 作業場所の依存は sb があるときだけ入れる(Sandbox が nil の interface のままなら、コードの道具を渡さない)。
		var runSandbox appagentrun.Sandbox
		if sb != nil {
			runSandbox = sb.Sandbox
			toolsDeps.Sandbox = sb.Sandbox
			toolsDeps.GitHub = resolver
			toolsDeps.WorkRepos = appproject.NewWorkRepoService(projects, db.NewWorkRepoRepository(gdb), resolver, tx)
			toolsDeps.Runs = agentRunRepo
			toolsDeps.DefaultImage = sb.DefaultImage
			toolsDeps.TaskKeys = tasks
			toolsDeps.PullRequests = tasks
			toolsDeps.Repos = resolver
			toolsDeps.Tx = tx
			sweeper = appagentrun.NewSweeper(sb.Sandbox, agentRunRepo)
		}
		agentTools = appagentrun.NewTools(toolsDeps)
		execDeps := appagentrun.ExecutorDeps{
			Repo: agentRunRepo, Provider: anthropicapi.New(anthropicapi.Federation{
				TokenFile: anthropic.IdentityTokenFile, RuleID: anthropic.FederationRuleID, OrganizationID: anthropic.OrganizationID,
				ServiceAccountID: anthropic.ServiceAccountID, WorkspaceID: anthropic.WorkspaceID,
			}),
			Tools:  agentTools,
			Agents: agentRepo, Tasks: tasks, Comments: comments, Requesters: tasks, TaskProjects: taskRepo, Names: names, Tx: tx,
			Events: events, Now: time.Now, Sleep: sleep, WatchEvery: agentRunWatchEvery, Sandbox: runSandbox,
		}
		// GitHub 連携が無効なら GitHub を nil の interface のままにする(nil の *Service を入れると、見回りが CI を読めない
		// ものとして扱えずに panic する)。
		if resolver != nil {
			execDeps.GitHub = resolver
		}
		executor = appagentrun.NewExecutor(execDeps)
		agentRuns = appagentrun.NewLoop(executor, maxAgentRuns)
	}
	w := &worker{
		workspaces: workspaces, projects: projects, tasks: tasks,
		seeder: seeder,
		engine: apprule.NewEngine(apprule.EngineDeps{
			Repo: ruleRepo, Tx: tx, Scopes: projects, Tasks: tasks, Comments: comments,
			Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Members: wsRepo, Teams: teamRepo, Now: time.Now,
		}),
		outboxRepo: outboxRepo, ruleRepo: ruleRepo,
		relay:          outbox.NewRelay(outboxRepo, stream, time.Now),
		leader:         db.NewLeader(gdb, db.OutboxLeaderKey),
		stream:         stream,
		ingestor:       ingestor,
		commenter:      commenter,
		ingestLeader:   db.NewLeader(gdb, db.GitHubIngestLeaderKey),
		poller:         poller,
		pollLeader:     db.NewLeader(gdb, db.GitHubPollLeaderKey),
		agentRuns:      agentRuns,
		agentRunLeader: db.NewLeader(gdb, db.AgentRunLeaderKey),
		agentTools:     agentTools,
		sweeper:        sweeper,
	}
	if executor != nil {
		w.watcher = executor
	}
	return w, nil
}

// agentRunsEnabled はエージェントの run を進めるかを返す。WIF の設定(ルール ID と組織 ID)が無ければ進めない。
// あるのにトークンのファイルのパスが無ければ、設定の誤りとしてエラーを返す。
func agentRunsEnabled(cfg config.AnthropicConfig) (bool, error) {
	if !cfg.Enabled() {
		return false, nil
	}
	if cfg.IdentityTokenFile == "" {
		return false, errors.New("エージェントの run には ANTHROPIC_IDENTITY_TOKEN_FILE も必要")
	}
	return true, nil
}

// sleep は d だけ待つ。ctx が先に終われば ctx のエラーを返す。
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// run は既存のワークスペースに既定のルールを入れた後、ctx が終わるまで出来事を受けてルールを実行する。その間、
// ロックを取れた 1 台だけが送信箱の中継と掃除を回す。GitHub 連携が有効なら、別のロックを取れた 1 台だけが配信の
// 取り込みと掃除を回し、さらに別のロックを取れた 1 台だけがポーリングを回す。Anthropic の WIF の設定があれば、さらに
// 別のロックを取れた 1 台だけがエージェントの run を進める。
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
	if w.agentRuns != nil {
		wg.Go(func() {
			w.agentRunLeader.Run(ctx, agentRunEvery, w.agentRunTick())
			w.agentRuns.Wait()
		})
	}
	err := w.stream.Consume(ctx, w.handle)
	cancel()
	wg.Wait()
	return err
}

// agentRunTick は run のロックを持つ間に毎回呼ぶ処理を返す。ロックを取った最初の回と決まった間隔ごとに、run を拾う前に、
// 作業場所があれば終わった run の作業場所を片付け(5 分ごと)、CI 待ちの run とレビューの流れを見回る(30 秒ごと。再開した run と
// 流れが立てた run はその回に拾う)。
// 片付けを先にするのは、返事で再開した run が立て直した作業場所を消さないため(Sweeper.Sweep)。
func (w *worker) agentRunTick() func(ctx context.Context) {
	// Leader はロックを持つ間ずっと同じ ctx を渡すので、ctx が変われば取り直した(新しくリーダーになった)とみなす。
	var leaderCtx context.Context
	var lastSweep, lastWatch time.Time
	return func(ctx context.Context) {
		lead := ctx != leaderCtx
		leaderCtx = ctx
		if w.sweeper != nil && (lead || time.Since(lastSweep) >= sweepEvery) {
			w.sweeper.Sweep(ctx)
			lastSweep = time.Now()
		}
		if lead || time.Since(lastWatch) >= ciWatchEvery {
			w.watcher.WatchCI(ctx)
			w.watcher.WatchFlows(ctx)
			lastWatch = time.Now()
		}
		w.agentRuns.Tick(ctx)
	}
}

// ingest は ctx が終わるまで、GitHub の取り込みのロックを取れた間だけ、1 秒ごとに配信を取り込んでから PR のコメントの
// 依頼を書き、1 時間ごとに受信の箱・CI の行・失効した intent を掃除する。失敗は記録だけして次の回に任せる。
func (w *worker) ingest(ctx context.Context) {
	var lastPurge time.Time
	w.ingestLeader.Run(ctx, ingestEvery, func(ctx context.Context) {
		if _, err := w.ingestor.Drain(ctx); err != nil && ctx.Err() == nil {
			slog.Error("ingest github deliveries", "error", err)
		}
		if _, err := w.commenter.Flush(ctx); err != nil && ctx.Err() == nil {
			slog.Error("write github pull request comments", "error", err)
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

// purge は送信済みの送信箱の行・処理済みの印・実行の記録のうち、残す期間を過ぎたものを消す。失敗は記録だけして次の
// 掃除に任せる。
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
}
