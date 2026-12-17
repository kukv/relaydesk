package agentrun

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// UsageTaskLimit は使用量の集計で名前を出すタスクの数。これより少ないタスクは「その他」にまとめる。
const UsageTaskLimit = 20

// ParseUsageMonth は "2026-12" の形の月を、その UTC の月初(UsageMonth と同じ単位)にする。
func ParseUsageMonth(raw string) (time.Time, error) {
	t, err := time.Parse("2006-01", raw)
	if err != nil || t.Year() < 1 {
		return time.Time{}, fmt.Errorf("%w: month must look like 2026-12", domain.ErrValidation)
	}
	return t, nil
}

// UsageAgent は使用量の集計に出すエージェント。ゼロ値は消したエージェント。
type UsageAgent struct {
	ID          agent.ID
	Name        agent.Name
	DisplayName user.DisplayName
}

// UsageTask は使用量の集計に出すタスク。ゼロ値は、見る人が見られないタスクか、消したタスク(どちらかは区別しない)。
type UsageTask struct {
	ID    task.ID
	Key   task.Key
	Title task.Title
}

// Spend は使った量。Tokens は手ごとの Usage.Weighted の合計、Runs はトークンを使った run の数。
type Spend struct {
	Tokens int64
	Runs   int
}

func (s Spend) Add(o Spend) Spend {
	return Spend{Tokens: s.Tokens + o.Tokens, Runs: s.Runs + o.Runs}
}

// UsageEntry はエージェントとタスクの組ごとの使った量。run は必ず 1 つの組に入る。
type UsageEntry struct {
	Agent UsageAgent
	Task  UsageTask
	Spend Spend
}

type AgentSpend struct {
	Agent UsageAgent
	Spend Spend
}

type TaskSpend struct {
	Task  UsageTask
	Spend Spend
}

// UsageReport は 1 か月の使用量の集計。Total は Agents の和とも、Tasks と OtherTasks の和とも等しい。
type UsageReport struct {
	Total Spend
	// Agents は多い順。消したエージェントは 1 つにまとめて最後に置く。
	Agents []AgentSpend
	// Tasks は多い順に UsageTaskLimit 件まで。残りと、ゼロ値のタスクは OtherTasks に入る。
	Tasks      []TaskSpend
	OtherTasks Spend
}

func NewUsageReport(entries []UsageEntry) UsageReport {
	var r UsageReport
	agents, tasks := map[agent.ID]AgentSpend{}, map[task.ID]TaskSpend{}
	for _, e := range entries {
		r.Total = r.Total.Add(e.Spend)
		agents[e.Agent.ID] = AgentSpend{Agent: e.Agent, Spend: agents[e.Agent.ID].Spend.Add(e.Spend)}
		if e.Task.ID == (task.ID{}) {
			r.OtherTasks = r.OtherTasks.Add(e.Spend)
			continue
		}
		tasks[e.Task.ID] = TaskSpend{Task: e.Task, Spend: tasks[e.Task.ID].Spend.Add(e.Spend)}
	}
	deleted, hasDeleted := agents[agent.ID{}]
	delete(agents, agent.ID{})
	for _, a := range agents {
		r.Agents = append(r.Agents, a)
	}
	slices.SortFunc(r.Agents, func(a, b AgentSpend) int {
		return cmp.Or(cmp.Compare(b.Spend.Tokens, a.Spend.Tokens), cmp.Compare(a.Agent.Name, b.Agent.Name))
	})
	if hasDeleted {
		r.Agents = append(r.Agents, deleted)
	}
	for _, t := range tasks {
		r.Tasks = append(r.Tasks, t)
	}
	slices.SortFunc(r.Tasks, func(a, b TaskSpend) int {
		return cmp.Or(
			cmp.Compare(b.Spend.Tokens, a.Spend.Tokens),
			cmp.Compare(a.Task.Key.Project().String(), b.Task.Key.Project().String()),
			cmp.Compare(a.Task.Key.Number().Int(), b.Task.Key.Number().Int()),
		)
	})
	if len(r.Tasks) > UsageTaskLimit {
		for _, t := range r.Tasks[UsageTaskLimit:] {
			r.OtherTasks = r.OtherTasks.Add(t.Spend)
		}
		r.Tasks = r.Tasks[:UsageTaskLimit]
	}
	return r
}
