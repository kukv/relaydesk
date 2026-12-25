// Package apptask はタスクと、その履歴のユースケース。タスクの読み書きはすべて、タスクの所属プロジェクトの
// ProjectScope(appproject.Service が作る)を通す。
package apptask

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// AgentDispatcher は本文のエージェントのメンションから run を立て、消すタスクの確認待ちの run を終える
// (appagentrun.Dispatcher が満たす)。Mentioned はタスクを保存したのと同じトランザクションの中で、保存に使った ProjectScope と
// 人の行為者 by で呼ぶ。TaskDeleted はタスクを消すトランザクションの中で、タスクを FOR UPDATE で押さえた後に呼ぶ。
type AgentDispatcher interface {
	Mentioned(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, ms []mention.Mention, src agentrun.Source, body string, overrides map[agent.ID]agentrun.Override) error
	TaskDeleted(ctx context.Context, t task.Task) error
}

// Deps は Service が使う Repository と、他のコンテキストの読み取り。Agents が nil なら、メンションで run を立てず、タスクを消しても確認待ちの run はそのまま残る。
// WorkRepos と Issues は Issue の一覧と取り込み(ListIssues・ImportIssue)だけが使い、それを呼ばない worker・agent では nil のまま。
type Deps struct {
	Repo         Repository
	Scopes       Scoper
	Projects     ProjectScoper
	ProjectRows  ProjectReader
	Members      MembershipFinder
	Teams        TeamFinder
	Statuses     StatusFinder
	Labels       LabelFinder
	Properties   PropertyFinder
	Tx           app.TxRunner
	Events       app.Publisher
	Notifier     Notifier
	Attachments  AttachmentCleaner
	Occurrences  app.OccurrenceRecorder
	PullRequests PullRequestCounts
	Agents       AgentDispatcher
	WorkRepos    WorkRepoFinder
	Issues       IssueReader
	Now          func() time.Time
}

type Service struct {
	repo         Repository
	scopes       Scoper
	projects     ProjectScoper
	projectRows  ProjectReader
	members      MembershipFinder
	teams        TeamFinder
	statuses     StatusFinder
	labels       LabelFinder
	properties   PropertyFinder
	tx           app.TxRunner
	events       app.Publisher
	notifier     Notifier
	attachments  AttachmentCleaner
	occurrences  app.OccurrenceRecorder
	pullRequests PullRequestCounts
	agents       AgentDispatcher
	workRepos    WorkRepoFinder
	issues       IssueReader
	now          func() time.Time
}

func NewService(d Deps) *Service {
	return &Service{
		repo:         d.Repo,
		scopes:       d.Scopes,
		projects:     d.Projects,
		projectRows:  d.ProjectRows,
		members:      d.Members,
		teams:        d.Teams,
		statuses:     d.Statuses,
		labels:       d.Labels,
		properties:   d.Properties,
		tx:           d.Tx,
		events:       d.Events,
		notifier:     d.Notifier,
		attachments:  d.Attachments,
		occurrences:  d.Occurrences,
		pullRequests: d.PullRequests,
		agents:       d.Agents,
		workRepos:    d.WorkRepos,
		issues:       d.Issues,
		now:          d.Now,
	}
}

// Create はプロジェクトにタスクを作る。ロック順は、ワークスペース(FOR SHARE)→ 本文で参照する行(FOR SHARE)→
// プロジェクト(連番。FOR UPDATE)→ 親のタスク(FOR UPDATE)。
func (s *Service) Create(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, in NewTask) (TaskView, error) {
	var created TaskView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.projects.LockedProjectScope(ctx, actor, ws, pid)
		if err != nil {
			return err
		}
		if err := first.Require(access.PermTaskWrite); err != nil {
			return err
		}
		f := in.Fields
		if !f.SetStatus {
			set, err := s.statuses.LoadSet(ctx, first.Workspace())
			if err != nil {
				return err
			}
			// 既定のステータスも FOR SHARE で押さえ、作る途中で削除されないようにする。
			f.Status, f.SetStatus = set.DefaultOf(status.CategoryNotStarted).ID, true
		}
		r, err := s.loadRefs(ctx, first, f)
		if err != nil {
			return err
		}
		n, err := s.projectRows.NextTaskNumber(ctx, first)
		if err != nil {
			return err
		}
		number, err := task.NewNumber(n)
		if err != nil {
			return err
		}
		var parent task.Task
		if in.HasParent {
			parent, err = s.repo.FindForUpdate(ctx, first, in.Parent)
			// 無い・別のプロジェクトの親はゼロ値のまま渡し、task.Create に unknown task で拒ませる。
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
		}
		ps, p, err := s.freshScope(ctx, actor, ws, pid)
		if err != nil {
			return err
		}
		t, err := task.Create(ps, number, in.Title, in.Body, r.status, parent, in.HasParent, parent.HasParent)
		if err != nil {
			return err
		}
		if t, err = s.applyFields(ps, t, f, r, p); err != nil {
			return err
		}
		if t, err = s.applyProperties(ctx, ps, t, f, r); err != nil {
			return err
		}
		by := activity.ByPrincipal(ps.Workspace().Principal())
		if err := s.saveCreated(ctx, ps, by, t); err != nil {
			return err
		}
		if err := s.dispatch(ctx, ps, by, t, mention.Parse(t.Body.String())); err != nil {
			return err
		}
		created, err = s.reload(ctx, ps, p, t.ID)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}
	return created, nil
}

// saveCreated は作ったタスク t を保存し、行為者 by の履歴・通知・出来事を書いて、SSE の合図を出す。人の Create と
// エージェントの CreateSubtasksAsAgent が共に通る。本文のメンションから run は立てない(Create だけが dispatch を呼ぶ)。
func (s *Service) saveCreated(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task) error {
	if err := s.repo.Create(ctx, ps, t); err != nil {
		return err
	}
	if err := s.record(ctx, ps, by, t.ID, activity.EntryCreated, []activity.Change{}); err != nil {
		return err
	}
	if err := s.notifier.TaskCreated(ctx, ps, by, t); err != nil {
		return err
	}
	if err := s.recordOccurrence(ctx, ps, by, occurrence.KindTaskCreated, task.Task{}, t, []activity.Change{}); err != nil {
		return err
	}
	s.events.Publish(ctx, app.TaskChanged{WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID, TaskID: t.ID})
	return nil
}

// Clone はタスク id を同じプロジェクトに複製し、複製から元への cloned の関連を作る。写す範囲は task.Task.Clone が
// 決める(ステータスは既定の未着手)。複製の履歴に created、両方の履歴に relation_added を足す。
// ロック順は、ワークスペース(FOR SHARE)→ 元をロックせずに読む → 元が参照する行(チーム・カタログ。FOR SHARE)→
// プロジェクト(連番。FOR UPDATE)→ 元(FOR SHARE。親があれば元と親を ID 昇順に FOR UPDATE)。参照する行を元より
// 先に押さえるため、押さえ直した元の参照が最初に読んだものと違えば ErrConflict。
func (s *Service) Clone(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (TaskView, error) {
	var cloned TaskView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.lockedScopeOf(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if err := first.Require(access.PermTaskWrite); err != nil {
			return err
		}
		rec, err := s.repo.Find(ctx, first, id)
		if err != nil {
			return err
		}
		set, err := s.statuses.LoadSet(ctx, first.Workspace())
		if err != nil {
			return err
		}
		r, err := s.lockCloneRefs(ctx, first, rec.Task, set.DefaultOf(status.CategoryNotStarted).ID)
		if err != nil {
			return err
		}
		n, err := s.projectRows.NextTaskNumber(ctx, first)
		if err != nil {
			return err
		}
		number, err := task.NewNumber(n)
		if err != nil {
			return err
		}
		var src task.Task
		if rec.Task.HasParent {
			src, _, err = s.repo.LockPair(ctx, first, id, rec.Task.ParentID)
		} else {
			src, err = s.repo.FindShared(ctx, first, id)
		}
		if err != nil {
			return err
		}
		if !sameCloneRefs(rec.Task, src) {
			return fmt.Errorf("%w: the task changed while cloning", domain.ErrConflict)
		}
		ps, p, err := s.freshScope(ctx, actor, ws, src.ProjectID)
		if err != nil {
			return err
		}
		c, rel, err := src.Clone(ps, number, r.status)
		if err != nil {
			return err
		}
		if err := s.repo.Create(ctx, ps, c); err != nil {
			return err
		}
		if err := s.repo.CreateRelation(ctx, rel); err != nil {
			return err
		}
		by := activity.ByPrincipal(ps.Workspace().Principal())
		if err := s.record(ctx, ps, by, c.ID, activity.EntryCreated, []activity.Change{}); err != nil {
			return err
		}
		if err := s.notifier.TaskCreated(ctx, ps, by, c); err != nil {
			return err
		}
		if err := s.recordOccurrence(ctx, ps, by, occurrence.KindTaskCreated, task.Task{}, c, []activity.Change{}); err != nil {
			return err
		}
		if err := s.recordRelation(ctx, ps, activity.ByPrincipal(ps.Workspace().Principal()), activity.EntryRelationAdded, rel); err != nil {
			return err
		}
		s.publishRelated(ctx, ws, c, src)
		cloned, err = s.reload(ctx, ps, p, c.ID)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}
	return cloned, nil
}

// Get はタスクを返す。
func (s *Service) Get(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (TaskView, error) {
	ps, err := s.scopeOf(ctx, actor, ws, id)
	if err != nil {
		return TaskView{}, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return TaskView{}, err
	}
	p, err := s.projectRows.Find(ctx, ps.Workspace(), project.ID(ps.ProjectID()))
	if err != nil {
		return TaskView{}, err
	}
	return s.reload(ctx, ps, p, id)
}

// GetByKey はキーでタスクを返す。見られないプロジェクトのタスクは、無いキーと同じ ErrNotFound。
func (s *Service) GetByKey(ctx context.Context, actor user.ID, ws workspace.ID, key task.Key) (TaskView, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return TaskView{}, err
	}
	t, err := s.repo.FindByKey(ctx, scope, key)
	if err != nil {
		return TaskView{}, err
	}
	ps, err := s.projects.ProjectScope(ctx, actor, ws, t.ProjectID)
	if err != nil {
		return TaskView{}, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return TaskView{}, err
	}
	p, err := s.projectRows.Find(ctx, scope, t.ProjectID)
	if err != nil {
		return TaskView{}, err
	}
	return s.reload(ctx, ps, p, t.ID)
}

// MyTasks は行為者本人か、本人が入っているチームが担当のタスクを、見られるプロジェクトのものだけ 1 ページ返す。並びは
// プロジェクトの作成順、その中は番号順。
func (s *Service) MyTasks(ctx context.Context, actor user.ID, ws workspace.ID, page PageRequest) (SummaryPage, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return SummaryPage{}, err
	}
	ts, err := s.teams.ListByMember(ctx, scope, actor)
	if err != nil {
		return SummaryPage{}, err
	}
	teams := make([]team.ID, 0, len(ts))
	for _, t := range ts {
		teams = append(teams, t.ID)
	}
	recs, more, err := s.repo.ListAssignedTo(ctx, scope, scope.Principal(), teams, page.After, page.Size)
	if err != nil {
		return SummaryPage{}, err
	}
	vs, err := s.viewsAcross(ctx, actor, ws, scope, bodyless(recs))
	if err != nil {
		return SummaryPage{}, err
	}
	return SummaryPage{Items: summaryViews(vs), Next: nextCursor(recs, more)}, nil
}

// maxFindBatches は Find が 1 回の呼び出しで読むバッチの数の上限(1 バッチは 1 ページの上限の 100 行なので 1,000 行まで)。
// どれにも合わない条件でも、見えるタスクを最後まで読み続けない。
const maxFindBatches = 10

// Find は行為者が見られるプロジェクトのタスク(子タスクを含む)のうち、f に合うものを 1 ページ返す。並びはプロジェクトの
// 作成順、その中は番号順。条件に合うものがページを超えるか、読み切るか、maxFindBatches に届くまで、少しずつ読んで絞る。
// maxFindBatches に届いたときは、そこまでに合ったもの(0 件のこともある)と、最後に読んだ行の次から読むカーソルを返す。
func (s *Service) Find(ctx context.Context, actor user.ID, ws workspace.ID, f task.Filter, page PageRequest) (SummaryPage, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return SummaryPage{}, err
	}
	size := page.Size.Int()
	matched := []SummaryRecord{}
	after, more := page.After, true
	for batch := 0; batch < maxFindBatches && more && len(matched) <= size; batch++ {
		var recs []SummaryRecord
		if recs, more, err = s.repo.ListVisible(ctx, scope, after, task.PageSize{}); err != nil {
			return SummaryPage{}, err
		}
		for _, r := range recs {
			if f.Matches(task.Task(r.Task)) {
				matched = append(matched, r)
			}
		}
		after = nextCursor(recs, more)
	}
	// after は読んだ最後の行の次(読み切ったらゼロ値)。ページを超えて合ったときは、返す最後の行の次にする。
	next := after
	if len(matched) > size {
		matched = matched[:size]
		next = nextCursor(matched, true)
	}
	vs, err := s.viewsAcross(ctx, actor, ws, scope, bodyless(matched))
	if err != nil {
		return SummaryPage{}, err
	}
	return SummaryPage{Items: summaryViews(vs), Next: next}, nil
}

// viewsAcross はプロジェクトをまたぐタスクを表示用にする。recs は同じプロジェクトのタスクが続いて並んでいること。
func (s *Service) viewsAcross(ctx context.Context, actor user.ID, ws workspace.ID, scope access.WorkspaceScope, recs []TaskRecord) ([]TaskView, error) {
	// プロパティの見え方はタスクごとのプロジェクトで決まるので、プロジェクトごとに ProjectScope を作って表示用にする。
	out := make([]TaskView, 0, len(recs))
	for len(recs) > 0 {
		pid := recs[0].Task.ProjectID
		n := 1
		for n < len(recs) && recs[n].Task.ProjectID == pid {
			n++
		}
		group := recs[:n]
		recs = recs[n:]
		ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
		if errors.Is(err, domain.ErrNotFound) {
			continue // 一覧を読んだ後で見えなくなったプロジェクトのタスクは出さない。
		}
		if err != nil {
			return nil, err
		}
		if err := ps.Require(access.PermProjectRead); err != nil {
			return nil, err
		}
		p, err := s.projectRows.Find(ctx, scope, pid)
		if err != nil {
			return nil, err
		}
		vs, err := s.views(ctx, ps, p, group)
		if err != nil {
			return nil, err
		}
		out = append(out, vs...)
	}
	return out, nil
}

// Update はタスクを p のとおりに変える。変わった項目があれば保存し、履歴を 1 行足す。後勝ち。重複元を指定したときは、
// 重複元への duplicate の関連も作り、両方のタスクの履歴に relation_added を足す。
// ロック順は、ワークスペース(FOR SHARE)→ 本文で参照する行(FOR SHARE)→ タスク(FOR UPDATE。親か重複元を指定した
// ときは、自分とそのタスクを ID 昇順に)。プロジェクトの行は押さえず、タスクを押さえた後で ProjectScope を作り直す。
func (s *Service) Update(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, patch Patch) (TaskView, error) {
	var saved TaskView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.lockedScopeOf(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		// 権限の無い人には本文の ID の検証結果を見せない。
		if err := first.Require(access.PermTaskWrite); err != nil {
			return err
		}
		if patch.SetParent && patch.HasParent && patch.HasDuplicateOf {
			// 自分・新しい親・重複元の 3 つの行を 1 度に ID 昇順で押さえる手段が無いため、同時には受け付けない。
			return fmt.Errorf("%w: duplicateOf cannot be combined with parentId", domain.ErrValidation)
		}
		r, err := s.loadRefs(ctx, first, patch.Fields)
		if err != nil {
			return err
		}
		var cur, parent, original task.Task
		switch {
		case patch.SetParent && patch.HasParent:
			cur, parent, err = s.repo.LockPair(ctx, first, id, patch.Parent)
		case patch.HasDuplicateOf:
			cur, original, err = s.repo.LockForRelation(ctx, first, id, patch.DuplicateOf)
		default:
			cur, err = s.repo.FindForUpdate(ctx, first, id)
		}
		if err != nil {
			return err
		}
		ps, p, err := s.freshScope(ctx, actor, ws, cur.ProjectID)
		if err != nil {
			return err
		}
		by := activity.ByPrincipal(ps.Workspace().Principal())
		if _, err := s.update(ctx, ps, p, by, cur, patch, r, parent, original); err != nil {
			return err
		}
		saved, err = s.reload(ctx, ps, p, id)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}
	return saved, nil
}

// ApplyAutomation はルール(行為者 by)としてプロジェクト pid のタスク id を変える。タスクの行を押さえた後で、今の
// タスクを build に渡して Patch を作る(足す・外す・既にその分類か、を今の値で決めるため)。build が ok=false を
// 返したら何も書かない。タスクが無い・pid にない(移された)ときも (false, nil)。Patch の重複元と親の変更は受けない
// (ErrValidation)。差分・保存・履歴・通知・SSE の合図は Update と同じ update を通る。ルールが起こした変更なので出来事は
// 書かない(ルールの変更でルールを動かさない)。呼び出し元(worker の apprule)のトランザクションの中で呼ぶ。
// ロック順は、ワークスペース(FOR SHARE)→ タスク(FOR UPDATE)→ build の Patch で参照する行(FOR SHARE)。参照する
// 行は Patch を作るまで分からないので、全体の順(カタログ → タスク)と逆になる。カタログを消す操作とぶつかったときの
// デッドロックは、呼び出し元の一番外側の InTx の再試行で吸収する。
func (s *Service) ApplyAutomation(ctx context.Context, ws workspace.ID, pid project.ID, by activity.Actor, id task.ID,
	build func(cur task.Task) (Patch, bool, error),
) (bool, error) {
	var changed bool
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		changed = false
		ps, err := s.projects.AutomationScope(ctx, ws, pid)
		if err != nil {
			return err
		}
		cur, err := s.repo.FindForUpdate(ctx, ps, id)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		patch, ok, err := build(cur)
		if err != nil || !ok {
			return err
		}
		if patch.HasDuplicateOf || patch.SetParent {
			return fmt.Errorf("%w: a rule cannot set duplicateOf or parentId", domain.ErrValidation)
		}
		r, err := s.loadRefs(ctx, ps, patch.Fields)
		if err != nil {
			return err
		}
		p, err := s.projectRows.Find(ctx, ps.Workspace(), pid)
		if err != nil {
			return err
		}
		changed, err = s.update(ctx, ps, p, by, cur, patch, r, task.Task{}, task.Task{})
		return err
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// CanWrite は人 u がタスク id を編集できる(PermTaskWrite がある)かを返す。見られない(メンバーでない・非公開で
// 参加者でない・タスクが無い)なら false。u が無効にされているかは見ない(呼び出し元が確かめる)。agent の
// appagentrun.Executor が、run を始めるとき・1 手ごと・呼び出しの間・レビューの流れを進めるときに依頼者の権限を、依頼を
// モデルに渡すときに書き手の権限を確かめ直すのに使う。
func (s *Service) CanWrite(ctx context.Context, u user.ID, ws workspace.ID, id task.ID) (bool, error) {
	ps, err := s.scopeOf(ctx, u, ws, id)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return ps.Require(access.PermTaskWrite) == nil, nil
}

// ReadAsAgent は run ra のエージェントとして、タスク id と、その子タスク(ID 昇順)を返す。エージェントが見られない
// (非公開で参加者でない・見えないプロジェクトへ移された・消された)ときは ErrNotFound。agent の
// appagentrun.Executor だけが呼ぶ(自動のレビューを始める前に、レビュー役が見られるかを確かめるのと、流れの次の run を立てる前に、
// 次のエージェントが見られるかと今のプロジェクトを確かめるのにも使う)。
func (s *Service) ReadAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) (TaskView, []task.Task, error) {
	pid, err := s.locateAsAgent(ctx, ra, id)
	if err != nil {
		return TaskView{}, nil, err
	}
	ps, err := s.projects.AgentProjectScope(ctx, ra.WorkspaceID, ra.AgentID, pid)
	if err != nil {
		return TaskView{}, nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return TaskView{}, nil, err
	}
	p, err := s.projectRows.Find(ctx, ps.Workspace(), pid)
	if err != nil {
		return TaskView{}, nil, err
	}
	v, err := s.reload(ctx, ps, p, id)
	if err != nil {
		return TaskView{}, nil, err
	}
	children, err := s.children(ctx, ps, id)
	if err != nil {
		return TaskView{}, nil, err
	}
	return v, children, nil
}

// PullRequestsAsAgent は run ra のエージェントとして、タスク id に紐づいたプルリクエスト(状態を問わない)を CI の結果つきで
// 返す。エージェントが見られないときは ErrNotFound(ReadAsAgent と同じ)。agent の appagentrun.Tools と、人の頼んだレビューで
// 見る PR を決め、流れの PR が紐づいたかを見る appagentrun.Executor だけが呼ぶ。
func (s *Service) PullRequestsAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) ([]appgithub.PullRequestView, error) {
	pid, err := s.locateAsAgent(ctx, ra, id)
	if err != nil {
		return nil, err
	}
	ps, err := s.projects.AgentProjectScope(ctx, ra.WorkspaceID, ra.AgentID, pid)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.pullRequests.TaskPullRequests(ctx, ps, id)
}

// UpdateAsAgent は run ra のエージェントとしてタスク id を patch のとおりに変える。行為者は ra.Actor()(エージェントが
// 依頼者の代わりに)。親・重複元の変更は受けない(ErrValidation)。差分・保存・履歴・通知・出来事・SSE の合図は Update と
// 同じ update を通る。agent の appagentrun.Executor だけが呼ぶ。ロック順は Update と同じ(ワークスペース(FOR SHARE)→
// 本文で参照する行(FOR SHARE)→ タスク(FOR UPDATE))。
func (s *Service) UpdateAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, patch Patch) (TaskView, error) {
	if patch.SetParent || patch.HasDuplicateOf {
		return TaskView{}, fmt.Errorf("%w: an agent cannot set duplicateOf or parentId", domain.ErrValidation)
	}
	by, err := ra.Actor()
	if err != nil {
		return TaskView{}, err
	}
	var saved TaskView
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		saved = TaskView{}
		first, err := s.lockedScopeAsAgent(ctx, ra, id)
		if err != nil {
			return err
		}
		r, err := s.loadRefs(ctx, first, patch.Fields)
		if err != nil {
			return err
		}
		ps, p, cur, err := s.lockTaskAsAgent(ctx, ra, first, id)
		if err != nil {
			return err
		}
		if _, err := s.update(ctx, ps, p, by, cur, patch, r, task.Task{}, task.Task{}); err != nil {
			return err
		}
		saved, err = s.reload(ctx, ps, p, id)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}
	return saved, nil
}

// StartAsAgent は run ra を始めるときに、エージェントをタスク id の担当者に足し、ステータスの区分が backlog か
// not_started なら in_progress の既定のステータスにする(進行中より先のタスクは戻さない)。変わらなければ何も書かない。
// 行為者・書き込みの経路は UpdateAsAgent と同じ。ロック順も同じで、足しうるステータスとエージェントを、タスクを押さえる
// 前に読み(ステータスは FOR SHARE)、押さえた今のタスクから変える項目を決める。
func (s *Service) StartAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) error {
	by, err := ra.Actor()
	if err != nil {
		return err
	}
	me := task.Assignee{Kind: task.AssigneeAgent, ID: uuid.UUID(ra.AgentID)}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.lockedScopeAsAgent(ctx, ra, id)
		if err != nil {
			return err
		}
		set, err := s.statuses.LoadSet(ctx, first.Workspace())
		if err != nil {
			return err
		}
		inProgress := set.DefaultOf(status.CategoryInProgress).ID
		r, err := s.loadRefs(ctx, first, Fields{
			Status: inProgress, SetStatus: true,
			Assignees: []task.Assignee{me}, SetAssignees: true,
		})
		if err != nil {
			return err
		}
		ps, p, cur, err := s.lockTaskAsAgent(ctx, ra, first, id)
		if err != nil {
			return err
		}
		var patch Patch
		if !slices.Contains(cur.Assignees, me) {
			patch.Assignees, patch.SetAssignees = append(slices.Clone(cur.Assignees), me), true
		}
		if st, ok := set.Find(cur.StatusID); ok && st.Category.IsBeforeInProgress() {
			patch.Status, patch.SetStatus = inProgress, true
		}
		_, err = s.update(ctx, ps, p, by, cur, patch, r, task.Task{}, task.Task{})
		return err
	})
}

// locateAsAgent は run ra のエージェントのスコープでタスクの所属プロジェクトを引く。見えなければ ErrNotFound。
func (s *Service) locateAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) (project.ID, error) {
	scope, err := s.scopes.AgentScope(ctx, ra.WorkspaceID, ra.AgentID)
	if err != nil {
		return project.ID{}, err
	}
	return s.repo.Locate(ctx, scope, id)
}

// lockedScopeAsAgent はワークスペースの行を FOR SHARE で押さえ、タスク id のプロジェクトのエージェントのスコープを
// 作って PermTaskWrite を確かめる。トランザクションの中で呼ぶ。
func (s *Service) lockedScopeAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) (access.ProjectScope, error) {
	pid, err := s.locateAsAgent(ctx, ra, id)
	if err != nil {
		return access.ProjectScope{}, err
	}
	first, err := s.projects.LockedAgentProjectScope(ctx, ra.WorkspaceID, ra.AgentID, pid)
	if err != nil {
		return access.ProjectScope{}, err
	}
	if err := first.Require(access.PermTaskWrite); err != nil {
		return access.ProjectScope{}, err
	}
	return first, nil
}

// lockTaskAsAgent はタスク id を FOR UPDATE で押さえ、エージェントのスコープを作り直してプロジェクトを読む(freshScope と
// 同じく、ロックを待つ間に参加者から外された・見えないプロジェクトへ移されたときに書かないため)。
func (s *Service) lockTaskAsAgent(ctx context.Context, ra agentrun.Run, first access.ProjectScope, id task.ID) (access.ProjectScope, project.Project, task.Task, error) {
	cur, err := s.repo.FindForUpdate(ctx, first, id)
	if err != nil {
		return access.ProjectScope{}, project.Project{}, task.Task{}, err
	}
	ps, err := s.projects.AgentProjectScope(ctx, ra.WorkspaceID, ra.AgentID, cur.ProjectID)
	if err != nil {
		return access.ProjectScope{}, project.Project{}, task.Task{}, err
	}
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return access.ProjectScope{}, project.Project{}, task.Task{}, err
	}
	p, err := s.projectRows.Find(ctx, ps.Workspace(), cur.ProjectID)
	if err != nil {
		return access.ProjectScope{}, project.Project{}, task.Task{}, err
	}
	return ps, p, cur, nil
}

// update は押さえたタスク cur に patch を当て、変わった項目があれば保存して、行為者 by の履歴・通知・出来事を書き、
// SSE の合図を出す。重複元を指定したときは関連も作る。人の Update とルールの ApplyAutomation が共に通る書き込みの
// 経路(エージェントの UpdateAsAgent・StartAsAgent も通る)。r は patch で参照する行、p は cur のプロジェクト、parent と
// original は親・重複元を指定したときだけ使う。変わったかを返す。
func (s *Service) update(ctx context.Context, ps access.ProjectScope, p project.Project, by activity.Actor, cur task.Task,
	patch Patch, r refs, parent, original task.Task,
) (bool, error) {
	hasChildren := false
	if patch.SetParent && patch.HasParent {
		var err error
		if hasChildren, err = s.repo.HasChildren(ctx, ps, cur.ID); err != nil {
			return false, err
		}
	}
	after, rel, err := s.applyPatch(ctx, ps, cur, patch, r, p, parent, hasChildren, original)
	if err != nil {
		return false, err
	}
	changed := false
	if changes := task.Diff(cur, after); len(changes) > 0 {
		if err := s.repo.Save(ctx, ps, after); err != nil {
			return false, err
		}
		if err := s.record(ctx, ps, by, cur.ID, activity.EntryUpdated, changes); err != nil {
			return false, err
		}
		if err := s.notifier.TaskUpdated(ctx, ps, by, cur, after); err != nil {
			return false, err
		}
		if err := s.dispatch(ctx, ps, by, after, mention.Added(cur.Body.String(), after.Body.String())); err != nil {
			return false, err
		}
		if err := s.recordOccurrence(ctx, ps, by, occurrence.KindTaskUpdated, cur, after, changes); err != nil {
			return false, err
		}
		changed = true
	}
	if patch.HasDuplicateOf {
		if err := s.repo.CreateRelation(ctx, rel); err != nil {
			return false, err
		}
		if err := s.recordRelation(ctx, ps, activity.ByPrincipal(ps.Workspace().Principal()), activity.EntryRelationAdded, rel); err != nil {
			return false, err
		}
	}
	// 重複元を指定したときは、関連ができるので両方のタスクを出す。
	switch {
	case patch.HasDuplicateOf:
		s.publishRelated(ctx, cur.WorkspaceID, cur, original)
	case changed:
		s.events.Publish(ctx, app.TaskChanged{WorkspaceID: cur.WorkspaceID, ProjectID: cur.ProjectID, TaskID: cur.ID})
	}
	return changed, nil
}

// dispatch は人 by が本文に書いたエージェントのメンション ms から run を立てる。ルール(ApplyAutomation)・
// エージェント(UpdateAsAgent・StartAsAgent)の書き込みは update を通っても起動しない(エージェント同士が呼び合って
// 止まらなくなるのを防ぐ)。トランザクションの中で呼ぶ。
func (s *Service) dispatch(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, ms []mention.Mention) error {
	if s.agents == nil || !by.Kind.IsUser() || len(ms) == 0 {
		return nil
	}
	return s.agents.Mentioned(ctx, ps, by, t, ms, agentrun.SourceTaskBody, t.Body.String(), nil)
}

// ChildIDs はスコープのプロジェクトの、id を親に持つタスクの ID を昇順に limit 件まで返す。ルールの「子タスクへ」のアクションが
// 当てる先を決めるのに使う。
func (s *Service) ChildIDs(ctx context.Context, ps access.ProjectScope, id task.ID, limit int) ([]task.ID, error) {
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.repo.ListChildIDs(ctx, ps, id, limit)
}

// Delete はタスクを消す。子タスクを持つタスクは ErrConflict。添付は行を同じトランザクションで消し、オブジェクトは
// コミットの後に消す。返事を待っているエージェントの run は中止にする。
func (s *Service) Delete(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.lockedScopeOf(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if err := first.Require(access.PermTaskWrite); err != nil {
			return err
		}
		t, err := s.repo.FindForUpdate(ctx, first, id)
		if err != nil {
			return err
		}
		ps, _, err := s.freshScope(ctx, actor, ws, t.ProjectID)
		if err != nil {
			return err
		}
		hasChildren, err := s.repo.HasChildren(ctx, ps, id)
		if err != nil {
			return err
		}
		if err := t.CanDelete(ps, hasChildren); err != nil {
			return err
		}
		if s.agents != nil {
			if err := s.agents.TaskDeleted(ctx, t); err != nil {
				return err
			}
		}
		if err := s.attachments.RemoveForTask(ctx, ps, id); err != nil {
			return err
		}
		if err := s.repo.Delete(ctx, ps, id); err != nil {
			return err
		}
		s.events.Publish(ctx, app.TaskRemoved{WorkspaceID: ws, ProjectID: t.ProjectID, TaskID: id})
		return nil
	})
}

// Move はタスクを別のプロジェクト to へ移す。子タスクも一緒に移り、親、子(ID 順)の順に移し先の新しい番号になる。
// 移す前の ID はキーでの取得で新しいタスクに転送し、各タスクの履歴に moved を 1 行ずつ足す。to が無い・見えなければ
// ErrNotFound。ロック順は、ワークスペース(FOR SHARE)→ 移し先のプロジェクト(FOR UPDATE)→ 親と子のタスク
// (FOR UPDATE。ID 昇順)。連番は押さえた移し先のプロジェクトの行から取る。
func (s *Service) Move(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, to project.ID) (TaskView, error) {
	var moved TaskView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.lockedScopeOf(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		// 移し元を書けない人には移し先の有無を見せない。
		if err := first.Require(access.PermTaskWrite); err != nil {
			return err
		}
		target, err := s.projects.ProjectScope(ctx, actor, ws, to)
		if err != nil {
			return err
		}
		if err := target.Require(access.PermTaskWrite); err != nil {
			return err
		}
		if _, err := s.projectRows.FindForUpdate(ctx, target); err != nil {
			return err
		}
		children, err := s.repo.ListChildrenForUpdate(ctx, first, id)
		if err != nil {
			return err
		}
		cur, err := s.repo.FindForUpdate(ctx, first, id)
		if err != nil {
			return err
		}
		from, _, err := s.freshScope(ctx, actor, ws, cur.ProjectID)
		if err != nil {
			return err
		}
		dest, p, err := s.freshScope(ctx, actor, ws, to)
		if err != nil {
			return err
		}
		n, err := s.nextNumber(ctx, dest)
		if err != nil {
			return err
		}
		parent, err := cur.MoveTo(from, dest, n)
		if err != nil {
			return err
		}
		if err := s.relocate(ctx, from, dest, cur, parent); err != nil {
			return err
		}
		for _, c := range children {
			if n, err = s.nextNumber(ctx, dest); err != nil {
				return err
			}
			after, err := c.MoveWithParent(from, dest, parent, n)
			if err != nil {
				return err
			}
			if err := s.relocate(ctx, from, dest, c, after); err != nil {
				return err
			}
		}
		moved, err = s.reload(ctx, dest, p, id)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}
	return moved, nil
}

// nextNumber は ps のプロジェクトの連番を 1 つ取る。
func (s *Service) nextNumber(ctx context.Context, ps access.ProjectScope) (task.Number, error) {
	n, err := s.projectRows.NextTaskNumber(ctx, ps)
	if err != nil {
		return task.Number{}, err
	}
	return task.NewNumber(n)
}

// relocate は移したタスク after を保存し、移す前の ID(before のプロジェクトと番号)を旧 ID に足し、履歴に moved を足す。
func (s *Service) relocate(ctx context.Context, from, to access.ProjectScope, before, after task.Task) error {
	if err := s.repo.Move(ctx, from, to, after); err != nil {
		return err
	}
	if err := s.repo.AddAlias(ctx, before.WorkspaceID, before.ProjectID, before.Number, before.ID); err != nil {
		return err
	}
	if err := s.record(ctx, to, activity.ByPrincipal(to.Workspace().Principal()), before.ID, activity.EntryMoved, task.Diff(before, after)); err != nil {
		return err
	}
	s.events.Publish(ctx, app.TaskRemoved{WorkspaceID: before.WorkspaceID, ProjectID: before.ProjectID, TaskID: before.ID})
	s.events.Publish(ctx, app.TaskChanged{WorkspaceID: after.WorkspaceID, ProjectID: after.ProjectID, TaskID: after.ID})
	return nil
}

// publishRelated は関連で結ばれた 2 つのタスクの変更を、それぞれのプロジェクトで出す。
func (s *Service) publishRelated(ctx context.Context, ws workspace.ID, a, b task.Task) {
	s.events.Publish(ctx, app.TaskChanged{WorkspaceID: ws, ProjectID: a.ProjectID, TaskID: a.ID})
	s.events.Publish(ctx, app.TaskChanged{WorkspaceID: ws, ProjectID: b.ProjectID, TaskID: b.ID})
}

// AddRelation は from から to への関連を足し、両方のタスクの履歴に relation_added を足す。to が無い・別の
// ワークスペース・見えないタスクなら、区別せず ErrValidation(unknown task)。同じ組・同じ種類の関連があれば ErrConflict。
// ロック順は、ワークスペース(FOR SHARE)→ 両方のタスク(FOR UPDATE。ID 昇順)。
func (s *Service) AddRelation(ctx context.Context, actor user.ID, ws workspace.ID, from, to task.ID, kind task.RelationKind) (task.Relation, error) {
	var created task.Relation
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.lockedScopeOf(ctx, actor, ws, from)
		if err != nil {
			return err
		}
		// 権限の無い人には相手の ID の検証結果を見せない。
		if err := first.Require(access.PermTaskWrite); err != nil {
			return err
		}
		cur, other, err := s.repo.LockForRelation(ctx, first, from, to)
		if err != nil {
			return err
		}
		ps, _, err := s.freshScope(ctx, actor, ws, cur.ProjectID)
		if err != nil {
			return err
		}
		r, err := task.Relate(ps, cur, other, kind)
		if err != nil {
			return err
		}
		if err := s.repo.CreateRelation(ctx, r); err != nil {
			return err
		}
		created = r
		if err := s.recordRelation(ctx, ps, activity.ByPrincipal(ps.Workspace().Principal()), activity.EntryRelationAdded, r); err != nil {
			return err
		}
		s.publishRelated(ctx, ws, cur, other)
		return nil
	})
	if err != nil {
		return task.Relation{}, err
	}
	return created, nil
}

// RemoveRelation はタスク id の関連 rid を外し、両方のタスクの履歴に relation_removed を足す。相手のタスクが見えない
// 関連は、無い関連と同じ ErrNotFound。ロック順は AddRelation と同じ。
func (s *Service) RemoveRelation(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, rid task.RelationID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.lockedScopeOf(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if err := first.Require(access.PermTaskWrite); err != nil {
			return err
		}
		// 押さえる相手のタスクを知るために、見える関連から rid を探す。
		rels, err := s.repo.ListRelations(ctx, first, id)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(rels, func(r task.Relation) bool { return r.ID == rid })
		if i < 0 {
			return fmt.Errorf("%w: relation", domain.ErrNotFound)
		}
		other, _ := rels[i].CounterpartOf(id)
		cur, counterpart, err := s.repo.LockForRelation(ctx, first, id, other)
		if err != nil {
			return err
		}
		ps, _, err := s.freshScope(ctx, actor, ws, cur.ProjectID)
		if err != nil {
			return err
		}
		if err := s.repo.DeleteRelation(ctx, ps, id, rid); err != nil {
			return err
		}
		if err := s.recordRelation(ctx, ps, activity.ByPrincipal(ps.Workspace().Principal()), activity.EntryRelationRemoved, rels[i]); err != nil {
			return err
		}
		s.publishRelated(ctx, ws, cur, counterpart)
		return nil
	})
}

// Relations はタスクの関連を作成順に返す。相手のタスクが見えない関連は返さない。
func (s *Service) Relations(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]task.Relation, error) {
	ps, err := s.scopeOf(ctx, actor, ws, id)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.repo.ListRelations(ctx, ps, id)
}

// ListByProject はプロジェクトのタスク(子タスクを含めて平らに)を番号順に 1 ページ返す。
func (s *Service) ListByProject(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, page PageRequest) (SummaryPage, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return SummaryPage{}, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return SummaryPage{}, err
	}
	p, err := s.projectRows.Find(ctx, ps.Workspace(), pid)
	if err != nil {
		return SummaryPage{}, err
	}
	recs, more, err := s.repo.ListByProject(ctx, ps, page.After, page.Size)
	if err != nil {
		return SummaryPage{}, err
	}
	vs, err := s.views(ctx, ps, p, bodyless(recs))
	if err != nil {
		return SummaryPage{}, err
	}
	return SummaryPage{Items: summaryViews(vs), Next: nextCursor(recs, more)}, nil
}

// Activities はタスクの履歴を 1 ページ返す。ページは page.Before より古いものの新しい方からで、中は古い順。本文の変更は
// 前後の値を持たない。見えないタスクを相手にした行は返さない。
func (s *Service) Activities(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, page ActivityPageRequest) (ActivityPage, error) {
	ps, err := s.scopeOf(ctx, actor, ws, id)
	if err != nil {
		return ActivityPage{}, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return ActivityPage{}, err
	}
	items, more, err := s.repo.ListActivities(ctx, ps, id, page.Before, page.Size)
	if err != nil {
		return ActivityPage{}, err
	}
	return ActivityPage{Items: items, More: more}, nil
}

// scopeOf はタスクの所属プロジェクトを引き、そのプロジェクトの ProjectScope を作る。見えなければ ErrNotFound。
func (s *Service) scopeOf(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (access.ProjectScope, error) {
	pid, err := s.locate(ctx, actor, ws, id)
	if err != nil {
		return access.ProjectScope{}, err
	}
	return s.projects.ProjectScope(ctx, actor, ws, pid)
}

// lockedScopeOf は scopeOf と同じだが、ワークスペースの行を FOR SHARE で押さえてから ProjectScope を作る。
// トランザクションの中で呼ぶ。
func (s *Service) lockedScopeOf(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (access.ProjectScope, error) {
	pid, err := s.locate(ctx, actor, ws, id)
	if err != nil {
		return access.ProjectScope{}, err
	}
	return s.projects.LockedProjectScope(ctx, actor, ws, pid)
}

func (s *Service) locate(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (project.ID, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return project.ID{}, err
	}
	return s.repo.Locate(ctx, scope, id)
}

// freshScope はタスクやプロジェクトの行を押さえた後で ProjectScope を作り直し、プロジェクトを読む。ロックを待つ間に
// 非公開にされた・ロールが変わったときに、失った権限のまま書かないため(見えなければ ErrNotFound、書けなければ
// ErrForbidden)。
func (s *Service) freshScope(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID) (access.ProjectScope, project.Project, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return access.ProjectScope{}, project.Project{}, err
	}
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return access.ProjectScope{}, project.Project{}, err
	}
	p, err := s.projectRows.Find(ctx, ps.Workspace(), pid)
	if err != nil {
		return access.ProjectScope{}, project.Project{}, err
	}
	return ps, p, nil
}

// record は行為者 by による履歴の行を足す。
func (s *Service) record(ctx context.Context, ps access.ProjectScope, by activity.Actor, id task.ID, kind activity.EntryKind, changes []activity.Change) error {
	return s.repo.AppendActivity(ctx, workspace.ID(ps.Workspace().WorkspaceID()), activity.Entry{
		ID:      activity.NewID(),
		TaskID:  uuid.UUID(id),
		Kind:    kind,
		Actor:   by,
		Changes: changes,
		At:      s.now(),
	})
}

// recordOccurrence は行為者 by による、before から after への変更 changes(task.Diff)の出来事を送信箱に書く。作成の
// ように変更の中身が空なら before はゼロ値でよい。写しには after に紐づいたプルリクエストの数を入れる。変更の中身の
// text・url のプロパティの値は occurrence.WithoutTextValues で落とす(値を消した変更の型を before で決める)。ルールが
// 起こした変更では書かない(occurrence.Records)。
func (s *Service) recordOccurrence(ctx context.Context, ps access.ProjectScope, by activity.Actor, kind occurrence.Kind, before, after task.Task, changes []activity.Change) error {
	if !occurrence.Records(by) {
		return nil
	}
	prs, err := s.pullRequests.CountForTask(ctx, ps, after.ID)
	if err != nil {
		return err
	}
	return s.occurrences.Record(ctx, occurrence.New(kind, after, prs, by, occurrence.WithoutTextValues(changes, before, after), s.now()))
}

// recordRelation は行為者 by による関連 r の追加・削除(kind)を、両方のタスクの履歴に足す。各行は相手のタスクの ID だけを持つ。
func (s *Service) recordRelation(ctx context.Context, ps access.ProjectScope, by activity.Actor, kind activity.EntryKind, r task.Relation) error {
	for _, id := range []task.ID{r.From, r.To} {
		other, _ := r.CounterpartOf(id)
		err := s.repo.AppendActivity(ctx, workspace.ID(ps.Workspace().WorkspaceID()), activity.Entry{
			ID:            activity.NewID(),
			TaskID:        uuid.UUID(id),
			Kind:          kind,
			Actor:         by,
			Changes:       []activity.Change{},
			RelatedTaskID: uuid.UUID(other),
			At:            s.now(),
		})
		if err != nil {
			return err
		}
	}
	return nil
}
