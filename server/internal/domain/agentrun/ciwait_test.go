package agentrun_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

func TestCIWait_Decide(t *testing.T) {
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	w := agentrun.CIWait{SHA: "abc", Since: t0}
	cases := []struct {
		name    string
		ci      github.CIState
		elapsed time.Duration
		want    agentrun.CIOutcome
		decided bool
	}{
		{"success", github.CISuccess, time.Second, agentrun.CIPassed, true},
		{"failure", github.CIFailure, time.Second, agentrun.CIFailed, true},
		{"none before 5m", github.CINone, 4*time.Minute + 59*time.Second, "", false},
		{"none at 5m", github.CINone, 5 * time.Minute, agentrun.CINotFound, true},
		{"pending before 30m", github.CIPending, 29*time.Minute + 59*time.Second, "", false},
		{"pending at 30m", github.CIPending, 30 * time.Minute, agentrun.CITimedOut, true},
		{"none at 30m is not_found", github.CINone, 30 * time.Minute, agentrun.CINotFound, true},
	}
	for _, c := range cases {
		got, decided := w.Decide(c.ci, t0.Add(c.elapsed))
		if decided != c.decided || (decided && got != c.want) {
			t.Errorf("%s: Decide = (%q, %v), want (%q, %v)", c.name, got, decided, c.want, c.decided)
		}
	}
}

func TestCIOutcome_Predicates(t *testing.T) {
	if !agentrun.CIPassed.IsPassed() || !agentrun.CIFailed.IsFailed() || !agentrun.CINotFound.IsNotFound() || !agentrun.CITimedOut.IsTimedOut() {
		t.Error("predicate mismatch")
	}
	if agentrun.CIPassed.IsFailed() || agentrun.CIFailed.IsPassed() {
		t.Error("predicate matched the wrong outcome")
	}
}

func runningRun(t *testing.T) agentrun.Run {
	t.Helper()
	r, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	r, err := r.Start(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRun_WaitForCI(t *testing.T) {
	w := agentrun.CIWait{
		StepSeq: 3, ToolUseID: "toolu_1", RepositoryID: 7, FullName: "o/r", SHA: "abc", PullRequest: 5,
		Since: time.Date(2026, 12, 14, 10, 5, 0, 0, time.UTC),
	}
	r := runningRun(t)
	got, err := r.WaitForCI(w)
	if err != nil || !got.State.IsWaitingCI() || got.CIWait != w {
		t.Fatalf("WaitForCI = %+v, %v", got, err)
	}
	if !r.State.IsRunning() {
		t.Error("WaitForCI mutated the receiver")
	}

	queued, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	ended, _ := runningRun(t).End(agentrun.ReasonCompleted, w.Since)
	for name, bad := range map[string]agentrun.Run{"queued": queued, "waiting_ci": got, "completed": ended} {
		if _, err := bad.WaitForCI(w); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("%s: err = %v, want ErrConflict", name, err)
		}
	}

	w.SHA = ""
	if _, err := r.WaitForCI(w); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("empty SHA err = %v, want ErrValidation", err)
	}
}

func TestRun_ResumeFromCI(t *testing.T) {
	w := agentrun.CIWait{SHA: "abc", Since: time.Date(2026, 12, 14, 10, 5, 0, 0, time.UTC)}
	waiting, err := runningRun(t).WaitForCI(w)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []agentrun.CIOutcome{agentrun.CIPassed, agentrun.CINotFound, agentrun.CITimedOut, agentrun.CIFailed} {
		got, err := waiting.ResumeFromCI(o)
		if err != nil || !got.State.IsRunning() || got.CIWait != (agentrun.CIWait{}) {
			t.Fatalf("%s: ResumeFromCI = %+v, %v", o, got, err)
		}
		want := 0
		if o.IsFailed() {
			want = 1
		}
		if got.CIFailures != want {
			t.Errorf("%s: CIFailures = %d, want %d", o, got.CIFailures, want)
		}
	}
	if _, err := runningRun(t).ResumeFromCI(agentrun.CIPassed); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("running err = %v, want ErrConflict", err)
	}
}

func TestRun_CIRetries(t *testing.T) {
	cases := []struct {
		failures, left int
		exhausted      bool
	}{{0, 3, false}, {1, 3, false}, {3, 1, false}, {4, 0, true}}
	for _, c := range cases {
		r := agentrun.Run{CIFailures: c.failures}
		if r.CIRetriesLeft() != c.left || r.CIRetriesExhausted() != c.exhausted {
			t.Errorf("failures=%d: left=%d exhausted=%v, want %d %v", c.failures, r.CIRetriesLeft(), r.CIRetriesExhausted(), c.left, c.exhausted)
		}
	}
}

// CI 待ちの run を終えると、待ち先を消す(CI 待ちの間だけ持つ)。
func TestRun_EndWhileWaiting(t *testing.T) {
	now := time.Date(2026, 12, 14, 11, 0, 0, 0, time.UTC)
	waiting, err := runningRun(t).WaitForCI(agentrun.CIWait{SHA: "abc", Since: now})
	if err != nil {
		t.Fatal(err)
	}
	got, err := waiting.End(agentrun.ReasonCanceledByUser, now)
	if err != nil || got.State != agentrun.StateCanceled {
		t.Errorf("End = %+v, %v", got, err)
	}
	if got.CIWait != (agentrun.CIWait{}) {
		t.Errorf("CIWait = %+v, want the zero value", got.CIWait)
	}
}

func TestParseState_WaitingCI(t *testing.T) {
	s, err := agentrun.ParseState("waiting_ci")
	if err != nil || s != agentrun.StateWaitingCI {
		t.Fatalf("ParseState = %q, %v", s, err)
	}
	if !agentrun.StateWaitingCI.IsActive() || agentrun.StateWaitingCI.IsEnded() {
		t.Error("waiting_ci must be active and not ended")
	}
}

// CI 待ちから戻ると、最後の CI 待ちの結果を持つ。push すると消える(push の後の CI はまだ分からない)。
func TestRun_PushClearsLastCI(t *testing.T) {
	waiting, err := runningRun(t).WaitForCI(agentrun.CIWait{SHA: "abc", Since: time.Date(2026, 12, 14, 10, 5, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := waiting.ResumeFromCI(agentrun.CIPassed)
	if err != nil || !resumed.LastCI.IsPassed() {
		t.Fatalf("ResumeFromCI = %+v, %v", resumed, err)
	}
	pushed := resumed.Pushed()
	if pushed.LastCI != "" {
		t.Errorf("LastCI after push = %q, want empty", pushed.LastCI)
	}
	if !resumed.LastCI.IsPassed() {
		t.Error("Pushed mutated the receiver")
	}
}

// 最後の CI 待ちの結果は、空(まだ待っていない)と 4 つの結果だけを読む。
func TestParseCIOutcome(t *testing.T) {
	for _, raw := range []string{"", "passed", "failed", "not_found", "timed_out"} {
		if got, err := agentrun.ParseCIOutcome(raw); err != nil || string(got) != raw {
			t.Errorf("ParseCIOutcome(%q) = %q, %v", raw, got, err)
		}
	}
	if _, err := agentrun.ParseCIOutcome("success"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("ParseCIOutcome(success) err = %v, want ErrValidation", err)
	}
}

// 自動化の run は、完了して最後の CI 待ちが通ったときと、依頼者が書けなくなった(設定をオフにした)ときは人に戻さない。
// レビューの流れの中の自動化の run は、完了以外で終わったときだけ人に戻す。人の依頼の run は人に戻さない。
func TestRun_NeedsHuman(t *testing.T) {
	now := time.Date(2026, 12, 14, 11, 0, 0, 0, time.UTC)
	tk, a := newTaskAndAgent()
	inFlow := func(r agentrun.Run) agentrun.Run {
		r.Flow = agentrun.NewReviewFlowID()
		return r
	}
	review := func(r agentrun.Run) agentrun.Run {
		r.Mode, r.Flow = agentrun.ModeReview, agentrun.NewReviewFlowID()
		return r
	}
	automatedAs := func(t *testing.T, last agentrun.CIOutcome, reason agentrun.EndReason, shape func(agentrun.Run) agentrun.Run) agentrun.Run {
		t.Helper()
		r, err := shape(agentrun.NewAutomated(tk, a, user.NewID(), agentrun.DefaultTokenLimit())).Start(now)
		if err != nil {
			t.Fatal(err)
		}
		r.LastCI = last
		if r, err = r.End(reason, now); err != nil {
			t.Fatal(err)
		}
		return r
	}
	automated := func(t *testing.T, last agentrun.CIOutcome, reason agentrun.EndReason) agentrun.Run {
		t.Helper()
		return automatedAs(t, last, reason, func(r agentrun.Run) agentrun.Run { return r })
	}
	mentioned, err := agentrun.New(tk, a, user.NewID(), agentrun.DefaultTokenLimit(), agentrun.Override{}).Start(now)
	if err != nil {
		t.Fatal(err)
	}
	if mentioned, err = mentioned.End(agentrun.ReasonTokenLimit, now); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		run  agentrun.Run
		want bool
	}{
		{"completed after passed CI", automated(t, agentrun.CIPassed, agentrun.ReasonCompleted), false},
		{"completed after failed CI", automated(t, agentrun.CIFailed, agentrun.ReasonCompleted), true},
		{"completed without CI wait", automated(t, "", agentrun.ReasonCompleted), true},
		{"token_limit after passed CI", automated(t, agentrun.CIPassed, agentrun.ReasonTokenLimit), true},
		{"requester_lost_access", automated(t, agentrun.CIFailed, agentrun.ReasonRequesterLostAccess), false},
		{"task_moved", automated(t, agentrun.CIFailed, agentrun.ReasonTaskMoved), false},
		{"not automated", mentioned, false},
		// レビューの流れの中の run は、完了すれば流れの終わり方で決めるので戻さない。完了以外で終われば戻す。
		{"review completed without CI wait", automatedAs(t, "", agentrun.ReasonCompleted, review), false},
		{"review failed", automatedAs(t, "", agentrun.ReasonAuthFailed, review), true},
		{"review requester_lost_access", automatedAs(t, "", agentrun.ReasonRequesterLostAccess, review), false},
		{"review task_moved", automatedAs(t, "", agentrun.ReasonTaskMoved, review), false},
		{"fix in flow completed after failed CI", automatedAs(t, agentrun.CIFailed, agentrun.ReasonCompleted, inFlow), false},
		{"fix in flow token_limit", automatedAs(t, agentrun.CIPassed, agentrun.ReasonTokenLimit, inFlow), true},
	}
	for _, c := range cases {
		if got := c.run.NeedsHuman(); got != c.want {
			t.Errorf("%s: NeedsHuman = %v, want %v", c.name, got, c.want)
		}
	}
}
