package appagentrun_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app"
	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// scripted はフェイクの Provider が 1 回の呼び出しで返すもの。before は呼び出しの初めに呼ぶ。wait なら ctx が終わるまで
// 待って、reply の使用量だけを ctx のエラーと一緒に返す。
type scripted struct {
	reply  appagentrun.Reply
	err    error
	before func()
	wait   bool
}

// fakeProvider は決めた順に Reply かエラーを返し、受けた Call を記録する。
type fakeProvider struct {
	mu     sync.Mutex
	script []scripted
	calls  []appagentrun.Call
}

func (p *fakeProvider) Next(ctx context.Context, c appagentrun.Call) (appagentrun.Reply, error) {
	p.mu.Lock()
	p.calls = append(p.calls, c)
	if len(p.script) == 0 {
		p.mu.Unlock()
		return appagentrun.Reply{}, fmt.Errorf("%w: script exhausted", appagentrun.ErrRejected)
	}
	s := p.script[0]
	p.script = p.script[1:]
	p.mu.Unlock()
	if s.before != nil {
		s.before()
	}
	if s.wait {
		<-ctx.Done()
		return appagentrun.Reply{Usage: s.reply.Usage}, ctx.Err()
	}
	return s.reply, s.err
}

func (p *fakeProvider) UserTurn(texts []string, results []appagentrun.ToolOutput) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"role": "user", "texts": texts, "results": results})
}

// MaxOutputTokens は本物の Provider と同じ出力の上限を返す(見積りを本番と同じにするため)。
func (p *fakeProvider) MaxOutputTokens() int64 { return 64_000 }

// CompactionTrigger は本物の Provider と同じ compaction の閾値を返す。
func (p *fakeProvider) CompactionTrigger() int64 { return 150_000 }

func (p *fakeProvider) Calls() []appagentrun.Call {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

// hookedTools は本物の道具を動かし、成功したら after を呼ぶ(after は実行のトランザクションの ctx を受ける)。
type hookedTools struct {
	*appagentrun.Tools
	after func(ctx context.Context, call appagentrun.ToolCall)
}

func (h hookedTools) Run(ctx context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
	res, err := h.Tools.Run(ctx, r, call)
	if err == nil && h.after != nil {
		h.after(ctx, call)
	}
	return res, err
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type sleeper struct {
	mu    sync.Mutex
	slept []time.Duration
}

func (s *sleeper) Sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.slept = append(s.slept, d)
	s.mu.Unlock()
	return ctx.Err()
}

func (s *sleeper) Slept() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.slept)
}

// execEnv は owner(管理者)と依頼者 alice(member)のワークスペースと、エージェント a。
type execEnv struct {
	gdb        *gorm.DB
	tx         db.Tx
	workspaces *appworkspace.Service
	projects   *appproject.Service
	tasks      *apptask.Service
	comments   *appcomment.Service
	statuses   *db.StatusRepository
	runs       *db.AgentRunRepository
	tools      *appagentrun.Tools
	events     *apptest.Recorder
	agentRepo  *db.AgentRepository
	names      *db.NameResolver
	owner      user.User
	alice      user.User
	ws         workspace.ID
	agent      agent.Agent
	clock      *clock
	sleeper    *sleeper
	// replyTasks と replyComments は、本物の Dispatcher(合図は events、時計は clock)をつないだ tasks と comments。
	replyTasks    *apptask.Service
	replyComments *appcomment.Service
	dispatcher    *countingDispatcher
	// sandbox は executor に渡す作業場所(nil なら渡さない)。
	sandbox appagentrun.Sandbox
	// github は executor に渡す GitHub の API(nil なら渡さない。CI 待ちの見回りが CI を読む)。
	github appagentrun.GitHubAPIs
	// poster は executor に渡すコメントの書き手(nil なら comments)。
	poster appagentrun.Poster
	// autofix はプロジェクトの自動修正の設定(executor が自動化の run を止める・人に戻すのに読む)。
	autofix *appproject.AutofixService
	// settings は executor に渡す自動修正の設定の読み手(nil なら autofix)。
	settings appagentrun.AutofixSettings
	// starter は executor に渡すタスクの側の操作(nil なら tasks)。
	starter appagentrun.Starter
	// repo は executor に渡す run の永続化(nil なら runs)。
	repo appagentrun.Repository
	// triggers は seedTrigger が足した run(runCount に数えない)。
	triggers []uuid.UUID
}

func newExecEnv(t *testing.T) *execEnv {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	agentRepo := db.NewAgentRepository(gdb)
	runs := db.NewAgentRunRepository(gdb)
	tx := db.Tx{DB: gdb}
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, agentRepo, tx, &apptest.Recorder{})
	notifier := appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: db.NewNotificationRepository(gdb), Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: &apptest.Recorder{}, Now: time.Now,
	})
	taskDeps := apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: db.NewLabelRepository(gdb), Properties: db.NewPropertyRepository(gdb),
		Tx: tx, Now: time.Now, Events: &apptest.Recorder{}, Notifier: notifier, Attachments: attachmenttest.NoopCleaner{},
		Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
	}
	tasks := apptask.NewService(taskDeps)
	commentDeps := appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx,
		Events: &apptest.Recorder{}, Notifier: notifier, Now: time.Now, Occurrences: db.NewOutboxRepository(gdb), PullRequests: db.NewGitHubRepository(gdb),
	}
	comments := appcomment.NewService(commentDeps)
	agents := appagent.NewService(appagent.Deps{
		Agents: agentRepo, Workspaces: wsRepo, Scoper: workspaces, Enabled: true, Tx: tx, Runs: runs, Events: &apptest.Recorder{}, Now: time.Now,
	})

	e := &execEnv{
		gdb: gdb, tx: tx, workspaces: workspaces, projects: projects, tasks: tasks, comments: comments, statuses: statusRepo, runs: runs,
		tools: appagentrun.NewTools(appagentrun.ToolsDeps{
			Tasks: tasks, Comments: comments, Statuses: statusRepo, Scopes: workspaces, Names: db.NewNameResolver(gdb),
		}),
		owner:   saveExecUser(t, userRepo, "owner"),
		alice:   saveExecUser(t, userRepo, "alice"),
		clock:   &clock{now: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)},
		sleeper: &sleeper{},
		events:  &apptest.Recorder{},
	}
	e.dispatcher = &countingDispatcher{Dispatcher: appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
		Repo: runs, Agents: agentRepo, Projects: projectRepo, Events: e.events, Now: e.clock.Now,
	})}
	taskDeps.Agents, commentDeps.Agents = e.dispatcher, e.dispatcher
	e.replyTasks, e.replyComments = apptask.NewService(taskDeps), appcomment.NewService(commentDeps)
	wn, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, e.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: e.alice.ID.Principal(), DisplayName: e.alice.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	if e.agent, err = agents.Create(ctx, e.owner.ID, ws.ID, appagent.CreateInput{Name: "coder", DisplayName: "Coder"}); err != nil {
		t.Fatal(err)
	}
	e.agentRepo = agentRepo
	e.names = db.NewNameResolver(gdb)
	e.autofix = appproject.NewAutofixService(projects, db.NewAutofixRepository(gdb), db.NewWorkRepoRepository(gdb), workspaces, agentRepo, tx)
	return e
}

func saveExecUser(t *testing.T, repo *db.UserRepository, name string) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n}).GrantSystemAdmin()
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

// newTask は owner が可視性 vis のプロジェクトとタスクを作る。
func (e *execEnv) newTask(t *testing.T, key string, vis project.Visibility) task.Task {
	t.Helper()
	ctx := context.Background()
	k, _ := project.NewKey(key)
	pn, _ := project.NewName(key)
	v, err := e.projects.Create(ctx, e.owner.ID, e.ws, k, pn, project.Description{}, calendar.Period{}, vis)
	if err != nil {
		t.Fatal(err)
	}
	title, _ := task.NewTitle("バグを直す")
	tv, err := e.tasks.Create(ctx, e.owner.ID, e.ws, v.Project.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return tv.Task
}

// queue は alice の依頼で tk に run を立てる(上限は limit)。
func (e *execEnv) queue(t *testing.T, tk task.Task, limit agentrun.TokenLimit) agentrun.ID {
	t.Helper()
	return e.queueWith(t, tk, limit, agentrun.Override{})
}

// queueWith は上書き o を付けて queue する。
func (e *execEnv) queueWith(t *testing.T, tk task.Task, limit agentrun.TokenLimit, o agentrun.Override) agentrun.ID {
	t.Helper()
	var id agentrun.ID
	err := e.tx.InTx(context.Background(), func(ctx context.Context) error {
		var err error
		id, _, err = e.runs.CreateOrAppend(ctx, agentrun.New(tk, e.agent, e.alice.ID, limit, o),
			"<@agent:"+uuid.UUID(e.agent.ID).String()+"> 直してください", e.alice.ID, agentrun.SourceComment)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// appendInput は別のトランザクションで run に依頼を足す。
func (e *execEnv) appendInput(t *testing.T, tk task.Task, body string) agentrun.ID {
	t.Helper()
	var id agentrun.ID
	err := e.tx.InTx(context.Background(), func(ctx context.Context) error {
		var err error
		id, _, err = e.runs.CreateOrAppend(ctx, agentrun.New(tk, e.agent, e.alice.ID, agentrun.DefaultTokenLimit(), agentrun.Override{}), body, e.alice.ID, agentrun.SourceComment)
		return err
	})
	if err != nil {
		t.Error(err)
	}
	return id
}

// cancelRun は別のトランザクションで run を canceled_by_user にする。
func (e *execEnv) cancelRun(t *testing.T, id agentrun.ID) {
	t.Helper()
	err := e.tx.InTx(context.Background(), func(ctx context.Context) error {
		r, err := e.runs.FindForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if r, err = r.End(agentrun.ReasonCanceledByUser, time.Now()); err != nil {
			return err
		}
		return e.runs.Save(ctx, r)
	})
	if err != nil {
		t.Error(err)
	}
}

func (e *execEnv) executor(p appagentrun.Provider, tools appagentrun.ToolRunner) *appagentrun.Executor {
	var poster appagentrun.Poster = e.comments
	if e.poster != nil {
		poster = e.poster
	}
	var settings appagentrun.AutofixSettings = e.autofix
	if e.settings != nil {
		settings = e.settings
	}
	var starter appagentrun.Starter = e.tasks
	if e.starter != nil {
		starter = e.starter
	}
	var repo appagentrun.Repository = e.runs
	if e.repo != nil {
		repo = e.repo
	}
	return appagentrun.NewExecutor(appagentrun.ExecutorDeps{
		Repo: repo, Provider: p, Tools: tools, Agents: e.agentRepo, Tasks: starter, Comments: poster,
		Requesters: e.tasks, Users: db.NewUserRepository(e.gdb), TaskProjects: db.NewTaskRepository(e.gdb), Names: e.names, Tx: e.tx, Events: e.events,
		Now: e.clock.Now, Sleep: e.sleeper.Sleep,
		WatchEvery: 20 * time.Millisecond, Sandbox: e.sandbox, GitHub: e.github, Autofix: settings,
	})
}

// setBudget はワークスペースの月の予算を n にし、今月(時計の月)の使用量を used にする。
func (e *execEnv) setBudget(t *testing.T, n, used int64) {
	t.Helper()
	ctx := context.Background()
	b, err := agentrun.NewMonthlyTokenBudget(n)
	if err != nil {
		t.Fatal(err)
	}
	set := agentrun.DefaultSettings()
	set.MonthlyTokenBudget = b
	if err := e.runs.SaveSettings(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleAdmin), set); err != nil {
		t.Fatal(err)
	}
	if err := e.runs.AddMonthlyUsage(ctx, e.ws, agentrun.UsageMonth(e.clock.Now()), agentrun.Usage{Input: used}); err != nil {
		t.Fatal(err)
	}
}

func (e *execEnv) monthlyUsage(t *testing.T) int64 {
	t.Helper()
	n, err := e.runs.MonthlyUsage(context.Background(), e.ws, agentrun.UsageMonth(e.clock.Now()))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// demote は alice を viewer にする(viewer は API では割り当てられないので、メンバーの行を直接変える)。
func (e *execEnv) demote(t *testing.T) {
	t.Helper()
	err := e.gdb.Table("workspace_members").Where("workspace_id = ? AND principal_id = ?", uuid.UUID(e.ws), uuid.UUID(e.alice.ID)).
		Update("role", string(access.RoleViewer)).Error
	if err != nil {
		t.Error(err)
	}
}

// runEvents は run の変化の合図の宛先のプロジェクトを出した順に返す。
func (e *execEnv) runEvents() []project.ID {
	var out []project.ID
	for _, ev := range e.events.Events() {
		if rc, ok := ev.(app.AgentRunChanged); ok {
			out = append(out, rc.ProjectID)
		}
	}
	return out
}

func (e *execEnv) run(t *testing.T, id agentrun.ID) agentrun.Run {
	t.Helper()
	r, err := e.runs.Find(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *execEnv) steps(t *testing.T, id agentrun.ID) []agentrun.Step {
	t.Helper()
	s, err := e.runs.Steps(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// agentComments はタスク tk のエージェントのコメントの本文を作成順に返す。
func (e *execEnv) agentComments(t *testing.T, tk task.Task) []string {
	t.Helper()
	recsPage, err := e.comments.List(context.Background(), e.owner.ID, e.ws, tk.ID, appcomment.PageRequest{})
	recs := recsPage.Items
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, c := range recs {
		if c.Comment.Author == e.agent.Principal() {
			out = append(out, c.Comment.Body.String())
		}
	}
	return out
}

func (e *execEnv) mentionAlice() string {
	return "<@user:" + uuid.UUID(e.alice.ID).String() + "> "
}

var replyUsage = agentrun.Usage{Input: 100, CacheRead: 50, Output: 10}

func message(n int) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"role":"assistant","content":[{"type":"text","text":"m%d"}]}`, n))
}

func toolUse(n int, calls ...appagentrun.ToolCall) appagentrun.Reply {
	return appagentrun.Reply{Message: message(n), Stop: appagentrun.StopToolUse, ToolCalls: calls, Usage: replyUsage}
}

func endTurn(n int, text string) appagentrun.Reply {
	return appagentrun.Reply{Message: message(n), Stop: appagentrun.StopEndTurn, Text: text, Usage: replyUsage}
}

func readTask(id string) appagentrun.ToolCall {
	return appagentrun.ToolCall{ID: id, Name: "read_task", Input: json.RawMessage(`{}`)}
}

func postComment(id, body string) appagentrun.ToolCall {
	in, _ := json.Marshal(map[string]string{"body": body})
	return appagentrun.ToolCall{ID: id, Name: "post_comment", Input: in}
}

func jsonEqual(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("unmarshal %s: %v", a, err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("unmarshal %s: %v", b, err)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}

func kinds(steps []agentrun.Step) []agentrun.StepKind {
	out := make([]agentrun.StepKind, 0, len(steps))
	for _, s := range steps {
		out = append(out, s.Kind)
	}
	return out
}

func TestExecutor_CompletesWithComment(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, readTask("tu1"))},
		{reply: toolUse(2, postComment("tu2", "途中のコメント"))},
		{reply: endTurn(3, "直しました")},
	}}

	if err := e.executor(p, e.tools).Run(ctx, id); err != nil {
		t.Fatal(err)
	}

	r := e.run(t, id)
	if !r.State.IsCompleted() || !r.EndReason.IsCompleted() || r.StartedAt.IsZero() || r.EndedAt.IsZero() {
		t.Errorf("run = %+v, want completed", r)
	}
	if want := (agentrun.Usage{Input: 300, CacheRead: 150, Output: 30}); r.Usage != want {
		t.Errorf("usage = %+v, want %+v", r.Usage, want)
	}
	want := []agentrun.StepKind{agentrun.StepPrompt, agentrun.StepAssistant, agentrun.StepToolResults, agentrun.StepAssistant, agentrun.StepToolResults, agentrun.StepAssistant}
	if got := kinds(e.steps(t, id)); !slices.Equal(got, want) {
		t.Errorf("steps = %v, want %v", got, want)
	}
	if got, want := e.agentComments(t, tk), []string{"途中のコメント", e.mentionAlice() + "直しました"}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	v, err := e.tasks.Get(ctx, e.owner.ID, e.ws, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	me := task.Assignee{Kind: task.AssigneeAgent, ID: uuid.UUID(e.agent.ID)}
	if !slices.Contains(v.Task.Assignees, me) {
		t.Errorf("assignees = %v, want the agent", v.Task.Assignees)
	}
	scope, err := e.workspaces.Scope(ctx, e.owner.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	set, err := e.statuses.LoadSet(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if st, ok := set.Find(v.Task.StatusID); !ok || !st.Category.IsInProgress() {
		t.Errorf("status = %+v, want in_progress", st)
	}

	calls := p.Calls()
	if len(calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(calls))
	}
	c := calls[0]
	if c.Model != e.agent.Model || c.System == "" || len(c.Tools) != 5 || len(c.Messages) != 1 {
		t.Errorf("first call = %+v", c)
	}
	// 作業場所の無い agent では、指示文もコードの道具の無い文にする。
	if c.System != appagentrun.SystemPrompt(e.agent, agentrun.Run{Mode: agentrun.ModeEdit}, false) {
		t.Errorf("system = %q, want the prompt without code tools", c.System)
	}
	if !strings.Contains(string(c.Messages[0]), "直してください") || !strings.Contains(string(c.Messages[0]), "@Coder") {
		t.Errorf("prompt = %s, want the request with the mention rendered", c.Messages[0])
	}
	if len(calls[2].Messages) != 5 || !jsonEqual(t, calls[2].Messages[3], message(2)) {
		t.Errorf("third call messages = %d, want 5 with the second reply", len(calls[2].Messages))
	}
}

// 道具の結果を保存した直後に止まった agent を、別の Executor が続けても、済んだ道具は動かし直さない。
func TestExecutor_ResumeDoesNotRepeatTools(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p1 := &fakeProvider{script: []scripted{{reply: toolUse(1, postComment("tu1", "途中のコメント"))}}}
	tools := hookedTools{Tools: e.tools, after: func(txCtx context.Context, _ appagentrun.ToolCall) {
		app.AfterCommit(txCtx, cancel) // 結果を保存したトランザクションのコミットの直後に止める
	}}
	if err := e.executor(p1, tools).Run(ctx, id); !errors.Is(err, context.Canceled) {
		t.Fatalf("first run err = %v, want context.Canceled", err)
	}
	if r := e.run(t, id); !r.State.IsRunning() {
		t.Fatalf("state after the stop = %s, want running", r.State)
	}
	if got, _ := e.runs.ToolResults(context.Background(), id, 1); len(got) != 1 {
		t.Fatalf("tool results after the stop = %d, want 1 (stopped right after saving it)", len(got))
	}

	p2 := &fakeProvider{script: []scripted{{reply: endTurn(2, "直しました")}}}
	if err := e.executor(p2, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got, want := e.agentComments(t, tk), []string{"途中のコメント", e.mentionAlice() + "直しました"}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	first, second := p1.Calls(), p2.Calls()
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("calls = %d, %d, want 1, 1", len(first), len(second))
	}
	m := second[0].Messages
	if len(m) != 3 || !jsonEqual(t, m[0], first[0].Messages[0]) || !jsonEqual(t, m[1], message(1)) {
		t.Errorf("second messages = %d, want the first messages, the first reply and the tool results", len(m))
	}
	if !strings.Contains(string(m[2]), "tu1") {
		t.Errorf("tool results = %s, want tu1", m[2])
	}
	if r := e.run(t, id); !r.State.IsCompleted() || r.Usage != replyUsage.Add(replyUsage) {
		t.Errorf("run = %+v, want completed with 2 replies of usage", r)
	}
}

// 終わりの応答の前に届いた追加の依頼は、run を終えずにモデルへ渡す。
func TestExecutor_PendingInputAtEnd(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{
		{reply: endTurn(1, "一つ目を終えました"), before: func() {
			if got := e.appendInput(t, tk, "追加でテストも書いてください"); got != id {
				t.Errorf("appended to %v, want %v", got, id)
			}
		}},
		{reply: endTurn(2, "テストも書きました")},
	}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	calls := p.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	last := calls[1].Messages[len(calls[1].Messages)-1]
	if !strings.Contains(string(last), "追加でテストも書いてください") {
		t.Errorf("last message = %s, want the additional request", last)
	}
	if got, want := e.agentComments(t, tk), []string{e.mentionAlice() + "テストも書きました"}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

func TestExecutor_TokenLimit(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	limit, err := agentrun.NewTokenLimit(100_000)
	if err != nil {
		t.Fatal(err)
	}
	id := e.queue(t, tk, limit)
	big := toolUse(1, readTask("tu1"))
	big.Usage = agentrun.Usage{Input: 120_000}
	p := &fakeProvider{script: []scripted{{reply: big}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, id)
	if !r.State.IsFailed() || r.EndReason != agentrun.ReasonTokenLimit || r.Usage.Input != 120_000 {
		t.Errorf("run = %+v, want failed by token_limit", r)
	}
	want := []string{e.mentionAlice() + "トークンの上限(100000)に達したので、作業を止めました。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if got, _ := e.runs.ToolResults(context.Background(), id, 1); len(got) != 0 {
		t.Errorf("tool results = %v, want none after the limit", got)
	}
}

// 次の呼び出しの見積り(直前の応答の使用量 + 出力の上限 64,000)を足すと上限を超えるなら、使用量が上限より少なくても
// 呼ばずに token_limit で終える。
func TestExecutor_TokenLimitByEstimate(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	limit, err := agentrun.NewTokenLimit(200_000)
	if err != nil {
		t.Fatal(err)
	}
	id := e.queue(t, tk, limit)
	first := toolUse(1, readTask("tu1"))
	first.Usage = agentrun.Usage{Input: 70_000} // 70,000 + (70,000 + 64,000) > 200,000
	p := &fakeProvider{script: []scripted{{reply: first}, {reply: endTurn(2, "直しました")}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, id)
	if !r.State.IsFailed() || r.EndReason != agentrun.ReasonTokenLimit || r.Usage.Weighted() >= limit.Int64() {
		t.Errorf("run = %+v, want failed by token_limit below the limit", r)
	}
	if n := len(p.Calls()); n != 1 {
		t.Errorf("calls = %d, want 1", n)
	}
	want := []string{e.mentionAlice() + "トークンの上限(200000)に達したので、作業を止めました。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// compaction の直後は、応答の使用量(compaction の反復を含む)ではなく文脈(最後の message の反復)で次を見積もる。
// 182,000 + (182,000 + 64,000) は上限を超えるが、182,000 + (2,000 + 64,000) は超えないので続ける。
func TestExecutor_EstimateUsesContextAfterCompaction(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	limit, err := agentrun.NewTokenLimit(400_000)
	if err != nil {
		t.Fatal(err)
	}
	id := e.queue(t, tk, limit)
	first := toolUse(1, readTask("tu1"))
	first.Usage = agentrun.Usage{Input: 182_000}
	first.Context = agentrun.Usage{Input: 2_000}
	p := &fakeProvider{script: []scripted{{reply: first}, {reply: endTurn(2, "直しました")}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("run = %+v, want completed", r)
	}
	if n := len(p.Calls()); n != 2 {
		t.Errorf("calls = %d, want 2", n)
	}
	steps, err := e.runs.Steps(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if steps[1].Context != first.Context || steps[1].Usage != first.Usage {
		t.Errorf("assistant step = %+v, want the reply's usage and context", steps[1])
	}
}

// 次の呼び出しで文脈が compaction の閾値に達しうるなら、compaction の反復がキャッシュ無しで読む入力も見積りに足す。
// 文脈の Weighted は 11,000 で、11,000 + (11,000 + 64,000) は上限の 100,000 に届かないが、compaction の 101,000 を
// 足すと超えるので、呼ばずに token_limit で終える。
func TestExecutor_EstimateIncludesCompaction(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	limit, err := agentrun.NewTokenLimit(100_000)
	if err != nil {
		t.Fatal(err)
	}
	id := e.queue(t, tk, limit)
	first := toolUse(1, readTask("tu1"))
	first.Usage = agentrun.Usage{Input: 1_000, CacheRead: 100_000}
	first.Context = first.Usage
	p := &fakeProvider{script: []scripted{{reply: first}, {reply: endTurn(2, "直しました")}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonTokenLimit {
		t.Errorf("run = %+v, want failed by token_limit", r)
	}
	if n := len(p.Calls()); n != 1 {
		t.Errorf("calls = %d, want 1", n)
	}
}

// codeTools は道具の定義に push_branch を足す(作業場所のある agent の代わり)。
type codeTools struct {
	*appagentrun.Tools
}

func (c codeTools) Specs() []appagentrun.ToolSpec {
	return append(c.Tools.Specs(), appagentrun.ToolSpec{Name: "push_branch", InputSchema: map[string]any{"type": "object"}})
}

// 道具に push_branch があれば、指示文はコードの道具のある文にする。
func TestExecutor_SystemPromptWithCodeTools(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました")}}}

	if err := e.executor(p, codeTools{Tools: e.tools}).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	calls := p.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if calls[0].System != appagentrun.SystemPrompt(e.agent, agentrun.Run{Mode: agentrun.ModeEdit}, true) {
		t.Errorf("system = %q, want the prompt with code tools", calls[0].System)
	}
}

// 今月の使用量に最初の呼び出しの見積り(出力の上限)を足すと予算を超えるなら、始めずに budget_exhausted で終える。
func TestExecutor_BudgetExhaustedAtStart(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.setBudget(t, 1_000_000, 950_000)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonBudgetExhausted {
		t.Errorf("run = %+v, want failed by budget_exhausted", r)
	}
	want := []string{e.mentionAlice() + "ワークスペースの今月のトークンの予算(1000000)を使い切ったため、作業を止めました。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
	if got := e.steps(t, id); len(got) != 0 {
		t.Errorf("steps = %d, want 0", len(got))
	}
	v, err := e.tasks.Get(context.Background(), e.owner.ID, e.ws, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(v.Task.Assignees, task.Assignee{Kind: task.AssigneeAgent, ID: uuid.UUID(e.agent.ID)}) {
		t.Error("the agent should not be assigned to a run that did not start")
	}
}

// 呼び出しの使用量は今月の使用量にも足し、次の呼び出しの前に予算を超えるなら budget_exhausted で終える。
func TestExecutor_BudgetExhaustedMidRun(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.setBudget(t, 1_000_000, 800_000)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	first := toolUse(1, readTask("tu1"))
	first.Usage = agentrun.Usage{Input: 100_000} // 900,000 + (100,000 + 64,000) > 1,000,000
	p := &fakeProvider{script: []scripted{{reply: first}, {reply: endTurn(2, "直しました")}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonBudgetExhausted {
		t.Errorf("run = %+v, want failed by budget_exhausted", r)
	}
	if n := len(p.Calls()); n != 1 {
		t.Errorf("calls = %d, want 1", n)
	}
	if got := e.monthlyUsage(t); got != 900_000 {
		t.Errorf("monthly usage = %d, want 900000", got)
	}
}

func TestExecutor_TimeLimit(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, readTask("tu1")), before: func() { e.clock.Advance(2 * time.Hour) }}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, id)
	if !r.State.IsFailed() || r.EndReason != agentrun.ReasonTimeLimit {
		t.Errorf("run = %+v, want failed by time_limit", r)
	}
	want := []string{e.mentionAlice() + "時間の上限(2 時間)に達したので、作業を止めました。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// Anthropic への認証に失敗した(トークンの交換を断られた・トークンのファイルを読めない)なら auth_failed で失敗し、
// タスクに WIF の設定を確かめるよう頼むコメントを 1 件書く。
func TestExecutor_Unauthorized(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{err: fmt.Errorf("%w: anthropic: token exchange rejected", appagentrun.ErrUnauthorized)}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, id)
	if !r.State.IsFailed() || r.EndReason != agentrun.ReasonAuthFailed {
		t.Errorf("run = %+v, want failed by auth_failed", r)
	}
	want := []string{e.mentionAlice() + "Anthropic への認証に失敗したため、作業できませんでした。relaydesk の運用者に、Workload Identity Federation の設定を確かめるよう頼んでください。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if calls := p.Calls(); len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if !strings.Contains(logs.String(), id.String()) {
		t.Errorf("logs = %q, want the run id", logs.String())
	}
}

func TestExecutor_TransientThenSuccess(t *testing.T) {
	transient := fmt.Errorf("%w: anthropic: status 529", appagentrun.ErrTransient)

	t.Run("recovers", func(t *testing.T) {
		e := newExecEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		id := e.queue(t, tk, agentrun.DefaultTokenLimit())
		p := &fakeProvider{script: []scripted{{err: transient}, {err: transient}, {reply: endTurn(1, "直しました")}}}
		if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if got, want := e.sleeper.Slept(), []time.Duration{10 * time.Second, 30 * time.Second}; !slices.Equal(got, want) {
			t.Errorf("slept = %v, want %v", got, want)
		}
		if r := e.run(t, id); !r.State.IsCompleted() || r.Usage != replyUsage {
			t.Errorf("run = %+v, want completed with 1 reply of usage", r)
		}
	})

	t.Run("gives up", func(t *testing.T) {
		e := newExecEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		id := e.queue(t, tk, agentrun.DefaultTokenLimit())
		script := make([]scripted, 7)
		for i := range script {
			script[i] = scripted{err: transient}
		}
		p := &fakeProvider{script: script}
		if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		want := []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second, 300 * time.Second}
		if got := e.sleeper.Slept(); !slices.Equal(got, want) {
			t.Errorf("slept = %v, want %v", got, want)
		}
		if n := len(p.Calls()); n != 6 {
			t.Errorf("calls = %d, want 6 (1 + 5 retries)", n)
		}
		if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonProviderError {
			t.Errorf("run = %+v, want failed by provider_error", r)
		}
		want2 := []string{e.mentionAlice() + "モデルの API の呼び出しが続けて失敗したため、作業を止めました。"}
		if got := e.agentComments(t, tk); !slices.Equal(got, want2) {
			t.Errorf("comments = %q, want %q", got, want2)
		}
	})
}

func TestExecutor_Refusal(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	refused := endTurn(1, "")
	refused.Stop, refused.RefusalCategory = appagentrun.StopRefusal, "cyber"
	p := &fakeProvider{script: []scripted{{reply: refused}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, id)
	if !r.State.IsFailed() || r.EndReason != agentrun.ReasonRefusal || r.Usage != replyUsage {
		t.Errorf("run = %+v, want failed by refusal with the usage", r)
	}
	want := []string{e.mentionAlice() + "モデルがこの依頼への応答を断ったため、作業を止めました(分類: cyber)。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// 1 つの応答の 2 つの道具の間で中止されたら、2 つ目は動かさない(巻き戻る)。
func TestExecutor_CancelBetweenTools(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, postComment("tu1", "1 つ目"), postComment("tu2", "2 つ目"))}}}
	tools := hookedTools{Tools: e.tools, after: func(txCtx context.Context, call appagentrun.ToolCall) {
		if call.ID == "tu1" {
			app.AfterCommit(txCtx, func() { e.cancelRun(t, id) })
		}
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got, want := e.agentComments(t, tk), []string{"1 つ目"}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if r := e.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonCanceledByUser {
		t.Errorf("run = %+v, want canceled by the user", r)
	}
	if got, _ := e.runs.ToolResults(context.Background(), id, 1); len(got) != 1 {
		t.Errorf("tool results = %d, want 1", len(got))
	}
}

// LLM の呼び出しの間に中止されたら、watcher が呼び出しを取り消し、手も run の使用量も記録しない(月の使用量には足す)。
func TestExecutor_CancelDuringCall(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{wait: true, before: func() { e.cancelRun(t, id) }}}}

	done := make(chan error, 1)
	go func() { done <- e.executor(p, e.tools).Run(context.Background(), id) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call was not canceled")
	}
	r := e.run(t, id)
	if !r.State.IsCanceled() || r.Usage != (agentrun.Usage{}) {
		t.Errorf("run = %+v, want canceled with no usage", r)
	}
	if got := e.agentComments(t, tk); len(got) != 0 {
		t.Errorf("comments = %q, want none", got)
	}
	if got := kinds(e.steps(t, id)); !slices.Equal(got, []agentrun.StepKind{agentrun.StepPrompt}) {
		t.Errorf("steps = %v, want only the prompt", got)
	}
}

// 呼び出しの途中で中止を繰り返しても、それまでの使用量は今月の使用量に足し、予算に達した後の run は始めずに
// budget_exhausted で終える(中止で予算をすり抜けられない)。
func TestExecutor_CanceledCallsCountTowardBudget(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.setBudget(t, 1_000_000, 0)
	partial := appagentrun.Reply{Usage: agentrun.Usage{Input: 300_000, CacheRead: 100_000, Output: 10_000}} // 重み付きで 320,000

	for i := range 3 {
		id := e.queue(t, tk, agentrun.DefaultTokenLimit())
		p := &fakeProvider{script: []scripted{{reply: partial, wait: true, before: func() { e.cancelRun(t, id) }}}}
		if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if got, want := e.monthlyUsage(t), int64(i+1)*320_000; got != want {
			t.Fatalf("monthly usage after %d canceled calls = %d, want %d", i+1, got, want)
		}
	}

	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonBudgetExhausted || len(p.Calls()) != 0 {
		t.Errorf("run = %+v, calls = %d, want failed by budget_exhausted without a call", r, len(p.Calls()))
	}
}

// 応答を受け取る前に中止されて手を保存しない(errHalt で巻き戻る)ときも、応答の使用量は 1 回だけ足す。
func TestExecutor_ReplyAfterCancelCountsUsage(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました"), before: func() { e.cancelRun(t, id) }}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got := kinds(e.steps(t, id)); !slices.Equal(got, []agentrun.StepKind{agentrun.StepPrompt}) {
		t.Errorf("steps = %v, want only the prompt", got)
	}
	if got, want := e.monthlyUsage(t), replyUsage.Weighted(); got != want {
		t.Errorf("monthly usage = %d, want %d", got, want)
	}
}

// 途中で切れて呼び直した呼び出しの使用量も、呼び出しごとに足す。使用量の無い失敗(429 など)は足さない。run の使用量と
// 手は、成功した応答の分だけ。
func TestExecutor_FailedCallsCountUsage(t *testing.T) {
	cut := scripted{
		reply: appagentrun.Reply{Usage: agentrun.Usage{Input: 1_000, Output: 200}},
		err:   fmt.Errorf("%w: anthropic: incomplete stream", appagentrun.ErrTransient),
	}
	refused := scripted{err: fmt.Errorf("%w: anthropic: status 429", appagentrun.ErrTransient)}

	t.Run("呼び直して成功", func(t *testing.T) {
		e := newExecEnv(t)
		id := e.queue(t, e.newTask(t, "TM", project.VisibilityPublic), agentrun.DefaultTokenLimit())
		p := &fakeProvider{script: []scripted{cut, refused, cut, {reply: endTurn(1, "直しました")}}}
		if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if r := e.run(t, id); !r.State.IsCompleted() || r.Usage != replyUsage {
			t.Errorf("run = %+v, want completed with 1 reply of usage", r)
		}
		if got, want := e.monthlyUsage(t), 2*1_200+replyUsage.Weighted(); got != want {
			t.Errorf("monthly usage = %d, want %d", got, want)
		}
	})

	t.Run("失敗で終わる", func(t *testing.T) {
		e := newExecEnv(t)
		id := e.queue(t, e.newTask(t, "TM", project.VisibilityPublic), agentrun.DefaultTokenLimit())
		p := &fakeProvider{script: []scripted{cut, cut, cut, cut, cut, cut}}
		if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if r := e.run(t, id); r.EndReason != agentrun.ReasonProviderError {
			t.Errorf("run = %+v, want failed by provider_error", r)
		}
		if got, want := e.monthlyUsage(t), int64(6*1_200); got != want {
			t.Errorf("monthly usage = %d, want %d", got, want)
		}
	})
}

// リーダーでなくなって(agent が止まって)呼び出しが取り消されても、それまでの使用量を足す。呼び直した分も別に足す。
func TestExecutor_StoppedAgentCountsUsage(t *testing.T) {
	e := newExecEnv(t)
	id := e.queue(t, e.newTask(t, "TM", project.VisibilityPublic), agentrun.DefaultTokenLimit())
	ctx, cancel := context.WithCancel(context.Background())
	partial := appagentrun.Reply{Usage: agentrun.Usage{Input: 1_000, Output: 200}}
	p := &fakeProvider{script: []scripted{{reply: partial, wait: true, before: cancel}, {reply: endTurn(1, "直しました")}}}
	x := e.executor(p, e.tools)

	if err := x.Run(ctx, id); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if got := e.monthlyUsage(t); got != 1_200 {
		t.Errorf("monthly usage = %d, want 1200", got)
	}
	if err := x.Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got, want := e.monthlyUsage(t), 1_200+replyUsage.Weighted(); got != want {
		t.Errorf("monthly usage after resuming = %d, want %d", got, want)
	}
}

// brokenUsage は月の使用量を足せない Repository。期限の無い ctx で呼ばれたら(止まった DB で待ち続ける)unbounded に残す。
type brokenUsage struct {
	*db.AgentRunRepository
	unbounded bool
}

func (b *brokenUsage) AddMonthlyUsage(ctx context.Context, _ workspace.ID, _ time.Time, _ agentrun.Usage) error {
	if _, ok := ctx.Deadline(); !ok {
		b.unbounded = true
	}
	return errors.New("usage table is broken")
}

// 月の使用量を足せなければ、応答の手は保存してからエラーで戻る。次の回は保存した手から続け、同じ呼び出しを繰り返さない。
func TestExecutor_UsageFailureKeepsReply(t *testing.T) {
	e := newExecEnv(t)
	id := e.queue(t, e.newTask(t, "TM", project.VisibilityPublic), agentrun.DefaultTokenLimit())
	broken := &brokenUsage{AgentRunRepository: e.runs}
	e.repo = broken
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました")}}}
	x := e.executor(p, e.tools)

	if err := x.Run(context.Background(), id); err == nil {
		t.Fatal("err = nil, want the usage failure")
	}
	if broken.unbounded {
		t.Error("the usage was added without a deadline")
	}
	if got := kinds(e.steps(t, id)); !slices.Equal(got, []agentrun.StepKind{agentrun.StepPrompt, agentrun.StepAssistant}) {
		t.Errorf("steps = %v, want the reply saved", got)
	}
	if err := x.Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() || len(p.Calls()) != 1 {
		t.Errorf("run = %+v, calls = %d, want completed with 1 call", r, len(p.Calls()))
	}
}

// エージェントが非公開プロジェクトの参加者から外されたら、タスクを読めず task_unavailable で中止になる。
func TestExecutor_AgentRemovedFromPrivateProject(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "PR", project.VisibilityPrivate)
	agentP := project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(e.agent.ID)}
	for _, x := range []project.Participant{{Kind: project.ParticipantUser, ID: uuid.UUID(e.alice.ID)}, agentP} {
		if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, tk.ProjectID, x); err != nil {
			t.Fatal(err)
		}
	}
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, readTask("tu1")), before: func() {
		if err := e.projects.RemoveParticipant(ctx, e.owner.ID, e.ws, tk.ProjectID, agentP); err != nil {
			t.Error(err)
		}
	}}}}

	if err := e.executor(p, e.tools).Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonTaskUnavailable {
		t.Errorf("run = %+v, want canceled by task_unavailable", r)
	}
	if got := e.agentComments(t, tk); len(got) != 0 {
		t.Errorf("comments = %q, want none", got)
	}
}

// 始める前に依頼者がタスクを編集できなくなっていたら、モデルを呼ばずに requester_lost_access で失敗する。
func TestExecutor_RequesterLostAccess(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	e.demote(t)
	p := &fakeProvider{}

	if err := e.executor(p, e.tools).Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonRequesterLostAccess {
		t.Errorf("run = %+v, want failed by requester_lost_access", r)
	}
	want := []string{e.mentionAlice() + "依頼した人がこのタスクを編集できなくなったため、作業しませんでした。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
	if got := e.steps(t, id); len(got) != 0 {
		t.Errorf("steps = %d, want 0", len(got))
	}
}

// 実行中に依頼者がタスクを編集できなくなったら、保存した応答の道具を動かさずに requester_lost_access で失敗する。
func TestExecutor_RequesterLostAccessMidRun(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, postComment("tu1", "途中のコメント")), before: func() { e.demote(t) }}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonRequesterLostAccess {
		t.Errorf("run = %+v, want failed by requester_lost_access", r)
	}
	want := []string{e.mentionAlice() + "依頼した人がこのタスクを編集できなくなったため、作業を止めました。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q (the tool must not run)", got, want)
	}
	if got, _ := e.runs.ToolResults(context.Background(), id, 1); len(got) != 0 {
		t.Errorf("tool results = %v, want none", got)
	}
}

// 引数の無い道具の呼び出しの入力が空でも、応答を保存して続けられる。
func TestExecutor_EmptyToolInput(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1,
			appagentrun.ToolCall{ID: "tu1", Name: "read_task", Input: json.RawMessage("")},
			appagentrun.ToolCall{ID: "tu2", Name: "read_task"},
		)},
		{reply: endTurn(2, "読みました")},
	}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
	results, err := e.runs.ToolResults(context.Background(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].IsError || results[1].IsError {
		t.Errorf("tool results = %+v, want 2 successful reads", results)
	}
}

// 終わりの応答の直前にエージェントが非公開プロジェクトの参加者から外されたら、要約を書けず task_unavailable で中止になる。
func TestExecutor_AgentRemovedBeforeEndTurn(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "PR", project.VisibilityPrivate)
	agentP := project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(e.agent.ID)}
	for _, x := range []project.Participant{{Kind: project.ParticipantUser, ID: uuid.UUID(e.alice.ID)}, agentP} {
		if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, tk.ProjectID, x); err != nil {
			t.Fatal(err)
		}
	}
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました"), before: func() {
		if err := e.projects.RemoveParticipant(ctx, e.owner.ID, e.ws, tk.ProjectID, agentP); err != nil {
			t.Error(err)
		}
	}}}}

	if err := e.executor(p, e.tools).Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonTaskUnavailable {
		t.Errorf("run = %+v, want canceled by task_unavailable", r)
	}
	if got := e.agentComments(t, tk); len(got) != 0 {
		t.Errorf("comments = %q, want none", got)
	}
}

// failingTools は書き込んでから is_error の結果を返す道具。
type failingTools struct {
	*appagentrun.Tools
	comments *appcomment.Service
	t        *testing.T
}

func (f failingTools) Run(ctx context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
	b, err := comment.NewBody("途中まで書いた")
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.comments.PostAsAgent(ctx, r, r.TaskID, b); err != nil {
		return agentrun.ToolResult{}, err
	}
	return agentrun.ToolResult{RunID: r.ID, ToolUseID: call.ID, Tool: call.Name, IsError: true, Content: "失敗しました", Summary: "失敗"}, nil
}

// is_error の結果になった道具の書き込みは巻き戻り、結果は保存されて run は続く。
func TestExecutor_ErrorResultRollsBackToolWrites(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, readTask("tu1"))},
		{reply: endTurn(2, "直しました")},
	}}

	if err := e.executor(p, failingTools{Tools: e.tools, comments: e.comments, t: t}).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got, want := e.agentComments(t, tk), []string{e.mentionAlice() + "直しました"}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	results, err := e.runs.ToolResults(context.Background(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || !results[0].IsError {
		t.Errorf("tool results = %+v, want 1 error result", results)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// タスクがエージェントの見られる別のプロジェクトへ移されていたら、run の変化の合図は今のプロジェクトへ出る。
func TestExecutor_EventsGoToCurrentProject(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, tk.ID, dest.ProjectID); err != nil {
		t.Fatal(err)
	}

	if err := e.executor(&fakeProvider{}, e.tools).Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	e.mustEndMoved(t, id)
	var n int
	for _, ev := range e.events.Events() {
		rc, ok := ev.(app.AgentRunChanged)
		if !ok {
			continue
		}
		n++
		if rc.ProjectID != dest.ProjectID {
			t.Errorf("event project = %v, want the current project %v (moved from %v)", rc.ProjectID, dest.ProjectID, tk.ProjectID)
		}
	}
	if n == 0 {
		t.Error("no AgentRunChanged")
	}
}

// タスクがエージェントの見られないプロジェクトへ移されていても、run の変化の合図はタスクの今のプロジェクトへ出る
// (run を立てたときのプロジェクトへは出さない)。
func TestExecutor_EventsGoToCurrentProjectHiddenFromAgent(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	dest := e.newTask(t, "PRV", project.VisibilityPrivate)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, tk.ID, dest.ProjectID); err != nil {
		t.Fatal(err)
	}

	if err := e.executor(&fakeProvider{}, e.tools).Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsEnded() {
		t.Fatalf("run = %+v, want ended", r)
	}
	got := e.runEvents()
	if len(got) == 0 {
		t.Fatal("no AgentRunChanged")
	}
	for _, pid := range got {
		if pid != dest.ProjectID {
			t.Errorf("event project = %v, want the current project %v (moved from %v)", pid, dest.ProjectID, tk.ProjectID)
		}
	}
}

// 実行中にタスクが消されたら、run は task_unavailable で中止になり(コメントしない)、消した後は合図を出さない。
func TestExecutor_TaskDeletedMidRun(t *testing.T) {
	e := newExecEnv(t)
	ctx := context.Background()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, postComment("tu1", "途中のコメント")), before: func() {
		if err := e.tasks.Delete(ctx, e.owner.ID, e.ws, tk.ID); err != nil {
			t.Error(err)
		}
	}}}}

	if err := e.executor(p, e.tools).Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonTaskUnavailable {
		t.Errorf("run = %+v, want canceled by task_unavailable", r)
	}
	if got, _ := e.runs.ToolResults(ctx, id, 1); len(got) != 0 {
		t.Errorf("tool results = %v, want none", got)
	}
	// 合図は始めたときの 1 件だけ(消した後の保存と終わりでは出さない)。
	if got := e.runEvents(); len(got) != 1 {
		t.Errorf("events = %v, want only the one at the start", got)
	}
}

// LLM の呼び出しが返らないまま 2 時間を過ぎたら、watcher が呼び出しを取り消し、run は time_limit で失敗になる。
func TestExecutor_TimeLimitDuringCall(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{wait: true, before: func() { e.clock.Advance(2 * time.Hour) }}}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.executor(p, e.tools).Run(ctx, id) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("the hung call was not canceled")
	}
	r := e.run(t, id)
	if !r.State.IsFailed() || r.EndReason != agentrun.ReasonTimeLimit || r.Usage != (agentrun.Usage{}) {
		t.Errorf("run = %+v, want failed by time_limit with no usage", r)
	}
	want := []string{e.mentionAlice() + "時間の上限(2 時間)に達したので、作業を止めました。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if got := kinds(e.steps(t, id)); !slices.Equal(got, []agentrun.StepKind{agentrun.StepPrompt}) {
		t.Errorf("steps = %v, want only the prompt", got)
	}
}

// extFunc は外の道具のフェイクの中身。
type extFunc func(ctx context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error)

// externalTools は本物の道具に、トランザクションの外で動かす道具 ext を足したもの。
type externalTools struct {
	*appagentrun.Tools
	ext map[string]extFunc
}

func (x externalTools) External(name string) bool {
	_, ok := x.ext[name]
	return ok
}

func (x externalTools) Run(ctx context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
	if f, ok := x.ext[call.Name]; ok {
		return f(ctx, r, call)
	}
	return x.Tools.Run(ctx, r, call)
}

// fails は決まったエラーを返す外の道具。
func fails(err error) extFunc {
	return func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
		return agentrun.ToolResult{}, err
	}
}

// fakeSandbox は消した run を記録する作業場所。Remove は onRemove を呼ぶ。List は listed を返す。
type fakeSandbox struct {
	mu       sync.Mutex
	removed  []agentrun.ID
	listed   []agentrun.ID
	onRemove func(id agentrun.ID)
}

func (s *fakeSandbox) Ensure(context.Context, agentrun.ID, string) error { return nil }

func (s *fakeSandbox) Exec(context.Context, agentrun.ID, appagentrun.ExecCommand) (appagentrun.ExecResult, error) {
	return appagentrun.ExecResult{}, appagentrun.ErrNoSandbox
}

func (s *fakeSandbox) Fetch(context.Context, agentrun.ID, appagentrun.FetchCommand) (appagentrun.ExecResult, error) {
	return appagentrun.ExecResult{}, appagentrun.ErrNoSandbox
}

func (s *fakeSandbox) Remove(_ context.Context, id agentrun.ID) error {
	s.mu.Lock()
	s.removed = append(s.removed, id)
	f := s.onRemove
	s.mu.Unlock()
	if f != nil {
		f(id)
	}
	return nil
}

func (s *fakeSandbox) List(context.Context) ([]agentrun.ID, error) { return s.listed, nil }

func (s *fakeSandbox) Removed() []agentrun.ID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.removed)
}

func runCommand(id string) appagentrun.ToolCall {
	return appagentrun.ToolCall{ID: id, Name: "run_command", Input: json.RawMessage(`{"command":"go test ./..."}`)}
}

// toolResults は run の手 seq の道具の結果を返す。
func (e *execEnv) toolResults(t *testing.T, id agentrun.ID, seq int) []agentrun.ToolResult {
	t.Helper()
	got, err := e.runs.ToolResults(context.Background(), id, seq)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// 外の道具はトランザクションの外で動き、結果は保存される。
func TestRunTools_ExternalRunsOutsideTx(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
	var inTx bool
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
		"run_command": func(ctx context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
			// SAVEPOINT はトランザクションの外ではエラーになる。
			inTx = e.tx.InSavepoint(ctx, func(context.Context) error { return nil }) == nil
			return agentrun.ToolResult{RunID: r.ID, ToolUseID: call.ID, Tool: call.Name, Content: "ok", Summary: "動かした"}, nil
		},
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if inTx {
		t.Error("the external tool ran inside a transaction")
	}
	if got := e.toolResults(t, id, 1); len(got) != 1 || got[0].IsError || got[0].Content != "ok" {
		t.Errorf("tool results = %+v, want 1 ok result", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// 外の道具が動く間に中止されたら、watcher が道具の ctx を取り消し、結果は保存しない。
func TestRunTools_ExternalCanceledRunDoesNotSaveResult(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}}}
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
		"run_command": func(ctx context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
			e.cancelRun(t, id)
			<-ctx.Done()
			return agentrun.ToolResult{RunID: r.ID, ToolUseID: call.ID, Tool: call.Name, Content: "遅れて返った"}, nil
		},
	}}

	done := make(chan error, 1)
	go func() { done <- e.executor(p, tools).Run(context.Background(), id) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the tool was not canceled")
	}
	if got := e.toolResults(t, id, 1); len(got) != 0 {
		t.Errorf("tool results = %+v, want none", got)
	}
	if r := e.run(t, id); !r.State.IsCanceled() {
		t.Errorf("state = %s, want canceled", r.State)
	}
}

const sandboxGoneText = "作業場所が消えました。push していない変更は消えています。clone_repository(PR を直しているなら checkout_pull_request)からやり直してください。"

// 作業場所が 1 回消えたら、消えた回数を記録し、道具の結果を is_error にして続ける。
func TestRunTools_SandboxGoneOnceContinues(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{"run_command": fails(appagentrun.ErrSandboxGone)}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got := e.toolResults(t, id, 1); len(got) != 1 || !got[0].IsError || got[0].Content != sandboxGoneText {
		t.Errorf("tool results = %+v, want 1 error result %q", got, sandboxGoneText)
	}
	if r := e.run(t, id); !r.State.IsCompleted() || r.SandboxLosses != 1 {
		t.Errorf("run = %+v, want completed with 1 sandbox loss", r)
	}
}

// 作業場所が 2 回消えたら、sandbox_lost で失敗にしてコメントする。
func TestRunTools_SandboxGoneTwiceEndsSandboxLost(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: toolUse(2, runCommand("tu2"))}}}
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{"run_command": fails(appagentrun.ErrSandboxGone)}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonSandboxLost || r.SandboxLosses != 2 {
		t.Errorf("run = %+v, want failed by sandbox_lost with 2 losses", r)
	}
	want := []string{e.mentionAlice() + "作業場所(サンドボックス)が合わせて 2 回消えたため、作業を止めました。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// 1 つの応答の中で作業場所が消えたら、後の道具は ErrNoSandbox になり、消えた回数は 1 だけ増える。
func TestRunTools_SandboxGoneCountedOncePerTurn(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, runCommand("tu1"), runCommand("tu2"), runCommand("tu3"))},
		{reply: endTurn(2, "直しました")},
	}}
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
		"run_command": func(_ context.Context, _ agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
			if call.ID == "tu1" {
				return agentrun.ToolResult{}, appagentrun.ErrSandboxGone
			}
			return agentrun.ToolResult{}, appagentrun.ErrNoSandbox
		},
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	got := e.toolResults(t, id, 1)
	if len(got) != 3 {
		t.Fatalf("tool results = %+v, want 3", got)
	}
	for _, x := range got {
		if !x.IsError {
			t.Errorf("tool result %s = %+v, want an error result", x.ToolUseID, x)
		}
	}
	if r := e.run(t, id); !r.State.IsCompleted() || r.SandboxLosses != 1 {
		t.Errorf("run = %+v, want completed with 1 sandbox loss", r)
	}
}

// clone の前の作業場所の無い道具は、is_error で、消えた回数に数えない。
func TestRunTools_NoSandboxIsNotALoss(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{"run_command": fails(appagentrun.ErrNoSandbox)}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got := e.toolResults(t, id, 1); len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, "clone_repository") {
		t.Errorf("tool results = %+v, want 1 error result telling to clone first", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() || r.SandboxLosses != 0 {
		t.Errorf("run = %+v, want completed with no sandbox loss", r)
	}
}

// GitHub が権限の不足で断ったら(403。ErrRejected にも当たる)、要る権限の名前を入れた is_error にして続ける。
func TestRunTools_GitHubForbiddenIsToolError(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, runCommand("tu1"))},
		{reply: endTurn(2, "直しました"), before: func() {
			if r := e.run(t, id); !r.State.IsRunning() {
				t.Errorf("state after the tool = %s, want running", r.State)
			}
		}},
	}}
	forbidden := fmt.Errorf("%w: %w", github.ErrRejected, appgithub.PermissionError{Needed: "contents=write"})
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{"run_command": fails(forbidden)}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	got := e.toolResults(t, id, 1)
	if len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, "GitHub App に contents=write の権限がありません") {
		t.Errorf("tool results = %+v, want 1 error result naming the permission", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// GitHub の一時的な失敗は間を空けて呼び直し、尽きたら is_error にして続ける。
func TestRunTools_TransientRetriedThenToolError(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
	var mu sync.Mutex
	calls := 0
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
		"run_command": func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return agentrun.ToolResult{}, fmt.Errorf("%w: status 502", appgithub.ErrTransient)
		},
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if calls != 6 {
		t.Errorf("tool calls = %d, want 6 (1 + 5 retries)", calls)
	}
	want := []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second, 300 * time.Second}
	if got := e.sleeper.Slept(); !slices.Equal(got, want) {
		t.Errorf("slept = %v, want %v", got, want)
	}
	if got := e.toolResults(t, id, 1); len(got) != 1 || !got[0].IsError {
		t.Errorf("tool results = %+v, want 1 error result", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// レビュー用の App の Bot を引けない一時的な失敗は、ほかと同じ間を空けて呼び直す。途中で引ければレビュー用の App を足し、
// 使い切ったら、足さずに PR の状態と CI を返す(is_error にしない)。
func TestRunTools_ReviewerBotTransient(t *testing.T) {
	for _, tt := range []struct {
		name            string
		failures, calls int
	}{
		{"途中で引ける", 2, 3},
		{"使い切る", 100, 6},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newExecEnv(t)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			id := e.queue(t, tk, agentrun.DefaultTokenLimit())
			p := &fakeProvider{script: []scripted{
				{reply: toolUse(1, appagentrun.ToolCall{ID: "tu1", Name: "read_pull_request", Input: json.RawMessage(`{"repository":"acme/api","number":7}`)})},
				{reply: endTurn(2, "読みました")},
			}}
			f := newPRFixture(t)
			f.github.reviewerBot = reviewerBot
			calls := 0
			tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
				"read_pull_request": func(ctx context.Context, _ agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
					calls++
					f.github.botErr = nil
					if calls <= tt.failures {
						f.github.botErr = fmt.Errorf("read review bot: %w", appgithub.ErrTransient)
					}
					res, err := f.tools.Run(ctx, f.run, call)
					res.RunID = id
					return res, err
				},
			}}
			if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if calls != tt.calls {
				t.Errorf("calls = %d, want %d", calls, tt.calls)
			}
			got := e.toolResults(t, id, 1)
			if len(got) != 1 || got[0].IsError || !strings.Contains(got[0].Content, `"headSha":"h1"`) {
				t.Errorf("tool results = %+v, want the pull request", got)
			}
			recovered := tt.failures < tt.calls
			if seen := f.github.ReviewersSeen; len(seen) != 2 || seen[0].Allows(reviewerBot) != recovered {
				t.Errorf("reviewers = %+v, want reviewer app allowed = %v", seen, recovered)
			}
		})
	}
}

// 作業場所の操作がクラスタに拒まれた・コマンドの途中で通信が切れたときは、呼び直さずに is_error にして続ける
// (run を 1 秒ごとに回し続けない)。クラスタの生のエラー文はモデルに見せない。
func TestRunTools_SandboxDeniedOrInterruptedIsToolError(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want string
	}{
		{appagentrun.ErrSandboxDenied, "拒まれました"},
		{appagentrun.ErrSandboxInterrupted, "動いたかどうかはわかりません"},
	} {
		t.Run(tt.err.Error(), func(t *testing.T) {
			e := newExecEnv(t)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			id := e.queue(t, tk, agentrun.DefaultTokenLimit())
			p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
			calls := 0
			tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
				"run_command": func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
					calls++
					return agentrun.ToolResult{}, fmt.Errorf("%w: sandbox: get pod: https://apiserver.internal", tt.err)
				},
			}}

			if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || len(e.sleeper.Slept()) != 0 {
				t.Errorf("calls = %d, slept = %v, want 1 call without retry", calls, e.sleeper.Slept())
			}
			got := e.toolResults(t, id, 1)
			if len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, tt.want) || strings.Contains(got[0].Content, "apiserver") {
				t.Errorf("tool results = %+v, want 1 error result containing %q without the raw error", got, tt.want)
			}
			if r := e.run(t, id); !r.State.IsCompleted() {
				t.Errorf("state = %s, want completed", r.State)
			}
		})
	}
}

// 作業場所の一時的な失敗は間を空けて呼び直し、尽きたら is_error にして続ける。
func TestRunTools_SandboxUnavailableRetriedThenToolError(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
	calls := 0
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
		"run_command": func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
			calls++
			return agentrun.ToolResult{}, fmt.Errorf("%w: sandbox: get pod: etcd", appagentrun.ErrSandboxUnavailable)
		},
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if calls != 6 {
		t.Errorf("tool calls = %d, want 6 (1 + 5 retries)", calls)
	}
	if got := e.toolResults(t, id, 1); len(got) != 1 || !got[0].IsError || strings.Contains(got[0].Content, "etcd") {
		t.Errorf("tool results = %+v, want 1 error result without the raw error", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// 作業場所を立てられない(イメージを取れない)ときは、理由を入れた is_error にして続ける。
func TestRunTools_ImagePullIsToolError(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
	startErr := fmt.Errorf("ensure: %w", &appagentrun.SandboxStartError{Reason: "イメージ example/img を取れませんでした"})
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{"run_command": fails(startErr)}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got := e.toolResults(t, id, 1); len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, "イメージ example/img を取れませんでした") {
		t.Errorf("tool results = %+v, want 1 error result with the reason", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() || r.SandboxLosses != 0 {
		t.Errorf("run = %+v, want completed with no sandbox loss", r)
	}
}

// run を終えたら、コミットの後に作業場所を消す。
func TestEnd_RemovesSandbox(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました")}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sb := &fakeSandbox{onRemove: func(rid agentrun.ID) {
		// 消すときには run を終えたトランザクションがコミットされている。
		if r := e.run(t, rid); !r.State.IsEnded() {
			t.Errorf("state at the remove = %s, want ended", r.State)
		}
		// 次の回の初め(終わった run を見たときの掃除)に進ませず、end が消したことだけを確かめる。
		cancel()
	}}
	e.sandbox = sb

	if err := e.executor(p, e.tools).Run(ctx, id); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled (stopped right after the remove in end)", err)
	}
	if got := sb.Removed(); !slices.Equal(got, []agentrun.ID{id}) {
		t.Errorf("removed = %v, want [%v]", got, id)
	}
}

// end を通らずに終わった run(中止)を見たときも、作業場所を消す。
func TestRun_CanceledRunRemovesSandbox(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	e.cancelRun(t, id)
	sb := &fakeSandbox{}
	e.sandbox = sb

	if err := e.executor(&fakeProvider{}, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got := sb.Removed(); !slices.Equal(got, []agentrun.ID{id}) {
		t.Errorf("removed = %v, want [%v]", got, id)
	}
}

// 消えた回数を 2 にした後、終える前に agent が止まった run は、次の回の初めに道具を動かさず sandbox_lost で終える。
func TestStep_SandboxLostTwiceEndsBeforeTools(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}}}
	first := externalTools{Tools: e.tools, ext: map[string]extFunc{
		"run_command": func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
			// 2 回目の消失を記録した直後に止まったことにする。
			if err := e.gdb.Table("agent_runs").Where("id = ?", uuid.UUID(id)).Update("sandbox_losses", 2).Error; err != nil {
				t.Error(err)
			}
			cancel()
			return agentrun.ToolResult{}, context.Canceled
		},
	}}
	if err := e.executor(p, first).Run(ctx, id); !errors.Is(err, context.Canceled) {
		t.Fatalf("first run err = %v, want context.Canceled", err)
	}

	ran := false
	second := externalTools{Tools: e.tools, ext: map[string]extFunc{
		"run_command": func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
			ran = true
			return agentrun.ToolResult{}, appagentrun.ErrNoSandbox
		},
	}}
	if err := e.executor(&fakeProvider{}, second).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if ran {
		t.Error("the pending tool ran after the second sandbox loss")
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonSandboxLost {
		t.Errorf("run = %+v, want failed by sandbox_lost", r)
	}
}

// 外の道具のドメインエラー(ErrForbidden も)は、エラーの文を入れた is_error にして続ける。
func TestRunTools_ExternalDomainErrorIsToolError(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
	forbidden := fmt.Errorf("%w: このブランチには push できません", domain.ErrForbidden)
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{"run_command": fails(forbidden)}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if got := e.toolResults(t, id, 1); len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, "このブランチには push できません") {
		t.Errorf("tool results = %+v, want 1 error result with the error text", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// モデルの応答に NUL(\u0000。jsonb は受け付けない)があっても手を保存でき、同じ呼び出しを繰り返さない。
func TestExecutor_ReplyWithNULIsSaved(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	nul := appagentrun.Reply{
		Message: json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"a\u0000b"}]}`),
		Stop:    appagentrun.StopEndTurn, Text: "a\x00b", Usage: replyUsage,
	}
	p := &fakeProvider{script: []scripted{{reply: nul}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if len(p.calls) != 1 {
		t.Errorf("calls = %d, want 1", len(p.calls))
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// 道具の入力に対のないサロゲート(\ud83d。jsonb は受け付けない)があっても手を保存し、使用量を記録して、同じ呼び出しを
// 繰り返さない(サロゲートは U+FFFD にして道具を動かす)。
func TestExecutor_LoneSurrogateReplySaved(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	call := appagentrun.ToolCall{ID: "tu1", Name: "post_comment", Input: json.RawMessage(`{"body":"a\ud83db"}`)}
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, call)}, {reply: endTurn(2, "直しました")}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if n := len(p.Calls()); n != 2 {
		t.Errorf("calls = %d, want 2 (each reply once)", n)
	}
	r := e.run(t, id)
	if !r.State.IsCompleted() || r.Usage != replyUsage.Add(replyUsage) {
		t.Errorf("run = %+v, want completed with the usage of 2 calls", r)
	}
	if got, want := e.monthlyUsage(t), 2*replyUsage.Weighted(); got != want {
		t.Errorf("monthly usage = %d, want %d", got, want)
	}
	if got := e.agentComments(t, tk); len(got) == 0 || got[0] != "a\uFFFDb" {
		t.Errorf("comments = %q, want the tool's comment a\uFFFDb first", got)
	}
}

// 要約の入った compaction の応答の後は、その応答から後だけを LLM に送る(依頼の手などの前の手は送らない)。
func TestExecutor_SendsFromLastCompaction(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	compacted := toolUse(1, readTask("tu1"))
	compacted.Compacted = true
	p := &fakeProvider{script: []scripted{{reply: compacted}, {reply: endTurn(2, "直しました")}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if len(p.calls) != 2 {
		t.Fatalf("calls = %d", len(p.calls))
	}
	second := p.calls[1].Messages
	if len(second) != 2 || !jsonEqual(t, second[0], compacted.Message) {
		t.Errorf("2 回目の呼び出しの messages = %s, want [compaction の応答, 道具の結果]", second)
	}
}

// 道具のエラーの文に壊れた UTF-8 (作業場所のパスなど)があっても、結果を保存できる文にして run を続ける(保存に
// 失敗して同じ道具を繰り返さない)。
func TestRunTools_InvalidUTF8ErrorIsSaved(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
	bad := fmt.Errorf("%w: サブモジュール(a\xffb)を変えるコミットは push できません", domain.ErrValidation)
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{"run_command": fails(bad)}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	got := e.toolResults(t, id, 1)
	if len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, "a\uFFFDb") || !utf8.ValidString(got[0].Summary) {
		t.Errorf("tool results = %+v, want 1 error result with the broken byte replaced", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// 道具が panic しても agent ごと落とさず、同じ手を繰り返さないよう run を internal_error で終えてコメントする。
func TestExecutor_PanicEndsRunAsInternalError(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}}}
	panics := func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
		var fields []string
		_ = fields[0]
		return agentrun.ToolResult{}, nil
	}
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{"run_command": panics}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonInternalError {
		t.Errorf("state = %s, reason = %s, want failed internal_error", r.State, r.EndReason)
	}
	if got := e.agentComments(t, tk); len(got) != 1 || !strings.Contains(got[0], "内部のエラー") {
		t.Errorf("comments = %q", got)
	}
}

// GitHub が受け付けなかった(ErrRejected だけで包んだ 409 など)ときは、is_error にして続ける。
func TestRunTools_GitHubRejectedIsToolError(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"))}, {reply: endTurn(2, "直しました")}}}
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{"run_command": fails(fmt.Errorf("%w: status 409", github.ErrRejected))}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	got := e.toolResults(t, id, 1)
	if len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, "GitHub が依頼を受け付けませんでした") || !strings.Contains(got[0].Content, "status 409") {
		t.Errorf("tool results = %+v, want 1 error result saying GitHub rejected the request", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// ジョブのログの置き場所から読めないときは、呼び直さずに、運用者に確かめるよう頼む is_error にして続け、原因(置き場所の
// ホスト名)を agent のログに残す。
func TestExecutor_JobLogUnavailableIsToolError(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	call := appagentrun.ToolCall{ID: "tu1", Name: "read_job_log", Input: json.RawMessage(`{"repository":"acme/api","jobId":555}`)}
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, call)}, {reply: endTurn(2, "読めませんでした")}}}
	const host = "productionresultssa0.blob.core.windows.net"
	calls := 0
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
		"read_job_log": func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
			calls++
			return agentrun.ToolResult{}, fmt.Errorf("%w: %s: dial tcp: i/o timeout", appgithub.ErrJobLogUnavailable, host)
		},
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(e.sleeper.Slept()) != 0 {
		t.Errorf("calls = %d, slept = %v, want 1 call without retry", calls, e.sleeper.Slept())
	}
	got := e.toolResults(t, id, 1)
	if len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, "運用者") || !strings.Contains(got[0].Content, host) {
		t.Errorf("tool results = %+v, want 1 error result asking the operator and naming the host", got)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
	if out := logs.String(); !strings.Contains(out, "read_job_log") || !strings.Contains(out, host) || !strings.Contains(out, id.String()) {
		t.Errorf("logs = %q, want the run, the tool and the host", out)
	}
}

// 本物の Executor と道具で、clone → コミット → push → PR → 終わり、までを通す(作業場所と GitHub はフェイク)。PR は
// agent が決めて DB に記録したブランチから出て、本文はタスクを閉じる形になり、run は終わる。ワークスペースのほかの
// タスクを閉じる形の PR は断り、タスクに当たらないキーの形の語(UTF-8)は通す。
func TestExecutor_CodeChangeEndToEnd(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.newTask(t, "OT", project.VisibilityPrivate)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())

	w := newGitWorld()
	base := w.commit(nil, map[string]*gitFile{"README.md": w.file("hello\n")}, "init\n")
	gh := &pushGitHub{
		world:    w,
		repos:    map[string]github.RepoInfo{"acme/api": {ID: 101, FullName: "acme/api", DefaultBranch: "main"}},
		branches: map[string]github.BranchInfo{"main": {Name: "main", HeadSHA: base, Classic: true}},
	}
	sb := &gitSandbox{world: w, gh: gh, head: base, tracking: map[string]string{}}
	cloned := false
	sb.override = func(a []string) (appagentrun.ExecResult, bool) {
		switch {
		case a[0] == "test" && a[1] == "-d":
			if cloned {
				return appagentrun.ExecResult{}, true
			}
			return appagentrun.ExecResult{ExitCode: 1}, true
		case a[0] == "git" && a[1] == "clone":
			cloned = true
			return appagentrun.ExecResult{}, true
		case a[0] == "sh":
			// run_command の git commit: 作業場所の HEAD にコミットを足す。
			sb.head = w.commit([]string{sb.head}, map[string]*gitFile{"fix.go": w.file("package fix\n")}, "バグを直す\n")
			return appagentrun.ExecResult{}, true
		}
		return appagentrun.ExecResult{}, false
	}
	tools := appagentrun.NewTools(appagentrun.ToolsDeps{
		Tasks: e.tasks, Comments: e.comments, Statuses: e.statuses, Scopes: e.workspaces, Names: e.names,
		Sandbox: sb, GitHub: gh, WorkRepos: fakeWorkRepos{{GitHubRepositoryID: 101, FullName: "acme/api", InstallationID: 42}},
		Runs: e.runs, DefaultImage: defaultImage, Tx: e.tx, TaskKeys: e.tasks,
	})
	call := func(id, name, input string) appagentrun.ToolCall {
		return appagentrun.ToolCall{ID: id, Name: name, Input: json.RawMessage(input)}
	}
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, call("tu1", "clone_repository", `{"repository":"acme/api"}`))},
		{reply: toolUse(2, call("tu2", "run_command", `{"command":"git commit -am 'バグを直す'","workdir":"/workspace/acme/api"}`))},
		{reply: toolUse(3, call("tu3", "push_branch", `{"repository":"acme/api"}`))},
		{reply: toolUse(4, call("tu4", "create_pull_request", `{"repository":"acme/api","title":"バグを直す","body":"Closes OT-1"}`))},
		{reply: toolUse(5, call("tu5", "create_pull_request", `{"repository":"acme/api","title":"バグを直す","body":"UTF-8 の扱いを直した。"}`))},
		{reply: endTurn(6, "直して PR を出しました")},
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	// 道具の結果は応答の手(1・3・5・7・9。間は tool_results の手)に付く。
	for _, seq := range []int{1, 3, 5, 9} {
		if got := e.toolResults(t, id, seq); len(got) != 1 || got[0].IsError {
			t.Fatalf("tool results of step %d = %+v, want 1 success", seq, got)
		}
	}
	if got := e.toolResults(t, id, 7); len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Content, "Refs OT-1") {
		t.Errorf("closing another task: tool results = %+v, want an error asking for Refs", got)
	}
	branches, err := e.runs.Branches(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 1 || branches[0].RepositoryID != 101 {
		t.Fatalf("branches = %+v, want 1 branch for acme/api", branches)
	}
	// タイトル「バグを直す」には英数字が無いので、ブランチ名はキーの小文字だけになる。
	head := branches[0].Name
	if head != "tm-1" {
		t.Errorf("branch = %q, want tm-1 (from the task key)", head)
	}
	if got, ok := gh.branches[head]; !ok || got.HeadSHA == base {
		t.Errorf("GitHub branch %s = %+v, want it pushed", head, got)
	}
	if len(gh.prs) != 1 {
		t.Fatalf("prs = %+v, want 1", gh.prs)
	}
	pr := gh.prs[0]
	if pr.head != head || pr.base != "main" || !strings.HasSuffix(pr.body, "Closes TM-1") {
		t.Errorf("pr = %+v, want head %s to main closing the task", pr, head)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// editOnlyTools は本物の道具に Edit 用の道具 x を足したもの。x を動かした回数を数える。
type editOnlyTools struct {
	*appagentrun.Tools
	ran *int
}

func (f editOnlyTools) Specs() []appagentrun.ToolSpec {
	return append(f.Tools.Specs(), appagentrun.ToolSpec{
		Name: "x", Description: "Edit 用の道具", InputSchema: map[string]any{"type": "object"}, EditOnly: true,
	})
}

func (f editOnlyTools) Run(ctx context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
	if call.Name == "x" {
		*f.ran++
		return agentrun.ToolResult{RunID: r.ID, ToolUseID: call.ID, Tool: call.Name, Content: "動かした", Summary: "x を動かした"}, nil
	}
	return f.Tools.Run(ctx, r, call)
}

// Explore の run には Edit 用の道具を渡さず、モデルが呼んでも動かさずに is_error の結果にする。Edit の run では動かす。
func TestExecutorRejectsEditOnlyToolInExplore(t *testing.T) {
	for _, tc := range []struct {
		mode    agentrun.Mode
		ran     int
		isError bool
		hasX    bool
	}{
		{mode: agentrun.ModeExplore, ran: 0, isError: true, hasX: false},
		{mode: agentrun.ModeEdit, ran: 1, isError: false, hasX: true},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			e := newExecEnv(t)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			id := e.queueWith(t, tk, agentrun.DefaultTokenLimit(), agentrun.Override{Mode: tc.mode})
			p := &fakeProvider{script: []scripted{
				{reply: toolUse(1, appagentrun.ToolCall{ID: "tu1", Name: "x", Input: json.RawMessage(`{}`)})},
				{reply: endTurn(2, "調べました")},
			}}
			ran := 0

			if err := e.executor(p, editOnlyTools{Tools: e.tools, ran: &ran}).Run(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if ran != tc.ran {
				t.Errorf("x を動かした回数 = %d, want %d", ran, tc.ran)
			}
			results, err := e.runs.ToolResults(context.Background(), id, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(results) != 1 || results[0].IsError != tc.isError {
				t.Fatalf("tool results = %+v, want is_error %v", results, tc.isError)
			}
			if tc.isError && results[0].Content != "このモードでは使えない道具です" {
				t.Errorf("content = %q", results[0].Content)
			}
			calls := p.Calls()
			if len(calls) == 0 {
				t.Fatal("モデルを呼んでいない")
			}
			names := make([]string, 0, len(calls[0].Tools))
			for _, s := range calls[0].Tools {
				names = append(names, s.Name)
			}
			if slices.Contains(names, "x") != tc.hasX {
				t.Errorf("渡した道具 = %v, want x を含む %v", names, tc.hasX)
			}
			// 本物の道具(Edit 用でないもの)はどちらのモードでも渡す
			for _, s := range appagentrun.ToolsFor(agentrun.Run{Mode: agentrun.ModeExplore}, e.tools.Specs()) {
				if !slices.Contains(names, s.Name) {
					t.Errorf("渡した道具 = %v, want %s を含む", names, s.Name)
				}
			}
			if r := e.run(t, id); !r.State.IsCompleted() {
				t.Errorf("state = %s, want completed", r.State)
			}
		})
	}
}

// run の effort でモデルを呼ぶ。
func TestExecutorPassesRunEffort(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queueWith(t, tk, agentrun.DefaultTokenLimit(), agentrun.Override{Effort: agent.EffortLow})
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました")}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	calls := p.Calls()
	if len(calls) != 1 || calls[0].Effort != agent.EffortLow {
		t.Errorf("calls = %+v, want effort low", calls)
	}
}

// Explore の run は、作業場所の書く道具(トランザクションの外で動かす道具)をモデルに渡さず、呼ばれても動かさずに
// is_error の結果にする。読む道具は渡して動かす。
func TestExecutorRejectsSandboxWriteToolInExplore(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queueWith(t, tk, agentrun.DefaultTokenLimit(), agentrun.Override{Mode: agentrun.ModeExplore})
	var ran []string
	record := func(_ context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
		ran = append(ran, call.Name)
		return agentrun.ToolResult{RunID: r.ID, ToolUseID: call.ID, Tool: call.Name, Content: "ok", Summary: call.Name}, nil
	}
	tools := externalTools{
		Tools: appagentrun.NewTools(appagentrun.ToolsDeps{
			Tasks: e.tasks, Comments: e.comments, Statuses: e.statuses, Scopes: e.workspaces, Names: e.names, Sandbox: &fakeSandbox{},
		}),
		ext: map[string]extFunc{"push_branch": record, "write_file": record, "read_file": record},
	}
	call := func(id, name string) appagentrun.ToolCall {
		return appagentrun.ToolCall{ID: id, Name: name, Input: json.RawMessage(`{}`)}
	}
	p := &fakeProvider{script: []scripted{
		{reply: toolUse(1, call("tu1", "push_branch"), call("tu2", "write_file"), call("tu3", "read_file"))},
		{reply: endTurn(2, "調べました")},
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ran, []string{"read_file"}) {
		t.Errorf("動かした道具 = %v, want [read_file]", ran)
	}
	got := map[string]agentrun.ToolResult{}
	for _, x := range e.toolResults(t, id, 1) {
		got[x.ToolUseID] = x
	}
	for _, tu := range []string{"tu1", "tu2"} {
		if x := got[tu]; !x.IsError || x.Content != "このモードでは使えない道具です" {
			t.Errorf("%s: result = %+v, want refused", tu, x)
		}
	}
	if x := got["tu3"]; x.IsError {
		t.Errorf("tu3: result = %+v, want success", x)
	}
	calls := p.Calls()
	if len(calls) == 0 {
		t.Fatal("モデルを呼んでいない")
	}
	for _, s := range calls[0].Tools {
		if s.Name == "push_branch" || s.Name == "write_file" {
			t.Errorf("Explore の run に %s を渡した", s.Name)
		}
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// ciSHA は CI 待ちのテストで待つコミット。
const ciSHA = "c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1"

// ciAPI は ExecutorDeps.GitHub のフェイク。APIForWorkspace はいつも自分を返す。Checks は checksErr があればそれで失敗し、
// 無ければ githubtest.API の ChecksOf を返す(どちらも OnCall を呼ぶ)。
type ciAPI struct {
	*githubtest.API
	checksErr error
}

func (g *ciAPI) APIForWorkspace(context.Context, workspace.ID) (appgithub.API, error) { return g, nil }

func (g *ciAPI) ReviewAppsForWorkspace(context.Context, workspace.ID) ([]github.ReviewApp, error) {
	return []github.ReviewApp{}, nil
}

func (g *ciAPI) ReviewerForRepository(context.Context, workspace.ID, int64) (appgithub.API, int64, error) {
	return nil, 0, domain.ErrNotFound
}

func (g *ciAPI) AppBots(context.Context, workspace.ID, int64) (int64, int64, error) {
	return 0, 0, domain.ErrNotFound
}

func (g *ciAPI) ReviewerBot(context.Context, workspace.ID, int64) (int64, error) {
	return 0, nil
}

func (g *ciAPI) Checks(ctx context.Context, installation int64, repo github.Repository, sha string) ([]github.CheckObservation, error) {
	checks, err := g.API.Checks(ctx, installation, repo, sha)
	if g.checksErr != nil {
		return nil, g.checksErr
	}
	return checks, err
}

// newCIAPI は ciSHA の CI を states にした ciAPI。
func newCIAPI(states ...github.CheckState) *ciAPI {
	return &ciAPI{API: &githubtest.API{ChecksOf: map[string][]github.CheckObservation{ciSHA: ciChecks(states...)}}}
}

// ciChecks は ciSHA の check suite を states の順に並べる。
func ciChecks(states ...github.CheckState) []github.CheckObservation {
	out := make([]github.CheckObservation, 0, len(states))
	for i, s := range states {
		out = append(out, github.CheckObservation{Repository: 101, SHA: ciSHA, Key: fmt.Sprintf("check_suite:%d", i+1), State: s})
	}
	return out
}

func waitForCICall(id string) appagentrun.ToolCall {
	return appagentrun.ToolCall{ID: id, Name: "wait_for_ci", Input: json.RawMessage(`{"repository":"acme/api"}`)}
}

// ciTools は本物の道具に、acme/api#7 の sha を待つと決める wait_for_ci を足したもの。
func (e *execEnv) ciTools(sha string) externalTools {
	return externalTools{Tools: e.tools, ext: map[string]extFunc{
		"wait_for_ci": func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
			return agentrun.ToolResult{}, &appagentrun.CIWaitRequest{RepositoryID: 101, FullName: "acme/api", SHA: sha, PullRequest: 7}
		},
	}}
}

// park は tk に run を立て、最初の応答(手 1)で wait_for_ci(tu1)を呼ばせて、run を sha の CI 待ちにする。
func (e *execEnv) park(t *testing.T, tk task.Task, sha string) agentrun.ID {
	t.Helper()
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, waitForCICall("tu1"))}}}
	if err := e.executor(p, e.ciTools(sha)).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsWaitingCI() {
		t.Fatalf("state = %s, want waiting_ci", r.State)
	}
	return id
}

// resume は再開した run を replies の応答で進める(wait_for_ci は ciSHA を待つ)。
func (e *execEnv) resume(t *testing.T, id agentrun.ID, replies ...appagentrun.Reply) *fakeProvider {
	t.Helper()
	p := &fakeProvider{}
	for _, r := range replies {
		p.script = append(p.script, scripted{reply: r})
	}
	if err := e.executor(p, e.ciTools(ciSHA)).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	return p
}

// watchCI は e.github を GitHub にした Executor で、CI 待ちの run を 1 回見回る。
func (e *execEnv) watchCI() {
	e.executor(&fakeProvider{}, e.tools).WatchCI(context.Background())
}

// ciResult は手 seq の wait_for_ci の結果が 1 件だけあることを確かめて返す。
func (e *execEnv) ciResult(t *testing.T, id agentrun.ID, seq int) agentrun.ToolResult {
	t.Helper()
	got := e.toolResults(t, id, seq)
	if len(got) != 1 {
		t.Fatalf("tool results of step %d = %+v, want 1", seq, got)
	}
	return got[0]
}

// mustWait は run が CI 待ちのままで、手 seq の結果がまだ無いことを確かめる。
func (e *execEnv) mustWait(t *testing.T, id agentrun.ID, seq int) {
	t.Helper()
	if r := e.run(t, id); !r.State.IsWaitingCI() {
		t.Errorf("state = %s, want waiting_ci", r.State)
	}
	if got := e.toolResults(t, id, seq); len(got) != 0 {
		t.Errorf("tool results of step %d = %+v, want none while waiting", seq, got)
	}
}

// mustResume は run が実行中に戻り、手 seq の wait_for_ci の結果の文が want を含むことを確かめて、その結果を返す。
func (e *execEnv) mustResume(t *testing.T, id agentrun.ID, seq int, want string) agentrun.ToolResult {
	t.Helper()
	if r := e.run(t, id); !r.State.IsRunning() || r.CIWait.SHA != "" {
		t.Errorf("run = %+v, want running without a CI wait", r)
	}
	res := e.ciResult(t, id, seq)
	if res.Tool != "wait_for_ci" || !strings.Contains(res.Content, want) {
		t.Errorf("result = %+v, want wait_for_ci containing %q", res, want)
	}
	return res
}

// captureLogs はテストの間、slog の出力を返すバッファに書く。
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &logs
}

// wait_for_ci が待つと決めたら、run をその手で CI 待ちにして Run は戻る。待ち先(手・tool_use_id・SHA・待ち始めた時刻)を
// run に残し、道具の結果はまだ保存しない。拾う run に出さず、作業場所は消さない。失敗としてログに出さない。
func TestExecutor_WaitForCIParksRun(t *testing.T) {
	logs := captureLogs(t)
	e := newExecEnv(t)
	sb := &fakeSandbox{}
	e.sandbox = sb
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, waitForCICall("tu1"))}}}
	tools := e.ciTools(ciSHA)
	park := tools.ext["wait_for_ci"]
	var parkedAt time.Time
	tools.ext["wait_for_ci"] = func(ctx context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
		// 始めた時刻と分けるため、道具の間に時計を進める。
		e.clock.Advance(3 * time.Minute)
		parkedAt = e.clock.Now()
		return park(ctx, r, call)
	}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	r := e.run(t, id)
	want := agentrun.CIWait{StepSeq: 1, ToolUseID: "tu1", RepositoryID: 101, FullName: "acme/api", SHA: ciSHA, PullRequest: 7}
	got := r.CIWait
	since := got.Since
	got.Since = time.Time{}
	if !r.State.IsWaitingCI() || got != want || !since.Equal(parkedAt) {
		t.Errorf("run = %+v, want waiting_ci for %+v since %v", r, want, parkedAt)
	}
	if res := e.toolResults(t, id, 1); len(res) != 0 {
		t.Errorf("tool results = %+v, want none until CI ends", res)
	}
	ready, err := e.runs.Ready(context.Background(), 10, 100)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(ready, id) {
		t.Errorf("ready = %v, want the waiting run excluded", ready)
	}
	if removed := sb.Removed(); len(removed) != 0 {
		t.Errorf("removed = %v, want the sandbox kept while waiting", removed)
	}
	if out := logs.String(); strings.Contains(out, "external tool failed") || strings.Contains(out, "agent run stopped") {
		t.Errorf("logs = %q, want no failure for the CI wait", out)
	}
}

// CI が通ったら、見回りが wait_for_ci の結果を保存して run を実行中に戻す。続けて進めると、その結果が次の LLM の呼び出しの
// 最後の手に入る。
func TestWatchCI_ResumesOnSuccess(t *testing.T) {
	e := newExecEnv(t)
	e.github = newCIAPI(github.CheckSuccess)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)

	e.watchCI()

	res := e.mustResume(t, id, 1, "acme/api の c1c1c1c の CI が通りました。")
	if res.IsError || res.ToolUseID != "tu1" || res.Summary != "CI が通った" {
		t.Errorf("result = %+v", res)
	}
	p := e.resume(t, id, endTurn(2, "CI が通りました"))
	calls := p.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	last := string(calls[0].Messages[len(calls[0].Messages)-1])
	if !strings.Contains(last, "tu1") || !strings.Contains(last, "CI が通りました") {
		t.Errorf("last message = %s, want the CI result", last)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}

// Actions の check suite の 1 つが終わっても、もう 1 つが実行中(実行 0 件の pending)なら待ち続け、両方通ってから通ったとする。
func TestWatchCI_WaitsForSecondActionsSuite(t *testing.T) {
	e := newExecEnv(t)
	api := newCIAPI(github.CheckSuccess, github.CheckPending)
	e.github = api
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)

	e.watchCI()
	e.mustWait(t, id, 1)

	api.ChecksOf[ciSHA] = ciChecks(github.CheckSuccess, github.CheckSuccess)
	e.watchCI()
	e.mustResume(t, id, 1, "CI が通りました")
}

// CI が失敗したら失敗の回数を 1 足し、ジョブのログを読んで直すよう促して残りの回数を書く。4 回目の失敗では上限を伝える。
func TestWatchCI_FailureCountsRetry(t *testing.T) {
	e := newExecEnv(t)
	e.github = newCIAPI(github.CheckSuccess, github.CheckFailure)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)

	for i := 1; i <= 4; i++ {
		e.watchCI()
		seq := 2*i - 1
		res := e.ciResult(t, id, seq)
		if r := e.run(t, id); !r.State.IsRunning() || r.CIFailures != i {
			t.Fatalf("failure %d: run = %+v, want running with %d failures", i, r, i)
		}
		if res.IsError || !strings.HasPrefix(res.Content, "acme/api の c1c1c1c の CI が失敗しました。") {
			t.Errorf("failure %d: result = %+v", i, res)
		}
		if i < 4 {
			for _, s := range []string{"read_pull_request", "read_job_log", fmt.Sprintf("あと %d 回", 4-i)} {
				if !strings.Contains(res.Content, s) {
					t.Errorf("failure %d: content = %q, want %q", i, res.Content, s)
				}
			}
			if res.Summary != "CI が失敗した" {
				t.Errorf("failure %d: summary = %q", i, res.Summary)
			}
			// 直して push し直し、もう一度待つ。
			e.resume(t, id, toolUse(seq+2, waitForCICall(fmt.Sprintf("tu%d", i+1))))
			e.mustWait(t, id, seq+2)
			continue
		}
		if !strings.Contains(res.Content, "直し直しの上限(3 回)") || res.Summary != "CI が失敗した(上限)" {
			t.Errorf("failure 4: result = %+v, want the retry limit", res)
		}
	}
}

// CI が 1 つも無いまま 5 分たったら、CI が見つからないとして再開する(それまでは待つ)。
func TestWatchCI_NotFoundAfterFiveMinutes(t *testing.T) {
	e := newExecEnv(t)
	e.github = newCIAPI()
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)

	e.clock.Advance(5*time.Minute - time.Second)
	e.watchCI()
	e.mustWait(t, id, 1)

	e.clock.Advance(time.Second)
	e.watchCI()
	res := e.mustResume(t, id, 1, "acme/api の c1c1c1c には、5 分待っても CI が見つかりませんでした。")
	if res.Summary != "CI が見つからなかった" {
		t.Errorf("summary = %q", res.Summary)
	}
}

// CI が実行中のまま 30 分たったら、時間切れとして再開する。
func TestWatchCI_TimesOutAfterThirtyMinutes(t *testing.T) {
	e := newExecEnv(t)
	e.github = newCIAPI(github.CheckPending)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)

	e.clock.Advance(30*time.Minute - time.Second)
	e.watchCI()
	e.mustWait(t, id, 1)

	e.clock.Advance(time.Second)
	e.watchCI()
	res := e.mustResume(t, id, 1, "acme/api の c1c1c1c の CI が 30 分で終わりませんでした。")
	if res.Summary != "CI が 30 分で終わらなかった" {
		t.Errorf("summary = %q", res.Summary)
	}
}

// GitHub から CI を読めなくても再開せず(原因は run の ID と一緒にログに残す)、30 分を過ぎたら再開する。そのときの見回りでも
// 読めなければ、時間切れではなく GitHub から読めなかったと伝える。
func TestWatchCI_GitHubErrorKeepsWaiting(t *testing.T) {
	logs := captureLogs(t)
	e := newExecEnv(t)
	api := newCIAPI(github.CheckSuccess)
	api.checksErr = fmt.Errorf("%w: status 502", appgithub.ErrTransient)
	e.github = api
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)

	e.clock.Advance(10 * time.Minute)
	e.watchCI()
	e.mustWait(t, id, 1)
	if out := logs.String(); !strings.Contains(out, id.String()) || !strings.Contains(out, "status 502") {
		t.Errorf("logs = %q, want the run and the GitHub error", out)
	}

	e.clock.Advance(20 * time.Minute)
	e.watchCI()
	res := e.mustResume(t, id, 1, "acme/api の c1c1c1c の CI の結果を、30 分の間 GitHub から読めませんでした。")
	if strings.Contains(res.Content, "30 分で終わりませんでした") || res.Summary != "CI の結果を読めなかった" {
		t.Errorf("result = %+v", res)
	}
}

// GitHub が無くても見回り、CI 待ちの run を 30 分で GitHub から読めなかったとして再開し、2 時間を過ぎた run は time_limit で終える。
func TestWatchCI_WithoutGitHub(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)

	e.clock.Advance(30 * time.Minute)
	e.watchCI()
	e.mustResume(t, id, 1, "GitHub から読めませんでした")

	e.resume(t, id, toolUse(3, waitForCICall("tu2")))
	e.mustWait(t, id, 3)
	e.clock.Advance(90*time.Minute + time.Second)
	e.watchCI()
	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonTimeLimit {
		t.Errorf("run = %+v, want failed by time_limit", r)
	}
}

// 1 つの run の見回りが panic しても agent を落とさず、その run を internal_error で終えてコメントし、次の run を見回る。
func TestWatchCI_PanicEndsRunWithInternalError(t *testing.T) {
	e := newExecEnv(t)
	api := newCIAPI(github.CheckSuccess)
	e.github = api
	first := e.newTask(t, "TA", project.VisibilityPublic)
	second := e.newTask(t, "TB", project.VisibilityPublic)
	a := e.park(t, first, ciSHA)
	e.clock.Advance(time.Second)
	b := e.park(t, second, ciSHA)
	calls := 0
	api.OnCall = func() {
		calls++
		if calls == 1 {
			var checks []github.CheckObservation
			_ = checks[0]
		}
	}

	e.watchCI()

	if r := e.run(t, a); !r.State.IsFailed() || r.EndReason != agentrun.ReasonInternalError {
		t.Errorf("first run = %+v, want failed by internal_error", r)
	}
	if got := e.agentComments(t, first); len(got) != 1 || !strings.Contains(got[0], "内部のエラー") {
		t.Errorf("comments = %q", got)
	}
	e.mustResume(t, b, 1, "CI が通りました")
}

// CI 待ちの間に始めてから 2 時間を過ぎたら、time_limit で終えてコメントし、作業場所を消す。
func TestWatchCI_TimeLimitWhileWaiting(t *testing.T) {
	e := newExecEnv(t)
	sb := &fakeSandbox{}
	e.sandbox = sb
	e.github = newCIAPI(github.CheckPending)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)

	e.clock.Advance(2*time.Hour + time.Second)
	e.watchCI()

	if r := e.run(t, id); !r.State.IsFailed() || r.EndReason != agentrun.ReasonTimeLimit {
		t.Errorf("run = %+v, want failed by time_limit", r)
	}
	want := []string{e.mentionAlice() + "時間の上限(2 時間)に達したので、作業を止めました。"}
	if got := e.agentComments(t, tk); !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if got := sb.Removed(); !slices.Equal(got, []agentrun.ID{id}) {
		t.Errorf("removed = %v, want [%v]", got, id)
	}
}

// 見回りが CI を読む間に中止された run は、再開も結果の保存もしない。
func TestWatchCI_SkipsCanceledRun(t *testing.T) {
	e := newExecEnv(t)
	api := newCIAPI(github.CheckSuccess)
	e.github = api
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)
	api.OnCall = func() { e.cancelRun(t, id) }

	e.watchCI()

	if r := e.run(t, id); !r.State.IsCanceled() {
		t.Errorf("state = %s, want canceled", r.State)
	}
	if got := e.toolResults(t, id, 1); len(got) != 0 {
		t.Errorf("tool results = %+v, want none", got)
	}
}

// 同じ run を続けて(1 回目が CI を読む間に 2 回目が割り込んでも)見回っても、結果は 1 件で、後の回は何もしない。
func TestWatchCI_ResumeIsIdempotent(t *testing.T) {
	e := newExecEnv(t)
	api := newCIAPI(github.CheckSuccess)
	e.github = api
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)
	ex := e.executor(&fakeProvider{}, e.tools)
	nested := false
	api.OnCall = func() {
		if !nested {
			nested = true
			ex.WatchCI(context.Background())
		}
	}
	before := len(e.runEvents())

	ex.WatchCI(context.Background())
	ex.WatchCI(context.Background())

	e.mustResume(t, id, 1, "CI が通りました")
	if r := e.run(t, id); r.CIFailures != 0 {
		t.Errorf("ci failures = %d, want 0", r.CIFailures)
	}
	if got := len(e.runEvents()) - before; got != 1 {
		t.Errorf("run events = %d, want 1 (only the first resume)", got)
	}
}

// CI 待ちの run に Run を呼んでも(agent の再起動の後など)、LLM も道具も呼ばずに戻り、待ちは続く。
func TestExecutor_CIWaitSurvivesRestart(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)
	p := &fakeProvider{}
	ran := false
	tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
		"wait_for_ci": func(context.Context, agentrun.Run, appagentrun.ToolCall) (agentrun.ToolResult, error) {
			ran = true
			return agentrun.ToolResult{}, errors.New("must not run")
		},
	}}

	if err := e.executor(p, tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if len(p.Calls()) != 0 || ran {
		t.Errorf("calls = %d, tool ran = %v, want neither", len(p.Calls()), ran)
	}
	e.mustWait(t, id, 1)
}

// CI 待ちの間に届いた追加の依頼は、再開した後の tool_results の手に、CI の結果と一緒に入る。
func TestExecutor_InputDuringWaitDeliveredOnResume(t *testing.T) {
	e := newExecEnv(t)
	e.github = newCIAPI(github.CheckSuccess)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)
	if got := e.appendInput(t, tk, "テストも足してください"); got != id {
		t.Fatalf("appended to %v, want the waiting run %v", got, id)
	}

	e.watchCI()
	p := e.resume(t, id, endTurn(2, "直しました"))

	calls := p.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	last := string(calls[0].Messages[len(calls[0].Messages)-1])
	for _, s := range []string{"追加の依頼が届きました", "テストも足してください", "CI が通りました"} {
		if !strings.Contains(last, s) {
			t.Errorf("last message = %s, want %q", last, s)
		}
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("state = %s, want completed", r.State)
	}
}
