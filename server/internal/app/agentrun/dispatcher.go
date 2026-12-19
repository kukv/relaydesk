package appagentrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// AgentFinder はワークスペースのエージェントを読む(infra/db の AgentRepository が満たす)。無ければ domain.ErrNotFound。
//
// 読み取りのスコープの例外: 生のワークスペース ID を受ける。Dispatcher が、メンションを書いた人の ProjectScope の
// ワークスペース(タスクのワークスペース)のエージェントだけを引くのに使う。別のワークスペースのエージェントの ID は
// 無いものとして扱う。agent の Executor も、run のワークスペースの run のエージェント(指示文に入れる名前と役割)と、
// 見回り(WatchFlows)が次に動かす、流れのワークスペースのエージェントを読むのに使う(agent は主体を持たずにスコープを
// 作れない)。読んだ値を利用者に返さない。Service.UpdateReviewSettings も、管理者のスコープで権限を確かめた後に、そのワークスペースで、
// レビュー役に選ぶエージェントがあるかを確かめるのに呼ぶ(別のワークスペースのエージェントは無いものとして ErrValidation)。
// Dispatcher.StartAutomation も、worker の自動修正の処理がサービスアカウントのスコープでタスクを用意した後に、タスクの
// ワークスペースで、設定のエージェントを引くのに呼ぶ。
type AgentFinder interface {
	Find(ctx context.Context, ws workspace.ID, id agent.ID) (agent.Agent, error)
}

// ProjectReader はプロジェクトを読む(appproject.Repository が満たす)。
type ProjectReader interface {
	Find(ctx context.Context, scope access.WorkspaceScope, id project.ID) (project.Project, error)
}

// DispatcherDeps は Dispatcher が使うもの。
type DispatcherDeps struct {
	Repo     Repository
	Agents   AgentFinder
	Projects ProjectReader
	Events   app.Publisher
	Now      func() time.Time
}

// Dispatcher はタスクの本文・コメントのエージェントのメンションから run を立てる(実行中の run があれば依頼を足す)。
// 質問への返信からも依頼を足し、依頼を足した run が確認待ちなら再開する。タスクを消すときは確認待ちの run を終える。
// apptask・appcomment が、書き込みと同じトランザクションの中で呼ぶ。自動化の run は StartAutomation で立てる。
type Dispatcher struct {
	repo     Repository
	agents   AgentFinder
	projects ProjectReader
	events   app.Publisher
	now      func() time.Time
}

func NewDispatcher(d DispatcherDeps) *Dispatcher {
	return &Dispatcher{repo: d.Repo, agents: d.Agents, projects: d.Projects, events: d.Events, now: d.Now}
}

// Mentioned は人 by がタスク t の本文・コメント(出どころ src、本文 body)で書いたメンション ms のうち、エージェントの
// メンションごとに、run を立てるか実行中の run に依頼を足す。人でない行為者(ルール・エージェント・GitHub)なら
// 何もしない。エージェントが無い(別のワークスペースのものを含む)・エージェントがプロジェクトを見られないなら、
// そのメンションは飛ばす。呼び出し元が ps で PermTaskWrite を確かめた後、同じトランザクションの中で呼ぶ。
// overrides はエージェントごとのこの依頼だけの指定で、新しく立てる run にだけ使う(メンションの無いエージェントの
// 指定は使わない)。nil なら指定なし。モードの指定が無ければ、コメントのメンションならワークスペースのレビュー役は review、ほかは
// (本文のメンションはレビュー役も)edit で立てる(既定は指定に数えない)。実行中の run があるエージェントに指定があれば、
// run の値は変えられないので黙って依頼を足さずに ErrConflict を返す(呼び出し元のトランザクションが巻き戻り、コメントも作らない)。
// 依頼を足した run が確認待ちなら再開する。
//
// ロック順: run の行はタスク・コメントの後に押さえる。複数のエージェントは ID の昇順に 1 つずつ処理する(Commented も同じ)。
// 別の順でメンションした 2 つの書き込みが、互いの run の行(同じタスク・エージェントの実行中の run の一意)を
// 逆の順に待ってデッドロックしないため。
func (d *Dispatcher) Mentioned(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, ms []mention.Mention, src agentrun.Source, body string, overrides map[agent.ID]agentrun.Override) error {
	if !by.Kind.IsUser() {
		return nil
	}
	ids := agentIDs(ms)
	if len(ids) == 0 {
		return nil
	}
	req, err := d.newRequest(ctx, ps, by, t, body, overrides)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := d.mention(ctx, req, id, src); err != nil {
			return err
		}
	}
	return nil
}

// Commented は人のコメント c から run を動かす。質問のスレッドへの返信なら、その run に依頼を足す(確認待ちなら再開する)。
// c のメンションは Mentioned と同じに扱い、質問したエージェントもメンションしていれば依頼は 1 件だけ足す。終わった run の
// 質問への返信は、メンションがなければ何もしない。呼び出し元の条件・overrides・ロック順は Mentioned と同じ。
func (d *Dispatcher) Commented(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment, overrides map[agent.ID]agentrun.Override) error {
	if !by.Kind.IsUser() {
		return nil
	}
	mentioned := agentIDs(mention.Parse(c.Body.String()))
	var q agentrun.Question
	var asked bool
	if c.HasParent {
		var err error
		q, err = d.repo.QuestionByComment(ctx, t.WorkspaceID, c.ParentID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		asked = err == nil
	}
	ids := mentioned
	if asked && !slices.Contains(mentioned, q.AgentID) {
		ids = append(slices.Clone(mentioned), q.AgentID)
		sortAgentIDs(ids)
	}
	if len(ids) == 0 {
		return nil
	}
	req, err := d.newRequest(ctx, ps, by, t, c.Body.String(), overrides)
	if err != nil {
		return err
	}
	for _, id := range ids {
		isMentioned := slices.Contains(mentioned, id)
		if asked && id == q.AgentID {
			added, err := d.reply(ctx, req, q, isMentioned)
			if err != nil {
				return err
			}
			if added || !isMentioned {
				continue
			}
		}
		if err := d.mention(ctx, req, id, agentrun.SourceComment); err != nil {
			return err
		}
	}
	return nil
}

// TaskDeleted は消すタスク t の確認待ちの run を task_unavailable で中止にする(返事が来なくなり、残すと終わらないため)。
// ほかの run は agent が終える。タスクを FOR UPDATE で押さえたトランザクションの中で、タスクを消せると確かめた後に呼ぶ。
func (d *Dispatcher) TaskDeleted(ctx context.Context, t task.Task) error {
	runs, err := d.repo.LockWaitingReply(ctx, t.ID)
	if err != nil {
		return err
	}
	for _, r := range runs {
		ended, err := r.End(agentrun.ReasonTaskUnavailable, d.now())
		if err != nil {
			return err
		}
		if err := d.repo.Save(ctx, ended); err != nil {
			return err
		}
		d.changed(ctx, t, r.ID)
	}
	return nil
}

// StartAutomation は自動化(Renovate の CI の失敗の自動修正)の run を立てる。タスク t のエージェント a の、依頼者を
// サービスアカウント requester にした edit の run(agentrun.NewAutomated)を、依頼文 body をそのまま出どころ
// SourceAutomation の最初の依頼にして足す。トークンの上限はタスクのワークスペースの設定。エージェントが無ければ
// ErrNotFound、同じタスク・エージェントの終わっていない run があって立てられなければ ErrConflict(呼び出し元の
// トランザクションが巻き戻る)。worker の自動修正の処理(appautofix.AutofixProcessor)だけが、サービスアカウントのスコープでタスクを
// 用意した同じトランザクションの中で呼ぶ。エージェントがプロジェクトを見られることは、呼び出し元が設定の警告で確かめる。
//
// CreateRun の呼び出し元の例外: メンションの無い run を立てる。依頼者は人ではなくサービスアカウントで、依頼文は固定の文
// (外部の文を入れない)。
func (d *Dispatcher) StartAutomation(ctx context.Context, t task.Task, a agent.ID, requester user.ID, body string) error {
	found, err := d.agents.Find(ctx, t.WorkspaceID, a)
	if err != nil {
		return err
	}
	settings, err := d.repo.Settings(ctx, t.WorkspaceID)
	if err != nil {
		return err
	}
	r := agentrun.NewAutomated(t, found, requester, settings.RunTokenLimit)
	created, err := d.repo.CreateRun(ctx, r, body, requester, agentrun.SourceAutomation)
	if err != nil {
		return err
	}
	if !created {
		return fmt.Errorf("%w: the agent already has an active run on the task", domain.ErrConflict)
	}
	d.changed(ctx, t, r.ID)
	return nil
}

// request は人の書き込み 1 つ(タスク task の本文かコメント)が run に渡す依頼。project は task の今のプロジェクト、limit は
// 新しく立てる run のトークンの上限。
type request struct {
	task      task.Task
	project   project.Project
	limit     agentrun.TokenLimit
	author    user.ID
	body      string
	overrides map[agent.ID]agentrun.Override
	// reviewer はワークスペースのレビュー役(ゼロ値はなし)。モードの指定が無いコメントのメンションの既定のモードを決める。
	reviewer agent.ID
}

func (d *Dispatcher) newRequest(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, body string, overrides map[agent.ID]agentrun.Override) (request, error) {
	p, err := d.projects.Find(ctx, ps.Workspace(), t.ProjectID)
	if err != nil {
		return request{}, err
	}
	settings, err := d.repo.Settings(ctx, t.WorkspaceID)
	if err != nil {
		return request{}, err
	}
	return request{task: t, project: p, limit: settings.RunTokenLimit, author: user.ID(by.Principal.ID), body: body, overrides: overrides, reviewer: settings.Reviewer}, nil
}

// mention はメンションされたエージェント id の run を立てるか、実行中の run に依頼を足す。
func (d *Dispatcher) mention(ctx context.Context, req request, id agent.ID, src agentrun.Source) error {
	t := req.task
	a, err := d.agents.Find(ctx, t.WorkspaceID, id)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !req.project.VisibleTo(a.Principal(), nil) {
		return nil
	}
	o := req.overrides[a.ID]
	// モードの指定が無ければ、コメントでメンションしたレビュー役は review、ほかは edit で始める。本文のメンションを分けるのは、
	// 新しいタスクにはレビューする PR が無く、モードを選ぶ欄も無いため。既定は新しく立てる run にだけ入れ、o には書かない
	// (o.Given() は、動いている run の値を変える依頼かを決めるので、既定で true にしてはいけない)。
	started := o
	if started.Mode == "" && src.IsComment() && a.ID == req.reviewer {
		started.Mode = agentrun.ModeReview
	}
	runID, created, err := d.repo.CreateOrAppend(ctx, agentrun.New(t, a, req.author, req.limit, started), req.body, req.author, src)
	if err != nil {
		return err
	}
	if !created {
		if o.Given() {
			return overrideConflict(string(a.Name))
		}
		r, err := d.repo.FindForUpdate(ctx, runID)
		if err != nil {
			return err
		}
		if err := d.resume(ctx, r); err != nil {
			return err
		}
	}
	d.changed(ctx, t, runID)
	return nil
}

// reply は質問 q をした run に返信を依頼として足し、足したら true を返す。run が終わっているか別のタスクのものなら何もせずに
// false。どちらも run を押さえてから確かめる。mentioned は返信が q のエージェントもメンションしていること(指定は
// そのときだけ見る)。
func (d *Dispatcher) reply(ctx context.Context, req request, q agentrun.Question, mentioned bool) (bool, error) {
	r, err := d.repo.FindForUpdate(ctx, q.RunID)
	if err != nil {
		return false, err
	}
	if r.TaskID != req.task.ID || !r.State.IsActive() {
		return false, nil
	}
	if mentioned && req.overrides[q.AgentID].Given() {
		return false, overrideConflict(uuid.UUID(q.AgentID).String())
	}
	if err := d.repo.AppendInput(ctx, r.ID, req.body, req.author, agentrun.SourceReply); err != nil {
		return false, err
	}
	if err := d.resume(ctx, r); err != nil {
		return false, err
	}
	d.changed(ctx, req.task, r.ID)
	return true, nil
}

// resume は依頼を足した run r が確認待ちなら、実行中に戻し、待っていた ask_question か propose_subtasks の結果を保存する。
// 確認待ちでなければ何もしない。r は FOR UPDATE で押さえて読んだもの。質問の記録が無ければ、ただの質問として扱う。
func (d *Dispatcher) resume(ctx context.Context, r agentrun.Run) error {
	if !r.State.IsWaitingReply() {
		return nil
	}
	wait := r.ReplyWait
	q, err := d.repo.QuestionByComment(ctx, r.WorkspaceID, wait.CommentID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	tool, content := toolAskQuestion, replyArrivedText
	if q.IsProposal() {
		tool, content = toolProposeSubtasks, proposalReplyText
	}
	resumed, err := r.ResumeFromReply(d.now())
	if err != nil {
		return err
	}
	if err := d.repo.Save(ctx, resumed); err != nil {
		return err
	}
	return d.repo.SaveToolResult(ctx, agentrun.ToolResult{
		RunID: r.ID, StepSeq: wait.StepSeq, ToolUseID: wait.ToolUseID, Tool: tool,
		Content: content, Summary: "返事が届いた",
	})
}

// changed は run の変化の合図を、押さえているタスク t の今のプロジェクトへ出す。
func (d *Dispatcher) changed(ctx context.Context, t task.Task, id agentrun.ID) {
	d.events.Publish(ctx, app.AgentRunChanged{WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID, TaskID: t.ID, RunID: id})
}

// overrideConflict は動いている run のあるエージェント name への指定を断るエラー。
func overrideConflict(name string) error {
	return fmt.Errorf("%w: エージェント %s には実行中の run があるので、この依頼だけのモデル・effort・モードは指定できません",
		domain.ErrConflict, name)
}

// agentIDs はメンションのうちエージェントの ID を、重複を除いて ID のバイト順の昇順に返す。
func agentIDs(ms []mention.Mention) []agent.ID {
	var ids []agent.ID
	for _, m := range ms {
		if m.Kind.IsAgent() && !slices.Contains(ids, agent.ID(m.ID)) {
			ids = append(ids, agent.ID(m.ID))
		}
	}
	sortAgentIDs(ids)
	return ids
}

// sortAgentIDs は ids を ID のバイト順の昇順に並べる(run の行を押さえる順)。
func sortAgentIDs(ids []agent.ID) {
	slices.SortFunc(ids, func(a, b agent.ID) int {
		x, y := uuid.UUID(a), uuid.UUID(b)
		return bytes.Compare(x[:], y[:])
	})
}
