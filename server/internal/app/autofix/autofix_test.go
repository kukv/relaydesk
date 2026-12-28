package appautofix_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appautofix "github.com/kukv/relaydesk/server/internal/app/autofix"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	repoID   = github.RepositoryID(10)
	repoName = "acct/app"
	prNumber = 42
	prURL    = "https://github.example/acct/app/pull/42"
	prTitle  = "chore(deps): update foo to v2"
)

// targets は TargetFor のフェイク。off ならどのリポジトリも ErrNotFound。
type targets struct {
	target appproject.AutofixTarget
	ws     workspace.ID
	off    bool
	// err があれば TargetFor はそのエラーで失敗する。
	err error
}

func (f *targets) TargetFor(_ context.Context, ws workspace.ID, githubRepo int64) (appproject.AutofixTarget, error) {
	if f.err != nil {
		return appproject.AutofixTarget{}, f.err
	}
	if f.off || ws != f.ws || githubRepo != f.target.Repo.GitHubRepositoryID {
		return appproject.AutofixTarget{}, fmt.Errorf("%w: autofix target", domain.ErrNotFound)
	}
	return f.target, nil
}

// linkCall は LinkStored に渡されたもの。
type linkCall struct {
	actor  user.ID
	task   task.ID
	repo   github.RepositoryID
	number int
}

// gh は appgithub.Service の自動修正が使う部分のフェイク。LinkStored は repo に人の紐づけ(閉じる種類)を書く。
type gh struct {
	api       *githubtest.API
	repo      *githubtest.Repo
	project   project.ID
	noInstall bool
	links     []linkCall
}

func (f *gh) APIForWorkspace(context.Context, workspace.ID) (appgithub.API, error) { return f.api, nil }

func (f *gh) InstallationForRepository(context.Context, workspace.ID, string) (int64, error) {
	if f.noInstall {
		return 0, fmt.Errorf("%w: installation", domain.ErrNotFound)
	}
	return 1, nil
}

func (f *gh) LinkStored(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, repo github.RepositoryID, number int) (bool, error) {
	f.links = append(f.links, linkCall{actor: actor, task: id, repo: repo, number: number})
	p, ok := f.repo.PullRequest(ws, repo, number)
	if !ok {
		return false, fmt.Errorf("%w: pull request", domain.ErrNotFound)
	}
	f.repo.SetTaskProject(id, f.project)
	return f.repo.Link(ctx, ws, id, p.ID, activity.ActorUser, github.LinkCloses)
}

// tasks は apptask.Service の自動修正が使う部分のフェイク。
type tasks struct {
	byID     map[task.ID]task.Task
	created  []createCall
	handBack []handBackCall
	// locked は LockShared で押さえたタスク。createErr があれば Create はそのエラーで失敗する。
	locked    []task.ID
	createErr error
}

func (f *tasks) LockShared(_ context.Context, _ user.ID, _ workspace.ID, id task.ID) (access.ProjectScope, task.Task, error) {
	t, ok := f.byID[id]
	if !ok {
		return access.ProjectScope{}, task.Task{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	f.locked = append(f.locked, id)
	return access.ProjectScope{}, t, nil
}

type createCall struct {
	actor user.ID
	in    apptask.NewTask
}

type handBackCall struct {
	actor, contact user.ID
	task           task.ID
}

func (f *tasks) Create(_ context.Context, actor user.ID, ws workspace.ID, pid project.ID, in apptask.NewTask) (apptask.TaskView, error) {
	if f.createErr != nil {
		return apptask.TaskView{}, f.createErr
	}
	f.created = append(f.created, createCall{actor: actor, in: in})
	t := task.Task{ID: task.NewID(), WorkspaceID: ws, ProjectID: pid, Title: in.Title, Body: in.Body, CreatedBy: actor.Principal()}
	f.byID[t.ID] = t
	return apptask.TaskView{Task: t}, nil
}

func (f *tasks) Get(_ context.Context, _ user.ID, _ workspace.ID, id task.ID) (apptask.TaskView, error) {
	t, ok := f.byID[id]
	if !ok {
		return apptask.TaskView{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return apptask.TaskView{Task: t}, nil
}

func (f *tasks) HandBack(_ context.Context, actor user.ID, _ workspace.ID, id task.ID, contact user.ID) error {
	f.handBack = append(f.handBack, handBackCall{actor: actor, contact: contact, task: id})
	t := f.byID[id]
	t.HandedBack = true
	t.Assignees = append(slices.Clone(t.Assignees), task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(contact)})
	f.byID[id] = t
	return nil
}

// statuses は appstatus.Service.List のフェイク。ワークスペースのステータスは未着手 open・完了 done・中止 canceled の 3 つで、
// フェイクのタスク(Create)はステータスのゼロ値を持つので、ゼロ値も未着手として返す。
type statuses struct {
	open, done, canceled status.Status
}

func newStatuses() *statuses {
	return &statuses{
		open:     status.Status{ID: status.ID{}, Category: status.CategoryNotStarted},
		done:     status.Status{ID: status.NewID(), Category: status.CategoryDone},
		canceled: status.Status{ID: status.NewID(), Category: status.CategoryCanceled},
	}
}

func (f *statuses) List(context.Context, user.ID, workspace.ID) ([]status.Status, error) {
	return []status.Status{f.open, f.done, f.canceled}, nil
}

// comments は appcomment.Service.Create のフェイク。
type comments struct {
	posted []postCall
}

type postCall struct {
	actor user.ID
	task  task.ID
	body  comment.Body
}

func (f *comments) Create(_ context.Context, actor user.ID, _ workspace.ID, id task.ID, _ comment.ID, _ bool, body comment.Body,
	_ map[agent.ID]agentrun.Override,
) (appcomment.CommentRecord, error) {
	f.posted = append(f.posted, postCall{actor: actor, task: id, body: body})
	return appcomment.CommentRecord{}, nil
}

// runs は Dispatcher.StartAutomation と、run の状態の読み取りのフェイク。立てた run はタスクで動いているものになる。
type runs struct {
	started []startCall
	active  map[task.ID]bool
	busy    bool
	// flows は終わっていないレビューの流れがあるタスク。takenOver は人が引き取ったタスク(人の依頼の run がある・最後の
	// 自動化の run か流れを人が止めた)。
	flows     map[task.ID]bool
	takenOver map[task.ID]bool
}

type startCall struct {
	task      task.Task
	agent     agent.ID
	requester user.ID
	body      string
}

func (f *runs) StartAutomation(_ context.Context, t task.Task, a agent.ID, requester user.ID, body string) error {
	f.started = append(f.started, startCall{task: t, agent: a, requester: requester, body: body})
	f.active[t.ID] = true
	return nil
}

func (f *runs) HasActiveRunForTask(_ context.Context, t task.ID) (bool, error) {
	return f.active[t], nil
}

func (f *runs) HasActiveAutomatedRun(context.Context, workspace.ID, int64) (bool, error) {
	return f.busy, nil
}

func (f *runs) HasActiveFlowForTask(_ context.Context, t task.ID) (bool, error) {
	return f.flows[t], nil
}

func (f *runs) TakenOverByHuman(_ context.Context, t task.ID) (bool, error) {
	return f.takenOver[t], nil
}

type env struct {
	proc     *appautofix.AutofixProcessor
	repo     *githubtest.Repo
	api      *githubtest.API
	targets  *targets
	gh       *gh
	tasks    *tasks
	comments *comments
	statuses *statuses
	runs     *runs
	now      *time.Time
	ws       workspace.ID
	sa       user.ID
	contact  user.ID
	agent    agent.ID
	pid      project.ID
	pr       github.PullRequest
}

// newEnv は Renovate の PR #42 の head sha-1 で Actions のジョブ test が動いて落ち、main(main-1)では test が通っている
// 状態で、オンの設定と待ちの依頼 1 件(積んでから 10 分たったもの)を置く。
func newEnv(t *testing.T) *env {
	t.Helper()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	e := &env{
		repo: githubtest.NewRepo(), now: &now, ws: workspace.NewID(), sa: user.NewID(), contact: user.NewID(),
		agent: agent.NewID(), pid: project.NewID(),
		tasks: &tasks{byID: map[task.ID]task.Task{}}, comments: &comments{}, statuses: newStatuses(), runs: &runs{active: map[task.ID]bool{}},
	}
	e.api = &githubtest.API{
		Heads: map[int]github.PullRequestHead{prNumber: {
			Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-1", AuthorID: github.RenovateBotID,
		}},
		CheckRunsOf: map[string][]github.CheckRun{
			"sha-1":  {{ID: 7, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"}},
			"main-1": {{ID: 8, Name: "test", Status: "completed", Conclusion: "success", App: "github-actions"}},
		},
		JobsOf: map[int64]github.Job{7: {ID: 7, Steps: 3, RunnerName: "runner-1"}},
		InTx:   githubtest.InTx,
		Git: &githubtest.Git{
			Repos:    map[string]github.RepoInfo{repoName: {ID: int64(repoID), FullName: repoName, DefaultBranch: "main"}},
			Branches: map[string]github.BranchInfo{repoName + ":main": {Name: "main", HeadSHA: "main-1"}},
		},
	}
	e.gh = &gh{api: e.api, repo: e.repo, project: e.pid}
	settings := project.AutofixSettings{ProjectID: e.pid, Enabled: true, Agent: e.agent, Contact: e.contact, EnabledAt: now.Add(-time.Hour)}
	e.targets = &targets{ws: e.ws, target: appproject.AutofixTarget{
		Settings: settings, ServiceAccount: e.sa, Warnings: []project.AutofixWarning{},
		Repo: project.WorkRepository{ProjectID: e.pid, GitHubRepositoryID: int64(repoID), FullName: repoName, InstallationID: 1},
	}}
	e.pr = github.PullRequest{
		ID: github.NewPullRequestID(), WorkspaceID: e.ws, Repository: repoID, RepositoryName: repoName, Number: prNumber,
		Title: prTitle, HeadSHA: "sha-1", URL: prURL, State: github.PRStateOpen, Author: github.Author{ID: github.RenovateBotID},
	}
	e.repo.SeedPullRequest(e.pr)
	e.proc = appautofix.NewAutofixProcessor(appautofix.AutofixDeps{
		Requests: e.repo, Targets: e.targets, GitHub: e.gh, Tasks: e.tasks, Statuses: e.statuses, Comments: e.comments, Runs: e.runs,
		RunState: e.runs, Tx: e.repo.Tx(), Now: func() time.Time { return *e.now },
	})
	e.enqueue(t, "sha-1")
	return e
}

// settle は、依頼を積んでから Renovate の更新が落ち着いたとみなすまでの時間。
const settle = 10 * time.Minute

// enqueue は PR の head sha の待ちの依頼を、積んでから settle たったものとして積む。
func (e *env) enqueue(t *testing.T, sha string) github.AutomationRequest {
	t.Helper()
	return e.enqueueAt(t, sha, e.now.Add(-settle))
}

// enqueueAt は PR の head sha の待ちの依頼を、時刻 at に積む。
func (e *env) enqueueAt(t *testing.T, sha string, at time.Time) github.AutomationRequest {
	t.Helper()
	r := github.NewAutomationRequest(e.ws, github.AutomationRenovateCIFix, e.pr.ID, sha, at, at)
	if err := e.repo.Tx().InTx(context.Background(), func(ctx context.Context) error { return e.repo.EnqueueAutomation(ctx, r) }); err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) flush(t *testing.T) {
	t.Helper()
	if err := e.proc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// last は最後に積んだ依頼の今の状態。
func (e *env) last(t *testing.T) github.AutomationRequest {
	t.Helper()
	all := e.repo.AutomationRequests()
	if len(all) == 0 {
		t.Fatal("no requests")
	}
	return all[len(all)-1]
}

// 動いて落ち、main では通っている → サービスアカウントとしてタスクを作り(タイトル・本文は決まりどおり)、PR を閉じる種類で
// 紐づけ、サービスアカウントを依頼者にした run を設定のエージェントで立てる。依頼は済み。
func TestProcessor_CreatesTaskLinkAndRun(t *testing.T) {
	e := newEnv(t)
	e.flush(t)

	if len(e.tasks.created) != 1 {
		t.Fatalf("created = %+v", e.tasks.created)
	}
	c := e.tasks.created[0]
	if c.actor != e.sa || c.in.Title.String() != "Renovate の CI を直す: "+prTitle || c.in.Body.String() != prURL || c.in.HasParent {
		t.Errorf("create = %+v", c)
	}
	if len(e.gh.links) != 1 || e.gh.links[0].actor != e.sa || e.gh.links[0].repo != repoID || e.gh.links[0].number != prNumber {
		t.Errorf("links = %+v", e.gh.links)
	}
	linked, _ := e.repo.LinkedTaskIDs(context.Background(), e.pr.ID)
	if len(linked) != 1 || linked[0].Kind != github.LinkCloses {
		t.Errorf("linked = %+v, want closes", linked)
	}
	if len(e.runs.started) != 1 {
		t.Fatalf("started = %+v", e.runs.started)
	}
	s := e.runs.started[0]
	if s.requester != e.sa || s.agent != e.agent || s.task.ID != linked[0].Task || s.body != github.FixPrompt(e.pr) {
		t.Errorf("start = %+v", s)
	}
	if r := e.last(t); !r.State.IsDone() || r.FinishedAt.IsZero() {
		t.Errorf("request = %+v, want done", r)
	}
	if e.api.CalledInTx {
		t.Error("github was called inside the transaction")
	}
}

// run への依頼文は固定の文で、PR のタイトル・本文を入れない。
func TestStartAutomation_NoQuestionInBody(t *testing.T) {
	e := newEnv(t)
	e.flush(t)
	if len(e.runs.started) != 1 {
		t.Fatalf("started = %+v", e.runs.started)
	}
	body := e.runs.started[0].body
	if strings.Contains(body, prTitle) || !strings.Contains(body, prURL) || !strings.Contains(body, "#42") {
		t.Errorf("body = %q", body)
	}
}

// Renovate が積み直してまた落ちた(新しい SHA の依頼)→ 同じタスクに次の run を立て、新しいタスクは作らない。
func TestProcessor_ReusesTaskOnSecondFailure(t *testing.T) {
	e := newEnv(t)
	e.flush(t)
	first := e.runs.started[0].task.ID
	e.runs.active = map[task.ID]bool{} // 最初の run は終わった
	e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-2", AuthorID: github.RenovateBotID}
	e.api.CheckRunsOf["sha-2"] = []github.CheckRun{{ID: 9, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"}}
	e.api.JobsOf[9] = github.Job{ID: 9, Steps: 2}
	e.enqueue(t, "sha-2")
	e.flush(t)

	if len(e.tasks.created) != 1 || len(e.runs.started) != 2 || e.runs.started[1].task.ID != first {
		t.Errorf("created = %d, started = %+v", len(e.tasks.created), e.runs.started)
	}
	// 使い回すタスクは、トランザクションの中でワークスペース → タスクの順に押さえてから使う(LockShared)。
	if !slices.Contains(e.tasks.locked, first) {
		t.Errorf("locked = %v, want the reused task", e.tasks.locked)
	}
	if r := e.last(t); !r.State.IsDone() {
		t.Errorf("request = %+v, want done", r)
	}
}

// main でも同じチェックが落ちている → タスクを作って紐づけ、連絡先に人に戻し(担当者・印)、決まりの文で連絡先をメンション
// する。run は立てず、依頼は見送り。
func TestProcessor_HandBackWhenMainFailing(t *testing.T) {
	e := newEnv(t)
	e.api.CheckRunsOf["main-1"] = []github.CheckRun{{ID: 8, Name: "test", Status: "completed", Conclusion: "failure", App: "github-actions"}}
	e.flush(t)

	if len(e.tasks.created) != 1 || len(e.gh.links) != 1 || len(e.runs.started) != 0 {
		t.Fatalf("created = %d, links = %d, started = %d", len(e.tasks.created), len(e.gh.links), len(e.runs.started))
	}
	if len(e.tasks.handBack) != 1 || e.tasks.handBack[0].actor != e.sa || e.tasks.handBack[0].contact != e.contact {
		t.Errorf("hand back = %+v", e.tasks.handBack)
	}
	tk := e.tasks.byID[e.tasks.handBack[0].task]
	if !tk.IsHandedBack() || !slices.Contains(tk.Assignees, task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.contact)}) {
		t.Errorf("task = %+v", tk)
	}
	want := "<@user:" + uuid.UUID(e.contact).String() + "> main でも同じチェックが落ちているので、自動では直しません。"
	if len(e.comments.posted) != 1 || e.comments.posted[0].actor != e.sa || e.comments.posted[0].body.String() != want {
		t.Errorf("comments = %+v", e.comments.posted)
	}
	if r := e.last(t); !r.State.IsSkipped() || r.Reason == "" {
		t.Errorf("request = %+v, want skipped with a reason", r)
	}
}

// 人に戻した印のあるタスクには run を立てない(依頼は見送り)。
func TestProcessor_SkipsHandedBack(t *testing.T) {
	e := newEnv(t)
	e.api.CheckRunsOf["main-1"] = []github.CheckRun{{ID: 8, Name: "test", Status: "completed", Conclusion: "failure"}}
	e.flush(t) // main でも落ちていて人に戻した
	e.api.CheckRunsOf["main-1"] = []github.CheckRun{{ID: 8, Name: "test", Status: "completed", Conclusion: "success"}}
	e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-2", AuthorID: github.RenovateBotID}
	e.api.CheckRunsOf["sha-2"] = e.api.CheckRunsOf["sha-1"]
	e.enqueue(t, "sha-2")
	e.flush(t)

	if len(e.runs.started) != 0 || len(e.tasks.created) != 1 {
		t.Errorf("started = %+v, created = %d", e.runs.started, len(e.tasks.created))
	}
	if r := e.last(t); !r.State.IsSkipped() {
		t.Errorf("request = %+v, want skipped", r)
	}
}

// タスクで run が動いている間に来た失敗 → 待ちのまま 1 分後に見直す(GitHub は読まない)。run が終わった後の見直しで、head が
// 変わっていれば・人に戻していれば見送り、Renovate が積み直したままなら(run の間に来た失敗を落とさず)run を立てる。
func TestProcessor_DefersWhileRunActive(t *testing.T) {
	for name, tt := range map[string]struct {
		after func(e *env, tk task.ID)
		start bool
	}{
		"積み直したまま": {start: true},
		"head が変わった": {after: func(e *env, _ task.ID) {
			e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-3", AuthorID: github.RenovateBotID}
		}},
		"人に戻した": {after: func(e *env, tk task.ID) {
			_ = e.tasks.HandBack(context.Background(), e.contact, workspace.ID{}, tk, e.contact) // フェイクは失敗しない
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.flush(t)
			first := e.runs.started[0].task.ID
			e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-2", AuthorID: github.RenovateBotID}
			e.api.CheckRunsOf["sha-2"] = e.api.CheckRunsOf["sha-1"]
			e.enqueue(t, "sha-2")
			calls := e.api.Calls
			e.flush(t)
			if r := e.last(t); !r.State.IsPending() || !r.NextAttemptAt.Equal(e.now.Add(time.Minute)) || len(e.runs.started) != 1 {
				t.Fatalf("request = %+v, started = %d, want pending while the run is active", r, len(e.runs.started))
			}
			if e.api.Calls != calls {
				t.Errorf("github calls = %d, want %d (decided from the DB)", e.api.Calls, calls)
			}

			e.runs.active[first] = false
			if tt.after != nil {
				tt.after(e, first)
			}
			*e.now = e.now.Add(time.Minute)
			e.flush(t)
			r := e.last(t)
			if started := len(e.runs.started) == 2; started != tt.start || r.State.IsDone() != tt.start || r.State.IsSkipped() == tt.start {
				t.Errorf("after the run: started = %d, request = %+v, want start %v", len(e.runs.started), r, tt.start)
			}
		})
	}
}

// 人が自動化の run を止めると、止める前に積まれて待っていた失敗の依頼は、見直したときに見送る(run を立て直さない)。
func TestProcessor_SkipsAfterHumanStopped(t *testing.T) {
	e := newEnv(t)
	e.flush(t)
	first := e.runs.started[0].task.ID
	e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-2", AuthorID: github.RenovateBotID}
	e.api.CheckRunsOf["sha-2"] = e.api.CheckRunsOf["sha-1"]
	e.enqueue(t, "sha-2")
	e.flush(t)
	if r := e.last(t); !r.State.IsPending() {
		t.Fatalf("request = %+v, want pending while the run is active", r)
	}
	// 人が run を止めた(canceled_by_user)。
	e.runs.active[first] = false
	e.runs.takenOver = map[task.ID]bool{first: true}
	*e.now = e.now.Add(time.Minute)
	calls := e.api.Calls
	e.flush(t)
	if r := e.last(t); !r.State.IsSkipped() || r.Reason != "人がタスクを引き取った" || len(e.runs.started) != 1 {
		t.Errorf("request = %+v, started = %d, want skipped after the person stopped", r, len(e.runs.started))
	}
	if e.api.Calls != calls {
		t.Errorf("github calls = %d, want %d (decided from the DB)", e.api.Calls, calls)
	}
}

// 人のメンションの run があるタスク(人が動かしている)では、新しい失敗の依頼を見送る。
func TestProcessor_SkipsWhenHumanRunExists(t *testing.T) {
	e := newEnv(t)
	e.flush(t)
	first := e.runs.started[0].task.ID
	e.runs.active[first] = false
	e.runs.takenOver = map[task.ID]bool{first: true}
	e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-2", AuthorID: github.RenovateBotID}
	e.api.CheckRunsOf["sha-2"] = e.api.CheckRunsOf["sha-1"]
	e.enqueue(t, "sha-2")
	e.flush(t)
	if r := e.last(t); !r.State.IsSkipped() || r.Reason != "人がタスクを引き取った" || len(e.runs.started) != 1 {
		t.Errorf("request = %+v, started = %d, want skipped", r, len(e.runs.started))
	}
}

// 人がタスクを完了か中止にすると、後から来た失敗の依頼は見送る(run を立て直さない。GitHub は読まない)。
func TestProcessor_SkipsClosedTask(t *testing.T) {
	for name, closed := range map[string]func(*statuses) status.ID{
		"完了": func(s *statuses) status.ID { return s.done.ID },
		"中止": func(s *statuses) status.ID { return s.canceled.ID },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.flush(t)
			first := e.runs.started[0].task.ID
			e.runs.active[first] = false
			tk := e.tasks.byID[first]
			tk.StatusID = closed(e.statuses)
			e.tasks.byID[first] = tk
			e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-2", AuthorID: github.RenovateBotID}
			e.api.CheckRunsOf["sha-2"] = e.api.CheckRunsOf["sha-1"]
			e.enqueue(t, "sha-2")
			calls := e.api.Calls
			e.flush(t)
			if r := e.last(t); !r.State.IsSkipped() || r.Reason != "タスクが完了か中止になっている" || len(e.runs.started) != 1 {
				t.Errorf("request = %+v, started = %d, want skipped for the closed task", r, len(e.runs.started))
			}
			if e.api.Calls != calls {
				t.Errorf("github calls = %d, want %d (decided from the DB)", e.api.Calls, calls)
			}
		})
	}
}

// タスクのレビューの流れが CI を待っている(run は動いていない)間に Renovate が積み直して落ちた失敗 → 待ちのまま 1 分後に
// 見直す(GitHub は読まない)。流れが終わったら、その失敗を拾って run を立てる。
func TestProcessor_DefersWhileFlowActive(t *testing.T) {
	e := newEnv(t)
	e.flush(t)
	first := e.runs.started[0].task.ID
	e.runs.active[first] = false
	e.runs.flows = map[task.ID]bool{first: true}
	e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-2", AuthorID: github.RenovateBotID}
	e.api.CheckRunsOf["sha-2"] = e.api.CheckRunsOf["sha-1"]
	e.enqueue(t, "sha-2")
	calls := e.api.Calls
	e.flush(t)

	r := e.last(t)
	if !r.State.IsPending() || !r.NextAttemptAt.Equal(e.now.Add(time.Minute)) || len(e.runs.started) != 1 {
		t.Fatalf("request = %+v, started = %d, want pending while the flow is active", r, len(e.runs.started))
	}
	if e.api.Calls != calls {
		t.Errorf("github calls = %d, want %d (decided from the DB)", e.api.Calls, calls)
	}
	e.runs.flows[first] = false
	*e.now = e.now.Add(time.Minute)
	e.flush(t)
	if len(e.runs.started) != 2 || e.runs.started[1].task.ID != first || !e.last(t).State.IsDone() {
		t.Errorf("after the flow: started = %+v, request = %+v, want a run on the same task", e.runs.started, e.last(t))
	}
}

// 同じリポジトリで自動化の run が動いている → 待ちのまま 1 分後に見直す。空いたら run を立てる。
func TestProcessor_DefersWhenRepoBusy(t *testing.T) {
	e := newEnv(t)
	e.runs.busy = true
	e.flush(t)
	r := e.last(t)
	if !r.State.IsPending() || !r.NextAttemptAt.Equal(e.now.Add(time.Minute)) || len(e.tasks.created) != 0 || len(e.runs.started) != 0 {
		t.Fatalf("request = %+v, created = %d, started = %d", r, len(e.tasks.created), len(e.runs.started))
	}
	// 塞がっているかは DB だけで分かるので、GitHub は読まずに待たせる。
	if e.api.Calls != 0 {
		t.Errorf("github calls = %d, want none while busy", e.api.Calls)
	}
	e.flush(t) // 時刻が来ていないので拾わない
	if len(e.runs.started) != 0 {
		t.Fatal("picked before the next attempt")
	}
	e.runs.busy = false
	*e.now = e.now.Add(time.Minute)
	e.flush(t)
	if len(e.runs.started) != 1 || !e.last(t).State.IsDone() {
		t.Errorf("after free: started = %d, request = %+v", len(e.runs.started), e.last(t))
	}
}

// assertNothingMade は、タスク・紐づけ・コメント・run をまだ何も作っていないことを確かめる。
func (e *env) assertNothingMade(t *testing.T) {
	t.Helper()
	if len(e.tasks.created) != 0 || len(e.gh.links) != 0 || len(e.comments.posted) != 0 || len(e.runs.started) != 0 {
		t.Fatalf("created = %d, links = %d, comments = %d, started = %d, want none",
			len(e.tasks.created), len(e.gh.links), len(e.comments.posted), len(e.runs.started))
	}
}

// 依頼を積んでから 10 分たっていない → 待ちのまま 1 分後に見直す(GitHub は読まず、何も作らない)。10 分たったら run を立てる。
func TestProcessor_DefersUntilSettled(t *testing.T) {
	e := newEnv(t)
	queued := e.now.Add(-settle)
	*e.now = queued
	e.flush(t)
	if r := e.last(t); !r.State.IsPending() || !r.NextAttemptAt.Equal(queued.Add(time.Minute)) {
		t.Fatalf("request = %+v, want deferred a minute", r)
	}
	*e.now = queued.Add(settle - time.Second)
	e.flush(t)
	if r := e.last(t); !r.State.IsPending() {
		t.Fatalf("request = %+v, want pending just before settled", r)
	}
	e.assertNothingMade(t)
	if e.api.Calls != 0 {
		t.Errorf("github calls = %d, want none while waiting", e.api.Calls)
	}

	*e.now = queued.Add(settle + time.Minute)
	e.flush(t)
	if len(e.runs.started) != 1 || !e.last(t).State.IsDone() {
		t.Errorf("after settled: started = %d, request = %+v", len(e.runs.started), e.last(t))
	}
}

// 待つ間に Renovate が積み直して head が変わった → 古い依頼は見送り、新しい head の依頼はその積んだ時刻から 10 分待って run を立てる。
func TestProcessor_HeadMovedWhileSettling(t *testing.T) {
	e := newEnv(t)
	first := e.now.Add(-settle)
	*e.now = first
	e.flush(t)

	second := first.Add(8 * time.Minute)
	*e.now = second
	e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateOpen, HeadSHA: "sha-2", AuthorID: github.RenovateBotID}
	e.api.CheckRunsOf["sha-2"] = e.api.CheckRunsOf["sha-1"]
	e.enqueueAt(t, "sha-2", second)
	e.flush(t)

	*e.now = first.Add(settle + time.Minute)
	e.flush(t)
	all := e.repo.AutomationRequests()
	if len(all) != 2 || !all[0].State.IsSkipped() || all[0].Reason != "PR の head が依頼の SHA から変わった" || !all[1].State.IsPending() {
		t.Fatalf("requests = %+v, want the old one skipped and the new one pending", all)
	}
	e.assertNothingMade(t)

	*e.now = second.Add(settle)
	e.flush(t)
	if len(e.runs.started) != 1 || !e.last(t).State.IsDone() {
		t.Errorf("after settled: started = %d, request = %+v", len(e.runs.started), e.last(t))
	}
}

// main の同じチェックが実行中 → 待ち始めた時刻を残して待つ。30 分を過ぎても決まらなければ、落ちていないとみなして run を立てる。
func TestProcessor_WaitsForMainUpToLimit(t *testing.T) {
	e := newEnv(t)
	e.api.CheckRunsOf["main-1"] = []github.CheckRun{{ID: 8, Name: "test", Status: "in_progress", App: "github-actions"}}
	start := *e.now
	e.flush(t)
	if r := e.last(t); !r.State.IsPending() || !r.MainPendingSince.Equal(start) || len(e.runs.started) != 0 {
		t.Fatalf("request = %+v, started = %d", r, len(e.runs.started))
	}
	*e.now = start.Add(29 * time.Minute)
	e.flush(t)
	if r := e.last(t); !r.State.IsPending() || !r.MainPendingSince.Equal(start) || len(e.runs.started) != 0 {
		t.Fatalf("at 29m: request = %+v, started = %d", r, len(e.runs.started))
	}
	*e.now = start.Add(31 * time.Minute)
	e.flush(t)
	if len(e.runs.started) != 1 || !e.last(t).State.IsDone() {
		t.Errorf("at 31m: started = %d, request = %+v", len(e.runs.started), e.last(t))
	}
}

// 判定に要るものが無ければ、GitHub を読む前か読んだところで見送る: 設定がオフ・インストールが無い・GitHub に PR が無い。
// 閉じた PR・始まらなかったジョブ(Actions の課金の失敗など)も見送る。どれもタスクも run も作らない。
func TestProcessor_SkipsUnavailable(t *testing.T) {
	for name, setup := range map[string]func(*env){
		"setting off":     func(e *env) { e.targets.off = true },
		"no installation": func(e *env) { e.gh.noInstall = true },
		"pr gone":         func(e *env) { delete(e.api.Heads, prNumber) },
		"pr closed": func(e *env) {
			e.api.Heads[prNumber] = github.PullRequestHead{Number: prNumber, State: github.PRStateClosed, HeadSHA: "sha-1", AuthorID: github.RenovateBotID}
		},
		"job not started": func(e *env) { e.api.JobsOf[7] = github.Job{ID: 7} },
		"agent not visible": func(e *env) {
			e.targets.target.Warnings = []project.AutofixWarning{project.AutofixWarningAgentNotVisible}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			setup(e)
			e.flush(t)
			if len(e.tasks.created) != 0 || len(e.runs.started) != 0 {
				t.Errorf("created = %d, started = %d", len(e.tasks.created), len(e.runs.started))
			}
			if r := e.last(t); !r.State.IsSkipped() || r.Reason == "" {
				t.Errorf("request = %+v, want skipped with a reason", r)
			}
		})
	}
}

// commit status の失敗は、動いて落ちたものとして扱う(check run が無くても run を立てる)。
func TestProcessor_StatusFailureCountsAsStarted(t *testing.T) {
	e := newEnv(t)
	e.api.CheckRunsOf["sha-1"] = []github.CheckRun{}
	e.api.ChecksOf = map[string][]github.CheckObservation{"main-1": {{Key: "status:ci/build", State: github.CheckSuccess}}}
	obs := github.CheckObservation{Repository: repoID, SHA: "sha-1", Key: "status:ci/build", State: github.CheckFailure, UpdatedAt: *e.now}
	if err := e.repo.Tx().InTx(context.Background(), func(ctx context.Context) error { return e.repo.SaveCheck(ctx, e.ws, obs) }); err != nil {
		t.Fatal(err)
	}
	e.flush(t)
	if len(e.runs.started) != 1 {
		t.Errorf("started = %d, request = %+v", len(e.runs.started), e.last(t))
	}
}

// GitHub の読み取りが失敗したら、依頼を待ちのまま 1 分後に試し直す(毎秒は読まない)。積んでから 24 時間を過ぎたら見送る。
func TestProcessor_RetriesAfterFailure(t *testing.T) {
	e := newEnv(t)
	e.api.Git.Err = errors.New("github is down")
	e.flush(t)
	r := e.last(t)
	if !r.State.IsPending() || !r.NextAttemptAt.Equal(e.now.Add(time.Minute)) {
		t.Fatalf("request = %+v, want deferred a minute", r)
	}
	*e.now = e.now.Add(24 * time.Hour)
	e.flush(t)
	if r := e.last(t); !r.State.IsSkipped() || r.Reason == "" {
		t.Errorf("request = %+v, want given up", r)
	}
}

// 待ちにも上限がある: 積んでから 24 時間を過ぎても塞がっていれば、理由を付けて見送る。
func TestProcessor_SkipsBusyPastLimit(t *testing.T) {
	e := newEnv(t)
	e.runs.busy = true
	*e.now = e.now.Add(24 * time.Hour)
	e.flush(t)
	if r := e.last(t); !r.State.IsSkipped() || !strings.Contains(r.Reason, "24 時間") || len(e.runs.started) != 0 {
		t.Errorf("request = %+v, started = %d", r, len(e.runs.started))
	}
}

// 見送りの理由は原因ごとに違う: 種類を問わない設定の警告、サービスアカウントが見られない、サービスアカウントに書く権限が無い、
// 値が通らない、設定が無い。どれもタスクも run も作らない。
func TestProcessor_SkipReasonsByCause(t *testing.T) {
	reasons := map[string]string{}
	for name, setup := range map[string]func(*env){
		"other warning": func(e *env) { e.targets.target.Warnings = []project.AutofixWarning{"something_else"} },
		"account hidden": func(e *env) {
			e.targets.err = fmt.Errorf("%w: %w", domain.ErrNotFound, appproject.ErrAutofixAccountHidden)
		},
		"no target":  func(e *env) { e.targets.off = true },
		"forbidden":  func(e *env) { e.tasks.createErr = fmt.Errorf("%w: task", domain.ErrForbidden) },
		"invalid":    func(e *env) { e.tasks.createErr = fmt.Errorf("%w: title", domain.ErrValidation) },
		"cannot see": func(e *env) { e.tasks.createErr = fmt.Errorf("%w: project", domain.ErrNotFound) },
	} {
		e := newEnv(t)
		setup(e)
		e.flush(t)
		r := e.last(t)
		if !r.State.IsSkipped() || r.Reason == "" || len(e.runs.started) != 0 {
			t.Errorf("%s: request = %+v, started = %d", name, r, len(e.runs.started))
		}
		if other, ok := reasons[r.Reason]; ok {
			t.Errorf("%s and %s share the reason %q", name, other, r.Reason)
		}
		reasons[r.Reason] = name
	}
}
