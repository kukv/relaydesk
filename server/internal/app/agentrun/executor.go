package appagentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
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
	Run(ctx context.Context, r agentrun.Run, call ToolCall) (agentrun.ToolResult, error)
}

// Starter は run を始めるときのタスクの側の操作(apptask.Service が満たす)。
type Starter interface {
	StartAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) error
	ReadAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) (apptask.TaskView, []task.Task, error)
}

// TaskProjectFinder はタスクの今の所属プロジェクトを引く(infra/db の TaskRepository が満たす)。
//
// 読み取りのスコープの例外: 可視性で絞らず、生のワークスペース ID とタスクの ID で引く。Executor が run の変化の合図の
// 宛先を決めるのと、step で依頼者が書けなくなったときにタスクが消されたかを見分けるのにだけ使う(配信先は合図を受けた側が、そのプロジェクトを読める人に絞る)。読んだ値を利用者に返さない。
type TaskProjectFinder interface {
	// CurrentProject はワークスペース ws のタスク id の今の所属プロジェクトを返す。タスクが無ければ ErrNotFound。
	CurrentProject(ctx context.Context, ws workspace.ID, id task.ID) (project.ID, error)
}

// Poster はエージェントとしてコメントを書く(appcomment.Service が満たす)。
type Poster interface {
	PostAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body) (appcomment.CommentRecord, error)
}

// RequesterChecker は依頼者がタスクを編集できるかを確かめる(apptask.Service が満たす)。見えなければ false。
type RequesterChecker interface {
	CanWrite(ctx context.Context, u user.ID, ws workspace.ID, t task.ID) (bool, error)
}

// SavepointRunner はトランザクションと、その中の SAVEPOINT を張る(infra/db の Tx が満たす)。
type SavepointRunner interface {
	app.TxRunner
	// InSavepoint は ctx のトランザクションの中で SAVEPOINT を置いて fn を呼ぶ。fn がエラーを返したら SAVEPOINT まで
	// 巻き戻してそのエラーを返し、外側のトランザクションは続けられる。トランザクションの外で呼ぶとエラー。
	InSavepoint(ctx context.Context, fn func(ctx context.Context) error) error
}

// ExecutorDeps は Executor が使うもの。Sleep は一時的な失敗の後に待つ(ctx が終われば ctx のエラー)。WatchEvery は
// LLM を呼ぶ間に run の状態を読み直す間隔。
type ExecutorDeps struct {
	Repo         Repository
	Provider     Provider
	Tools        ToolRunner
	Agents       AgentFinder
	Tasks        Starter
	Comments     Poster
	Requesters   RequesterChecker
	TaskProjects TaskProjectFinder
	Names        NameResolver
	Tx           SavepointRunner
	Events       app.Publisher
	Now          func() time.Time
	Sleep        func(ctx context.Context, d time.Duration) error
	WatchEvery   time.Duration
}

// Executor は run を 1 手ずつ進める。会話は手ごとに保存し、保存した手から続ける(worker が止まっても再開できる)。
// LLM はトランザクションの外で呼ぶ。タスク・コメントを変えるトランザクションでは、タスクの側の操作を先にしてから run の
// 行を FOR UPDATE で押さえ(ロック順)、run が終わっていれば(中止されていれば)トランザクションごと巻き戻す。
type Executor struct {
	repo         Repository
	provider     Provider
	tools        ToolRunner
	agents       AgentFinder
	tasks        Starter
	comments     Poster
	requesters   RequesterChecker
	taskProjects TaskProjectFinder
	names        NameResolver
	tx           SavepointRunner
	events       app.Publisher
	now          func() time.Time
	sleep        func(ctx context.Context, d time.Duration) error
	watchEvery   time.Duration
}

func NewExecutor(d ExecutorDeps) *Executor {
	return &Executor{
		repo: d.Repo, provider: d.Provider, tools: d.Tools, agents: d.Agents, tasks: d.Tasks, comments: d.Comments,
		requesters: d.Requesters, taskProjects: d.TaskProjects, names: d.Names, tx: d.Tx, events: d.Events, now: d.Now,
		sleep: d.Sleep, watchEvery: d.WatchEvery,
	}
}

// retryDelays は一時的な失敗の後に呼び直すまでの間。最初の呼び出しの後、この数だけ呼び直し、それも失敗したら
// provider_error で失敗にする。
var retryDelays = []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second, 300 * time.Second}

var (
	// errHalt はこの goroutine を止める合図。run が終わっていた(中止された)か、別の台が同じ手を進めた。
	// トランザクションの中で返して巻き戻し、Run は nil で戻る。
	errHalt = errors.New("agent run: halted")
	// errPending は完了させようとしたら、たまった追加の依頼があった合図。完了のトランザクションを巻き戻す。
	errPending = errors.New("agent run: pending inputs")
	// errRunEnded は LLM の呼び出しの間に run が終わったか時間の上限を過ぎ、watcher が呼び出しを取り消したこと。
	errRunEnded = errors.New("agent run: ended during the call")
	// errToolFailed は道具の結果が is_error だった合図。SAVEPOINT まで巻き戻して道具の書き込みを消す(結果は保存する)。
	errToolFailed = errors.New("agent run: tool failed")
)

// Ready は進める run(待機・実行中)を limit 件まで返す。ワークスペースごとの同時実行数の内で、ワークスペースの間で
// 公平に選ぶ(Repository.Ready)。
func (e *Executor) Ready(ctx context.Context, limit int) ([]agentrun.ID, error) {
	return e.repo.Ready(ctx, limit)
}

// Run は run id を、終わるか ctx が終わるまで進める。ctx が終わったら ctx のエラーを返し、run は running のまま
// (次に呼んだときに保存した手から続ける)。別の台が同じ run を進めていたら nil で戻る。DB の失敗などそのほかの
// エラーは、ログに run の ID とエラーの文だけを出して返す(run は running のまま)。
func (e *Executor) Run(ctx context.Context, id agentrun.ID) error {
	err := e.run(ctx, id)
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

// start は待機の run を始める。依頼者が書けなければ requester_lost_access で、今月の使用量に最初の呼び出しの見積りを
// 足すとワークスペースの予算を超えるなら budget_exhausted で終える。エージェントがタスクを書けなければ task_unavailable
// で中止にする。エージェントを担当者に足して進行中にし、たまった依頼を prompt の手にする。
func (e *Executor) start(ctx context.Context, r agentrun.Run) error {
	ok, err := e.requesters.CanWrite(ctx, r.Requester, r.WorkspaceID, r.TaskID)
	if err != nil {
		return err
	}
	if !ok {
		return e.end(ctx, r, agentrun.ReasonRequesterLostAccess, endInfo{})
	}
	if stopped, err := e.overBudget(ctx, r, nil); stopped || err != nil {
		return err
	}
	err = e.tx.InTx(ctx, func(ctx context.Context) error {
		if err := e.tasks.StartAsAgent(ctx, r, r.TaskID); err != nil {
			return unavailable(err)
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
		texts, err := e.promptTexts(ctx, cur, pending, v.Key.String())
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
		if cur, err = cur.Start(e.now()); err != nil {
			return err
		}
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		return e.changed(ctx, cur)
	})
	if errors.Is(err, ErrTaskUnavailable) {
		return e.end(ctx, r, agentrun.ReasonTaskUnavailable, endInfo{})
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

// step は実行中の run を 1 手進める。何をするかは run の行と最後の手だけで決める(どこで止まっても同じ判断で続ける)。
// 初めに、依頼者がまだタスクを書けるかを確かめる(道具の実行と完了の書き込みの前にも効くように、毎回)。書けないとき、
// タスクが消されていれば task_unavailable で中止にし、あれば requester_lost_access で終える。
func (e *Executor) step(ctx context.Context, r agentrun.Run) error {
	ok, err := e.requesters.CanWrite(ctx, r.Requester, r.WorkspaceID, r.TaskID)
	if err != nil {
		return err
	}
	if !ok {
		// タスクが消されていたら、依頼者の権限ではなくタスクが無いことを理由に中止にする(コメントしない)。
		if _, err := e.taskProjects.CurrentProject(ctx, r.WorkspaceID, r.TaskID); errors.Is(err, domain.ErrNotFound) {
			return e.end(ctx, r, agentrun.ReasonTaskUnavailable, endInfo{})
		} else if err != nil {
			return err
		}
		return e.end(ctx, r, agentrun.ReasonRequesterLostAccess, endInfo{midRun: true})
	}
	if r.Overdue(e.now()) {
		return e.end(ctx, r, agentrun.ReasonTimeLimit, endInfo{})
	}
	if r.OverLimit() {
		return e.end(ctx, r, agentrun.ReasonTokenLimit, endInfo{})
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
		if r.WouldExceedLimit(agentrun.NextCallEstimate(steps, e.provider.MaxOutputTokens())) {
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
	if !budget.Exhausted(used, agentrun.NextCallEstimate(steps, e.provider.MaxOutputTokens())) {
		return false, nil
	}
	return true, e.end(ctx, r, agentrun.ReasonBudgetExhausted, endInfo{budget: budget})
}

// call は LLM を呼び、応答を assistant の手として保存する。呼び出しはトランザクションの外。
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
	reply, err := e.next(ctx, r.ID, Call{
		Model: r.Model, Effort: r.Effort, System: SystemPrompt(a, r.Mode), Tools: ToolsFor(r.Mode, e.tools.Specs()), Messages: messages,
	})
	switch {
	case err == nil:
	case errors.Is(err, errRunEnded):
		// 次の回の初めに、終わった run を読んで戻るか、時間の上限を過ぎた run を time_limit で終える。使用量は記録しない。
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
	content, err := encodeTurn(reply)
	if err != nil {
		return err
	}
	seq := steps[len(steps)-1].Seq + 1
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := e.repo.FindForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if !cur.State.IsRunning() {
			return errHalt
		}
		if err := e.appendStep(ctx, agentrun.Step{RunID: r.ID, Seq: seq, Kind: agentrun.StepAssistant, Content: content, Usage: reply.Usage}); err != nil {
			return err
		}
		cur = cur.Record(reply.Usage)
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		// 月の使用量は run とは別の表に足す(run や手の行が消えても戻らない)。
		if err := e.repo.AddMonthlyUsage(ctx, cur.WorkspaceID, agentrun.UsageMonth(e.now()), reply.Usage); err != nil {
			return err
		}
		return e.changed(ctx, cur)
	})
}

// next は Provider を呼ぶ。一時的な失敗なら retryDelays の間を空けて呼び直す。呼ぶ間(待つ間も)は watcher が
// watchEvery ごとに run を読み、終わっているか時間の上限を過ぎていれば呼び出しを取り消して errRunEnded を返す
// (返らない呼び出しも 2 時間の上限で止める)。
func (e *Executor) next(ctx context.Context, id agentrun.ID, c Call) (Reply, error) {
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
		reply, err := e.provider.Next(callCtx, c)
		if err == nil {
			return reply, nil
		}
		if s := stopped(); s != nil {
			return Reply{}, s
		}
		if !errors.Is(err, ErrTransient) || attempt == len(retryDelays) {
			return Reply{}, err
		}
		if err := e.sleep(callCtx, retryDelays[attempt]); err != nil {
			if s := stopped(); s != nil {
				return Reply{}, s
			}
			return Reply{}, err
		}
	}
}

// watch は ctx が終わるまで watchEvery ごとに run を読み、終わっているか時間の上限を過ぎていれば cancel を呼ぶ。
func (e *Executor) watch(ctx context.Context, id agentrun.ID, cancel context.CancelFunc) {
	t := time.NewTicker(e.watchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r, err := e.repo.Find(ctx, id)
			if err == nil && (r.State.IsEnded() || r.Overdue(e.now())) {
				cancel()
				return
			}
		}
	}
}

// runTools は最後の応答の道具のうち結果の無いものを順に、1 つずつトランザクションで動かして結果を保存する。全部
// そろったら、結果とたまった追加の依頼で tool_results の手を足す。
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
		err := e.tx.InTx(ctx, func(ctx context.Context) error {
			res, err := e.runTool(ctx, r, call)
			if err != nil {
				return err
			}
			cur, err := e.repo.FindForUpdate(ctx, r.ID)
			if err != nil {
				return err
			}
			if !cur.State.IsRunning() {
				return errHalt
			}
			res.StepSeq = seq
			if err := e.repo.SaveToolResult(ctx, res); err != nil {
				if errors.Is(err, domain.ErrConflict) {
					return errHalt
				}
				return err
			}
			return e.changed(ctx, cur)
		})
		if errors.Is(err, ErrTaskUnavailable) {
			return e.end(ctx, r, agentrun.ReasonTaskUnavailable, endInfo{})
		}
		if err != nil {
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

// runTool は道具を SAVEPOINT の中で動かす。結果が is_error なら SAVEPOINT まで巻き戻し、道具が途中まで書いたものを
// 消してから結果を返す(結果は呼び出し元が同じトランザクションで保存する)。
func (e *Executor) runTool(ctx context.Context, r agentrun.Run, call ToolCall) (agentrun.ToolResult, error) {
	if !e.allowed(r.Mode, call.Name) {
		const msg = "このモードでは使えない道具です"
		tool := truncate(call.Name, maxToolNameLength)
		return agentrun.ToolResult{
			RunID: r.ID, ToolUseID: call.ID, Tool: tool, IsError: true, Content: msg,
			Summary: truncate(tool+" が失敗: "+msg, maxSummaryLength),
		}, nil
	}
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

// allowed はモード mode の run で道具 name を動かせるかを返す。道具の定義にあって ToolsFor が除いたものは動かさない。
// 定義に無い名前は Tools.Run に任せる(知らない道具として is_error の結果になる)。
func (e *Executor) allowed(mode agentrun.Mode, name string) bool {
	specs := e.tools.Specs()
	byName := func(s ToolSpec) bool { return s.Name == name }
	return slices.ContainsFunc(ToolsFor(mode, specs), byName) || !slices.ContainsFunc(specs, byName)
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
// 結果も依頼も無ければ何もしない(空の手は API が受け付けない)。
func (e *Executor) appendUserTurn(ctx context.Context, cur agentrun.Run, seq int, outs []ToolOutput) error {
	pending, err := e.repo.PendingInputs(ctx, cur.ID)
	if err != nil {
		return err
	}
	if len(outs) == 0 && len(pending) == 0 {
		return nil
	}
	// 追加の依頼(Seq が 1 以上)の文にタスクのキーは入らない。最初の依頼は始めるときに消化済み。
	texts, err := e.promptTexts(ctx, cur, pending, "")
	if err != nil {
		return err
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
// 月の予算。midRun は始めた後に止めたこと(依頼者が編集できなくなったときの文を分ける)。
type endInfo struct {
	text     string
	category string
	budget   agentrun.MonthlyTokenBudget
	midRun   bool
}

// end は run を reason で終える。1 つのトランザクションで、reason がコメントするものならエージェントとして依頼者宛ての
// コメントを書き(エージェントがタスクを見られない・書けないなら書かずに進む。終われない run を残さないため)、run を FOR UPDATE で押さえる。既に
// 終わっていれば巻き戻す(コメントも消える)。完了のときに追加の依頼がたまっていれば巻き戻して errPending を返し、要約が
// ErrNotFound で書けなければ巻き戻して ErrTaskUnavailable を返す。
func (e *Executor) end(ctx context.Context, r agentrun.Run, reason agentrun.EndReason, info endInfo) error {
	var body comment.Body
	if reason.Comments() {
		var err error
		if body, err = endBody(r, reason, info); err != nil {
			return err
		}
	}
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		if reason.Comments() {
			_, err := e.comments.PostAsAgent(ctx, r, r.TaskID, body)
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
		if cur, err = cur.End(reason, e.now()); err != nil {
			return err
		}
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		return e.changed(ctx, cur)
	})
}

// endComments は終わりの理由ごとのコメントの文。中止の理由はコメントしないので無い。
var endComments = map[agentrun.EndReason]func(r agentrun.Run, info endInfo) string{
	agentrun.ReasonCompleted: func(_ agentrun.Run, info endInfo) string {
		if strings.TrimSpace(info.text) == "" {
			return "作業を終えました。"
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
	agentrun.ReasonRequesterLostAccess: func(_ agentrun.Run, info endInfo) string {
		if info.midRun {
			return "依頼した人がこのタスクを編集できなくなったため、作業を止めました。"
		}
		return "依頼した人がこのタスクを編集できなくなったため、作業しませんでした。"
	},
	agentrun.ReasonBudgetExhausted: func(_ agentrun.Run, info endInfo) string {
		return fmt.Sprintf("ワークスペースの今月のトークンの予算(%d)を使い切ったため、作業を止めました。", info.budget.Int64())
	},
}

// endBody は終わりのコメントの本文。先頭に依頼者のメンションを付け、本文の上限を超えれば上限の 1 文字手前で切って
// 「…」を足す。
func endBody(r agentrun.Run, reason agentrun.EndReason, info endInfo) (comment.Body, error) {
	text, ok := endComments[reason]
	if !ok {
		return comment.Body{}, fmt.Errorf("no end comment for agent run end reason %q", reason)
	}
	s := "<@user:" + uuid.UUID(r.Requester).String() + "> " + text(r, info)
	if utf8.RuneCountInString(s) > comment.MaxBodyLength {
		s = truncate(s, comment.MaxBodyLength-1) + "…"
	}
	return comment.NewBody(s)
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

func decodeTurn(raw json.RawMessage) (assistantTurn, error) {
	var t assistantTurn
	if err := json.Unmarshal(raw, &t); err != nil {
		return assistantTurn{}, fmt.Errorf("decode assistant turn: %w", err)
	}
	return t, nil
}
