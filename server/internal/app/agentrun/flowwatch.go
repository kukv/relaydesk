package appagentrun

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

const (
	// agentGoneText は次に動かすエージェントが居なくなったか、動いていたエージェントが消えて、流れを止めたことの文。
	agentGoneText = "次に動かすエージェントが消えたか、このタスクを見られないか、設定から外れたため、レビューの流れを止めました。"
	// splitFixText は修正の run が提案の承認(Service.ApproveProposal)で完了し、流れが続かないことの文。
	splitFixText = "修正の run が子タスクへの分割で終わったため、レビューの流れを止めました。"
)

// WatchFlows は終わっていないレビューの流れを、作成順に 1 つずつ 1 段だけ進める。agent の run のリーダーが 30 秒ごとに呼ぶ。
// CI を待ち、次のエージェントの run を立て、run が完了以外で終わった流れを終える(run の完了は end が進める)。何をするかは
// 記録と GitHub の値だけで決め、Executor には何も覚えない。GitHub はトランザクションの外で読み、書くときは流れを押さえて、
// 読んだときから変わっていないことを確かめる(変わっていれば何も書かず、次の回に見直す)。1 つの流れの失敗や panic はログだけに
// して次の流れへ進み、その流れは次の回にやり直す。
func (e *Executor) WatchFlows(ctx context.Context) {
	flows, err := e.repo.ActiveFlows(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("agent run: list active review flows failed", "error", err.Error())
		}
		return
	}
	for _, f := range flows {
		if ctx.Err() != nil {
			return
		}
		if err := e.watchFlow(ctx, f); err != nil && !errors.Is(err, errFlowChanged) && ctx.Err() == nil {
			slog.Error("agent run: review flow watch failed", "flow", f.ID.String(), "error", err.Error())
		}
	}
}

// watchFlow は流れ f を 1 回見回る。待っている流れは、タスク(消されたか・移されたか)と依頼者と
// 次のエージェントを DB で確かめてから GitHub を読む。
func (e *Executor) watchFlow(ctx context.Context, f agentrun.ReviewFlow) (err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("agent run: review flow watch panicked", "flow", f.ID.String(), "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			err = nil
		}
	}()
	if !f.Phase.IsWaiting() {
		return e.watchFlowRun(ctx, f)
	}
	pid, gone, err := e.taskProject(ctx, f)
	if err != nil {
		return err
	}
	if gone {
		return e.stopFlow(ctx, f, agentrun.EndTaskGone, flowNote{})
	}
	trigger, err := e.flowTrigger(ctx, f)
	if err != nil {
		return err
	}
	if trigger.LeftProject(pid) {
		// 立てた run は紐づいた PR のリポジトリを扱えるので、元のプロジェクトから外された依頼者の代わりに続けない。
		return e.stopMovedFlow(ctx, f)
	}
	settings, err := e.repo.Settings(ctx, f.WorkspaceID)
	if err != nil {
		return err
	}
	if f.ReviewerReplaced(settings.Reviewer) {
		return e.stopFlow(ctx, f, agentrun.EndAgentGone, flowNote{text: agentGoneText})
	}
	ok, err := e.requesterCanWrite(ctx, trigger)
	if err != nil {
		return err
	}
	if !ok {
		// 立てても始めずに終わる run を立てない。文は、その run が終わるときと同じ。
		text := endComments[agentrun.ReasonRequesterLostAccess](trigger, endInfo{midRun: true})
		return e.stopFlow(ctx, f, agentrun.EndRequesterLostAccess, flowNote{text: text})
	}
	if f.Phase.IsWaitingCI() {
		err = e.watchFlowCI(ctx, f, settings.MaxReviewLines)
	} else {
		err = e.startFlowRun(ctx, f, settings.RunTokenLimit)
	}
	if errors.Is(err, errNextAgentGone) {
		return e.stopFlow(ctx, f, agentrun.EndAgentGone, flowNote{text: agentGoneText})
	}
	return err
}

// errNextAgentGone は、流れの次のエージェントが消えたか、タスクを見られないこと。
var errNextAgentGone = errors.New("agent run: next agent of the review flow is gone")

// stopMovedFlow は、タスクが別のプロジェクトへ移された流れ f を終える。文は、流れの中の run が同じ理由で終わるときと同じ。
func (e *Executor) stopMovedFlow(ctx context.Context, f agentrun.ReviewFlow) error {
	text := endComments[agentrun.ReasonTaskMoved](agentrun.Run{}, endInfo{midRun: true})
	return e.stopFlow(ctx, f, agentrun.EndTaskMoved, flowNote{text: text, withoutPRs: true})
}

// endWithoutPullRequest は、見る PR が残らなかった流れ seen を ended にする。GitHub を読む間にタスクが移されていれば、外した PR の
// リポジトリの名前を移した先に書かないよう、移された流れとして終える。
func (e *Executor) endWithoutPullRequest(ctx context.Context, seen, ended agentrun.ReviewFlow) error {
	pid, gone, err := e.taskProject(ctx, seen)
	if err != nil {
		return err
	}
	trigger, err := e.flowTrigger(ctx, seen)
	if err != nil {
		return err
	}
	if !gone && trigger.LeftProject(pid) {
		return e.stopMovedFlow(ctx, seen)
	}
	return e.endFlow(ctx, seen, ended, flowNote{text: noPullRequestText(ended)})
}

// taskProject は流れ f のタスクの今のプロジェクトを返す。タスクが消されていれば gone が真。
func (e *Executor) taskProject(ctx context.Context, f agentrun.ReviewFlow) (pid project.ID, gone bool, err error) {
	pid, err = e.taskProjects.CurrentProject(ctx, f.WorkspaceID, f.TaskID)
	if errors.Is(err, domain.ErrNotFound) {
		return project.ID{}, true, nil
	}
	return pid, false, err
}

// watchFlowRun は、流れ f の今の run が終わっているのに流れが進んでいなければ、流れを終える。
func (e *Executor) watchFlowRun(ctx context.Context, f agentrun.ReviewFlow) error {
	r, err := e.repo.Find(ctx, f.Run)
	if err != nil {
		return err
	}
	if r.State.IsActive() {
		return nil
	}
	if r.EndReason.IsCanceledByUser() {
		return e.stopFlow(ctx, f, agentrun.EndCanceledByUser, flowNote{})
	}
	pid, gone, err := e.taskProject(ctx, f)
	if err != nil {
		return err
	}
	trigger, err := e.flowTrigger(ctx, f)
	if err != nil {
		return err
	}
	moved := trigger.LeftProject(pid)
	switch {
	case gone:
		return e.stopFlow(ctx, f, agentrun.EndTaskGone, flowNote{})
	case r.State.IsCompleted():
		// end は完了と同じトランザクションで流れも進めるので、ここに来るのは end を通らない提案の承認だけ(f が古くて、もう
		// 進んでいたなら、流れを押さえたときに分かって何も書かない)。承認のコメントがもう依頼者をメンションしている。
		return e.stopFlow(ctx, f, agentrun.EndRunEnded, flowNote{text: splitFixText, quiet: true, withoutPRs: moved})
	case r.EndReason.Comments():
		return e.stopFlow(ctx, f, agentrun.EndRunEnded, flowNote{}) // run の終わりのコメントで、外した PR も含めてもう依頼者に伝えた。
	case moved:
		return e.stopMovedFlow(ctx, f)
	}
	return e.stopFlow(ctx, f, agentrun.EndRunEnded, flowNote{text: agentGoneText})
}

// watchFlowCI は CI を待つ流れ f の残っている PR をそれぞれ GitHub で読み、見られないものを外す。全部が決まれば次の段階へ
// 進め、残りが無ければ終える。limit は変更の行数の上限。PR や CI を読めないときは、原因をログに残して待っているものとして
// 決める(30 分で ci_timeout。WatchCI と同じ)。
func (e *Executor) watchFlowCI(ctx context.Context, f agentrun.ReviewFlow, limit agentrun.MaxReviewLines) error {
	reviewer, _ := f.Next()
	views, err := e.tasks.PullRequestsAsAgent(ctx, flowActor(f, reviewer), f.TaskID)
	if errors.Is(err, domain.ErrNotFound) {
		return errNextAgentGone
	}
	if err != nil {
		return err
	}
	now := e.now()
	api, apiErr := e.flowAPI(ctx, f)
	next, waiting := f, false
	for _, p := range f.Open() {
		pr := flowPRState{lines: p.Lines, ci: github.CIPending}
		err := apiErr
		if err == nil {
			err = e.readFlowPR(ctx, api, f, p, limit, &pr)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch {
		case errors.Is(err, errNoReviewerApp):
			pr.drop = agentrun.DropNoApp
		case err != nil:
			logFlowPR(f, p, err)
		}
		next = next.WithLines(p.RepositoryID, p.Number, pr.lines)
		why, done := pr.drop, true
		if why.IsNone() {
			linked := slices.ContainsFunc(views, func(v appgithub.PullRequestView) bool {
				return int64(v.PullRequest.Repository) == p.RepositoryID && v.PullRequest.Number == p.Number
			})
			why, done = f.DecideCI(pr.ci, linked, now)
			if done && why.IsNone() {
				// App の確かめは GitHub を何度も呼ぶので、CI が決まってからにする。読めなければ、まだ決まっていないものとする。
				ok, err := e.reviewerAvailable(ctx, f, p)
				switch {
				case ctx.Err() != nil:
					return ctx.Err()
				case err != nil:
					logFlowPR(f, p, err)
					why, done = f.DecideCI(github.CIPending, linked, now)
				case !ok:
					why = agentrun.DropNoApp
				}
			}
		}
		if !why.IsNone() {
			next = next.DropPR(p.RepositoryID, p.Number, why)
		}
		waiting = waiting || !done
	}
	if !waiting {
		next = next.CIReady()
	}
	if next.Phase.IsEnded() {
		return e.endWithoutPullRequest(ctx, f, next)
	}
	return e.saveFlow(ctx, f, next)
}

// saveFlow は、流れ seen から変わっていれば、続く流れ next を保存する。
func (e *Executor) saveFlow(ctx context.Context, seen, next agentrun.ReviewFlow) error {
	if reflect.DeepEqual(next, seen) {
		return nil
	}
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		if err := e.replaceFlow(ctx, seen, next); err != nil {
			return err
		}
		return e.flowChanged(ctx, next)
	})
}

// flowChanged は、見回りが流れ f だけを変えたときの合図を、run の変化と同じ形で出す(コミットの後に届く)。run の ID は、
// 流れの今の run、無ければ直前の run、どちらも無ければ流れを始めた run。トランザクションの中で、流れを保存した後に呼ぶ。
func (e *Executor) flowChanged(ctx context.Context, f agentrun.ReviewFlow) error {
	return e.changed(ctx, agentrun.Run{ID: flowSignalRun(f), WorkspaceID: f.WorkspaceID, TaskID: f.TaskID})
}

// flowAPI は流れ f のワークスペースの実装用の App の API を返す。App の登録が無い間は、レビュー用の App の登録が
// 残っていても使わないので errNoReviewerApp。
func (e *Executor) flowAPI(ctx context.Context, f agentrun.ReviewFlow) (appgithub.API, error) {
	if e.github == nil {
		return nil, errors.New("github integration is disabled")
	}
	api, err := e.github.APIForWorkspace(ctx, f.WorkspaceID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, errNoReviewerApp
	}
	return api, err
}

// flowPRState は流れの PR の今の様子。drop があれば、CI を見ずに外す。
type flowPRState struct {
	lines int
	ci    github.CIState
	drop  agentrun.FlowDrop
}

// readFlowPR は流れ f の PR p を GitHub で読み、分かったことから out に入れる(途中で失敗しても、読めた行数は残る)。閉じている・
// 大きすぎるなら外す理由を入れる。
func (e *Executor) readFlowPR(ctx context.Context, api appgithub.API, f agentrun.ReviewFlow, p agentrun.FlowPR, limit agentrun.MaxReviewLines, out *flowPRState) error {
	head, err := readFlowHead(ctx, api, p)
	if err != nil {
		return err
	}
	if !head.State.IsOpen() {
		out.drop = agentrun.DropClosed
		return nil
	}
	out.lines = head.Lines()
	if f.TooLarge(out.lines, limit) {
		out.drop = agentrun.DropTooLarge
		return nil
	}
	checks, err := api.Checks(ctx, p.InstallationID, github.Repository{ID: github.RepositoryID(p.RepositoryID), FullName: p.FullName}, head.HeadSHA)
	if err != nil {
		return err
	}
	out.ci = github.AggregateCI(checks)
	return nil
}

// reviewerAvailable は、流れ f の PR p のリポジトリでレビュー用の App が使えるかを GitHub で確かめる。
func (e *Executor) reviewerAvailable(ctx context.Context, f agentrun.ReviewFlow, p agentrun.FlowPR) (bool, error) {
	_, _, err := e.github.ReviewerForRepository(ctx, f.WorkspaceID, p.RepositoryID)
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, appgithub.ErrReviewerNotInstalled) {
		return false, nil
	}
	return err == nil, err
}

// logFlowPR は流れ f の PR p を GitHub で読めなかった原因 err をログに残す。
func logFlowPR(f agentrun.ReviewFlow, p agentrun.FlowPR, err error) {
	slog.Warn("agent run: read pull request of review flow failed",
		"flow", f.ID.String(), "pull_request", fmt.Sprintf("%s#%d", p.FullName, p.Number), "error", err.Error())
}

// readFlowHead は PR p の今の head を GitHub で読む。同じ名前の別のリポジトリの PR だったら、読めなかったこととする。
func readFlowHead(ctx context.Context, api appgithub.API, p agentrun.FlowPR) (github.PullRequestHead, error) {
	head, err := api.PullRequestHead(ctx, p.InstallationID, p.FullName, p.Number)
	if err != nil {
		return github.PullRequestHead{}, err
	}
	if head.BaseRepositoryID != p.RepositoryID {
		return github.PullRequestHead{}, fmt.Errorf("%s is now repository %d, want %d", p.FullName, head.BaseRepositoryID, p.RepositoryID)
	}
	return head, nil
}

// startFlowRun は流れ f の次のエージェントの run を立てる(トークンの上限は limit)。閉じた PR と、レビューならレビュー用の App が
// 使えない PR は外し、残りが無ければ流れを終える。読めない PR や App が 1 つでもあれば、立てずに次の回まで待つ(エラーを返す)。
// 次のエージェントが同じタスクの別の run で動いているか返事を待っている間も、その run に依頼を足さずに待つ。
func (e *Executor) startFlowRun(ctx context.Context, f agentrun.ReviewFlow, limit agentrun.TokenLimit) error {
	id, override := f.Next()
	a, err := e.agents.Find(ctx, f.WorkspaceID, id)
	if errors.Is(err, domain.ErrNotFound) {
		return errNextAgentGone
	}
	if err != nil {
		return err
	}
	v, _, err := e.tasks.ReadAsAgent(ctx, flowActor(f, id), f.TaskID)
	if errors.Is(err, domain.ErrNotFound) {
		return errNextAgentGone
	}
	if err != nil {
		return err
	}
	busy, err := e.repo.HasActiveRun(ctx, f.TaskID, id)
	if err != nil {
		return err
	}
	next, heads := f, map[int64]string{}
	api, err := e.flowAPI(ctx, f)
	switch {
	case errors.Is(err, errNoReviewerApp):
		for _, p := range f.Open() {
			next = next.DropPR(p.RepositoryID, p.Number, agentrun.DropNoApp)
		}
	case err != nil:
		return err
	}
	for _, p := range next.Open() {
		head, err := readFlowHead(ctx, api, p)
		if err != nil {
			return fmt.Errorf("read %s#%d: %w", p.FullName, p.Number, err)
		}
		if !head.State.IsOpen() {
			next = next.DropPR(p.RepositoryID, p.Number, agentrun.DropClosed)
			continue
		}
		// 待つ間に App が外されていれば、レビューを書けない run を立てない。塞がっていて立てない回には確かめない。
		if f.Phase.IsWaitingReview() && !busy {
			ok, err := e.reviewerAvailable(ctx, f, p)
			if err != nil {
				return fmt.Errorf("check reviewer app for %s: %w", p.FullName, err)
			}
			if !ok {
				next = next.DropPR(p.RepositoryID, p.Number, agentrun.DropNoApp)
				continue
			}
		}
		heads[p.RepositoryID] = head.HeadSHA
	}
	if len(next.Open()) == 0 {
		ended, err := next.Stop(agentrun.EndNoPullRequest)
		if err != nil {
			return err
		}
		return e.endWithoutPullRequest(ctx, f, ended)
	}
	if busy {
		return e.saveFlow(ctx, f, next)
	}
	// この時点で流れにあるレビューは 1 回目のものだけ(レビューは 2 回までで、修正は 1 回目の後だけ)。
	reviews, err := e.repo.ReviewsByFlow(ctx, f.ID)
	if err != nil {
		return err
	}
	body, src := reviewRequestText(next, reviews), agentrun.SourceReviewRequest
	if f.Phase.IsWaitingFix() {
		body, src = fixRequestText(next, reviews), agentrun.SourceReviewFindings
	}
	// 自動化の run が始めた流れの run は、自動化の run にする(質問の道具を持たず、1 手ごとに設定を確かめ、人に戻す)。
	trigger, err := e.flowTrigger(ctx, f)
	if err != nil {
		return err
	}
	r := f.NewRun(v.Task, a, trigger, limit, override)
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		created, err := e.repo.CreateRun(ctx, r, body, f.Requester, src)
		if err != nil {
			return err
		}
		if !created {
			return e.saveFlow(ctx, f, next) // 確かめた後に塞がった
		}
		started, err := next.Started(r.ID, heads)
		if err != nil {
			return err
		}
		if err := e.replaceFlow(ctx, f, started); err != nil {
			return err
		}
		return e.changed(ctx, r)
	})
}

// replaceFlow は流れを FOR UPDATE で押さえ、読んだときの seen のままなら next を保存する。変わっていれば(人の中止・
// superseded・別の台・run の完了)errFlowChanged を返し、呼び出し元がトランザクションごと巻き戻す。トランザクションの中で、
// コメントと run の後に呼ぶ(ロック順)。
func (e *Executor) replaceFlow(ctx context.Context, seen, next agentrun.ReviewFlow) error {
	cur, err := e.repo.FlowForUpdate(ctx, seen.ID)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(cur, seen) {
		return errFlowChanged
	}
	return e.repo.SaveFlow(ctx, next)
}

// flowNote は見回りが流れを終えるときに書くコメント。text が空なら書かない。quiet なら、依頼者をメンションせず、誰にも通知しない
// (もう知らせてあるとき)。withoutPRs なら、外した PR の一覧を付けない(タスクが移されたとき。移した先の人に、元のプロジェクトの
// リポジトリの名前を見せないため)。
type flowNote struct {
	text       string
	quiet      bool
	withoutPRs bool
}

// stopFlow は流れ f を why で終える。note は endFlow と同じ。
func (e *Executor) stopFlow(ctx context.Context, f agentrun.ReviewFlow, why agentrun.FlowEnd, note flowNote) error {
	ended, err := f.Stop(why)
	if err != nil {
		return err
	}
	return e.endFlow(ctx, f, ended, note)
}

// endFlow は、読んだ流れ seen を終わった ended にする。note があれば、外した PR を添えた(withoutPRs なら添えない)コメントを
// 同じトランザクションで 1 件書く(途中で落ちても、コメントだけが残って次の回に二重に付くことが無い)。書き手は flowWriters の
// 順の、タスクに書ける最初のエージェント。誰も書けなければ、コメント無しで終える。自動化の run が始めた流れが解決しないまま
// 終わるなら(flowContact.ended)、コメントの前に、同じ書き手としてタスクを連絡先に戻す(タスク → コメント → 流れのロック順。
// 戻せなければ、連絡先のメンションも「人に戻しました」も書かない)。note が無いときは戻さない(流れの中の run の終わりの
// コメントで、もう伝えて戻してある)。
func (e *Executor) endFlow(ctx context.Context, seen, ended agentrun.ReviewFlow, note flowNote) error {
	var (
		writers     []agent.ID
		body, plain comment.Body
		contact     flowContact
		back        bool
	)
	post, mention, tail := e.comments.PostAsAgent, "", ""
	if note.quiet {
		post = e.comments.PostProgressAsAgent
	}
	if note.text != "" {
		if !note.quiet {
			var err error
			if contact, err = e.flowContactFor(ctx, ended); err != nil {
				return err
			}
			mention, tail, back = contact.ended(ended)
		}
		var err error
		text := note.text
		if !note.withoutPRs {
			if text, err = e.stoppedFlowText(ctx, ended, text); err != nil {
				return err
			}
		}
		if body, err = limitedBody(mention+text, "", tail); err != nil {
			return err
		}
		if plain, err = limitedBody(text, "", ""); err != nil {
			return err
		}
		if writers, err = e.flowWriters(ctx, ended); err != nil {
			return err
		}
	}
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		for _, id := range writers {
			err := e.tx.InSavepoint(ctx, func(ctx context.Context) error {
				actor, b := flowActor(ended, id), body
				if back {
					done, err := e.handBackInSavepoint(ctx, actor, ended.TaskID, contact.contact)
					if err != nil {
						return err
					}
					if !done {
						b = plain
					}
				}
				_, err := post(ctx, actor, ended.TaskID, b)
				return err
			})
			if err == nil {
				break
			}
			if !cannotWrite(err) {
				return err
			}
		}
		if err := e.replaceFlow(ctx, seen, ended); err != nil {
			return err
		}
		return e.flowChanged(ctx, ended)
	})
}

// flowActor は流れ f で、エージェント id として(依頼者の代わりに)タスクを読み書きするための run。保存はしない。
func flowActor(f agentrun.ReviewFlow, id agent.ID) agentrun.Run {
	return agentrun.Run{WorkspaceID: f.WorkspaceID, TaskID: f.TaskID, AgentID: id, Requester: f.Requester}
}

// flowWriters は流れ f の終わりのコメントを書くエージェントの候補を、最後に動いた run のエージェント、流れのもう一方の順に
// 返す。まだ流れの中で run が動いていなければ、最後に動いたのは PR を出した実装役。
func (e *Executor) flowWriters(ctx context.Context, f agentrun.ReviewFlow) ([]agent.ID, error) {
	last := f.Implementer
	if f.LastRun != (agentrun.ID{}) {
		r, err := e.repo.Find(ctx, f.LastRun)
		if err != nil {
			return nil, err
		}
		last = r.AgentID
	}
	var out []agent.ID
	for _, id := range []agent.ID{last, f.Implementer, f.Reviewer} {
		if id != (agent.ID{}) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// noPullRequestText は見る PR が残らずに終わった流れ f の文。伝える理由で外れた PR が無ければ(閉じた・指摘が無かったものだけ)、
// 伝えることが無いので空。
func noPullRequestText(f agentrun.ReviewFlow) string {
	switch {
	case !slices.ContainsFunc(f.PRs, func(p agentrun.FlowPR) bool { return p.Drop.Reported() }):
		return ""
	case f.Round > 1:
		return "修正の後の確認をしませんでした。"
	}
	return "自動レビューをしませんでした。"
}

// stoppedFlowText は見回りが終えた流れ f の文。text の後に、外した PR の一覧と、大きすぎて外した PR があればレビューの頼み方を
// 足す(レビュー役が消えていれば、頼み方は書かない)。メンションは含まない。
func (e *Executor) stoppedFlowText(ctx context.Context, f agentrun.ReviewFlow, text string) (string, error) {
	settings, err := e.repo.Settings(ctx, f.WorkspaceID)
	if err != nil {
		return "", err
	}
	parts := []string{text}
	if list := droppedList(f, settings.MaxReviewLines); list != "" {
		parts = append(parts, list)
	}
	if slices.ContainsFunc(f.PRs, func(p agentrun.FlowPR) bool { return p.Drop.IsTooLarge() }) {
		reviewer := principal.Principal{Kind: principal.KindAgent, ID: uuid.UUID(f.Reviewer)}
		people, _, err := e.names.Names(ctx, f.WorkspaceID, []principal.Principal{reviewer}, nil)
		if err != nil {
			return "", err
		}
		if name, ok := people[reviewer]; ok {
			parts = append(parts, fmt.Sprintf("必要なら、%s を「レビュー」のモードでメンションしてください。", escapeMarkdown(name)))
		}
	}
	return strings.Join(parts, "\n\n"), nil
}
