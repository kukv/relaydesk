package db_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

type usageFixture struct {
	taskFixture
	runs  *db.AgentRunRepository
	coder agent.Agent
}

func newUsageFixture(t *testing.T) usageFixture {
	t.Helper()
	f := usageFixture{taskFixture: newTaskFixture(t)}
	f.runs = db.NewAgentRunRepository(f.gdb)
	f.coder = f.newAgent(t, "coder")
	return f
}

func (f usageFixture) newAgent(t *testing.T, name string) agent.Agent {
	t.Helper()
	display, err := user.NewDisplayName(name)
	if err != nil {
		t.Fatal(err)
	}
	a := agent.Agent{
		ID: agent.NewID(), WorkspaceID: workspace.ID(f.a.WorkspaceID()), Name: agent.Name(name), DisplayName: display,
		Model: agent.DefaultModel, Effort: agent.DefaultEffort,
	}
	if err := db.NewAgentRepository(f.gdb).Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	return a
}

// spend はタスク id の終わった run を 1 つ足し、その手を使用量 us の分だけ、時刻 at で足す。
func (f usageFixture) spend(t *testing.T, scope access.WorkspaceScope, a agent.ID, p project.ID, id task.ID, at time.Time, us ...agentrun.Usage) agentrun.ID {
	t.Helper()
	ctx := context.Background()
	r := agentrun.Run{
		ID: agentrun.NewID(), WorkspaceID: workspace.ID(scope.WorkspaceID()), ProjectID: p, TaskID: id, AgentID: a, Requester: f.alice.ID,
		Model: agent.DefaultModel, Effort: agent.DefaultEffort, Mode: agentrun.ModeEdit, State: agentrun.StateQueued, TokenLimit: agentrun.DefaultTokenLimit(),
	}
	if _, created, err := f.runs.CreateOrAppend(ctx, r, "依頼", f.alice.ID, agentrun.SourceComment); err != nil || !created {
		t.Fatalf("create run = %v, %v", created, err)
	}
	f.addSteps(t, r.ID, 1, at, us...)
	ended, err := r.End(agentrun.ReasonCompleted, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Save(ctx, ended); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func (f usageFixture) addSteps(t *testing.T, id agentrun.ID, seq int, at time.Time, us ...agentrun.Usage) {
	t.Helper()
	for i, u := range us {
		s := agentrun.Step{RunID: id, Seq: seq + i, Kind: agentrun.StepAssistant, Content: json.RawMessage(`{}`), Usage: u}
		if err := f.runs.AppendStep(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		err := f.gdb.Exec("UPDATE agent_run_steps SET created_at = ? WHERE run_id = ? AND seq = ?", at, uuid.UUID(id), seq+i).Error
		if err != nil {
			t.Fatal(err)
		}
	}
}

func (f usageFixture) report(t *testing.T, scope access.WorkspaceScope, month time.Time) agentrun.UsageReport {
	t.Helper()
	entries, err := f.runs.UsageEntries(context.Background(), scope, month)
	if err != nil {
		t.Fatal(err)
	}
	return agentrun.NewUsageReport(entries)
}

var (
	usageDec = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	usageMid = time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
)

func input(n int64) agentrun.Usage { return agentrun.Usage{Input: n} }

// 量は手ごとの Usage.Weighted の和で、同じ使用量を足した月の使用量(予算の判定に使う表)と一致する。
func TestUsageEntries_MatchesMonthlyUsage(t *testing.T) {
	ctx := context.Background()
	f := newUsageFixture(t)
	tk := f.newTask(t, f.pub, 1, "数える")
	f.save(t, f.pub, tk)
	us := []agentrun.Usage{{CacheRead: 19}, {CacheRead: 19}, {Input: 1_000, CacheWrite: 200, CacheRead: 1_005, Output: 300}}
	for _, u := range us {
		if err := f.runs.AddMonthlyUsage(ctx, workspace.ID(f.a.WorkspaceID()), usageDec, u); err != nil {
			t.Fatal(err)
		}
	}
	f.spend(t, f.a, f.coder.ID, f.pub.ID, tk.ID, usageMid, us...)
	r := f.report(t, f.a, usageDec)
	if want := (agentrun.Spend{Tokens: 1_602, Runs: 1}); r.Total != want {
		t.Errorf("total = %+v, want %+v", r.Total, want)
	}
	monthly, err := f.runs.MonthlyUsage(ctx, workspace.ID(f.a.WorkspaceID()), usageDec)
	if err != nil || monthly != r.Total.Tokens {
		t.Errorf("monthly usage = %d, %v, want %d", monthly, err, r.Total.Tokens)
	}
	if len(r.Tasks) != 1 || r.Tasks[0].Task.ID != tk.ID || r.Tasks[0].Task.Key.String() != "PUB-1" || r.Tasks[0].Task.Title.String() != "数える" {
		t.Errorf("tasks = %+v", r.Tasks)
	}
	if len(r.Agents) != 1 || r.Agents[0].Agent.ID != f.coder.ID || r.Agents[0].Agent.DisplayName.String() != "coder" {
		t.Errorf("agents = %+v", r.Agents)
	}
}

// 手は UTC の暦月で分ける。月をまたいだ run は両方の月に出る。トークンを使っていない run は出ない。
func TestUsageEntries_MonthBoundary(t *testing.T) {
	f := newUsageFixture(t)
	tk := f.newTask(t, f.pub, 1, "月をまたぐ")
	f.save(t, f.pub, tk)
	jan := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	id := f.spend(t, f.a, f.coder.ID, f.pub.ID, tk.ID, usageDec, input(1))
	f.addSteps(t, id, 2, jan.Add(-time.Microsecond), input(10))
	f.addSteps(t, id, 3, jan, input(100))
	f.addSteps(t, id, 4, usageDec.Add(-time.Microsecond), input(1_000))
	f.spend(t, f.a, f.coder.ID, f.pub.ID, tk.ID, usageMid, agentrun.Usage{})
	for _, c := range []struct {
		month time.Time
		want  agentrun.Spend
	}{
		{usageDec.AddDate(0, -1, 0), agentrun.Spend{Tokens: 1_000, Runs: 1}},
		{usageDec, agentrun.Spend{Tokens: 11, Runs: 1}},
		{jan, agentrun.Spend{Tokens: 100, Runs: 1}},
		{jan.AddDate(0, 1, 0), agentrun.Spend{}},
	} {
		if r := f.report(t, f.a, c.month); r.Total != c.want {
			t.Errorf("%s = %+v, want %+v", c.month.Format("2006-01"), r.Total, c.want)
		}
	}
}

// 見られないプロジェクトのタスクと消したタスクは量だけをその他に入れる。見られるかはタスクの今のプロジェクトで決める。
// ワークスペースの管理者も例外にしない。消したエージェントは名前を出さず 1 行にまとめ、別のワークスペースの分は出ない。
func TestUsageEntries_HidesWhatTheViewerCannotSee(t *testing.T) {
	ctx := context.Background()
	f := newUsageFixture(t)
	public, private, deleted, moved := f.newTask(t, f.pub, 1, "公開"), f.newTask(t, f.priv, 1, "非公開"), f.newTask(t, f.pub, 2, "消す"), f.newTask(t, f.pub, 3, "移す")
	f.save(t, f.pub, public)
	f.save(t, f.priv, private)
	f.save(t, f.pub, deleted)
	f.save(t, f.pub, moved)
	f.spend(t, f.a, f.coder.ID, f.pub.ID, public.ID, usageMid, input(1))
	f.spend(t, f.a, f.coder.ID, f.priv.ID, private.ID, usageMid, input(10))
	f.spend(t, f.a, f.coder.ID, f.pub.ID, deleted.ID, usageMid, input(100))
	f.spend(t, f.a, f.coder.ID, f.pub.ID, moved.ID, usageMid, input(1_000))
	f.spend(t, f.b, agent.NewID(), project.NewID(), task.NewID(), usageMid, input(1_000_000))
	for _, name := range []string{"old-1", "old-2"} {
		gone := f.newAgent(t, name)
		f.spend(t, f.a, gone.ID, f.pub.ID, public.ID, usageMid, input(10_000))
		if err := db.NewAgentRepository(f.gdb).Delete(ctx, gone.WorkspaceID, gone.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.tasks.Delete(ctx, ownerScope(f.pub, f.a), deleted.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Exec("UPDATE tasks SET project_id = ?, number = 2 WHERE id = ?", uuid.UUID(f.priv.ID), uuid.UUID(moved.ID)).Error; err != nil {
		t.Fatal(err)
	}

	// alice は priv の参加者。
	r := f.report(t, f.a, usageDec)
	if got := usageKeys(r); got != "PUB-1=20001 PRIV-2=1000 PRIV-1=10 " || r.OtherTasks != (agentrun.Spend{Tokens: 100, Runs: 1}) {
		t.Errorf("participant: tasks = %q, other = %+v", got, r.OtherTasks)
	}
	if len(r.Agents) != 2 || r.Agents[0].Agent.ID != f.coder.ID || r.Agents[1] != (agentrun.AgentSpend{Spend: agentrun.Spend{Tokens: 20_000, Runs: 2}}) {
		t.Errorf("agents = %+v", r.Agents)
	}
	// bob は参加していない(ロールは admin)。
	outsider := access.GrantWorkspace(f.a.WorkspaceID(), f.bob.ID.Principal(), access.RoleAdmin)
	r2 := f.report(t, outsider, usageDec)
	if got := usageKeys(r2); got != "PUB-1=20001 " || r2.OtherTasks != (agentrun.Spend{Tokens: 1_110, Runs: 3}) {
		t.Errorf("outsider: tasks = %q, other = %+v", got, r2.OtherTasks)
	}
	if r2.Total != r.Total || r.Total != (agentrun.Spend{Tokens: 21_111, Runs: 6}) {
		t.Errorf("total = %+v / %+v", r.Total, r2.Total)
	}
}

func usageKeys(r agentrun.UsageReport) string {
	var out string
	for _, x := range r.Tasks {
		b, _ := json.Marshal(x.Spend.Tokens)
		out += x.Task.Key.String() + "=" + string(b) + " "
	}
	return out
}
