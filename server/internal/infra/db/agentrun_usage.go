package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// usageEntryRow はエージェントとタスクの組ごとの使った量。消したエージェントと、見られない・消したタスクの列は NULL。
type usageEntryRow struct {
	AgentID     *uuid.UUID
	AgentName   *string
	DisplayName *string
	TaskID      *uuid.UUID
	ProjectKey  *string
	Number      *int
	Title       *string
	Tokens      int64
	Runs        int
}

// usageEntriesSQL は手の使用量を run ごとに足してから、エージェントとタスクの組ごとにまとめる。重み付きの式は
// agentrun.Usage.Weighted と同じで、手ごとに切り捨ててから足す(手を保存した呼び出しの分は
// agent_token_usage と同じ値になる。中止や失敗で記録に残らなかった呼び出しの分は、手が無いので入らない)。タスクは、
// 今のプロジェクトが見られるものだけを結合する。
const usageEntriesSQL = `
WITH per_run AS (
	SELECT r.agent_id, r.task_id,
		SUM(s.input_tokens + s.cache_write_tokens + s.output_tokens + s.cache_read_tokens / 10) AS tokens
	FROM agent_runs AS r JOIN agent_run_steps AS s ON s.run_id = r.id
	WHERE r.workspace_id = @ws AND s.created_at >= @from AND s.created_at < @to
	GROUP BY r.id, r.agent_id, r.task_id
), per_pair AS (
	SELECT agent_id, task_id, SUM(tokens)::bigint AS tokens, COUNT(*) AS runs
	FROM per_run WHERE tokens > 0 GROUP BY agent_id, task_id
)
SELECT a.id AS agent_id, a.name AS agent_name, a.display_name, t.id AS task_id, t.project_key, t.number, t.title, u.tokens, u.runs
FROM per_pair AS u
LEFT JOIN agents AS a ON a.id = u.agent_id AND a.workspace_id = @ws
LEFT JOIN (
	SELECT tasks.id, tasks.number, tasks.title, projects.key AS project_key
	FROM tasks JOIN projects ON projects.id = tasks.project_id
	WHERE tasks.workspace_id = @ws AND tasks.project_id IN (@visible)
) AS t ON t.id = u.task_id`

func (row usageEntryRow) toDomain() (agentrun.UsageEntry, error) {
	e := agentrun.UsageEntry{Spend: agentrun.Spend{Tokens: row.Tokens, Runs: row.Runs}}
	if row.AgentID != nil {
		name, err := agent.NewName(*row.AgentName)
		if err != nil {
			return agentrun.UsageEntry{}, fmt.Errorf("corrupt agent %s: %v", row.AgentID, err)
		}
		display, err := user.NewDisplayName(*row.DisplayName)
		if err != nil {
			return agentrun.UsageEntry{}, fmt.Errorf("corrupt agent %s: %v", row.AgentID, err)
		}
		e.Agent = agentrun.UsageAgent{ID: agent.ID(*row.AgentID), Name: name, DisplayName: display}
	}
	if row.TaskID != nil {
		key, err := taskKey(*row.ProjectKey, *row.Number)
		if err != nil {
			return agentrun.UsageEntry{}, fmt.Errorf("corrupt task %s: %v", row.TaskID, err)
		}
		title, err := task.NewTitle(*row.Title)
		if err != nil {
			return agentrun.UsageEntry{}, fmt.Errorf("corrupt task %s: %v", row.TaskID, err)
		}
		e.Task = agentrun.UsageTask{ID: task.ID(*row.TaskID), Key: key, Title: title}
	}
	return e, nil
}

// UsageEntries は月 month に使った量を、エージェントとタスクの組ごとに 1 つの文で読む(run が動いている間も内訳と合計が合う)。
func (r *AgentRunRepository) UsageEntries(ctx context.Context, scope access.WorkspaceScope, month time.Time) ([]agentrun.UsageEntry, error) {
	var rows []usageEntryRow
	err := conn(ctx, r.DB).Raw(usageEntriesSQL, map[string]any{
		"ws": scope.WorkspaceID(), "from": month, "to": month.AddDate(0, 1, 0), "visible": visibleProjectIDs(conn(ctx, r.DB), scope),
	}).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list agent usage: %w", err)
	}
	out := make([]agentrun.UsageEntry, 0, len(rows))
	for _, row := range rows {
		e, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}
