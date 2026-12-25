package appagentrun_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

const (
	movedText         = "タスクが別のプロジェクトへ移されたため、作業を止めました。必要なら、もう一度エージェントをメンションしてください。"
	movedUnstartedTxt = "タスクが別のプロジェクトへ移されたため、作業しませんでした。必要なら、もう一度エージェントをメンションしてください。"
)

// move は owner が tk をプロジェクト to へ移す。
func (e *execEnv) move(t *testing.T, tk task.Task, to project.ID) {
	t.Helper()
	if _, err := e.tasks.Move(context.Background(), e.owner.ID, e.ws, tk.ID, to); err != nil {
		t.Error(err)
	}
}

// mustEndMoved は run id が task_moved で中止になったことを確かめる。
func (e *execEnv) mustEndMoved(t *testing.T, id agentrun.ID) {
	t.Helper()
	if r := e.run(t, id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonTaskMoved {
		t.Errorf("run = %+v, want canceled by task_moved", r)
	}
}

// 同じ応答の 1 つ目の道具の間に、タスクを非公開のプロジェクトから移して依頼者を元のプロジェクトから外したら、元のプロジェクトの
// リポジトリを扱う 2 つ目の道具を動かさずに止め、作業場所を消す。移していなければ最後まで進む。
func TestExecutor_TaskMovedBetweenTools(t *testing.T) {
	for _, moved := range []bool{true, false} {
		t.Run(map[bool]string{true: "移した", false: "移していない"}[moved], func(t *testing.T) {
			e := newExecEnv(t)
			sb := &fakeSandbox{}
			e.sandbox = sb
			ctx := context.Background()
			tk := e.newTask(t, "SECRET", project.VisibilityPrivate)
			dest := e.newTask(t, "DST", project.VisibilityPublic)
			for _, x := range []project.Participant{e.aliceParticipant(), e.agentParticipant()} {
				if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, tk.ProjectID, x); err != nil {
					t.Fatal(err)
				}
			}
			id := e.queue(t, tk, agentrun.DefaultTokenLimit())
			var ran []string
			tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
				"run_command": func(_ context.Context, r agentrun.Run, call appagentrun.ToolCall) (agentrun.ToolResult, error) {
					ran = append(ran, call.ID)
					if moved && call.ID == "tu1" {
						e.move(t, tk, dest.ProjectID)
						if err := e.projects.RemoveParticipant(ctx, e.owner.ID, e.ws, tk.ProjectID, e.aliceParticipant()); err != nil {
							t.Error(err)
						}
					}
					return agentrun.ToolResult{RunID: r.ID, ToolUseID: call.ID, Tool: call.Name, Content: "ok", Summary: "動かした"}, nil
				},
			}}
			p := &fakeProvider{script: []scripted{{reply: toolUse(1, runCommand("tu1"), runCommand("tu2"))}, {reply: endTurn(2, "直しました")}}}

			if err := e.executor(p, tools).Run(ctx, id); err != nil {
				t.Fatal(err)
			}
			wantRan, wantCalls, wantComment := []string{"tu1", "tu2"}, 2, "直しました"
			if moved {
				wantRan, wantCalls, wantComment = []string{"tu1"}, 1, movedText
				e.mustEndMoved(t, id)
			} else if r := e.run(t, id); !r.State.IsCompleted() {
				t.Errorf("run = %+v, want completed", r)
			}
			if !slices.Equal(ran, wantRan) {
				t.Errorf("ran = %v, want %v", ran, wantRan)
			}
			if n := len(p.Calls()); n != wantCalls {
				t.Errorf("calls = %d, want %d", n, wantCalls)
			}
			if got := e.agentComments(t, tk); !slices.Equal(got, []string{e.mentionAlice() + wantComment}) {
				t.Errorf("comments = %q, want %q", got, wantComment)
			}
			if got := sb.Removed(); !slices.Contains(got, id) {
				t.Errorf("removed = %v, want the sandbox removed", got)
			}
		})
	}
}

// 待機の間に移したら、モデルを呼ばず、担当者にもならずに止める。
func TestExecutor_TaskMovedBeforeStart(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	e.move(t, tk, dest.ProjectID)
	p := &fakeProvider{}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	e.mustEndMoved(t, id)
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
	if got := e.task(t, tk.ID); len(got.Assignees) != 0 {
		t.Errorf("assignees = %+v, want none", got.Assignees)
	}
	if got, want := e.agentComments(t, tk), []string{e.mentionAlice() + movedUnstartedTxt}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

// 親と一緒に移った子タスクの run も止める。
func TestExecutor_SubtaskMovedWithParent(t *testing.T) {
	e := newExecEnv(t)
	parent := e.newTask(t, "TM", project.VisibilityPublic)
	child := e.subtask(t, e.owner, parent, "画面に出す")
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	id := e.queue(t, child, agentrun.DefaultTokenLimit())
	e.move(t, parent, dest.ProjectID)

	if err := e.executor(&fakeProvider{}, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	e.mustEndMoved(t, id)
}

// モデルや時間のかかる道具を呼ぶ間に移したら、応答を待たずに watcher が呼び出しを取り消して止める。
func TestExecutor_TaskMovedDuringCall(t *testing.T) {
	for _, during := range []string{"モデル", "道具"} {
		t.Run(during, func(t *testing.T) {
			e := newExecEnv(t)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			dest := e.newTask(t, "DST", project.VisibilityPublic)
			id := e.queue(t, tk, agentrun.DefaultTokenLimit())
			p := &fakeProvider{script: []scripted{{wait: true, before: func() { e.move(t, tk, dest.ProjectID) }}}}
			if during == "道具" {
				p.script = []scripted{{reply: toolUse(1, runCommand("tu1"))}}
			}
			tools := externalTools{Tools: e.tools, ext: map[string]extFunc{
				"run_command": func(ctx context.Context, _ agentrun.Run, _ appagentrun.ToolCall) (agentrun.ToolResult, error) {
					e.move(t, tk, dest.ProjectID)
					<-ctx.Done()
					return agentrun.ToolResult{}, ctx.Err()
				},
			}}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := e.executor(p, tools).Run(ctx, id); err != nil {
				t.Fatalf("the call was not canceled: %v", err)
			}
			e.mustEndMoved(t, id)
			if got := e.toolResults(t, id, 1); len(got) != 0 {
				t.Errorf("tool results = %+v, want none", got)
			}
		})
	}
}

// 確かめる前に元のプロジェクトへ戻っていれば、run は続く。
func TestExecutor_TaskMovedBack(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	e.move(t, tk, dest.ProjectID)
	e.move(t, tk, tk.ProjectID)
	p := &fakeProvider{script: []scripted{{reply: endTurn(1, "直しました")}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, id); !r.State.IsCompleted() {
		t.Errorf("run = %+v, want completed", r)
	}
}

// CI 待ちの間に移したら、CI の結果を待たず、元のリポジトリの CI も読まずに、次の見回りで止めて作業場所を消す。
func TestWatchCI_TaskMoved(t *testing.T) {
	e := newExecEnv(t)
	sb := &fakeSandbox{}
	e.sandbox = sb
	api := newCIAPI(github.CheckPending)
	e.github = api
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	id := e.park(t, tk, ciSHA)
	read := false
	api.OnCall = func() { read = true }
	e.move(t, tk, dest.ProjectID)

	e.watchCI()

	e.mustEndMoved(t, id)
	if read {
		t.Error("CI of the original repository was read")
	}
	if got, want := e.agentComments(t, tk), []string{e.mentionAlice() + movedText}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	if got := sb.Removed(); !slices.Equal(got, []agentrun.ID{id}) {
		t.Errorf("removed = %v, want [%v]", got, id)
	}
}

// 確認待ちの間に移したら、返事で再開した run は、モデルを呼ばずに止まる。返事を書いた人にも頼み直しが要ることを知らせる。
func TestReply_TaskMovedEndsAfterReply(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	id, q := e.parkAsking(t, tk)
	e.move(t, tk, dest.ProjectID)
	e.reply(t, e.owner, tk, q, "空にしてください")

	p := &fakeProvider{}
	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	e.mustEndMoved(t, id)
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
	want := e.mentionAlice() + movedText + "\n\n" + mentionUser(e.owner.ID) + pendingRequestText
	if got := e.agentComments(t, tk); len(got) != 2 || got[1] != want {
		t.Errorf("comments = %q, want the last %q", got, want)
	}
}

// 自動化の run も止める。人に戻した印も担当者も付けず、元のプロジェクトの自動修正の連絡先もメンションしない。
func TestExecutor_AutomatedTaskMoved(t *testing.T) {
	e := newExecEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	sa := e.enableAutofix(t, tk, e.owner.ID)
	id := e.queueAutomated(t, tk, sa)
	p := &fakeProvider{script: []scripted{{reply: toolUse(1, readTask("tu1")), before: func() { e.move(t, tk, dest.ProjectID) }}}}

	if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	e.mustEndMoved(t, id)
	if got := e.task(t, tk.ID); got.IsHandedBack() || hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want not handed back", got)
	}
	if got := e.agentComments(t, tk); !slices.Equal(got, []string{movedText}) {
		t.Errorf("comments = %q, want %q", got, movedText)
	}
}

// 流れの中の run の間に移したら、run を止め、流れも次の見回りで終える。コメントは run の 1 件だけで、流れから外した PR の
// リポジトリの名前を移した先に書かない。
func TestWatch_TaskMovedDuringFlowRun(t *testing.T) {
	for _, phase := range []agentrun.FlowPhase{agentrun.PhaseWaitingReview, agentrun.PhaseWaitingFix} {
		t.Run(string(phase), func(t *testing.T) {
			e := newFlowEnv(t)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			dest := e.newTask(t, "DST", project.VisibilityPublic)
			f := e.newFlow(tk, phase, 1)
			f.PRs = append(f.PRs, agentrun.FlowPR{RepositoryID: 999, FullName: "acme/secret", Number: 3, Drop: agentrun.DropNotLinked})
			run, f := e.flowRun(t, tk, f, nil)
			e.move(t, tk, dest.ProjectID)

			if err := e.executor(&fakeProvider{}, e.tools).Run(context.Background(), run); err != nil {
				t.Fatal(err)
			}
			e.mustEndMoved(t, run)
			e.watchFlows()
			e.mustEnd(t, f.ID, agentrun.EndRunEnded)
			e.watchFlows()
			if n := e.runCount(t, tk); n != 1 {
				t.Errorf("runs = %d, want no next run", n)
			}
			got := slices.Concat(e.commentsOf(t, tk, e.agent), e.commentsOf(t, tk, e.reviewer))
			if len(got) != 1 || !strings.HasSuffix(got[0], movedUnstartedTxt) {
				t.Errorf("comments = %q, want only %q", got, movedUnstartedTxt)
			}
		})
	}
}

// 待っている流れの間に、タスクを非公開のプロジェクトから移して依頼者を元のプロジェクトから外したら、次の run を立てず、GitHub も
// 読まずに流れを終え、依頼者に 1 回だけ伝える。コメントに、流れの PR のリポジトリの名前を出さない。移していなければ続く。
func TestWatch_TaskMovedWhileFlowWaits(t *testing.T) {
	for _, phase := range []agentrun.FlowPhase{agentrun.PhaseWaitingCI, agentrun.PhaseWaitingReview, agentrun.PhaseWaitingFix} {
		for _, moved := range []bool{true, false} {
			t.Run(string(phase)+map[bool]string{true: "/移した", false: "/移していない"}[moved], func(t *testing.T) {
				e := newFlowEnv(t)
				e.setReviewer(t, e.reviewer.ID)
				tk := e.privateTask(t)
				dest := e.newTask(t, "DST", project.VisibilityPublic)
				e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
				f := e.newFlow(tk, phase, 1)
				f.PRs = append(f.PRs, agentrun.FlowPR{RepositoryID: 999, FullName: "acme/secret", Number: 3, Lines: 9999, Drop: agentrun.DropTooLarge})
				id := e.saveFlow(t, f)
				if moved {
					e.move(t, tk, dest.ProjectID)
					if err := e.projects.RemoveParticipant(context.Background(), e.owner.ID, e.ws, tk.ProjectID, e.aliceParticipant()); err != nil {
						t.Fatal(err)
					}
				}

				e.watchFlows()
				if !moved {
					if got := e.flow(t, id); got.Phase.IsEnded() || e.gh.Calls == 0 {
						t.Errorf("flow = %+v, github calls = %d, want going on", got, e.gh.Calls)
					}
					return
				}
				e.mustEnd(t, id, agentrun.EndTaskMoved)
				e.watchFlows()
				if n := e.runCount(t, tk); n != 0 {
					t.Errorf("runs = %d, want 0", n)
				}
				if n := e.gh.Calls + e.gh.appCalls; n != 0 {
					t.Errorf("github calls = %d, want 0", n)
				}
				e.mustComment(t, tk, e.agent, movedText)
				e.mustComment(t, tk, e.reviewer)
			})
		}
	}
}

// 自動化の run が始めた流れは、移したら終えるが、人に戻さず、元のプロジェクトの自動修正の連絡先もメンションしない。
func TestWatch_AutomatedFlowTaskMoved(t *testing.T) {
	e := newFlowEnv(t)
	tk, id := e.automatedFlow(t, agentrun.PhaseWaitingReview)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	e.move(t, tk, dest.ProjectID)

	e.watchFlows()
	e.mustEnd(t, id, agentrun.EndTaskMoved)
	if got := e.task(t, tk.ID); got.IsHandedBack() || hasUserAssignee(got, e.owner.ID) {
		t.Errorf("task = %+v, want not handed back", got)
	}
	if got := e.commentsOf(t, tk, e.agent); !slices.Equal(got, []string{movedText}) {
		t.Errorf("comments = %q, want %q", got, movedText)
	}
}

// 見回りが流れを確かめてから次の run を立てるまでの間に移したら、立った run は元のプロジェクトのものになり、始める前に止まる。
// 流れもそのまま終わり、次の run は立たない。
func TestWatch_TaskMovedWhileStartingFlowRun(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	dest := e.newTask(t, "DST", project.VisibilityPublic)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	id := e.saveFlow(t, e.newFlow(tk, agentrun.PhaseWaitingFix, 1))
	e.gh.OnCall = func() {
		e.gh.OnCall = nil
		e.move(t, tk, dest.ProjectID)
	}
	e.watchFlows()
	run := e.mustPhase(t, id, agentrun.PhaseFixing).Run

	p := &fakeProvider{}
	if err := e.executor(p, e.tools).Run(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	e.mustEndMoved(t, run)
	if n := len(p.Calls()); n != 0 {
		t.Errorf("calls = %d, want 0", n)
	}
	e.watchFlows()
	e.mustEnd(t, id, agentrun.EndRunEnded)
	if n := e.runCount(t, tk); n != 1 {
		t.Errorf("runs = %d, want 1", n)
	}
	e.mustComment(t, tk, e.agent, movedUnstartedTxt)
}

// 流れを始めた run が無く、移されたか分からなければ、続けずに終える。
func TestWatch_FlowWithoutTriggerStops(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
	if err := e.runs.CreateFlow(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	e.watchFlows()
	e.mustEnd(t, f.ID, agentrun.EndTaskMoved)
	if n := e.runCount(t, tk); n != 0 {
		t.Errorf("runs = %d, want 0", n)
	}
}

// 流れの中の run が終わった後、見回りが流れを終える前に移したときも、流れの終わりのコメントにリポジトリの名前を出さない。
func TestWatch_TaskMovedAfterFlowRunEnded(t *testing.T) {
	secret := agentrun.FlowPR{RepositoryID: 999, FullName: "acme/secret", Number: 3, Drop: agentrun.DropNotLinked}
	t.Run("提案の承認で完了した", func(t *testing.T) {
		e := newFlowEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		dest := e.newTask(t, "DST", project.VisibilityPublic)
		id := e.approveFixProposal(t, tk, secret)
		e.move(t, tk, dest.ProjectID)
		e.watchFlows()
		e.mustEnd(t, id, agentrun.EndRunEnded)
		if got := e.commentsOf(t, tk, e.agent); got[len(got)-1] != splitText {
			t.Errorf("comments = %q, want the last %q", got, splitText)
		}
	})
	t.Run("コメントせずに中止になった", func(t *testing.T) {
		e := newFlowEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		dest := e.newTask(t, "DST", project.VisibilityPublic)
		f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
		f.PRs = append(f.PRs, secret)
		run, f := e.flowRun(t, tk, f, nil)
		e.edit(t, run, func(r agentrun.Run) (agentrun.Run, error) { return r.End(agentrun.ReasonAgentDeleted, e.clock.Now()) })
		e.move(t, tk, dest.ProjectID)
		e.watchFlows()
		e.mustEnd(t, f.ID, agentrun.EndTaskMoved)
		got := slices.Concat(e.commentsOf(t, tk, e.agent), e.commentsOf(t, tk, e.reviewer))
		if !slices.Equal(got, []string{e.mentionAlice() + movedText}) {
			t.Errorf("comments = %q, want only %q", got, movedText)
		}
	})
}

// 見回りが GitHub を読む間に移され、その回で見る PR が無くなったときも、移されたものとして終え、外した PR のリポジトリの名前を
// 出さない。
func TestWatch_TaskMovedWhileReadingPullRequests(t *testing.T) {
	for _, phase := range []agentrun.FlowPhase{agentrun.PhaseWaitingCI, agentrun.PhaseWaitingReview} {
		t.Run(string(phase), func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			dest := e.newTask(t, "DST", project.VisibilityPublic)
			e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
			e.setHead(7, func(h *github.PullRequestHead) { h.State = github.PRStateClosed })
			f := e.newFlow(tk, phase, 1)
			f.PRs = append(f.PRs, agentrun.FlowPR{RepositoryID: 999, FullName: "acme/secret", Number: 3, Drop: agentrun.DropNotLinked})
			id := e.saveFlow(t, f)
			e.gh.OnCall = func() {
				e.gh.OnCall = nil
				e.move(t, tk, dest.ProjectID)
			}

			e.watchFlows()
			e.mustEnd(t, id, agentrun.EndTaskMoved)
			e.mustComment(t, tk, e.agent, movedText)
			e.mustComment(t, tk, e.reviewer)
		})
	}
}
