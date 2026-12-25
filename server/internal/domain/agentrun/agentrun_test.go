package agentrun_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func TestParseID(t *testing.T) {
	id := agentrun.NewID()
	got, err := agentrun.ParseID(id.String())
	if err != nil || got != id {
		t.Errorf("ParseID = %v, %v", got, err)
	}
	if _, err := agentrun.ParseID("x"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

func TestUsage_Weighted(t *testing.T) {
	u := agentrun.Usage{Input: 1000, CacheWrite: 200, CacheRead: 1005, Output: 300}
	if got := u.Weighted(); got != 1600 {
		t.Errorf("Weighted = %d, want 1600", got)
	}
	sum := u.Add(agentrun.Usage{Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4})
	if want := (agentrun.Usage{Input: 1001, CacheWrite: 202, CacheRead: 1008, Output: 304}); sum != want {
		t.Errorf("Add = %+v, want %+v", sum, want)
	}
}

func TestNewTokenLimit(t *testing.T) {
	for _, n := range []int64{100_000, 100_000_000} {
		if got, err := agentrun.NewTokenLimit(n); err != nil || got.Int64() != n {
			t.Errorf("NewTokenLimit(%d) = %v, %v", n, got, err)
		}
	}
	for _, n := range []int64{99_999, 100_000_001, 0, -1} {
		if _, err := agentrun.NewTokenLimit(n); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewTokenLimit(%d) err = %v, want ErrValidation", n, err)
		}
	}
	if got := agentrun.DefaultTokenLimit().Int64(); got != 2_000_000 {
		t.Errorf("default = %d", got)
	}
}

func TestSettings(t *testing.T) {
	for _, n := range []int{1, 4} {
		if got, err := agentrun.NewMaxConcurrentRuns(n); err != nil || got.Int() != n {
			t.Errorf("NewMaxConcurrentRuns(%d) = %v, %v", n, got, err)
		}
	}
	for _, n := range []int{0, 5, -1} {
		if _, err := agentrun.NewMaxConcurrentRuns(n); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewMaxConcurrentRuns(%d) err = %v, want ErrValidation", n, err)
		}
	}
	for _, n := range []int64{1_000_000, 10_000_000_000} {
		if got, err := agentrun.NewMonthlyTokenBudget(n); err != nil || got.Int64() != n {
			t.Errorf("NewMonthlyTokenBudget(%d) = %v, %v", n, got, err)
		}
	}
	for _, n := range []int64{999_999, 10_000_000_001, 0, -1} {
		if _, err := agentrun.NewMonthlyTokenBudget(n); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewMonthlyTokenBudget(%d) err = %v, want ErrValidation", n, err)
		}
	}
	d := agentrun.DefaultSettings()
	if d.RunTokenLimit != agentrun.DefaultTokenLimit() || d.MaxConcurrentRuns.Int() != 2 || d.MonthlyTokenBudget.Int64() != 20_000_000 {
		t.Errorf("DefaultSettings = %+v", d)
	}
}

func TestMonthlyTokenBudget_Exhausted(t *testing.T) {
	b, err := agentrun.NewMonthlyTokenBudget(1_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if b.Exhausted(900_000, 100_000) {
		t.Error("exactly the budget should not be exhausted")
	}
	if !b.Exhausted(900_000, 100_001) {
		t.Error("over the budget should be exhausted")
	}
}

func TestUsageMonth(t *testing.T) {
	// 日本時間の 1 日 8 時は UTC では前の月の末日。
	jst := time.FixedZone("JST", 9*60*60)
	got := agentrun.UsageMonth(time.Date(2027, 1, 1, 8, 0, 0, 0, jst))
	if want := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC); !got.Equal(want) || got.Location() != time.UTC {
		t.Errorf("UsageMonth = %v, want %v", got, want)
	}
}

func TestNextCallEstimate(t *testing.T) {
	const maxOutput = 64_000
	const compactAt = 150_000
	prompt := agentrun.Step{Kind: agentrun.StepPrompt}
	if got := agentrun.NextCallEstimate([]agentrun.Step{prompt}, maxOutput, compactAt); got != maxOutput {
		t.Errorf("first call = %d, want only the max output", got)
	}
	// 文脈(最後の message の反復)の記録が無い前の行は、手の使用量で見積もる。
	steps := []agentrun.Step{
		prompt,
		{Kind: agentrun.StepAssistant, Usage: agentrun.Usage{Input: 1_000}},
		{Kind: agentrun.StepToolResults},
		{Kind: agentrun.StepAssistant, Usage: agentrun.Usage{Input: 5_000, CacheRead: 10_000, Output: 500}},
		{Kind: agentrun.StepToolResults},
	}
	if got, want := agentrun.NextCallEstimate(steps, maxOutput, compactAt), int64(5_000+1_000+500+maxOutput); got != want {
		t.Errorf("estimate = %d, want the last assistant step + the max output = %d", got, want)
	}
}

// compaction の直前: 次の呼び出しで文脈が閾値に達しうるなら、compaction の反復がキャッシュ無しで読む入力を足す。
func TestNextCallEstimate_BeforeCompaction(t *testing.T) {
	const maxOutput = 64_000
	const compactAt = 150_000
	ctx := agentrun.Usage{Input: 1_000, CacheWrite: 4_000, CacheRead: 90_000, Output: 500}
	steps := []agentrun.Step{
		{Kind: agentrun.StepPrompt},
		{Kind: agentrun.StepAssistant, Usage: ctx, Context: ctx},
		{Kind: agentrun.StepToolResults},
	}
	// 入力 95,000 + 出力の上限 64,000 >= 150,000。
	if got, want := agentrun.NextCallEstimate(steps, maxOutput, compactAt), ctx.Weighted()+maxOutput+95_000; got != want {
		t.Errorf("estimate = %d, want the context + the max output + the compaction input = %d", got, want)
	}
	// 閾値に届かなければ足さない。
	small := agentrun.Usage{Input: 1_000, CacheRead: 50_000, Output: 500}
	steps[1] = agentrun.Step{Kind: agentrun.StepAssistant, Usage: small, Context: small}
	if got, want := agentrun.NextCallEstimate(steps, maxOutput, compactAt), small.Weighted()+maxOutput; got != want {
		t.Errorf("estimate = %d, want %d", got, want)
	}
	// compaction を使わない(閾値が 0)なら足さない。
	steps[1] = agentrun.Step{Kind: agentrun.StepAssistant, Usage: ctx, Context: ctx}
	if got, want := agentrun.NextCallEstimate(steps, maxOutput, 0), ctx.Weighted()+maxOutput; got != want {
		t.Errorf("estimate without compaction = %d, want %d", got, want)
	}
}

// compaction の直後: 手の使用量には compaction の反復が入るが、次の呼び出しが送るのは要約と新しい手だけなので、
// 最後の message の反復(文脈)で見積もる。
func TestNextCallEstimate_AfterCompaction(t *testing.T) {
	const maxOutput = 64_000
	const compactAt = 150_000
	ctx := agentrun.Usage{Input: 2_000, CacheWrite: 300, Output: 40}
	total := agentrun.Usage{Input: 182_000, CacheWrite: 300, Output: 3_540}
	steps := []agentrun.Step{
		{Kind: agentrun.StepPrompt},
		{Kind: agentrun.StepAssistant, Usage: total, Context: ctx},
		{Kind: agentrun.StepToolResults},
	}
	if got, want := agentrun.NextCallEstimate(steps, maxOutput, compactAt), ctx.Weighted()+maxOutput; got != want {
		t.Errorf("estimate = %d, want the context after the compaction + the max output = %d", got, want)
	}
}

func newRun(t *testing.T, limit agentrun.TokenLimit) (agentrun.Run, agent.Agent, user.ID) {
	t.Helper()
	tk := task.Task{ID: task.NewID(), WorkspaceID: workspace.ID(uuid.New()), ProjectID: project.ID(uuid.New())}
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: tk.WorkspaceID, Model: agent.ModelSonnet55}
	requester := user.NewID()
	return agentrun.New(tk, a, requester, limit, agentrun.Override{}), a, requester
}

func TestParseMode(t *testing.T) {
	for _, raw := range []string{"edit", "explore", "review"} {
		if got, err := agentrun.ParseMode(raw); err != nil || string(got) != raw {
			t.Errorf("ParseMode(%q) = %q, %v", raw, got, err)
		}
	}
	if !agentrun.ModeExplore.IsExplore() || agentrun.ModeEdit.IsExplore() || agentrun.ModeReview.IsExplore() {
		t.Error("IsExplore is wrong")
	}
	if !agentrun.ModeReview.IsReview() || agentrun.ModeEdit.IsReview() || agentrun.ModeExplore.IsReview() {
		t.Error("IsReview is wrong")
	}
	for _, raw := range []string{"", "Edit"} {
		if _, err := agentrun.ParseMode(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseMode(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func newTaskAndAgent() (task.Task, agent.Agent) {
	tk := task.Task{ID: task.NewID(), WorkspaceID: workspace.ID(uuid.New()), ProjectID: project.ID(uuid.New())}
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: tk.WorkspaceID, Model: agent.ModelOpus55, Effort: agent.EffortHigh}
	return tk, a
}

func TestNewAppliesOverride(t *testing.T) {
	tk, a := newTaskAndAgent()
	o := agentrun.Override{Model: agent.ModelHaiku55, Effort: agent.EffortLow, Mode: agentrun.ModeExplore}
	r := agentrun.New(tk, a, user.NewID(), agentrun.DefaultTokenLimit(), o)
	if r.Model != agent.ModelHaiku55 || r.Effort != agent.EffortLow || r.Mode != agentrun.ModeExplore {
		t.Errorf("run = %q, %q, %q", r.Model, r.Effort, r.Mode)
	}
}

func TestNewFallsBackToAgentDefaults(t *testing.T) {
	tk, a := newTaskAndAgent()
	r := agentrun.New(tk, a, user.NewID(), agentrun.DefaultTokenLimit(), agentrun.Override{})
	if r.Model != a.Model || r.Effort != a.Effort || r.Mode != agentrun.ModeEdit {
		t.Errorf("run = %q, %q, %q", r.Model, r.Effort, r.Mode)
	}
}

func TestRun_Lifecycle(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	r, a, requester := newRun(t, agentrun.DefaultTokenLimit())
	if !r.State.IsQueued() || r.Model != agent.ModelSonnet55 || r.AgentID != a.ID || r.Requester != requester {
		t.Fatalf("New = %+v", r)
	}
	started, err := r.Start(now)
	if err != nil || !started.State.IsRunning() || !started.StartedAt.Equal(now) {
		t.Fatalf("Start = %+v, %v", started, err)
	}
	if !r.State.IsQueued() {
		t.Error("Start mutated the receiver")
	}
	if _, err := started.Start(now); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("second Start err = %v, want ErrConflict", err)
	}

	cases := []struct {
		reason agentrun.EndReason
		check  func(agentrun.State) bool
	}{
		{agentrun.ReasonCompleted, agentrun.State.IsCompleted},
		{agentrun.ReasonCanceledByUser, agentrun.State.IsCanceled},
		{agentrun.ReasonAgentDeleted, agentrun.State.IsCanceled},
		{agentrun.ReasonTaskUnavailable, agentrun.State.IsCanceled},
		{agentrun.ReasonTokenLimit, agentrun.State.IsFailed},
		{agentrun.ReasonProviderError, agentrun.State.IsFailed},
	}
	for _, c := range cases {
		ended, err := started.End(c.reason, now.Add(time.Minute))
		if err != nil || !c.check(ended.State) || ended.EndReason != c.reason || !ended.State.IsEnded() || ended.State.IsActive() {
			t.Errorf("End(%q) = %+v, %v", c.reason, ended, err)
		}
		if !ended.EndedAt.Equal(now.Add(time.Minute)) {
			t.Errorf("EndedAt = %v", ended.EndedAt)
		}
		if _, err := ended.End(agentrun.ReasonCompleted, now); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("End after end err = %v, want ErrConflict", err)
		}
		if _, err := ended.Start(now); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("Start after end err = %v, want ErrConflict", err)
		}
	}
	// 待機のまま終えられる。
	if ended, err := r.End(agentrun.ReasonCanceledByUser, now); err != nil || !ended.State.IsCanceled() {
		t.Errorf("End from queued = %+v, %v", ended, err)
	}
}

func TestRun_OverLimitAndOverdue(t *testing.T) {
	limit, err := agentrun.NewTokenLimit(100_000)
	if err != nil {
		t.Fatal(err)
	}
	r, _, _ := newRun(t, limit)
	if r.Record(agentrun.Usage{Input: 100_000}).OverLimit() {
		t.Error("100_000 should not be over")
	}
	if !r.Record(agentrun.Usage{Input: 100_001}).OverLimit() {
		t.Error("100_001 should be over")
	}
	used := r.Record(agentrun.Usage{Input: 30_000})
	if used.WouldExceedLimit(70_000) {
		t.Error("30_000 + 70_000 should not exceed 100_000")
	}
	if !used.WouldExceedLimit(70_001) {
		t.Error("30_000 + 70_001 should exceed 100_000")
	}
	rec := r.Record(agentrun.Usage{Input: 1}).Record(agentrun.Usage{Output: 2})
	if rec.Usage != (agentrun.Usage{Input: 1, Output: 2}) {
		t.Errorf("Record accumulates: %+v", rec.Usage)
	}

	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	if r.Overdue(now.Add(10 * agentrun.MaxDuration)) {
		t.Error("queued run is never overdue")
	}
	started, err := r.Start(now)
	if err != nil {
		t.Fatal(err)
	}
	if started.Overdue(now.Add(agentrun.MaxDuration - time.Nanosecond)) {
		t.Error("before 2h should not be overdue")
	}
	if !started.Overdue(now.Add(agentrun.MaxDuration)) {
		t.Error("at 2h should be overdue")
	}
}

func TestEndReason_Comments(t *testing.T) {
	all := []agentrun.EndReason{
		agentrun.ReasonCompleted, agentrun.ReasonTokenLimit, agentrun.ReasonTimeLimit, agentrun.ReasonAPIKeyInvalid,
		agentrun.ReasonAPIKeyMissing, agentrun.ReasonRefusal, agentrun.ReasonMaxTokens, agentrun.ReasonProviderError,
		agentrun.ReasonRequesterLostAccess, agentrun.ReasonCanceledByUser, agentrun.ReasonAgentDeleted, agentrun.ReasonTaskUnavailable,
		agentrun.ReasonAuthFailed, agentrun.ReasonBudgetExhausted, agentrun.ReasonSandboxLost, agentrun.ReasonInternalError,
		agentrun.ReasonBlocked, agentrun.ReasonReviewUnavailable, agentrun.ReasonTaskMoved,
	}
	if len(all) != 19 {
		t.Fatal("want 19 reasons")
	}
	for _, r := range all {
		got, err := agentrun.ParseEndReason(string(r))
		if err != nil || got != r {
			t.Errorf("ParseEndReason(%q) = %q, %v", r, got, err)
		}
		cancel := r == agentrun.ReasonCanceledByUser || r == agentrun.ReasonAgentDeleted || r == agentrun.ReasonTaskUnavailable
		comments := !cancel
		if r == agentrun.ReasonBlocked || r == agentrun.ReasonReviewUnavailable || r == agentrun.ReasonTaskMoved { // 中止でもコメントする理由
			cancel, comments = true, true
		}
		if r.IsCancellation() != cancel || r.Comments() != comments {
			t.Errorf("%q: IsCancellation=%v Comments=%v", r, r.IsCancellation(), r.Comments())
		}
	}
}

// レビューを始められなかった run は、失敗ではなく中止で終わる。
func TestRun_EndReviewUnavailable(t *testing.T) {
	r, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	if ended, err := r.End(agentrun.ReasonReviewUnavailable, time.Now()); err != nil || !ended.State.IsCanceled() {
		t.Errorf("End(review_unavailable) = %+v, %v, want canceled", ended, err)
	}
}

// 前提が終わっていない run は、失敗ではなく中止で終わる。
func TestRun_EndBlocked(t *testing.T) {
	r, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	if ended, err := r.End(agentrun.ReasonBlocked, time.Now()); err != nil || !ended.State.IsCanceled() || ended.EndReason != agentrun.ReasonBlocked {
		t.Errorf("End(blocked) = %+v, %v, want canceled", ended, err)
	}
}

func TestRun_Actor(t *testing.T) {
	r, a, requester := newRun(t, agentrun.DefaultTokenLimit())
	got, err := r.Actor()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Kind.IsAgent() || got.Principal != a.Principal() || got.OnBehalfOf != requester.Principal() {
		t.Errorf("Actor = %+v", got)
	}
}

func TestParse_Invalid(t *testing.T) {
	checks := map[string]error{}
	_, checks["state"] = agentrun.ParseState("x")
	_, checks["reason"] = agentrun.ParseEndReason("x")
	_, checks["source"] = agentrun.ParseSource("x")
	_, checks["stepKind"] = agentrun.ParseStepKind("x")
	for name, err := range checks {
		if !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}
	for _, s := range []string{"queued", "running", "completed", "failed", "canceled"} {
		if got, err := agentrun.ParseState(s); err != nil || string(got) != s {
			t.Errorf("ParseState(%q) = %q, %v", s, got, err)
		}
	}
	if s, _ := agentrun.ParseState("queued"); !s.IsActive() || s.IsEnded() {
		t.Error("queued is active")
	}
	if got, err := agentrun.ParseSource("task_body"); err != nil || !got.IsTaskBody() {
		t.Errorf("source = %q, %v", got, err)
	}
	if got, err := agentrun.ParseSource("comment"); err != nil || !got.IsComment() {
		t.Errorf("source = %q, %v", got, err)
	}
	if got, err := agentrun.ParseSource("review_request"); err != nil || !got.IsReviewRequest() || got.IsReviewFindings() {
		t.Errorf("source = %q, %v", got, err)
	}
	if got, err := agentrun.ParseSource("review_findings"); err != nil || !got.IsReviewFindings() || got.IsReviewRequest() {
		t.Errorf("source = %q, %v", got, err)
	}
	for kind, pred := range map[string]func(agentrun.StepKind) bool{
		"prompt": agentrun.StepKind.IsPrompt, "assistant": agentrun.StepKind.IsAssistant, "tool_results": agentrun.StepKind.IsToolResults,
	} {
		if got, err := agentrun.ParseStepKind(kind); err != nil || !pred(got) {
			t.Errorf("ParseStepKind(%q) = %q, %v", kind, got, err)
		}
	}
}

func TestBindInstallation(t *testing.T) {
	r, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	if r.InstallationID != 0 {
		t.Fatalf("new run InstallationID = %d, want 0", r.InstallationID)
	}
	bound, err := r.BindInstallation(5)
	if err != nil || bound.InstallationID != 5 {
		t.Fatalf("BindInstallation(5) = %+v, %v", bound, err)
	}
	if r.InstallationID != 0 {
		t.Error("BindInstallation mutated the receiver")
	}
	again, err := bound.BindInstallation(5)
	if err != nil || again.InstallationID != 5 {
		t.Errorf("BindInstallation(5) again = %+v, %v", again, err)
	}
	if _, err := bound.BindInstallation(6); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("BindInstallation(6) err = %v, want ErrValidation", err)
	}
}

func TestLoseSandbox(t *testing.T) {
	r, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	once, fail := r.LoseSandbox()
	if fail || once.SandboxLosses != 1 {
		t.Fatalf("first LoseSandbox = %d, %v", once.SandboxLosses, fail)
	}
	if r.SandboxLosses != 0 {
		t.Error("LoseSandbox mutated the receiver")
	}
	twice, fail := once.LoseSandbox()
	if !fail || twice.SandboxLosses != 2 {
		t.Errorf("second LoseSandbox = %d, %v", twice.SandboxLosses, fail)
	}
}

func TestEndReason_SandboxLostComments(t *testing.T) {
	got, err := agentrun.ParseEndReason("sandbox_lost")
	if err != nil || got != agentrun.ReasonSandboxLost {
		t.Fatalf("ParseEndReason(sandbox_lost) = %q, %v", got, err)
	}
	if got.IsCancellation() || !got.Comments() {
		t.Errorf("sandbox_lost: IsCancellation=%v Comments=%v", got.IsCancellation(), got.Comments())
	}
	r, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	if ended, err := r.End(agentrun.ReasonSandboxLost, time.Now()); err != nil || !ended.State.IsFailed() {
		t.Errorf("End(sandbox_lost) = %+v, %v", ended, err)
	}
}

// 自動化の run は、エージェントの値で edit のモードで立ち、自動化の印を持つ。人の依頼の run は持たない。
func TestNewAutomated(t *testing.T) {
	tk, a := newTaskAndAgent()
	requester := user.NewID()
	r := agentrun.NewAutomated(tk, a, requester, agentrun.DefaultTokenLimit())
	if !r.IsAutomated() || !r.Mode.IsEdit() || r.Requester != requester || r.Model != a.Model || !r.State.IsQueued() {
		t.Errorf("automated run = %+v", r)
	}
	if agentrun.New(tk, a, requester, agentrun.DefaultTokenLimit(), agentrun.Override{}).IsAutomated() {
		t.Error("a mentioned run should not be automated")
	}
	if src, err := agentrun.ParseSource("automation"); err != nil || !src.IsAutomation() || agentrun.SourceComment.IsAutomation() {
		t.Errorf("ParseSource(automation) = %q, %v", src, err)
	}
}
