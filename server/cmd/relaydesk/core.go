package main

import (
	"time"

	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

// core は worker・agent・mcp が共有するサービス(リポジトリ群と、タスク・コメントを扱うサービス)。
type core struct {
	tx           db.Tx
	wsRepo       *db.WorkspaceRepository
	teamRepo     *db.TeamRepository
	statusRepo   *db.StatusRepository
	labelRepo    *db.LabelRepository
	propertyRepo *db.PropertyRepository
	taskRepo     *db.TaskRepository
	ruleRepo     *db.RuleRepository
	outboxRepo   *db.OutboxRepository
	githubRepo   *db.GitHubRepository
	agentRepo    *db.AgentRepository
	agentRunRepo *db.AgentRunRepository
	workspaces   *appworkspace.Service
	projects     *appproject.Service
	tasks        *apptask.Service
	comments     *appcomment.Service
	dispatcher   *appagentrun.Dispatcher
	seeder       *apprule.Seeder
	// GitHub 連携が無効なら nil。
	resolver *appgithub.Service
}

// newCore は worker・agent・mcp が共有するサービスを配線する。SSE の合図は events で出す。gh が nil なら GitHub 連携が
// 無効で、resolver を作らない。mentionRuns が偽なら、タスクとコメントの Service に Dispatcher を渡さない(メンションと返信で
// run を動かさない。server のエージェントが無効なときと同じ)。dispatcher はどちらでも作る(worker の自動修正が使う)。
func newCore(gdb *gorm.DB, events app.Publisher, objects appattachment.Storage, gh *workerGitHub, mentionRuns bool) core {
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
	// フックは server と同じにする(worker と agent が呼ばない操作でも、配線の違いで振る舞いが変わらないように)。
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
	// worker と agent は mentionRuns を真にする(書き込みはルール・エージェントの行為者なので、Dispatcher はメンションから run を
	// 立てない。worker の自動修正の処理はサービスアカウント(人の利用者)として書くが、本文とコメントにエージェントの
	// メンションを書かないので、run は StartAutomation だけで立つ)。mcp は利用者本人として書くので、server と同じく
	// エージェントが有効なときだけ真にする。
	dispatcher := appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
		Repo: agentRunRepo, Agents: agentRepo, Projects: projectRepo, Events: events, Now: time.Now,
	})
	// 型つきの nil の *Dispatcher を interface に入れない(無効なら nil の interface のまま)。
	var mentions agentDispatcher
	if mentionRuns {
		mentions = dispatcher
	}
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Tx: tx, Now: time.Now, Events: events,
		Notifier: notifier, Attachments: attachments, Occurrences: outboxRepo, PullRequests: githubRepo, Agents: mentions,
	})
	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: events, Now: time.Now,
		Notifier: notifier, Occurrences: outboxRepo, PullRequests: githubRepo, Agents: mentions,
	})
	var resolver *appgithub.Service
	if gh != nil {
		// 取り込みとポーリングは App の登録から App と API を引く(Service が AppResolver を満たす)。
		resolver = appgithub.NewService(appgithub.Deps{
			Repo: githubRepo, Apps: gh.Apps, Sealer: gh.Sealer, Scopes: workspaces, Projects: projects, Tasks: tasks, Tx: tx,
			Events: events, Config: appgithub.Settings{WebURL: gh.WebURL, PublicURL: gh.PublicURL}, Now: time.Now,
		})
	}
	return core{
		tx: tx, wsRepo: wsRepo, teamRepo: teamRepo, statusRepo: statusRepo, labelRepo: labelRepo, propertyRepo: propertyRepo,
		taskRepo: taskRepo, ruleRepo: ruleRepo, outboxRepo: outboxRepo, githubRepo: githubRepo, agentRepo: agentRepo,
		agentRunRepo: agentRunRepo,
		workspaces:   workspaces, projects: projects, tasks: tasks, comments: comments, dispatcher: dispatcher, seeder: seeder,
		resolver: resolver,
	}
}
