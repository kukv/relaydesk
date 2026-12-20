package task_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

func date(t *testing.T, raw string) calendar.Date {
	t.Helper()
	d, err := calendar.ParseDate(raw)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func withDue(t *testing.T, raw string) task.Task {
	t.Helper()
	p, err := calendar.NewPeriod(calendar.Date{}, false, date(t, raw), true)
	if err != nil {
		t.Fatal(err)
	}
	return task.Task{Period: p}
}

func TestDueBetween_RejectsReversedRange(t *testing.T) {
	_, err := task.DueBetween(date(t, "2026-12-21"), true, date(t, "2026-12-20"), true)
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
	if _, err := task.DueBetween(date(t, "2026-12-20"), true, date(t, "2026-12-20"), true); err != nil {
		t.Fatalf("same day: %v", err)
	}
}

// 期限の範囲は両端を含み、期限の無いタスクには合わない。NoDue は期限の無いタスクにだけ合う。
func TestFilter_Due(t *testing.T) {
	between := func(from string, to string) task.DueCondition {
		var f, e calendar.Date
		if from != "" {
			f = date(t, from)
		}
		if to != "" {
			e = date(t, to)
		}
		c, err := task.DueBetween(f, from != "", e, to != "")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	none := task.Task{}
	cases := []struct {
		name string
		due  task.DueCondition
		t    task.Task
		want bool
	}{
		{"no condition, no due", task.DueCondition{}, none, true},
		{"no condition, with due", task.DueCondition{}, withDue(t, "2026-12-20"), true},
		{"from inclusive", between("2026-12-20", ""), withDue(t, "2026-12-20"), true},
		{"before from", between("2026-12-20", ""), withDue(t, "2026-12-19"), false},
		{"to inclusive", between("", "2026-12-20"), withDue(t, "2026-12-20"), true},
		{"after to", between("", "2026-12-20"), withDue(t, "2026-12-21"), false},
		{"inside range", between("2026-12-01", "2026-12-31"), withDue(t, "2026-12-15"), true},
		{"range excludes no due", between("2026-12-01", "2026-12-31"), none, false},
		{"no due matches none", task.NoDue(), none, true},
		{"no due excludes due", task.NoDue(), withDue(t, "2026-12-20"), false},
	}
	for _, c := range cases {
		if got := task.NewFilter(nil, nil, nil, c.due).Matches(c.t); got != c.want {
			t.Errorf("%s: Matches = %v, want %v", c.name, got, c.want)
		}
	}
}

// 項目の中はどれか 1 つに当たれば合い、項目の間はすべて合わなければならない。担当者は種類まで一致したものだけ当たる。
func TestFilter_StatusAssigneeLabel(t *testing.T) {
	todo, done := status.NewID(), status.NewID()
	bug, ui := label.NewID(), label.NewID()
	id := uuid.New()
	alice := task.Assignee{Kind: task.AssigneeUser, ID: id}
	tk := task.Task{StatusID: todo, Labels: []label.ID{bug}, Assignees: []task.Assignee{alice}}

	cases := []struct {
		name string
		f    task.Filter
		want bool
	}{
		{"empty", task.NewFilter(nil, nil, nil, task.DueCondition{}), true},
		{"status any of", task.NewFilter([]status.ID{done, todo}, nil, nil, task.DueCondition{}), true},
		{"status miss", task.NewFilter([]status.ID{done}, nil, nil, task.DueCondition{}), false},
		{"label any of", task.NewFilter(nil, nil, []label.ID{ui, bug}, task.DueCondition{}), true},
		{"label miss", task.NewFilter(nil, nil, []label.ID{ui}, task.DueCondition{}), false},
		{"assignee hit", task.NewFilter(nil, []task.Assignee{alice}, nil, task.DueCondition{}), true},
		{"assignee kind differs", task.NewFilter(nil, []task.Assignee{{Kind: task.AssigneeTeam, ID: id}}, nil, task.DueCondition{}), false},
		{"all fields match", task.NewFilter([]status.ID{todo}, []task.Assignee{alice}, []label.ID{bug}, task.DueCondition{}), true},
		{"one field misses", task.NewFilter([]status.ID{todo}, []task.Assignee{alice}, []label.ID{ui}, task.DueCondition{}), false},
		{"due excludes", task.NewFilter([]status.ID{todo}, nil, nil, task.NoDue()), true},
	}
	for _, c := range cases {
		if got := c.f.Matches(tk); got != c.want {
			t.Errorf("%s: Matches = %v, want %v", c.name, got, c.want)
		}
	}
}
