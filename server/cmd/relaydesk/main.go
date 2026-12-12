// relaydesk はタスク管理サーバ。`server` で API と SPA を配信し、`worker` でバックグラウンド処理を担う。
package main

import (
	"context"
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

	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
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
	"github.com/kukv/relaydesk/server/internal/infra/githubapi"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
	"github.com/kukv/relaydesk/server/internal/infra/storage"
	"github.com/kukv/relaydesk/server/web"
)

const usage = "usage: relaydesk <server|worker>\n"

const (
	// eventsPing は SSE の接続を保つためにコメント行を送る間隔。
	eventsPing = 25 * time.Second
	// eventsMaxLifetime は SSE の接続の最長時間。トークンの期限より長く生きないよう server から閉じる(画面は再接続する)。
	eventsMaxLifetime = 15 * time.Minute
)

func main() {
	os.Exit(realMain(os.Args[1:], os.Stderr))
}

func realMain(args []string, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "server" && args[0] != "worker") {
		_, _ = io.WriteString(stderr, usage)
		return 2
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	gin.SetMode(gin.ReleaseMode)

	run := runServer
	if args[0] == "worker" {
		run = runWorker
	}
	if err := runMode(run); err != nil {
		slog.Error("stopped", "mode", args[0], "error", err)
		return 1
	}
	return 0
}

func runMode(run func(context.Context, config.Config) error) error {
	// worker でも AUTH_* を要求する(2 段目以降の worker も利用者を扱うため、モードで設定を分けない)。
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	// プロセス寿命の ctx。JWKS のバックグラウンド更新もこれに従う。
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return run(ctx, cfg)
}

func runServer(ctx context.Context, cfg config.Config) error {
	gdb, err := db.Open(cfg.DatabaseURL)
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
	users := appuser.NewService(userRepo, tx, bootstrapSubjects(cfg.BootstrapAdminSubjects))
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	labelRepo := db.NewLabelRepository(gdb)
	propertyRepo := db.NewPropertyRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	notificationRepo := db.NewNotificationRepository(gdb)
	ruleRepo := db.NewRuleRepository(gdb)
	// 新しいワークスペースには、同じトランザクションで既定のステータスを入れ、その後で既定のルールを入れる。
	// ワークスペースから外れた人は、同じトランザクションでそのワークスペースのチームとプロジェクトの参加者からも外し
	// (プロジェクトのオーナーなら外す操作ごと取り消す)、その人の購読と通知を消す。
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo), apprule.NewSeeder(ruleRepo, tx)},
		[]appworkspace.MemberRemovedHook{
			appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo),
			appnotification.NewMemberRemovalHook(notificationRepo),
		}, time.Now, relay)
	// 削除するチームは、同じトランザクションでプロジェクトの参加チームとタスクの担当者からも外す
	// (ロック順がプロジェクト → タスクなので、この順に呼ぶ)。
	teams := appteam.NewService(teamRepo, workspaces, wsRepo, tx,
		[]appteam.TeamDeletedHook{appproject.NewTeamDeletionHook(projectRepo), apptask.NewTeamDeletionHook(taskRepo)})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, tx, relay)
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
	// タスクを消すと、同じトランザクションで添付の行を消し、コミットの後にオブジェクトを消す。
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Tx: tx, Now: time.Now, Events: relay,
		Notifier: notifier, Attachments: attachments, Occurrences: outboxRepo, PullRequests: githubRepo,
	})
	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: relay, Now: time.Now,
		Notifier: notifier, Occurrences: outboxRepo, PullRequests: githubRepo,
	})
	notifications := appnotification.NewService(appnotification.Deps{
		Repo: notificationRepo, Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: relay, Now: time.Now,
	})

	search := appsearch.NewService(db.NewSearchRepository(gdb), workspaces)
	// GitHub 連携が無効なら API のクライアントを作らない(Service は API を呼ばずに ErrNotFound か enabled: false を返す)。
	var githubAPI appgithub.API
	if cfg.GitHub.Enabled() {
		client, err := githubapi.New(cfg.GitHub, &http.Client{Timeout: 30 * time.Second}, time.Now)
		if err != nil {
			return fmt.Errorf("create github client: %w", err)
		}
		githubAPI = client
	}
	// App ごとの連携が無効なら Apps と Sealer は nil(Service は App の登録・削除を ErrNotFound にする)。
	var (
		githubApps   appgithub.Apps
		githubSealer appgithub.Sealer
	)
	if cfg.GitHub.Integration() {
		box, err := secretbox.New(cfg.GitHub.SecretKey)
		if err != nil {
			return fmt.Errorf("create secret box: %w", err)
		}
		githubSealer = box
		githubApps = githubAppsAdapter{apps: githubapi.NewApps(
			githubapi.Endpoints{APIURL: cfg.GitHub.APIURL, WebURL: cfg.GitHub.WebURL}, &http.Client{Timeout: 30 * time.Second}, time.Now,
		)}
	}
	githubService := appgithub.NewService(appgithub.Deps{
		Repo: githubRepo, API: githubAPI, Apps: githubApps, Sealer: githubSealer,
		Scopes: workspaces, Projects: projects, Tasks: tasks, Tx: tx, Events: relay, Now: time.Now,
		Config: appgithub.Settings{
			Enabled: cfg.GitHub.Enabled(), WebURL: cfg.GitHub.WebURL, Slug: cfg.GitHub.Slug, ClientID: cfg.GitHub.ClientID,
			PublicURL: cfg.GitHub.PublicURL,
		},
	})

	var webhook gin.HandlerFunc
	if cfg.GitHub.Enabled() {
		webhook = httpapi.NewGitHubWebhook(cfg.GitHub.WebhookSecret, githubRepo, time.Now)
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
	errCh := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", srv.Addr)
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

// runWorker は出来事を受けてルールを実行する worker を、シグナルまで動かす。SSE の合図と出来事の両方を
// EVENT_BUS_URL の NATS で運ぶので、つながらない・JetStream が無いときは起動しない。
func runWorker(ctx context.Context, cfg config.Config) error {
	gdb, err := db.Open(cfg.DatabaseURL)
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
	stream, err := eventbus.OpenOccurrenceStream(ctx, cfg.EventBusURL)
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
	githubWebURL := ""
	var githubAPI appgithub.API
	if cfg.GitHub.Enabled() {
		githubWebURL = cfg.GitHub.WebURL
		client, err := githubapi.New(cfg.GitHub, &http.Client{Timeout: 30 * time.Second}, time.Now)
		if err != nil {
			return fmt.Errorf("create github client: %w", err)
		}
		githubAPI = client
	}
	w := newWorker(gdb, events, stream, objects, githubWebURL, githubAPI)
	slog.Info("worker started")
	err = w.run(ctx)
	slog.Info("worker stopped")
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
