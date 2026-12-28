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
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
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
	taskID, runID := a.onlyRun(t)
	c := a.runAgent(t, runID, "CI の失敗を直せませんでした。")

	run, err := c.agentRunRepo.Find(ctx, runID)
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
	commentsPage, err := c.comments.List(ctx, a.owner.ID, a.ws, taskID, appcomment.PageRequest{})
	comments := commentsPage.Items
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
	next := a.failAgain(t, "sha-2")
	got, err := a.gh.FindAutomationForUpdate(ctx, next.ID)
	if err != nil || !got.State.IsSkipped() || got.Reason != "タスクを人に戻している" {
		t.Errorf("request = %+v, %v, want skipped as handed back", got, err)
	}
	var runs int64
	if err := a.gdb.Table("agent_runs").Where("task_id = ?", uuid.UUID(taskID)).Count(&runs).Error; err != nil || runs != 1 {
		t.Errorf("runs = %d, %v, want 1", runs, err)
	}
}

// 配線の通し: 自動化の run が、設定をオフにされて requester_lost_access で止まったら、人に戻さない(印も担当者もメンションも
// 付けない。人が自動の修正を止めたので)。設定をオンに戻した後に同じ PR の新しい head の CI が落ちれば、また自動化の run を立てる。
func TestAgent_AutomationStoppedBySettingIsNotHandedBack(t *testing.T) {
	if testing.Short() {
		t.Skip("実 DB を使う")
	}
	ctx := context.Background()
	a := newAutofixWorld(t)
	a.flush(t)
	taskID, runID := a.onlyRun(t)
	if _, err := a.autofix.Update(ctx, a.owner.ID, a.ws, a.project.ID, appproject.AutofixInput{}); err != nil {
		t.Fatal(err)
	}
	c := a.runAgent(t, runID, "直しました。")

	run, err := c.agentRunRepo.Find(ctx, runID)
	if err != nil || run.EndReason != agentrun.ReasonRequesterLostAccess || run.NeedsHuman() {
		t.Fatalf("run = %+v, %v, want requester_lost_access", run, err)
	}
	v, err := c.tasks.Get(ctx, a.owner.ID, a.ws, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Task.IsHandedBack() || slices.Contains(v.Task.Assignees, task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(a.owner.ID)}) {
		t.Errorf("task = handed back %v, assignees %v, want not handed back", v.Task.IsHandedBack(), v.Task.Assignees)
	}
	commentsPage, err := c.comments.List(ctx, a.owner.ID, a.ws, taskID, appcomment.PageRequest{})
	comments := commentsPage.Items
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range comments {
		if body := x.Comment.Body.String(); x.Comment.Author == a.bot.Principal() && (strings.Contains(body, "<@") || strings.Contains(body, "人に戻しました")) {
			t.Errorf("end comment = %q, want no mention and no hand back", body)
		}
	}

	if _, err := a.autofix.Update(ctx, a.owner.ID, a.ws, a.project.ID, a.input); err != nil {
		t.Fatal(err)
	}
	next := a.failAgain(t, "sha-2")
	got, err := a.gh.FindAutomationForUpdate(ctx, next.ID)
	if err != nil || !got.State.IsDone() {
		t.Errorf("request = %+v, %v, want done", got, err)
	}
	var runs int64
	if err := a.gdb.Table("agent_runs").Where("task_id = ?", uuid.UUID(taskID)).Count(&runs).Error; err != nil || runs != 2 {
		t.Errorf("runs = %d, %v, want 2", runs, err)
	}
}

// onlyRun は、worker が立てた PR のタスクと、その 1 つだけの run を返す。
func (a autofixWorld) onlyRun(t *testing.T) (task.ID, agentrun.ID) {
	t.Helper()
	linked, err := a.gh.LinkedTaskIDs(context.Background(), a.pr.ID)
	if err != nil || len(linked) != 1 {
		t.Fatalf("linked = %+v, %v", linked, err)
	}
	var ids []uuid.UUID
	if err := a.gdb.Raw(`SELECT id FROM agent_runs WHERE task_id = ?`, uuid.UUID(linked[0].Task)).Scan(&ids).Error; err != nil || len(ids) != 1 {
		t.Fatalf("runs = %v, %v", ids, err)
	}
	return linked[0].Task, agentrun.ID(ids[0])
}

// runAgent は agent の配線(executorDeps)で組んだ Executor で run id を、LLM が text で終える形で進め、使った core を返す。
func (a autofixWorld) runAgent(t *testing.T, id agentrun.ID, text string) core {
	t.Helper()
	events := &apptest.Recorder{}
	c := newCore(a.gdb, events, a.objects, a.ghConfig, true)
	tools := appagentrun.NewTools(appagentrun.ToolsDeps{Tasks: c.tasks, Comments: c.comments, Statuses: c.statusRepo, Scopes: c.workspaces})
	executor := appagentrun.NewExecutor(executorDeps(a.gdb, c, events, endingProvider{text: text}, tools, nil))
	if err := executor.Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	return c
}

// failAgain は Renovate が積み直した head sha の CI がまた落ちたことにして依頼を積み、worker に処理させて、その依頼を返す。
func (a autofixWorld) failAgain(t *testing.T, sha string) github.AutomationRequest {
	t.Helper()
	a.api.Heads[42] = github.PullRequestHead{Number: 42, State: github.PRStateOpen, HeadSHA: sha, AuthorID: github.RenovateBotID}
	a.api.CheckRunsOf[sha] = []github.CheckRun{{ID: 9, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"}}
	a.api.JobsOf[9] = github.Job{ID: 9, Steps: 3}
	now := time.Now().UTC().Truncate(time.Second)
	req := github.NewAutomationRequest(a.ws, github.AutomationRenovateCIFix, a.pr.ID, sha, now, now.Add(-github.FixSettleInterval))
	if err := a.gh.EnqueueAutomation(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	a.flush(t)
	return req
}
