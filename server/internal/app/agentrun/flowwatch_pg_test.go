package appagentrun_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

const (
	webRepo = int64(102)
	webName = "octo/web"

	notReviewedText = "自動レビューをしませんでした。"
	agentGoneText   = "次に動かすエージェントが消えたか、このタスクを見られないか、設定から外れたため、レビューの流れを止めました。"
	splitText       = "修正の run が子タスクへの分割で終わったため、レビューの流れを止めました。"
)

// watchFlows は新しい Executor で流れを 1 回見回る(agent が再起動しても同じに進むことも、あわせて確かめる)。
func (e *flowEnv) watchFlows() {
	e.executor(&fakeProvider{}, e.tools).WatchFlows(context.Background())
}

// ci はコミット sha の CI を states にする。
func (e *flowEnv) ci(sha string, states ...github.CheckState) {
	e.gh.ChecksOf[sha] = ciChecks(states...)
}

// saveFlow は流れ f を足す。
func (e *flowEnv) saveFlow(t *testing.T, f agentrun.ReviewFlow) agentrun.ReviewFlowID {
	t.Helper()
	if err := e.runs.CreateFlow(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	return f.ID
}

// webPR は webName#3(変更が lines 行・先頭が websha)を tk に紐づけ、その流れの PR を返す。
func (e *flowEnv) webPR(t *testing.T, tk task.Task, lines int) agentrun.FlowPR {
	t.Helper()
	e.link(t, tk, webRepo, webName, 3, "tm-3", github.PRStateOpen, func(h *github.PullRequestHead) {
		h.HeadSHA, h.Additions, h.Deletions = "websha", lines, 0
	})
	return agentrun.FlowPR{RepositoryID: webRepo, InstallationID: implementerInstallation, FullName: webName, Number: 3}
}

// setHead は GitHub の PR #number の先頭を f で変える。
func (e *flowEnv) setHead(number int, f func(*github.PullRequestHead)) {
	h := e.gh.Heads[number]
	f(&h)
	e.gh.Heads[number] = h
}

// mustPhase は流れ id の段階を確かめて、流れを返す。
func (e *flowEnv) mustPhase(t *testing.T, id agentrun.ReviewFlowID, want agentrun.FlowPhase) agentrun.ReviewFlow {
	t.Helper()
	f := e.flow(t, id)
	if f.Phase != want {
		t.Fatalf("flow = %+v, want %s", f, want)
	}
	return f
}

func (e *flowEnv) mustEnd(t *testing.T, id agentrun.ReviewFlowID, want agentrun.FlowEnd) agentrun.ReviewFlow {
	t.Helper()
	f := e.flow(t, id)
	if !f.Phase.IsEnded() || f.End != want {
		t.Fatalf("flow = %+v, want ended by %s", f, want)
	}
	return f
}

// mustComment は tk にあるエージェント a のコメントが wants だけで、どれも依頼者だけをメンションすることを確かめる。
func (e *flowEnv) mustComment(t *testing.T, tk task.Task, a agent.Agent, wants ...string) {
	t.Helper()
	for i, w := range wants {
		wants[i] = e.mentionAlice() + w
	}
	got := e.commentsOf(t, tk, a)
	if !slices.Equal(got, wants) {
		t.Errorf("comments of %s = %q, want %q", a.Name, got, wants)
		return
	}
	for _, s := range got {
		e.onlyAlice(t, s)
	}
}

// waitingFix は、1 回目のレビューで flowName#7 に直すべき指摘が付き、修正を待つ流れを作る。extra は一緒に見る PR。
func (e *flowEnv) waitingFix(t *testing.T, tk task.Task, extra ...agentrun.FlowPR) agentrun.ReviewFlow {
	t.Helper()
	f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
	f.PRs = append(f.PRs, extra...)
	id, f := e.flowRun(t, tk, f, nil)
	e.finish(t, id, "見ました", func() { e.reviewed(t, id, 7, must("空で落ちます")) })
	return e.mustPhase(t, f.ID, agentrun.PhaseWaitingFix)
}

// drop は流れ f の PR #number の外れた理由。
func drop(f agentrun.ReviewFlow, number int) agentrun.FlowDrop {
	i := slices.IndexFunc(f.PRs, func(p agentrun.FlowPR) bool { return p.Number == number })
	return f.PRs[i].Drop
}

// firstPrompt は p が最初に受けた依頼の文。
func firstPrompt(p *fakeProvider) string {
	return strings.ReplaceAll(string(p.Calls()[0].Messages[0]), `\n`, "\n")
}

// 実装が PR を出してから、レビュー・修正・確認までが、人の手なしに進む。依頼者へのメンションと通知は、最初の完了と最後だけ。
func TestWatch_FullCycle(t *testing.T) {
	ctx := context.Background()
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.subscribe(t, tk)
	impl := e.queueWith(t, tk, agentrun.DefaultTokenLimit(), agentrun.Override{Model: agent.ModelHaiku55, Effort: agent.EffortLow})
	e.finish(t, impl, "PR を出しました", func() {
		e.opened(t, impl, flowRepo, flowName, 7)
		e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	})
	flow := e.flows(t, tk)[0].ID

	e.ci("sha", github.CheckPending)
	e.watchFlows()
	e.mustPhase(t, flow, agentrun.PhaseWaitingCI)
	e.ci("sha", github.CheckSuccess)
	e.watchFlows()
	if f := e.mustPhase(t, flow, agentrun.PhaseWaitingReview); f.PRs[0].Lines != 120 {
		t.Errorf("lines = %d, want 120", f.PRs[0].Lines)
	}
	seen := len(e.runEvents())
	e.watchFlows()
	first := e.run(t, e.mustPhase(t, flow, agentrun.PhaseReviewing).Run)
	if first.AgentID != e.reviewer.ID || !first.Mode.IsReview() || first.Requester != e.alice.ID || first.Flow != flow ||
		first.ProjectID != tk.ProjectID || !first.State.IsQueued() || first.Model != e.reviewer.Model {
		t.Errorf("review run = %+v", first)
	}
	if got := e.runEvents()[seen:]; !slices.Equal(got, []project.ID{tk.ProjectID}) {
		t.Errorf("events = %v, want 1 for the new run", got)
	}
	p := e.finish(t, first.ID, "見ました", func() { e.reviewed(t, first.ID, 7, must("空で落ちます"), optional("名前")) })
	if got := firstPrompt(p); !strings.Contains(got, "次の PR をレビューしてください。") || strings.Contains(got, "2 回目") {
		t.Errorf("first review prompt = %q", got)
	}

	e.watchFlows()
	f := e.mustPhase(t, flow, agentrun.PhaseFixing)
	fix := e.run(t, f.Run)
	if fix.AgentID != e.agent.ID || !fix.Mode.IsEdit() || fix.Requester != e.alice.ID || fix.Flow != flow ||
		fix.Model != agent.ModelHaiku55 || fix.Effort != agent.EffortLow {
		t.Errorf("fix run = %+v, want the settings of the implementation run", fix)
	}
	if f.PRs[0].HeadSHA != "sha" {
		t.Errorf("head = %q, want the head before the fix", f.PRs[0].HeadSHA)
	}
	p = e.finish(t, fix.ID, "直しました", func() {
		b := agentrun.Branch{RunID: fix.ID, RepositoryID: flowRepo, FullName: flowName, Name: "tm-7", PullRequest: 7, ExpectedHead: "new"}
		if err := e.runs.SaveBranch(ctx, b); err != nil {
			t.Error(err)
		}
		e.setHead(7, func(h *github.PullRequestHead) { h.HeadSHA = "new" })
	})
	if got := firstPrompt(p); !strings.Contains(got, "レビューで直すべき指摘が 1 件ありました。") || !strings.Contains(got, "空で落ちます") || strings.Contains(got, "名前") {
		t.Errorf("fix prompt = %q", got)
	}

	// 見るのは新しい先頭の CI で、前のコミットの結果では進まない。
	e.watchFlows()
	e.mustPhase(t, flow, agentrun.PhaseWaitingCI)
	e.ci("new", github.CheckSuccess)
	e.watchFlows()
	e.watchFlows()
	second := e.mustPhase(t, flow, agentrun.PhaseReviewing).Run
	p = e.finish(t, second, "直っています", func() { e.reviewed(t, second, 7) })
	if got := firstPrompt(p); !strings.Contains(got, "2 回目の確認です。") || !strings.Contains(got, "空で落ちます") {
		t.Errorf("second review prompt = %q", got)
	}
	e.mustEnd(t, flow, agentrun.EndClean)
	e.watchFlows()

	if n := e.runCount(t, tk); n != 4 {
		t.Errorf("runs = %d, want 4", n)
	}
	if reviews, err := e.runs.ReviewsByFlow(ctx, flow); err != nil || len(reviews) != 2 {
		t.Errorf("reviews = %+v, %v, want 2", reviews, err)
	}
	mentioned := 0
	for _, s := range append(e.agentComments(t, tk), e.commentsOf(t, tk, e.reviewer)...) {
		if len(mention.Parse(s)) > 0 {
			mentioned++
		}
	}
	var notified int64
	err := e.gdb.Table("notifications").
		Where("recipient_id = ? AND comment_id IS NOT NULL", uuid.UUID(e.alice.ID)).Count(&notified).Error
	if err != nil {
		t.Fatal(err)
	}
	if mentioned != 2 || notified != 2 {
		t.Errorf("mentions = %d, notifications = %d, want 2 each (the first end and the last)", mentioned, notified)
	}
}

// CI の結果ごとに、次へ進む・待つ・外して終わるのどれかになる。終わるときは理由を 1 件だけ書く。読めないときも 30 分で決まる。
func TestWatch_CI(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	transient := fmt.Errorf("read: %w", appgithub.ErrTransient)
	dropped := func(why string) string {
		return notReviewedText + "\n\n" + `- octo\/app#%d: ` + why + "ため、見ていません"
	}
	const timedOut, noApp = "CI が 30 分で終わらなかった", "レビュー用の App が入っていない"
	tests := []struct {
		name     string
		states   []github.CheckState
		setup    func()
		unlinked bool
		round    int
		elapsed  time.Duration
		wait     bool
		text     string // PR の番号を入れる書式。空なら次へ進む
	}{
		{name: "成功", states: []github.CheckState{github.CheckSuccess}},
		{name: "5 分たっても無い", elapsed: 5 * time.Minute},
		{name: "まだ無い", elapsed: 5*time.Minute - time.Second, wait: true},
		{name: "失敗", states: []github.CheckState{github.CheckSuccess, github.CheckFailure}, text: dropped("CI が失敗した")},
		{name: "30 分たつ前", states: []github.CheckState{github.CheckPending}, elapsed: 30*time.Minute - time.Second, wait: true},
		{name: "30 分で終わらない", states: []github.CheckState{github.CheckPending}, elapsed: 30 * time.Minute, text: dropped(timedOut)},
		{name: "紐づくのを待つ", states: []github.CheckState{github.CheckSuccess}, unlinked: true, elapsed: 10 * time.Minute, wait: true},
		{name: "紐づかない", states: []github.CheckState{github.CheckSuccess}, unlinked: true, elapsed: 30 * time.Minute, text: dropped("タスクに紐づかなかった")},
		{name: "2 回目の失敗", states: []github.CheckState{github.CheckFailure}, round: 2, text: strings.Replace(dropped("CI が失敗した"), notReviewedText, "修正の後の確認をしませんでした。", 1)},
		{name: "PR を読めない", setup: func() { e.gh.headErr = transient }, elapsed: 10 * time.Minute, wait: true},
		{name: "PR を読めないまま 30 分", setup: func() { e.gh.headErr = transient }, elapsed: 30 * time.Minute, text: dropped(timedOut)},
		// 読めないことを「CI が無い」とみなすと、5 分で進んでしまう。
		{name: "CI を読めない", setup: func() { e.gh.checksErr = transient }, elapsed: 10 * time.Minute, wait: true},
		{name: "CI を読めないまま 30 分", setup: func() { e.gh.checksErr = transient }, elapsed: 30 * time.Minute, text: dropped(timedOut)},
		{name: "App を引けないまま 30 分", setup: func() { e.gh.appErr = transient }, elapsed: 30 * time.Minute, text: dropped(timedOut)},
		{name: "GitHub 連携が無いまま 30 分", setup: func() { e.github = nil }, elapsed: 30 * time.Minute, text: dropped(timedOut)},
		{name: "名前が別のリポジトリに移った", states: []github.CheckState{github.CheckSuccess}, setup: func() {
			for n := range e.gh.Heads {
				e.setHead(n, func(h *github.PullRequestHead) { h.BaseRepositoryID = 999 })
			}
		}, elapsed: 10 * time.Minute, wait: true},
		{name: "レビュー用の App が入っていない", states: []github.CheckState{github.CheckSuccess}, setup: func() { e.gh.reviewerErr[flowRepo] = appgithub.ErrReviewerNotInstalled }, text: dropped(noApp)},
		{name: "CI が無く、レビュー用の App の登録が無い", elapsed: 5 * time.Minute, setup: func() { e.gh.reviewerErr[flowRepo] = domain.ErrNotFound }, text: dropped(noApp)},
		{name: "実装用の App の登録も無い", setup: func() { e.gh.appErr = domain.ErrNotFound }, text: dropped(noApp)},
		// レビュー用の App は、CI が通るまで確かめない。
		{name: "レビュー用の App が無くても CI を待つ", states: []github.CheckState{github.CheckPending}, setup: func() { e.gh.reviewerErr[flowRepo] = domain.ErrNotFound }, wait: true},
		{name: "レビュー用の App が無く CI も失敗", states: []github.CheckState{github.CheckFailure}, setup: func() { e.gh.reviewerErr[flowRepo] = domain.ErrNotFound }, text: dropped("CI が失敗した")},
		{name: "レビュー用の App を読めないまま 30 分", states: []github.CheckState{github.CheckSuccess}, setup: func() { e.gh.reviewerErr[flowRepo] = transient }, elapsed: 30 * time.Minute, text: dropped(timedOut)},
		{name: "レビュー用の App を読めない", states: []github.CheckState{github.CheckSuccess}, setup: func() { e.gh.reviewerErr[flowRepo] = transient }, wait: true},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e.github, e.gh.headErr, e.gh.checksErr, e.gh.appErr, e.gh.reviewerErr = e.gh, nil, nil, nil, map[int64]error{}
			tk := e.newTask(t, fmt.Sprintf("T%c", 'A'+i), project.VisibilityPublic)
			number := 100 + i
			e.link(t, tk, flowRepo, flowName, number, "tm", github.PRStateOpen, nil)
			if tt.unlinked {
				if err := e.gdb.Exec("DELETE FROM task_pull_requests WHERE task_id = ?", uuid.UUID(tk.ID)).Error; err != nil {
					t.Fatal(err)
				}
			}
			e.ci("sha", tt.states...)
			f := e.newFlow(tk, agentrun.PhaseWaitingCI, max(tt.round, 1))
			f.PRs[0].Number = number
			id := e.saveFlow(t, f)
			if tt.setup != nil {
				tt.setup()
			}
			e.clock.Advance(tt.elapsed)
			e.watchFlows()
			defer e.supersedeActive(t, id)
			switch {
			case tt.wait:
				e.mustPhase(t, id, agentrun.PhaseWaitingCI)
			case tt.text == "":
				e.mustPhase(t, id, agentrun.PhaseWaitingReview)
			default:
				e.mustEnd(t, id, agentrun.EndNoPullRequest)
				e.mustComment(t, tk, e.agent, fmt.Sprintf(tt.text, number))
				return
			}
			e.mustComment(t, tk, e.agent)
		})
	}
}

// supersedeActive は流れ id が終わっていなければ終える(同じ DB を使う次の確かめに残さない)。
func (e *flowEnv) supersedeActive(t *testing.T, id agentrun.ReviewFlowID) {
	t.Helper()
	if !e.flow(t, id).Phase.IsEnded() {
		e.supersede(t, id)
	}
}

// 行数の上限は、自動の流れの 1 回目だけに効く。ちょうどは見る。
func TestWatch_Lines(t *testing.T) {
	for name, tt := range map[string]struct {
		lines, round int
		manual, end  bool
	}{
		"ちょうど":    {lines: 1000, round: 1},
		"1 行多い":   {lines: 1001, round: 1, end: true},
		"2 回目":    {lines: 1001, round: 2},
		"人が頼んだ流れ": {lines: 1001, round: 1, manual: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, func(h *github.PullRequestHead) {
				h.Additions, h.Deletions = tt.lines-400, 400
			})
			e.ci("sha", github.CheckSuccess)
			f := e.newFlow(tk, agentrun.PhaseWaitingCI, tt.round)
			f.Manual = tt.manual
			id := e.saveFlow(t, f)
			e.watchFlows()
			if !tt.end {
				e.mustPhase(t, id, agentrun.PhaseWaitingReview)
				e.mustComment(t, tk, e.agent)
				return
			}
			e.mustEnd(t, id, agentrun.EndNoPullRequest)
			e.watchFlows()
			e.mustComment(t, tk, e.agent, notReviewedText+"\n\n"+
				`- octo\/app#7: 変更が 1,001 行あり、自動レビューの上限(1,000 行)を超えるため、見ていません`+
				"\n\n必要なら、reviewer を「レビュー」のモードでメンションしてください。")
			if n := e.runCount(t, tk); n != 0 {
				t.Errorf("runs = %d, want 0", n)
			}
		})
	}
}

// 片方の PR だけが大きすぎれば、もう片方だけを見て、最後のコメント 1 件に外した PR を書く。CI は全部が決まるまで待つ。
func TestWatch_PartialDrop(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	f := e.newFlow(tk, agentrun.PhaseWaitingCI, 1)
	f.PRs = append(f.PRs, e.webPR(t, tk, 2340))
	id := e.saveFlow(t, f)
	e.ci("sha", github.CheckPending)
	e.watchFlows()
	if n := e.gh.reviewerCalls; n != 0 {
		t.Errorf("reviewer app lookups = %d, want 0 until CI is decided", n)
	}
	if f := e.mustPhase(t, id, agentrun.PhaseWaitingCI); drop(f, 3) != agentrun.DropTooLarge || !drop(f, 7).IsNone() {
		t.Errorf("prs = %+v, want only #3 dropped", f.PRs)
	}
	e.ci("sha", github.CheckSuccess)
	e.watchFlows()
	e.watchFlows()
	run := e.mustPhase(t, id, agentrun.PhaseReviewing).Run
	p := e.finish(t, run, "見ました", func() { e.reviewed(t, run, 7) })
	if got := firstPrompt(p); !strings.Contains(got, flowURL+"7") || strings.Contains(got, webName) {
		t.Errorf("prompt = %q, want only #7", got)
	}
	e.mustEnd(t, id, agentrun.EndClean)
	e.mustComment(t, tk, e.agent)
	e.mustComment(t, tk, e.reviewer, "レビューしました。直すべき指摘はありません(任意 0 件)。\n\n- "+flowURL+"7\n\n"+
		`- octo\/web#3: 変更が 2,340 行あり、自動レビューの上限(1,000 行)を超えるため、見ていません`+"\n\n見ました")
}

// 待つ間に見る PR がすべてマージされたか閉じられたら、何も書かずに終える。
func TestWatch_ClosedSilently(t *testing.T) {
	closeAll := func(e *flowEnv) {
		e.setHead(7, func(h *github.PullRequestHead) { h.State = github.PRStateMerged })
		e.setHead(3, func(h *github.PullRequestHead) { h.State = github.PRStateClosed })
	}
	for _, phase := range []agentrun.FlowPhase{agentrun.PhaseWaitingCI, agentrun.PhaseWaitingReview} {
		t.Run(string(phase), func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
			f := e.newFlow(tk, phase, 1)
			f.PRs = append(f.PRs, e.webPR(t, tk, 1))
			id := e.saveFlow(t, f)
			closeAll(e)
			e.watchFlows()
			if f := e.mustEnd(t, id, agentrun.EndNoPullRequest); drop(f, 7) != agentrun.DropClosed || drop(f, 3) != agentrun.DropClosed {
				t.Errorf("prs = %+v, want closed", f.PRs)
			}
			e.mustComment(t, tk, e.agent)
			e.mustComment(t, tk, e.reviewer)
			if n := e.runCount(t, tk); n != 0 {
				t.Errorf("runs = %d, want 0", n)
			}
		})
	}
	// 指摘の無かった PR が外れた後に、直す PR が閉じたときも、伝えることは無い。
	t.Run("waiting_fix", func(t *testing.T) {
		e := newFlowEnv(t)
		e.setReviewer(t, e.reviewer.ID)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
		clean := e.webPR(t, tk, 1)
		clean.Drop = agentrun.DropClean
		f := e.waitingFix(t, tk, clean)
		before := len(e.commentsOf(t, tk, e.reviewer))
		closeAll(e)
		e.watchFlows()
		e.mustEnd(t, f.ID, agentrun.EndNoPullRequest)
		if got := e.commentsOf(t, tk, e.reviewer); len(got) != before {
			t.Errorf("comments = %q, want no new one", got)
		}
		e.mustComment(t, tk, e.agent)
	})
}

// 先に大きすぎて外した PR があれば、残りが閉じて終わるときに伝える。書くのは、最後に動いたレビュー役。
func TestWatch_ClosedWithDroppedPR(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	large := e.webPR(t, tk, 1001)
	large.Lines, large.Drop = 1001, agentrun.DropTooLarge
	f := e.waitingFix(t, tk, large)
	e.setHead(7, func(h *github.PullRequestHead) { h.State = github.PRStateMerged })
	e.watchFlows()
	e.mustEnd(t, f.ID, agentrun.EndNoPullRequest)
	want := e.mentionAlice() + notReviewedText + "\n\n" +
		`- octo\/web#3: 変更が 1,001 行あり、自動レビューの上限(1,000 行)を超えるため、見ていません` +
		"\n\n必要なら、reviewer を「レビュー」のモードでメンションしてください。"
	if got := e.commentsOf(t, tk, e.reviewer); len(got) != 2 || got[1] != want {
		t.Errorf("comments = %q, want the last %q", got, want)
	}
	e.mustComment(t, tk, e.agent)
}

// 次のエージェントが同じタスクの別の run で動いているか返事を待っている間は立てず、その run に依頼も足さない。終わると
// 1 つだけ立つ。待つ間に閉じた PR は外す。
func TestWatch_WaitsForBusyAgent(t *testing.T) {
	for name, busy := range map[string]func(t *testing.T, e *flowEnv, id agentrun.ID){
		"待機": func(*testing.T, *flowEnv, agentrun.ID) {},
		"実行中": func(t *testing.T, e *flowEnv, id agentrun.ID) {
			e.edit(t, id, func(r agentrun.Run) (agentrun.Run, error) { return r.Start(e.clock.Now()) })
		},
		"確認待ち": func(t *testing.T, e *flowEnv, id agentrun.ID) {
			e.ask(t, id, askQuestion("tu1", "どちらですか?"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
			f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
			f.PRs = append(f.PRs, e.webPR(t, tk, 1))
			id := e.saveFlow(t, f)
			other := e.queueFor(t, tk, e.reviewer)
			busy(t, e, other)
			e.setHead(3, func(h *github.PullRequestHead) { h.State = github.PRStateClosed })
			e.clock.Advance(time.Hour) // 待つ時間に上限は無い
			e.watchFlows()
			e.watchFlows()
			if f := e.mustPhase(t, id, agentrun.PhaseWaitingReview); drop(f, 3) != agentrun.DropClosed {
				t.Errorf("prs = %+v, want #3 closed", f.PRs)
			}
			if n := e.gh.reviewerCalls; n != 0 {
				t.Errorf("reviewer app lookups = %d, want 0 while the agent is busy", n)
			}
			if runs, inputs := e.runCount(t, tk), e.inputCount(t, other); runs != 1 || inputs != 1 {
				t.Errorf("runs = %d, inputs = %d, want 1 each", runs, inputs)
			}

			e.cancelRun(t, other)
			e.watchFlows()
			e.watchFlows()
			r := e.run(t, e.mustPhase(t, id, agentrun.PhaseReviewing).Run)
			if !r.Mode.IsReview() || r.Requester != e.alice.ID || r.AgentID != e.reviewer.ID || r.Flow != id {
				t.Errorf("run = %+v", r)
			}
			if n := e.runCount(t, tk); n != 2 {
				t.Errorf("runs = %d, want 2", n)
			}
		})
	}
}

// 先頭を読めない PR が 1 つでもあれば、次の run を立てずに待つ(先頭が分からないと、修正の run が push したかを決められない)。
func TestWatch_WaitsForHeads(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	web := e.webPR(t, tk, 1)
	f := e.newFlow(tk, agentrun.PhaseWaitingFix, 1)
	f.PRs = append(f.PRs, web)
	id := e.saveFlow(t, f)
	head := e.gh.Heads[3]
	delete(e.gh.Heads, 3)
	e.watchFlows()
	e.mustPhase(t, id, agentrun.PhaseWaitingFix)
	if n := e.runCount(t, tk); n != 0 {
		t.Errorf("runs = %d, want 0", n)
	}
	e.gh.Heads[3] = head
	e.watchFlows()
	if f := e.mustPhase(t, id, agentrun.PhaseFixing); f.PRs[0].HeadSHA != "sha" || f.PRs[1].HeadSHA != "websha" {
		t.Errorf("prs = %+v, want both heads", f.PRs)
	}
}

// run を立てる前に App の登録が消えていたら、いつまでも待たずに、理由を書いて終える。
func TestWatch_AppGoneBeforeRun(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.saveFlow(t, e.newFlow(tk, agentrun.PhaseWaitingReview, 1))
	e.gh.appErr = fmt.Errorf("%w: app", domain.ErrNotFound)
	e.watchFlows()
	e.mustEnd(t, id, agentrun.EndNoPullRequest)
	e.mustComment(t, tk, e.agent, notReviewedText+"\n\n"+`- octo\/app#7: レビュー用の App が入っていないため、見ていません`)
}

// レビューの run を立てる前に、PR のリポジトリからレビュー用の App が外されていたら、その PR を外す。残りが無ければ終える。
// App を読めなければ、立てずに待つ。
func TestWatch_ReviewerAppGoneBeforeReview(t *testing.T) {
	setup := func(t *testing.T) (*flowEnv, task.Task, agentrun.ReviewFlowID) {
		e := newFlowEnv(t)
		e.setReviewer(t, e.reviewer.ID)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
		f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
		f.PRs = append(f.PRs, e.webPR(t, tk, 1))
		return e, tk, e.saveFlow(t, f)
	}
	t.Run("片方", func(t *testing.T) {
		e, _, id := setup(t)
		e.gh.reviewerErr[webRepo] = appgithub.ErrReviewerNotInstalled
		e.watchFlows()
		if f := e.mustPhase(t, id, agentrun.PhaseReviewing); drop(f, 3) != agentrun.DropNoApp || !drop(f, 7).IsNone() {
			t.Errorf("prs = %+v, want only #3 dropped", f.PRs)
		}
	})
	t.Run("すべて", func(t *testing.T) {
		e, tk, id := setup(t)
		e.gh.reviewerErr[webRepo], e.gh.reviewerErr[flowRepo] = appgithub.ErrReviewerNotInstalled, domain.ErrNotFound
		e.watchFlows()
		e.mustEnd(t, id, agentrun.EndNoPullRequest)
		e.mustComment(t, tk, e.agent, notReviewedText+"\n\n"+`- octo\/app#7: レビュー用の App が入っていないため、見ていません`+"\n"+
			`- octo\/web#3: レビュー用の App が入っていないため、見ていません`)
		if n := e.runCount(t, tk); n != 0 {
			t.Errorf("runs = %d, want 0", n)
		}
	})
	t.Run("読めない", func(t *testing.T) {
		e, tk, id := setup(t)
		e.gh.reviewerErr[flowRepo] = fmt.Errorf("read: %w", appgithub.ErrTransient)
		e.watchFlows()
		e.mustPhase(t, id, agentrun.PhaseWaitingReview)
		if n := e.runCount(t, tk); n != 0 {
			t.Errorf("runs = %d, want 0", n)
		}
	})
}

// 次に動かすエージェントが消えた・見られない・設定から外れたら、残ったほうのエージェントが 1 件書いて終える。どちらも
// 書けなければ、書かずに終える。
func TestWatch_AgentGone(t *testing.T) {
	ctx := context.Background()
	remove := func(t *testing.T, e *flowEnv, a agent.Agent) {
		if err := e.agentRepo.Delete(ctx, e.ws, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	tests := map[string]struct {
		gone   func(t *testing.T, e *flowEnv, tk task.Task)
		phase  agentrun.FlowPhase
		manual bool
		silent bool
		noCall bool
	}{
		"レビュー役を消した": {phase: agentrun.PhaseWaitingCI, noCall: true, gone: func(t *testing.T, e *flowEnv, _ task.Task) {
			remove(t, e, e.reviewer)
			if err := e.runs.ClearReviewer(ctx, e.ws, e.reviewer.ID); err != nil {
				t.Fatal(err)
			}
		}},
		"人が頼んだ流れのレビュー役を消した": {phase: agentrun.PhaseWaitingReview, manual: true, gone: func(t *testing.T, e *flowEnv, _ task.Task) {
			remove(t, e, e.reviewer)
		}},
		"設定をなしにした": {phase: agentrun.PhaseWaitingCI, noCall: true, gone: func(t *testing.T, e *flowEnv, _ task.Task) {
			e.setReviewer(t, agent.ID{})
		}},
		"run を立てる前に設定を別のエージェントにした": {phase: agentrun.PhaseWaitingReview, noCall: true, gone: func(t *testing.T, e *flowEnv, _ task.Task) {
			e.setReviewer(t, e.newAgent(t, "other").ID)
		}},
		// 直しても確かめるエージェントが居ないので、修正の run は立てない。
		"修正を待つ間に設定をなしにした": {phase: agentrun.PhaseWaitingFix, noCall: true, gone: func(t *testing.T, e *flowEnv, _ task.Task) {
			e.setReviewer(t, agent.ID{})
		}},
		"レビュー役がプロジェクトから外れた": {phase: agentrun.PhaseWaitingCI, gone: func(t *testing.T, e *flowEnv, tk task.Task) {
			e.leave(t, tk, e.reviewer)
		}},
		"両方消した": {phase: agentrun.PhaseWaitingReview, silent: true, gone: func(t *testing.T, e *flowEnv, _ task.Task) {
			remove(t, e, e.reviewer)
			remove(t, e, e.agent)
		}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			e.setReviewer(t, e.reviewer.ID)
			tk := e.privateTask(t)
			e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
			f := e.newFlow(tk, tt.phase, 1)
			f.Manual = tt.manual
			id := e.saveFlow(t, f)
			tt.gone(t, e, tk)
			e.watchFlows()
			e.mustEnd(t, id, agentrun.EndAgentGone)
			e.watchFlows()
			if n := e.gh.Calls + e.gh.appCalls; tt.noCall && n != 0 {
				t.Errorf("github calls = %d, want 0", n)
			}
			if tt.silent {
				e.mustComment(t, tk, e.agent)
			} else {
				e.mustComment(t, tk, e.agent, agentGoneText)
			}
			e.mustComment(t, tk, e.reviewer)
		})
	}

	// 実装役が外れたら、最後に動いたレビュー役が書く。
	t.Run("実装役がプロジェクトから外れた", func(t *testing.T) {
		e := newFlowEnv(t)
		e.setReviewer(t, e.reviewer.ID)
		tk := e.privateTask(t)
		e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
		f := e.waitingFix(t, tk)
		e.leave(t, tk, e.agent)
		e.watchFlows()
		e.mustEnd(t, f.ID, agentrun.EndAgentGone)
		got := e.commentsOf(t, tk, e.reviewer)
		if want := e.mentionAlice() + agentGoneText; len(got) != 2 || got[1] != want {
			t.Errorf("comments = %q, want the last %q", got, want)
		}
		e.mustComment(t, tk, e.agent)
	})

	// 大きすぎて外した PR があれば、外した PR とレビューの頼み方も書く。レビュー役がもう居なければ、頼み方は書かない。
	for name, reviewerLeft := range map[string]bool{"外した PR も書く": true, "消えたレビュー役への頼み方は書かない": false} {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			tk := e.privateTask(t)
			f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
			f.PRs = append(f.PRs, agentrun.FlowPR{RepositoryID: webRepo, FullName: webName, Number: 3, Lines: 1001, Drop: agentrun.DropTooLarge})
			id := e.saveFlow(t, f)
			want := agentGoneText + "\n\n" + `- octo\/web#3: 変更が 1,001 行あり、自動レビューの上限(1,000 行)を超えるため、見ていません`
			if reviewerLeft {
				want += "\n\n必要なら、reviewer を「レビュー」のモードでメンションしてください。"
			} else {
				remove(t, e, e.reviewer)
			}
			e.watchFlows()
			e.mustEnd(t, id, agentrun.EndAgentGone)
			e.mustComment(t, tk, e.agent, want)
		})
	}
}

// privateTask は alice と実装役とレビュー役が参加する、非公開プロジェクトのタスクを作る。
func (e *flowEnv) privateTask(t *testing.T) task.Task {
	t.Helper()
	tk := e.newTask(t, "PRV", project.VisibilityPrivate)
	e.addParticipants(t, tk)
	x := project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(e.reviewer.ID)}
	if _, err := e.projects.AddParticipant(context.Background(), e.owner.ID, e.ws, tk.ProjectID, x); err != nil {
		t.Fatal(err)
	}
	return tk
}

// leave はエージェント a を tk のプロジェクトの参加者から外す。
func (e *flowEnv) leave(t *testing.T, tk task.Task, a agent.Agent) {
	t.Helper()
	x := project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(a.ID)}
	if err := e.projects.RemoveParticipant(context.Background(), e.owner.ID, e.ws, tk.ProjectID, x); err != nil {
		t.Fatal(err)
	}
}

// 流れの中の run が完了以外で終わったら、流れも終える。run が理由を書いていれば重ねて書かず、人の中止では書かない。
func TestWatch_RunEnded(t *testing.T) {
	ctx := context.Background()
	tests := map[string]struct {
		run    func(t *testing.T, e *flowEnv, id agentrun.ID)
		reason agentrun.EndReason
		end    agentrun.FlowEnd
		// reviewer と coder は、それぞれのコメントの数。
		reviewer, coder int
	}{
		"トークンの上限": {reason: agentrun.ReasonTokenLimit, end: agentrun.EndRunEnded, reviewer: 1, run: func(t *testing.T, e *flowEnv, id agentrun.ID) {
			big := toolUse(1, readTask("tu1"))
			big.Usage = agentrun.Usage{Input: 3_000_000}
			if err := e.executor(&fakeProvider{script: []scripted{{reply: big}}}, e.tools).Run(ctx, id); err != nil {
				t.Fatal(err)
			}
		}},
		"依頼者が編集できなくなった": {reason: agentrun.ReasonRequesterLostAccess, end: agentrun.EndRunEnded, reviewer: 1, run: func(t *testing.T, e *flowEnv, id agentrun.ID) {
			e.demote(t)
			if err := e.executor(&fakeProvider{}, e.tools).Run(ctx, id); err != nil {
				t.Fatal(err)
			}
		}},
		"人の中止": {reason: agentrun.ReasonCanceledByUser, end: agentrun.EndCanceledByUser, run: func(t *testing.T, e *flowEnv, id agentrun.ID) {
			e.cancelRun(t, id)
		}},
		"エージェントの削除": {reason: agentrun.ReasonAgentDeleted, end: agentrun.EndRunEnded, coder: 1, run: func(t *testing.T, e *flowEnv, id agentrun.ID) {
			if err := e.agentRepo.Delete(ctx, e.ws, e.reviewer.ID); err != nil {
				t.Fatal(err)
			}
			err := e.tx.InTx(ctx, func(ctx context.Context) error {
				_, err := e.runs.CancelActiveForAgent(ctx, e.ws, e.reviewer.ID, e.clock.Now())
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		}},
		"エージェントがタスクを見られない": {reason: agentrun.ReasonTaskUnavailable, end: agentrun.EndRunEnded, coder: 1, run: func(t *testing.T, e *flowEnv, id agentrun.ID) {
			e.leave(t, task.Task{ProjectID: e.run(t, id).ProjectID}, e.reviewer)
			if err := e.executor(&fakeProvider{}, e.tools).Run(ctx, id); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			tk := e.privateTask(t)
			run, f := e.flowRun(t, tk, e.newFlow(tk, agentrun.PhaseWaitingReview, 1), nil)
			e.watchFlows()
			e.mustPhase(t, f.ID, agentrun.PhaseReviewing) // run が終わるまでは何もしない
			tt.run(t, e, run)
			if r := e.run(t, run); r.EndReason != tt.reason {
				t.Fatalf("run = %+v, want %s", r, tt.reason)
			}
			e.watchFlows()
			if f := e.mustEnd(t, f.ID, tt.end); f.LastRun != run {
				t.Errorf("flow = %+v, want the last run %s", f, run)
			}
			e.watchFlows()
			if got := e.commentsOf(t, tk, e.reviewer); len(got) != tt.reviewer {
				t.Errorf("reviewer comments = %q, want %d", got, tt.reviewer)
			}
			if tt.coder == 0 {
				e.mustComment(t, tk, e.agent)
			} else {
				e.mustComment(t, tk, e.agent, agentGoneText)
			}
			if e.gh.Calls+e.gh.appCalls != 0 {
				t.Errorf("github calls = %d, want 0 while a run is working", e.gh.Calls+e.gh.appCalls)
			}
		})
	}
}

// failedWebPR は CI の失敗で流れから外した PR、failedWebList はそれを伝える文。
var failedWebPR = agentrun.FlowPR{RepositoryID: webRepo, FullName: webName, Number: 3, Drop: agentrun.DropCIFailed}

const failedWebList = "\n\n" + `- octo\/web#3: CI が失敗したため、見ていません`

// 流れの中の run が完了以外で終わるときは、どの理由でも、run の終わりのコメント 1 件に外した PR も書く。見回りは重ねて書かない。
func TestEnd_FailedRunListsDroppedPRs(t *testing.T) {
	ctx := context.Background()
	stop := func(s appagentrun.Stop, category string) appagentrun.Reply {
		r := endTurn(1, "")
		r.Stop, r.RefusalCategory = s, category
		return r
	}
	use := func(u agentrun.Usage) appagentrun.Reply {
		r := toolUse(1, readTask("tu1"))
		r.Usage = u
		return r
	}
	tests := map[string]struct {
		fix    bool
		setup  func(t *testing.T, e *flowEnv, id agentrun.ID) // run を進める前
		script func(t *testing.T, e *flowEnv, id agentrun.ID) scripted
		reason agentrun.EndReason
	}{
		"トークンの上限": {reason: agentrun.ReasonTokenLimit, script: func(*testing.T, *flowEnv, agentrun.ID) scripted {
			return scripted{reply: use(agentrun.Usage{Input: 3_000_000})}
		}},
		"修正の run のトークンの上限": {fix: true, reason: agentrun.ReasonTokenLimit, script: func(*testing.T, *flowEnv, agentrun.ID) scripted {
			return scripted{reply: use(agentrun.Usage{Input: 3_000_000})}
		}},
		"時間の上限": {reason: agentrun.ReasonTimeLimit, script: func(_ *testing.T, e *flowEnv, _ agentrun.ID) scripted {
			return scripted{reply: use(replyUsage), before: func() { e.clock.Advance(2 * time.Hour) }}
		}},
		"CI を待つ間の時間の上限": {fix: true, reason: agentrun.ReasonTimeLimit, setup: func(t *testing.T, e *flowEnv, id agentrun.ID) {
			e.edit(t, id, func(r agentrun.Run) (agentrun.Run, error) {
				r, err := r.Start(e.clock.Now())
				if err != nil {
					return r, err
				}
				return r.WaitForCI(agentrun.CIWait{RepositoryID: flowRepo, FullName: flowName, SHA: "sha", Since: e.clock.Now()})
			})
			e.clock.Advance(2 * time.Hour)
			e.watchCI()
		}},
		"予算切れ": {reason: agentrun.ReasonBudgetExhausted, setup: func(t *testing.T, e *flowEnv, _ agentrun.ID) {
			e.setBudget(t, 1_000_000, 950_000)
		}},
		"始める前に依頼者が編集できなくなった": {reason: agentrun.ReasonRequesterLostAccess, setup: func(t *testing.T, e *flowEnv, _ agentrun.ID) { e.demote(t) }},
		"途中で依頼者が編集できなくなった": {reason: agentrun.ReasonRequesterLostAccess, script: func(t *testing.T, e *flowEnv, _ agentrun.ID) scripted {
			return scripted{reply: use(replyUsage), before: func() { e.demote(t) }}
		}},
		"応答を断られた": {reason: agentrun.ReasonRefusal, script: func(*testing.T, *flowEnv, agentrun.ID) scripted {
			return scripted{reply: stop(appagentrun.StopRefusal, "cyber")}
		}},
		"本文の上限を超える文": {reason: agentrun.ReasonRefusal, script: func(*testing.T, *flowEnv, agentrun.ID) scripted {
			return scripted{reply: stop(appagentrun.StopRefusal, strings.Repeat("長", comment.MaxBodyLength))}
		}},
		"応答が長すぎた": {reason: agentrun.ReasonMaxTokens, script: func(*testing.T, *flowEnv, agentrun.ID) scripted {
			return scripted{reply: stop(appagentrun.StopMaxTokens, "")}
		}},
		"認証の失敗": {reason: agentrun.ReasonAuthFailed, script: func(*testing.T, *flowEnv, agentrun.ID) scripted {
			return scripted{err: appagentrun.ErrUnauthorized}
		}},
		"API の失敗": {reason: agentrun.ReasonProviderError, script: func(*testing.T, *flowEnv, agentrun.ID) scripted {
			return scripted{err: appagentrun.ErrRejected}
		}},
		"作業場所の消失": {reason: agentrun.ReasonSandboxLost, script: func(t *testing.T, e *flowEnv, id agentrun.ID) scripted {
			return scripted{reply: use(replyUsage), before: func() {
				if err := e.gdb.Table("agent_runs").Where("id = ?", uuid.UUID(id)).Update("sandbox_losses", 2).Error; err != nil {
					t.Error(err)
				}
			}}
		}},
		"panic": {reason: agentrun.ReasonInternalError, script: func(*testing.T, *flowEnv, agentrun.ID) scripted {
			return scripted{before: func() { panic("boom") }}
		}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			phase, writer := agentrun.PhaseWaitingReview, e.reviewer
			if tt.fix {
				phase, writer = agentrun.PhaseWaitingFix, e.agent
			}
			f := e.newFlow(tk, phase, 1)
			f.PRs = append(f.PRs, failedWebPR)
			id, f := e.flowRun(t, tk, f, map[int64]string{flowRepo: "sha"})
			if tt.setup != nil {
				tt.setup(t, e, id)
			}
			p := &fakeProvider{}
			if tt.script != nil {
				p.script = []scripted{tt.script(t, e, id)}
			}
			if err := e.executor(p, e.tools).Run(ctx, id); err != nil {
				t.Fatal(err)
			}
			if r := e.run(t, id); r.EndReason != tt.reason {
				t.Fatalf("run = %+v, want %s", r, tt.reason)
			}
			e.watchFlows()
			e.mustEnd(t, f.ID, agentrun.EndRunEnded)
			got := append(e.agentComments(t, tk), e.commentsOf(t, tk, e.reviewer)...)
			if len(got) != 1 || len(e.commentsOf(t, tk, writer)) != 1 {
				t.Fatalf("comments = %q, want 1 by %s", got, writer.Name)
			}
			if !strings.HasPrefix(got[0], e.mentionAlice()) || !strings.HasSuffix(got[0], failedWebList) || utf8.RuneCountInString(got[0]) > comment.MaxBodyLength {
				t.Errorf("comment = %q, want the reason and the suffix %q", got[0], failedWebList)
			}
			e.onlyAlice(t, got[0])
		})
	}
}

// 流れが先に終わっていた run の文は変えない。流れを読めなくても、run は今までの文で終える。
func TestEnd_FailedRunWithoutFlow(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, e *flowEnv, id agentrun.ReviewFlowID){
		"流れが終わっていた": func(t *testing.T, e *flowEnv, id agentrun.ReviewFlowID) { e.supersede(t, id) },
		"流れを読めない": func(t *testing.T, e *flowEnv, id agentrun.ReviewFlowID) {
			if err := e.gdb.Table("agent_review_flows").Where("id = ?", uuid.UUID(id)).Update("phase", "broken").Error; err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFlowEnv(t)
			tk := e.newTask(t, "TM", project.VisibilityPublic)
			f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
			f.PRs = append(f.PRs, failedWebPR)
			id, f := e.flowRun(t, tk, f, nil)
			p := &fakeProvider{script: []scripted{{err: appagentrun.ErrUnauthorized, before: func() { change(t, e, f.ID) }}}}
			if err := e.executor(p, e.tools).Run(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if r := e.run(t, id); r.EndReason != agentrun.ReasonAuthFailed {
				t.Errorf("run = %+v, want auth_failed", r)
			}
			e.mustComment(t, tk, e.reviewer, "Anthropic への認証に失敗したため、作業できませんでした。relaydesk の運用者に、Workload Identity Federation の設定を確かめるよう頼んでください。")
		})
	}
}

// approveFixProposal は、修正の run に子タスクへの分割を提案させて、人に承認させる。流れは fixing のまま残る。
func (e *flowEnv) approveFixProposal(t *testing.T, tk task.Task, extra ...agentrun.FlowPR) agentrun.ReviewFlowID {
	t.Helper()
	f := e.newFlow(tk, agentrun.PhaseWaitingFix, 1)
	f.PRs = append(f.PRs, extra...)
	run, f := e.flowRun(t, tk, f, map[int64]string{flowRepo: "sha"})
	proposal := e.ask(t, run, proposeSubtasks("tu1", "分けます。", threeSubtasks()...))
	svc := appagentrun.NewService(appagentrun.ServiceDeps{
		Repo: e.runs, Scopes: e.workspaces, Projects: e.projects, Tasks: db.NewTaskRepository(e.gdb),
		Subtasks: e.replyTasks, Comments: e.replyComments, Tx: e.tx, Events: &apptest.Recorder{}, Now: time.Now,
	})
	if err := svc.ApproveProposal(context.Background(), e.alice.ID, e.ws, run, proposal); err != nil {
		t.Fatal(err)
	}
	e.mustCompleted(t, run)
	e.mustPhase(t, f.ID, agentrun.PhaseFixing)
	return f.ID
}

// 修正の run が子タスクへの分割の承認で完了したら、そのことと外した PR を書いて流れを終える。承認のコメントがもう依頼者を
// メンションしているので、メンションも通知もしない。
func TestWatch_FixSplitIntoSubtasks(t *testing.T) {
	e := newFlowEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	e.subscribe(t, tk)
	id := e.approveFixProposal(t, tk, failedWebPR)
	notified := e.notified(t, "")
	e.watchFlows()
	e.mustEnd(t, id, agentrun.EndRunEnded)
	e.watchFlows()
	got := e.agentComments(t, tk) // 提案・承認・流れの終わり
	if want := splitText + failedWebList; len(got) != 3 || got[2] != want {
		t.Errorf("comments = %q, want the last %q", got, want)
	}
	if n := e.notified(t, ""); n != notified {
		t.Errorf("notifications = %d, want %d as before", n, notified)
	}
	e.mustComment(t, tk, e.reviewer)
}

// 見回りが流れを読んでから書くまでの間に、人の中止などで流れが変わっていたら、run もコメントも残さない。
func TestWatch_FlowChangedMeanwhile(t *testing.T) {
	t.Run("run を立てる前", func(t *testing.T) {
		e := newFlowEnv(t)
		e.setReviewer(t, e.reviewer.ID)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
		id := e.saveFlow(t, e.newFlow(tk, agentrun.PhaseWaitingReview, 1))
		e.gh.OnCall = func() { e.supersede(t, id) }
		e.watchFlows()
		e.mustEnd(t, id, agentrun.EndSuperseded)
		if n := e.runCount(t, tk); n != 0 {
			t.Errorf("runs = %d, want 0", n)
		}
	})
	t.Run("終わりを書く前", func(t *testing.T) {
		e := newFlowEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		id := e.approveFixProposal(t, tk)
		before := len(e.agentComments(t, tk))
		e.poster = changingPoster{Service: e.comments, change: func() { e.supersede(t, id) }}
		e.watchFlows()
		e.mustEnd(t, id, agentrun.EndSuperseded)
		if got := e.agentComments(t, tk); len(got) != before {
			t.Errorf("comments = %q, want the rolled back one gone", got)
		}
	})
}

// 移したタスクでは移った先のプロジェクトで次の run が立ち、エージェントが見られなければ終える。消したタスクの流れは残さない。
func TestWatch_TaskMovedOrDeleted(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*flowEnv, task.Task, agentrun.ReviewFlowID) {
		e := newFlowEnv(t)
		e.setReviewer(t, e.reviewer.ID)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
		f := e.newFlow(tk, agentrun.PhaseWaitingReview, 1)
		f.Requester = e.owner.ID // 移した先が private でも書ける人にし、エージェントが見られないことだけを確かめる
		return e, tk, e.saveFlow(t, f)
	}
	for _, vis := range []project.Visibility{project.VisibilityPublic, project.VisibilityPrivate} {
		t.Run("移した先が "+string(vis), func(t *testing.T) {
			e, tk, id := setup(t)
			dest := e.newTask(t, "DST", vis)
			if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, tk.ID, dest.ProjectID); err != nil {
				t.Fatal(err)
			}
			e.watchFlows()
			if vis == project.VisibilityPrivate {
				e.mustEnd(t, id, agentrun.EndAgentGone)
				return
			}
			if r := e.run(t, e.mustPhase(t, id, agentrun.PhaseReviewing).Run); r.ProjectID != dest.ProjectID {
				t.Errorf("project = %v, want %v", r.ProjectID, dest.ProjectID)
			}
		})
	}
	remove := func(t *testing.T, e *flowEnv, tk task.Task) {
		if err := e.tasks.Delete(ctx, e.owner.ID, e.ws, tk.ID); err != nil {
			t.Fatal(err)
		}
	}
	gone := func(t *testing.T, e *flowEnv, id agentrun.ReviewFlowID) {
		t.Helper()
		e.mustEnd(t, id, agentrun.EndTaskGone)
		if fs, err := e.runs.ActiveFlows(ctx); err != nil || len(fs) != 0 {
			t.Errorf("active flows = %+v, %v, want none", fs, err)
		}
	}
	t.Run("待つ間に消した", func(t *testing.T) {
		e, tk, id := setup(t)
		remove(t, e, tk)
		e.watchFlows()
		gone(t, e, id)
	})
	t.Run("run の間に消した", func(t *testing.T) {
		e := newFlowEnv(t)
		tk := e.newTask(t, "TM", project.VisibilityPublic)
		run, f := e.flowRun(t, tk, e.newFlow(tk, agentrun.PhaseWaitingReview, 1), nil)
		remove(t, e, tk)
		if err := e.executor(&fakeProvider{}, e.tools).Run(ctx, run); err != nil {
			t.Fatal(err)
		}
		e.watchFlows()
		gone(t, e, f.ID)
	})
}

// レビュー役が「なし」なら、PR を出しても流れはできず、見回りも GitHub を 1 度も呼ばない。
func TestWatch_NoReviewerSetting(t *testing.T) {
	e := newFlowEnv(t)
	tk := e.newTask(t, "TM", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	e.finish(t, id, "PR を出しました", func() {
		e.opened(t, id, flowRepo, flowName, 7)
		e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	})
	e.watchFlows()
	if n := e.gh.Calls + e.gh.appCalls; n != 0 || len(e.flows(t, tk)) != 0 {
		t.Errorf("github calls = %d, flows = %+v, want none", n, e.flows(t, tk))
	}
	e.mustComment(t, tk, e.agent, "PR を出しました")
}

// 1 つ目の流れの処理が panic しても 2 つ目は進み、1 つ目は次の回にやり直す。
func TestWatch_PanicIsolated(t *testing.T) {
	logs := captureLogs(t)
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	e.ci("sha", github.CheckSuccess)
	var ids []agentrun.ReviewFlowID
	for i, key := range []string{"TA", "TB"} {
		tk := e.newTask(t, key, project.VisibilityPublic)
		e.link(t, tk, flowRepo, flowName, 7+i, "tm", github.PRStateOpen, nil)
		f := e.newFlow(tk, agentrun.PhaseWaitingCI, 1)
		f.PRs[0].Number = 7 + i
		ids = append(ids, e.saveFlow(t, f))
	}
	calls := 0
	e.gh.OnCall = func() {
		if calls++; calls == 1 {
			panic(errors.New("boom"))
		}
	}
	e.watchFlows()
	e.mustPhase(t, ids[0], agentrun.PhaseWaitingCI)
	e.mustPhase(t, ids[1], agentrun.PhaseWaitingReview)
	if got := logs.String(); !strings.Contains(got, "boom") || !strings.Contains(got, ids[0].String()) {
		t.Errorf("logs = %q, want the panic with the flow", got)
	}
	e.watchFlows()
	e.mustPhase(t, ids[0], agentrun.PhaseWaitingReview)
}

// flowSignals は今までに出した、タスク tk の run の変化の合図の run の ID を、出した順に返す。
func (e *flowEnv) flowSignals(tk task.Task) []agentrun.ID {
	var out []agentrun.ID
	for _, ev := range e.events.Events() {
		if rc, ok := ev.(app.AgentRunChanged); ok && rc.TaskID == tk.ID {
			if rc.WorkspaceID != e.ws || rc.ProjectID != tk.ProjectID {
				panic("signal for another workspace or project")
			}
			out = append(out, rc.RunID)
		}
	}
	return out
}

// 見回りが流れだけを変えたとき(CI の決着・PR を外した・コメント無しの終わり)は、run の変化と同じ合図を、流れの Trigger の run
// に添えて 1 つ出す。何も変えない回(CI をまだ待つ)には出さない。終わった流れは見回らないので、もう出さない。
func TestWatch_ReviewFlowSignals(t *testing.T) {
	e := newFlowEnv(t)
	e.setReviewer(t, e.reviewer.ID)
	tk := e.newTask(t, "SIG", project.VisibilityPublic)
	e.link(t, tk, flowRepo, flowName, 7, "tm-7", github.PRStateOpen, nil)
	f := e.newFlow(tk, agentrun.PhaseWaitingCI, 1)
	id := e.saveFlow(t, f)

	// CI をまだ待つ回は、何も変わらないので出さない。
	e.ci("sha", github.CheckPending)
	e.clock.Advance(time.Minute)
	e.watchFlows()
	e.mustPhase(t, id, agentrun.PhaseWaitingCI)
	if got := e.flowSignals(tk); len(got) != 0 {
		t.Fatalf("signals while waiting = %v, want none", got)
	}

	// CI が通って waiting_review へ進む。
	e.ci("sha", github.CheckSuccess)
	e.watchFlows()
	e.mustPhase(t, id, agentrun.PhaseWaitingReview)
	if got := e.flowSignals(tk); len(got) != 1 || got[0] != f.Trigger {
		t.Fatalf("signals after CI passed = %v, want one for %v", got, f.Trigger)
	}

	// PR が閉じてコメント無しで終わる(外した PR の理由も伝えない)。
	e.setHead(7, func(h *github.PullRequestHead) { h.State = github.PRStateMerged })
	e.watchFlows()
	e.mustEnd(t, id, agentrun.EndNoPullRequest)
	if got := e.flowSignals(tk); len(got) != 2 || got[1] != f.Trigger {
		t.Fatalf("signals after silent end = %v, want two", got)
	}
	e.watchFlows()
	if got := e.flowSignals(tk); len(got) != 2 {
		t.Errorf("signals after another watch = %v, want still two", got)
	}

	// PR を外して(CI の失敗)、コメント付きで終わるときも出す。
	tk2 := e.newTask(t, "SIG2", project.VisibilityPublic)
	e.link(t, tk2, flowRepo, flowName, 8, "tm-8", github.PRStateOpen, nil)
	f2 := e.newFlow(tk2, agentrun.PhaseWaitingCI, 1)
	f2.PRs[0].Number = 8
	id2 := e.saveFlow(t, f2)
	e.ci("sha", github.CheckFailure)
	e.watchFlows()
	e.mustEnd(t, id2, agentrun.EndNoPullRequest)
	if got := e.flowSignals(tk2); len(got) != 1 || got[0] != f2.Trigger {
		t.Errorf("signals after dropped end = %v, want one for %v", got, f2.Trigger)
	}
}
