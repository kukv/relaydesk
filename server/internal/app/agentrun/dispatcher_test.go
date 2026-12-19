package appagentrun_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// createCall は CreateOrAppend に渡されたもの。
type createCall struct {
	run    agentrun.Run
	body   string
	author user.ID
	src    agentrun.Source
}

// fakeRepo は CreateOrAppend と Settings だけを持つ Repository のフェイク。ほかのメソッドは呼ばれたら panic する。
type fakeRepo struct {
	appagentrun.Repository
	limit agentrun.TokenLimit
	// reviewer はワークスペースのレビュー役(ゼロ値はなし)。
	reviewer agent.ID
	calls    []createCall
	// runs は CreateRun に渡されたもの。busy なら CreateRun は足さずに false を返す。
	runs []createCall
	busy bool
}

func (f *fakeRepo) CreateRun(_ context.Context, r agentrun.Run, body string, author user.ID, src agentrun.Source) (bool, error) {
	if f.busy {
		return false, nil
	}
	f.runs = append(f.runs, createCall{run: r, body: body, author: author, src: src})
	return true, nil
}

func (f *fakeRepo) CreateOrAppend(_ context.Context, r agentrun.Run, body string, author user.ID, src agentrun.Source) (agentrun.ID, bool, error) {
	f.calls = append(f.calls, createCall{run: r, body: body, author: author, src: src})
	return r.ID, true, nil
}

func (f *fakeRepo) Settings(context.Context, workspace.ID) (agentrun.Settings, error) {
	s := agentrun.DefaultSettings()
	s.RunTokenLimit = f.limit
	s.Reviewer = f.reviewer
	return s, nil
}

type fakeAgents map[agent.ID]agent.Agent

func (f fakeAgents) Find(_ context.Context, ws workspace.ID, id agent.ID) (agent.Agent, error) {
	a, ok := f[id]
	if !ok || a.WorkspaceID != ws {
		return agent.Agent{}, fmt.Errorf("%w: agent", domain.ErrNotFound)
	}
	return a, nil
}

type fakeProjects map[project.ID]project.Project

func (f fakeProjects) Find(_ context.Context, _ access.WorkspaceScope, id project.ID) (project.Project, error) {
	p, ok := f[id]
	if !ok {
		return project.Project{}, fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	return p, nil
}

func agentMention(a agent.Agent) mention.Mention {
	return mention.Mention{Kind: mention.KindAgent, ID: uuid.UUID(a.ID)}
}

func TestDispatcher_Mentioned(t *testing.T) {
	ctx := context.Background()
	ws := workspace.ID(uuid.New())
	requester := user.NewID()
	public := project.Project{ID: project.NewID(), WorkspaceID: ws, Visibility: project.VisibilityPublic}
	private := project.Project{ID: project.NewID(), WorkspaceID: ws, Visibility: project.VisibilityPrivate}
	newAgent := func(ws workspace.ID, model agent.Model) agent.Agent {
		return agent.Agent{ID: agent.NewID(), WorkspaceID: ws, Model: model}
	}
	coder := newAgent(ws, agent.ModelSonnet55)
	other := newAgent(ws, agent.DefaultModel)
	foreign := newAgent(workspace.ID(uuid.New()), agent.DefaultModel)
	limit, err := agentrun.NewTokenLimit(300_000)
	if err != nil {
		t.Fatal(err)
	}
	scopeOf := func(p project.Project) access.ProjectScope {
		return access.GrantProject(access.GrantWorkspace(uuid.UUID(ws), requester.Principal(), access.RoleMember), uuid.UUID(p.ID), access.ProjectRoleParticipant)
	}
	taskIn := func(p project.Project) task.Task {
		return task.Task{ID: task.NewID(), WorkspaceID: ws, ProjectID: p.ID}
	}
	human := activity.ByPrincipal(requester.Principal())
	byAgent, err := activity.ByAgent(other.Principal(), requester.Principal())
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		by   activity.Actor
		p    project.Project
		ms   []mention.Mention
		want []agent.Agent
	}{
		{"人がエージェントをメンションする", human, public, []mention.Mention{agentMention(coder)}, []agent.Agent{coder}},
		{"ルールの行為者", activity.ByRule(uuid.New()), public, []mention.Mention{agentMention(coder)}, nil},
		{"エージェントの行為者", byAgent, public, []mention.Mention{agentMention(coder)}, nil},
		{"人とチームのメンション", human, public, []mention.Mention{
			{Kind: mention.KindUser, ID: uuid.UUID(requester)}, {Kind: mention.KindTeam, ID: uuid.New()},
		}, nil},
		{"エージェントが無い", human, public, []mention.Mention{{Kind: mention.KindAgent, ID: uuid.New()}}, nil},
		{"別のワークスペースのエージェント", human, public, []mention.Mention{agentMention(foreign)}, nil},
		{"非公開で参加者でない", human, private, []mention.Mention{agentMention(coder)}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{limit: limit}
			rec := &apptest.Recorder{}
			d := appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
				Repo: repo, Agents: fakeAgents{coder.ID: coder, other.ID: other, foreign.ID: foreign},
				Projects: fakeProjects{public.ID: public, private.ID: private}, Events: rec,
			})
			tk := taskIn(tt.p)
			if err := d.Mentioned(ctx, scopeOf(tt.p), tt.by, tk, tt.ms, agentrun.SourceComment, "本文", nil); err != nil {
				t.Fatal(err)
			}
			if len(repo.calls) != len(tt.want) {
				t.Fatalf("CreateOrAppend calls = %d, want %d", len(repo.calls), len(tt.want))
			}
			for i, a := range tt.want {
				c := repo.calls[i]
				if c.run.AgentID != a.ID || c.run.Model != a.Model || c.run.TokenLimit != limit || c.run.TaskID != tk.ID ||
					c.run.Requester != requester || c.author != requester || c.src != agentrun.SourceComment || c.body != "本文" {
					t.Errorf("call[%d] = %+v", i, c)
				}
				want := app.AgentRunChanged{WorkspaceID: ws, ProjectID: tt.p.ID, TaskID: tk.ID, RunID: c.run.ID}
				if ev := rec.Events(); len(ev) != len(tt.want) || ev[i] != want {
					t.Errorf("events = %v, want %v at %d", ev, want, i)
				}
			}
			if len(tt.want) == 0 && len(rec.Events()) != 0 {
				t.Errorf("events = %v, want none", rec.Events())
			}
		})
	}
}

// 1 つの本文で複数のエージェントをメンションしたら、エージェントの ID の昇順に CreateOrAppend を呼ぶ。別の順で
// メンションした 2 つの書き込みが、互いの run の行を逆の順に待ってデッドロックしないため。
func TestDispatcher_MentionedInAgentIDOrder(t *testing.T) {
	ws := workspace.ID(uuid.New())
	requester := user.NewID()
	p := project.Project{ID: project.NewID(), WorkspaceID: ws, Visibility: project.VisibilityPublic}
	agents := fakeAgents{}
	var ms []mention.Mention
	for range 5 {
		a := agent.Agent{ID: agent.NewID(), WorkspaceID: ws, Model: agent.DefaultModel}
		agents[a.ID] = a
		// 新しい ID(大きい)を前に置き、出てきた順が ID の降順になるようにする。
		ms = append([]mention.Mention{agentMention(a)}, ms...)
	}
	repo := &fakeRepo{limit: agentrun.DefaultTokenLimit()}
	d := appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
		Repo: repo, Agents: agents, Projects: fakeProjects{p.ID: p}, Events: &apptest.Recorder{},
	})
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(ws), requester.Principal(), access.RoleMember), uuid.UUID(p.ID), access.ProjectRoleParticipant)
	tk := task.Task{ID: task.NewID(), WorkspaceID: ws, ProjectID: p.ID}
	if err := d.Mentioned(context.Background(), ps, activity.ByPrincipal(requester.Principal()), tk, ms, agentrun.SourceTaskBody, "x", nil); err != nil {
		t.Fatal(err)
	}
	if len(repo.calls) != len(ms) {
		t.Fatalf("calls = %d, want %d", len(repo.calls), len(ms))
	}
	for i := 1; i < len(repo.calls); i++ {
		prev, cur := uuid.UUID(repo.calls[i-1].run.AgentID), uuid.UUID(repo.calls[i].run.AgentID)
		if bytes.Compare(prev[:], cur[:]) >= 0 {
			t.Fatalf("calls are not in ascending agent ID order: %v then %v", prev, cur)
		}
	}
}

// newOverrideEnv は公開プロジェクトのタスクと、Opus・high のエージェント a・b を持つ Dispatcher を組む。
func newOverrideEnv(t *testing.T) (*appagentrun.Dispatcher, *fakeRepo, access.ProjectScope, activity.Actor, task.Task, agent.Agent, agent.Agent) {
	t.Helper()
	ws := workspace.ID(uuid.New())
	requester := user.NewID()
	p := project.Project{ID: project.NewID(), WorkspaceID: ws, Visibility: project.VisibilityPublic}
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: ws, Model: agent.ModelOpus55, Effort: agent.EffortHigh}
	b := agent.Agent{ID: agent.NewID(), WorkspaceID: ws, Model: agent.ModelOpus55, Effort: agent.EffortHigh}
	repo := &fakeRepo{limit: agentrun.DefaultTokenLimit()}
	d := appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
		Repo: repo, Agents: fakeAgents{a.ID: a, b.ID: b}, Projects: fakeProjects{p.ID: p}, Events: &apptest.Recorder{},
	})
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(ws), requester.Principal(), access.RoleMember), uuid.UUID(p.ID), access.ProjectRoleParticipant)
	tk := task.Task{ID: task.NewID(), WorkspaceID: ws, ProjectID: p.ID}
	return d, repo, ps, activity.ByPrincipal(requester.Principal()), tk, a, b
}

// メンションしたエージェントの指定があれば、立てる run のモデル・effort・モードはその値になる。
func TestMentionedAppliesOverride(t *testing.T) {
	d, repo, ps, by, tk, a, _ := newOverrideEnv(t)
	o := map[agent.ID]agentrun.Override{a.ID: {Model: agent.ModelHaiku55, Effort: agent.EffortLow, Mode: agentrun.ModeExplore}}
	if err := d.Mentioned(context.Background(), ps, by, tk, []mention.Mention{agentMention(a)}, agentrun.SourceComment, "x", o); err != nil {
		t.Fatal(err)
	}
	if len(repo.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(repo.calls))
	}
	if r := repo.calls[0].run; r.Model != agent.ModelHaiku55 || r.Effort != agent.EffortLow || r.Mode != agentrun.ModeExplore {
		t.Errorf("run = %s/%s/%s, want haiku/low/explore", r.Model, r.Effort, r.Mode)
	}
}

// 本文にメンションの無いエージェントの指定は無視する(run を立てない)。メンションのあるエージェントは既定の値で立つ。
func TestMentionedIgnoresOverrideForUnmentionedAgent(t *testing.T) {
	d, repo, ps, by, tk, a, b := newOverrideEnv(t)
	o := map[agent.ID]agentrun.Override{b.ID: {Model: agent.ModelHaiku55, Effort: agent.EffortLow, Mode: agentrun.ModeExplore}}
	if err := d.Mentioned(context.Background(), ps, by, tk, []mention.Mention{agentMention(a)}, agentrun.SourceComment, "x", o); err != nil {
		t.Fatal(err)
	}
	if len(repo.calls) != 1 || repo.calls[0].run.AgentID != a.ID {
		t.Fatalf("calls = %+v, want only a", repo.calls)
	}
	if r := repo.calls[0].run; r.Model != agent.ModelOpus55 || r.Effort != agent.EffortHigh || r.Mode != agentrun.ModeEdit {
		t.Errorf("run = %s/%s/%s, want opus/high/edit", r.Model, r.Effort, r.Mode)
	}
}

// モードの指定が無いコメントのメンションは、そのエージェントがワークスペースのレビュー役なら review、ほかは edit で run を立てる。
// レビュー役でも、モードを指定すればその値になる(モデルだけの指定では、モードは既定のまま review)。
func TestMentioned_ReviewerDefaultsToReview(t *testing.T) {
	d, repo, ps, by, tk, reviewer, other := newOverrideEnv(t)
	repo.reviewer = reviewer.ID
	for _, tt := range []struct {
		name string
		a    agent.Agent
		o    map[agent.ID]agentrun.Override
		want agentrun.Mode
	}{
		{"レビュー役・指定なし", reviewer, nil, agentrun.ModeReview},
		{"レビュー役・edit を指定", reviewer, map[agent.ID]agentrun.Override{reviewer.ID: {Mode: agentrun.ModeEdit}}, agentrun.ModeEdit},
		{"レビュー役・explore を指定", reviewer, map[agent.ID]agentrun.Override{reviewer.ID: {Mode: agentrun.ModeExplore}}, agentrun.ModeExplore},
		{"レビュー役・モデルだけを指定", reviewer, map[agent.ID]agentrun.Override{reviewer.ID: {Model: agent.ModelHaiku55}}, agentrun.ModeReview},
		{"レビュー役でないエージェント", other, nil, agentrun.ModeEdit},
		{"レビュー役でない・review を指定", other, map[agent.ID]agentrun.Override{other.ID: {Mode: agentrun.ModeReview}}, agentrun.ModeReview},
	} {
		repo.calls = nil
		if err := d.Mentioned(context.Background(), ps, by, tk, []mention.Mention{agentMention(tt.a)}, agentrun.SourceComment, "x", tt.o); err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if len(repo.calls) != 1 || repo.calls[0].run.Mode != tt.want {
			t.Errorf("%s: calls = %+v, want mode %s", tt.name, repo.calls, tt.want)
		}
	}

	// レビュー役が無いワークスペースでは、どのエージェントも edit。
	repo.reviewer, repo.calls = agent.ID{}, nil
	if err := d.Mentioned(context.Background(), ps, by, tk, []mention.Mention{agentMention(reviewer)}, agentrun.SourceComment, "x", nil); err != nil {
		t.Fatal(err)
	}
	if len(repo.calls) != 1 || repo.calls[0].run.Mode != agentrun.ModeEdit {
		t.Errorf("no reviewer: calls = %+v, want edit", repo.calls)
	}
}

// タスクの本文のメンションでは、レビュー役でも既定は edit のまま(新しいタスクには、まだレビューする PR が無い)。
func TestMentioned_TaskBodyReviewerDefaultsToEdit(t *testing.T) {
	d, repo, ps, by, tk, reviewer, _ := newOverrideEnv(t)
	repo.reviewer = reviewer.ID
	if err := d.Mentioned(context.Background(), ps, by, tk, []mention.Mention{agentMention(reviewer)}, agentrun.SourceTaskBody, "x", nil); err != nil {
		t.Fatal(err)
	}
	if len(repo.calls) != 1 || repo.calls[0].run.Mode != agentrun.ModeEdit {
		t.Errorf("calls = %+v, want mode edit", repo.calls)
	}
}

// StartAutomation は、依頼者をサービスアカウントにした edit の自動化の run を、依頼文をそのまま出どころ automation で立てる。
// トークンの上限はワークスペースの設定。終わっていない run があって立てられなければ ErrConflict、無いエージェントは ErrNotFound。
func TestDispatcher_StartAutomation(t *testing.T) {
	ctx := context.Background()
	ws := workspace.ID(uuid.New())
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: ws, Model: agent.DefaultModel, Effort: agent.DefaultEffort}
	tk := task.Task{ID: task.NewID(), WorkspaceID: ws, ProjectID: project.NewID()}
	limit, _ := agentrun.NewTokenLimit(500_000)
	repo := &fakeRepo{limit: limit}
	rec := &apptest.Recorder{}
	d := appagentrun.NewDispatcher(appagentrun.DispatcherDeps{Repo: repo, Agents: fakeAgents{a.ID: a}, Events: rec})
	sa := user.NewID()

	if err := d.StartAutomation(ctx, tk, a.ID, sa, "直してください"); err != nil {
		t.Fatal(err)
	}
	if ev := rec.Events(); len(ev) != 1 {
		t.Errorf("events = %+v, want the run change", ev)
	}
	if len(repo.runs) != 1 {
		t.Fatalf("runs = %+v", repo.runs)
	}
	c := repo.runs[0]
	if !c.run.IsAutomated() || !c.run.Mode.IsEdit() || c.run.Requester != sa || c.author != sa || c.body != "直してください" ||
		!c.src.IsAutomation() || c.run.TokenLimit != limit || c.run.TaskID != tk.ID || c.run.AgentID != a.ID {
		t.Errorf("run = %+v", c)
	}

	repo.busy = true
	if err := d.StartAutomation(ctx, tk, a.ID, sa, "直してください"); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("busy err = %v, want ErrConflict", err)
	}
	if err := d.StartAutomation(ctx, tk, agent.NewID(), sa, "直してください"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown agent err = %v, want ErrNotFound", err)
	}
}
