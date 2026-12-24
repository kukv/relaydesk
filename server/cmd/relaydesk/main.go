// relaydesk はタスク管理サーバ。`server` で API と SPA を配信し、`worker` でバックグラウンド処理を担い、`agent` でエージェントの
// run を進め、`mcp` で MCP と OAuth の口を外に出す。
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	appoauth "github.com/kukv/relaydesk/server/internal/app/oauth"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	"github.com/kukv/relaydesk/server/internal/app/realtime"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	httpapi "github.com/kukv/relaydesk/server/internal/http"
	"github.com/kukv/relaydesk/server/internal/infra/auth"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/eventbus"
	"github.com/kukv/relaydesk/server/internal/infra/sandbox"
	"github.com/kukv/relaydesk/server/internal/infra/storage"
	"github.com/kukv/relaydesk/server/web"
)

const usage = "usage: relaydesk <server|worker|agent|mcp>\n"

const (
	// eventsPing は SSE の接続を保つためにコメント行を送る間隔。
	eventsPing = 25 * time.Second
	// eventsMaxLifetime は SSE の接続の最長時間。トークンの期限より長く生きないよう server から閉じる(画面は再接続する)。
	eventsMaxLifetime = 15 * time.Minute
)

// DB の接続の上限(1 プロセスあたり)。server・worker・agent・mcp の全 Pod が、同じ Postgres の接続枠(max_connections から
// 予約分と、スーパーユーザー用の枠を引いた数)を分け合う。ローリング更新で増える Pod も含めた合計(最大 12 Pod で 84 本)が、
// ロールが使える枠に収まるよう、どのモードも 7 本にそろえる。上限に達した要求は、空いた接続を待つ。
const (
	// serverMaxOpenConns は server の上限。REST の要求と、SSE の購読ごとの権限の確かめ(realtime.Service.Decide)が使う。
	serverMaxOpenConns = 7
	// workerMaxOpenConns は worker の上限。leader の advisory lock が、ロックを持つ間ずっと専用の接続を占める(送信箱・GitHub の
	// 取り込み・GitHub のポーリングの 3 本まで)ので、残りの 4 本で出来事の処理と掃除を回す。
	workerMaxOpenConns = 7
	// agentMaxOpenConns は agent の上限。leader の advisory lock が 1 本を占める(db.AgentRunLeaderKey)ので、残りの 6 本で run を進める。
	agentMaxOpenConns = 7
)

func main() {
	os.Exit(realMain(os.Args[1:], os.Stderr))
}

func realMain(args []string, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "server" && args[0] != "worker" && args[0] != "agent" && args[0] != "mcp") {
		_, _ = io.WriteString(stderr, usage)
		return 2
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	gin.SetMode(gin.ReleaseMode)

	var err error
	switch args[0] {
	case "worker":
		err = runMode(config.Load, runWorker)
	case "agent":
		err = runMode(config.Load, runAgent)
	case "mcp":
		// mcp モードは鍵・IdP・GitHub・ストレージの設定を読まない(Anthropic はルール ID と組織 ID だけを読む)。
		err = runMode(config.LoadMCP, runMCP)
	default:
		err = runMode(config.Load, runServer)
	}
	if err != nil {
		slog.Error("stopped", "mode", args[0], "error", err)
		return 1
	}
	return 0
}

// runMode は load で設定を読み、シグナルまで run を動かす。worker と agent も server と同じ config.Load で AUTH_* を
// 要求する(worker と agent も利用者を扱うため)。
func runMode[C any](load func(func(string) string) (C, error), run func(context.Context, C) error) error {
	cfg, err := load(os.Getenv)
	if err != nil {
		return err
	}
	// プロセス寿命の ctx。JWKS のバックグラウンド更新もこれに従う。
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return run(ctx, cfg)
}

func runServer(ctx context.Context, cfg config.Config) error {
	gdb, err := db.Open(cfg.DatabaseURL, db.WithMaxOpenConns(serverMaxOpenConns))
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer closeDB(gdb)
	verifier, err := auth.NewVerifier(ctx, cfg.Auth.JWKSURL, cfg.Auth.Issuer, cfg.Auth.Audience)
	if err != nil {
		return fmt.Errorf("create verifier: %w", err)
	}
	userInfo := auth.NewUserInfoClient(cfg.Auth.UserInfoURL, &http.Client{Timeout: 10 * time.Second})
	bus, err := eventbus.Open(cfg.EventBusURL)
	if err != nil {
		return fmt.Errorf("open event bus: %w", err)
	}
	defer closeEventBus(bus)
	broker := realtime.NewBroker()
	relay := eventbus.NewRelay(bus, broker)
	if err := relay.Start(); err != nil {
		return fmt.Errorf("start event relay: %w", err)
	}
	objects, err := storage.NewS3(cfg.Storage)
	if err != nil {
		return fmt.Errorf("create storage: %w", err)
	}
	tx := db.Tx{DB: gdb}
	userRepo := db.NewUserRepository(gdb)
	// MCP のクライアント向けの OAuth の認可サーバ(口は mcp モードが持つ)。server は承認・接続の REST に使う。MCP_URL が
	// 無ければ REST は出さないが、前に作った接続が残っていても利用者の無効化で切れるよう、フックはいつも渡す。
	oauthService := appoauth.NewService(db.NewOAuthRepository(gdb), userRepo, tx, httpapi.MCPResource(cfg.MCP.URL), time.Now, rand.Reader)
	// 利用者を無効にすると、同じトランザクションでその利用者の OAuth の接続をすべて切る。
	users := appuser.NewService(userRepo, tx, bootstrapSubjects(cfg.BootstrapAdminSubjects), oauthService.RevokeAllForUser)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	agentRepo := db.NewAgentRepository(gdb)
	labelRepo := db.NewLabelRepository(gdb)
	propertyRepo := db.NewPropertyRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	notificationRepo := db.NewNotificationRepository(gdb)
	ruleRepo := db.NewRuleRepository(gdb)
	autofixRepo := db.NewAutofixRepository(gdb)
	// エージェントを消すと、同じフックでそのエージェントを選んだ自動修正の設定もオフにする。
	memberRemovedHooks := []appworkspace.MemberRemovedHook{
		appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo),
		appnotification.NewMemberRemovalHook(notificationRepo), appproject.NewAutofixAgentRemovalHook(autofixRepo),
	}
	// 新しいワークスペースには、同じトランザクションで既定のステータスを入れ、その後で既定のルールを入れる。
	// ワークスペースから外れた人は、同じトランザクションでそのワークスペースのチームとプロジェクトの参加者からも外し
	// (プロジェクトのオーナーなら外す操作ごと取り消す)、その人の購読と通知を消す。
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo), apprule.NewSeeder(ruleRepo, tx)},
		memberRemovedHooks, time.Now, relay)
	// 削除するチームは、同じトランザクションでプロジェクトの参加チームとタスクの担当者からも外す
	// (ロック順がプロジェクト → タスクなので、この順に呼ぶ)。
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx,
		[]appteam.TeamDeletedHook{appproject.NewTeamDeletionHook(projectRepo), apptask.NewTeamDeletionHook(taskRepo)})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, agentRepo, tx, relay)
	statuses := appstatus.NewService(statusRepo, workspaces, wsRepo, tx)
	labels := applabel.NewService(labelRepo, workspaces, wsRepo, tx)
	properties := appproperty.NewService(propertyRepo, workspaces, wsRepo, projects, projectRepo, tx, relay)
	rules := apprule.NewService(apprule.Deps{
		Repo: ruleRepo, Scopes: workspaces, Locks: wsRepo, Projects: projects, Statuses: statusRepo, Labels: labelRepo,
		Properties: propertyRepo, Members: wsRepo, Teams: teamRepo, Tx: tx,
	})
	// タスクとコメントの変更は、同じトランザクションで通知を作る。
	notifier := appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: notificationRepo, Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: relay, Now: time.Now,
	})
	attachments := appattachment.NewService(appattachment.Deps{
		Repo: db.NewAttachmentRepository(gdb), Storage: objects, Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx,
		Events: relay, Now: time.Now,
	})
	// タスクとコメントの出来事は、変更と同じトランザクションで送信箱に書く(後で JetStream へ中継する)。
	outboxRepo := db.NewOutboxRepository(gdb)
	// 出来事の写しに入れる、タスクに紐づいたプルリクエストの数を数える(GitHub 連携が無効でも使う)。
	githubRepo := db.NewGitHubRepository(gdb)
	// タスクの本文とコメントでエージェントをメンションすると、同じトランザクションで run を立てる。エージェントが無効なら立てない。
	agentRunRepo := db.NewAgentRunRepository(gdb)
	dispatcher := mentionDispatcher(cfg.Anthropic, appagentrun.DispatcherDeps{Repo: agentRunRepo, Agents: agentRepo, Projects: projectRepo, Events: relay, Now: time.Now})
	workRepoRepo := db.NewWorkRepoRepository(gdb)
	// Issue の取り込みは、作業するリポジトリの Issue を GitHub の Service で読む(GitHub の Service を作った後で入れる)。
	issues := &issueReader{}
	// タスクを消すと、同じトランザクションで添付の行を消し、コミットの後にオブジェクトを消す。
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Tx: tx, Now: time.Now, Events: relay,
		Notifier: notifier, Attachments: attachments, Occurrences: outboxRepo, PullRequests: githubRepo, Agents: dispatcher,
		WorkRepos: workRepoRepo, Issues: issues,
	})
	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: relay, Now: time.Now,
		Notifier: notifier, Occurrences: outboxRepo, PullRequests: githubRepo, Agents: dispatcher,
	})
	notifications := appnotification.NewService(appnotification.Deps{
		Repo: notificationRepo, Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: relay, Now: time.Now,
	})

	search := appsearch.NewService(db.NewSearchRepository(gdb), workspaces)
	// GitHub 連携が無効なら Apps と Sealer は nil(Service は enabled: false か ErrNotFound を返す)。
	githubApps, githubSealer, err := githubIntegration(cfg.GitHub)
	if err != nil {
		return err
	}
	githubService := appgithub.NewService(appgithub.Deps{
		Repo: githubRepo, Apps: githubApps, Sealer: githubSealer,
		Scopes: workspaces, Projects: projects, Tasks: tasks, Tx: tx, Events: relay, Now: time.Now,
		Config: appgithub.Settings{WebURL: cfg.GitHub.WebURL, PublicURL: cfg.GitHub.PublicURL},
	})
	issues.svc = githubService

	// 作業するリポジトリの登録は、GitHub の App で見えるリポジトリから選ぶ(トランザクションの外で GitHub を読む)。
	// 登録を消すと、同じトランザクションでその登録を指す自動修正の設定をオフにする。
	workRepos := appproject.NewWorkRepoService(projects, workRepoRepo, githubService, tx, appproject.NewAutofixWorkRepoDeletionHook(autofixRepo))
	// プロジェクトの自動修正の設定。オンにするとワークスペースのサービスアカウントを用意して参加者に足す。
	autofix := appproject.NewAutofixService(projects, autofixRepo, workRepoRepo, workspaces, agentRepo, tx)

	// エージェントを消すと、同じトランザクションでフックの後にそのエージェントの実行中の run を中止にする。
	agentService := newAgentService(cfg.Anthropic, appagent.Deps{
		Agents: agentRepo, Workspaces: wsRepo, Scoper: workspaces, Tx: tx, Hooks: memberRemovedHooks,
		Runs: agentRunRepo, Tasks: taskRepo, Events: relay, Now: time.Now,
	})

	// タスクのエージェントの run の一覧・中止・子タスクの提案の承認と、トークンの上限の設定、自動レビューの設定と流れ。
	agentRuns := appagentrun.NewService(appagentrun.ServiceDeps{
		Repo: agentRunRepo, Scopes: workspaces, Projects: projects, Tasks: taskRepo, Subtasks: tasks, Comments: comments,
		Tx: tx, Events: relay, Now: time.Now, Agents: agentRepo, ReviewerApps: githubService, Locks: wsRepo,
	})

	// GitHub 連携が無効なら Webhook の経路を登録しない(404)。
	var webhook gin.HandlerFunc
	if cfg.GitHub.Integration() {
		webhook = httpapi.NewGitHubWebhook(githubService, githubRepo, time.Now)
	}

	// MCP_URL が無ければ承認・接続の REST を 404 にする。型なしの nil を渡す。
	var oauthApps httpapi.OAuthManager
	var mcpEndpoint string
	if cfg.MCPEnabled() {
		oauthApps = oauthService
		mcpEndpoint = httpapi.MCPResource(cfg.MCP.URL)
	}

	router := httpapi.NewRouter(httpapi.RouterDeps{
		API: httpapi.NewHandler(httpapi.HandlerDeps{
			Profiles:      userInfo,
			Users:         users,
			Admins:        users,
			Workspaces:    workspaces,
			Teams:         teams,
			Statuses:      statuses,
			Labels:        labels,
			Projects:      projects,
			Properties:    properties,
			Tasks:         tasks,
			Comments:      comments,
			Notifications: notifications,
			Attachments:   attachments,
			Search:        search,
			Rules:         rules,
			GitHub:        githubService,
			Agents:        agentService,
			AgentRuns:     agentRuns,
			WorkRepos:     workRepos,
			Autofix:       autofix,
			OAuth:         oauthApps,
		}),
		Auth:          httpapi.Authenticate(verifier, users),
		Events:        httpapi.NewEventsHandler(realtime.NewService(broker, workspaces, projects), eventsPing, eventsMaxLifetime),
		GitHubWebhook: webhook,
		SPA:           web.FS(),
		PublicConfig: httpapi.PublicConfig{
			Issuer:                cfg.Auth.Issuer,
			ClientID:              cfg.Auth.ClientID,
			RedirectURI:           cfg.Auth.RedirectURI,
			PostLogoutRedirectURI: cfg.Auth.PostLogoutRedirectURI,
			Scope:                 cfg.Auth.Scope(),
			MCPURL:                mcpEndpoint,
		},
	})

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: router, ReadHeaderTimeout: 10 * time.Second}
	// SSE の接続が Shutdown を待たせないよう、Shutdown の始めにイベントの購読を全部閉じる。
	srv.RegisterOnShutdown(func() {
		if err := relay.Stop(); err != nil {
			slog.Error("stop event relay", "error", err)
		}
		broker.Shutdown()
	})
	return serveHTTP(ctx, srv, "mode", "server")
}

// serveHTTP は srv をシグナル(ctx の取り消し)まで動かし、取り消されたら 10 秒まで待って止める。attrs は起動のログに
// 足す属性。Shutdown のときに走らせたいもの(RegisterOnShutdown)は、呼ぶ前に登録しておく。
func serveHTTP(ctx context.Context, srv *http.Server, attrs ...any) error {
	errCh := make(chan error, 1)
	go func() {
		slog.Info("listening", append([]any{"addr", srv.Addr}, attrs...)...)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

// newWorkerGitHub は worker と agent に渡す GitHub 連携の部品を作る。連携が無効なら nil を返す(newWorker と newAgent は
// gh が nil のとき連携を無効として扱う)。
func newWorkerGitHub(cfg config.GitHubConfig) (*workerGitHub, error) {
	apps, sealer, err := githubIntegration(cfg)
	if err != nil {
		return nil, err
	}
	if apps == nil {
		return nil, nil
	}
	return &workerGitHub{Apps: apps, Sealer: sealer, WebURL: cfg.WebURL, PublicURL: cfg.PublicURL}, nil
}

// runWorker は出来事を受けてルールを実行する worker を、シグナルまで動かす。SSE の合図と出来事の両方を
// EVENT_BUS_URL の NATS で運ぶので、つながらない・JetStream が無いときは起動しない。
func runWorker(ctx context.Context, cfg config.Config) error {
	gdb, err := db.Open(cfg.DatabaseURL, db.WithMaxOpenConns(workerMaxOpenConns))
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer closeDB(gdb)
	bus, err := eventbus.Open(cfg.EventBusURL)
	if err != nil {
		slog.Error("worker には EVENT_BUS_URL の NATS(JetStream を有効にしたもの)が要る", "error", err)
		return fmt.Errorf("open event bus: %w", err)
	}
	defer closeEventBus(bus)
	stream, err := eventbus.OpenOccurrenceStream(ctx, cfg.EventBusURL, eventbus.WithReplicas(cfg.EventBusStreamReplicas))
	if err != nil {
		slog.Error("worker には EVENT_BUS_URL の NATS(JetStream を有効にしたもの)が要る", "error", err)
		return fmt.Errorf("open occurrence stream: %w", err)
	}
	defer closeOccurrenceStream(stream)
	objects, err := storage.NewS3(cfg.Storage)
	if err != nil {
		return fmt.Errorf("create storage: %w", err)
	}
	// SSE の合図は送るだけで、手元に購読は無い(Start しない)。
	events := eventbus.NewRelay(bus, nil)
	// GitHub 連携が無効なら配信を取り込まない(Webhook も受けないので、受信の箱は空のまま)。
	gh, err := newWorkerGitHub(cfg.GitHub)
	if err != nil {
		return err
	}
	w := newWorker(gdb, events, stream, objects, gh)
	slog.Info("worker started")
	err = w.run(ctx)
	slog.Info("worker stopped")
	return err
}

// runAgent はエージェントの run を進める agent を、シグナルまで動かす。SSE の合図を EVENT_BUS_URL の NATS で運ぶので、
// つながらないときは起動しない。Anthropic の WIF の設定が無ければ起動しない。
func runAgent(ctx context.Context, cfg config.Config) error {
	gdb, err := db.Open(cfg.DatabaseURL, db.WithMaxOpenConns(agentMaxOpenConns))
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer closeDB(gdb)
	bus, err := eventbus.Open(cfg.EventBusURL)
	if err != nil {
		return fmt.Errorf("open event bus: %w", err)
	}
	defer closeEventBus(bus)
	objects, err := storage.NewS3(cfg.Storage)
	if err != nil {
		return fmt.Errorf("create storage: %w", err)
	}
	// SSE の合図は送るだけで、手元に購読は無い(Start しない)。
	events := eventbus.NewRelay(bus, nil)
	gh, err := newWorkerGitHub(cfg.GitHub)
	if err != nil {
		return err
	}
	// SANDBOX_NAMESPACE が無ければ、エージェントにコードの道具を渡さない。
	var sb *workerSandbox
	if cfg.Sandbox.Enabled() {
		k8s, err := sandbox.NewInCluster(cfg.Sandbox.Namespace)
		if err != nil {
			return err
		}
		sb = &workerSandbox{Sandbox: k8s, DefaultImage: cfg.Sandbox.DefaultImage, MaxPods: cfg.Sandbox.MaxPods}
	}
	a, err := newAgent(gdb, events, objects, gh, cfg.Anthropic, sb)
	if err != nil {
		return err
	}
	slog.Info("agent started")
	err = a.run(ctx)
	slog.Info("agent stopped")
	return err
}

// bootstrapSubjects は設定の subject を値オブジェクトにする。不正なものは捨てて記録する。
func bootstrapSubjects(raw []string) []user.AuthSubject {
	out := make([]user.AuthSubject, 0, len(raw))
	for _, r := range raw {
		sub, err := user.NewAuthSubject(r)
		if err != nil {
			slog.Warn("ignoring invalid bootstrap admin subject", "error", err)
			continue
		}
		out = append(out, sub)
	}
	return out
}

// closeEventBus はメッセージ基盤への接続を、未送信分を送り切ってから閉じる。
func closeEventBus(bus eventbus.Conn) {
	if err := bus.Close(); err != nil {
		slog.Error("close event bus", "error", err)
	}
}

// closeOccurrenceStream は出来事の stream への接続を閉じる。
func closeOccurrenceStream(s *eventbus.OccurrenceStream) {
	if err := s.Close(); err != nil {
		slog.Error("close occurrence stream", "error", err)
	}
}

// closeDB は接続プールを閉じる。
func closeDB(gdb *gorm.DB) {
	sqlDB, err := gdb.DB()
	if err != nil {
		slog.Error("get sql db", "error", err)
		return
	}
	if err := sqlDB.Close(); err != nil {
		slog.Error("close db", "error", err)
	}
}
