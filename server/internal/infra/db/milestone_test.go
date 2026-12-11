package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

func saveMilestone(t *testing.T, f projectFixture, ps access.ProjectScope, name, due string) project.Milestone {
	t.Helper()
	n, _ := project.NewName(name)
	var period calendar.Period
	if due != "" {
		d, err := calendar.ParseDate(due)
		if err != nil {
			t.Fatal(err)
		}
		if period, err = calendar.NewPeriod(calendar.Date{}, false, d, true); err != nil {
			t.Fatal(err)
		}
	}
	m, err := project.NewMilestone(ps, n, project.Description{}, period)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.CreateMilestone(context.Background(), ps, m); err != nil {
		t.Fatal(err)
	}
	return m
}

// 期限の昇順で、期限なしは最後。別のプロジェクトのものは混ざらない。
func TestProjectRepository_ListMilestonesOrder(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	p, q := newProject(t, f.a, "PP", project.VisibilityPublic), newProject(t, f.a, "QQ", project.VisibilityPublic)
	for _, x := range []project.Project{p, q} {
		if err := f.repo.Create(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	ps, qs := ownerScope(p, f.a), ownerScope(q, f.a)
	none := saveMilestone(t, f, ps, "none", "")
	late := saveMilestone(t, f, ps, "late", "2027-01-01")
	early := saveMilestone(t, f, ps, "early", "2026-12-01")
	saveMilestone(t, f, qs, "other", "2026-01-01")

	got, err := f.repo.ListMilestones(ctx, ps)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != early.ID || got[1].ID != late.ID || got[2].ID != none.ID {
		t.Errorf("order = %+v", got)
	}
	if d, ok := got[0].Period.End(); !ok || d.String() != "2026-12-01" {
		t.Errorf("due = %v %v", d, ok)
	}
}

// FOR UPDATE / 保存 / 削除は別のプロジェクトのものを ErrNotFound にし、FindMilestoneShared は ErrValidation にする。
func TestProjectRepository_MilestoneOtherProject(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	p, q := newProject(t, f.a, "PP", project.VisibilityPublic), newProject(t, f.a, "QQ", project.VisibilityPublic)
	for _, x := range []project.Project{p, q} {
		if err := f.repo.Create(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	ps, qs := ownerScope(p, f.a), ownerScope(q, f.a)
	m := saveMilestone(t, f, qs, "q", "")

	if _, err := f.repo.FindMilestoneForUpdate(ctx, ps, m.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindMilestoneForUpdate: %v, want ErrNotFound", err)
	}
	if err := f.repo.SaveMilestone(ctx, ps, m); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("SaveMilestone: %v, want ErrNotFound", err)
	}
	if err := f.repo.DeleteMilestone(ctx, ps, m.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("DeleteMilestone: %v, want ErrNotFound", err)
	}
	if _, err := f.repo.FindMilestoneShared(ctx, ps, m.ID); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("FindMilestoneShared(other project): %v, want ErrValidation", err)
	}
	if _, err := f.repo.FindMilestoneShared(ctx, qs, project.NewMilestoneID()); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("FindMilestoneShared(missing): %v, want ErrValidation", err)
	}
	if got, err := f.repo.FindMilestoneShared(ctx, qs, m.ID); err != nil || got.ID != m.ID {
		t.Errorf("FindMilestoneShared(own) = %+v, %v", got, err)
	}
	if got, _ := f.repo.ListMilestones(ctx, qs); len(got) != 1 {
		t.Errorf("Q's milestones: %+v", got)
	}
}
