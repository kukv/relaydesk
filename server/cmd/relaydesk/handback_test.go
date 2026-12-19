package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// endingProvider は 1 回目の呼び出しで text を最後の応答にして終える LLM の偽物。
type endingProvider struct{ text string }

func (p endingProvider) Next(context.Context, appagentrun.Call) (appagentrun.Reply, error) {
	return appagentrun.Reply{
		Message: json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"done"}]}`), Stop: appagentrun.StopEndTurn, Text: p.text,
	}, nil
}

func (endingProvider) UserTurn(texts []string, results []appagentrun.ToolOutput) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"role": "user", "texts": texts, "results": results})
}

func (endingProvider) MaxOutputTokens() int64   { return 64_000 }
func (endingProvider) CompactionTrigger() int64 { return 150_000 }

// 配線の通し(実 DB。GitHub の API と LLM は偽物): worker が立てた自動化の run が、CI を通さずに(直せずに)終わると、agent の
// 配線の Executor が、連絡先の人をメンションした終わりのコメントを書き、連絡先を担当者に足して、タスクに人に戻した印を付ける。
// その後に同じ PR の新しい head の CI がまた落ちても、人に戻したタスクには自動化の run を立てずに依頼を見送る。
func TestAgent_AutomatedRunHandsBack(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB を使う")
	}
	ctx := context.Background()
	a := newAutofixWorld(t)
	a.flush(t)
	linked, err := a.gh.LinkedTaskIDs(ctx, a.pr.ID)
	if err != nil || len(linked) != 1 {
		t.Fatalf("linked = %+v, %v", linked, err)
	}
	taskID := linked[0].Task
	var runIDs []uuid.UUID
	if err := a.gdb.Raw(`SELECT id FROM agent_runs WHERE task_id = ?`, uuid.UUID(taskID)).Scan(&runIDs).Error; err != nil || len(runIDs) != 1 {
		t.Fatalf("runs = %v, %v", runIDs, err)
	}

	events := &apptest.Recorder{}
	c := newCore(a.gdb, events, a.objects, a.ghConfig)
	tools := appagentrun.NewTools(appagentrun.ToolsDeps{Tasks: c.tasks, Comments: c.comments, Statuses: c.statusRepo, Scopes: c.workspaces})
	executor := appagentrun.NewExecutor(executorDeps(a.gdb, c, events, endingProvider{text: "CI の失敗を直せませんでした。"}, tools, nil))
	if err := executor.Run(ctx, agentrun.ID(runIDs[0])); err != nil {
		t.Fatal(err)
	}

	run, err := c.agentRunRepo.Find(ctx, agentrun.ID(runIDs[0]))
	if err != nil || !run.State.IsCompleted() || !run.NeedsHuman() {
		t.Fatalf("run = %+v, %v", run, err)
	}
	v, err := c.tasks.Get(ctx, a.owner.ID, a.ws, taskID)
	if err != nil {
		t.Fatal(err)
	}
	contact := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(a.owner.ID)}
	if !v.Task.IsHandedBack() || !slices.Contains(v.Task.Assignees, contact) {
		t.Errorf("task = handed back %v, assignees %v", v.Task.IsHandedBack(), v.Task.Assignees)
	}
	comments, err := c.comments.List(ctx, a.owner.ID, a.ws, taskID)
	if err != nil {
		t.Fatal(err)
	}
	var ending string
	for _, x := range comments {
		if x.Comment.Author == a.bot.Principal() {
			ending = x.Comment.Body.String()
		}
	}
	if !strings.HasPrefix(ending, "<@user:"+uuid.UUID(a.owner.ID).String()+"> CI の失敗を直せませんでした。") ||
		strings.Contains(ending, uuid.UUID(a.sa).String()) || !strings.Contains(ending, "人に戻しました") {
		t.Errorf("end comment = %q", ending)
	}

	// Renovate が積み直した新しい head の CI もまた落ちた。
	a.api.Heads[42] = github.PullRequestHead{Number: 42, State: github.PRStateOpen, HeadSHA: "sha-2", AuthorID: github.RenovateBotID}
	a.api.CheckRunsOf["sha-2"] = []github.CheckRun{{ID: 9, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"}}
	a.api.JobsOf[9] = github.Job{ID: 9, Steps: 3}
	now := time.Now().UTC().Truncate(time.Second)
	next := github.NewAutomationRequest(a.ws, github.AutomationRenovateCIFix, a.pr.ID, "sha-2", now, now.Add(-time.Second))
	if err := a.gh.EnqueueAutomation(ctx, next); err != nil {
		t.Fatal(err)
	}
	a.flush(t)
	got, err := a.gh.FindAutomationForUpdate(ctx, next.ID)
	if err != nil || !got.State.IsSkipped() || got.Reason != "タスクを人に戻している" {
		t.Errorf("request = %+v, %v, want skipped as handed back", got, err)
	}
	var runs int64
	if err := a.gdb.Table("agent_runs").Where("task_id = ?", uuid.UUID(taskID)).Count(&runs).Error; err != nil || runs != 1 {
		t.Errorf("runs = %d, %v, want 1", runs, err)
	}
}
