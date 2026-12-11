package project_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func milestoneScope(p project.Project, role access.ProjectRole) access.ProjectScope {
	ws := userScope(p.WorkspaceID, user.NewID(), access.RoleMember)
	return access.GrantProject(ws, uuid.UUID(p.ID), role)
}

func newMilestone(t *testing.T, ps access.ProjectScope) project.Milestone {
	t.Helper()
	name, err := project.NewName("v1.0")
	if err != nil {
		t.Fatal(err)
	}
	m, err := project.NewMilestone(ps, name, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestNewMilestone(t *testing.T) {
	p := newProject(t, workspace.NewID(), user.NewID(), project.VisibilityPublic)
	m := newMilestone(t, milestoneScope(p, access.ProjectRoleParticipant))
	if m.ProjectID != p.ID || !m.Status.IsNotStarted() || m.ID == (project.MilestoneID{}) {
		t.Errorf("milestone = %+v", m)
	}
}

// マイルストーンの名前と説明の検証は、プロジェクトと同じ上限で、メッセージはマイルストーンのものにする。
func TestNewMilestoneNameAndDescription(t *testing.T) {
	if n, err := project.NewMilestoneName("  v1.0  "); err != nil || n.String() != "v1.0" {
		t.Errorf("NewMilestoneName = %q, %v", n.String(), err)
	}
	_, err := project.NewMilestoneName(" ")
	if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "milestone name") {
		t.Errorf("blank name: err = %v, want ErrValidation about milestone name", err)
	}
	if _, err := project.NewMilestoneDescription(strings.Repeat("あ", 2000)); err != nil {
		t.Errorf("2000 characters: %v", err)
	}
	_, err = project.NewMilestoneDescription(strings.Repeat("あ", 2001))
	if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "milestone description") {
		t.Errorf("2001 characters: err = %v, want ErrValidation about milestone description", err)
	}
}

func TestMilestone_ViewerCannotWrite(t *testing.T) {
	p := newProject(t, workspace.NewID(), user.NewID(), project.VisibilityPublic)
	m := newMilestone(t, milestoneScope(p, access.ProjectRoleParticipant))
	viewer := milestoneScope(p, access.ProjectRoleViewer)
	name, _ := project.NewName("x")

	if _, err := project.NewMilestone(viewer, name, project.Description{}, calendar.Period{}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("NewMilestone: %v, want ErrForbidden", err)
	}
	if _, err := m.Update(viewer, name, project.Description{}, calendar.Period{}, project.StatusDone); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Update: %v, want ErrForbidden", err)
	}
	if err := m.CanDelete(viewer); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("CanDelete: %v, want ErrForbidden", err)
	}
}

func TestMilestone_Update(t *testing.T) {
	p := newProject(t, workspace.NewID(), user.NewID(), project.VisibilityPublic)
	ps := milestoneScope(p, access.ProjectRoleParticipant)
	m := newMilestone(t, ps)
	name, _ := project.NewName("v2.0")
	got, err := m.Update(ps, name, project.Description{}, calendar.Period{}, project.StatusInProgress)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != m.ID || got.Name.String() != "v2.0" || !got.Status.IsInProgress() || m.Name.String() != "v1.0" {
		t.Errorf("updated = %+v, original = %+v", got, m)
	}
	if err := m.CanDelete(ps); err != nil {
		t.Errorf("CanDelete: %v", err)
	}
}

// 別のプロジェクトのスコープでは、マイルストーンの存在を漏らさず ErrNotFound。
func TestMilestone_OtherProjectScopeIsNotFound(t *testing.T) {
	ws := workspace.NewID()
	p := newProject(t, ws, user.NewID(), project.VisibilityPublic)
	q := newProject(t, ws, user.NewID(), project.VisibilityPublic)
	m := newMilestone(t, milestoneScope(p, access.ProjectRoleOwner))
	other := milestoneScope(q, access.ProjectRoleOwner)
	name, _ := project.NewName("x")
	if _, err := m.Update(other, name, project.Description{}, calendar.Period{}, project.StatusDone); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Update: %v, want ErrNotFound", err)
	}
	if err := m.CanDelete(other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("CanDelete: %v, want ErrNotFound", err)
	}
}
