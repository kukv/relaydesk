// Package status はワークスペースのタスクのステータスと、その分類のドメインモデル。
// ワークスペースのステータス全体(Set)を 1 つの集約として扱い、並び順・分類ごとの既定・名前の一意性を守る。
package status

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const maxNameLength = 50

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid status id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Name はステータスの名前。trim 後 1〜50 文字。ワークスペースの中で一意。
type Name struct {
	v string
}

func NewName(raw string) (Name, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxNameLength {
		return Name{}, fmt.Errorf("%w: status name must be 1-%d characters", domain.ErrValidation, maxNameLength)
	}
	return Name{v: v}, nil
}

func (n Name) String() string {
	return n.v
}

// Category はステータスの分類。作成後は変えられない。
type Category string

const (
	CategoryBacklog    Category = "backlog"
	CategoryNotStarted Category = "not_started"
	CategoryInProgress Category = "in_progress"
	CategoryOnHold     Category = "on_hold"
	CategoryInReview   Category = "in_review"
	CategoryDone       Category = "done"
	CategoryCanceled   Category = "canceled"
)

// categories はすべての分類を表示の順に並べたもの。各分類に 1 つ以上のステータスが要る。
var categories = []Category{CategoryBacklog, CategoryNotStarted, CategoryInProgress, CategoryOnHold, CategoryInReview, CategoryDone, CategoryCanceled}

func ParseCategory(raw string) (Category, error) {
	c := Category(raw)
	if slices.Contains(categories, c) {
		return c, nil
	}
	return "", fmt.Errorf("%w: invalid status category %q", domain.ErrValidation, raw)
}

func (c Category) IsBacklog() bool    { return c == CategoryBacklog }
func (c Category) IsNotStarted() bool { return c == CategoryNotStarted }
func (c Category) IsInProgress() bool { return c == CategoryInProgress }
func (c Category) IsOnHold() bool     { return c == CategoryOnHold }
func (c Category) IsInReview() bool   { return c == CategoryInReview }
func (c Category) IsDone() bool       { return c == CategoryDone }
func (c Category) IsCanceled() bool   { return c == CategoryCanceled }

// IsBeforeInProgress は進行中より前の分類(backlog・not_started)かを返す。エージェントが作業を始めるとき、この分類の
// タスクだけを進行中にする(進行中より先にあるタスクは戻さない)。
func (c Category) IsBeforeInProgress() bool { return c.IsBacklog() || c.IsNotStarted() }

// IsClosed は終わった分類(done・canceled)かを返す。自動修正は、人が完了か中止にしたタスクで run を立てない。
func (c Category) IsClosed() bool { return c.IsDone() || c.IsCanceled() }

// Status はタスクの状態の 1 つ。Duplicate は「重複扱い」の印で、canceled の分類にだけ付けられる。
// Position はワークスペースの中での並び順(0 から)。
type Status struct {
	ID          ID
	WorkspaceID workspace.ID
	Name        Name
	Color       color.Color
	Category    Category
	Duplicate   bool
	Position    int
}

// Set はワークスペースのすべてのステータスを並び順に持つ集約。変える操作はすべて PermWorkspaceConfigure が要る。
type Set struct {
	Statuses []Status
}

// Defaults は新しいワークスペースに入れる既定のステータスを返す。
func Defaults(ws workspace.ID) Set {
	defs := []struct {
		name, color string
		cat         Category
		duplicate   bool
	}{
		{"Backlog", "#94a3b8", CategoryBacklog, false},
		{"ToDo", "#64748b", CategoryNotStarted, false},
		{"In Progress", "#ca8a04", CategoryInProgress, false},
		{"On Hold", "#9333ea", CategoryOnHold, false},
		{"In Review", "#16a34a", CategoryInReview, false},
		{"Done", "#2563eb", CategoryDone, false},
		{"Cancel", "#9ca3af", CategoryCanceled, false},
		{"Duplicate", "#9ca3af", CategoryCanceled, true},
	}
	out := make([]Status, 0, len(defs))
	for i, d := range defs {
		n, _ := NewName(d.name)
		c, _ := color.New(d.color)
		out = append(out, Status{ID: NewID(), WorkspaceID: ws, Name: n, Color: c, Category: d.cat, Duplicate: d.duplicate, Position: i})
	}
	return Set{Statuses: out}
}

// Find は id のステータスを返す。
func (s Set) Find(id ID) (Status, bool) {
	if i := s.indexOf(id); i >= 0 {
		return s.Statuses[i], true
	}
	return Status{}, false
}

// DefaultOf は分類の既定のステータス(その分類で並び順が最初のもの)を返す。無ければゼロ値。
func (s Set) DefaultOf(c Category) Status {
	for _, st := range s.Statuses {
		if st.Category == c {
			return st
		}
	}
	return Status{}
}

// Add はステータスを末尾に足したコピーと、足したステータスを返す。
func (s Set) Add(scope access.WorkspaceScope, name Name, c color.Color, cat Category, duplicate bool) (Set, Status, error) {
	if err := s.require(scope); err != nil {
		return Set{}, Status{}, err
	}
	if err := checkDuplicate(cat, duplicate); err != nil {
		return Set{}, Status{}, err
	}
	if err := s.checkName(ID{}, name); err != nil {
		return Set{}, Status{}, err
	}
	st := Status{
		ID:          NewID(),
		WorkspaceID: workspace.ID(scope.WorkspaceID()),
		Name:        name,
		Color:       c,
		Category:    cat,
		Duplicate:   duplicate,
		Position:    len(s.Statuses),
	}
	s.Statuses = append(slices.Clone(s.Statuses), st)
	return s, st, nil
}

// Update は名前・色・重複扱いの印を変えたコピーを返す。分類と並び順は変えない。
func (s Set) Update(scope access.WorkspaceScope, id ID, name Name, c color.Color, duplicate bool) (Set, error) {
	if err := s.require(scope); err != nil {
		return Set{}, err
	}
	i, err := s.mustIndex(id)
	if err != nil {
		return Set{}, err
	}
	if err := checkDuplicate(s.Statuses[i].Category, duplicate); err != nil {
		return Set{}, err
	}
	if err := s.checkName(id, name); err != nil {
		return Set{}, err
	}
	s.Statuses = slices.Clone(s.Statuses)
	s.Statuses[i].Name = name
	s.Statuses[i].Color = c
	s.Statuses[i].Duplicate = duplicate
	return s, nil
}

// Remove はステータスを外したコピーを返す。inUse はタスクがそのステータスを使っているかで、true なら
// ErrConflict。分類の最後の 1 つも ErrConflict(各分類に 1 つ以上要る)。
func (s Set) Remove(scope access.WorkspaceScope, id ID, inUse bool) (Set, error) {
	if err := s.require(scope); err != nil {
		return Set{}, err
	}
	i, err := s.mustIndex(id)
	if err != nil {
		return Set{}, err
	}
	if inUse {
		return Set{}, fmt.Errorf("%w: status is used by tasks", domain.ErrConflict)
	}
	cat := s.Statuses[i].Category
	if s.count(cat) <= 1 {
		return Set{}, fmt.Errorf("%w: category %s needs at least one status", domain.ErrConflict, cat)
	}
	s.Statuses = slices.Delete(slices.Clone(s.Statuses), i, i+1)
	s.renumber()
	return s, nil
}

// Reorder は ids の順に並べ替えたコピーを返す。ids はすべての ID のちょうど並べ替えでなければ ErrValidation。
func (s Set) Reorder(scope access.WorkspaceScope, ids []ID) (Set, error) {
	if err := s.require(scope); err != nil {
		return Set{}, err
	}
	if len(ids) != len(s.Statuses) {
		return Set{}, fmt.Errorf("%w: ids must list every status exactly once", domain.ErrValidation)
	}
	out := make([]Status, 0, len(ids))
	seen := make(map[ID]bool, len(ids))
	for _, id := range ids {
		i := s.indexOf(id)
		if i < 0 || seen[id] {
			return Set{}, fmt.Errorf("%w: ids must list every status exactly once", domain.ErrValidation)
		}
		seen[id] = true
		out = append(out, s.Statuses[i])
	}
	s.Statuses = out
	s.renumber()
	return s, nil
}

// require は権限と、スコープが同じワークスペースのものかを確かめる。別のワークスペースは存在を漏らさないよう ErrNotFound。
func (s Set) require(scope access.WorkspaceScope) error {
	for _, st := range s.Statuses {
		if uuid.UUID(st.WorkspaceID) != scope.WorkspaceID() {
			return fmt.Errorf("%w: status", domain.ErrNotFound)
		}
	}
	return scope.Require(access.PermWorkspaceConfigure)
}

// checkName は self 以外に同じ名前のステータスがあれば ErrConflict を返す。
func (s Set) checkName(self ID, name Name) error {
	for _, st := range s.Statuses {
		if st.ID != self && st.Name == name {
			return fmt.Errorf("%w: status name already used", domain.ErrConflict)
		}
	}
	return nil
}

// checkDuplicate は重複扱いの印が canceled の分類以外に付いていれば ErrValidation を返す。
func checkDuplicate(cat Category, duplicate bool) error {
	if duplicate && !cat.IsCanceled() {
		return fmt.Errorf("%w: only a canceled status can be marked as duplicate", domain.ErrValidation)
	}
	return nil
}

func (s Set) mustIndex(id ID) (int, error) {
	i := s.indexOf(id)
	if i < 0 {
		return -1, fmt.Errorf("%w: status", domain.ErrNotFound)
	}
	return i, nil
}

func (s Set) indexOf(id ID) int {
	return slices.IndexFunc(s.Statuses, func(st Status) bool { return st.ID == id })
}

func (s Set) count(c Category) int {
	n := 0
	for _, st := range s.Statuses {
		if st.Category == c {
			n++
		}
	}
	return n
}

// renumber は並び順をスライスの順に振り直す。呼ぶ前に Statuses を Clone しておく。
func (s Set) renumber() {
	for i := range s.Statuses {
		s.Statuses[i].Position = i
	}
}
