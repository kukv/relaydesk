package task

import (
	"fmt"
	"slices"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/status"
)

// DueCondition はタスクの期限(期間の終わり)の条件。ゼロ値は期限で絞らない。
type DueCondition struct {
	from, to       calendar.Date
	hasFrom, hasTo bool
	none           bool
}

// DueBetween は期限が from 以降・to 以前(両端を含む)のタスクに合う条件を作る。片方だけでもよく、両方無ければ
// 絞らない。期限の無いタスクには合わない。from が to より後なら ErrValidation。
func DueBetween(from calendar.Date, hasFrom bool, to calendar.Date, hasTo bool) (DueCondition, error) {
	if hasFrom && hasTo && to.Before(from) {
		return DueCondition{}, fmt.Errorf("%w: dueFrom must not be after dueTo", domain.ErrValidation)
	}
	return DueCondition{from: from, to: to, hasFrom: hasFrom, hasTo: hasTo}, nil
}

// NoDue は期限の無いタスクにだけ合う条件。
func NoDue() DueCondition {
	return DueCondition{none: true}
}

func (c DueCondition) matches(p calendar.Period) bool {
	due, ok := p.End()
	if c.none {
		return !ok
	}
	if !c.hasFrom && !c.hasTo {
		return true
	}
	if !ok {
		return false
	}
	return (!c.hasFrom || !due.Before(c.from)) && (!c.hasTo || !c.to.Before(due))
}

// Filter はタスクを探す条件。項目ごとに、指定した値のどれか 1 つに当たれば合い(OR)、指定した項目はすべて
// 合わなければならない(AND)。空の項目は絞らない。
type Filter struct {
	statuses  []status.ID
	assignees []Assignee
	labels    []label.ID
	due       DueCondition
}

func NewFilter(statuses []status.ID, assignees []Assignee, labels []label.ID, due DueCondition) Filter {
	return Filter{
		statuses:  slices.Clone(statuses),
		assignees: slices.Clone(assignees),
		labels:    slices.Clone(labels),
		due:       due,
	}
}

// Matches は t が条件に合うかを返す。担当者は種類と ID の両方が一致したものを当たりとする(チームを指定しても、
// そのチームの人が担当のタスクには当たらない)。
func (f Filter) Matches(t Task) bool {
	if len(f.statuses) > 0 && !slices.Contains(f.statuses, t.StatusID) {
		return false
	}
	if len(f.assignees) > 0 && !slices.ContainsFunc(t.Assignees, func(a Assignee) bool { return slices.Contains(f.assignees, a) }) {
		return false
	}
	if len(f.labels) > 0 && !slices.ContainsFunc(t.Labels, func(l label.ID) bool { return slices.Contains(f.labels, l) }) {
		return false
	}
	return f.due.matches(t.Period)
}
