package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// runFixture は run の表だけを使う(agents・tasks への外部キーは無いので、ID は作るだけ)。
type runFixture struct {
	gdb       *gorm.DB
	repo      *db.AgentRunRepository
	ws        workspace.ID
	proj      project.ID
	task      task.ID
	agent     agent.ID
	requester user.ID
}

func newRunFixture(t *testing.T) runFixture {
	t.Helper()
	gdb := dbtest.New(t)
	return runFixture{
		gdb: gdb, repo: db.NewAgentRunRepository(gdb),
		ws: workspace.NewID(), proj: project.NewID(), task: task.NewID(), agent: agent.NewID(), requester: user.NewID(),
	}
}

func (f runFixture) newRun() agentrun.Run {
	return agentrun.Run{
		ID: agentrun.NewID(), WorkspaceID: f.ws, ProjectID: f.proj, TaskID: f.task, AgentID: f.agent, Requester: f.requester,
		Model: agent.DefaultModel, Effort: agent.DefaultEffort, Mode: agentrun.ModeEdit, State: agentrun.StateQueued, TokenLimit: agentrun.DefaultTokenLimit(),
	}
}

func (f runFixture) inputs(t *testing.T, id agentrun.ID) []agentrun.Input {
	t.Helper()
	in, err := f.repo.PendingInputs(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func (f runFixture) countRuns(t *testing.T) int64 {
	t.Helper()
	var n int64
	if err := f.gdb.Table("agent_runs").Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// 実行中の run を 1 つに限る部分一意の索引が、WHERE 付きで作られている(ON CONFLICT がこの索引を的にする)。
func TestAgentRunRepository_ActiveIndex(t *testing.T) {
	gdb := dbtest.New(t)
	var def string
	if err := gdb.Raw("SELECT indexdef FROM pg_indexes WHERE indexname = 'idx_agent_runs_active'").Scan(&def).Error; err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"UNIQUE", "(task_id, agent_id)", "WHERE", "'queued'", "'running'"} {
		if !strings.Contains(def, want) {
			t.Errorf("indexdef = %q, want %q", def, want)
		}
	}
}

func TestAgentRunRepository_CreateOrAppend(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	other := user.NewID()

	first := f.newRun()
	id, created, err := f.repo.CreateOrAppend(ctx, first, "最初", f.requester, agentrun.SourceTaskBody)
	if err != nil || !created || id != first.ID {
		t.Fatalf("first = %v, %v, %v", id, created, err)
	}
	got, err := f.repo.Find(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, first) {
		t.Errorf("got %+v, want %+v", got, first)
	}

	id2, created, err := f.repo.CreateOrAppend(ctx, f.newRun(), "追加", other, agentrun.SourceComment)
	if err != nil || created || id2 != first.ID {
		t.Fatalf("second = %v, %v, %v", id2, created, err)
	}
	want := []agentrun.Input{
		{RunID: first.ID, Seq: 0, Author: f.requester, Source: agentrun.SourceTaskBody, Body: "最初"},
		{RunID: first.ID, Seq: 1, Author: other, Source: agentrun.SourceComment, Body: "追加"},
	}
	if in := f.inputs(t, first.ID); !reflect.DeepEqual(in, want) {
		t.Errorf("inputs = %+v", in)
	}

	ended, err := got.End(agentrun.ReasonCompleted, time.Now().UTC().Truncate(time.Microsecond))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, ended); err != nil {
		t.Fatal(err)
	}
	third := f.newRun()
	id3, created, err := f.repo.CreateOrAppend(ctx, third, "次", f.requester, agentrun.SourceComment)
	if err != nil || !created || id3 != third.ID {
		t.Fatalf("third = %v, %v, %v", id3, created, err)
	}
	if in := f.inputs(t, third.ID); len(in) != 1 || in[0].Seq != 0 || in[0].Body != "次" {
		t.Errorf("third inputs = %+v", in)
	}
}

func TestAgentRunRepository_CreateOrAppendConcurrent(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	tx := db.Tx{DB: f.gdb}

	var ids [2]agentrun.ID
	var created [2]bool
	start := make(chan struct{})
	var g errgroup.Group
	for i := range 2 {
		g.Go(func() error {
			<-start
			return tx.InTx(ctx, func(ctx context.Context) error {
				var err error
				ids[i], created[i], err = f.repo.CreateOrAppend(ctx, f.newRun(), "依頼", f.requester, agentrun.SourceComment)
				return err
			})
		})
	}
	close(start)
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if ids[0] != ids[1] || created[0] == created[1] {
		t.Fatalf("ids = %v, created = %v", ids, created)
	}
	if n := f.countRuns(t); n != 1 {
		t.Errorf("runs = %d", n)
	}
	in := f.inputs(t, ids[0])
	if len(in) != 2 || in[0].Seq != 0 || in[1].Seq != 1 {
		t.Errorf("inputs = %+v", in)
	}
}

// waitBlocked は、ほかの接続がロックを待つまで待つ。
func waitBlocked(t *testing.T, gdb *gorm.DB) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var n int64
		err := gdb.Raw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").
			Scan(&n).Error
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no transaction is waiting for a lock")
}

// 1 つ目のトランザクションが run を押さえて終わらせる間に、2 つ目が CreateOrAppend を始める。1 つ目のコミットの後、
// 2 つ目は新しい run を作り、依頼はその seq 0 になる。saveFirst は、2 つ目が待ち始める前に終わらせておくか。
func TestAgentRunRepository_CreateOrAppendAfterEnd(t *testing.T) {
	for _, saveFirst := range []bool{true, false} {
		name := "save then wait"
		if !saveFirst {
			name = "wait then save"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newRunFixture(t)
			tx := db.Tx{DB: f.gdb}
			run := f.newRun()
			if _, _, err := f.repo.CreateOrAppend(ctx, run, "最初", f.requester, agentrun.SourceTaskBody); err != nil {
				t.Fatal(err)
			}

			locked := make(chan struct{})
			release := make(chan struct{})
			var g errgroup.Group
			g.Go(func() error {
				return tx.InTx(ctx, func(ctx context.Context) error {
					r, err := f.repo.FindForUpdate(ctx, run.ID)
					if err != nil {
						return err
					}
					end := func() error {
						ended, err := r.End(agentrun.ReasonCompleted, time.Now())
						if err != nil {
							return err
						}
						return f.repo.Save(ctx, ended)
					}
					if saveFirst {
						if err := end(); err != nil {
							return err
						}
					}
					close(locked)
					<-release
					if !saveFirst {
						return end()
					}
					return nil
				})
			})
			<-locked

			second := f.newRun()
			var gotID agentrun.ID
			var created bool
			g.Go(func() error {
				return tx.InTx(ctx, func(ctx context.Context) error {
					var err error
					gotID, created, err = f.repo.CreateOrAppend(ctx, second, "追加", f.requester, agentrun.SourceComment)
					return err
				})
			})
			waitBlocked(t, f.gdb)
			close(release)
			if err := g.Wait(); err != nil {
				t.Fatal(err)
			}
			if !created || gotID != second.ID {
				t.Fatalf("got %v, %v", gotID, created)
			}
			if in := f.inputs(t, second.ID); len(in) != 1 || in[0].Seq != 0 || in[0].Body != "追加" {
				t.Errorf("inputs = %+v", in)
			}
			if in := f.inputs(t, run.ID); len(in) != 1 {
				t.Errorf("first run inputs = %+v", in)
			}
		})
	}
}

// 要約の入った compaction の手があれば、最後のその手から後だけを読む(API はそれより前を使わないので、読まず送らない)。
func TestAgentRunRepository_StepsFromLastCompaction(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.newRun()
	if _, _, err := f.repo.CreateOrAppend(ctx, run, "依頼", f.requester, agentrun.SourceTaskBody); err != nil {
		t.Fatal(err)
	}
	seqs := func() []int {
		t.Helper()
		got, err := f.repo.Steps(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := []int{}
		for _, s := range got {
			out = append(out, s.Seq)
		}
		return out
	}
	user := json.RawMessage(`{"role":"user","content":"x"}`)
	asst := json.RawMessage(`{"message":{"role":"assistant","content":[]}}`)
	steps := []agentrun.Step{
		{RunID: run.ID, Seq: 0, Kind: agentrun.StepPrompt, Content: user},
		{RunID: run.ID, Seq: 1, Kind: agentrun.StepAssistant, Content: asst},
		{RunID: run.ID, Seq: 2, Kind: agentrun.StepToolResults, Content: user},
	}
	for _, s := range steps {
		if err := f.repo.AppendStep(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if got := seqs(); !slices.Equal(got, []int{0, 1, 2}) {
		t.Errorf("compaction が無いとき = %v, want all", got)
	}
	steps = []agentrun.Step{
		{RunID: run.ID, Seq: 3, Kind: agentrun.StepAssistant, Content: asst, Compacted: true},
		{RunID: run.ID, Seq: 4, Kind: agentrun.StepToolResults, Content: user},
		{RunID: run.ID, Seq: 5, Kind: agentrun.StepAssistant, Content: asst, Compacted: true},
		{RunID: run.ID, Seq: 6, Kind: agentrun.StepToolResults, Content: user},
	}
	for _, s := range steps {
		if err := f.repo.AppendStep(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if got := seqs(); !slices.Equal(got, []int{5, 6}) {
		t.Errorf("Steps = %v, want [5 6]", got)
	}
}

func TestAgentRunRepository_Steps(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.newRun()
	if _, _, err := f.repo.CreateOrAppend(ctx, run, "依頼", f.requester, agentrun.SourceTaskBody); err != nil {
		t.Fatal(err)
	}
	steps := []agentrun.Step{
		{
			RunID: run.ID, Seq: 1, Kind: agentrun.StepAssistant, Content: json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"はい"}]}`),
			Usage:   agentrun.Usage{Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4},
			Context: agentrun.Usage{Input: 5, CacheWrite: 6, CacheRead: 7, Output: 8},
		},
		{RunID: run.ID, Seq: 0, Kind: agentrun.StepPrompt, Content: json.RawMessage(`{"role":"user","content":"やって"}`)},
	}
	for _, s := range steps {
		if err := f.repo.AppendStep(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// 重複はトランザクションを中断させない。
	err := db.Tx{DB: f.gdb}.InTx(ctx, func(ctx context.Context) error {
		if err := f.repo.AppendStep(ctx, agentrun.Step{RunID: run.ID, Seq: 1, Kind: agentrun.StepAssistant, Content: json.RawMessage(`{}`)}); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("duplicate = %v", err)
		}
		_, err := f.repo.Steps(ctx, run.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := f.repo.Steps(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Seq != 0 || got[1].Seq != 1 {
		t.Fatalf("steps = %+v", got)
	}
	for i, want := range []agentrun.Step{steps[1], steps[0]} {
		if !jsonEqual(t, got[i].Content, want.Content) {
			t.Errorf("content[%d] = %s, want %s", i, got[i].Content, want.Content)
		}
		got[i].Content, want.Content = nil, nil
		if !reflect.DeepEqual(got[i], want) {
			t.Errorf("step[%d] = %+v, want %+v", i, got[i], want)
		}
	}
}

func jsonEqual(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}

func TestAgentRunRepository_ToolResultsAndInputs(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.newRun()
	for _, body := range []string{"a", "b", "c"} {
		if _, _, err := f.repo.CreateOrAppend(ctx, run, body, f.requester, agentrun.SourceComment); err != nil {
			t.Fatal(err)
		}
	}

	res := agentrun.ToolResult{RunID: run.ID, StepSeq: 1, ToolUseID: "toolu_1", Tool: "read_task", IsError: true, Content: "中身", Summary: "要約"}
	if err := f.repo.SaveToolResult(ctx, res); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.SaveToolResult(ctx, res); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate = %v", err)
	}
	other := res
	other.StepSeq = 3
	if err := f.repo.SaveToolResult(ctx, other); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.ToolResults(ctx, run.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != res {
		t.Errorf("results = %+v", got)
	}

	if err := f.repo.ConsumeInputs(ctx, run.ID, 1, 0); err != nil {
		t.Fatal(err)
	}
	if in := f.inputs(t, run.ID); len(in) != 1 || in[0].Seq != 2 || in[0].Body != "c" {
		t.Errorf("pending = %+v", in)
	}
}

func TestAgentRunRepository_CancelActiveForAgent(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)

	active := f.newRun()
	done := f.newRun()
	done.TaskID = task.NewID()
	otherAgent := f.newRun()
	otherAgent.AgentID = agent.NewID()
	otherWS := f.newRun()
	otherWS.WorkspaceID = workspace.NewID()
	otherWS.TaskID = task.NewID() // タスクの ID はワークスペースをまたいで一意。
	for _, r := range []agentrun.Run{active, done, otherAgent, otherWS} {
		if _, _, err := f.repo.CreateOrAppend(ctx, r, "依頼", f.requester, agentrun.SourceComment); err != nil {
			t.Fatal(err)
		}
	}
	started, err := active.Start(now)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, started); err != nil {
		t.Fatal(err)
	}
	completed, _ := done.End(agentrun.ReasonCompleted, now)
	if err := f.repo.Save(ctx, completed); err != nil {
		t.Fatal(err)
	}

	got, err := f.repo.CancelActiveForAgent(ctx, f.ws, f.agent, now)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := started.End(agentrun.ReasonAgentDeleted, now)
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("canceled = %+v, want %+v", got, want)
	}
	for _, c := range []struct {
		id   agentrun.ID
		want agentrun.Run
	}{{active.ID, want}, {done.ID, completed}, {otherAgent.ID, otherAgent}, {otherWS.ID, otherWS}} {
		r, err := f.repo.Find(ctx, c.id)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(r, c.want) {
			t.Errorf("run = %+v, want %+v", r, c.want)
		}
	}
}

func TestAgentRunRepository_ListForTask(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	now := time.Now().UTC()

	older := f.newRun()
	if _, _, err := f.repo.CreateOrAppend(ctx, older, "1", f.requester, agentrun.SourceComment); err != nil {
		t.Fatal(err)
	}
	ended, _ := older.End(agentrun.ReasonCompleted, now)
	if err := f.repo.Save(ctx, ended); err != nil {
		t.Fatal(err)
	}
	newer := f.newRun()
	if _, _, err := f.repo.CreateOrAppend(ctx, newer, "2", f.requester, agentrun.SourceComment); err != nil {
		t.Fatal(err)
	}
	res := agentrun.ToolResult{RunID: older.ID, StepSeq: 1, ToolUseID: "toolu_1", Tool: "post_comment", Content: "長い中身", Summary: "コメントした"}
	if err := f.repo.SaveToolResult(ctx, res); err != nil {
		t.Fatal(err)
	}
	otherTask := f.newRun()
	otherTask.TaskID = task.NewID()
	if _, _, err := f.repo.CreateOrAppend(ctx, otherTask, "3", f.requester, agentrun.SourceComment); err != nil {
		t.Fatal(err)
	}

	who := principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(f.requester)}
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(f.ws), who, access.RoleMember), uuid.UUID(f.proj), access.ProjectRoleParticipant)
	got, err := f.repo.ListForTask(ctx, ps, f.task)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Run.ID != newer.ID || got[1].Run.ID != older.ID {
		t.Fatalf("records = %+v", got)
	}
	if got[0].CreatedAt.IsZero() || len(got[0].Steps) != 0 {
		t.Errorf("newer = %+v", got[0])
	}
	summary := res
	summary.Content = ""
	if len(got[1].Steps) != 1 || got[1].Steps[0].ToolResult != summary || got[1].Steps[0].At.IsZero() {
		t.Errorf("older steps = %+v", got[1].Steps)
	}

	otherPS := access.GrantProject(access.GrantWorkspace(uuid.New(), who, access.RoleMember), uuid.UUID(f.proj), access.ProjectRoleParticipant)
	got, err = f.repo.ListForTask(ctx, otherPS, f.task)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("other workspace = %+v, %v", got, err)
	}

	if _, err := f.repo.FindInScope(ctx, ps.Workspace(), older.ID); err != nil {
		t.Errorf("find in scope = %v", err)
	}

	// 質問は run ごとに、書いた順に付く。無ければ空。
	first := agentrun.Question{RunID: older.ID, AgentID: older.AgentID, CommentID: comment.NewID(), Options: []string{"はい", "いいえ"}}
	second := agentrun.Question{RunID: older.ID, AgentID: older.AgentID, CommentID: comment.NewID()}
	for _, q := range []agentrun.Question{second, first} {
		if err := f.repo.SaveQuestion(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	got, err = f.repo.ListForTask(ctx, ps, f.task)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agentrun.Question{second, first}; !reflect.DeepEqual(got[1].Questions, want) {
		t.Errorf("older questions = %+v, want %+v", got[1].Questions, want)
	}
	if len(got[0].Questions) != 0 {
		t.Errorf("newer questions = %+v, want none", got[0].Questions)
	}
	if _, err := f.repo.FindInScope(ctx, otherPS.Workspace(), older.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("find in other scope = %v", err)
	}
}

func TestAgentRunRepository_Settings(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	got, err := f.repo.Settings(ctx, f.ws)
	if err != nil || got != agentrun.DefaultSettings() {
		t.Fatalf("default = %+v, %v", got, err)
	}
	who := principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(f.requester)}
	scope := access.GrantWorkspace(uuid.UUID(f.ws), who, access.RoleAdmin)
	for _, v := range []struct {
		limit, budget int64
		concurrent    int
	}{{500_000, 5_000_000, 1}, {700_000, 30_000_000, 4}} {
		want := settingsOf(t, v.limit, v.concurrent, v.budget)
		if err := f.repo.SaveSettings(ctx, scope, want); err != nil {
			t.Fatal(err)
		}
		got, err := f.repo.Settings(ctx, f.ws)
		if err != nil || got != want {
			t.Errorf("saved = %+v, %v, want %+v", got, err, want)
		}
	}
	if got, err := f.repo.Settings(ctx, workspace.NewID()); err != nil || got != agentrun.DefaultSettings() {
		t.Errorf("other workspace = %+v, %v", got, err)
	}
}

func settingsOf(t *testing.T, limit int64, concurrent int, budget int64) agentrun.Settings {
	t.Helper()
	l, err := agentrun.NewTokenLimit(limit)
	if err != nil {
		t.Fatal(err)
	}
	c, err := agentrun.NewMaxConcurrentRuns(concurrent)
	if err != nil {
		t.Fatal(err)
	}
	b, err := agentrun.NewMonthlyTokenBudget(budget)
	if err != nil {
		t.Fatal(err)
	}
	return agentrun.Settings{RunTokenLimit: l, MaxConcurrentRuns: c, MonthlyTokenBudget: b, MaxReviewLines: agentrun.DefaultMaxReviewLines()}
}

// 月の使用量は、ワークスペースと月(UTC の月初)ごとに重み付きの値を足し込む。
func TestAgentRunRepository_MonthlyUsage(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	dec := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	u := agentrun.Usage{Input: 1_000, CacheRead: 100, Output: 10} // 重み付きで 1,020
	for _, m := range []time.Time{dec, dec, nov} {
		if err := f.repo.AddMonthlyUsage(ctx, f.ws, m, u); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		ws    workspace.ID
		month time.Time
		want  int64
	}{{f.ws, dec, 2_040}, {f.ws, nov, 1_020}, {f.ws, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), 0}, {workspace.NewID(), dec, 0}} {
		if got, err := f.repo.MonthlyUsage(ctx, c.ws, c.month); err != nil || got != c.want {
			t.Errorf("usage(%v, %v) = %d, %v, want %d", c.ws, c.month, got, err, c.want)
		}
	}
}

// Ready はワークスペースごとに実行中を先、次に作成順で順位を付け、同時実行数(設定が無ければ 2)以内のものだけを、
// 実行中を先 → 順位 → 作成順で返す。滞留のある 2 つのワークスペースがあっても、3 つ目のワークスペースの 1 件目が拾われる。
func TestAgentRunRepository_ReadyIsFairAcrossWorkspaces(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	wsA, wsB, wsC := workspace.NewID(), workspace.NewID(), workspace.NewID()
	who := principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(f.requester)}
	if err := f.repo.SaveSettings(ctx, access.GrantWorkspace(uuid.UUID(wsB), who, access.RoleAdmin), settingsOf(t, 2_000_000, 1, 20_000_000)); err != nil {
		t.Fatal(err)
	}
	queue := func(ws workspace.ID) agentrun.ID {
		r := f.newRun()
		r.WorkspaceID, r.TaskID = ws, task.NewID()
		if _, _, err := f.repo.CreateOrAppend(ctx, r, "依頼", f.requester, agentrun.SourceComment); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	a1, a2, a3 := queue(wsA), queue(wsA), queue(wsA)
	b1, _, _ := queue(wsB), queue(wsB), queue(wsB)
	c1 := queue(wsC)

	// A は設定が無いので 2 件まで、B は 1 件まで。
	got, err := f.repo.Ready(ctx, 4, 100)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agentrun.ID{a1, b1, c1, a2}; !reflect.DeepEqual(got, want) {
		t.Errorf("ready = %v, want %v", got, want)
	}

	// 実行中の run は順位でも全体でも先に来る。
	r, err := f.repo.Find(ctx, a3)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = r.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, r); err != nil {
		t.Fatal(err)
	}
	got, err = f.repo.Ready(ctx, 4, 100)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agentrun.ID{a3, b1, c1, a1}; !reflect.DeepEqual(got, want) {
		t.Errorf("ready with a running run = %v, want %v", got, want)
	}
}

// queueIn はワークスペース ws の別のタスクに待機の run を足す。
func (f runFixture) queueIn(t *testing.T, ws workspace.ID) agentrun.Run {
	t.Helper()
	r := f.newRun()
	r.WorkspaceID, r.TaskID = ws, task.NewID()
	if _, _, err := f.repo.CreateOrAppend(context.Background(), r, "依頼", f.requester, agentrun.SourceComment); err != nil {
		t.Fatal(err)
	}
	return r
}

// startRun は待機の run r を実行中にして保存する。
func (f runFixture) startRun(t *testing.T, r agentrun.Run) agentrun.Run {
	t.Helper()
	started, err := r.Start(time.Now().UTC().Truncate(time.Microsecond))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(context.Background(), started); err != nil {
		t.Fatal(err)
	}
	return started
}

// Pod を持ちうる run(実行中と CI 待ち)がクラスタ全体で枠に達していれば、待機の run は拾わない。CI 待ちの run が終わって
// 枠が 1 つ空けば、待機の run を古い方から 1 件だけ拾う。確認待ちの run は Pod を消しているので枠を取らない。run は
// ワークスペースを分け、ワークスペースの同時実行数で絞られないようにする。
func TestReady_RespectsMaxPods(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	r1 := f.startRun(t, f.queueIn(t, workspace.NewID()))
	r2 := f.startRun(t, f.queueIn(t, workspace.NewID()))
	waiting := f.startWaiting(t, f.queueIn(t, workspace.NewID()), ciWait(time.Now().UTC().Truncate(time.Microsecond)))
	f.startWaitingReply(t, f.queueIn(t, workspace.NewID()), replyWait(time.Now().UTC().Truncate(time.Microsecond)))
	q1 := f.queueIn(t, workspace.NewID())
	f.queueIn(t, workspace.NewID())

	got, err := f.repo.Ready(ctx, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agentrun.ID{r1.ID, r2.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("ready at the pod cap = %v, want %v", got, want)
	}

	f.endRun(t, waiting)
	got, err = f.repo.Ready(ctx, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agentrun.ID{r1.ID, r2.ID, q1.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("ready with one free pod = %v, want %v", got, want)
	}
}

// 実行中の run は Pod の枠を超えていても(枠を減らした後など)いつも返す。待機の run は拾わない。
func TestReady_RunningAlwaysReturned(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	r1 := f.startRun(t, f.queueIn(t, workspace.NewID()))
	r2 := f.startRun(t, f.queueIn(t, workspace.NewID()))
	r3 := f.startRun(t, f.queueIn(t, workspace.NewID()))
	f.queueIn(t, workspace.NewID())

	got, err := f.repo.Ready(ctx, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agentrun.ID{r1.ID, r2.ID, r3.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("ready over the pod cap = %v, want %v", got, want)
	}
}

// ワークスペースの同時実行数で拾えない待機の run は、Pod の枠の空きを取らない。空きはほかのワークスペースの run に回る。
func TestReady_PodSlotsSkipWorkspaceBlockedRuns(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	wsA := workspace.NewID()
	// A は設定が無いので同時実行数 2。実行中が 2 件あり、A の待機の run は(B の run より古くても)拾えない。
	a1 := f.startRun(t, f.queueIn(t, wsA))
	a2 := f.startRun(t, f.queueIn(t, wsA))
	f.queueIn(t, wsA)
	b1 := f.queueIn(t, workspace.NewID())

	got, err := f.repo.Ready(ctx, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agentrun.ID{a1.ID, a2.ID, b1.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("ready = %v, want %v", got, want)
	}
}

// 同時実行数・月の予算の列が無いころの設定の行は、AutoMigrate で列を足したときに既定の値が入る。
func TestAgentRunRepository_SettingsColumnsMigrateWithDefaults(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	// 失敗しても後のテストが列の無い表を使わないよう、移行を流し直して列を戻す。
	t.Cleanup(func() { _ = db.Migrate(f.gdb) })
	// 列の並びが変わると、共有の接続に残った準備済みの文が合わなくなるので、後ろの列も落として、移行で元の並びに戻す。
	for _, col := range []string{"max_concurrent_runs", "monthly_token_budget", "reviewer_agent_id", "max_review_lines"} {
		if err := f.gdb.Exec("ALTER TABLE agent_settings DROP COLUMN " + col).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := f.gdb.Exec("INSERT INTO agent_settings (workspace_id, run_token_limit) VALUES (?, ?)", uuid.UUID(f.ws), 500_000).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Settings(ctx, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	want := agentrun.DefaultSettings()
	want.RunTokenLimit, _ = agentrun.NewTokenLimit(500_000)
	if got != want {
		t.Errorf("settings = %+v, want %+v", got, want)
	}
}

// runOn は f のタスクで、別のエージェントの run を足す(同じタスク・同じエージェントの実行中の run は 1 つに限るため)。
func (f runFixture) runOn(t *testing.T) agentrun.Run {
	t.Helper()
	r := f.newRun()
	r.AgentID = agent.NewID()
	if _, _, err := f.repo.CreateOrAppend(context.Background(), r, "依頼", f.requester, agentrun.SourceTaskBody); err != nil {
		t.Fatal(err)
	}
	return r
}

func (f runFixture) endRun(t *testing.T, r agentrun.Run) {
	t.Helper()
	ended, err := r.End(agentrun.ReasonCompleted, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(context.Background(), ended); err != nil {
		t.Fatal(err)
	}
}

func (f runFixture) claim(ctx context.Context, id agentrun.ID) error {
	return db.Tx{DB: f.gdb}.InTx(ctx, func(ctx context.Context) error {
		return f.repo.ClaimPush(ctx, f.task, id)
	})
}

func (f runFixture) claimant(t *testing.T) uuid.UUID {
	t.Helper()
	var ids []uuid.UUID
	if err := f.gdb.Table("agent_push_claims").Where("task_id = ?", uuid.UUID(f.task)).Pluck("run_id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 {
		t.Fatalf("claims = %v", ids)
	}
	return ids[0]
}

func TestAgentRunRepository_ClaimPush(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	a, b, c := f.runOn(t), f.runOn(t), f.runOn(t)

	if err := f.claim(ctx, a.ID); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if err := f.claim(ctx, a.ID); err != nil {
		t.Fatalf("same run again: %v", err)
	}
	if err := f.claim(ctx, b.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("claim held by an active run: err = %v, want ErrConflict", err)
	}
	if got := f.claimant(t); got != uuid.UUID(a.ID) {
		t.Fatalf("claimant = %v, want %v", got, a.ID)
	}

	f.endRun(t, a)
	if err := f.claim(ctx, b.ID); err != nil {
		t.Fatalf("steal from an ended run: %v", err)
	}
	if got := f.claimant(t); got != uuid.UUID(b.ID) {
		t.Fatalf("claimant = %v, want %v", got, b.ID)
	}
	if err := f.claim(ctx, a.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("ended run reclaiming: err = %v, want ErrConflict", err)
	}
	if err := f.claim(ctx, c.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("third run: err = %v, want ErrConflict", err)
	}

	// 別のタスクの権利は別に取れる。
	other := f
	other.task = task.NewID()
	if err := other.claim(ctx, c.ID); err != nil {
		t.Errorf("claim on another task: %v", err)
	}
}

// 終わった run の権利を 2 つの run が同時に奪おうとすると、片方だけが取れ、もう片方は ErrConflict になる。
func TestAgentRunRepository_ClaimPushConcurrentSteal(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	old, a, b := f.runOn(t), f.runOn(t), f.runOn(t)
	if err := f.claim(ctx, old.ID); err != nil {
		t.Fatal(err)
	}
	f.endRun(t, old)

	tx := db.Tx{DB: f.gdb}
	claimed := make(chan struct{})
	release := make(chan struct{})
	var g errgroup.Group
	g.Go(func() error {
		return tx.InTx(ctx, func(ctx context.Context) error {
			if err := f.repo.ClaimPush(ctx, f.task, a.ID); err != nil {
				return err
			}
			close(claimed)
			<-release
			return nil
		})
	})
	<-claimed
	var errB error
	g.Go(func() error {
		errB = f.claim(ctx, b.ID)
		return nil
	})
	waitBlocked(t, f.gdb)
	close(release)
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(errB, domain.ErrConflict) {
		t.Errorf("second stealer err = %v, want ErrConflict", errB)
	}
	if got := f.claimant(t); got != uuid.UUID(a.ID) {
		t.Errorf("claimant = %v, want %v", got, a.ID)
	}
}

func TestAgentRunRepository_SaveBranch_Upsert(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.runOn(t)
	other := f.runOn(t)

	if got, err := f.repo.Branches(ctx, run.ID); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty Branches = %#v, %v", got, err)
	}
	for _, b := range []agentrun.Branch{
		{RunID: run.ID, RepositoryID: 20, FullName: "o/b", Name: "relaydesk/old"},
		{RunID: run.ID, RepositoryID: 10, FullName: "o/a", Name: "relaydesk/a"},
		{RunID: run.ID, RepositoryID: 20, FullName: "o/b-renamed", Name: "relaydesk/b"},
		{RunID: other.ID, RepositoryID: 10, FullName: "o/a", Name: "relaydesk/other"},
	} {
		if err := f.repo.SaveBranch(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.repo.Branches(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []agentrun.Branch{
		{RunID: run.ID, RepositoryID: 10, FullName: "o/a", Name: "relaydesk/a"},
		{RunID: run.ID, RepositoryID: 20, FullName: "o/b-renamed", Name: "relaydesk/b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Branches = %+v, want %+v", got, want)
	}
}

// Save はインストールとサンドボックスの消えた回数も保存する。
func TestAgentRunRepository_SaveInstallationAndSandboxLosses(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.runOn(t)
	got, err := f.repo.Find(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.InstallationID != 0 || got.SandboxLosses != 0 {
		t.Fatalf("new run = %d, %d", got.InstallationID, got.SandboxLosses)
	}
	bound, err := got.BindInstallation(42)
	if err != nil {
		t.Fatal(err)
	}
	lost, _ := bound.LoseSandbox()
	if err := f.repo.Save(ctx, lost); err != nil {
		t.Fatal(err)
	}
	saved, err := f.repo.Find(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, lost) {
		t.Errorf("saved = %+v, want %+v", saved, lost)
	}
}

// ciWait は CI 待ちの待ち先。列の取り違えが分かるよう、数値はどれも違う値にする。
func ciWait(since time.Time) agentrun.CIWait {
	return agentrun.CIWait{StepSeq: 3, ToolUseID: "toolu_ci", RepositoryID: 42, FullName: "o/r", SHA: "abc123", PullRequest: 7, Since: since}
}

// startWaiting は保存した待機の run r を始め、w を待つ CI 待ちにして保存する。
func (f runFixture) startWaiting(t *testing.T, r agentrun.Run, w agentrun.CIWait) agentrun.Run {
	t.Helper()
	started, err := r.Start(time.Now().UTC().Truncate(time.Microsecond))
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := started.WaitForCI(w)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(context.Background(), waiting); err != nil {
		t.Fatal(err)
	}
	return waiting
}

// CI 待ちの run を保存すると、状態・待ち先・CI の失敗の回数が戻る。CI 待ちを終えて保存すると、待ち先は空に戻る。
func TestAgentRun_SaveAndFindWaitingRun(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	since := time.Now().UTC().Truncate(time.Microsecond)
	first := f.startWaiting(t, f.runOn(t), ciWait(since))
	// CI の失敗を受けて直し直した後の、2 回目の CI 待ち(CIFailures が 1)。
	resumed, err := first.ResumeFromCI(agentrun.CIFailed)
	if err != nil {
		t.Fatal(err)
	}
	w := ciWait(since.Add(time.Minute))
	w.SHA = "def456"
	waiting, err := resumed.WaitForCI(w)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, waiting); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Find(ctx, waiting.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, waiting) {
		t.Fatalf("waiting = %+v, want %+v", got, waiting)
	}

	passed, err := got.ResumeFromCI(agentrun.CIPassed)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, passed); err != nil {
		t.Fatal(err)
	}
	got, err = f.repo.Find(ctx, passed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, passed) || got.CIWait != (agentrun.CIWait{}) {
		t.Errorf("resumed = %+v, want %+v", got, passed)
	}
}

// CI 待ちの run は同時実行数に数えず、拾いもしない。同時実行数 1 のワークスペースでも待機の run が拾われる。
func TestAgentRun_ReadyExcludesWaiting(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	who := principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(f.requester)}
	if err := f.repo.SaveSettings(ctx, access.GrantWorkspace(uuid.UUID(f.ws), who, access.RoleAdmin), settingsOf(t, 2_000_000, 1, 20_000_000)); err != nil {
		t.Fatal(err)
	}
	// CI 待ちの run を先に作る(数えてしまうと、作成順で先のこの run が枠を取る)。
	f.startWaiting(t, f.runOn(t), ciWait(time.Now().UTC().Truncate(time.Microsecond)))
	queued := f.runOn(t)

	got, err := f.repo.Ready(ctx, 10, 100)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agentrun.ID{queued.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("ready = %v, want %v", got, want)
	}
}

// CI 待ちの run もまだ終わっていないので、同じタスク・同じエージェントへの依頼はその run に足す。
func TestAgentRun_CreateOrAppendToWaitingRun(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	first := f.newRun()
	if _, _, err := f.repo.CreateOrAppend(ctx, first, "最初", f.requester, agentrun.SourceTaskBody); err != nil {
		t.Fatal(err)
	}
	waiting := f.startWaiting(t, first, ciWait(time.Now().UTC().Truncate(time.Microsecond)))

	other := user.NewID()
	id, created, err := f.repo.CreateOrAppend(ctx, f.newRun(), "追加", other, agentrun.SourceComment)
	if err != nil || created || id != waiting.ID {
		t.Fatalf("append = %v, %v, %v, want %v, false", id, created, err, waiting.ID)
	}
	want := []agentrun.Input{
		{RunID: waiting.ID, Seq: 0, Author: f.requester, Source: agentrun.SourceTaskBody, Body: "最初"},
		{RunID: waiting.ID, Seq: 1, Author: other, Source: agentrun.SourceComment, Body: "追加"},
	}
	if in := f.inputs(t, waiting.ID); !reflect.DeepEqual(in, want) {
		t.Errorf("inputs = %+v, want %+v", in, want)
	}
}

// CI 待ちの run は push の権利を持ち続ける。同じタスクの別の run は取れない。
func TestAgentRun_ClaimPushKeptWhileWaiting(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	a, b := f.runOn(t), f.runOn(t)
	if err := f.claim(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	f.startWaiting(t, a, ciWait(time.Now().UTC().Truncate(time.Microsecond)))

	if err := f.claim(ctx, b.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("claim held by a waiting run: err = %v, want ErrConflict", err)
	}
	if got := f.claimant(t); got != uuid.UUID(a.ID) {
		t.Errorf("claimant = %v, want %v", got, a.ID)
	}
}

// CI 待ちの run を中止で終えると、その run の push の権利は別の run が取れる。
func TestAgentRun_ClaimPushReleasedAfterWaitingRunEnds(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	a, b := f.runOn(t), f.runOn(t)
	if err := f.claim(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	waiting := f.startWaiting(t, a, ciWait(time.Now().UTC().Truncate(time.Microsecond)))
	canceled, err := waiting.End(agentrun.ReasonCanceledByUser, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, canceled); err != nil {
		t.Fatal(err)
	}

	if err := f.claim(ctx, b.ID); err != nil {
		t.Fatalf("claim after the waiting run ended: %v", err)
	}
	if got := f.claimant(t); got != uuid.UUID(b.ID) {
		t.Errorf("claimant = %v, want %v", got, b.ID)
	}
}

// エージェントを消すと、CI 待ちの run も agent_deleted で中止にする。
func TestAgentRun_CancelActiveForAgentIncludesWaiting(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	r := f.newRun()
	if _, _, err := f.repo.CreateOrAppend(ctx, r, "依頼", f.requester, agentrun.SourceComment); err != nil {
		t.Fatal(err)
	}
	waiting := f.startWaiting(t, r, ciWait(now))

	got, err := f.repo.CancelActiveForAgent(ctx, f.ws, f.agent, now)
	if err != nil {
		t.Fatal(err)
	}
	want, err := waiting.End(agentrun.ReasonAgentDeleted, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("canceled = %+v, want %+v", got, want)
	}
	if saved, err := f.repo.Find(ctx, waiting.ID); err != nil || !reflect.DeepEqual(saved, want) {
		t.Errorf("saved = %+v, %v, want %+v", saved, err, want)
	}
}

// WaitingCI は CI 待ちの run だけを、待ち始めた古い順に返す。無ければ空のスライス。
func TestAgentRun_WaitingCI(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	if got, err := f.repo.WaitingCI(ctx); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty WaitingCI = %#v, %v", got, err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	f.runOn(t)
	running, err := f.runOn(t).Start(now)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, running); err != nil {
		t.Fatal(err)
	}
	// 先に作った run ほど新しく待ち始めたことにする(作成順・ID の順と逆)。
	newer := f.startWaiting(t, f.runOn(t), ciWait(now))
	older := f.startWaiting(t, f.runOn(t), ciWait(now.Add(-time.Minute)))
	f.endRun(t, f.runOn(t))

	got, err := f.repo.WaitingCI(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agentrun.Run{older, newer}; !reflect.DeepEqual(got, want) {
		t.Errorf("WaitingCI = %+v, want %+v", got, want)
	}
}

// SaveBranch は PR の番号・分かっている先頭・先頭の変わった回数・push した印も書き、2 回目は 4 つとも上書きする(push に
// 成功すると変わった回数は 0 に戻り、印が付く)。
func TestAgentRun_BranchPullRequestFields(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.runOn(t)
	first := agentrun.Branch{
		RunID: run.ID, RepositoryID: 10, FullName: "o/a", Name: "feature/x", PullRequest: 5, ExpectedHead: "aaa111", HeadMoves: 1,
	}
	second := first
	second.PullRequest, second.ExpectedHead, second.HeadMoves, second.PushedByRun = 6, "bbb222", 0, true
	for _, b := range []agentrun.Branch{first, second} {
		if err := f.repo.SaveBranch(ctx, b); err != nil {
			t.Fatal(err)
		}
		got, err := f.repo.Branches(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if want := []agentrun.Branch{b}; !reflect.DeepEqual(got, want) {
			t.Errorf("Branches = %+v, want %+v", got, want)
		}
	}
}

// push した印の列が無いころのブランチの行は、AutoMigrate で列を足したときに false(push していない)になる。
func TestAgentRunBranchExistingRowsAreNotPushed(t *testing.T) {
	f := newRunFixture(t)
	t.Cleanup(func() { _ = db.Migrate(f.gdb) })
	run := f.runOn(t)
	if err := f.gdb.Exec("ALTER TABLE agent_run_branches DROP COLUMN pushed_by_run").Error; err != nil {
		t.Fatal(err)
	}
	err := f.gdb.Exec("INSERT INTO agent_run_branches (run_id, repository_id, full_name, name, pull_request) VALUES (?, ?, ?, ?, ?)",
		uuid.UUID(run.ID), 10, "o/a", "renovate/x", 42).Error
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	// 共有の接続に残った準備済みの文は列の変更に追いつけないので、Branches は通さず列を直接読む。
	var got struct{ PushedByRun bool }
	if err := f.gdb.Raw("SELECT pushed_by_run FROM agent_run_branches WHERE run_id = ?", uuid.UUID(run.ID)).Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.PushedByRun {
		t.Error("pushed_by_run = true, want false")
	}
}

func TestAgentRunRepositoryRoundTripsEffortAndMode(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.newRun()
	run.Effort = agent.EffortXhigh
	run.Mode = agentrun.ModeExplore
	if _, _, err := f.repo.CreateOrAppend(ctx, run, "調べて", f.requester, agentrun.SourceComment); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Find(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Effort != agent.EffortXhigh || got.Mode != agentrun.ModeExplore {
		t.Errorf("effort/mode = %q/%q, want xhigh/explore", got.Effort, got.Mode)
	}
}

// 以下のテストは agent_runs を読むので、列を作り替える TestAgentRunExistingRowsDefaultToHighEdit より前に置く(共有の接続に
// 残った準備済みの文が、列の変更に追いつけなくなる)。

// replyWait は確認待ちの待ち先。列の取り違えが分かるよう、数値はどれも違う値にする。
func replyWait(since time.Time) agentrun.ReplyWait {
	return agentrun.ReplyWait{StepSeq: 4, ToolUseID: "toolu_ask", CommentID: comment.NewID(), Since: since}
}

// startWaitingReply は保存した待機の run r を始め、w を待つ確認待ちにして保存する。
func (f runFixture) startWaitingReply(t *testing.T, r agentrun.Run, w agentrun.ReplyWait) agentrun.Run {
	t.Helper()
	started, err := r.Start(time.Now().UTC().Truncate(time.Microsecond))
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := started.WaitForReply(w)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(context.Background(), waiting); err != nil {
		t.Fatal(err)
	}
	return waiting
}

// 確認待ちの run を保存すると、待ち先が戻る。再開して保存すると待ち先は空に戻り、待った時間は残る。
func TestAgentRun_SaveAndFindWaitingReply(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	since := time.Now().UTC().Truncate(time.Microsecond)
	waiting := f.startWaitingReply(t, f.runOn(t), replyWait(since))
	got, err := f.repo.Find(ctx, waiting.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, waiting) || !got.State.IsWaitingReply() {
		t.Fatalf("waiting = %+v, want %+v", got, waiting)
	}

	resumed, err := got.ResumeFromReply(since.Add(90 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, resumed); err != nil {
		t.Fatal(err)
	}
	got, err = f.repo.Find(ctx, resumed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, resumed) || got.ReplyWait != (agentrun.ReplyWait{}) || got.Waited != 90*time.Minute {
		t.Errorf("resumed = %+v, want %+v", got, resumed)
	}
}

// 確認待ちの run もまだ終わっていないので、同じタスク・同じエージェントへの依頼はその run に足し、Ready と WaitingCI には
// 出ない。エージェントを消すと中止にする。
func TestAgentRun_WaitingReplyIsActive(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	first := f.newRun()
	if _, _, err := f.repo.CreateOrAppend(ctx, first, "最初", f.requester, agentrun.SourceTaskBody); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	waiting := f.startWaitingReply(t, first, replyWait(now))

	id, created, err := f.repo.CreateOrAppend(ctx, f.newRun(), "追加", f.requester, agentrun.SourceComment)
	if err != nil || created || id != waiting.ID {
		t.Fatalf("append = %v, %v, %v, want %v, false", id, created, err, waiting.ID)
	}
	if n := f.countRuns(t); n != 1 {
		t.Errorf("runs = %d, want 1", n)
	}
	if ready, err := f.repo.Ready(ctx, 10, 100); err != nil || len(ready) != 0 {
		t.Errorf("Ready = %v, %v, want none", ready, err)
	}
	if ci, err := f.repo.WaitingCI(ctx); err != nil || len(ci) != 0 {
		t.Errorf("WaitingCI = %v, %v, want none", ci, err)
	}

	got, err := f.repo.CancelActiveForAgent(ctx, f.ws, f.agent, now)
	if err != nil {
		t.Fatal(err)
	}
	want, err := waiting.End(agentrun.ReasonAgentDeleted, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) || !got[0].State.IsCanceled() {
		t.Fatalf("canceled = %+v, want %+v", got, want)
	}
}

// 質問は選択肢の順のまま戻る。別のワークスペースと、知らないコメントは ErrNotFound。
func TestAgentRun_QuestionByComment(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.runOn(t)
	q := agentrun.Question{RunID: run.ID, AgentID: run.AgentID, CommentID: comment.NewID(), Options: []string{"b", "a", "c"}}
	if err := f.repo.SaveQuestion(ctx, q); err != nil {
		t.Fatal(err)
	}
	free := agentrun.Question{RunID: run.ID, AgentID: run.AgentID, CommentID: comment.NewID()}
	if err := f.repo.SaveQuestion(ctx, free); err != nil {
		t.Fatal(err)
	}

	for _, want := range []agentrun.Question{q, free} {
		got, err := f.repo.QuestionByComment(ctx, f.ws, want.CommentID)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("QuestionByComment = %+v, %v, want %+v", got, err, want)
		}
	}
	if _, err := f.repo.QuestionByComment(ctx, workspace.NewID(), q.CommentID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace: err = %v, want ErrNotFound", err)
	}
	if _, err := f.repo.QuestionByComment(ctx, f.ws, comment.NewID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown comment: err = %v, want ErrNotFound", err)
	}
	if err := f.repo.SaveQuestion(ctx, q); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("same comment again: err = %v, want ErrConflict", err)
	}
	orphan := q
	orphan.RunID, orphan.CommentID = agentrun.NewID(), comment.NewID()
	if err := f.repo.SaveQuestion(ctx, orphan); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown run: err = %v, want ErrNotFound", err)
	}
}

// 提案つきの質問は、QuestionByComment と ListForTask の両方で、順番・本文・After のまま戻る。ただの質問は提案にならない。
// ただの質問は新しい列に NULL を書く。
func TestAgentRun_ProposalRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.runOn(t)
	subtasks, err := agentrun.NewProposedSubtasks([]agentrun.ProposedSubtaskInput{
		{Title: "設計", Body: "設計する"},
		{Title: "実装", Body: "実装する\n複数行", After: []int{1}},
		{Title: "検証", Body: "検証する", After: []int{2, 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	proposal := agentrun.Question{RunID: run.ID, AgentID: run.AgentID, CommentID: comment.NewID(), Subtasks: subtasks}
	plain := agentrun.Question{RunID: run.ID, AgentID: run.AgentID, CommentID: comment.NewID()}
	for _, q := range []agentrun.Question{proposal, plain} {
		if err := f.repo.SaveQuestion(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.repo.QuestionByComment(ctx, f.ws, proposal.CommentID)
	if err != nil || !reflect.DeepEqual(got, proposal) || !got.IsProposal() {
		t.Errorf("QuestionByComment = %+v, %v, want %+v", got, err, proposal)
	}
	if got.Subtasks[0].After != nil || !reflect.DeepEqual(got.Subtasks[2].After, []int{1, 2}) {
		t.Errorf("After = %v, %v", got.Subtasks[0].After, got.Subtasks[2].After)
	}
	got, err = f.repo.QuestionByComment(ctx, f.ws, plain.CommentID)
	if err != nil || got.IsProposal() || !reflect.DeepEqual(got, plain) {
		t.Errorf("plain = %+v, %v", got, err)
	}
	var nulls int64
	err = f.gdb.Table("agent_run_questions").Where("comment_id = ? AND subtasks IS NULL AND approved_by IS NULL AND approved_task_ids IS NULL", uuid.UUID(plain.CommentID)).Count(&nulls).Error
	if err != nil || nulls != 1 {
		t.Errorf("plain question columns not NULL: %d, %v", nulls, err)
	}

	who := principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(f.requester)}
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(f.ws), who, access.RoleMember), uuid.UUID(f.proj), access.ProjectRoleParticipant)
	recs, err := f.repo.ListForTask(ctx, ps, f.task)
	if err != nil || len(recs) == 0 {
		t.Fatalf("ListForTask = %+v, %v", recs, err)
	}
	var listed []agentrun.Question
	for _, rec := range recs {
		listed = append(listed, rec.Questions...)
	}
	if want := []agentrun.Question{proposal, plain}; !reflect.DeepEqual(listed, want) {
		t.Errorf("listed = %+v, want %+v", listed, want)
	}
}

// 承認した人と子タスクの ID が番号順に戻る。知らないコメントは ErrNotFound。
func TestAgentRun_ApproveQuestion(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.runOn(t)
	subtasks, err := agentrun.NewProposedSubtasks([]agentrun.ProposedSubtaskInput{{Title: "a", Body: "a"}, {Title: "b", Body: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	q := agentrun.Question{RunID: run.ID, AgentID: run.AgentID, CommentID: comment.NewID(), Subtasks: subtasks}
	if err := f.repo.SaveQuestion(ctx, q); err != nil {
		t.Fatal(err)
	}
	by := user.NewID()
	tasks := []task.ID{task.NewID(), task.NewID()}
	if err := f.repo.ApproveQuestion(ctx, q.CommentID, by, tasks); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.QuestionByComment(ctx, f.ws, q.CommentID)
	if err != nil || got.ApprovedBy != by || !reflect.DeepEqual(got.ApprovedTasks, tasks) || !reflect.DeepEqual(got.Subtasks, subtasks) {
		t.Errorf("approved = %+v, %v", got, err)
	}
	if err := f.repo.ApproveQuestion(ctx, comment.NewID(), by, tasks); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown comment: err = %v, want ErrNotFound", err)
	}
}

// LockWaitingReply は同じタスクの確認待ちの run だけを、エージェントの ID 順に返す。
func TestAgentRun_LockWaitingReply(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	if got, err := f.repo.LockWaitingReply(ctx, f.task); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty LockWaitingReply = %#v, %v", got, err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	var waiting []agentrun.Run
	for range 4 {
		waiting = append(waiting, f.startWaitingReply(t, f.runOn(t), replyWait(now)))
	}
	slices.SortFunc(waiting, func(a, b agentrun.Run) int { return strings.Compare(a.AgentID.String(), b.AgentID.String()) })
	running, err := f.runOn(t).Start(now)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, running); err != nil {
		t.Fatal(err)
	}
	f.startWaiting(t, f.runOn(t), ciWait(now))
	other := f
	other.task = task.NewID()
	other.startWaitingReply(t, other.runOn(t), replyWait(now))

	var got []agentrun.Run
	err = db.Tx{DB: f.gdb}.InTx(ctx, func(ctx context.Context) error {
		var err error
		got, err = f.repo.LockWaitingReply(ctx, f.task)
		return err
	})
	if err != nil || !reflect.DeepEqual(got, waiting) {
		t.Errorf("LockWaitingReply = %+v, %v, want %+v", got, err, waiting)
	}
}

// ReleasePush は run が持っている権利を手放し、別の run が取れるようにする。別の run が持っている権利は消さない。
func TestAgentRun_ReleasePush(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	a, b := f.runOn(t), f.runOn(t)
	if err := f.claim(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.ReleasePush(ctx, f.task, b.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.claimant(t); got != uuid.UUID(a.ID) {
		t.Fatalf("claimant after another run released = %v, want %v", got, a.ID)
	}
	if err := f.claim(ctx, b.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("claim held by an active run: err = %v, want ErrConflict", err)
	}

	if err := f.repo.ReleasePush(ctx, f.task, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.claim(ctx, b.ID); err != nil {
		t.Fatalf("claim after release: %v", err)
	}
	if got := f.claimant(t); got != uuid.UUID(b.ID) {
		t.Errorf("claimant = %v, want %v", got, b.ID)
	}
}

// AppendInput は run の依頼を次の seq で足す。
func TestAgentRun_AppendInput(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.runOn(t)
	other := user.NewID()
	if err := f.repo.AppendInput(ctx, run.ID, "返事", other, agentrun.SourceReply); err != nil {
		t.Fatal(err)
	}
	want := []agentrun.Input{
		{RunID: run.ID, Seq: 0, Author: f.requester, Source: agentrun.SourceTaskBody, Body: "依頼"},
		{RunID: run.ID, Seq: 1, Author: other, Source: agentrun.SourceReply, Body: "返事"},
	}
	if in := f.inputs(t, run.ID); !reflect.DeepEqual(in, want) {
		t.Errorf("inputs = %+v, want %+v", in, want)
	}
}

// 自動化の印は足したときに書き、読み戻せる。Save では変わらない。
func TestAgentRunRepository_Automated(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	tk := task.Task{ID: f.task, WorkspaceID: f.ws, ProjectID: f.proj}
	r := agentrun.NewAutomated(tk, agent.Agent{ID: f.agent, Model: agent.DefaultModel, Effort: agent.DefaultEffort}, f.requester, agentrun.DefaultTokenLimit())
	created, err := f.repo.CreateRun(ctx, r, "直して", f.requester, agentrun.SourceAutomation)
	if err != nil || !created {
		t.Fatalf("create = %v, %v", created, err)
	}
	got, err := f.repo.Find(ctx, r.ID)
	if err != nil || !got.IsAutomated() {
		t.Fatalf("found = %+v, %v", got, err)
	}
	if in := f.inputs(t, r.ID); len(in) != 1 || !in[0].Source.IsAutomation() {
		t.Errorf("inputs = %+v", in)
	}
	started, err := got.Start(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, started); err != nil {
		t.Fatal(err)
	}
	if got, err = f.repo.Find(ctx, r.ID); err != nil || !got.IsAutomated() {
		t.Errorf("after save = %+v, %v", got, err)
	}
}

// 最後の CI 待ちの結果は Save で書き、読み戻せる。push で消したら空に戻る。
func TestAgentRunRepository_LastCI(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	tk := task.Task{ID: f.task, WorkspaceID: f.ws, ProjectID: f.proj}
	r := agentrun.NewAutomated(tk, agent.Agent{ID: f.agent, Model: agent.DefaultModel, Effort: agent.DefaultEffort}, f.requester, agentrun.DefaultTokenLimit())
	if created, err := f.repo.CreateRun(ctx, r, "直して", f.requester, agentrun.SourceAutomation); err != nil || !created {
		t.Fatalf("create = %v, %v", created, err)
	}
	now := time.Now()
	r, err := r.Start(now)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = r.WaitForCI(agentrun.CIWait{SHA: "abc", Since: now}); err != nil {
		t.Fatal(err)
	}
	if r, err = r.ResumeFromCI(agentrun.CIPassed); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Save(ctx, r); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Find(ctx, r.ID)
	if err != nil || !got.LastCI.IsPassed() {
		t.Fatalf("after resume = %q, %v", got.LastCI, err)
	}
	if err := f.repo.Save(ctx, got.Pushed()); err != nil {
		t.Fatal(err)
	}
	if got, err = f.repo.Find(ctx, r.ID); err != nil || got.LastCI != "" {
		t.Errorf("after push = %q, %v", got.LastCI, err)
	}
}

// HasActiveAutomatedRun は、ワークスペースの、リポジトリの PR に紐づいたタスクで、終わっていない自動化の run があるかを返す。
// 人の依頼の run・終わった run・別のリポジトリ・別のワークスペースは数えない。HasActiveRunForTask はエージェントを問わず、
// タスクで終わっていない run があるかを返す。
func TestAgentRunRepository_ActiveAutomatedRuns(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	runs := db.NewAgentRunRepository(f.gdb)
	ws := wsID(f.a)
	tk := f.newTask(t, f.pub, 1, "直す")
	f.save(t, f.pub, tk)
	other := f.newTask(t, f.pub, 2, "別")
	f.save(t, f.pub, other)
	f.link(t, tk, f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha-1"))
	f.link(t, other, f.savePR(t, f.a, 20, 2, github.PRStateOpen, false, "sha-2"))
	a := agent.Agent{ID: agent.NewID(), Model: agent.DefaultModel, Effort: agent.DefaultEffort}
	requester := f.alice.ID

	busy := func(repo int64) bool {
		t.Helper()
		got, err := runs.HasActiveAutomatedRun(ctx, ws, repo)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	activeOn := func(id task.ID) bool {
		t.Helper()
		got, err := runs.HasActiveRunForTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if busy(10) || activeOn(tk.ID) {
		t.Fatal("busy without runs")
	}
	// 人の依頼の run は、タスクの run には数えるが、自動化の run には数えない。
	mentioned := agentrun.New(tk, agent.Agent{ID: agent.NewID(), Model: agent.DefaultModel, Effort: agent.DefaultEffort}, requester, agentrun.DefaultTokenLimit(), agentrun.Override{})
	if _, err := runs.CreateRun(ctx, mentioned, "見て", requester, agentrun.SourceComment); err != nil {
		t.Fatal(err)
	}
	if busy(10) || !activeOn(tk.ID) || activeOn(other.ID) {
		t.Errorf("mentioned run: busy=%v active=%v other=%v", busy(10), activeOn(tk.ID), activeOn(other.ID))
	}
	auto := agentrun.NewAutomated(tk, a, requester, agentrun.DefaultTokenLimit())
	if _, err := runs.CreateRun(ctx, auto, "直して", requester, agentrun.SourceAutomation); err != nil {
		t.Fatal(err)
	}
	if !busy(10) || busy(20) {
		t.Errorf("automated run: repo 10 busy=%v, repo 20 busy=%v", busy(10), busy(20))
	}
	if got, err := runs.HasActiveAutomatedRun(ctx, workspace.NewID(), 10); err != nil || got {
		t.Errorf("other workspace = %v, %v", got, err)
	}
	ended, err := auto.End(agentrun.ReasonCompleted, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.Save(ctx, ended); err != nil {
		t.Fatal(err)
	}
	if busy(10) {
		t.Error("ended automated run still counts")
	}
	// 自動化の run が始めたレビューの流れが終わっていなければ(CI やレビュー役を待つ間は run が無い)、リポジトリは塞がっている。
	// 人の依頼の run が始めた流れは数えない。
	prs := []agentrun.FlowPR{{RepositoryID: 10, InstallationID: 1, FullName: "o/a", Number: 1}}
	flowOf := func(trigger agentrun.Run) agentrun.ReviewFlow {
		t.Helper()
		fl, err := agentrun.NewAutoFlow(trigger, agent.NewID(), prs, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := runs.CreateFlow(ctx, fl); err != nil {
			t.Fatal(err)
		}
		return fl
	}
	humanFlow := flowOf(mentioned)
	if busy(10) {
		t.Error("a flow started by a human run counts")
	}
	if err := runs.SaveFlow(ctx, mustStop(t, humanFlow)); err != nil {
		t.Fatal(err)
	}
	autoFlow := flowOf(auto)
	if !busy(10) || busy(20) {
		t.Errorf("automated flow: repo 10 busy=%v, repo 20 busy=%v", busy(10), busy(20))
	}
	if got, err := runs.HasActiveAutomatedRun(ctx, workspace.NewID(), 10); err != nil || got {
		t.Errorf("automated flow, other workspace = %v, %v", got, err)
	}
	if err := runs.SaveFlow(ctx, mustStop(t, autoFlow)); err != nil {
		t.Fatal(err)
	}
	if busy(10) {
		t.Error("ended automated flow still counts")
	}
}

// mustStop は流れ f を clean で終えたものを返す。
func mustStop(t *testing.T, f agentrun.ReviewFlow) agentrun.ReviewFlow {
	t.Helper()
	ended, err := f.Stop(agentrun.EndClean)
	if err != nil {
		t.Fatal(err)
	}
	return ended
}

// effort・モードの列が無いころの run の行は、AutoMigrate で列を足したときに high・edit が入る。
func TestAgentRunExistingRowsDefaultToHighEdit(t *testing.T) {
	f := newRunFixture(t)
	t.Cleanup(func() { _ = db.Migrate(f.gdb) })
	run := f.newRun()
	for _, col := range []string{"effort", "mode"} {
		if err := f.gdb.Exec("ALTER TABLE agent_runs DROP COLUMN " + col).Error; err != nil {
			t.Fatal(err)
		}
	}
	// 列を消した表に、旧い形の行を直接入れる(この表を読む文を、列を足す前に準備させない)。
	err := f.gdb.Exec(
		"INSERT INTO agent_runs (id, workspace_id, project_id, task_id, agent_id, requester_id, model, state, token_limit) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		uuid.UUID(run.ID), uuid.UUID(run.WorkspaceID), uuid.UUID(run.ProjectID), uuid.UUID(run.TaskID), uuid.UUID(run.AgentID),
		uuid.UUID(run.Requester), string(run.Model), string(run.State), run.TokenLimit.Int64()).Error
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	// 共有の接続に残った準備済みの文は列の変更に追いつけないので、Find は通さず列を直接読む。
	var got struct{ Effort, Mode string }
	if err := f.gdb.Raw("SELECT effort, mode FROM agent_runs WHERE id = ?", uuid.UUID(run.ID)).Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Effort != string(agent.EffortHigh) || got.Mode != string(agentrun.ModeEdit) {
		t.Errorf("effort/mode = %q/%q, want high/edit", got.Effort, got.Mode)
	}
}
