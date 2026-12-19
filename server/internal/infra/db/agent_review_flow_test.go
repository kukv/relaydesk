package db_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func (f runFixture) workspaceScope() access.WorkspaceScope {
	who := principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(f.requester)}
	return access.GrantWorkspace(uuid.UUID(f.ws), who, access.RoleAdmin)
}

func (f runFixture) projectScope() access.ProjectScope {
	return access.GrantProject(f.workspaceScope(), uuid.UUID(f.proj), access.ProjectRoleParticipant)
}

// newFlow は f のタスクの、PR が 2 つ(片方は外したもの)の流れ。すべての項目に値を入れる。
func (f runFixture) newFlow(trigger agentrun.ID) agentrun.ReviewFlow {
	t0 := time.Now().UTC().Truncate(time.Microsecond)
	return agentrun.ReviewFlow{
		ID: agentrun.NewReviewFlowID(), WorkspaceID: f.ws, TaskID: f.task, Trigger: trigger, Requester: f.requester, Manual: true,
		Implementer: agent.NewID(), ImplementerModel: agent.DefaultModel, ImplementerEffort: agent.DefaultEffort,
		Reviewer: agent.NewID(), ReviewerModel: agent.DefaultModel, ReviewerEffort: agent.DefaultEffort,
		Phase: agentrun.PhaseFixing, Round: 2, Run: agentrun.NewID(), LastRun: agentrun.NewID(), Since: t0, End: "",
		PRs: []agentrun.FlowPR{
			{RepositoryID: 10, InstallationID: 7, FullName: "o/a", Number: 3, HeadSHA: "abc", Lines: 120, Must: 2, Optional: 1, PushedByRun: true},
			{RepositoryID: 11, InstallationID: 7, FullName: "o/b", Number: 4, Lines: 5000, Drop: agentrun.DropTooLarge},
		},
	}
}

func TestReviewFlow_RoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	tx := db.Tx{DB: f.gdb}
	flow := f.newFlow(agentrun.NewID())
	if err := f.repo.CreateFlow(ctx, flow); err != nil {
		t.Fatal(err)
	}
	reads := map[string]func() (agentrun.ReviewFlow, error){
		"FindFlow":    func() (agentrun.ReviewFlow, error) { return f.repo.FindFlow(ctx, flow.ID) },
		"FlowInScope": func() (agentrun.ReviewFlow, error) { return f.repo.FlowInScope(ctx, f.workspaceScope(), flow.ID) },
	}
	for name, read := range reads {
		if got, err := read(); err != nil || !reflect.DeepEqual(got, flow) {
			t.Errorf("%s = %+v, %v\nwant %+v", name, got, err, flow)
		}
	}
	err := tx.InTx(ctx, func(ctx context.Context) error {
		got, err := f.repo.FlowForUpdate(ctx, flow.ID)
		if err != nil || !reflect.DeepEqual(got, flow) {
			t.Errorf("FlowForUpdate = %+v, %v", got, err)
		}
		active, err := f.repo.ActiveFlowsForTask(ctx, f.task)
		if err != nil || !reflect.DeepEqual(active, []agentrun.ReviewFlow{flow}) {
			t.Errorf("ActiveFlowsForTask = %+v, %v", active, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.ActiveFlows(ctx); err != nil || !reflect.DeepEqual(got, []agentrun.ReviewFlow{flow}) {
		t.Errorf("ActiveFlows = %+v, %v", got, err)
	}
	if got, err := f.repo.FlowsForTask(ctx, f.projectScope(), f.task); err != nil || !reflect.DeepEqual(got, []agentrun.ReviewFlow{flow}) {
		t.Errorf("FlowsForTask = %+v, %v", got, err)
	}

	// 同じ Trigger の 2 つ目は ErrConflict で、トランザクションは中断せず、その後も読める。
	dup := f.newFlow(flow.Trigger)
	err = tx.InTx(ctx, func(ctx context.Context) error {
		if err := f.repo.CreateFlow(ctx, dup); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("duplicate trigger = %v, want ErrConflict", err)
		}
		if _, err := f.repo.FindFlow(ctx, flow.ID); err != nil {
			t.Errorf("read after conflict = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.FindFlow(ctx, dup.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("dup flow = %v, want ErrNotFound", err)
	}
	if _, err := f.repo.FindFlow(ctx, agentrun.NewReviewFlowID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown flow = %v, want ErrNotFound", err)
	}

	// SaveFlow は段階・回・run・時刻・終わり・PR を書き換える。
	next := flow
	next.Phase, next.Round, next.Run, next.End = agentrun.PhaseEnded, 2, agentrun.ID{}, agentrun.EndFindingsLeft
	next.LastRun = flow.Run
	next.PRs = []agentrun.FlowPR{{RepositoryID: 10, InstallationID: 7, FullName: "o/a", Number: 3, HeadSHA: "def", Lines: 130, Must: 1, Drop: agentrun.DropNotFixed}}
	if err := f.repo.SaveFlow(ctx, next); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.FindFlow(ctx, flow.ID); err != nil || !reflect.DeepEqual(got, next) {
		t.Errorf("saved = %+v, %v\nwant %+v", got, err, next)
	}
	if err := f.repo.SaveFlow(ctx, f.newFlow(agentrun.NewID())); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("save unknown = %v, want ErrNotFound", err)
	}
}

// 実装役が決まらない流れ(ゼロ値)と、レビュー役のモデルが空の流れも戻る。
func TestReviewFlow_RoundTripZeroValues(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	flow := agentrun.ReviewFlow{
		ID: agentrun.NewReviewFlowID(), WorkspaceID: f.ws, TaskID: f.task, Trigger: agentrun.NewID(), Requester: f.requester,
		Reviewer: agent.NewID(), Phase: agentrun.PhaseWaitingCI, Round: 1, Since: time.Now().UTC().Truncate(time.Microsecond),
		PRs: []agentrun.FlowPR{{RepositoryID: 1, FullName: "o/a", Number: 1}},
	}
	if err := f.repo.CreateFlow(ctx, flow); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.FindFlow(ctx, flow.ID); err != nil || !reflect.DeepEqual(got, flow) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, flow)
	}
}

// push した印の無いころの流れの PR(JSON に pushed_by_run が無い)は、run が push した PR ではないものとして読む。
func TestReviewFlow_PRsWithoutPushedByRun(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	flow := f.newFlow(agentrun.NewID())
	if err := f.repo.CreateFlow(ctx, flow); err != nil {
		t.Fatal(err)
	}
	old := `[{"repository_id":10,"installation_id":7,"full_name":"o/a","number":3,"head_sha":"abc","lines":120,"must":2,"optional":1,"drop":""}]`
	if err := f.gdb.Exec("UPDATE agent_review_flows SET prs = ?::jsonb WHERE id = ?", old, uuid.UUID(flow.ID)).Error; err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.FindFlow(ctx, flow.ID)
	want := []agentrun.FlowPR{{RepositoryID: 10, InstallationID: 7, FullName: "o/a", Number: 3, HeadSHA: "abc", Lines: 120, Must: 2, Optional: 1}}
	if err != nil || !reflect.DeepEqual(got.PRs, want) {
		t.Errorf("prs = %+v, %v, want %+v", got.PRs, err, want)
	}
}

// HasActiveFlowForTask は、タスクに終わっていない流れがあるときだけ真(終わった流れ・ほかのタスクの流れは数えない)。
func TestHasActiveFlowForTask(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	active := func(tk task.ID) bool {
		t.Helper()
		got, err := f.repo.HasActiveFlowForTask(ctx, tk)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if active(f.task) {
		t.Fatal("active without flows")
	}
	fl := f.newFlow(agentrun.NewID())
	fl.Phase = agentrun.PhaseWaitingCI
	if err := f.repo.CreateFlow(ctx, fl); err != nil {
		t.Fatal(err)
	}
	if !active(f.task) || active(task.NewID()) {
		t.Errorf("waiting flow: task = %v, other = %v", active(f.task), active(task.NewID()))
	}
	ended, err := fl.Stop(agentrun.EndClean)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.SaveFlow(ctx, ended); err != nil {
		t.Fatal(err)
	}
	if active(f.task) {
		t.Error("ended flow still counts")
	}
}

// TakenOverByHuman は、タスクに人の依頼の run が 1 つでもあるか、自動化の run に依頼者(サービスアカウント)でない人が依頼を
// 足したか、タスクの最後の自動化の run か最後のレビューの流れを人が止めたときだけ真。後に自動化の run・流れが続いて終わって
// いれば、前に人が止めたものは数えない。ほかのタスクの run は数えない。
func TestTakenOverByHuman(t *testing.T) {
	ctx := context.Background()
	type step func(t *testing.T, f runFixture)
	run := func(automated bool, reason agentrun.EndReason) step {
		return func(t *testing.T, f runFixture) {
			t.Helper()
			r := f.newRun()
			r.AgentID, r.Automated = agent.NewID(), automated
			if ok, err := f.repo.CreateRun(ctx, r, "依頼", f.requester, agentrun.SourceAutomation); err != nil || !ok {
				t.Fatalf("create run = %v, %v", ok, err)
			}
			if reason == "" {
				return
			}
			ended, err := r.End(reason, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if err := f.repo.Save(ctx, ended); err != nil {
				t.Fatal(err)
			}
		}
	}
	flow := func(why agentrun.FlowEnd) step {
		return func(t *testing.T, f runFixture) {
			t.Helper()
			fl := f.newFlow(agentrun.NewID())
			if err := f.repo.CreateFlow(ctx, fl); err != nil {
				t.Fatal(err)
			}
			ended, err := fl.Stop(why)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.repo.SaveFlow(ctx, ended); err != nil {
				t.Fatal(err)
			}
		}
	}
	// appended は、動いている自動化の run を作り、author が依頼を足す(人のメンションが自動化の run に足されたとき)。
	appended := func(author func(f runFixture) user.ID) step {
		return func(t *testing.T, f runFixture) {
			t.Helper()
			r := f.newRun()
			r.AgentID, r.Automated = agent.NewID(), true
			if ok, err := f.repo.CreateRun(ctx, r, "依頼", f.requester, agentrun.SourceAutomation); err != nil || !ok {
				t.Fatalf("create run = %v, %v", ok, err)
			}
			if err := f.repo.AppendInput(ctx, r.ID, "見て", author(f), agentrun.SourceComment); err != nil {
				t.Fatal(err)
			}
		}
	}
	elsewhere := func(t *testing.T, f runFixture) {
		t.Helper()
		f.task = task.NewID()
		run(false, agentrun.ReasonCompleted)(t, f)
	}
	for name, tt := range map[string]struct {
		steps []step
		want  bool
	}{
		"何も無い":                 {},
		"自動化の run が完了":         {steps: []step{run(true, agentrun.ReasonCompleted)}},
		"自動化の run を人が止めた":      {steps: []step{run(true, agentrun.ReasonCanceledByUser)}, want: true},
		"止めた後に自動化の run が完了":    {steps: []step{run(true, agentrun.ReasonCanceledByUser), run(true, agentrun.ReasonCompleted)}},
		"人の依頼の run(終わった)":      {steps: []step{run(true, agentrun.ReasonCompleted), run(false, agentrun.ReasonCompleted)}, want: true},
		"人の依頼の run(動いている)":     {steps: []step{run(false, "")}, want: true},
		"流れを人が止めた":             {steps: []step{run(true, agentrun.ReasonCompleted), flow(agentrun.EndCanceledByUser)}, want: true},
		"止めた後に流れが終わった":         {steps: []step{flow(agentrun.EndCanceledByUser), flow(agentrun.EndClean)}},
		"ほかのタスクの人の run":        {steps: []step{elsewhere}},
		"自動化の run に人が依頼を足した":   {steps: []step{appended(func(runFixture) user.ID { return user.NewID() })}, want: true},
		"自動化の run に依頼者が依頼を足した": {steps: []step{appended(func(f runFixture) user.ID { return f.requester })}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRunFixture(t)
			for _, s := range tt.steps {
				s(t, f)
			}
			got, err := f.repo.TakenOverByHuman(ctx, f.task)
			if err != nil || got != tt.want {
				t.Errorf("TakenOverByHuman = %v, %v, want %v", got, err, tt.want)
			}
		})
	}
}

func TestActiveFlows(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	tx := db.Tx{DB: f.gdb}
	mk := func(ws workspace.ID, tk task.ID, phase agentrun.FlowPhase) agentrun.ReviewFlow {
		fl := f.newFlow(agentrun.NewID())
		fl.WorkspaceID, fl.TaskID, fl.Phase = ws, tk, phase
		if phase.IsEnded() {
			fl.End, fl.Run = agentrun.EndClean, agentrun.ID{}
		}
		if err := f.repo.CreateFlow(ctx, fl); err != nil {
			t.Fatal(err)
		}
		return fl
	}
	first := mk(f.ws, f.task, agentrun.PhaseWaitingCI)
	ended := mk(f.ws, f.task, agentrun.PhaseEnded)
	second := mk(f.ws, f.task, agentrun.PhaseReviewing)
	otherTask := mk(f.ws, task.NewID(), agentrun.PhaseWaitingReview)
	otherWS := mk(workspace.NewID(), f.task, agentrun.PhaseWaitingFix)

	ids := func(fs []agentrun.ReviewFlow) []agentrun.ReviewFlowID {
		out := []agentrun.ReviewFlowID{}
		for _, x := range fs {
			out = append(out, x.ID)
		}
		return out
	}
	all, err := f.repo.ActiveFlows(ctx)
	if want := []agentrun.ReviewFlowID{first.ID, second.ID, otherTask.ID, otherWS.ID}; err != nil || !reflect.DeepEqual(ids(all), want) {
		t.Errorf("ActiveFlows = %v, %v, want %v", ids(all), err, want)
	}
	err = tx.InTx(ctx, func(ctx context.Context) error {
		got, err := f.repo.ActiveFlowsForTask(ctx, f.task)
		if want := []agentrun.ReviewFlowID{first.ID, second.ID, otherWS.ID}; err != nil || !reflect.DeepEqual(ids(got), want) {
			t.Errorf("ActiveFlowsForTask = %v, %v, want %v", ids(got), err, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// FlowsForTask は終わったものも含め新しい順で、別のワークスペースの流れは返さない。
	got, err := f.repo.FlowsForTask(ctx, f.projectScope(), f.task)
	if want := []agentrun.ReviewFlowID{second.ID, ended.ID, first.ID}; err != nil || !reflect.DeepEqual(ids(got), want) {
		t.Errorf("FlowsForTask = %v, %v, want %v", ids(got), err, want)
	}
	if _, err := f.repo.FlowInScope(ctx, f.workspaceScope(), otherWS.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FlowInScope other workspace = %v, want ErrNotFound", err)
	}
	if got, err := f.repo.FlowInScope(ctx, f.workspaceScope(), ended.ID); err != nil || got.ID != ended.ID {
		t.Errorf("FlowInScope ended = %+v, %v", got, err)
	}
}

func TestRunReview_RoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	runID := agentrun.NewID()
	r1 := agentrun.RunReview{
		RunID: runID, RepositoryID: 20, FullName: "o/b", Number: 9, SHA: "s1", GitHubReviewID: 111, Summary: "全体",
		Findings: []agentrun.Finding{
			{Path: "b.go", Line: 3, Body: "二つ目", Severity: agentrun.SeverityOptional},
			{Path: "a/c.go", Line: 10, Body: "一つ目", Severity: agentrun.SeverityMust},
		},
	}
	r0 := agentrun.RunReview{RunID: runID, RepositoryID: 10, FullName: "o/a", Number: 2, SHA: "s0", GitHubReviewID: 100, Summary: "指摘なし"}
	other := agentrun.RunReview{RunID: agentrun.NewID(), RepositoryID: 10, FullName: "o/a", Number: 2, SHA: "x", GitHubReviewID: 1}
	for _, r := range []agentrun.RunReview{r1, r0, other} {
		if err := f.repo.SaveRunReview(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.repo.RunReviews(ctx, runID)
	if want := []agentrun.RunReview{r0, r1}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("RunReviews = %+v, %v\nwant %+v", got, err, want)
	}

	// 同じ run・リポジトリ・番号は上書きで、1 行のまま。
	r1.SHA, r1.GitHubReviewID, r1.Summary = "s2", 222, "書き直し"
	r1.Findings = r1.Findings[:1]
	if err := f.repo.SaveRunReview(ctx, r1); err != nil {
		t.Fatal(err)
	}
	got, err = f.repo.RunReviews(ctx, runID)
	if want := []agentrun.RunReview{r0, r1}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("after overwrite = %+v, %v\nwant %+v", got, err, want)
	}
	if got, err := f.repo.RunReviews(ctx, agentrun.NewID()); err != nil || len(got) != 0 {
		t.Errorf("unknown run = %+v, %v", got, err)
	}
}

// 流れの run が書いたレビューだけを、書いた順ではなく run の古い順に返す。
func TestReviewsByFlow(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	flow := agentrun.NewReviewFlowID()
	mk := func(flow agentrun.ReviewFlowID) agentrun.ID {
		r := f.newRun()
		r.AgentID, r.Flow = agent.NewID(), flow
		if ok, err := f.repo.CreateRun(ctx, r, "依頼", f.requester, agentrun.SourceReviewRequest); err != nil || !ok {
			t.Fatalf("CreateRun = %v, %v", ok, err)
		}
		return r.ID
	}
	first, second, other, outside := mk(flow), mk(flow), mk(agentrun.NewReviewFlowID()), mk(agentrun.ReviewFlowID{})
	rv := func(run agentrun.ID, repo int64) agentrun.RunReview {
		return agentrun.RunReview{RunID: run, RepositoryID: repo, FullName: "o/a", Number: 2, SHA: "s", GitHubReviewID: 1}
	}
	for _, r := range []agentrun.RunReview{rv(second, 10), rv(first, 20), rv(other, 10), rv(outside, 10), rv(first, 10)} {
		if err := f.repo.SaveRunReview(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.repo.ReviewsByFlow(ctx, flow)
	if want := []agentrun.RunReview{rv(first, 10), rv(first, 20), rv(second, 10)}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ReviewsByFlow = %+v, %v\nwant %+v", got, err, want)
	}
}

func TestSavePullRequest_KeepsFirstRun(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	first, second := f.runOn(t), f.runOn(t)
	if err := f.repo.SavePullRequest(ctx, first, 10, "o/a", 5); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.SavePullRequest(ctx, second, 10, "o/a", 5); err != nil {
		t.Fatalf("second save = %v, want nil", err)
	}
	if err := f.repo.SavePullRequest(ctx, second, 10, "o/a", 6); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.SavePullRequest(ctx, second, 3, "o/c", 1); err != nil {
		t.Fatal(err)
	}
	// 別のワークスペースの同じリポジトリ・番号は別の記録。
	otherWS := f.newRun()
	otherWS.WorkspaceID = workspace.NewID()
	if err := f.repo.SavePullRequest(ctx, otherWS, 10, "o/a", 5); err != nil {
		t.Fatal(err)
	}

	pr := func(r agentrun.Run, repo int64, name string, n int) appagentrun.AgentPullRequest {
		return appagentrun.AgentPullRequest{RunID: r.ID, AgentID: r.AgentID, RepositoryID: repo, FullName: name, Number: n}
	}
	byRun, err := f.repo.PullRequestsByRun(ctx, first.ID)
	if want := []appagentrun.AgentPullRequest{pr(first, 10, "o/a", 5)}; err != nil || !reflect.DeepEqual(byRun, want) {
		t.Errorf("ByRun first = %+v, %v, want %+v", byRun, err, want)
	}
	byRun, err = f.repo.PullRequestsByRun(ctx, second.ID)
	if want := []appagentrun.AgentPullRequest{pr(second, 3, "o/c", 1), pr(second, 10, "o/a", 6)}; err != nil || !reflect.DeepEqual(byRun, want) {
		t.Errorf("ByRun second = %+v, %v, want %+v", byRun, err, want)
	}
	byTask, err := f.repo.PullRequestsByTask(ctx, f.ws, f.task)
	want := []appagentrun.AgentPullRequest{pr(second, 3, "o/c", 1), pr(first, 10, "o/a", 5), pr(second, 10, "o/a", 6)}
	if err != nil || !reflect.DeepEqual(byTask, want) {
		t.Errorf("ByTask = %+v, %v, want %+v", byTask, err, want)
	}
	if got, err := f.repo.PullRequestsByTask(ctx, f.ws, task.NewID()); err != nil || len(got) != 0 {
		t.Errorf("other task = %+v, %v", got, err)
	}
}

func TestCutBranches(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	older, newer := f.runOn(t), f.runOn(t)
	elsewhere := f.newRun()
	elsewhere.TaskID, elsewhere.AgentID = task.NewID(), agent.NewID()
	otherWS := f.newRun()
	otherWS.WorkspaceID, otherWS.AgentID = workspace.NewID(), agent.NewID()
	for _, r := range []agentrun.Run{elsewhere, otherWS} {
		if _, _, err := f.repo.CreateOrAppend(ctx, r, "依頼", f.requester, agentrun.SourceTaskBody); err != nil {
			t.Fatal(err)
		}
	}
	cut := func(r agentrun.Run, repo int64, name string) agentrun.Branch {
		return agentrun.Branch{RunID: r.ID, RepositoryID: repo, FullName: "o/r", Name: name}
	}
	saved := []agentrun.Branch{
		cut(older, 2, "older-2"), cut(older, 1, "older-1"), cut(newer, 5, "newer-5"),
		{RunID: newer.ID, RepositoryID: 6, FullName: "o/r", Name: "existing", PullRequest: 12, ExpectedHead: "h"},
		cut(elsewhere, 1, "elsewhere"), cut(otherWS, 1, "other-ws"),
	}
	for _, b := range saved {
		if err := f.repo.SaveBranch(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.repo.CutBranches(ctx, f.ws, f.task)
	want := []agentrun.Branch{cut(newer, 5, "newer-5"), cut(older, 1, "older-1"), cut(older, 2, "older-2")}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("CutBranches = %+v, %v\nwant %+v", got, err, want)
	}
	if got, err := f.repo.CutBranches(ctx, f.ws, task.NewID()); err != nil || len(got) != 0 {
		t.Errorf("other task = %+v, %v", got, err)
	}
}

// PushedPullRequestBranches はタスクの run が push した既存の PR のブランチだけを、新しい run から返す(checkout しただけの
// PR のブランチ・run が切ったブランチ・ほかのタスクとワークスペースのものは返さない)。
func TestPushedPullRequestBranches(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	older, newer := f.runOn(t), f.runOn(t)
	elsewhere := f.newRun()
	elsewhere.TaskID, elsewhere.AgentID = task.NewID(), agent.NewID()
	otherWS := f.newRun()
	otherWS.WorkspaceID, otherWS.AgentID = workspace.NewID(), agent.NewID()
	for _, r := range []agentrun.Run{elsewhere, otherWS} {
		if _, _, err := f.repo.CreateOrAppend(ctx, r, "依頼", f.requester, agentrun.SourceTaskBody); err != nil {
			t.Fatal(err)
		}
	}
	pushed := func(r agentrun.Run, repo int64, number int) agentrun.Branch {
		return agentrun.Branch{RunID: r.ID, RepositoryID: repo, FullName: "o/r", Name: fmt.Sprintf("renovate/%d", number), PullRequest: number, ExpectedHead: "h", PushedByRun: true}
	}
	checkedOut := pushed(older, 3, 30)
	checkedOut.PushedByRun = false
	saved := []agentrun.Branch{
		pushed(older, 2, 20), pushed(older, 1, 10), pushed(newer, 5, 50), checkedOut,
		{RunID: newer.ID, RepositoryID: 6, FullName: "o/r", Name: "cut", ExpectedHead: "h", PushedByRun: true},
		pushed(elsewhere, 1, 10), pushed(otherWS, 1, 10),
	}
	for _, b := range saved {
		if err := f.repo.SaveBranch(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.repo.PushedPullRequestBranches(ctx, f.ws, f.task)
	want := []agentrun.Branch{pushed(newer, 5, 50), pushed(older, 1, 10), pushed(older, 2, 20)}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PushedPullRequestBranches = %+v, %v\nwant %+v", got, err, want)
	}
	if got, err := f.repo.PushedPullRequestBranches(ctx, f.ws, task.NewID()); err != nil || len(got) != 0 {
		t.Errorf("other task = %+v, %v", got, err)
	}
}

func TestCreateRun_Busy(t *testing.T) {
	ctx := context.Background()
	for _, state := range []agentrun.State{agentrun.StateQueued, agentrun.StateRunning, agentrun.StateWaitingCI, agentrun.StateWaitingReply} {
		t.Run(string(state), func(t *testing.T) {
			f := newRunFixture(t)
			busy := f.newRun()
			if _, _, err := f.repo.CreateOrAppend(ctx, busy, "最初", f.requester, agentrun.SourceTaskBody); err != nil {
				t.Fatal(err)
			}
			if err := f.gdb.Table("agent_runs").Where("id = ?", uuid.UUID(busy.ID)).Update("state", string(state)).Error; err != nil {
				t.Fatal(err)
			}
			next := f.newRun()
			next.Flow = agentrun.NewReviewFlowID()
			ok, err := f.repo.CreateRun(ctx, next, "レビュー", f.requester, agentrun.SourceReviewRequest)
			if err != nil || ok {
				t.Fatalf("CreateRun = %v, %v, want false", ok, err)
			}
			if n := f.countRuns(t); n != 1 {
				t.Errorf("runs = %d, want 1", n)
			}
			if active, err := f.repo.HasActiveRun(ctx, f.task, f.agent); err != nil || !active {
				t.Errorf("HasActiveRun = %v, %v, want true", active, err)
			}
			for _, x := range []struct {
				task  task.ID
				agent agent.ID
			}{{task.NewID(), f.agent}, {f.task, agent.NewID()}} {
				if active, err := f.repo.HasActiveRun(ctx, x.task, x.agent); err != nil || active {
					t.Errorf("HasActiveRun of another task or agent = %v, %v, want false", active, err)
				}
			}
			if in := f.inputs(t, busy.ID); len(in) != 1 {
				t.Errorf("inputs = %+v, want only the first", in)
			}
			// 終われば足せる。
			got, err := f.repo.Find(ctx, busy.ID)
			if err != nil {
				t.Fatal(err)
			}
			ended, err := got.End(agentrun.ReasonCompleted, time.Now().UTC().Truncate(time.Microsecond))
			if err != nil {
				t.Fatal(err)
			}
			if err := f.repo.Save(ctx, ended); err != nil {
				t.Fatal(err)
			}
			if active, err := f.repo.HasActiveRun(ctx, f.task, f.agent); err != nil || active {
				t.Errorf("HasActiveRun after end = %v, %v, want false", active, err)
			}
			ok, err = f.repo.CreateRun(ctx, next, "レビュー", f.requester, agentrun.SourceReviewRequest)
			if err != nil || !ok {
				t.Fatalf("CreateRun after end = %v, %v, want true", ok, err)
			}
			if in := f.inputs(t, next.ID); len(in) != 1 || in[0].Seq != 0 || in[0].Body != "レビュー" || in[0].Source != agentrun.SourceReviewRequest {
				t.Errorf("inputs = %+v", in)
			}
		})
	}
}

// CreateRun は、同時に走る別の足し方(CreateOrAppend)と競り合っても、片方だけが足してもう片方は false になる。
func TestCreateRun_ConcurrentWithCreateOrAppend(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	tx := db.Tx{DB: f.gdb}
	holder := f.newRun()
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- tx.InTx(ctx, func(ctx context.Context) error {
			if _, _, err := f.repo.CreateOrAppend(ctx, holder, "先", f.requester, agentrun.SourceTaskBody); err != nil {
				return err
			}
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	type result struct {
		ok  bool
		err error
	}
	res := make(chan result, 1)
	go func() {
		var ok bool
		err := tx.InTx(ctx, func(ctx context.Context) (err error) {
			ok, err = f.repo.CreateRun(ctx, f.newRun(), "後", f.requester, agentrun.SourceReviewRequest)
			return err
		})
		res <- result{ok, err}
	}()
	waitBlocked(t, f.gdb)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r := <-res; r.err != nil || r.ok {
		t.Errorf("CreateRun = %v, %v, want false", r.ok, r.err)
	}
	if n := f.countRuns(t); n != 1 {
		t.Errorf("runs = %d, want 1", n)
	}
}

func TestAgentRun_Flow(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.newRun()
	run.Flow = agentrun.NewReviewFlowID()
	if ok, err := f.repo.CreateRun(ctx, run, "依頼", f.requester, agentrun.SourceReviewRequest); err != nil || !ok {
		t.Fatalf("CreateRun = %v, %v", ok, err)
	}
	got, err := f.repo.Find(ctx, run.ID)
	if err != nil || got.Flow != run.Flow || !got.InFlow() {
		t.Fatalf("Find = %+v, %v", got, err)
	}
	started := got
	started.State, started.StartedAt = agentrun.StateRunning, time.Now().UTC().Truncate(time.Microsecond)
	if err := f.repo.Save(ctx, started); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.Find(ctx, run.ID); err != nil || !reflect.DeepEqual(got, started) {
		t.Errorf("after Save = %+v, %v\nwant %+v", got, err, started)
	}
	// 流れの外の run は、CreateOrAppend で足しても流れが空のまま。
	plain := f.runOn(t)
	if got, err := f.repo.Find(ctx, plain.ID); err != nil || got.InFlow() {
		t.Errorf("plain = %+v, %v", got, err)
	}
}

func TestSettings_Review(t *testing.T) {
	ctx := context.Background()
	reviewer := agent.NewID()
	lines, err := agentrun.NewMaxReviewLines(2_500)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("行が無い", func(t *testing.T) {
		f := newRunFixture(t)
		got, err := f.repo.Settings(ctx, f.ws)
		if err != nil || got.Reviewer != (agent.ID{}) || got.MaxReviewLines.Int() != 1_000 {
			t.Errorf("got %+v, %v", got, err)
		}
	})

	t.Run("0.0.13 の行", func(t *testing.T) {
		f := newRunFixture(t)
		t.Cleanup(func() { _ = db.Migrate(f.gdb) })
		for _, col := range []string{"reviewer_agent_id", "max_review_lines"} {
			if err := f.gdb.Exec("ALTER TABLE agent_settings DROP COLUMN " + col).Error; err != nil {
				t.Fatal(err)
			}
		}
		err := f.gdb.Exec("INSERT INTO agent_settings (workspace_id, run_token_limit, max_concurrent_runs, monthly_token_budget) VALUES (?, ?, ?, ?)",
			uuid.UUID(f.ws), 500_000, 3, 5_000_000).Error
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(f.gdb); err != nil {
			t.Fatal(err)
		}
		got, err := f.repo.Settings(ctx, f.ws)
		if err != nil || got.Reviewer != (agent.ID{}) || got.MaxReviewLines.Int() != 1_000 || got.MaxConcurrentRuns.Int() != 3 {
			t.Errorf("got %+v, %v", got, err)
		}
	})

	t.Run("SaveSettings はレビューの設定を変えない", func(t *testing.T) {
		f := newRunFixture(t)
		if err := f.repo.SaveReviewSettings(ctx, f.workspaceScope(), reviewer, lines); err != nil {
			t.Fatal(err)
		}
		s := settingsOf(t, 700_000, 4, 30_000_000)
		s.Reviewer, s.MaxReviewLines = agent.NewID(), agentrun.DefaultMaxReviewLines()
		if err := f.repo.SaveSettings(ctx, f.workspaceScope(), s); err != nil {
			t.Fatal(err)
		}
		got, err := f.repo.Settings(ctx, f.ws)
		want := s
		want.Reviewer, want.MaxReviewLines = reviewer, lines
		if err != nil || got != want {
			t.Errorf("got %+v, %v\nwant %+v", got, err, want)
		}
	})

	t.Run("SaveSettings で足した行はレビューの設定が既定", func(t *testing.T) {
		f := newRunFixture(t)
		s := settingsOf(t, 700_000, 4, 30_000_000)
		s.Reviewer, s.MaxReviewLines = agent.NewID(), lines
		if err := f.repo.SaveSettings(ctx, f.workspaceScope(), s); err != nil {
			t.Fatal(err)
		}
		got, err := f.repo.Settings(ctx, f.ws)
		if err != nil || got.Reviewer != (agent.ID{}) || got.MaxReviewLines.Int() != 1_000 {
			t.Errorf("got %+v, %v", got, err)
		}
	})

	t.Run("SaveReviewSettings は上限と予算を変えない", func(t *testing.T) {
		f := newRunFixture(t)
		s := settingsOf(t, 700_000, 4, 30_000_000)
		if err := f.repo.SaveSettings(ctx, f.workspaceScope(), s); err != nil {
			t.Fatal(err)
		}
		if err := f.repo.SaveReviewSettings(ctx, f.workspaceScope(), reviewer, lines); err != nil {
			t.Fatal(err)
		}
		got, err := f.repo.Settings(ctx, f.ws)
		want := s
		want.Reviewer, want.MaxReviewLines = reviewer, lines
		if err != nil || got != want {
			t.Errorf("got %+v, %v\nwant %+v", got, err, want)
		}
		// レビュー役をなしに戻せる。
		if err := f.repo.SaveReviewSettings(ctx, f.workspaceScope(), agent.ID{}, lines); err != nil {
			t.Fatal(err)
		}
		if got, err := f.repo.Settings(ctx, f.ws); err != nil || got.Reviewer != (agent.ID{}) || got.MaxReviewLines != lines {
			t.Errorf("cleared = %+v, %v", got, err)
		}
	})

	t.Run("行が無いときの SaveReviewSettings はほかが既定", func(t *testing.T) {
		f := newRunFixture(t)
		if err := f.repo.SaveReviewSettings(ctx, f.workspaceScope(), reviewer, lines); err != nil {
			t.Fatal(err)
		}
		got, err := f.repo.Settings(ctx, f.ws)
		want := agentrun.DefaultSettings()
		want.Reviewer, want.MaxReviewLines = reviewer, lines
		if err != nil || got != want {
			t.Errorf("got %+v, %v\nwant %+v", got, err, want)
		}
	})
}

func TestClearReviewer(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	reviewer, lines := agent.NewID(), agentrun.DefaultMaxReviewLines()
	if err := f.repo.SaveReviewSettings(ctx, f.workspaceScope(), reviewer, lines); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.ClearReviewer(ctx, f.ws, agent.NewID()); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.Settings(ctx, f.ws); err != nil || got.Reviewer != reviewer {
		t.Fatalf("other agent changed it: %+v, %v", got, err)
	}
	if err := f.repo.ClearReviewer(ctx, workspace.NewID(), reviewer); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.Settings(ctx, f.ws); err != nil || got.Reviewer != reviewer {
		t.Fatalf("other workspace changed it: %+v, %v", got, err)
	}
	if err := f.repo.ClearReviewer(ctx, f.ws, reviewer); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.Settings(ctx, f.ws); err != nil || got.Reviewer != (agent.ID{}) {
		t.Errorf("not cleared: %+v, %v", got, err)
	}
	// 設定の行が無くてもエラーにならない。
	if err := f.repo.ClearReviewer(ctx, workspace.NewID(), reviewer); err != nil {
		t.Errorf("no row = %v", err)
	}
}

// 流れの列(と、その後に足した自動化の印の列)が無かったころの run は、流れの外の、自動化でない run として読める。後の列も
// 消してから足し直すのは、列の並びを元に戻し、共有の接続に残った準備済みの文(SELECT *)の結果の型を変えないため。
func TestAgentRun_ExistingRowsAreOutsideFlow(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	t.Cleanup(func() { _ = db.Migrate(f.gdb) })
	run := f.newRun()
	if err := f.gdb.Exec("ALTER TABLE agent_runs DROP COLUMN review_flow_id, DROP COLUMN automated").Error; err != nil {
		t.Fatal(err)
	}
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
	got, err := f.repo.Find(ctx, run.ID)
	if err != nil || got.InFlow() || got.IsAutomated() {
		t.Errorf("got %+v, %v", got, err)
	}
}

// 流れの外で作った run に、後から流れを結びつけて Save できる。
func TestAgentRun_SaveSetsFlow(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t)
	run := f.runOn(t)
	if got, err := f.repo.Find(ctx, run.ID); err != nil || got.InFlow() {
		t.Fatalf("before = %+v, %v", got, err)
	}
	run.Flow = agentrun.NewReviewFlowID()
	if err := f.repo.Save(ctx, run); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.Find(ctx, run.ID); err != nil || got.Flow != run.Flow {
		t.Errorf("after Save = %+v, %v, want flow %v", got, err, run.Flow)
	}
}
