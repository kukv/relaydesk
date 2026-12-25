// Package tasktest はタスクのユースケースのテストで使うインメモリのフェイクを提供する。
package tasktest

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ProjectLister は行為者が見られるプロジェクトを作成順に返し、可視性を見ずにプロジェクトを引く(projecttest.Projects が満たす)。
type ProjectLister interface {
	List(ctx context.Context, scope access.WorkspaceScope) ([]project.Project, error)
	Find(ctx context.Context, scope access.WorkspaceScope, id project.ID) (project.Project, error)
}

// alias は移す前のタスクの ID(プロジェクトと番号)。
type alias struct {
	project project.ID
	number  task.Number
	task    task.ID
}

// Tasks は apptask.Repository のインメモリ実装。Locate は可視性を見ない(見られるかは Service が作る ProjectScope が
// 判定する。本物は visibleProjectIDs で絞る)。ListActivities も相手のタスクの可視性を見ない。ListAssignedTo・ListVisible と
// FindByKey(旧 ID では今のタスクのプロジェクト)と LockForRelation の相手は projects.List(domain の RoleFor で判定する)で見られるプロジェクトに絞る。
// ListRelations は相手のタスクの可視性を見ない。トランザクションと
// ロックは持たないので、ロールバックや同時実行を確かめるテストでは使わない。
type Tasks struct {
	tasks      []apptask.TaskRecord
	activities []activity.Entry
	relations  []task.Relation
	aliases    []alias
	projects   ProjectLister
	now        func() time.Time
}

func NewTasks(projects ProjectLister, now func() time.Time) *Tasks {
	return &Tasks{projects: projects, now: now}
}

func (f *Tasks) Locate(_ context.Context, scope access.WorkspaceScope, id task.ID) (project.ID, error) {
	for _, r := range f.tasks {
		if r.Task.ID == id && uuid.UUID(r.Task.WorkspaceID) == scope.WorkspaceID() {
			return r.Task.ProjectID, nil
		}
	}
	return project.ID{}, fmt.Errorf("%w: task", domain.ErrNotFound)
}

func (f *Tasks) Create(_ context.Context, ps access.ProjectScope, t task.Task) error {
	if !inProject(ps, t) {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	if slices.ContainsFunc(f.tasks, func(r apptask.TaskRecord) bool {
		return r.Task.ProjectID == t.ProjectID && r.Task.Number == t.Number
	}) {
		return fmt.Errorf("%w: task number already used", domain.ErrConflict)
	}
	if t.HasIssue && slices.ContainsFunc(f.tasks, func(r apptask.TaskRecord) bool {
		return r.Task.WorkspaceID == t.WorkspaceID && r.Task.HasIssue &&
			r.Task.Issue.RepositoryID() == t.Issue.RepositoryID() && r.Task.Issue.Number() == t.Issue.Number()
	}) {
		return fmt.Errorf("%w: issue already imported", domain.ErrConflict)
	}
	now := f.now()
	f.tasks = append(f.tasks, apptask.TaskRecord{Task: clone(t), CreatedAt: now, UpdatedAt: now})
	return nil
}

func (f *Tasks) Find(_ context.Context, ps access.ProjectScope, id task.ID) (apptask.TaskRecord, error) {
	i := f.indexOf(ps, id)
	if i < 0 {
		return apptask.TaskRecord{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	r := f.tasks[i]
	r.Task = clone(r.Task)
	return r, nil
}

func (f *Tasks) FindForUpdate(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error) {
	r, err := f.Find(ctx, ps, id)
	return r.Task, err
}

func (f *Tasks) FindShared(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error) {
	return f.FindForUpdate(ctx, ps, id)
}

func (f *Tasks) LockPair(ctx context.Context, ps access.ProjectScope, a, b task.ID) (task.Task, task.Task, error) {
	ta, errA := f.FindForUpdate(ctx, ps, a)
	tb, errB := f.FindForUpdate(ctx, ps, b)
	if errA != nil || errB != nil {
		return task.Task{}, task.Task{}, fmt.Errorf("%w: unknown task", domain.ErrValidation)
	}
	return ta, tb, nil
}

// ListChildrenForUpdate は ID 昇順に返す。
func (f *Tasks) ListChildrenForUpdate(_ context.Context, ps access.ProjectScope, parent task.ID) ([]task.Task, error) {
	out := []task.Task{}
	for _, r := range f.tasks {
		if inProject(ps, r.Task) && r.Task.HasParent && r.Task.ParentID == parent {
			out = append(out, clone(r.Task))
		}
	}
	slices.SortFunc(out, func(a, b task.Task) int { return slices.Compare(a.ID[:], b.ID[:]) })
	return out, nil
}

func (f *Tasks) HasChildren(_ context.Context, ps access.ProjectScope, id task.ID) (bool, error) {
	return slices.ContainsFunc(f.tasks, func(r apptask.TaskRecord) bool {
		return inProject(ps, r.Task) && r.Task.HasParent && r.Task.ParentID == id
	}), nil
}

func (f *Tasks) ListChildIDs(_ context.Context, ps access.ProjectScope, parent task.ID, limit int) ([]task.ID, error) {
	out := []task.ID{}
	for _, r := range f.tasks {
		if inProject(ps, r.Task) && r.Task.HasParent && r.Task.ParentID == parent {
			out = append(out, r.Task.ID)
		}
	}
	slices.SortFunc(out, func(a, b task.ID) int { return slices.Compare(a[:], b[:]) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *Tasks) Save(_ context.Context, ps access.ProjectScope, t task.Task) error {
	i := f.indexOf(ps, t.ID)
	if i < 0 || !inProject(ps, t) {
		return fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	f.tasks[i].Task = clone(t)
	f.tasks[i].UpdatedAt = f.now()
	return nil
}

func (f *Tasks) Move(_ context.Context, from, to access.ProjectScope, t task.Task) error {
	i := f.indexOf(from, t.ID)
	if i < 0 || !inProject(to, t) {
		return fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	if slices.ContainsFunc(f.tasks, func(r apptask.TaskRecord) bool {
		return r.Task.ProjectID == t.ProjectID && r.Task.Number == t.Number
	}) {
		return fmt.Errorf("%w: task number already used", domain.ErrConflict)
	}
	cur := f.tasks[i].Task
	cur.ProjectID, cur.Number = t.ProjectID, t.Number
	cur.MilestoneID, cur.HasMilestone = t.MilestoneID, t.HasMilestone
	f.tasks[i].Task = cur
	f.tasks[i].UpdatedAt = f.now()
	return nil
}

func (f *Tasks) AddAlias(_ context.Context, _ workspace.ID, pid project.ID, n task.Number, id task.ID) error {
	if slices.ContainsFunc(f.aliases, func(a alias) bool { return a.project == pid && a.number == n }) {
		return fmt.Errorf("%w: task alias already exists", domain.ErrConflict)
	}
	f.aliases = append(f.aliases, alias{project: pid, number: n, task: id})
	return nil
}

func (f *Tasks) Delete(_ context.Context, ps access.ProjectScope, id task.ID) error {
	i := f.indexOf(ps, id)
	if i < 0 {
		return fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	f.tasks = slices.Delete(f.tasks, i, i+1)
	f.activities = slices.DeleteFunc(f.activities, func(e activity.Entry) bool { return e.TaskID == uuid.UUID(id) })
	f.relations = slices.DeleteFunc(f.relations, func(r task.Relation) bool { return r.From == id || r.To == id })
	f.aliases = slices.DeleteFunc(f.aliases, func(a alias) bool { return a.task == id })
	return nil
}

func (f *Tasks) LockForRelation(ctx context.Context, ps access.ProjectScope, from, to task.ID) (task.Task, task.Task, error) {
	tf, err := f.FindForUpdate(ctx, ps, from)
	if err != nil {
		return task.Task{}, task.Task{}, err
	}
	visible, err := f.projects.List(ctx, ps.Workspace())
	if err != nil {
		return task.Task{}, task.Task{}, err
	}
	for _, r := range f.tasks {
		if r.Task.ID == to && r.Task.WorkspaceID == tf.WorkspaceID &&
			slices.ContainsFunc(visible, func(p project.Project) bool { return p.ID == r.Task.ProjectID }) {
			return tf, clone(r.Task), nil
		}
	}
	return task.Task{}, task.Task{}, fmt.Errorf("%w: unknown task", domain.ErrValidation)
}

func (f *Tasks) CreateRelation(_ context.Context, r task.Relation) error {
	if slices.ContainsFunc(f.relations, func(x task.Relation) bool { return x.From == r.From && x.To == r.To && x.Kind == r.Kind }) {
		return fmt.Errorf("%w: relation already exists", domain.ErrConflict)
	}
	f.relations = append(f.relations, r)
	return nil
}

func (f *Tasks) DeleteRelation(_ context.Context, ps access.ProjectScope, id task.ID, rid task.RelationID) error {
	i := slices.IndexFunc(f.relations, func(r task.Relation) bool { return r.ID == rid && (r.From == id || r.To == id) })
	if i < 0 || f.indexOf(ps, id) < 0 {
		return fmt.Errorf("%w: relation", domain.ErrNotFound)
	}
	f.relations = slices.Delete(f.relations, i, i+1)
	return nil
}

func (f *Tasks) ListRelations(_ context.Context, ps access.ProjectScope, id task.ID) ([]task.Relation, error) {
	out := []task.Relation{}
	if f.indexOf(ps, id) < 0 {
		return out, nil
	}
	for _, r := range f.relations {
		if r.From == id || r.To == id {
			out = append(out, r)
		}
	}
	return out, nil
}

// ListBlockers は相手のタスクの可視性を見ずに、プロジェクトの ID(バイト列)・番号の順に返す(本物は tasks.project_id の順)。
func (f *Tasks) ListBlockers(_ context.Context, ps access.ProjectScope, id task.ID) ([]apptask.Blocker, error) {
	out := []apptask.Blocker{}
	if f.indexOf(ps, id) < 0 {
		return out, nil
	}
	for _, r := range f.relations {
		if r.To != id || !r.Kind.IsBlocks() {
			continue
		}
		if i := slices.IndexFunc(f.tasks, func(x apptask.TaskRecord) bool { return x.Task.ID == r.From }); i >= 0 {
			t := f.tasks[i].Task
			out = append(out, apptask.Blocker{ProjectID: t.ProjectID, Number: t.Number, Title: t.Title, StatusID: t.StatusID})
		}
	}
	slices.SortFunc(out, func(a, b apptask.Blocker) int {
		if c := slices.Compare(a.ProjectID[:], b.ProjectID[:]); c != 0 {
			return c
		}
		return a.Number.Int() - b.Number.Int()
	})
	return out, nil
}

// ListByProject は番号順に返す。
func (f *Tasks) ListByProject(_ context.Context, ps access.ProjectScope, after task.Cursor, size task.PageSize) ([]apptask.SummaryRecord, bool, error) {
	out := []apptask.TaskRecord{}
	for _, r := range f.tasks {
		if inProject(ps, r.Task) && (after.IsZero() || r.Task.Number.Int() > after.Number().Int()) {
			r.Task = clone(r.Task)
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b apptask.TaskRecord) int { return a.Task.Number.Int() - b.Task.Number.Int() })
	return page(out, size)
}

// ListAssignedTo は見られる(アーカイブしていない)プロジェクトの作成順、その中は番号順に返す。
func (f *Tasks) ListAssignedTo(ctx context.Context, scope access.WorkspaceScope, who principal.Principal, teams []team.ID, after task.Cursor, size task.PageSize) ([]apptask.SummaryRecord, bool, error) {
	recs, err := f.across(ctx, scope, after)
	if err != nil {
		return nil, false, err
	}
	assigned := func(a task.Assignee) bool {
		if a.Kind.IsTeam() {
			return slices.Contains(teams, team.ID(a.ID))
		}
		return a.ID == who.ID && a.Kind.IsUser() == who.Kind.IsUser()
	}
	recs = slices.DeleteFunc(recs, func(r apptask.TaskRecord) bool { return !slices.ContainsFunc(r.Task.Assignees, assigned) })
	return page(recs, size)
}

// ListVisible は見られる(アーカイブしていない)プロジェクトの作成順、その中は番号順に返す。
func (f *Tasks) ListVisible(ctx context.Context, scope access.WorkspaceScope, after task.Cursor, size task.PageSize) ([]apptask.SummaryRecord, bool, error) {
	recs, err := f.across(ctx, scope, after)
	if err != nil {
		return nil, false, err
	}
	return page(recs, size)
}

// across は見られる(アーカイブしていない)プロジェクトのタスクのうち after より後ろを、プロジェクトの並び順、その中は
// 番号順に返す。カーソルのプロジェクトは、返すタスクが無くても(アーカイブ済みでも)並びの位置として使う。
func (f *Tasks) across(ctx context.Context, scope access.WorkspaceScope, after task.Cursor) ([]apptask.TaskRecord, error) {
	ps, err := f.projects.List(ctx, scope)
	if err != nil {
		return nil, err
	}
	if !after.IsZero() {
		i := slices.IndexFunc(ps, func(p project.Project) bool { return p.ID == after.Project() })
		if i < 0 {
			return nil, nil
		}
		ps = ps[i:]
	}
	out := []apptask.TaskRecord{}
	for _, p := range ps {
		// アーカイブ済みのプロジェクトのタスクは出さない(infra/db と同じ)
		if p.IsArchived() {
			continue
		}
		for _, r := range f.byNumber(p.ID) {
			if p.ID != after.Project() || r.Task.Number.Int() > after.Number().Int() {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// page は先頭から size 件を返し、続きがあれば true を返す。
func page(recs []apptask.TaskRecord, size task.PageSize) ([]apptask.SummaryRecord, bool, error) {
	more := len(recs) > size.Int()
	if more {
		recs = recs[:size.Int()]
	}
	return summaries(recs), more, nil
}

// summaries は本物と同じく、本文を持たない形にする。
func summaries(recs []apptask.TaskRecord) []apptask.SummaryRecord {
	out := make([]apptask.SummaryRecord, 0, len(recs))
	for _, r := range recs {
		t := clone(r.Task)
		t.Body = task.Body{}
		out = append(out, apptask.SummaryRecord{Task: task.Summary(t), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
	}
	return out
}

func (f *Tasks) FindByKey(ctx context.Context, scope access.WorkspaceScope, key task.Key) (task.Task, error) {
	ps, err := f.projects.List(ctx, scope)
	if err != nil {
		return task.Task{}, err
	}
	for _, p := range ps {
		if p.Key != key.Project() {
			continue
		}
		for _, r := range f.byNumber(p.ID) {
			if r.Task.Number == key.Number() {
				return r.Task, nil
			}
		}
	}
	for _, a := range f.aliases {
		old, err := f.projects.Find(ctx, scope, a.project)
		if err != nil || old.Key != key.Project() || a.number != key.Number() {
			continue
		}
		for _, r := range f.tasks {
			if r.Task.ID == a.task && slices.ContainsFunc(ps, func(p project.Project) bool { return p.ID == r.Task.ProjectID }) {
				return clone(r.Task), nil
			}
		}
	}
	return task.Task{}, fmt.Errorf("%w: task", domain.ErrNotFound)
}

// ImportedIssues は取り込んだタスクを Issue の番号順に返す。見えるかは projects.List(domain の RoleFor で判定する)で決める。
func (f *Tasks) ImportedIssues(ctx context.Context, scope access.WorkspaceScope, repositoryID int64) ([]apptask.ImportedIssue, error) {
	visible, err := f.projects.List(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := []apptask.ImportedIssue{}
	for _, r := range f.tasks {
		t := r.Task
		if uuid.UUID(t.WorkspaceID) != scope.WorkspaceID() || !t.HasIssue || t.Issue.RepositoryID() != repositoryID {
			continue
		}
		imported := apptask.ImportedIssue{Number: t.Issue.Number()}
		if i := slices.IndexFunc(visible, func(p project.Project) bool { return p.ID == t.ProjectID }); i >= 0 {
			imported.Task, imported.Key, imported.Visible = t.ID, task.NewKey(visible[i].Key, t.Number), true
		}
		out = append(out, imported)
	}
	slices.SortFunc(out, func(a, b apptask.ImportedIssue) int { return a.Number - b.Number })
	return out, nil
}

// byNumber はプロジェクト pid のタスクのコピーを番号順に返す。
func (f *Tasks) FindIDByNumber(_ context.Context, ps access.ProjectScope, n task.Number) (task.ID, error) {
	for _, r := range f.tasks {
		if inProject(ps, r.Task) && r.Task.Number == n {
			return r.Task.ID, nil
		}
	}
	return task.ID{}, fmt.Errorf("%w: task", domain.ErrNotFound)
}

func (f *Tasks) byNumber(pid project.ID) []apptask.TaskRecord {
	out := []apptask.TaskRecord{}
	for _, r := range f.tasks {
		if r.Task.ProjectID == pid {
			r.Task = clone(r.Task)
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b apptask.TaskRecord) int { return a.Task.Number.Int() - b.Task.Number.Int() })
	return out
}

func (f *Tasks) AppendActivity(_ context.Context, _ workspace.ID, e activity.Entry) error {
	f.activities = append(f.activities, e)
	return nil
}

// ListActivities は足した順(古い順)に持っている行から、before より古いものの末尾を返す。本物と違い、本文の変更の
// From / To も返す。
func (f *Tasks) ListActivities(_ context.Context, ps access.ProjectScope, id task.ID, before activity.Cursor, size task.PageSize) ([]activity.Entry, bool, error) {
	out := []activity.Entry{}
	if f.indexOf(ps, id) < 0 {
		return out, false, nil
	}
	for _, e := range f.activities {
		if e.TaskID == uuid.UUID(id) {
			out = append(out, e)
		}
	}
	if !before.IsZero() {
		if i := slices.IndexFunc(out, func(e activity.Entry) bool { return e.ID == before.ID() }); i >= 0 {
			out = out[:i]
		}
	}
	older := max(len(out)-size.Int(), 0)
	return out[older:], older > 0, nil
}

func (f *Tasks) RemoveTeamAssignee(_ context.Context, ws workspace.ID, id team.ID) error {
	for i, r := range f.tasks {
		if r.Task.WorkspaceID != ws {
			continue
		}
		t := clone(r.Task)
		t.Assignees = slices.DeleteFunc(t.Assignees, func(a task.Assignee) bool { return a.Kind.IsTeam() && a.ID == uuid.UUID(id) })
		f.tasks[i].Task = t
	}
	return nil
}

func (f *Tasks) indexOf(ps access.ProjectScope, id task.ID) int {
	return slices.IndexFunc(f.tasks, func(r apptask.TaskRecord) bool { return r.Task.ID == id && inProject(ps, r.Task) })
}

func inProject(ps access.ProjectScope, t task.Task) bool {
	return uuid.UUID(t.ProjectID) == ps.ProjectID() && uuid.UUID(t.WorkspaceID) == ps.Workspace().WorkspaceID()
}

// clone はラベル・担当者・プロパティの値を共有しないコピーを返す。
func clone(t task.Task) task.Task {
	t.Labels = slices.Clone(t.Labels)
	t.Assignees = slices.Clone(t.Assignees)
	t.Properties = maps.Clone(t.Properties)
	return t
}

var _ apptask.Repository = (*Tasks)(nil)
