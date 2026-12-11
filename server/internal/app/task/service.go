// Package apptask はタスクと、その履歴のユースケース。タスクの読み書きはすべて、タスクの所属プロジェクトの
// ProjectScope(appproject.Service が作る)を通す。
package apptask

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Deps は Service が使う Repository と、他のコンテキストの読み取り。
type Deps struct {
	Repo        Repository
	Scopes      Scoper
	Projects    ProjectScoper
	ProjectRows ProjectReader
	Members     MembershipFinder
	Teams       TeamFinder
	Statuses    StatusFinder
	Labels      LabelFinder
	Properties  PropertyFinder
	Tx          app.TxRunner
	Now         func() time.Time
}

type Service struct {
	repo        Repository
	scopes      Scoper
	projects    ProjectScoper
	projectRows ProjectReader
	members     MembershipFinder
	teams       TeamFinder
	statuses    StatusFinder
	labels      LabelFinder
	properties  PropertyFinder
	tx          app.TxRunner
	now         func() time.Time
}

func NewService(d Deps) *Service {
	return &Service{
		repo:        d.Repo,
		scopes:      d.Scopes,
		projects:    d.Projects,
		projectRows: d.ProjectRows,
		members:     d.Members,
		teams:       d.Teams,
		statuses:    d.Statuses,
		labels:      d.Labels,
		properties:  d.Properties,
		tx:          d.Tx,
		now:         d.Now,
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
		if err := s.repo.Create(ctx, ps, t); err != nil {
			return err
		}
		if err := s.record(ctx, ps, t.ID, activity.EntryCreated, []activity.Change{}); err != nil {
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

// MyTasks は行為者本人か、本人が入っているチームが担当のタスクを、見られるプロジェクトのものだけ返す。並びは
// プロジェクトの作成順、その中は番号順。
func (s *Service) MyTasks(ctx context.Context, actor user.ID, ws workspace.ID) ([]TaskView, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	ts, err := s.teams.ListByMember(ctx, scope, actor)
	if err != nil {
		return nil, err
	}
	teams := make([]team.ID, 0, len(ts))
	for _, t := range ts {
		teams = append(teams, t.ID)
	}
	recs, err := s.repo.ListAssignedTo(ctx, scope, scope.Principal(), teams)
	if err != nil {
		return nil, err
	}
	// プロパティの見え方はタスクごとのプロジェクトで決まるので、プロジェクトごとに ProjectScope を作って表示用にする。
	// recs は同じプロジェクトのタスクが続いて並ぶ。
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

// Update はタスクを p のとおりに変える。変わった項目があれば保存し、履歴を 1 行足す。後勝ち。
// ロック順は、ワークスペース(FOR SHARE)→ 本文で参照する行(FOR SHARE)→ タスク(FOR UPDATE。親を変えるときは
// 自分と新しい親を ID 昇順に)。プロジェクトの行は押さえず、タスクを押さえた後で ProjectScope を作り直す。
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
		r, err := s.loadRefs(ctx, first, patch.Fields)
		if err != nil {
			return err
		}
		var cur, parent task.Task
		if patch.SetParent && patch.HasParent {
			cur, parent, err = s.repo.LockPair(ctx, first, id, patch.Parent)
		} else {
			cur, err = s.repo.FindForUpdate(ctx, first, id)
		}
		if err != nil {
			return err
		}
		ps, p, err := s.freshScope(ctx, actor, ws, cur.ProjectID)
		if err != nil {
			return err
		}
		hasChildren := false
		if patch.SetParent && patch.HasParent {
			if hasChildren, err = s.repo.HasChildren(ctx, ps, id); err != nil {
				return err
			}
		}
		after, err := s.applyPatch(ctx, ps, cur, patch, r, p, parent, hasChildren)
		if err != nil {
			return err
		}
		if changes := task.Diff(cur, after); len(changes) > 0 {
			if err := s.repo.Save(ctx, ps, after); err != nil {
				return err
			}
			if err := s.record(ctx, ps, id, activity.EntryUpdated, changes); err != nil {
				return err
			}
		}
		saved, err = s.reload(ctx, ps, p, id)
		return err
	})
	if err != nil {
		return TaskView{}, err
	}
	return saved, nil
}

// Delete はタスクを消す。子タスクを持つタスクは ErrConflict。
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
		return s.repo.Delete(ctx, ps, id)
	})
}

// ListByProject はプロジェクトのすべてのタスク(子タスクを含めて平らに)を番号順に返す。
func (s *Service) ListByProject(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID) ([]TaskView, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	p, err := s.projectRows.Find(ctx, ps.Workspace(), pid)
	if err != nil {
		return nil, err
	}
	recs, err := s.repo.ListByProject(ctx, ps)
	if err != nil {
		return nil, err
	}
	return s.views(ctx, ps, p, recs)
}

// Activities はタスクの履歴を古い順に返す。見えないタスクを相手にした行は返さない。
func (s *Service) Activities(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]activity.Entry, error) {
	ps, err := s.scopeOf(ctx, actor, ws, id)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.repo.ListActivities(ctx, ps, id)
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

// record は ps の行為者本人による履歴の行を足す。
func (s *Service) record(ctx context.Context, ps access.ProjectScope, id task.ID, kind activity.EntryKind, changes []activity.Change) error {
	return s.repo.AppendActivity(ctx, workspace.ID(ps.Workspace().WorkspaceID()), activity.Entry{
		ID:      activity.NewID(),
		TaskID:  uuid.UUID(id),
		Kind:    kind,
		Actor:   activity.ByPrincipal(ps.Workspace().Principal()),
		Changes: changes,
		At:      s.now(),
	})
}
