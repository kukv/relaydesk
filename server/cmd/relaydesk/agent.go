package main

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/infra/anthropicapi"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

const (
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
)

// workerSandbox はエージェントがコードを変える作業場所(run ごとの Pod)と、既定のイメージと、Pod の枠(クラスタ全体)。
type workerSandbox struct {
	Sandbox      appagentrun.Sandbox
	DefaultImage string
	MaxPods      int
}

// agent はロックを取れた 1 台だけで、エージェントの run を進める。
type agent struct {
	runs   *appagentrun.Loop
	leader *db.Leader
	// tools はエージェントに渡す道具。
	tools *appagentrun.Tools
	// 作業場所(SANDBOX_NAMESPACE)が無ければ nil(作業場所を片付けない)。
	sweeper *appagentrun.Sweeper
	// watcher は CI 待ちの run とレビューの流れを見回るもの(Executor)。いつも入れる(作業場所の設定を外した後に
	// CI 待ちの run が残っても、見回りが終わらせる)。
	watcher interface {
		WatchCI(context.Context)
		WatchFlows(context.Context)
	}
}

// newAgent は agent を配線する。run の変化の SSE の合図は events で出す。anthropic はエージェントが Anthropic に
// 認証する WIF の設定で、無効ならエラー。有効なのにトークンのファイルのパスが無くてもエラー。gh が nil なら GitHub
// 連携が無効。sb が nil ならエージェントにコードの道具を渡さない(タスクとコメントの道具だけ)。sb があるのに GitHub
// 連携が無効ならエラー。
func newAgent(
	gdb *gorm.DB, events app.Publisher, objects appattachment.Storage, gh *workerGitHub,
	anthropic config.AnthropicConfig, sb *workerSandbox,
) (*agent, error) {
	runsEnabled, err := agentRunsEnabled(anthropic)
	if err != nil {
		return nil, err
	}
	if !runsEnabled {
		return nil, errors.New("agent には ANTHROPIC_FEDERATION_RULE_ID と ANTHROPIC_ORGANIZATION_ID が要る")
	}
	if sb != nil && gh == nil {
		return nil, errors.New("SANDBOX_NAMESPACE を使うには GitHub 連携(PUBLIC_URL と SECRET_ENCRYPTION_KEY)も必要")
	}
	c := newCore(gdb, events, objects, gh, true)
	names := db.NewNameResolver(gdb)
	toolsDeps := appagentrun.ToolsDeps{
		Tasks: c.tasks, Comments: c.comments, Statuses: c.statusRepo, Scopes: c.workspaces, Names: names,
	}
	// 作業場所の依存は sb があるときだけ入れる(Sandbox が nil の interface のままなら、コードの道具を渡さない)。
	var runSandbox appagentrun.Sandbox
	var sweeper *appagentrun.Sweeper
	// 作業場所が無ければ Pod を立てないので、Pod の枠は 1 台で同時に動かす数と同じにする(待機の run を絞らない)。
	maxPods := maxAgentRuns
	if sb != nil {
		runSandbox = sb.Sandbox
		maxPods = sb.MaxPods
		toolsDeps.Sandbox = sb.Sandbox
		toolsDeps.GitHub = c.resolver
		// agent の道具は登録を読む・つなぎ直すだけで DeleteWorkRepository に届かないので、削除のフック
		// (AutofixWorkRepoDeletionHook)を渡さない。削除を呼ぶようにするなら main.go と同じくフックを渡す。
		toolsDeps.WorkRepos = appproject.NewWorkRepoService(c.projects, db.NewWorkRepoRepository(gdb), c.resolver, c.tx)
		toolsDeps.Runs = c.agentRunRepo
		toolsDeps.DefaultImage = sb.DefaultImage
		toolsDeps.TaskKeys = c.tasks
		toolsDeps.PullRequests = c.tasks
		toolsDeps.Repos = c.resolver
		toolsDeps.Tx = c.tx
		sweeper = appagentrun.NewSweeper(sb.Sandbox, c.agentRunRepo)
	}
	tools := appagentrun.NewTools(toolsDeps)
	provider := anthropicapi.New(anthropicapi.Federation{
		TokenFile: anthropic.IdentityTokenFile, RuleID: anthropic.FederationRuleID, OrganizationID: anthropic.OrganizationID,
		ServiceAccountID: anthropic.ServiceAccountID, WorkspaceID: anthropic.WorkspaceID,
	})
	executor := appagentrun.NewExecutor(executorDeps(gdb, c, events, provider, tools, runSandbox))
	return &agent{
		runs:    appagentrun.NewLoop(executor, maxAgentRuns, maxPods),
		leader:  db.NewLeader(gdb, db.AgentRunLeaderKey),
		tools:   tools,
		sweeper: sweeper,
		watcher: executor,
	}, nil
}

// executorDeps は Executor の依存を配線する。provider は LLM、tools はエージェントの道具、sb は run の作業場所(nil なら
// 作業場所を片付けない)。
func executorDeps(gdb *gorm.DB, c core, events app.Publisher, provider appagentrun.Provider, tools appagentrun.ToolRunner, sb appagentrun.Sandbox) appagentrun.ExecutorDeps {
	// 自動化の run を 1 手ごとに止めるかと、終えるときに人に戻す連絡先を、プロジェクトの自動修正の設定から読む。
	autofix := appproject.NewAutofixService(c.projects, db.NewAutofixRepository(gdb), db.NewWorkRepoRepository(gdb), c.workspaces, c.agentRepo, c.tx)
	deps := appagentrun.ExecutorDeps{
		Repo: c.agentRunRepo, Provider: provider, Tools: tools,
		Agents: c.agentRepo, Tasks: c.tasks, Comments: c.comments, Requesters: c.tasks, Users: db.NewUserRepository(gdb), TaskProjects: c.taskRepo, Names: db.NewNameResolver(gdb),
		Tx: c.tx, Events: events, Now: time.Now, Sleep: sleep, WatchEvery: agentRunWatchEvery, Sandbox: sb, Autofix: autofix,
	}
	// GitHub 連携が無効なら GitHub を nil の interface のままにする(nil の *Service を入れると、見回りが CI を読めない
	// ものとして扱えずに panic する)。
	if c.resolver != nil {
		deps.GitHub = c.resolver
	}
	return deps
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

// run は ctx が終わるまで、run のロックを取れた間だけエージェントの run を進め、動いている run が終わるのを待つ。
func (a *agent) run(ctx context.Context) error {
	a.leader.Run(ctx, agentRunEvery, a.tick())
	a.runs.Wait()
	return nil
}

// tick は run のロックを持つ間に毎回呼ぶ処理を返す。ロックを取った最初の回と決まった間隔ごとに、run を拾う前に、
// 作業場所があれば終わった run の作業場所を片付け(5 分ごと)、CI 待ちの run とレビューの流れを見回る(30 秒ごと。再開した run と
// 流れが立てた run はその回に拾う)。
// 片付けを先にするのは、返事で再開した run が立て直した作業場所を消さないため(Sweeper.Sweep)。
func (a *agent) tick() func(ctx context.Context) {
	// Leader はロックを持つ間ずっと同じ ctx を渡すので、ctx が変われば取り直した(新しくリーダーになった)とみなす。
	var leaderCtx context.Context
	var lastSweep, lastWatch time.Time
	return func(ctx context.Context) {
		lead := ctx != leaderCtx
		leaderCtx = ctx
		if a.sweeper != nil && (lead || time.Since(lastSweep) >= sweepEvery) {
			a.sweeper.Sweep(ctx)
			lastSweep = time.Now()
		}
		if lead || time.Since(lastWatch) >= ciWatchEvery {
			a.watcher.WatchCI(ctx)
			a.watcher.WatchFlows(ctx)
			lastWatch = time.Now()
		}
		a.runs.Tick(ctx)
	}
}
