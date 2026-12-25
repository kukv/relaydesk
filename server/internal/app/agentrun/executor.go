package appagentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ToolRunner はエージェントの道具(Tools が満たす。テストではフェイクにする)。
type ToolRunner interface {
	Specs() []ToolSpec
	// Run は道具を動かす。External な道具の失敗(作業場所・GitHub の失敗やドメインエラー)は分けずにエラーで返し、
	// Executor が is_error の結果にするか run を止めるかを決める。
	Run(ctx context.Context, r agentrun.Run, call ToolCall) (agentrun.ToolResult, error)
	// External は道具 name が時間のかかる道具(サンドボックス・GitHub)かを返す。Executor はトランザクションの外で動かす。
	External(name string) bool
}

// Starter は run を始めるときのタスクの側の操作(apptask.Service が満たす)。
type Starter interface {
	StartAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) error
	ReadAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) (apptask.TaskView, []task.Task, error)
	// OpenBlockersAsAgent は run ra のタスク(子タスク)の、終わっていない前提を返す。親を持たないタスクなら空。
	OpenBlockersAsAgent(ctx context.Context, ra agentrun.Run) (apptask.OpenBlockers, error)
	// HandBackAsAgent は run ra のエージェントとして、タスク id を人に戻す(連絡先 contact を担当者に足し、人に戻した印を
	// 付ける。contact がゼロ値なら印だけ)。自動化の run を終えるトランザクションの中で呼ぶ。
	HandBackAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, contact user.ID) error
	// PullRequestReader は、人の頼んだレビューで見る PR を決めるのと、流れの PR がタスクに紐づいたかを見るのに使う。
	PullRequestReader
}

// TaskProjectFinder はタスクの今の所属プロジェクトを引く(infra/db の TaskRepository が満たす)。
//
// 読み取りのスコープの例外: 可視性で絞らず、生のワークスペース ID とタスクの ID で引く。Executor が run の変化の合図の
// 宛先を決めるのと、run と流れを進めるとき(stopReason・taskMoved・WatchFlows)にタスクが消されたか移されたかを見分けるのに
// だけ使う(配信先は合図を受けた側が、そのプロジェクトを読める人に絞る)。読んだ値を利用者に返さない。
type TaskProjectFinder interface {
	// CurrentProject はワークスペース ws のタスク id の今の所属プロジェクトを返す。タスクが無ければ ErrNotFound。
	CurrentProject(ctx context.Context, ws workspace.ID, id task.ID) (project.ID, error)
}

// Poster はエージェントとしてコメントを書く(appcomment.Service が満たす)。
type Poster interface {
	PostAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body) (appcomment.CommentRecord, error)
	// PostQuestionAsAgent は PostAsAgent と同じに書き、宛先 to へは質問の通知を送る。
	PostQuestionAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body, to []mention.Mention) (appcomment.CommentRecord, error)
	// PostProgressAsAgent は PostAsAgent と同じに書くが、誰にも通知しない(レビューの流れに続きがあるときと、依頼者にもう
	// 知らせてあるときのコメント)。
	PostProgressAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body) (appcomment.CommentRecord, error)
}

// RequesterChecker は依頼者がタスクを編集できるかを確かめる(apptask.Service が満たす)。見えなければ false。
type RequesterChecker interface {
	CanWrite(ctx context.Context, u user.ID, ws workspace.ID, t task.ID) (bool, error)
}

// UserFinder は利用者を読む(infra/db の UserRepository が満たす)。Executor が、run の依頼者と依頼の書き手が無効にされて
// いないかを確かめるのにだけ使う。無ければ ErrNotFound。
type UserFinder interface {
	FindByID(ctx context.Context, id user.ID) (user.User, error)
}

// AutofixSettings はプロジェクトの自動修正の設定を読む(appproject.AutofixService が満たす)。自動化の run を 1 手ごとに
// 止めるかと、終えるときに人に戻す連絡先を決めるのに使う。
type AutofixSettings interface {
	// AutofixEnabled はワークスペース ws のプロジェクト p の設定がオンかを返す。
	AutofixEnabled(ctx context.Context, ws workspace.ID, p project.ID) (bool, error)
	// AutofixContact はプロジェクト p の設定の連絡先を返す。プロジェクトのタスクを書けなければ ErrNotFound。
	AutofixContact(ctx context.Context, ws workspace.ID, p project.ID) (user.ID, error)
}

// SavepointRunner はトランザクションと、その中の SAVEPOINT を張る(infra/db の Tx が満たす)。
type SavepointRunner interface {
	app.TxRunner
	// InSavepoint は ctx のトランザクションの中で SAVEPOINT を置いて fn を呼ぶ。fn がエラーを返したら SAVEPOINT まで
	// 巻き戻してそのエラーを返し、外側のトランザクションは続けられる。トランザクションの外で呼ぶとエラー。
	InSavepoint(ctx context.Context, fn func(ctx context.Context) error) error
}

// ExecutorDeps は Executor が使うもの。Sleep は一時的な失敗の後に待つ(ctx が終われば ctx のエラー)。WatchEvery は
// LLM と時間のかかる道具を呼ぶ間に run の状態を読み直す間隔。Sandbox は run の作業場所(nil なら時間のかかる道具は無い
// 前提で、片付けもしない)。GitHub は CI 待ちの見回り(WatchCI)が CI を、人の頼んだレビューの始まり(manualFlow)と流れの見回り
// (WatchFlows)が PR・CI・App を読む API(nil でも見回りは動き、CI を読めないものとして扱う。CI 待ちの run や流れを残し続けない
// ため。人の頼んだレビューは始めずに終える)。
type ExecutorDeps struct {
	Repo         Repository
	Provider     Provider
	Tools        ToolRunner
	Agents       AgentFinder
	Tasks        Starter
	Comments     Poster
	Requesters   RequesterChecker
	Users        UserFinder
	TaskProjects TaskProjectFinder
	Names        NameResolver
	Tx           SavepointRunner
	Events       app.Publisher
	Now          func() time.Time
	Sleep        func(ctx context.Context, d time.Duration) error
	WatchEvery   time.Duration
	Sandbox      Sandbox
	GitHub       GitHubAPIs
	Autofix      AutofixSettings
}

// Executor は run を 1 手ずつ進める。会話は手ごとに保存し、保存した手から続ける(agent が止まっても再開できる)。
// LLM と時間のかかる道具はトランザクションの外で呼ぶ。タスク・コメントを変えるトランザクションでは、タスクの側の操作を先にしてから run の
// 行を FOR UPDATE で押さえ(ロック順)、run が終わっていれば(中止されていれば)トランザクションごと巻き戻す。
type Executor struct {
	repo         Repository
	provider     Provider
	tools        ToolRunner
	agents       AgentFinder
	tasks        Starter
	comments     Poster
	requesters   RequesterChecker
	users        UserFinder
	taskProjects TaskProjectFinder
	names        NameResolver
	tx           SavepointRunner
	events       app.Publisher
	now          func() time.Time
	sleep        func(ctx context.Context, d time.Duration) error
	watchEvery   time.Duration
	sandbox      Sandbox
	github       GitHubAPIs
	autofix      AutofixSettings
}

func NewExecutor(d ExecutorDeps) *Executor {
	return &Executor{
		repo: d.Repo, provider: d.Provider, tools: d.Tools, agents: d.Agents, tasks: d.Tasks, comments: d.Comments,
		requesters: d.Requesters, users: d.Users, taskProjects: d.TaskProjects, names: d.Names, tx: d.Tx, events: d.Events, now: d.Now,
		sleep: d.Sleep, watchEvery: d.WatchEvery, sandbox: d.Sandbox, github: d.GitHub, autofix: d.Autofix,
	}
}

// retryDelays は一時的な失敗の後に呼び直すまでの間。最初の呼び出しの後、この数だけ呼び直し、それも失敗したら
// LLM なら provider_error で失敗にし、時間のかかる道具なら is_error の結果にする。
var retryDelays = []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second, 300 * time.Second}

// usageTimeout は月の使用量を足すのを待つ上限。中止・停止で取り消された後にも足すので、止まった DB で待ち続けない
// ように期限を付ける。
const usageTimeout = 5 * time.Second

var (
	// errHalt はこの goroutine を止める合図。run が終わっていた(中止された)か、別の台が同じ手を進めた。
	// トランザクションの中で返して巻き戻し、Run は nil で戻る。
	errHalt = errors.New("agent run: halted")
	// errPending は完了させようとしたら、たまった追加の依頼があった合図。完了のトランザクションを巻き戻す。
	errPending = errors.New("agent run: pending inputs")
	// errRunEnded は LLM の呼び出しの間に run が終わったか、時間の上限を過ぎたか、続けられなくなり(stopReason)、watcher が呼び出しを取り消したこと。
	errRunEnded = errors.New("agent run: ended during the call")
	// errToolFailed は道具の結果が is_error だった合図。SAVEPOINT まで巻き戻して道具の書き込みを消す(結果は保存する)。
	errToolFailed = errors.New("agent run: tool failed")
	// errSandboxLost は作業場所が 2 回消えた合図。消えた回数を保存した後に返し、run を sandbox_lost で終える。
	errSandboxLost = errors.New("agent run: sandbox lost")
	// errWaitingCI は run を CI 待ちにした合図。待ち先を保存した後に返し、runTools は道具を止めて戻る(run は WatchCI が
	// 再開するまで進めない)。
	errWaitingCI = errors.New("agent run: waiting for CI")
	// errWaitingReply は run を確認待ちにした合図。質問と待ち先を保存し、作業場所を消した後に返し、runTools は道具を止めて
	// 戻る(run は返事が来るまで進めない)。
	errWaitingReply = errors.New("agent run: waiting for a reply")
	// errRequesterLost は、start が依頼者を確かめてから依頼を渡すまでの間に、依頼者が書けなくなった合図。
	errRequesterLost = errors.New("agent run: requester lost access")
)

// Ready は進める run(待機・実行中)を limit 件まで返す。ワークスペースごとの同時実行数と作業場所の Pod の枠 maxPods の
// 内で、ワークスペースの間で公平に選ぶ(Repository.Ready)。
func (e *Executor) Ready(ctx context.Context, limit, maxPods int) ([]agentrun.ID, error) {
	return e.repo.Ready(ctx, limit, maxPods)
}

// Run は run id を、終わるか CI 待ち・確認待ちになるか ctx が終わるまで進める(CI 待ちの run は WatchCI が、確認待ちの run は
// 人の返事が再開し、次に拾われてから続ける)。ctx が終わったら ctx のエラーを返し、run は running のまま(次に呼んだときに保存した手から続ける)。
// 別の台が同じ run を進めていたら nil で戻る。DB の失敗などそのほかの
// エラーは、ログに run の ID とエラーの文だけを出して返す(run は running のまま。Loop が間を空けて拾い直し、
// 続けて maxRunFailures 回失敗したら Abandon で終える)。run を進める処理が panic したら、
// agent ごと落とさずに run を internal_error で終える(running のまま残すと、次の回に同じ手で同じ panic を繰り返す)。
func (e *Executor) Run(ctx context.Context, id agentrun.ID) (err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("agent run panicked", "run", id.String(), "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			if err = e.Abandon(ctx, id); err != nil {
				slog.Error("agent run: end after panic failed", "run", id.String(), "error", err.Error())
			}
		}
	}()
	err = e.run(ctx, id)
	switch {
	case err == nil, errors.Is(err, errHalt):
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	default:
		slog.Error("agent run stopped", "run", id.String(), "error", err.Error())
		return err
	}
}

// Abandon は run id を、もう終わっていなければ internal_error で終える(panic した run と、Loop が続けて失敗した run を
// 止めるのに使う)。終える処理が panic したら、agent を落とさずにエラーを返す。
func (e *Executor) Abandon(ctx context.Context, id agentrun.ID) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic while ending: %v", p)
		}
	}()
	r, err := e.repo.Find(ctx, id)
	if err != nil {
		return err
	}
	if r.State.IsEnded() {
		return nil
	}
	if err := e.end(ctx, r, agentrun.ReasonInternalError, endInfo{}); err != nil && !errors.Is(err, errHalt) {
		return err
	}
	return nil
}

func (e *Executor) run(ctx context.Context, id agentrun.ID) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := e.repo.Find(ctx, id)
		if err != nil {
			return err
		}
		switch {
		case r.State.IsEnded():
			// 中止・エージェントの削除で end を通らずに終わった run の作業場所も、ここで消す。
			e.removeSandbox(ctx, id)
			return nil
		case r.State.IsWaitingCI():
			// CI 待ちの run は WatchCI が再開する。作業場所は残す。
			return nil
		case r.State.IsWaitingReply():
			// 確認待ちの run は人の返事が再開する。作業場所は待ちに入るときに消した。
			return nil
		case r.State.IsQueued():
			err = e.start(ctx, r)
		default:
			err = e.step(ctx, r)
		}
		if err != nil {
			return err
		}
	}
}

// start は待機の run を始める。続けられなければ(stopReason)その理由で、編集する run の子タスクに終わっていない
// 前提があれば blocked で、今月の使用量に最初の呼び出しの見積りを足すとワークスペースの予算を超えるなら
// budget_exhausted で終える。前提を見るのはここだけで、始めた後に足された前提では止めない。エージェントがタスクを
// 書けなければ task_unavailable で中止にする。エージェントを担当者に足して進行中にし、たまった依頼を prompt の手にする。
//
// レビューの run は前提を見ず、担当者もステータスも変えない。人が頼んだもの(流れの外)なら、見る PR を GitHub で確かめて流れを
// 作り(始められなければ review_unavailable で終える)、run を始めるのと同じトランザクションで保存する。レビューの指摘を直す run
// (流れの中)は、既に着手した PR の続きなので前提を見ない。
func (e *Executor) start(ctx context.Context, r agentrun.Run) error {
	reason, stop, err := e.stopReason(ctx, r)
	if err != nil {
		return err
	}
	if stop {
		return e.end(ctx, r, reason, endInfo{})
	}
	if r.Mode.IsEdit() && !r.InFlow() {
		blockers, err := e.tasks.OpenBlockersAsAgent(ctx, r)
		if err = unavailable(err); errors.Is(err, ErrTaskUnavailable) {
			return e.end(ctx, r, agentrun.ReasonTaskUnavailable, endInfo{})
		}
		if err != nil {
			return err
		}
		if blockers.Any() {
			return e.end(ctx, r, agentrun.ReasonBlocked, endInfo{blockers: blockers})
		}
	}
	if stopped, err := e.overBudget(ctx, r, nil); stopped || err != nil {
		return err
	}
	var flow agentrun.ReviewFlow
	manual := r.Mode.IsReview() && !r.InFlow()
	if manual {
		var why reviewUnavailable
		flow, err = e.manualFlow(ctx, r)
		switch {
		case errors.As(err, &why):
			return e.end(ctx, r, agentrun.ReasonReviewUnavailable, endInfo{unavailable: why.text})
		case errors.Is(err, ErrTaskUnavailable):
			return e.end(ctx, r, agentrun.ReasonTaskUnavailable, endInfo{})
		case errors.Is(err, errRunEnded):
			// 次の回の初めに、終わった run を読んで戻る。
			return nil
		case err != nil:
			return err
		}
	}
	err = e.tx.InTx(ctx, func(ctx context.Context) error {
		if !r.Mode.IsReview() {
			if err := e.tasks.StartAsAgent(ctx, r, r.TaskID); err != nil {
				return unavailable(err)
			}
		}
		v, _, err := e.tasks.ReadAsAgent(ctx, r, r.TaskID)
		if err != nil {
			return unavailable(err)
		}
		cur, err := e.repo.FindForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if !cur.State.IsQueued() {
			return errHalt
		}
		pending, err := e.repo.PendingInputs(ctx, r.ID)
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			return fmt.Errorf("agent run %s has no request", r.ID)
		}
		usable, err := e.usableInputs(ctx, cur, pending)
		if err != nil {
			return err
		}
		if len(usable) == 0 {
			return errRequesterLost
		}
		texts, err := e.promptTexts(ctx, cur, usable, v.Key.String())
		if err != nil {
			return err
		}
		content, err := e.provider.UserTurn(texts, nil)
		if err != nil {
			return err
		}
		if err := e.appendStep(ctx, agentrun.Step{RunID: r.ID, Seq: 0, Kind: agentrun.StepPrompt, Content: content}); err != nil {
			return err
		}
		if err := e.repo.ConsumeInputs(ctx, r.ID, pending[len(pending)-1].Seq, 0); err != nil {
			return err
		}
		if manual {
			if err := e.beginManualFlow(ctx, flow); err != nil {
				return err
			}
			cur.Flow = flow.ID
		}
		if cur, err = cur.Start(e.now()); err != nil {
			return err
		}
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		return e.changed(ctx, cur)
	})
	switch {
	case errors.Is(err, ErrTaskUnavailable):
		return e.end(ctx, r, agentrun.ReasonTaskUnavailable, endInfo{})
	case errors.Is(err, errRequesterLost):
		return e.end(ctx, r, agentrun.ReasonRequesterLostAccess, endInfo{})
	}
	return err
}

// unavailable はエージェントがタスクを見られない(ErrNotFound)・書けない(ErrForbidden・ErrValidation)ことを
// ErrTaskUnavailable にする。ほかのエラーはそのまま返す(次の回に始め直す)。どれも呼び直しても変わらないので、run を
// 待機のまま残さない。
func unavailable(err error) error {
	if cannotWrite(err) {
		return ErrTaskUnavailable
	}
	return err
}

// cannotWrite はエージェントとしての書き込みが、呼び直しても通らないドメインエラーで拒まれたことを表す。
func cannotWrite(err error) bool {
	return errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden) || errors.Is(err, domain.ErrValidation)
}

// stopReason は run r を続けられないかと、続けられないときの終わりの理由を返す。タスクが消されていれば task_unavailable、run を
// 立てた後に別のプロジェクトへ移されていれば task_moved、依頼者が書けなければ(requesterCanWrite)requester_lost_access。
// run を始めるとき・1 手ごと・呼び出しの間の見回り(watch)が、同じこの判定を使う。
func (e *Executor) stopReason(ctx context.Context, r agentrun.Run) (reason agentrun.EndReason, stop bool, err error) {
	pid, err := e.taskProjects.CurrentProject(ctx, r.WorkspaceID, r.TaskID)
	if errors.Is(err, domain.ErrNotFound) {
		return agentrun.ReasonTaskUnavailable, true, nil
	}
	if err != nil {
		return "", false, err
	}
	if r.LeftProject(pid) {
		return agentrun.ReasonTaskMoved, true, nil
	}
	ok, err := e.requesterCanWrite(ctx, r)
	if err != nil || ok {
		return "", false, err
	}
	return agentrun.ReasonRequesterLostAccess, true, nil
}

// taskMoved は run r のタスクが、run を立てた後に別のプロジェクトへ移されたかだけを返す(stopReason より軽いので、道具 1 つ
// ごとと CI 待ちの見回りで使う)。タスクが消されていれば偽。
func (e *Executor) taskMoved(ctx context.Context, r agentrun.Run) (bool, error) {
	pid, err := e.taskProjects.CurrentProject(ctx, r.WorkspaceID, r.TaskID)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return r.LeftProject(pid), nil
}

// requesterCanWrite は run r の依頼者が有効で、まだタスクを書けるかを返す。自動化の run は、run のプロジェクトの自動修正の設定が
// オンのままかも見る(公開のプロジェクトでは、設定をオフにして参加者から外しても、サービスアカウントは書けるままなので)。
// run を続けるかの判定(stopReason)と、レビューの流れの見回りが、同じこの判定を使う。
func (e *Executor) requesterCanWrite(ctx context.Context, r agentrun.Run) (bool, error) {
	ok, err := e.userCanWrite(ctx, r, r.Requester)
	if err != nil || !ok || !r.IsAutomated() {
		return ok, err
	}
	return e.autofix.AutofixEnabled(ctx, r.WorkspaceID, r.ProjectID)
}

// userCanWrite は利用者 u が有効で、run r のタスクを書けるかを返す。無効にした利用者もワークスペースのメンバーのままなので、
// 権限(CanWrite)とは別に確かめる。
func (e *Executor) userCanWrite(ctx context.Context, r agentrun.Run, u user.ID) (bool, error) {
	ok, err := e.requesters.CanWrite(ctx, u, r.WorkspaceID, r.TaskID)
	if err != nil || !ok {
		return false, err
	}
	found, err := e.users.FindByID(ctx, u)
	if err != nil {
		return false, err
	}
	return !found.Disabled(), nil
}

// step は実行中の run を 1 手進める。何をするかは run の行と最後の手だけで決める(どこで止まっても同じ判断で続ける)。
// 初めに、続けられるか(stopReason)を確かめ、続けられなければその理由で終える(道具の実行と完了の書き込みの前にも効くように、
// 毎回)。
func (e *Executor) step(ctx context.Context, r agentrun.Run) error {
	reason, stop, err := e.stopReason(ctx, r)
	if err != nil {
		return err
	}
	if stop {
		return e.end(ctx, r, reason, endInfo{midRun: true})
	}
	if r.Overdue(e.now()) {
		return e.end(ctx, r, agentrun.ReasonTimeLimit, endInfo{})
	}
	if r.OverLimit() {
		return e.end(ctx, r, agentrun.ReasonTokenLimit, endInfo{})
	}
	// 2 回目の消失を記録した後、終える前に止まった run は、道具を動かさずにここで終える。
	if r.SandboxLost() {
		return e.end(ctx, r, agentrun.ReasonSandboxLost, endInfo{})
	}
	steps, err := e.repo.Steps(ctx, r.ID)
	if err != nil {
		return err
	}
	if len(steps) == 0 {
		return fmt.Errorf("agent run %s is running without steps", r.ID)
	}
	last := steps[len(steps)-1]
	if !last.Kind.IsAssistant() {
		if r.WouldExceedLimit(e.nextCallEstimate(steps)) {
			return e.end(ctx, r, agentrun.ReasonTokenLimit, endInfo{})
		}
		if stopped, err := e.overBudget(ctx, r, steps); stopped || err != nil {
			return err
		}
		return e.call(ctx, r, steps)
	}
	turn, err := decodeTurn(last.Content)
	if err != nil {
		return err
	}
	switch {
	case turn.Stop.IsRefusal():
		return e.end(ctx, r, agentrun.ReasonRefusal, endInfo{category: turn.RefusalCategory})
	case turn.Stop.IsMaxTokens():
		return e.end(ctx, r, agentrun.ReasonMaxTokens, endInfo{})
	case len(turn.ToolCalls) > 0:
		return e.runTools(ctx, r, last.Seq, turn.ToolCalls)
	default:
		// end_turn(と、3-A2 では起きない想定のそのほかの理由)は、応答の文を要約にして終える。
		return e.finish(ctx, r, last.Seq, turn.Text)
	}
}

// overBudget は、ワークスペースの今月の使用量に次の呼び出しの見積り(steps の直前の応答と出力の上限から)を足すと月の
// 予算を超えるなら、run を budget_exhausted で終えて true を返す。予算は同時に動く run の呼び出しの分だけ超えうる。
func (e *Executor) overBudget(ctx context.Context, r agentrun.Run, steps []agentrun.Step) (bool, error) {
	settings, err := e.repo.Settings(ctx, r.WorkspaceID)
	if err != nil {
		return false, err
	}
	used, err := e.repo.MonthlyUsage(ctx, r.WorkspaceID, agentrun.UsageMonth(e.now()))
	if err != nil {
		return false, err
	}
	budget := settings.MonthlyTokenBudget
	if !budget.Exhausted(used, e.nextCallEstimate(steps)) {
		return false, nil
	}
	return true, e.end(ctx, r, agentrun.ReasonBudgetExhausted, endInfo{budget: budget})
}

// nextCallEstimate は steps の次の呼び出しの使用量の見積り(Provider の出力の上限と compaction の閾値で)。
func (e *Executor) nextCallEstimate(steps []agentrun.Step) int64 {
	return agentrun.NextCallEstimate(steps, e.provider.MaxOutputTokens(), e.provider.CompactionTrigger())
}

// call は LLM を呼び、応答を assistant の手として保存する。呼び出しはトランザクションの外。月の使用量は手の保存とは
// 別に、応答を受け取ったところで足す(run が中止されていて手を保存しなくても、課金された分を予算に数えるため)。
// 足せなければ、手を保存した後にそのエラーを返す(保存した手から続くので同じ呼び出しは繰り返さず、足せない間は
// Loop が失敗を数えて run を止める)。
func (e *Executor) call(ctx context.Context, r agentrun.Run, steps []agentrun.Step) error {
	a, err := e.agents.Find(ctx, r.WorkspaceID, r.AgentID)
	if errors.Is(err, domain.ErrNotFound) {
		return e.end(ctx, r, agentrun.ReasonAgentDeleted, endInfo{})
	}
	if err != nil {
		return err
	}
	messages := make([]json.RawMessage, 0, len(steps))
	for _, s := range steps {
		m := s.Content
		if s.Kind.IsAssistant() {
			turn, err := decodeTurn(s.Content)
			if err != nil {
				return err
			}
			m = turn.Message
		}
		messages = append(messages, m)
	}
	specs := e.tools.Specs()
	reply, err := e.next(ctx, r, Call{
		Model: r.Model, Effort: r.Effort, System: SystemPrompt(a, r, hasCodeTools(specs)), Tools: ToolsFor(r, specs),
		Messages: messages,
	})
	switch {
	case err == nil:
	case errors.Is(err, errRunEnded):
		// 次の回の初めに、終わった run を読んで戻るか、時間の上限を過ぎた run・続けられない run を終える。
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, ErrUnauthorized):
		slog.Warn("agent run: llm call failed", "run", r.ID.String(), "error", err.Error())
		return e.end(ctx, r, agentrun.ReasonAuthFailed, endInfo{})
	default:
		slog.Warn("agent run: llm call failed", "run", r.ID.String(), "error", err.Error())
		return e.end(ctx, r, agentrun.ReasonProviderError, endInfo{})
	}
	usageErr := e.addMonthlyUsage(ctx, r, reply.Usage)
	content, err := encodeTurn(reply)
	if err != nil {
		return err
	}
	if content, err = sanitizeTurn(content); err != nil {
		return err
	}
	seq := steps[len(steps)-1].Seq + 1
	err = e.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := e.repo.FindForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if !cur.State.IsRunning() {
			return errHalt
		}
		step := agentrun.Step{
			RunID: r.ID, Seq: seq, Kind: agentrun.StepAssistant, Content: content, Usage: reply.Usage, Context: reply.Context,
			Compacted: reply.Compacted,
		}
		if err := e.appendStep(ctx, step); err != nil {
			return err
		}
		cur = cur.Record(reply.Usage)
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		return e.changed(ctx, cur)
	})
	if err != nil {
		return err
	}
	return usageErr
}

// addMonthlyUsage は run r の 1 回の呼び出しの使用量 u を、ワークスペースの今月の使用量に足す。ctx が取り消されていても
// 足す。足せなければ、失われる量をログに残してエラーを返す。
func (e *Executor) addMonthlyUsage(ctx context.Context, r agentrun.Run, u agentrun.Usage) error {
	if u == (agentrun.Usage{}) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), usageTimeout)
	defer cancel()
	err := e.repo.AddMonthlyUsage(ctx, r.WorkspaceID, agentrun.UsageMonth(e.now()), u)
	if err != nil {
		slog.Error("agent run: add monthly usage failed", "run", r.ID.String(), "tokens", u.Weighted(), "error", err.Error())
	}
	return err
}

// next は Provider を watched で呼ぶ。失敗した呼び出しの使用量は、呼び直す前にここで月の使用量に足す(足せなくても
// 続ける)。成功した呼び出しの分は call が足す。
func (e *Executor) next(ctx context.Context, r agentrun.Run, c Call) (Reply, error) {
	var reply Reply
	err := e.watched(ctx, r.ID, func(err error) bool { return errors.Is(err, ErrTransient) }, func(ctx context.Context) error {
		var err error
		reply, err = e.provider.Next(ctx, c)
		if err != nil {
			_ = e.addMonthlyUsage(ctx, r, reply.Usage)
		}
		return err
	})
	return reply, err
}

// watched は fn を呼ぶ。transient が true を返す失敗なら retryDelays の間を空けて呼び直す。呼ぶ間(待つ間も)は
// watcher が watchEvery ごとに run を読み、終わっているか、時間の上限を過ぎたか、続けられなくなっていれば(watch)、呼び出しを
// 取り消して errRunEnded を返す(返らない呼び出しも 2 時間の上限で止める)。最後の回の ctx は isLastAttempt が true になる。
func (e *Executor) watched(ctx context.Context, id agentrun.ID, transient func(error) bool, fn func(ctx context.Context) error) error {
	callCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { e.watch(callCtx, id, cancel) })
	defer func() {
		cancel()
		wg.Wait()
	}()
	stopped := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if callCtx.Err() != nil {
			return errRunEnded
		}
		return nil
	}
	for attempt := 0; ; attempt++ {
		last, fnCtx := attempt == len(retryDelays), callCtx
		if last {
			fnCtx = context.WithValue(callCtx, lastAttemptKey{}, true)
		}
		err := fn(fnCtx)
		if err == nil {
			return nil
		}
		if s := stopped(); s != nil {
			return s
		}
		if !transient(err) || last {
			return err
		}
		if err := e.sleep(callCtx, retryDelays[attempt]); err != nil {
			if s := stopped(); s != nil {
				return s
			}
			return err
		}
	}
}

type lastAttemptKey struct{}

// isLastAttempt は ctx が watched の最後の回のもので、一時的な失敗を返してももう呼び直されないかを返す。無くても続けられる
// 読み取りを、呼び直しを使い切ったときだけ諦めるのに使う。
func isLastAttempt(ctx context.Context) bool {
	last, _ := ctx.Value(lastAttemptKey{}).(bool)
	return last
}

// watch は ctx が終わるまで watchEvery ごとに run を読み、終わっているか、時間の上限を過ぎたか、続けられなくなって
// いれば(stopReason。どれも次の手の初めに run を終える)cancel を呼ぶ。読めなければ次の回に確かめ直す。
func (e *Executor) watch(ctx context.Context, id agentrun.ID, cancel context.CancelFunc) {
	t := time.NewTicker(e.watchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r, err := e.repo.Find(ctx, id)
			if err != nil {
				continue
			}
			if r.State.IsEnded() || r.Overdue(e.now()) {
				cancel()
				return
			}
			if _, stop, err := e.stopReason(ctx, r); err == nil && stop {
				cancel()
				return
			}
		}
	}
}

// runTools は最後の応答の道具のうち結果の無いものを順に動かして結果を保存する。中の道具は 1 つずつトランザクションの
// 中で、時間のかかる道具はトランザクションの外で動かす(runExternal)。道具が返事を待つと決めたら(*ReplyWaitRequest)、その
// トランザクションを巻き戻してから run を確認待ちにして戻る(waitForReply)。道具ごとに、動かす前にタスクが移されていないかを
// 確かめ、移されていれば残りを動かさずに戻る(同じ応答の後の道具が、元のプロジェクトのリポジトリを扱わないように)。
// 全部そろったら、結果とたまった追加の依頼で tool_results の手を足す。
func (e *Executor) runTools(ctx context.Context, r agentrun.Run, seq int, calls []ToolCall) error {
	saved, err := e.repo.ToolResults(ctx, r.ID, seq)
	if err != nil {
		return err
	}
	done := make(map[string]bool, len(saved))
	for _, x := range saved {
		done[x.ToolUseID] = true
	}
	for _, call := range calls {
		if done[call.ID] {
			continue
		}
		moved, err := e.taskMoved(ctx, r)
		if err != nil {
			return err
		}
		if moved {
			// 次の回の初めに run を終える。
			return nil
		}
		switch {
		case !e.allowed(r, call.Name):
			// モード(と自動化の run)で除いた道具は動かさず、is_error の結果にする(作業場所の道具もここで断る)。
			err = e.tx.InTx(ctx, func(ctx context.Context) error {
				return e.saveToolResult(ctx, r.ID, seq, toolError(r.ID, call, "このモードでは使えない道具です"))
			})
		case e.tools.External(call.Name):
			err = e.runExternal(ctx, r, seq, call)
		default:
			err = e.tx.InTx(ctx, func(ctx context.Context) error {
				res, err := e.runTool(ctx, r, call)
				if err != nil {
					return err
				}
				return e.saveToolResult(ctx, r.ID, seq, res)
			})
			var wait *ReplyWaitRequest
			if errors.As(err, &wait) {
				err = e.waitForReply(ctx, r, seq, call, wait)
			}
		}
		switch {
		case errors.Is(err, errRunEnded):
			// 次の回の初めに、終わった run を読んで戻るか、時間の上限を過ぎた run・続けられない run を終える。
			return nil
		case errors.Is(err, errWaitingCI):
			// 残りの道具は、WatchCI が再開した後に動かす。
			return nil
		case errors.Is(err, errWaitingReply):
			// 残りの道具は、返事で再開した後に動かす。
			return nil
		case errors.Is(err, errSandboxLost):
			return e.end(ctx, r, agentrun.ReasonSandboxLost, endInfo{})
		case errors.Is(err, ErrTaskUnavailable):
			return e.end(ctx, r, agentrun.ReasonTaskUnavailable, endInfo{})
		case err != nil:
			return err
		}
	}
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := e.repo.FindForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if !cur.State.IsRunning() {
			return errHalt
		}
		results, err := e.repo.ToolResults(ctx, r.ID, seq)
		if err != nil {
			return err
		}
		byID := make(map[string]agentrun.ToolResult, len(results))
		for _, x := range results {
			byID[x.ToolUseID] = x
		}
		outs := make([]ToolOutput, 0, len(calls))
		for _, call := range calls {
			x, ok := byID[call.ID]
			if !ok {
				return fmt.Errorf("agent run %s: tool result %s is missing", r.ID, call.ID)
			}
			outs = append(outs, ToolOutput{ToolUseID: x.ToolUseID, Content: x.Content, IsError: x.IsError})
		}
		return e.appendUserTurn(ctx, cur, seq+1, outs)
	})
}

// saveToolResult は run を FOR UPDATE で押さえ、実行中なら道具の結果 res を手 seq のものとして保存する。終わって
// いれば(同じ結果を別の台が保存していても)errHalt。トランザクションの中で呼ぶ。
func (e *Executor) saveToolResult(ctx context.Context, id agentrun.ID, seq int, res agentrun.ToolResult) error {
	cur, err := e.repo.FindForUpdate(ctx, id)
	if err != nil {
		return err
	}
	if !cur.State.IsRunning() {
		return errHalt
	}
	res.StepSeq = seq
	// 道具の文は作業場所のパスやコマンドの出力を含みうる。壊れた UTF-8 のままだと DB が受け付けず、保存に失敗した
	// 道具を次の回に繰り返すので、保存できる文にする。
	res.Content, res.Summary = cleanText(res.Content), cleanText(res.Summary)
	if err := e.repo.SaveToolResult(ctx, res); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return errHalt
		}
		return err
	}
	return e.changed(ctx, cur)
}

// runExternal は時間のかかる道具をトランザクションの外で watched で動かし(GitHub と作業場所の一時的な失敗は呼び直す)、結果を
// トランザクションで保存する。動かす間に run が終わったか、時間の上限を過ぎたか、続けられなくなったら(stopReason)、結果を保存せずに errRunEnded を返す。
// 作業場所が消えていたら消えた回数を記録し、2 回目なら errSandboxLost を返す。道具が CI を待つと決めたら(*CIWaitRequest)、
// 失敗として扱わずに run を CI 待ちにして errWaitingCI を返す。そのほかの失敗は externalFailure で is_error の結果にし、
// 原因を agent のログに残す(DB などのドメインエラーでない失敗だけをエラーで返す)。
func (e *Executor) runExternal(ctx context.Context, r agentrun.Run, seq int, call ToolCall) error {
	var res agentrun.ToolResult
	transient := func(err error) bool {
		return errors.Is(err, appgithub.ErrTransient) || errors.Is(err, ErrSandboxUnavailable)
	}
	err := e.watched(ctx, r.ID, transient, func(ctx context.Context) error {
		var err error
		res, err = e.tools.Run(ctx, r, call)
		return err
	})
	var wait *CIWaitRequest
	switch {
	case err == nil:
	case errors.As(err, &wait):
		return e.waitForCI(ctx, r.ID, seq, call, wait)
	case errors.Is(err, errRunEnded):
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, ErrSandboxGone):
		return e.loseSandbox(ctx, r.ID, seq, call)
	default:
		var ok bool
		if res, ok = externalFailure(r, call, err); !ok {
			return err
		}
		// モデルには作業場所(クラスタ)の生のエラーを見せないので、原因はログに残す。GitHub の失敗も同じく残す。
		slog.Warn("agent run: external tool failed", "run", r.ID.String(), "tool", call.Name, "error", err.Error())
	}
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		return e.saveToolResult(ctx, r.ID, seq, res)
	})
}

// waitForCI は run を道具 call(手 seq)の CI 待ちにして、待ち先 req と待ち始めた時刻を残す。run の行だけを FOR UPDATE で
// 押さえ、実行中でなければ errHalt。コミットした後に errWaitingCI を返す(道具の結果は、CI の結果が出たときに WatchCI が
// 保存する)。
func (e *Executor) waitForCI(ctx context.Context, id agentrun.ID, seq int, call ToolCall, req *CIWaitRequest) error {
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := e.repo.FindForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if !cur.State.IsRunning() {
			return errHalt
		}
		cur, err = cur.WaitForCI(agentrun.CIWait{
			StepSeq: seq, ToolUseID: call.ID, RepositoryID: req.RepositoryID, FullName: req.FullName, SHA: req.SHA,
			PullRequest: req.PullRequest, Since: e.now(),
		})
		if err != nil {
			return err
		}
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		return e.changed(ctx, cur)
	})
	if err != nil {
		return err
	}
	return errWaitingCI
}

// sandboxGoneText は作業場所が消えた道具の結果の文。
const sandboxGoneText = "作業場所が消えました。push していない変更は消えています。clone_repository(PR を直しているなら checkout_pull_request)からやり直してください。"

// loseSandbox は作業場所が消えたことを run に記録する。1 回目なら道具 call の結果を is_error で保存して続け、2 回目
// なら回数だけを記録して errSandboxLost を返す(呼び出し元が sandbox_lost で終える)。Sandbox は同じ作業場所の消失を
// 1 回しか返さないので、同じ応答の後の道具(ErrNoSandbox)は数えない。
func (e *Executor) loseSandbox(ctx context.Context, id agentrun.ID, seq int, call ToolCall) error {
	var lost bool
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := e.repo.FindForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if !cur.State.IsRunning() {
			return errHalt
		}
		cur, lost = cur.LoseSandbox()
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		if lost {
			// 終わりのコメントは、タスクの側を先に押さえる end で書く(ロック順)。ここでは回数だけを残す。
			return e.changed(ctx, cur)
		}
		return e.saveToolResult(ctx, id, seq, toolError(id, call, sandboxGoneText))
	})
	if err == nil && lost {
		return errSandboxLost
	}
	return err
}

// externalFailure は時間のかかる道具の失敗 err を、モデルに返す is_error の結果にする。ドメインエラーでも GitHub の
// 拒否でもない、DB などの呼び直せば通りうる失敗なら false(エラーで返し、run は running のまま次の回に動かし直す)。
// GitHub の 4xx は github.ErrRejected にも当たるので、一時的な失敗・権限の不足・ドメインエラーを先に見て、残りの
// ErrRejected を最後に見る。ジョブのログの置き場所から読めない失敗は、一時的な失敗より先に見る(呼び直しても変わらない
// ことが多く、運用者に確かめてもらう)。
func externalFailure(r agentrun.Run, call ToolCall, err error) (agentrun.ToolResult, bool) {
	var (
		permErr  appgithub.PermissionError
		startErr *SandboxStartError
		msg      string
	)
	botText, isBot := appBotFailureText(err)
	switch {
	case errors.Is(err, appgithub.ErrJobLogUnavailable):
		msg = "GitHub Actions のジョブのログを、ログの置き場所から読めませんでした(" + err.Error() + ")。relaydesk の agent プロセスからその場所への外向きの通信が塞がれているか、読むのに時間がかかりすぎたおそれがあります。relaydesk の運用者に確かめるよう頼むことを最後の応答に書いてください。"
	case errors.Is(err, appgithub.ErrTransient):
		msg = "GitHub の API の呼び出しが続けて失敗しました。しばらくしてから、もう一度試してください。"
	case isBot:
		msg = botText
	case errors.As(err, &permErr):
		msg = permissionText("GitHub App ", permErr)
	case errors.Is(err, ErrNoSandbox):
		msg = "作業場所がまだありません。先に clone_repository でリポジトリを取ってください。"
	case errors.As(err, &startErr):
		msg = "作業場所を立てられませんでした: " + startErr.Reason
	case errors.Is(err, ErrSandboxDenied):
		msg = "作業場所の操作がクラスタに拒まれました(権限の不足など)。ワークスペースの管理者に relaydesk の agent プロセスの設定を確かめるよう頼んでください。"
	case errors.Is(err, ErrSandboxUnavailable):
		msg = "作業場所の操作が続けて失敗しました。しばらくしてから、もう一度試してください。"
	case errors.Is(err, ErrSandboxInterrupted):
		msg = "作業場所との通信が途中で切れました。コマンドが動いたかどうかはわかりません。作業場所の状態を確かめてから続けてください。"
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrValidation), errors.Is(err, domain.ErrForbidden),
		errors.Is(err, domain.ErrConflict):
		// ドメインエラーは呼び直しても変わらないので、どれも is_error にする(run を回し続けない)。
		msg = "失敗しました: " + err.Error()
	case errors.Is(err, github.ErrRejected):
		// ドメインエラーに分けられない GitHub の 4xx(400・409・410 など)も、呼び直しても変わらない。
		msg = "GitHub が依頼を受け付けませんでした: " + err.Error()
	default:
		return agentrun.ToolResult{}, false
	}
	return toolError(r.ID, call, msg), true
}

// appBotFailureText は、ワークスペースの App の Bot を GitHub で引けず、呼び直しても変わらない失敗 err を、どちらの App の
// ことかと、利用者がすることが分かる文にする(モデルとタスクのコメントに出すので、GitHub の応答の細部は入れない。呼び出し元が
// ログに残す)。ほかの失敗なら false。
func appBotFailureText(err error) (string, bool) {
	var (
		botErr  appgithub.AppBotError
		permErr appgithub.PermissionError
	)
	if !errors.As(err, &botErr) || errors.Is(err, appgithub.ErrTransient) {
		return "", false
	}
	app := "実装用の GitHub App(" + botErr.Slug + ")"
	if botErr.Purpose.IsReviewer() {
		app = "レビュー用の GitHub App(" + botErr.Slug + ")"
	}
	switch {
	case errors.As(err, &permErr):
		return permissionText(app, permErr), true
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrValidation), errors.Is(err, github.ErrRejected):
		return app + "の Bot を GitHub で確かめられませんでした。" + renamedAppAdvice, true
	}
	return "", false
}

// permissionText は app(文の主語になる App の名前)の権限の不足 e を伝える文。
func permissionText(app string, e appgithub.PermissionError) string {
	needed := "必要な"
	if e.Needed != "" {
		needed = " " + e.Needed + " の"
	}
	return app + "に" + needed + "権限がありません。ワークスペースの管理者に App の権限を確かめるよう頼んでください。"
}

// renamedAppAdvice は App の Bot を引けないときに、利用者がすること。
const renamedAppAdvice = "App を GitHub で改名した直後なら、しばらくしてからもう一度試してください。続くときは、その App が GitHub に残っているかと、" +
	"設定の「GitHub 連携」の登録を確かめるよう、ワークスペースの管理者に頼んでください。"

// toolError は道具 call の is_error の結果。要約は Tools.Run の失敗と同じ形にする。
func toolError(id agentrun.ID, call ToolCall, msg string) agentrun.ToolResult {
	name := truncate(call.Name, maxToolNameLength)
	return agentrun.ToolResult{
		RunID: id, ToolUseID: call.ID, Tool: name, IsError: true, Content: msg,
		Summary: truncate(name+" が失敗: "+truncate(msg, maxErrorInSummary), maxSummaryLength),
	}
}

// runTool は道具を SAVEPOINT の中で動かす。結果が is_error なら SAVEPOINT まで巻き戻し、道具が途中まで書いたものを
// 消してから結果を返す(結果は呼び出し元が同じトランザクションで保存する)。
func (e *Executor) runTool(ctx context.Context, r agentrun.Run, call ToolCall) (agentrun.ToolResult, error) {
	var res agentrun.ToolResult
	err := e.tx.InSavepoint(ctx, func(ctx context.Context) error {
		var err error
		if res, err = e.tools.Run(ctx, r, call); err != nil {
			return err
		}
		if res.IsError {
			return errToolFailed
		}
		return nil
	})
	if err != nil && !errors.Is(err, errToolFailed) {
		return agentrun.ToolResult{}, err
	}
	return res, nil
}

// allowed は run r で道具 name を動かせるかを返す。道具の定義にあって ToolsFor が除いたものは動かさない。
// 定義に無い名前は Tools.Run に任せる(知らない道具として is_error の結果になる)。
func (e *Executor) allowed(r agentrun.Run, name string) bool {
	specs := e.tools.Specs()
	byName := func(s ToolSpec) bool { return s.Name == name }
	return slices.ContainsFunc(ToolsFor(r, specs), byName) || !slices.ContainsFunc(specs, byName)
}

// finish は終わりの応答 text を要約にして run を完了にする。エージェントがタスクを見られなくなっていて要約を書けなければ
// (ErrNotFound)、完了を巻き戻して task_unavailable で中止にする。完了のトランザクションで run を押さえたときに追加の依頼が
// たまっていれば、完了(と要約のコメント)を巻き戻し、別のトランザクションで依頼を tool_results の手として足して続ける。
func (e *Executor) finish(ctx context.Context, r agentrun.Run, seq int, text string) error {
	err := e.end(ctx, r, agentrun.ReasonCompleted, endInfo{text: text})
	if errors.Is(err, ErrTaskUnavailable) {
		return e.end(ctx, r, agentrun.ReasonTaskUnavailable, endInfo{})
	}
	if !errors.Is(err, errPending) {
		return err
	}
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := e.repo.FindForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if !cur.State.IsRunning() {
			return errHalt
		}
		return e.appendUserTurn(ctx, cur, seq+1, nil)
	})
}

// appendUserTurn は道具の結果 outs と、たまった追加の依頼で tool_results の手 seq を足し、依頼を消化済みにする。
// run を FOR UPDATE で押さえたトランザクションの中で呼ぶ(押さえた後に依頼を読むので、足しかけの依頼を取りこぼさない)。
// 結果も依頼も無ければ何もしない(空の手は API が受け付けない)。結果が無く、依頼がどれも渡せないもの(usableInputs)なら、
// 手を足さずに最後の応答の手で消化済みにする(渡すものが無いのにモデルを呼び直さず、最後の応答のまま完了させるため)。
func (e *Executor) appendUserTurn(ctx context.Context, cur agentrun.Run, seq int, outs []ToolOutput) error {
	pending, err := e.repo.PendingInputs(ctx, cur.ID)
	if err != nil {
		return err
	}
	if len(outs) == 0 && len(pending) == 0 {
		return nil
	}
	usable, err := e.usableInputs(ctx, cur, pending)
	if err != nil {
		return err
	}
	if len(outs) == 0 && len(usable) == 0 {
		return e.repo.ConsumeInputs(ctx, cur.ID, pending[len(pending)-1].Seq, seq-1)
	}
	// 追加の依頼(Seq が 1 以上)の文にタスクのキーは入らない。最初の依頼は始めるときに消化済み。
	texts, err := e.promptTexts(ctx, cur, usable, "")
	if err != nil {
		return err
	}
	if len(usable) < len(pending) {
		texts = append(texts, droppedInputText)
	}
	content, err := e.provider.UserTurn(texts, outs)
	if err != nil {
		return err
	}
	if err := e.appendStep(ctx, agentrun.Step{RunID: cur.ID, Seq: seq, Kind: agentrun.StepToolResults, Content: content}); err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	return e.repo.ConsumeInputs(ctx, cur.ID, pending[len(pending)-1].Seq, seq)
}

// appendStep は手を足す。同じ番号の手があれば(別の台が進めた)errHalt。
func (e *Executor) appendStep(ctx context.Context, s agentrun.Step) error {
	if err := e.repo.AppendStep(ctx, s); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return errHalt
		}
		return err
	}
	return nil
}

// endInfo は終わりのコメントに入れる値。text は最後の応答の文、category は断られたときの分類、budget は使い切った
// 月の予算。midRun は始めた後に止めたこと(依頼者が編集できなくなったときと、タスクが移されたときの文を分ける)。blockers は終わっていない前提。
// unavailable はレビューを始められなかった理由の文。
type endInfo struct {
	text        string
	category    string
	budget      agentrun.MonthlyTokenBudget
	midRun      bool
	blockers    apptask.OpenBlockers
	unavailable string
}

// end は run を reason で終える。1 つのトランザクションで、reason がコメントするものならエージェントとして依頼者宛て(endMention。
// 自動化の run は連絡先か誰にも宛てない)のコメントを書き(エージェントがタスクを見られない・書けないなら書かずに進む。終われない
// run を残さないため)、run を FOR UPDATE で押さえる。自動化の run を人に戻すときは、コメントより先にタスクを人に戻す。既に
// 終わっていれば巻き戻す(コメントも消える)。完了のときに追加の依頼がたまっていれば巻き戻して errPending を返し、要約が
// ErrNotFound で書けなければ巻き戻して ErrTaskUnavailable を返す。終えたら、コミットの後に run の作業場所を消す。
//
// 完了のときは、同じトランザクションでレビューの流れも進める。流れの中の run なら結果で流れを次の段階へ進め、流れの外の実装の
// run が PR を出していれば自動の流れを始める。流れの中の run のコメントの文は流れの次の段階で変わるので、押さえずに読んだ流れで
// 決め、run と流れを押さえた後に決め直して、違えば全部を巻き戻してやり直す(maxEndAttempts 回まで。決まらなければエラーを
// 返し、run は running のまま次の回に終え直す)。自動化の run が始めた流れが、この完了で解決しないまま終わるなら、タスクを
// 連絡先に戻し、レビューが通って終わるなら連絡先をメンションする(flowContact)。流れの中の run が完了以外で終わるときは、流れは
// 見回りが終えるが、依頼者へのコメントはこれが最後になるので、流れが外した PR の一覧をここで添える
// (タスクが移されたときを除く)。
func (e *Executor) end(ctx context.Context, r agentrun.Run, reason agentrun.EndReason, info endInfo) error {
	var err error
	for range maxEndAttempts {
		if err = e.tryEnd(ctx, r, reason, info); !errors.Is(err, errFlowChanged) && !errors.Is(err, errHandBackChanged) {
			break
		}
	}
	if err == nil {
		// 終えたトランザクションのコミットの後に作業場所を消す。
		e.removeSandbox(ctx, r.ID)
	}
	return err
}

// tryEnd は end の 1 回分。文を決めた後に流れが変わっていれば、巻き戻して errFlowChanged を返す。自動化の run を人に戻すか
// (Run.NeedsHuman)を、押さえずに読み直した run で決めて文と一緒に書き、run を押さえた後に決め直して違えば、巻き戻して
// errHandBackChanged を返す。人に戻すときは、終わりのコメントより先にタスクを人に戻す(タスク → コメント → run のロック順。
// コメントがタスクを FOR SHARE で押さえた後に FOR UPDATE へ上げない)。流れの中の run の完了で、自動化の run が始めた流れが
// 解決しないまま終わるときも、同じ順でタスクを人に戻す(ending.handBack。連絡先は文を決める前に flowContactFor で 1 回だけ
// 読み、流れを押さえた後の決め直しにも同じ値を使う)。
func (e *Executor) tryEnd(ctx context.Context, r agentrun.Run, reason agentrun.EndReason, info endInfo) error {
	now := e.now()
	inFlow := reason.IsCompleted() && r.InFlow()
	auto, err := e.automatedEndFor(ctx, r, reason, now)
	if err != nil {
		return err
	}
	var (
		out     ending
		contact flowContact
	)
	switch {
	case inFlow:
		f, err := e.repo.FindFlow(ctx, r.Flow)
		if err != nil {
			return err
		}
		if contact, err = e.flowContactFor(ctx, f); err != nil {
			return err
		}
		if out, err = e.flowEnding(ctx, r, f, info, now, contact); err != nil {
			return err
		}
	case reason.Comments():
		var after string
		if !reason.IsTaskMoved() {
			// 移した先の人に元のプロジェクトのリポジトリの名前を見せないよう、移されたときは PR の一覧を付けない。
			after = e.droppedInFlow(ctx, r)
		}
		if reason.IsRequesterLostAccess() || reason.IsTaskMoved() {
			pending, err := e.pendingAuthorsText(ctx, r)
			if err != nil {
				return err
			}
			after += pending
		}
		if out.body, err = endBody(e.endMention(ctx, r, automatedEnd{}), r, reason, info, after); err != nil {
			return err
		}
		switch {
		case auto.handBack:
			// 人に戻せたときの文。戻せなければ(エージェントが書けない)上の文を書く。
			if auto.body, err = endBody(e.endMention(ctx, r, auto), r, reason, info, after+"\n\n"+handedBackText); err != nil {
				return err
			}
		case auto.notify:
			// 流れに回らない成功は、ここで連絡先に 1 回だけ知らせる(人に戻さない)。
			if out.body, err = endBody(e.endMention(ctx, r, auto), r, reason, info, after+"\n\n"+mergeText); err != nil {
				return err
			}
		}
	}
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		// 人に戻せなかったときは、連絡先のメンションも「人に戻しました」も無い文を書く。
		body := out.body
		switch {
		case auto.handBack:
			done, err := e.handBackInSavepoint(ctx, r, r.TaskID, auto.contact)
			if err != nil {
				return err
			}
			if done {
				body = auto.body
			}
		case out.handBack:
			// 自動化の run が始めた流れが解決しないまま終わる。
			done, err := e.handBackInSavepoint(ctx, r, r.TaskID, contact.contact)
			if err != nil {
				return err
			}
			if !done {
				body = out.plain
			}
		}
		if reason.Comments() {
			post := e.comments.PostAsAgent
			if out.progress {
				post = e.comments.PostProgressAsAgent
			}
			_, err := post(ctx, r, r.TaskID, body)
			if reason.IsCompleted() && errors.Is(err, domain.ErrNotFound) {
				return ErrTaskUnavailable
			}
			if err != nil && !cannotWrite(err) {
				return err
			}
		}
		cur, err := e.repo.FindForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if !cur.State.IsActive() {
			return errHalt
		}
		if reason.IsCompleted() {
			pending, err := e.repo.PendingInputs(ctx, r.ID)
			if err != nil {
				return err
			}
			if len(pending) > 0 {
				return errPending
			}
		}
		if inFlow {
			if err := e.advanceFlow(ctx, cur, info, out, now, contact); err != nil {
				return err
			}
		}
		if cur, err = cur.End(reason, now); err != nil {
			return err
		}
		if auto.handsBack(cur) != auto.handBack {
			return errHandBackChanged
		}
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		// 人に戻したタスクは人が動かすので、自動のレビューにも回さない。
		if reason.IsCompleted() && !cur.NeedsHuman() {
			covered, err := e.startAutoFlow(ctx, cur, now)
			if err != nil {
				return err
			}
			if auto.notifyChanged(covered) {
				return errHandBackChanged
			}
		}
		return e.changed(ctx, cur)
	})
}

// errHandBackChanged は、文を決めた後に、押さえた run で人に戻すか(push で最後の CI 待ちの結果が消えたなど)か、成功を知らせるか
// (automatedEnd.notifyChanged)が変わった合図。
// 終えるトランザクションを巻き戻し、end が読み直してやり直す。
var errHandBackChanged = errors.New("agent run: hand back changed while ending")

// automatedEnd は自動化の run を終えるときに決めたこと。handBack はタスクを人に戻すこと、notify は人に戻さずに連絡先に成功を
// 知らせる(マージは人に任せる。担当者と印は変えない)こと。contact はメンションする(戻すなら担当者にする)連絡先(いなければ
// ゼロ値)、body は戻せたときの終わりのコメントの本文。disabled は決めたときにプロジェクトの自動修正の設定がオフだったこと
// (人が自動の修正を止めたので、どの終わり方でも人に戻さず、知らせない)。checked は、CI を通して完了した流れの外の run で、
// 自動のレビューの流れに回るかを確かめたこと(notify はそのうえで回らないとき)。
type automatedEnd struct {
	handBack bool
	notify   bool
	disabled bool
	checked  bool
	contact  user.ID
	body     comment.Body
}

// handsBack は終えた run ended を人に戻すかを、決めたときの設定(disabled)で決める。
func (a automatedEnd) handsBack(ended agentrun.Run) bool {
	return ended.NeedsHuman() && !a.disabled
}

// notifyChanged は、run を押さえた後に自動のレビューの流れに回るか(covered。startAutoFlow)が分かったとき、文を決めたとき
// (トランザクションの外で、押さえずに読んだ autoFlowFor)と食い違うかを返す。回らないと決めて成功を知らせる文を書いたのに
// 回った、またはその逆なら真で、呼び出し元が巻き戻して決め直す(その間にレビュー役の設定や PR の紐づけが変わったとき)。
// 確かめていない(checked が偽)か、設定がオフで知らせないと決めたなら、食い違いは無い。
func (a automatedEnd) notifyChanged(covered bool) bool {
	return a.checked && !a.disabled && covered == a.notify
}

// handBackInSavepoint は run ra のエージェントとして、タスク id を連絡先 contact に戻す(HandBackAsAgent)。SAVEPOINT の中で
// 呼び、エージェントがタスクを見られない・書けないなら戻さずに偽を返す(終われない run・流れを残さないため。コメントと同じ)。
// ほかの失敗はそのまま返す。トランザクションの中で、終わりのコメントより先に呼ぶ。
func (e *Executor) handBackInSavepoint(ctx context.Context, ra agentrun.Run, id task.ID, contact user.ID) (bool, error) {
	err := e.tx.InSavepoint(ctx, func(ctx context.Context) error {
		return e.tasks.HandBackAsAgent(ctx, ra, id, contact)
	})
	switch {
	case err == nil:
		return true, nil
	case cannotWrite(err):
		return false, nil
	}
	return false, err
}

// handedBackText は人に戻したときの終わりのコメントの末尾の文。
const handedBackText = "自動の修正を終えて、このタスクを人に戻しました。続けるときは、エージェントをメンションしてください。"

// mergeText は自動化の run が CI を通して完了したのに、自動のレビューの流れに回らない(レビュー役が決まっていないなど)ときの
// 終わりのコメントの末尾の文。
const mergeText = "自動の修正で CI が通りました。自動のレビューはしていないので、レビューとマージは人がしてください。"

// tooLargeText は自動化の run が始めた流れで、PR の変更が自動レビューの上限を超えてレビューせずに終わったときの終わりの
// コメントの末尾の文(ReviewFlow.SkippedTooLarge)。
// 自動の修正で通った CI は、その後に push されたコミットのものではないので、今の PR の CI が通っているとは書かない。
const tooLargeText = "自動の修正では CI が通りましたが、変更が自動レビューの上限を超えたので、レビューしていません。今の PR の CI を確かめてから、レビューとマージは人がしてください。"

// reviewedText は自動化の run が始めた流れのレビューが通って終わったときの終わりのコメントの末尾の文。マージは人に任せる
// (自動ではマージしない)。
const reviewedText = "自動の修正とレビューが済みました。マージするかは人が決めてください。"

// automatedEndFor は run r を reason で終えたら人に戻すか(か成功を知らせるか。notifyFor)を、run の行を押さえずに読み直して
// 決め、戻すなら連絡先を引く。連絡先がプロジェクトのタスクを書けなければ、連絡先なしで戻す(印だけ付ける)。人の依頼の run は
// 戻さない。プロジェクトの自動修正の
// 設定がオフなら(最後の手の途中や CI 待ちの間にオフにされた run が completed・time_limit などで終わるとき)戻さない。run が
// 既に終わっていれば errHalt。
func (e *Executor) automatedEndFor(ctx context.Context, r agentrun.Run, reason agentrun.EndReason, now time.Time) (automatedEnd, error) {
	if !r.IsAutomated() {
		return automatedEnd{}, nil
	}
	cur, err := e.repo.Find(ctx, r.ID)
	if err != nil {
		return automatedEnd{}, err
	}
	if !cur.State.IsActive() {
		return automatedEnd{}, errHalt
	}
	ended, err := cur.End(reason, now)
	if err != nil {
		return automatedEnd{}, err
	}
	if !ended.NeedsHuman() {
		return e.notifyFor(ctx, ended, now)
	}
	enabled, err := e.autofix.AutofixEnabled(ctx, r.WorkspaceID, r.ProjectID)
	if err != nil {
		return automatedEnd{}, err
	}
	if !enabled {
		return automatedEnd{disabled: true}, nil
	}
	contact, err := e.autofix.AutofixContact(ctx, r.WorkspaceID, r.ProjectID)
	if errors.Is(err, domain.ErrNotFound) {
		return automatedEnd{handBack: true}, nil
	}
	if err != nil {
		return automatedEnd{}, err
	}
	return automatedEnd{handBack: true, contact: contact}, nil
}

// notifyFor は、人に戻さずに終える自動化の run ended が、CI を通して完了した流れの外の run なら、自動のレビューの流れに
// 回るか(autoFlowFor)を押さえずに確かめ、回らなければ連絡先に成功を知らせる(automatedEnd.notify)。設定がオフなら知らせない。
// 連絡先がプロジェクトのタスクを書けなければ、メンションせずに文だけ書く。
func (e *Executor) notifyFor(ctx context.Context, ended agentrun.Run, now time.Time) (automatedEnd, error) {
	if !ended.EndReason.IsCompleted() || ended.InFlow() {
		return automatedEnd{}, nil
	}
	_, covered, err := e.autoFlowFor(ctx, ended, now)
	if err != nil || covered {
		return automatedEnd{checked: true}, err
	}
	enabled, err := e.autofix.AutofixEnabled(ctx, ended.WorkspaceID, ended.ProjectID)
	if err != nil {
		return automatedEnd{}, err
	}
	if !enabled {
		return automatedEnd{checked: true, disabled: true}, nil
	}
	contact, err := e.autofix.AutofixContact(ctx, ended.WorkspaceID, ended.ProjectID)
	if errors.Is(err, domain.ErrNotFound) {
		return automatedEnd{checked: true, notify: true}, nil
	}
	if err != nil {
		return automatedEnd{}, err
	}
	return automatedEnd{checked: true, notify: true, contact: contact}, nil
}

// endMention は run r の終わりのコメントの先頭に付けるメンション(後ろの空白を含む)。人の依頼の run は依頼者。自動化の run
// は、人に戻すか成功を知らせるなら連絡先(いなければ誰も)、ほかは誰もメンションしない(依頼者のサービスアカウントには知らせない)。
// 流れの中の run は、流れの依頼者への宛て方(flowMention)に従う。流れを読めなくても run は終えられるよう、失敗はログに残して
// 依頼者をメンションする(droppedInFlow と同じ)。
func (e *Executor) endMention(ctx context.Context, r agentrun.Run, auto automatedEnd) string {
	switch {
	case r.IsAutomated() && auto.contact != (user.ID{}):
		return mentionRequester(auto.contact)
	case r.IsAutomated():
		return ""
	case r.InFlow():
		f, err := e.repo.FindFlow(ctx, r.Flow)
		var mention string
		if err == nil {
			mention, err = e.flowMention(ctx, f)
		}
		if err == nil {
			return mention
		}
		slog.Warn("agent run: read requester of review flow failed", "run", r.ID.String(), "error", err.Error())
	}
	return mentionRequester(r.Requester)
}

// flowMention は流れ f の依頼者に宛てるメンション(後ろの空白を含む)。自動化の run が始めた流れでは、依頼者はサービス
// アカウントなので、誰もメンションしない(流れの終わりに連絡先に知らせるのは flowContactFor)。始めた run が無ければ依頼者を
// メンションする。
func (e *Executor) flowMention(ctx context.Context, f agentrun.ReviewFlow) (string, error) {
	trigger, err := e.flowTrigger(ctx, f)
	if err != nil || trigger.IsAutomated() {
		return "", err
	}
	return mentionRequester(f.Requester), nil
}

// flowTrigger は流れ f を始めた run を読む。無ければゼロ値(自動化の run ではなく、Run.LeftProject はいつも真になるので、見回りは
// 流れを続けない)。run の行は消さないので、実際には無くならない。
func (e *Executor) flowTrigger(ctx context.Context, f agentrun.ReviewFlow) (agentrun.Run, error) {
	trigger, err := e.repo.Find(ctx, f.Trigger)
	if errors.Is(err, domain.ErrNotFound) {
		return agentrun.Run{}, nil
	}
	return trigger, err
}

// removeSandbox は run の作業場所を消す。失敗はログだけにする(掃除の Sweeper が拾う)。
func (e *Executor) removeSandbox(ctx context.Context, id agentrun.ID) {
	if e.sandbox == nil {
		return
	}
	if err := e.sandbox.Remove(ctx, id); err != nil {
		slog.Warn("agent run: sandbox remove failed", "run", id.String(), "error", err.Error())
	}
}

// emptyReplyText は最後の応答に文が無いときに、代わりに書く文。
const emptyReplyText = "作業を終えました。"

// endComments は終わりの理由ごとのコメントの文。中止の理由は、コメントする blocked・review_unavailable・task_moved のほかは無い。
var endComments = map[agentrun.EndReason]func(r agentrun.Run, info endInfo) string{
	agentrun.ReasonCompleted: func(_ agentrun.Run, info endInfo) string {
		if strings.TrimSpace(info.text) == "" {
			return emptyReplyText
		}
		return info.text
	},
	agentrun.ReasonTokenLimit: func(r agentrun.Run, _ endInfo) string {
		return fmt.Sprintf("トークンの上限(%d)に達したので、作業を止めました。", r.TokenLimit.Int64())
	},
	agentrun.ReasonTimeLimit: func(agentrun.Run, endInfo) string {
		return "時間の上限(2 時間)に達したので、作業を止めました。"
	},
	agentrun.ReasonAuthFailed: func(agentrun.Run, endInfo) string {
		return "Anthropic への認証に失敗したため、作業できませんでした。relaydesk の運用者に、Workload Identity Federation の設定を確かめるよう頼んでください。"
	},
	agentrun.ReasonRefusal: func(_ agentrun.Run, info endInfo) string {
		category := info.category
		if category == "" {
			category = "不明"
		}
		return fmt.Sprintf("モデルがこの依頼への応答を断ったため、作業を止めました(分類: %s)。", category)
	},
	agentrun.ReasonMaxTokens: func(agentrun.Run, endInfo) string {
		return "モデルの応答が長すぎて途中で切れたため、作業を止めました。"
	},
	agentrun.ReasonProviderError: func(agentrun.Run, endInfo) string {
		return "モデルの API の呼び出しが続けて失敗したため、作業を止めました。"
	},
	agentrun.ReasonRequesterLostAccess: func(r agentrun.Run, info endInfo) string {
		if r.IsAutomated() {
			return "自動修正の設定がオフになったか、自動化がこのタスクを編集できなくなったため、作業を止めました。"
		}
		if info.midRun {
			return "依頼した人がこのタスクを編集できなくなったため、作業を止めました。"
		}
		return "依頼した人がこのタスクを編集できなくなったため、作業しませんでした。"
	},
	agentrun.ReasonBudgetExhausted: func(_ agentrun.Run, info endInfo) string {
		return fmt.Sprintf("ワークスペースの今月のトークンの予算(%d)を使い切ったため、作業を止めました。", info.budget.Int64())
	},
	agentrun.ReasonSandboxLost: func(agentrun.Run, endInfo) string {
		return "作業場所(サンドボックス)が合わせて 2 回消えたため、作業を止めました。"
	},
	agentrun.ReasonInternalError: func(agentrun.Run, endInfo) string {
		return "relaydesk の内部のエラーで作業を続けられなくなったため、作業を止めました。"
	},
	agentrun.ReasonBlocked: func(_ agentrun.Run, info endInfo) string {
		return blockedText(info.blockers)
	},
	agentrun.ReasonReviewUnavailable: func(_ agentrun.Run, info endInfo) string {
		return info.unavailable
	},
	agentrun.ReasonTaskMoved: func(_ agentrun.Run, info endInfo) string {
		done := "作業しませんでした"
		if info.midRun {
			done = "作業を止めました"
		}
		return "タスクが別のプロジェクトへ移されたため、" + done + "。必要なら、もう一度エージェントをメンションしてください。"
	},
}

// blockedText は終わっていない前提 b が残っているので着手しなかったことの文。ほかのプロジェクトの前提は件数だけを出す。
func blockedText(b apptask.OpenBlockers) string {
	var s strings.Builder
	s.WriteString("前提のタスクが終わっていないので、着手していません。\n\n")
	for _, x := range b.Same {
		fmt.Fprintf(&s, "- %s %s(%s)\n", x.Key, escapeMarkdown(x.Title.String()), escapeMarkdown(x.Status.String()))
	}
	if b.Others > 0 {
		fmt.Fprintf(&s, "- ほかのプロジェクトのタスク %d 件\n", b.Others)
	}
	s.WriteString("\nすべて完了したら、もう一度メンションしてください。")
	if b.Canceled {
		s.WriteString("キャンセルされた前提は、関連を外すか見直してください。")
	}
	s.WriteString("\n質問や調査だけなら、Explore モードで頼めます。")
	return s.String()
}

// mentionRequester は本文の先頭に付ける依頼者 u のメンション(後ろの空白を含む)。
func mentionRequester(u user.ID) string {
	return "<@user:" + uuid.UUID(u).String() + "> "
}

// endBody は終わりのコメントの本文。先頭にメンション mention(endMention)を、最後に after を付け、本文の上限を超えれば理由の文
// だけを切って「…」を足す。
func endBody(mention string, r agentrun.Run, reason agentrun.EndReason, info endInfo, after string) (comment.Body, error) {
	text, ok := endComments[reason]
	if !ok {
		return comment.Body{}, fmt.Errorf("no end comment for agent run end reason %q", reason)
	}
	return limitedBody(mention, text(r, info), after)
}

// droppedInputText は、渡せない依頼(usableInputs)を除いたことをモデルに伝える文。質問の結果の「返事が届きました」だけが残って、
// 返事の中身を推測させないため。
const droppedInputText = "この間に届いた依頼や返信のうち、書いた人がこのタスクを編集できなくなったものは渡しません。その内容を推測して作業しないでください。"

// usableInputs は依頼 inputs のうち、書き手が有効で、まだタスクを書けるもの(userCanWrite)を返す。run の依頼者とは別の人も
// メンションや返信で依頼を足せるので、モデルに渡す直前に書き手ごとに確かめる。
func (e *Executor) usableInputs(ctx context.Context, r agentrun.Run, inputs []agentrun.Input) ([]agentrun.Input, error) {
	var out []agentrun.Input
	for _, in := range inputs {
		ok, err := e.userCanWrite(ctx, r, in.Author)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, in)
		}
	}
	return out, nil
}

// pendingAuthorsText は、依頼者が書けなくなったか、タスクが移されて終える run r に、まだ渡していない依頼を足した有効な人(usableInputs)へ、頼み直しが
// 要ることを伝える文(前の空行を含む)。いなければ空。依頼者(自動化の run ではサービスアカウント)は含めない。
func (e *Executor) pendingAuthorsText(ctx context.Context, r agentrun.Run) (string, error) {
	pending, err := e.repo.PendingInputs(ctx, r.ID)
	if err != nil {
		return "", err
	}
	usable, err := e.usableInputs(ctx, r, pending)
	if err != nil {
		return "", err
	}
	var mentions string
	for _, in := range usable {
		if m := mentionRequester(in.Author); in.Author != r.Requester && !strings.Contains(mentions, m) {
			mentions += m
		}
	}
	if mentions == "" {
		return "", nil
	}
	return "\n\n" + mentions + "続けて届いた依頼には対応していません。必要なら、もう一度エージェントをメンションしてください。", nil
}

// promptTexts は依頼 inputs をモデルに渡す文にする。書き手と本文のメンションの表示名を引く。taskKey は最初の依頼
// (Seq が 0)の文にだけ入る。
func (e *Executor) promptTexts(ctx context.Context, r agentrun.Run, inputs []agentrun.Input, taskKey string) ([]string, error) {
	var ps []principal.Principal
	var ts []team.ID
	for _, in := range inputs {
		mps, mts := mentionTargets(in.Body)
		ps = append(append(ps, in.Author.Principal()), mps...)
		ts = append(ts, mts...)
	}
	people, teams, err := e.names.Names(ctx, r.WorkspaceID, ps, ts)
	if err != nil {
		return nil, err
	}
	texts := make([]string, 0, len(inputs))
	for _, in := range inputs {
		author, ok := people[in.Author.Principal()]
		if !ok {
			author = unknownName
		}
		texts = append(texts, PromptText(in, author, taskKey, people, teams))
	}
	return texts, nil
}

// changed は run の変化の合図を、タスクの今のプロジェクトへ出す(コミットの後に届く)。タスクが移されていても、
// 移った先のプロジェクトを見ている人に届くよう、可視性で絞らずに今のプロジェクトを引く(配信先は合図を受けた側が、
// そのプロジェクトを読める人に絞る)。タスクが無ければ出さない。トランザクションの中で呼ぶ。
func (e *Executor) changed(ctx context.Context, r agentrun.Run) error {
	pid, err := e.taskProjects.CurrentProject(ctx, r.WorkspaceID, r.TaskID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	e.events.Publish(ctx, app.AgentRunChanged{WorkspaceID: r.WorkspaceID, ProjectID: pid, TaskID: r.TaskID, RunID: r.ID})
	return nil
}

// assistantTurn は assistant の手の Content。Provider の応答の JSON(Message)をそのまま持ち、再開したときに続きを
// 決めるための止まった理由・道具の呼び出し・テキスト・断られた分類を添える(Provider の JSON を app で解釈しないため)。
// LLM に送るのは Message だけ。
type assistantTurn struct {
	Message         json.RawMessage `json:"message"`
	Stop            Stop            `json:"stop"`
	ToolCalls       []ToolCall      `json:"toolCalls,omitempty"`
	Text            string          `json:"text,omitempty"`
	RefusalCategory string          `json:"refusalCategory,omitempty"`
}

// encodeTurn は応答を assistantTurn にする。空の道具の入力(引数の無い道具)は、JSON にできないので {} にする
// (道具は空の入力を {} として読む)。
func encodeTurn(reply Reply) (json.RawMessage, error) {
	calls := make([]ToolCall, 0, len(reply.ToolCalls))
	for _, c := range reply.ToolCalls {
		if len(bytes.TrimSpace(c.Input)) == 0 {
			c.Input = json.RawMessage(`{}`)
		}
		calls = append(calls, c)
	}
	b, err := json.Marshal(assistantTurn{
		Message: reply.Message, Stop: reply.Stop, ToolCalls: calls, Text: reply.Text, RefusalCategory: reply.RefusalCategory,
	})
	if err != nil {
		return nil, fmt.Errorf("encode assistant turn: %w", err)
	}
	return b, nil
}

// sanitizeTurn は JSON の content の文字列から NUL を除き、対のないサロゲートを U+FFFD にする。jsonb は \u0000 と
// 対のないサロゲートのエスケープ(\ud83d など)を受け付けないので、モデルの応答(道具の入力など)にあると手を保存できず、
// 次の回に同じ LLM の呼び出しを、使用量を記録しないまま繰り返してしまう。デコードして(encoding/json が対のない
// サロゲートを U+FFFD にする)エンコードし直すので、エスケープしたバックスラッシュ(\\ud83d)の中身は変えない。
func sanitizeTurn(content json.RawMessage) (json.RawMessage, error) {
	if !bytes.Contains(content, []byte(`\u0000`)) && !surrogateEscape.Match(content) {
		return content, nil
	}
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("decode assistant turn: %w", err)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(withoutNUL(v)); err != nil {
		return nil, fmt.Errorf("encode assistant turn: %w", err)
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// surrogateEscape はサロゲートのエスケープ(\ud800〜\udfff。大文字小文字を問わない)。sanitizeTurn がデコードし直すかの
// 早道の判定に使う(対になったものや、エスケープしたバックスラッシュに続くものにも当たるが、デコードし直しても中身は変わらない)。
var surrogateEscape = regexp.MustCompile(`(?i)\\ud[89a-f]`)

// withoutNUL は JSON の値 v の中の文字列(キーを含む)から NUL を除く。
func withoutNUL(v any) any {
	switch x := v.(type) {
	case string:
		return strings.ReplaceAll(x, "\x00", "")
	case []any:
		for i := range x {
			x[i] = withoutNUL(x[i])
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[strings.ReplaceAll(k, "\x00", "")] = withoutNUL(e)
		}
		return out
	}
	return v
}

func decodeTurn(raw json.RawMessage) (assistantTurn, error) {
	var t assistantTurn
	if err := json.Unmarshal(raw, &t); err != nil {
		return assistantTurn{}, fmt.Errorf("decode assistant turn: %w", err)
	}
	return t, nil
}
