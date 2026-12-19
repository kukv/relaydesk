package task_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// fixture はワークスペースと、そのオーナーが作ったプロジェクト、既定のステータスを持つ。
type fixture struct {
	ws       workspace.ID
	owner    user.ID
	p        project.Project
	statuses status.Set
}

func newFixture(t *testing.T, vis project.Visibility) fixture {
	t.Helper()
	ws, owner := workspace.NewID(), user.NewID()
	key, err := project.NewKey("TM")
	if err != nil {
		t.Fatal(err)
	}
	name, err := project.NewName("タスク管理")
	if err != nil {
		t.Fatal(err)
	}
	scope := access.GrantWorkspace(uuid.UUID(ws), owner.Principal(), access.RoleMember)
	p, err := project.Create(scope, key, name, project.Description{}, calendar.Period{}, vis)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{ws: ws, owner: owner, p: p, statuses: status.Defaults(ws)}
}

// otherProject は同じワークスペースの別のプロジェクトを返す。
func (f fixture) otherProject(t *testing.T) project.Project {
	t.Helper()
	p := f.p
	p.ID = project.NewID()
	return p
}

func (f fixture) scope(p project.Project, role access.ProjectRole) access.ProjectScope {
	ws := access.GrantWorkspace(uuid.UUID(f.ws), f.owner.Principal(), access.RoleMember)
	return access.GrantProject(ws, uuid.UUID(p.ID), role)
}

func (f fixture) ps() access.ProjectScope { return f.scope(f.p, access.ProjectRoleParticipant) }

func (f fixture) backlog() status.Status { return f.statuses.DefaultOf(status.CategoryNotStarted) }

func (f fixture) duplicate() status.Status {
	for _, s := range f.statuses.Statuses {
		if s.Duplicate {
			return s
		}
	}
	panic("no duplicate status")
}

func mustNumber(t *testing.T, n int) task.Number {
	t.Helper()
	num, err := task.NewNumber(n)
	if err != nil {
		t.Fatal(err)
	}
	return num
}

func mustTitle(t *testing.T, raw string) task.Title {
	t.Helper()
	title, err := task.NewTitle(raw)
	if err != nil {
		t.Fatal(err)
	}
	return title
}

// newTask は ps のプロジェクトに親の無いタスクを作る。
func newTask(t *testing.T, f fixture, ps access.ProjectScope, n int) task.Task {
	t.Helper()
	x, err := task.Create(ps, mustNumber(t, n), mustTitle(t, "タスク"), task.Body{}, f.backlog(), task.Task{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// newChild は parent の子を作る。
func newChild(t *testing.T, f fixture, parent task.Task, n int) task.Task {
	t.Helper()
	x, err := task.Create(f.ps(), mustNumber(t, n), mustTitle(t, "子"), task.Body{}, f.backlog(), parent, true, false)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestNewTitle(t *testing.T) {
	title, err := task.NewTitle("  設計  ")
	if err != nil || title.String() != "設計" {
		t.Errorf("NewTitle trim = %q, %v", title.String(), err)
	}
	if _, err := task.NewTitle(strings.Repeat("あ", 200)); err != nil {
		t.Errorf("200 chars: %v", err)
	}
	for _, raw := range []string{"", "   ", strings.Repeat("あ", 201)} {
		if _, err := task.NewTitle(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewTitle(%d chars) err = %v, want ErrValidation", len([]rune(raw)), err)
		}
	}
}

func TestNewBody(t *testing.T) {
	if _, err := task.NewBody(strings.Repeat("あ", 100000)); err != nil {
		t.Errorf("100000 chars: %v", err)
	}
	if _, err := task.NewBody(strings.Repeat("あ", 100001)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

func TestNewNumber(t *testing.T) {
	if _, err := task.NewNumber(1); err != nil {
		t.Errorf("NewNumber(1): %v", err)
	}
	for _, n := range []int{0, -1} {
		if _, err := task.NewNumber(n); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewNumber(%d) err = %v, want ErrValidation", n, err)
		}
	}
}

func TestParseKey(t *testing.T) {
	k, err := task.ParseKey("TM-42")
	if err != nil {
		t.Fatal(err)
	}
	if k.String() != "TM-42" || k.Project().String() != "TM" || k.Number().Int() != 42 {
		t.Errorf("ParseKey(TM-42) = %q", k.String())
	}
	for _, raw := range []string{"TM-0", "tm-42", "TM42", "TM-", "TM-x", "TM-042", "TM-+42", "TM--42", "TM-99999999999999999999"} {
		if _, err := task.ParseKey(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseKey(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestCreate_ChildInheritsMilestone(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	parent := newTask(t, f, f.ps(), 1)
	m := project.Milestone{ID: project.NewMilestoneID(), ProjectID: f.p.ID}
	parent, err := parent.SetMilestone(f.ps(), m, true)
	if err != nil {
		t.Fatal(err)
	}
	child := newChild(t, f, parent, 2)
	if !child.HasParent || child.ParentID != parent.ID {
		t.Errorf("parent = %v, %v", child.ParentID, child.HasParent)
	}
	if !child.HasMilestone || child.MilestoneID != m.ID {
		t.Errorf("milestone = %v, %v, want inherited", child.MilestoneID, child.HasMilestone)
	}
}

func TestCreate_ParentMustBeTopLevel(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	parent := newTask(t, f, f.ps(), 1)
	child := newChild(t, f, parent, 2)
	// 親の HasParent と parentHasParent のどちらが立っていても拒む
	tests := []struct {
		name            string
		parent          task.Task
		parentHasParent bool
	}{
		{"親の HasParent", child, false},
		{"parentHasParent", parent, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := task.Create(f.ps(), mustNumber(t, 3), mustTitle(t, "孫"), task.Body{}, f.backlog(), tt.parent, true, tt.parentHasParent)
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
		})
	}
}

func TestCreate_ParentOtherProject(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	other := f.otherProject(t)
	parent := newTask(t, f, f.scope(other, access.ProjectRoleParticipant), 1)
	_, err := task.Create(f.ps(), mustNumber(t, 1), mustTitle(t, "子"), task.Body{}, f.backlog(), parent, true, false)
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
}

func TestSetParent(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	self := newTask(t, f, f.ps(), 1)
	top := newTask(t, f, f.ps(), 2)
	child := newChild(t, f, top, 3)
	foreign := newTask(t, f, f.scope(f.otherProject(t), access.ProjectRoleParticipant), 1)

	tests := []struct {
		name            string
		parent          task.Task
		selfHasChildren bool
	}{
		{"自分自身", self, false},
		{"別のプロジェクト", foreign, false},
		{"親に親がある", child, false},
		{"自分に子がある", top, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := self.SetParent(f.ps(), tt.parent, true, tt.selfHasChildren); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
		})
	}

	got, err := self.SetParent(f.ps(), top, true, false)
	if err != nil || !got.HasParent || got.ParentID != top.ID {
		t.Fatalf("SetParent(top) = %v, %v, %v", got.ParentID, got.HasParent, err)
	}
	// 外すのは、自分に子があっても常に可
	cleared, err := child.SetParent(f.ps(), task.Task{}, false, true)
	if err != nil || cleared.HasParent {
		t.Fatalf("clear = %v, %v", cleared.HasParent, err)
	}
}

func TestChangeStatus_DuplicateRejected(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	if _, err := x.ChangeStatus(f.ps(), f.duplicate()); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
	done := f.statuses.DefaultOf(status.CategoryDone)
	got, err := x.ChangeStatus(f.ps(), done)
	if err != nil || got.StatusID != done.ID {
		t.Fatalf("ChangeStatus(done) = %v, %v", got.StatusID, err)
	}
}

func userA(id user.ID) task.Assignee {
	return task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(id)}
}

func teamA(id team.ID) task.Assignee {
	return task.Assignee{Kind: task.AssigneeTeam, ID: uuid.UUID(id)}
}

func allExist(task.Assignee) bool { return true }

func noTeams(user.ID) []team.ID { return nil }

func TestSetAssignees_PrivateProject(t *testing.T) {
	f := newFixture(t, project.VisibilityPrivate)
	x := newTask(t, f, f.ps(), 1)
	outsider, outsideTeam := user.NewID(), team.NewID()
	agent := task.Assignee{Kind: task.AssigneeAgent, ID: uuid.New()}

	for name, a := range map[string]task.Assignee{
		"参加していない人":    userA(outsider),
		"参加していないチーム":  teamA(outsideTeam),
		"エージェント(非公開)": agent,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := x.SetAssignees(f.ps(), []task.Assignee{a}, allExist, f.p, noTeams)
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
		})
	}

	// 参加者・参加チームのメンバーなら可
	member, joined := user.NewID(), team.NewID()
	p, err := f.p.AddParticipant(f.scope(f.p, access.ProjectRoleOwner), project.Participant{Kind: project.ParticipantTeam, ID: uuid.UUID(joined)}, true)
	if err != nil {
		t.Fatal(err)
	}
	teamsOf := func(u user.ID) []team.ID {
		if u == member {
			return []team.ID{joined}
		}
		return nil
	}
	if _, err := x.SetAssignees(f.ps(), []task.Assignee{userA(f.owner), userA(member), teamA(joined)}, allExist, p, teamsOf); err != nil {
		t.Fatalf("visible assignees: %v", err)
	}

	// 参加者のエージェントなら可
	p, err = p.AddParticipant(f.scope(p, access.ProjectRoleOwner), project.Participant{Kind: project.ParticipantAgent, ID: agent.ID}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.SetAssignees(f.ps(), []task.Assignee{agent}, allExist, p, noTeams); err != nil {
		t.Fatalf("participant agent: %v", err)
	}

	pub := newFixture(t, project.VisibilityPublic)
	y := newTask(t, pub, pub.ps(), 1)
	got, err := y.SetAssignees(pub.ps(), []task.Assignee{userA(outsider), teamA(outsideTeam), agent}, allExist, pub.p, noTeams)
	if err != nil || len(got.Assignees) != 3 {
		t.Fatalf("public = %v, %v", got.Assignees, err)
	}
}

func TestSetAssignees_Unknown(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	none := func(task.Assignee) bool { return false }
	_, err := x.SetAssignees(f.ps(), []task.Assignee{userA(user.NewID())}, none, f.p, noTeams)
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
}

// 今の担当者は、ワークスペースから外れた・プロジェクトを見られなくなった後も、送り直せば残る。新しく足す相手だけを確かめる。
func TestSetAssignees_KeepsCurrent(t *testing.T) {
	f := newFixture(t, project.VisibilityPrivate)
	x := newTask(t, f, f.ps(), 1)
	stale := userA(user.NewID())
	x.Assignees = []task.Assignee{stale}
	existsExceptStale := func(a task.Assignee) bool { return a != stale }

	got, err := x.SetAssignees(f.ps(), []task.Assignee{stale, userA(f.owner)}, existsExceptStale, f.p, noTeams)
	if err != nil || !slices.Equal(got.Assignees, []task.Assignee{stale, userA(f.owner)}) {
		t.Fatalf("keep stale + new visible = %v, %v", got.Assignees, err)
	}
	if _, err := x.SetAssignees(f.ps(), []task.Assignee{stale, userA(user.NewID())}, existsExceptStale, f.p, noTeams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("keep stale + new unknown: err = %v, want ErrValidation", err)
	}
	none := func(task.Assignee) bool { return false }
	if _, err := x.SetAssignees(f.ps(), []task.Assignee{stale}, none, f.p, noTeams); err != nil {
		t.Fatalf("keep stale only: %v", err)
	}
}

func TestViewerCannotWrite(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	_, err := x.Retitle(f.scope(f.p, access.ProjectRoleViewer), mustTitle(t, "変更"))
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
}

func TestOtherProjectScopeNotFound(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	_, err := x.Retitle(f.scope(f.otherProject(t), access.ProjectRoleOwner), mustTitle(t, "変更"))
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestSetMilestone_OtherProject(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	m := project.Milestone{ID: project.NewMilestoneID(), ProjectID: project.NewID()}
	if _, err := x.SetMilestone(f.ps(), m, true); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
}

func TestSetProperty(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	def := property.Definition{ID: property.NewID(), WorkspaceID: f.ws, ProjectID: f.p.ID, ProjectOnly: true, Type: property.TypeText}
	v, err := def.ParseValue(json.RawMessage(`"高"`), nil, property.Value{}, false)
	if err != nil {
		t.Fatal(err)
	}
	set, err := x.SetProperty(f.ps(), def, v, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := set.Properties[def.ID]; !ok {
		t.Fatal("value not set")
	}
	if _, ok := x.Properties[def.ID]; ok {
		t.Fatal("original task was modified")
	}
	cleared, err := set.SetProperty(f.ps(), def, property.Value{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cleared.Properties[def.ID]; ok {
		t.Fatal("value not cleared")
	}

	foreign := def
	foreign.ProjectID = project.NewID()
	if _, err := x.SetProperty(f.ps(), foreign, v, true); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("other project's definition err = %v, want ErrValidation", err)
	}
}

func TestCanDelete(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	if err := x.CanDelete(f.ps(), true); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if err := x.CanDelete(f.ps(), false); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
}

func TestMoveTo_ChildRejected(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	child := newChild(t, f, newTask(t, f, f.ps(), 1), 2)
	_, err := child.MoveTo(f.ps(), f.scope(f.otherProject(t), access.ProjectRoleParticipant), mustNumber(t, 1))
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
}

func TestMoveTo_ClearsMilestone(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x, err := newTask(t, f, f.ps(), 1).SetMilestone(f.ps(), project.Milestone{ID: project.NewMilestoneID(), ProjectID: f.p.ID}, true)
	if err != nil {
		t.Fatal(err)
	}
	other := f.otherProject(t)
	moved, err := x.MoveTo(f.ps(), f.scope(other, access.ProjectRoleParticipant), mustNumber(t, 7))
	if err != nil {
		t.Fatal(err)
	}
	if moved.HasMilestone || moved.ProjectID != other.ID || moved.Number != mustNumber(t, 7) {
		t.Errorf("moved = project %v number %d milestone %v", moved.ProjectID, moved.Number.Int(), moved.HasMilestone)
	}
	if moved.StatusID != x.StatusID || moved.ID != x.ID {
		t.Errorf("moved changed other fields: %+v", moved)
	}
	c := task.Diff(x, moved)
	fields := make([]activity.Field, 0, len(c))
	for _, ch := range c {
		fields = append(fields, ch.Field)
	}
	if !slices.Equal(fields, []activity.Field{activity.FieldMilestone, activity.FieldProject, activity.FieldNumber}) {
		t.Errorf("diff fields = %v", fields)
	}
}

func TestMoveTo_Rejected(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	other := f.otherProject(t)
	tests := []struct {
		name     string
		from, to access.ProjectScope
		want     error
	}{
		{"移し先で Viewer", f.ps(), f.scope(other, access.ProjectRoleViewer), domain.ErrForbidden},
		{"移し元で Viewer", f.scope(f.p, access.ProjectRoleViewer), f.scope(other, access.ProjectRoleOwner), domain.ErrForbidden},
		{"移し元が別のプロジェクト", f.scope(other, access.ProjectRoleOwner), f.scope(other, access.ProjectRoleOwner), domain.ErrNotFound},
		{"同じプロジェクト", f.ps(), f.ps(), domain.ErrValidation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := x.MoveTo(tt.from, tt.to, mustNumber(t, 2)); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestClone(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	parent := newTask(t, f, f.ps(), 1)
	x := newChild(t, f, parent, 2)
	x.Body, _ = task.NewBody("本文")
	x.Labels = []label.ID{label.NewID(), label.NewID()}
	x.Assignees = []task.Assignee{{Kind: task.AssigneeUser, ID: uuid.UUID(f.owner)}}
	x.MilestoneID, x.HasMilestone = project.NewMilestoneID(), true
	start, err := calendar.ParseDate("2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	x.Period, err = calendar.NewPeriod(start, true, calendar.Date{}, false)
	if err != nil {
		t.Fatal(err)
	}
	def := property.Definition{ID: property.NewID(), WorkspaceID: f.ws, ProjectID: f.p.ID, ProjectOnly: true, Type: property.TypeText}
	v, err := def.ParseValue(json.RawMessage(`"高"`), nil, property.Value{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if x, err = x.SetProperty(f.ps(), def, v, true); err != nil {
		t.Fatal(err)
	}
	initial := f.statuses.DefaultOf(status.CategoryNotStarted)
	x.StatusID = f.statuses.DefaultOf(status.CategoryDone).ID

	c, r, err := x.Clone(f.ps(), mustNumber(t, 3), initial)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID == x.ID || c.Number != mustNumber(t, 3) || c.StatusID != initial.ID || c.CreatedBy != f.ps().Workspace().Principal() {
		t.Errorf("clone identity = %+v", c)
	}
	if c.WorkspaceID != x.WorkspaceID || c.ProjectID != x.ProjectID || c.Title != x.Title || c.Body != x.Body ||
		c.MilestoneID != x.MilestoneID || c.HasMilestone != x.HasMilestone || c.ParentID != x.ParentID || c.HasParent != x.HasParent ||
		!slices.Equal(c.Labels, x.Labels) || !slices.Equal(c.Assignees, x.Assignees) || !reflect.DeepEqual(c.Properties, x.Properties) {
		t.Errorf("clone = %+v, want fields of %+v", c, x)
	}
	if c.Period != (calendar.Period{}) {
		t.Errorf("Period = %+v, want zero", c.Period)
	}
	if r.From != c.ID || r.To != x.ID || !r.Kind.IsCloned() || r.WorkspaceID != x.WorkspaceID {
		t.Errorf("relation = %+v", r)
	}
	wantLabels := slices.Clone(x.Labels)
	c.Labels = append(c.Labels[:0], label.NewID())
	c.Assignees = append(c.Assignees[:0], task.Assignee{Kind: task.AssigneeTeam, ID: uuid.New()})
	c.Properties[property.NewID()] = v
	if !slices.Equal(x.Labels, wantLabels) || x.Assignees[0].Kind != task.AssigneeUser || len(x.Properties) != 1 {
		t.Error("the original task was modified through the clone")
	}
}

func TestClone_Rejected(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	tests := []struct {
		name string
		ps   access.ProjectScope
		want error
	}{
		{"Viewer", f.scope(f.p, access.ProjectRoleViewer), domain.ErrForbidden},
		{"別のプロジェクト", f.scope(f.otherProject(t), access.ProjectRoleOwner), domain.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := x.Clone(tt.ps, mustNumber(t, 2), f.backlog()); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
	other := status.Defaults(workspace.NewID()).DefaultOf(status.CategoryNotStarted)
	if _, _, err := x.Clone(f.ps(), mustNumber(t, 2), other); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("other workspace status: err = %v, want ErrValidation", err)
	}
}

func TestMoveWithParent(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	parent := newTask(t, f, f.ps(), 1)
	child, err := newChild(t, f, parent, 2).SetMilestone(f.ps(), project.Milestone{ID: project.NewMilestoneID(), ProjectID: f.p.ID}, true)
	if err != nil {
		t.Fatal(err)
	}
	other := f.otherProject(t)
	to := f.scope(other, access.ProjectRoleParticipant)
	movedParent, err := parent.MoveTo(f.ps(), to, mustNumber(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := child.MoveWithParent(f.ps(), to, parent, mustNumber(t, 6)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("parent not moved yet: err = %v, want ErrValidation", err)
	}
	stranger := newTask(t, f, f.ps(), 3)
	if _, err := stranger.MoveWithParent(f.ps(), to, movedParent, mustNumber(t, 6)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("not a child: err = %v, want ErrValidation", err)
	}
	moved, err := child.MoveWithParent(f.ps(), to, movedParent, mustNumber(t, 6))
	if err != nil {
		t.Fatal(err)
	}
	if moved.ProjectID != other.ID || moved.Number != mustNumber(t, 6) || moved.HasMilestone || moved.ParentID != parent.ID || !moved.HasParent {
		t.Errorf("moved child = %+v", moved)
	}
}

func TestMoveTo_SameWorkspaceOnly(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	foreign := access.GrantProject(access.GrantWorkspace(uuid.New(), f.owner.Principal(), access.RoleMember), uuid.New(), access.ProjectRoleOwner)
	if _, err := x.MoveTo(f.ps(), foreign, mustNumber(t, 1)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// 人に戻すと、連絡先が担当者に加わり(今の担当者は残す)、人に戻した印が付く。連絡先がゼロ値なら担当者は変えず印だけ付ける。
// 書けないスコープは ErrForbidden、別のプロジェクトのスコープは ErrNotFound。複製には印を写さない。
func TestTask_HandBack(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	someone, contact := user.NewID(), user.NewID()
	x.Assignees = []task.Assignee{userA(someone)}

	back, err := x.HandBack(f.ps(), contact)
	if err != nil {
		t.Fatal(err)
	}
	if !back.IsHandedBack() || !slices.Equal(back.Assignees, []task.Assignee{userA(someone), userA(contact)}) {
		t.Errorf("handed back = %v %v", back.IsHandedBack(), back.Assignees)
	}
	if x.IsHandedBack() || len(x.Assignees) != 1 {
		t.Errorf("original changed: %v %v", x.IsHandedBack(), x.Assignees)
	}
	again, err := back.HandBack(f.ps(), contact)
	if err != nil || len(again.Assignees) != 2 {
		t.Errorf("hand back twice = %v, %v", again.Assignees, err)
	}
	noContact, err := x.HandBack(f.ps(), user.ID{})
	if err != nil || !noContact.IsHandedBack() || !slices.Equal(noContact.Assignees, x.Assignees) {
		t.Errorf("without contact = %v %v, %v", noContact.IsHandedBack(), noContact.Assignees, err)
	}
	if _, err := x.HandBack(f.scope(f.p, access.ProjectRoleViewer), contact); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer err = %v, want ErrForbidden", err)
	}
	if _, err := x.HandBack(f.scope(f.otherProject(t), access.ProjectRoleOwner), contact); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project err = %v, want ErrNotFound", err)
	}
	c, _, err := back.Clone(f.ps(), mustNumber(t, 2), f.backlog())
	if err != nil || c.IsHandedBack() {
		t.Errorf("clone handed back = %v, %v", c.IsHandedBack(), err)
	}
}

// 長いタイトルは今のタイトルの切り方(先頭 199 文字 + …)で切る。空は ErrValidation。
func TestClippedTitle(t *testing.T) {
	got, err := task.ClippedTitle("  " + strings.Repeat("a", 198) + " b" + strings.Repeat("c", 10))
	if err != nil || got.String() != strings.Repeat("a", 198)+"…" {
		t.Errorf("clipped = %q, %v", got, err)
	}
	if _, err := task.ClippedTitle("  "); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("blank err = %v, want ErrValidation", err)
	}
}
