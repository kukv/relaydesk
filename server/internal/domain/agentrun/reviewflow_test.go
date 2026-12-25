package agentrun_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

var flowNow = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

func pr(repo int64, number int) agentrun.FlowPR {
	return agentrun.FlowPR{RepositoryID: repo, InstallationID: 9, FullName: "o/r", Number: number, Lines: 100}
}

func review(repo int64, number int, sevs ...agentrun.Severity) agentrun.RunReview {
	r := agentrun.RunReview{RunID: agentrun.NewID(), RepositoryID: repo, Number: number}
	for _, s := range sevs {
		r.Findings = append(r.Findings, finding("a.go", 1, "x", s))
	}
	return r
}

const (
	must = agentrun.SeverityMust
	opt  = agentrun.SeverityOptional
)

// 実装の run(agent a)と、別のエージェントのレビュー役の ID を用意して、自動の流れを作る。
func autoFlow(t *testing.T, prs ...agentrun.FlowPR) agentrun.ReviewFlow {
	t.Helper()
	impl, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	f, err := agentrun.NewAutoFlow(impl, agent.NewID(), prs, flowNow)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func heads(repos ...int64) map[int64]string {
	m := map[int64]string{}
	for _, r := range repos {
		m[r] = "sha"
	}
	return m
}

func mustFlow(t *testing.T, f agentrun.ReviewFlow, err error) agentrun.ReviewFlow {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// waiting_ci → waiting_review → reviewing までを進める。
func toReviewing(t *testing.T, f agentrun.ReviewFlow) agentrun.ReviewFlow {
	t.Helper()
	f = f.CIReady()
	f, err := f.Started(agentrun.NewID(), nil)
	return mustFlow(t, f, err)
}

func TestReviewFlow_Transitions(t *testing.T) {
	t.Run("指摘あり → 修正 → 指摘なしは clean", func(t *testing.T) {
		f := autoFlow(t, pr(1, 5))
		if !f.Phase.IsWaitingCI() || f.Round != 1 || f.Manual || !f.Since.Equal(flowNow) {
			t.Fatalf("new flow = %+v", f)
		}
		f = toReviewing(t, f)
		f, err := f.Reviewed([]agentrun.RunReview{review(1, 5, must, opt)})
		f = mustFlow(t, f, err)
		if !f.Phase.IsWaitingFix() || f.Round != 1 {
			t.Fatalf("after Reviewed: %+v", f)
		}
		if got := f.PRs[0]; got.Must != 1 || got.Optional != 1 {
			t.Errorf("counts = %d, %d, want 1, 1", got.Must, got.Optional)
		}
		fix := agentrun.NewID()
		f, err = f.Started(fix, map[int64]string{1: "abc"})
		f = mustFlow(t, f, err)
		if !f.Phase.IsFixing() || f.Run != fix || f.PRs[0].HeadSHA != "abc" {
			t.Fatalf("after fix Started: %+v", f)
		}
		later := flowNow.Add(time.Hour)
		f, err = f.Fixed(map[int64]bool{1: true}, later)
		f = mustFlow(t, f, err)
		if !f.Phase.IsWaitingCI() || f.Round != 2 || !f.Since.Equal(later) || f.LastRun != fix {
			t.Fatalf("after Fixed: %+v", f)
		}
		f = toReviewing(t, f)
		f, err = f.Reviewed([]agentrun.RunReview{review(1, 5, opt)})
		f = mustFlow(t, f, err)
		if !f.Phase.IsEnded() || !f.End.IsClean() {
			t.Fatalf("want ended/clean: %+v", f)
		}
		if _, err := f.Started(agentrun.NewID(), nil); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("3rd Started err = %v, want ErrConflict", err)
		}
	})

	t.Run("指摘あり → 修正 → 指摘ありは findings_left", func(t *testing.T) {
		f := toReviewing(t, autoFlow(t, pr(1, 5)))
		f, err := f.Reviewed([]agentrun.RunReview{review(1, 5, must)})
		f = mustFlow(t, f, err)
		f, err = f.Started(agentrun.NewID(), heads(1))
		f = mustFlow(t, f, err)
		f, err = f.Fixed(map[int64]bool{1: true}, flowNow)
		f = mustFlow(t, f, err)
		f = toReviewing(t, f)
		f, err = f.Reviewed([]agentrun.RunReview{review(1, 5, must)})
		f = mustFlow(t, f, err)
		if !f.Phase.IsEnded() || !f.End.IsFindingsLeft() {
			t.Fatalf("want ended/findings_left: %+v", f)
		}
		if _, err := f.Started(agentrun.NewID(), nil); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("3rd Started err = %v, want ErrConflict", err)
		}
	})

	t.Run("レビューが 1 件も無ければ no_review", func(t *testing.T) {
		f, err := toReviewing(t, autoFlow(t, pr(1, 5))).Reviewed(nil)
		f = mustFlow(t, f, err)
		if !f.Phase.IsEnded() || !f.End.IsNoReview() {
			t.Fatalf("%+v", f)
		}
	})

	t.Run("直すべきが 0 なら clean(任意だけでも)", func(t *testing.T) {
		f, err := toReviewing(t, autoFlow(t, pr(1, 5))).Reviewed([]agentrun.RunReview{review(1, 5, opt)})
		f = mustFlow(t, f, err)
		if !f.Phase.IsEnded() || !f.End.IsClean() {
			t.Fatalf("%+v", f)
		}
	})

	t.Run("直すエージェントが 2 つ以上なら no_auto_fix", func(t *testing.T) {
		review1 := review(1, 5, must)
		f, err := agentrun.NewManualFlow(runOf(t, agent.NewID()), []agentrun.OpenedPR{
			{PR: pr(1, 5), By: runOf(t, agent.NewID())}, {PR: pr(2, 6), By: runOf(t, agent.NewID())},
		}, flowNow)
		f = mustFlow(t, f, err)
		f, err = f.Reviewed([]agentrun.RunReview{review1})
		f = mustFlow(t, f, err)
		if !f.Phase.IsEnded() || !f.End.IsNoAutoFix() {
			t.Fatalf("%+v", f)
		}
	})

	t.Run("2 回目の指摘が残るのは、直すエージェントが無くても findings_left を先に見る", func(t *testing.T) {
		f := toReviewing(t, autoFlow(t, pr(1, 5)))
		f.Round = 2
		f, err := f.Reviewed([]agentrun.RunReview{review(1, 5, must)})
		f = mustFlow(t, f, err)
		if !f.End.IsFindingsLeft() {
			t.Fatalf("%+v", f)
		}
	})

	t.Run("動いた PR が無ければ not_fixed", func(t *testing.T) {
		f := toReviewing(t, autoFlow(t, pr(1, 5)))
		f, err := f.Reviewed([]agentrun.RunReview{review(1, 5, must)})
		f = mustFlow(t, f, err)
		f, err = f.Started(agentrun.NewID(), heads(1))
		f = mustFlow(t, f, err)
		f, err = f.Fixed(map[int64]bool{1: false}, flowNow)
		f = mustFlow(t, f, err)
		if !f.Phase.IsEnded() || !f.End.IsNotFixed() {
			t.Fatalf("%+v", f)
		}
	})

	t.Run("PR が残らなければ CIReady は no_pull_request で終わる", func(t *testing.T) {
		f := autoFlow(t, pr(1, 5)).DropPR(1, 5, agentrun.DropClosed).CIReady()
		if !f.Phase.IsEnded() || !f.End.IsNoPullRequest() {
			t.Fatalf("%+v", f)
		}
	})

	t.Run("段階に合わない操作は ErrConflict", func(t *testing.T) {
		f := autoFlow(t, pr(1, 5))
		if _, err := f.Started(agentrun.NewID(), nil); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("Started in waiting_ci: %v", err)
		}
		if _, err := f.Reviewed(nil); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("Reviewed in waiting_ci: %v", err)
		}
		if _, err := f.Fixed(map[int64]bool{1: true}, flowNow); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("Fixed in waiting_ci: %v", err)
		}
		rv := toReviewing(t, f)
		if _, err := rv.Fixed(map[int64]bool{1: true}, flowNow); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("Fixed in reviewing: %v", err)
		}
	})
}

func TestReviewFlow_MultiplePRs(t *testing.T) {
	// 直すべきがあるのは片方だけ: もう片方は clean で外れる。
	f := toReviewing(t, autoFlow(t, pr(1, 5), pr(2, 8)))
	f, err := f.Reviewed([]agentrun.RunReview{review(1, 5, must), review(2, 8, opt)})
	f = mustFlow(t, f, err)
	if !f.Phase.IsWaitingFix() {
		t.Fatalf("%+v", f)
	}
	if open := f.Open(); len(open) != 1 || open[0].Number != 5 {
		t.Fatalf("Open = %+v, want only #5", open)
	}
	if d := f.PRs[1].Drop; d != agentrun.DropClean || d.Reported() {
		t.Errorf("#8 drop = %q, Reported = %v", d, d.Reported())
	}

	// 直すべきのある 2 つのうち片方だけ動いた: 動かないほうは not_fixed で外れ、報告する。
	f = toReviewing(t, autoFlow(t, pr(1, 5), pr(2, 8)))
	f, err = f.Reviewed([]agentrun.RunReview{review(1, 5, must), review(2, 8, must)})
	f = mustFlow(t, f, err)
	f, err = f.Started(agentrun.NewID(), heads(1, 2))
	f = mustFlow(t, f, err)
	f, err = f.Fixed(map[int64]bool{1: true}, flowNow)
	f = mustFlow(t, f, err)
	if !f.Phase.IsWaitingCI() || f.Round != 2 {
		t.Fatalf("%+v", f)
	}
	if open := f.Open(); len(open) != 1 || open[0].RepositoryID != 1 {
		t.Fatalf("Open = %+v, want only repo 1", open)
	}
	if d := f.PRs[1].Drop; d != agentrun.DropNotFixed || !d.Reported() {
		t.Errorf("#8 drop = %q, Reported = %v", d, d.Reported())
	}
}

// レビューの書かれなかった PR は、指摘なしとせずに not_reviewed で外す(報告する)。残りの PR で次を決める。
func TestReviewFlow_NotReviewed(t *testing.T) {
	tests := map[string]struct {
		round int
		sev   agentrun.Severity
		end   agentrun.FlowEnd
	}{
		"1 回目・指摘なし": {round: 1, sev: opt, end: agentrun.EndClean},
		"1 回目・指摘あり": {round: 1, sev: must},
		"2 回目・指摘なし": {round: 2, sev: opt, end: agentrun.EndClean},
		"2 回目・指摘あり": {round: 2, sev: must, end: agentrun.EndFindingsLeft},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := toReviewing(t, autoFlow(t, pr(1, 5), pr(2, 8)))
			f.Round, f.PRs[1].Must = tt.round, 3
			f, err := f.Reviewed([]agentrun.RunReview{review(1, 5, tt.sev)})
			f = mustFlow(t, f, err)
			if f.End != tt.end || f.Phase.IsWaitingFix() != (tt.end == "") {
				t.Errorf("flow = %+v, want end %q", f, tt.end)
			}
			if open := f.Open(); len(open) != 1 || open[0].Number != 5 {
				t.Errorf("Open = %+v, want only #5", open)
			}
			// 件数は直近のレビューのものなので、書かれなければ変えない。
			if p := f.PRs[1]; p.Drop != agentrun.DropNotReviewed || p.Must != 3 {
				t.Errorf("#8 = %+v, want not_reviewed with the previous count", p)
			}
		})
	}

	// 1 件も無ければ、どの PR も外さずに no_review。
	f, err := toReviewing(t, autoFlow(t, pr(1, 5), pr(2, 8))).Reviewed(nil)
	if f = mustFlow(t, f, err); !f.End.IsNoReview() || len(f.Open()) != 2 {
		t.Errorf("flow = %+v, want no_review with both pull requests", f)
	}
}

func TestReviewFlow_Stop(t *testing.T) {
	phases := map[string]func(*testing.T) agentrun.ReviewFlow{
		"waiting_ci":     func(t *testing.T) agentrun.ReviewFlow { return autoFlow(t, pr(1, 5)) },
		"waiting_review": func(t *testing.T) agentrun.ReviewFlow { return autoFlow(t, pr(1, 5)).CIReady() },
		"reviewing":      func(t *testing.T) agentrun.ReviewFlow { return toReviewing(t, autoFlow(t, pr(1, 5))) },
		"waiting_fix": func(t *testing.T) agentrun.ReviewFlow {
			f, err := toReviewing(t, autoFlow(t, pr(1, 5))).Reviewed([]agentrun.RunReview{review(1, 5, must)})
			return mustFlow(t, f, err)
		},
		"fixing": func(t *testing.T) agentrun.ReviewFlow {
			f, err := toReviewing(t, autoFlow(t, pr(1, 5))).Reviewed([]agentrun.RunReview{review(1, 5, must)})
			f, err = mustFlow(t, f, err).Started(agentrun.NewID(), heads(1))
			return mustFlow(t, f, err)
		},
	}
	for name, mk := range phases {
		f := mk(t)
		run := f.Run
		stopped, err := f.Stop(agentrun.EndCanceledByUser)
		if err != nil || !stopped.Phase.IsEnded() || !stopped.End.IsCanceledByUser() {
			t.Errorf("%s: Stop = %+v, %v", name, stopped, err)
			continue
		}
		if run != (agentrun.ID{}) && (stopped.LastRun != run || stopped.Run != (agentrun.ID{})) {
			t.Errorf("%s: run = %v, last = %v, want last = %v", name, stopped.Run, stopped.LastRun, run)
		}
		if _, err := stopped.Stop(agentrun.EndTaskGone); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("%s: second Stop err = %v, want ErrConflict", name, err)
		}
		// 終わった流れへの操作はすべて ErrConflict。
		if _, err := stopped.Started(agentrun.NewID(), nil); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("%s: Started after end err = %v", name, err)
		}
		if _, err := stopped.Reviewed(nil); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("%s: Reviewed after end err = %v", name, err)
		}
		if _, err := stopped.Fixed(map[int64]bool{1: true}, flowNow); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("%s: Fixed after end err = %v", name, err)
		}
	}
}

func TestNewAutoFlow_Rejected(t *testing.T) {
	impl, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	reviewer := agent.NewID()
	if _, err := agentrun.NewAutoFlow(impl, reviewer, nil, flowNow); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("no PR: err = %v", err)
	}
	inFlow := impl
	inFlow.Flow = agentrun.NewReviewFlowID()
	if !inFlow.InFlow() || impl.InFlow() {
		t.Fatal("InFlow is wrong")
	}
	if _, err := agentrun.NewAutoFlow(inFlow, reviewer, []agentrun.FlowPR{pr(1, 5)}, flowNow); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("run in a flow: err = %v", err)
	}
	if _, err := agentrun.NewAutoFlow(impl, impl.AgentID, []agentrun.FlowPR{pr(1, 5)}, flowNow); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("same agent as reviewer: err = %v", err)
	}
	if _, err := agentrun.NewAutoFlow(impl, reviewer, []agentrun.FlowPR{pr(1, 5), pr(1, 6)}, flowNow); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("two PRs in one repository: err = %v", err)
	}
}

func TestNewAutoFlow_CopiesRun(t *testing.T) {
	impl, a, requester := newRun(t, agentrun.DefaultTokenLimit())
	impl.Model, impl.Effort = agent.ModelOpus55, agent.EffortHigh
	reviewer := agent.NewID()
	f, err := agentrun.NewAutoFlow(impl, reviewer, []agentrun.FlowPR{pr(1, 5)}, flowNow)
	f = mustFlow(t, f, err)
	if f.Implementer != a.ID || f.ImplementerModel != agent.ModelOpus55 || f.ImplementerEffort != agent.EffortHigh ||
		f.Reviewer != reviewer || f.ReviewerModel != "" || f.ReviewerEffort != "" ||
		f.Trigger != impl.ID || f.Requester != requester || f.TaskID != impl.TaskID || f.WorkspaceID != impl.WorkspaceID {
		t.Errorf("flow = %+v", f)
	}
}

// 流れが解決しないまま終わったとき(直すべき指摘が残った・直されなかった・レビューが書かれなかった・直す役が決まらなかった・
// 伝える理由で PR が外れた・エージェントが居なくなった・run が完了以外で終わった)だけ人に任せる。指摘が無かった・人が止めた・
// 人が新しいレビューを頼んだ・タスクが消えた・PR が閉じただけ・終わっていない流れは任せない。
func TestReviewFlow_NeedsHuman(t *testing.T) {
	stopped := func(why agentrun.FlowEnd, drop agentrun.FlowDrop) agentrun.ReviewFlow {
		f := autoFlow(t, pr(1, 5))
		if drop != "" {
			f = f.DropPR(1, 5, drop)
		}
		f, err := f.Stop(why)
		return mustFlow(t, f, err)
	}
	cases := []struct {
		name string
		flow agentrun.ReviewFlow
		want bool
	}{
		{"findings_left", stopped(agentrun.EndFindingsLeft, ""), true},
		{"not_fixed", stopped(agentrun.EndNotFixed, agentrun.DropNotFixed), true},
		{"no_review", stopped(agentrun.EndNoReview, ""), true},
		{"no_auto_fix", stopped(agentrun.EndNoAutoFix, ""), true},
		{"agent_gone", stopped(agentrun.EndAgentGone, ""), true},
		{"run_ended", stopped(agentrun.EndRunEnded, ""), true},
		// 人が自動の修正を止めたことを含むので、Run.NeedsHuman と同じく任せない。
		{"requester_lost_access", stopped(agentrun.EndRequesterLostAccess, ""), false},
		{"no_pull_request: CI failed", stopped(agentrun.EndNoPullRequest, agentrun.DropCIFailed), true},
		{"no_pull_request: closed", stopped(agentrun.EndNoPullRequest, agentrun.DropClosed), false},
		// 大きすぎて外れただけなら、レビューなしで解決したものとする(SkippedTooLarge)。
		{"no_pull_request: too large", stopped(agentrun.EndNoPullRequest, agentrun.DropTooLarge), false},
		{"no_pull_request: too large and CI failed", tooLargeAndFailed(t), true},
		{"clean", stopped(agentrun.EndClean, ""), false},
		{"canceled_by_user", stopped(agentrun.EndCanceledByUser, ""), false},
		{"superseded", stopped(agentrun.EndSuperseded, ""), false},
		{"task_gone", stopped(agentrun.EndTaskGone, ""), false},
		{"task_moved", stopped(agentrun.EndTaskMoved, ""), false},
		{"waiting", autoFlow(t, pr(1, 5)), false},
	}
	for _, c := range cases {
		if got := c.flow.NeedsHuman(); got != c.want {
			t.Errorf("%s: NeedsHuman = %v, want %v", c.name, got, c.want)
		}
	}
}

// tooLargeAndFailed は、PR が 2 つで、片方が大きすぎて、もう片方が CI の失敗で外れて終わった流れ。
func tooLargeAndFailed(t *testing.T) agentrun.ReviewFlow {
	t.Helper()
	f := autoFlow(t, pr(1, 5), pr(2, 6)).DropPR(1, 5, agentrun.DropTooLarge).DropPR(2, 6, agentrun.DropCIFailed).CIReady()
	if !f.End.IsNoPullRequest() {
		t.Fatalf("flow = %+v, want no_pull_request", f)
	}
	return f
}

// 見る PR がすべて大きすぎて外れて終わった流れだけが、レビューせずに終わった(CI は通っている)ものになる。ほかの理由で外れた
// PR が 1 つでもある・PR が閉じただけ・ほかの終わり方なら偽。
func TestReviewFlow_SkippedTooLarge(t *testing.T) {
	ended := func(drop agentrun.FlowDrop) agentrun.ReviewFlow {
		return autoFlow(t, pr(1, 5)).DropPR(1, 5, drop).CIReady()
	}
	clean, err := autoFlow(t, pr(1, 5)).Stop(agentrun.EndClean)
	clean = mustFlow(t, clean, err)
	cases := []struct {
		name string
		flow agentrun.ReviewFlow
		want bool
	}{
		{"too large", ended(agentrun.DropTooLarge), true},
		{"too large and closed", autoFlow(t, pr(1, 5), pr(2, 6)).DropPR(1, 5, agentrun.DropTooLarge).DropPR(2, 6, agentrun.DropClosed).CIReady(), true},
		{"too large and CI failed", tooLargeAndFailed(t), false},
		{"CI failed", ended(agentrun.DropCIFailed), false},
		{"closed", ended(agentrun.DropClosed), false},
		{"clean", clean, false},
		{"waiting", autoFlow(t, pr(1, 5)).DropPR(1, 5, agentrun.DropTooLarge), false},
	}
	for _, c := range cases {
		if got := c.flow.SkippedTooLarge(); got != c.want {
			t.Errorf("%s: SkippedTooLarge = %v, want %v", c.name, got, c.want)
		}
	}
}

// 流れの次の run は、流れの依頼者の run で流れに属し、流れを始めた run が自動化の run なら自動化の印を引き継ぐ。
// プロジェクトは流れを始めた run のもので、その間に移されたタスク t のものにしない。
func TestReviewFlow_NewRun(t *testing.T) {
	tk, a := newTaskAndAgent()
	moved := tk
	moved.ProjectID = project.NewID()
	f := autoFlow(t, pr(1, 5))
	o := agentrun.Override{Mode: agentrun.ModeReview}
	for name, tt := range map[string]struct {
		trigger agentrun.Run
		want    bool
	}{
		"自動化の run が始めた": {trigger: agentrun.NewAutomated(tk, a, user.NewID(), agentrun.DefaultTokenLimit()), want: true},
		"人の run が始めた":   {trigger: agentrun.New(tk, a, user.NewID(), agentrun.DefaultTokenLimit(), agentrun.Override{})},
		"始めた run が無い":   {},
	} {
		r := f.NewRun(moved, a, tt.trigger, agentrun.DefaultTokenLimit(), o)
		if r.IsAutomated() != tt.want || r.Flow != f.ID || r.Requester != f.Requester || !r.Mode.IsReview() || !r.State.IsQueued() || r.ProjectID != tt.trigger.ProjectID {
			t.Errorf("%s: run = %+v, want automated %v in flow %v of project %v", name, r, tt.want, f.ID, tt.trigger.ProjectID)
		}
	}
}

// runOf は agentID の run を作る(同じタスクの run を重ねるために、タスクは run ごとに別でよい)。
func runOf(t *testing.T, agentID agent.ID) agentrun.Run {
	t.Helper()
	r, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	r.AgentID = agentID
	return r
}

func TestNewManualFlow_Implementers(t *testing.T) {
	reviewRun := runOf(t, agent.NewID())
	reviewRun.Model, reviewRun.Effort, reviewRun.Mode = agent.ModelSonnet55, agent.EffortHigh, agentrun.ModeReview

	same := agent.NewID()
	older, newer := runOf(t, same), runOf(t, same)
	older.Model, older.Effort = agent.ModelSonnet55, agent.EffortHigh
	newer.Model, newer.Effort = agent.ModelOpus55, agent.EffortMedium

	// 同じエージェントの run が 2 つなら、新しい run のモデルと effort(渡す順に依らない)。
	for _, runs := range [][]agentrun.Run{{older, newer}, {newer, older}} {
		f, err := agentrun.NewManualFlow(reviewRun, []agentrun.OpenedPR{{PR: pr(1, 5), By: runs[0]}, {PR: pr(2, 6), By: runs[1]}}, flowNow)
		f = mustFlow(t, f, err)
		if f.Implementer != same || f.ImplementerModel != agent.ModelOpus55 || f.ImplementerEffort != agent.EffortMedium {
			t.Errorf("implementer = %v %q %q", f.Implementer, f.ImplementerModel, f.ImplementerEffort)
		}
		if !f.Manual || !f.Phase.IsReviewing() || f.Round != 1 || f.Run != reviewRun.ID || f.Trigger != reviewRun.ID ||
			f.Reviewer != reviewRun.AgentID || f.ReviewerModel != agent.ModelSonnet55 || f.ReviewerEffort != agent.EffortHigh ||
			f.Requester != reviewRun.Requester || !f.Since.Equal(flowNow) {
			t.Errorf("flow = %+v", f)
		}
	}

	// 違うエージェントなら Implementer はゼロ値。
	other := runOf(t, agent.NewID())
	f, err := agentrun.NewManualFlow(reviewRun, []agentrun.OpenedPR{{PR: pr(1, 5), By: older}, {PR: pr(2, 6), By: other}}, flowNow)
	f = mustFlow(t, f, err)
	if f.Implementer != (agent.ID{}) || f.ImplementerModel != "" || f.ImplementerEffort != "" {
		t.Errorf("implementer = %v %q %q, want zero", f.Implementer, f.ImplementerModel, f.ImplementerEffort)
	}

	// 同じリポジトリの #3 と #7: 開くのは #7 だけで、#3 は one_per_repository(報告する)。直すのは残った PR を出した
	// エージェントで、外した PR(レビュー用の App が無いものも)を出したエージェントは数えない。
	noApp := pr(3, 4)
	noApp.Drop = agentrun.DropNoApp
	f, err = agentrun.NewManualFlow(reviewRun, []agentrun.OpenedPR{
		{PR: pr(1, 3), By: other}, {PR: pr(1, 7), By: older}, {PR: pr(2, 1), By: older}, {PR: noApp, By: other},
	}, flowNow)
	f = mustFlow(t, f, err)
	open := f.Open()
	if len(open) != 2 || open[0].Number != 7 || open[1].RepositoryID != 2 {
		t.Fatalf("Open = %+v", open)
	}
	if f.Implementer != same {
		t.Errorf("implementer = %v, want the agent of the remaining pull requests", f.Implementer)
	}
	if d := f.PRs[0].Drop; d != agentrun.DropOnePerRepository || !d.Reported() {
		t.Errorf("#3 drop = %q, Reported = %v", d, d.Reported())
	}
	// 順序が逆でも番号が大きいほうを残す。
	f, err = agentrun.NewManualFlow(reviewRun, []agentrun.OpenedPR{{PR: pr(1, 7), By: older}, {PR: pr(1, 3), By: older}}, flowNow)
	f = mustFlow(t, f, err)
	if open := f.Open(); len(open) != 1 || open[0].Number != 7 {
		t.Errorf("Open = %+v, want #7", open)
	}

	if _, err := agentrun.NewManualFlow(reviewRun, nil, flowNow); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("no PR: err = %v", err)
	}
}

func TestMaxReviewLines(t *testing.T) {
	for _, n := range []int{0, -1, 100_001} {
		if _, err := agentrun.NewMaxReviewLines(n); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewMaxReviewLines(%d) err = %v, want ErrValidation", n, err)
		}
	}
	for _, n := range []int{1, 100_000} {
		if got, err := agentrun.NewMaxReviewLines(n); err != nil || got.Int() != n {
			t.Errorf("NewMaxReviewLines(%d) = %v, %v", n, got, err)
		}
	}
	d := agentrun.DefaultMaxReviewLines()
	if d.Int() != 1000 || d.Exceeded(1000) || !d.Exceeded(1001) {
		t.Errorf("default = %d, Exceeded(1000) = %v, Exceeded(1001) = %v", d.Int(), d.Exceeded(1000), d.Exceeded(1001))
	}
	if s := agentrun.DefaultSettings(); s.MaxReviewLines != d || s.Reviewer != (agent.ID{}) {
		t.Errorf("DefaultSettings = %+v", s)
	}
}

func TestReviewFlowID(t *testing.T) {
	id := agentrun.NewReviewFlowID()
	if got, err := agentrun.ParseReviewFlowID(id.String()); err != nil || got != id {
		t.Errorf("ParseReviewFlowID = %v, %v", got, err)
	}
	if _, err := agentrun.ParseReviewFlowID("x"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

func TestParseFlowKinds(t *testing.T) {
	for _, raw := range []string{"waiting_ci", "waiting_review", "reviewing", "waiting_fix", "fixing", "ended"} {
		got, err := agentrun.ParseFlowPhase(raw)
		if err != nil || string(got) != raw || got.IsWaiting() != strings.HasPrefix(raw, "waiting_") {
			t.Errorf("ParseFlowPhase(%q) = %q, %v, IsWaiting = %v", raw, got, err, got.IsWaiting())
		}
	}
	for _, raw := range []string{
		"clean", "findings_left", "not_fixed", "no_review", "no_auto_fix", "no_pull_request", "agent_gone",
		"run_ended", "requester_lost_access", "canceled_by_user", "superseded", "task_gone", "task_moved",
	} {
		if got, err := agentrun.ParseFlowEnd(raw); err != nil || string(got) != raw {
			t.Errorf("ParseFlowEnd(%q) = %q, %v", raw, got, err)
		}
	}
	reported := map[string]bool{
		"": false, "closed": false, "clean": false, "too_large": true, "ci_failed": true, "ci_timeout": true,
		"not_linked": true, "no_app": true, "not_fixed": true, "one_per_repository": true, "not_reviewed": true,
	}
	for raw, want := range reported {
		got, err := agentrun.ParseFlowDrop(raw)
		if err != nil || string(got) != raw || got.Reported() != want {
			t.Errorf("ParseFlowDrop(%q) = %q, %v, Reported = %v, want %v", raw, got, err, got.Reported(), want)
		}
	}
	if _, err := agentrun.ParseFlowPhase("x"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("phase err = %v", err)
	}
	if _, err := agentrun.ParseFlowEnd(""); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("end err = %v", err)
	}
	if _, err := agentrun.ParseFlowDrop("x"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("drop err = %v", err)
	}
}

// CI を待つ時間の境界と、紐づき・失敗・時間切れの優先順。
func TestReviewFlow_DecideCI(t *testing.T) {
	tests := map[string]struct {
		ci       github.CIState
		unlinked bool
		elapsed  time.Duration
		drop     agentrun.FlowDrop
		done     bool
	}{
		"通った": {ci: github.CISuccess, done: true},
		"30 分を過ぎて見ても通っている": {ci: github.CISuccess, elapsed: time.Hour, done: true},
		"待っている":            {ci: github.CIPending, elapsed: 30*time.Minute - time.Second},
		"時間切れ":             {ci: github.CIPending, elapsed: 30 * time.Minute, drop: agentrun.DropCITimeout, done: true},
		"CI がまだ無い":         {ci: github.CINone, elapsed: 5*time.Minute - time.Second},
		"CI が無いリポジトリ":      {ci: github.CINone, elapsed: 5 * time.Minute, done: true},
		"失敗":               {ci: github.CIFailure, drop: agentrun.DropCIFailed, done: true},
		"紐づく前に失敗":          {ci: github.CIFailure, unlinked: true, drop: agentrun.DropCIFailed, done: true},
		"通ったが紐づかない":        {ci: github.CISuccess, unlinked: true, elapsed: 30*time.Minute - time.Second},
		"通ったが紐づかないまま 30 分": {ci: github.CISuccess, unlinked: true, elapsed: 30 * time.Minute, drop: agentrun.DropNotLinked, done: true},
		"CI も無く紐づかないまま":    {ci: github.CINone, unlinked: true, elapsed: 30 * time.Minute, drop: agentrun.DropNotLinked, done: true},
		"終わらず紐づかないまま":      {ci: github.CIPending, unlinked: true, elapsed: 30 * time.Minute, drop: agentrun.DropNotLinked, done: true},
	}
	f := autoFlow(t, pr(1, 7))
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if drop, done := f.DecideCI(tt.ci, !tt.unlinked, flowNow.Add(tt.elapsed)); drop != tt.drop || done != tt.done {
				t.Errorf("DecideCI = %q, %v, want %q, %v", drop, done, tt.drop, tt.done)
			}
		})
	}
}

// 行数の上限と、設定のレビュー役の変更が効くのは、自動の流れだけ。上限は 1 回目だけ。
func TestReviewFlow_AutoOnlyRules(t *testing.T) {
	limit := agentrun.DefaultMaxReviewLines()
	f := autoFlow(t, pr(1, 7))
	if f.TooLarge(1000, limit) || !f.TooLarge(1001, limit) {
		t.Error("round 1: want 1,000 lines kept and 1,001 dropped")
	}
	if f.ReviewerReplaced(f.Reviewer) || !f.ReviewerReplaced(agent.ID{}) || !f.ReviewerReplaced(agent.NewID()) {
		t.Error("want replaced only when the setting is another agent or none")
	}
	fix := f
	fix.Phase = agentrun.PhaseWaitingFix
	if !fix.ReviewerReplaced(agent.ID{}) {
		t.Error("waiting_fix: nobody would check the fix, want replaced")
	}
	second := f
	second.Round = 2
	if second.TooLarge(1001, limit) || !second.ReviewerReplaced(agent.ID{}) {
		t.Error("round 2: want no line limit, but the reviewer still checked")
	}
	manual := f
	manual.Manual = true
	if manual.TooLarge(1001, limit) || manual.ReviewerReplaced(agent.ID{}) {
		t.Error("manual: want neither rule")
	}
}

// 人がやめられるのは、run を立てる前の待ちだけ。動いている流れと終わった流れは ErrConflict で、流れは変わらない。
func TestReviewFlow_CancelByUser(t *testing.T) {
	reviewing := toReviewing(t, autoFlow(t, pr(1, 5)))
	fixing := func() agentrun.ReviewFlow {
		f, err := reviewing.Reviewed([]agentrun.RunReview{review(1, 5, must)})
		f, err = mustFlow(t, f, err).Started(agentrun.NewID(), heads(1))
		return mustFlow(t, f, err)
	}()
	waitingFix, err := reviewing.Reviewed([]agentrun.RunReview{review(1, 5, must)})
	waitingFix = mustFlow(t, waitingFix, err)
	ended, err := autoFlow(t, pr(1, 5)).Stop(agentrun.EndClean)
	ended = mustFlow(t, ended, err)

	for name, f := range map[string]agentrun.ReviewFlow{
		"waiting_ci": autoFlow(t, pr(1, 5)), "waiting_review": autoFlow(t, pr(1, 5)).CIReady(), "waiting_fix": waitingFix,
	} {
		got, err := f.CancelByUser()
		if err != nil || !got.Phase.IsEnded() || !got.End.IsCanceledByUser() {
			t.Errorf("%s: CancelByUser = %+v, %v", name, got, err)
		}
	}
	for name, f := range map[string]agentrun.ReviewFlow{"reviewing": reviewing, "fixing": fixing, "ended": ended} {
		if _, err := f.CancelByUser(); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("%s: CancelByUser err = %v, want ErrConflict", name, err)
		}
	}
}

// 依頼の出どころから、run の始まりを決める。人の依頼は何であれ mention で、サーバーが頼むものだけが分かれる。
func TestSource_Origin(t *testing.T) {
	for src, want := range map[agentrun.Source]agentrun.Origin{
		agentrun.SourceTaskBody: agentrun.OriginMention, agentrun.SourceComment: agentrun.OriginMention, agentrun.SourceReply: agentrun.OriginMention,
		agentrun.SourceReviewRequest: agentrun.OriginAutoReview, agentrun.SourceReviewFindings: agentrun.OriginReviewFindings,
		agentrun.SourceAutomation: agentrun.OriginAutomation,
	} {
		if got := src.Origin(); got != want {
			t.Errorf("%s.Origin() = %s, want %s", src, got, want)
		}
	}
}

// PR の URL は、名前が Markdown として効かないよう URL の書き方にする。
func TestFlowPR_URL(t *testing.T) {
	p := agentrun.FlowPR{FullName: "octo/web app", Number: 3}
	if got, want := p.URL(), "https://github.com/octo/web%20app/pull/3"; got != want {
		t.Errorf("URL = %q, want %q", got, want)
	}
}
