package agentrun_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

func TestParseUsageMonth(t *testing.T) {
	got, err := agentrun.ParseUsageMonth("2026-12")
	if err != nil || !got.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("ParseUsageMonth = %v, %v", got, err)
	}
	for _, bad := range []string{"", "2026", "2026-1", "2026-13", "2026-00", "2026-12-01", "26-12", " 2026-12", "0000-12"} {
		if _, err := agentrun.ParseUsageMonth(bad); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseUsageMonth(%q) = %v, want ErrValidation", bad, err)
		}
	}
}

func usageAgent(name string) agentrun.UsageAgent {
	return agentrun.UsageAgent{ID: agent.NewID(), Name: agent.Name(name)}
}

func usageTask(t *testing.T, key string) agentrun.UsageTask {
	t.Helper()
	k, err := task.ParseKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return agentrun.UsageTask{ID: task.NewID(), Key: k}
}

// 合計・エージェントごと・タスクごとに多い順でまとめる。消したエージェントは量にかかわらず最後の 1 行、名前の無い
// (見られない・消した)タスクはその他に入る。
func TestNewUsageReport(t *testing.T) {
	coder, reviewer := usageAgent("coder"), usageAgent("reviewer")
	t1, t2 := usageTask(t, "TM-1"), usageTask(t, "TM-2")
	spend := func(tokens int64, runs int) agentrun.Spend { return agentrun.Spend{Tokens: tokens, Runs: runs} }
	r := agentrun.NewUsageReport([]agentrun.UsageEntry{
		{Agent: coder, Task: t1, Spend: spend(100, 1)},
		{Agent: reviewer, Task: t1, Spend: spend(30, 2)},
		{Agent: coder, Task: t2, Spend: spend(200, 1)},
		{Agent: coder, Spend: spend(7, 1)},
		{Task: t1, Spend: spend(1_000, 1)},
		{Spend: spend(500, 3)},
	})
	if r.Total != spend(1_837, 9) {
		t.Errorf("total = %+v", r.Total)
	}
	wantAgents := []agentrun.AgentSpend{{Agent: coder, Spend: spend(307, 3)}, {Agent: reviewer, Spend: spend(30, 2)}, {Spend: spend(1_500, 4)}}
	if fmt.Sprint(r.Agents) != fmt.Sprint(wantAgents) {
		t.Errorf("agents = %+v, want %+v", r.Agents, wantAgents)
	}
	wantTasks := []agentrun.TaskSpend{{Task: t1, Spend: spend(1_130, 4)}, {Task: t2, Spend: spend(200, 1)}}
	if fmt.Sprint(r.Tasks) != fmt.Sprint(wantTasks) {
		t.Errorf("tasks = %+v, want %+v", r.Tasks, wantTasks)
	}
	if r.OtherTasks != spend(507, 4) {
		t.Errorf("other = %+v", r.OtherTasks)
	}
}

// タスクは 20 件まで。21 件目からはその他に入り、同じ量はキーの番号の順に並べる。
func TestNewUsageReport_TaskLimit(t *testing.T) {
	coder := usageAgent("coder")
	var entries []agentrun.UsageEntry
	for n := 22; n >= 1; n-- {
		entries = append(entries, agentrun.UsageEntry{Agent: coder, Task: usageTask(t, fmt.Sprintf("TM-%d", n)), Spend: agentrun.Spend{Tokens: 10, Runs: 1}})
	}
	r := agentrun.NewUsageReport(entries)
	if len(r.Tasks) != 20 || r.Tasks[0].Task.Key.String() != "TM-1" || r.Tasks[19].Task.Key.String() != "TM-20" {
		t.Errorf("tasks = %+v", r.Tasks)
	}
	if want := (agentrun.Spend{Tokens: 20, Runs: 2}); r.OtherTasks != want {
		t.Errorf("other = %+v, want %+v", r.OtherTasks, want)
	}
}
