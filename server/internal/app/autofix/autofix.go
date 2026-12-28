// Package appautofix は自動化の依頼(Renovate の PR の CI の失敗の自動修正)を処理するユースケース。worker の取り込みの
// ループが、積まれた依頼を読み、GitHub と DB の事実から判定し(github.DecideFix)、サービスアカウントとしてタスクを作って PR を
// 紐づけ、自動化の run を立てるか、タスクを人に戻す。appgithub・appproject・apptask・appagentrun をまたぐので、どれにも
// 入れられず(appproject が appgithub を import している)、別のパッケージに置く。
package appautofix

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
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
	// autofixBatch は Flush が 1 回で処理する依頼の上限。
	autofixBatch = 20
	// autofixBudget は Flush が次の依頼を取る時間の上限(始めてからこれを過ぎたら、残りは次の Flush に任せる)。GitHub が
	// 遅くても、同じ回の配信の取り込みを長く待たせない。
	autofixBudget = 10 * time.Second
)

// 依頼を判定する前に見送る理由(判定に要るものが無い)。
const (
	reasonNoPullRequest  = "PR の保存が無い"
	reasonNoTarget       = "自動修正の対象が無い(設定がオフ・アーカイブ済み・作業リポジトリの登録が無い)"
	reasonAccountHidden  = "サービスアカウントが設定のプロジェクトを見られない"
	reasonNoApp          = "GitHub の App かインストールが無い"
	reasonNoRemotePR     = "GitHub に PR が無い"
	reasonCannotSee      = "サービスアカウントからタスクかプロジェクトが見えなかった"
	reasonCannotWrite    = "サービスアカウントにタスク・紐づけ・コメントを書く権限が無かった"
	reasonRejectedValues = "タスク・紐づけ・コメントの値が通らなかった"
	reasonGaveUp         = "処理に失敗し続けたので諦めた"
)

// Requests は自動化の依頼と、依頼の PR・CI・紐づけを読み書きする(appgithub.Repository の一部。infra/db の
// GitHubRepository が満たす)。
//
// 読み取りのスコープの例外: どれも生の ID を受ける。worker の依頼の処理は主体を持たずスコープを作れないため。依頼の
// ワークスペースの PR だけを扱い、読んだ値を利用者に返さない(ReadyAutomation・FindAutomationForUpdate・SaveAutomation は
// 依頼の表。FindPullRequest・ChecksFor は依頼の PR と head の CI。LinkedTaskIDs は依頼の PR に紐づいたタスクを探すため)。
type Requests interface {
	ReadyAutomation(ctx context.Context, now time.Time, limit int) ([]github.AutomationRequest, error)
	FindAutomationForUpdate(ctx context.Context, id github.AutomationRequestID) (github.AutomationRequest, error)
	SaveAutomation(ctx context.Context, r github.AutomationRequest) error
	FindPullRequest(ctx context.Context, pr github.PullRequestID) (github.PullRequest, error)
	ChecksFor(ctx context.Context, ws workspace.ID, repo github.RepositoryID, sha string) ([]github.CheckObservation, error)
	LinkedTaskIDs(ctx context.Context, id github.PullRequestID) ([]appgithub.LinkedTask, error)
}

// Targets はオンの自動修正の設定を引く(appproject.AutofixService が満たす)。
type Targets interface {
	TargetFor(ctx context.Context, ws workspace.ID, githubRepo int64) (appproject.AutofixTarget, error)
}

// GitHub は GitHub の API と、保存済みの PR の紐づけ(appgithub.Service が満たす)。
type GitHub interface {
	APIForWorkspace(ctx context.Context, ws workspace.ID) (appgithub.API, error)
	InstallationForRepository(ctx context.Context, ws workspace.ID, fullName string) (int64, error)
	LinkStored(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, repo github.RepositoryID, number int) (bool, error)
}

// Tasks はタスクを作る・読む・人に戻す(apptask.Service が満たす)。どれも人 actor(サービスアカウント)のスコープで動く。
type Tasks interface {
	Create(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, in apptask.NewTask) (apptask.TaskView, error)
	Get(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (apptask.TaskView, error)
	// LockShared はワークスペース(FOR SHARE)→ タスク(FOR SHARE)の順に押さえて読む。トランザクションの中で呼ぶ。
	LockShared(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (access.ProjectScope, task.Task, error)
	HandBack(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, contact user.ID) error
}

// Statuses はワークスペースのステータスを読む(appstatus.Service が満たす)。人 actor(サービスアカウント)のスコープで動く。
// PR のタスクを人が完了か中止にしたか(ステータスの分類)を見るのに使う。
type Statuses interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID) ([]status.Status, error)
}

// Comments はタスクにコメントを書く(appcomment.Service が満たす)。
type Comments interface {
	Create(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, parent comment.ID, hasParent bool, body comment.Body,
		overrides map[agent.ID]agentrun.Override) (appcomment.CommentRecord, error)
}

// Runs は自動化の run を立てる(appagentrun.Dispatcher が満たす)。
type Runs interface {
	StartAutomation(ctx context.Context, t task.Task, a agent.ID, requester user.ID, body string) error
}

// RunState は run が動いているかを読む(infra/db の AgentRunRepository が満たす)。
//
// 読み取りのスコープの例外: 生のタスク ID・ワークスペース ID・GitHub のリポジトリ ID を受ける。worker の依頼の処理は主体を
// 持たずスコープを作れないため。押さえずに数えるだけで、読んだ値を利用者に返さない。HasActiveRunForTask は依頼の PR の
// タスク(サービスアカウントが作ったもの)で、エージェントを問わず終わっていない run があるか、HasActiveAutomatedRun は依頼の
// ワークスペースで、同じリポジトリの PR に紐づいたタスクに終わっていない自動化の run か、自動化の run が始めた終わっていない
// レビューの流れがあるか(1 リポジトリにつき 1 件。流れが CI やレビュー役を待つ間は run が無い)。
// HasActiveFlowForTask は依頼の PR のタスクに、終わっていないレビューの流れがあるか(流れが CI やレビュー役を待つ間は run が
// 無いので、run とは別に見る)。TakenOverByHuman は依頼の PR のタスクを人が引き取ったか(人の依頼の run がある・自動化の run に
// 依頼者でない人が依頼を足した・最後の自動化の run か最後のレビューの流れを人が止めた)。人に戻した印は付けずに、ここで見送る。
type RunState interface {
	HasActiveRunForTask(ctx context.Context, t task.ID) (bool, error)
	HasActiveAutomatedRun(ctx context.Context, ws workspace.ID, githubRepo int64) (bool, error)
	HasActiveFlowForTask(ctx context.Context, t task.ID) (bool, error)
	TakenOverByHuman(ctx context.Context, t task.ID) (bool, error)
}

// AutofixDeps は AutofixProcessor が使うもの。
type AutofixDeps struct {
	Requests Requests
	Targets  Targets
	GitHub   GitHub
	Tasks    Tasks
	Statuses Statuses
	Comments Comments
	Runs     Runs
	RunState RunState
	Tx       app.TxRunner
	Now      func() time.Time
}

// AutofixProcessor は自動化の依頼を処理する(worker の取り込みのロックを持つ 1 台だけが回す)。GitHub の API はトランザクションの
// 外で呼び、トランザクションの中で依頼を押さえ直して、DB の事実を読み、判定して書く。
//
// 自動化のスコープの例外: 書き込みは AutomationScope を使わず、ワークスペースのサービスアカウント(自動修正の設定がプロジェクトの
// 参加者に入れた人の利用者)を行為者にして、人と同じ Service の経路(apptask.Service.Create・HandBack、appgithub.Service.LinkStored、
// appcomment.Service.Create)で書く。権限と可視性はサービスアカウントのスコープで確かめる。run は Dispatcher.StartAutomation で、
// サービスアカウントを依頼者にして立てる。
type AutofixProcessor struct {
	requests Requests
	targets  Targets
	github   GitHub
	tasks    Tasks
	statuses Statuses
	comments Comments
	runs     Runs
	state    RunState
	tx       app.TxRunner
	now      func() time.Time
}

func NewAutofixProcessor(d AutofixDeps) *AutofixProcessor {
	return &AutofixProcessor{
		requests: d.Requests, targets: d.Targets, github: d.GitHub, tasks: d.Tasks, statuses: d.Statuses, comments: d.Comments,
		runs: d.Runs, state: d.RunState, tx: d.Tx, now: d.Now,
	}
}

// Flush は次の時刻が来た依頼を autofixBatch 件まで、始めてから autofixBudget を過ぎるまで処理する。処理に失敗した依頼は
// github.FixDeferInterval の後に試し直し(積んだ時刻から github.FixRequestLimit を過ぎたら見送る)、次の依頼に進む。止める合図と、
// 依頼の読み書きの失敗だけを返す。
func (p *AutofixProcessor) Flush(ctx context.Context) error {
	start := p.now()
	reqs, err := p.requests.ReadyAutomation(ctx, start, autofixBatch)
	if err != nil {
		return fmt.Errorf("ready automation requests: %w", err)
	}
	for _, r := range reqs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p.now().Sub(start) >= autofixBudget {
			break
		}
		perr := p.process(ctx, r)
		if perr == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := p.retry(ctx, r, perr); err != nil {
			return fmt.Errorf("retry automation request: %w", err)
		}
	}
	return nil
}

// ghFacts はトランザクションの外で GitHub(と保存済みの CI)から読んだ事実。
type ghFacts struct {
	head                     github.PullRequestHead
	failed                   []string
	started                  int
	mainFailing, mainPending bool
}

// process は依頼 r を 1 件処理する。判定に要るものが無ければ見送る。DB だけで分かる事実で決まれば(設定が使えない・人に
// 戻した・人が引き取った・人が完了か中止にした・タスクで run かレビューの流れが動いている・積んでから
// github.FixSettleInterval たっていない・リポジトリが塞がっている)、GitHub を読まずに見送るか待たせる。
func (p *AutofixProcessor) process(ctx context.Context, r github.AutomationRequest) error {
	pr, err := p.requests.FindPullRequest(ctx, r.PullRequest)
	if errors.Is(err, domain.ErrNotFound) {
		return p.skip(ctx, r, reasonNoPullRequest)
	}
	if err != nil {
		return err
	}
	target, err := p.targets.TargetFor(ctx, r.WorkspaceID, int64(pr.Repository))
	if errors.Is(err, domain.ErrNotFound) {
		return p.skip(ctx, r, targetMissing(err))
	}
	if err != nil {
		return err
	}
	pre, _, _, err := p.dbFacts(ctx, r, pr, target, false)
	if err != nil {
		return p.failed(ctx, r, err)
	}
	if action, reason, ok := github.DecideFixFromDB(pre, p.now()); ok {
		return p.settle(ctx, r, func(cur github.AutomationRequest, now time.Time) github.AutomationRequest {
			if action.IsDefer() {
				return cur.Defer(now.Add(github.FixDeferInterval))
			}
			return cur.Skip(reason, now)
		})
	}
	facts, err := p.readGitHub(ctx, r, pr)
	if errors.Is(err, errNoApp) {
		return p.skip(ctx, r, reasonNoApp)
	}
	if errors.Is(err, errNoRemotePR) {
		return p.skip(ctx, r, reasonNoRemotePR)
	}
	if err != nil {
		return err
	}
	return p.failed(ctx, r, p.tx.InTx(ctx, func(ctx context.Context) error { return p.decide(ctx, r, pr, facts) }))
}

// failed は処理の失敗 err のうち、試し直しても通らないもの(サービスアカウントのスコープで見えない・書けない・値が通らない)を
// 原因ごとの理由で見送り、ほかはそのまま返す(Flush が試し直す)。
func (p *AutofixProcessor) failed(ctx context.Context, r github.AutomationRequest, err error) error {
	var reason string
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrNotFound):
		reason = reasonCannotSee
	case errors.Is(err, domain.ErrForbidden):
		reason = reasonCannotWrite
	case errors.Is(err, domain.ErrValidation):
		reason = reasonRejectedValues
	default:
		return err
	}
	slog.WarnContext(ctx, "skip automation request", "request", r.ID.String(), "error", err)
	return p.skip(ctx, r, reason)
}

// targetMissing は TargetFor が ErrNotFound を返したときの見送りの理由。
func targetMissing(err error) string {
	if errors.Is(err, appproject.ErrAutofixAccountHidden) {
		return reasonAccountHidden
	}
	return reasonNoTarget
}

// dbFacts は DB だけで分かる事実(設定の警告・PR のタスクの人に戻した印と人が引き取ったかと完了か中止かとタスクの run と
// 流れ・リポジトリの自動化の run と流れ・積んだ時刻)と、
// PR のタスク(この入口で作ったもの。無ければ found は偽)を読む。lock なら、タスクを押さえて読む(トランザクションの中で呼ぶ)。
func (p *AutofixProcessor) dbFacts(ctx context.Context, r github.AutomationRequest, pr github.PullRequest, target appproject.AutofixTarget, lock bool) (github.FixFacts, task.Task, bool, error) {
	f := github.FixFacts{
		Enabled:          true,
		AgentAvailable:   !slices.ContainsFunc(target.Warnings, project.AutofixWarning.IsAgentNotVisible),
		ContactAvailable: !slices.ContainsFunc(target.Warnings, project.AutofixWarning.IsContactCannotWrite),
		HasWarnings:      len(target.Warnings) > 0,
		RequestedAt:      r.CreatedAt,
	}
	tk, found, err := p.findTask(ctx, target, pr, lock)
	if err != nil {
		return github.FixFacts{}, task.Task{}, false, err
	}
	if found {
		f.HandedBack = tk.IsHandedBack()
		if f.TaskClosed, err = p.closed(ctx, target.ServiceAccount, tk); err != nil {
			return github.FixFacts{}, task.Task{}, false, err
		}
		if f.RunActive, err = p.state.HasActiveRunForTask(ctx, tk.ID); err != nil {
			return github.FixFacts{}, task.Task{}, false, err
		}
		if f.FlowActive, err = p.state.HasActiveFlowForTask(ctx, tk.ID); err != nil {
			return github.FixFacts{}, task.Task{}, false, err
		}
		if f.TakenOver, err = p.state.TakenOverByHuman(ctx, tk.ID); err != nil {
			return github.FixFacts{}, task.Task{}, false, err
		}
	}
	if f.RepoBusy, err = p.state.HasActiveAutomatedRun(ctx, r.WorkspaceID, int64(pr.Repository)); err != nil {
		return github.FixFacts{}, task.Task{}, false, err
	}
	return f, tk, found, nil
}

// closed はタスク t のステータスの分類が終わったもの(完了・中止)かを、サービスアカウント sa のスコープで読む。
func (p *AutofixProcessor) closed(ctx context.Context, sa user.ID, t task.Task) (bool, error) {
	all, err := p.statuses.List(ctx, sa, t.WorkspaceID)
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(all, func(s status.Status) bool { return s.ID == t.StatusID })
	if i < 0 {
		return false, fmt.Errorf("task %s: status %s not found", t.ID, t.StatusID)
	}
	return all[i].Category.IsClosed(), nil
}

var (
	errNoApp      = errors.New("github app or installation is missing")
	errNoRemotePR = errors.New("pull request is missing on github")
)

// readGitHub は依頼 r の PR pr の今の head と、head で落ちたチェックのうち実際に動いて落ちたもの(Actions のジョブは
// ジョブの API で確かめ、ほかの check run と commit status は動いて落ちたものとする)を読み、動いて落ちたものがあれば、
// 既定のブランチの最新のコミットの同じ名前のチェックを読む。PR が閉じた・head が依頼の SHA から変わったなら、CI は読まない。
func (p *AutofixProcessor) readGitHub(ctx context.Context, r github.AutomationRequest, pr github.PullRequest) (ghFacts, error) {
	installation, err := p.github.InstallationForRepository(ctx, r.WorkspaceID, pr.RepositoryName)
	if errors.Is(err, domain.ErrNotFound) {
		return ghFacts{}, errNoApp
	}
	if err != nil {
		return ghFacts{}, err
	}
	api, err := p.github.APIForWorkspace(ctx, r.WorkspaceID)
	if errors.Is(err, domain.ErrNotFound) {
		return ghFacts{}, errNoApp
	}
	if err != nil {
		return ghFacts{}, err
	}
	name := pr.RepositoryName
	var f ghFacts
	if f.head, err = api.PullRequestHead(ctx, installation, name, pr.Number); errors.Is(err, domain.ErrNotFound) {
		return ghFacts{}, errNoRemotePR
	} else if err != nil {
		return ghFacts{}, err
	}
	if !f.head.State.IsOpen() || f.head.HeadSHA != r.HeadSHA {
		// DecideFix は CI を見る前に見送る。
		return f, nil
	}
	runs, err := checkRuns(ctx, api, installation, name, r.HeadSHA)
	if err != nil {
		return ghFacts{}, err
	}
	var startedNames []string
	for _, c := range runs {
		if !c.State().IsFailure() {
			continue
		}
		f.failed = append(f.failed, c.Name)
		started := true
		if c.IsActionsJob() {
			job, err := api.Job(ctx, installation, name, c.ID)
			switch {
			case errors.Is(err, domain.ErrNotFound):
				started = false
			case err != nil:
				return ghFacts{}, err
			default:
				started = job.Started()
			}
		}
		if started {
			startedNames = append(startedNames, c.Name)
		}
	}
	stored, err := p.requests.ChecksFor(ctx, r.WorkspaceID, pr.Repository, r.HeadSHA)
	if err != nil {
		return ghFacts{}, err
	}
	statusFailed := false
	for _, c := range stored {
		if s, ok := c.StatusResult(); ok && s.State.IsFailure() {
			f.failed = append(f.failed, s.Name)
			startedNames = append(startedNames, s.Name)
			statusFailed = true
		}
	}
	f.started = len(startedNames)
	if f.started == 0 {
		return f, nil
	}
	main, err := p.readMain(ctx, api, installation, pr, statusFailed)
	if err != nil {
		return ghFacts{}, err
	}
	f.mainFailing, f.mainPending = github.MainCheckState(startedNames, main)
	return f, nil
}

// readMain は PR pr のリポジトリの既定のブランチの最新のコミットのチェック(check run と、withStatuses なら commit status)を読む。
func (p *AutofixProcessor) readMain(ctx context.Context, api appgithub.API, installation int64, pr github.PullRequest, withStatuses bool) ([]github.CheckResult, error) {
	name := pr.RepositoryName
	repo, err := api.Repo(ctx, installation, name)
	if err != nil {
		return nil, err
	}
	branch, err := api.Branch(ctx, installation, name, repo.DefaultBranch)
	if err != nil {
		return nil, err
	}
	runs, err := checkRuns(ctx, api, installation, name, branch.HeadSHA)
	if err != nil {
		return nil, err
	}
	out := make([]github.CheckResult, 0, len(runs))
	for _, c := range runs {
		out = append(out, c.Result())
	}
	if !withStatuses {
		return out, nil
	}
	obs, err := api.Checks(ctx, installation, github.Repository{ID: pr.Repository, FullName: name}, branch.HeadSHA)
	if err != nil {
		return nil, err
	}
	for _, c := range obs {
		if s, ok := c.StatusResult(); ok {
			out = append(out, s)
		}
	}
	return out, nil
}

// checkRuns はコミット sha の check run を読む。コミットが無ければ(まだ見えない)空。
func checkRuns(ctx context.Context, api appgithub.API, installation int64, fullName, sha string) ([]github.CheckRun, error) {
	runs, err := api.CheckRuns(ctx, installation, fullName, sha)
	if errors.Is(err, domain.ErrNotFound) {
		return []github.CheckRun{}, nil
	}
	return runs, err
}

// decide はトランザクションの中で依頼を押さえ直し、DB の事実を読んで判定し、タスク・紐づけ・run・人に戻すことと依頼の結果を
// 書く。押さえ直した依頼が待ちでない・別の回のものなら何もしない(ほかが処理した)。再試行されても同じ結果になるよう、
// 外の値を書き換えない。
func (p *AutofixProcessor) decide(ctx context.Context, r github.AutomationRequest, pr github.PullRequest, g ghFacts) error {
	cur, err := p.requests.FindAutomationForUpdate(ctx, r.ID)
	if err != nil {
		return err
	}
	if !r.IsSameAttempt(cur) {
		return nil
	}
	now := p.now()
	target, err := p.targets.TargetFor(ctx, r.WorkspaceID, int64(pr.Repository))
	if errors.Is(err, domain.ErrNotFound) {
		return p.requests.SaveAutomation(ctx, cur.Skip(targetMissing(err), now))
	}
	if err != nil {
		return err
	}
	facts, tk, found, err := p.dbFacts(ctx, r, pr, target, true)
	if err != nil {
		return err
	}
	facts.PROpen, facts.HeadMatches = g.head.State.IsOpen(), g.head.HeadSHA == r.HeadSHA
	facts.AuthorIsRenovate = github.IsAutomationAuthor(github.Author{ID: g.head.AuthorID})
	facts.FailedChecks, facts.StartedFailures = g.failed, g.started
	facts.MainFailing, facts.MainPending = g.mainFailing, g.mainPending
	if g.mainPending {
		cur = cur.WaitForMain(now)
		facts.MainPendingSince = cur.MainPendingSince
	}
	action, reason := github.DecideFix(facts, now)
	switch {
	case action.IsDefer():
		return p.requests.SaveAutomation(ctx, cur.Defer(now.Add(github.FixDeferInterval)))
	case action.IsHandBackMainFailing():
		if err := p.handBack(ctx, target, pr, tk, found); err != nil {
			return err
		}
	case action.IsStart():
		if !found {
			if tk, err = p.createTask(ctx, target, pr); err != nil {
				return err
			}
		}
		if err := p.runs.StartAutomation(ctx, tk, target.Settings.Agent, target.ServiceAccount, github.FixPrompt(pr)); err != nil {
			return err
		}
		return p.requests.SaveAutomation(ctx, cur.Done(now))
	}
	return p.requests.SaveAutomation(ctx, cur.Skip(reason, now))
}

// findTask は PR pr に紐づいたタスクのうち、設定のプロジェクトにあって、サービスアカウントが作ったもの(この入口のタスク)を
// サービスアカウントのスコープで読む。無ければ found は偽。lock なら、ワークスペース(FOR SHARE)→ タスク(FOR SHARE)の順に
// 押さえて読む(タスクを使い回して run を立てる・人に戻す間に、消されたり移されたりしないため)。
func (p *AutofixProcessor) findTask(ctx context.Context, target appproject.AutofixTarget, pr github.PullRequest, lock bool) (task.Task, bool, error) {
	linked, err := p.requests.LinkedTaskIDs(ctx, pr.ID)
	if err != nil {
		return task.Task{}, false, err
	}
	sa := target.ServiceAccount
	for _, l := range linked {
		if l.Project != target.Settings.ProjectID {
			continue
		}
		var t task.Task
		if lock {
			_, t, err = p.tasks.LockShared(ctx, sa, pr.WorkspaceID, l.Task)
		} else {
			var v apptask.TaskView
			v, err = p.tasks.Get(ctx, sa, pr.WorkspaceID, l.Task)
			t = v.Task
		}
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return task.Task{}, false, err
		}
		if t.CreatedBy == sa.Principal() {
			return t, true, nil
		}
	}
	return task.Task{}, false, nil
}

// createTask はサービスアカウントとして、設定のプロジェクトに PR pr のタスクを作り(担当者は空、ステータスは未着手の既定)、
// PR を閉じる種類で紐づける。
func (p *AutofixProcessor) createTask(ctx context.Context, target appproject.AutofixTarget, pr github.PullRequest) (task.Task, error) {
	title, err := github.FixTaskTitle(pr)
	if err != nil {
		return task.Task{}, err
	}
	body, err := github.FixTaskBody(pr)
	if err != nil {
		return task.Task{}, err
	}
	sa := target.ServiceAccount
	v, err := p.tasks.Create(ctx, sa, pr.WorkspaceID, target.Settings.ProjectID, apptask.NewTask{Title: title, Body: body})
	if err != nil {
		return task.Task{}, err
	}
	if _, err := p.github.LinkStored(ctx, sa, pr.WorkspaceID, v.Task.ID, pr.Repository, pr.Number); err != nil {
		return task.Task{}, err
	}
	return v.Task, nil
}

// handBack は既定のブランチでも同じチェックが落ちているので、PR pr のタスク(無ければ作る)を連絡先の人に戻し、連絡先を
// メンションしたコメントを書く。
func (p *AutofixProcessor) handBack(ctx context.Context, target appproject.AutofixTarget, pr github.PullRequest, tk task.Task, found bool) error {
	var err error
	if !found {
		if tk, err = p.createTask(ctx, target, pr); err != nil {
			return err
		}
	}
	sa, contact := target.ServiceAccount, target.Settings.Contact
	if err := p.tasks.HandBack(ctx, sa, pr.WorkspaceID, tk.ID, contact); err != nil {
		return err
	}
	body, err := github.MainFailingComment(contact)
	if err != nil {
		return err
	}
	_, err = p.comments.Create(ctx, sa, pr.WorkspaceID, tk.ID, comment.ID{}, false, body, nil)
	return err
}

// skip は依頼 r を理由 reason で見送る(押さえ直して、まだ同じ回のときだけ)。
func (p *AutofixProcessor) skip(ctx context.Context, r github.AutomationRequest, reason string) error {
	return p.settle(ctx, r, func(cur github.AutomationRequest, now time.Time) github.AutomationRequest {
		return cur.Skip(reason, now)
	})
}

// retry は処理に失敗した依頼 r を、github.FixDeferInterval の後に試し直す。積んだ時刻(最後に失敗した時刻ではない)から
// github.FixRequestLimit を過ぎていれば見送る。失敗は記録だけする。
func (p *AutofixProcessor) retry(ctx context.Context, r github.AutomationRequest, cause error) error {
	if r.RetryExpired(p.now()) {
		slog.WarnContext(ctx, "give up automation request", "request", r.ID.String(), "error", cause)
	} else {
		slog.WarnContext(ctx, "retry automation request", "request", r.ID.String(), "error", cause)
	}
	return p.settle(ctx, r, func(cur github.AutomationRequest, now time.Time) github.AutomationRequest {
		if cur.RetryExpired(now) {
			return cur.Skip(reasonGaveUp, now)
		}
		return cur.Defer(now.Add(github.FixDeferInterval))
	})
}

// settle は依頼 r を押さえ直し、まだ同じ回なら next の結果を保存する。依頼が無くなっていれば何もしない。
func (p *AutofixProcessor) settle(ctx context.Context, r github.AutomationRequest, next func(github.AutomationRequest, time.Time) github.AutomationRequest) error {
	return p.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := p.requests.FindAutomationForUpdate(ctx, r.ID)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !r.IsSameAttempt(cur) {
			return nil
		}
		return p.requests.SaveAutomation(ctx, next(cur, p.now()))
	})
}
