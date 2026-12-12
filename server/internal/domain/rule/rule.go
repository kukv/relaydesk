// Package rule は自動化ルールのドメインモデル。ルールはトリガー 1 つ・条件 0〜10 個(すべて満たすとき)・
// アクション 1〜10 個を持ち、ワークスペースかプロジェクトの層に置く。参照先が消えたルールは消さず、
// Problems で「壊れている」と判定して実行を止める。
package rule

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	maxNameLength = 100
	// MaxConditions は 1 つのルールの条件の上限。
	MaxConditions = 10
	// MaxActions は 1 つのルールのアクションの上限。
	MaxActions = 10
	// MaxRulesPerLayer は 1 つの層(ワークスペース、または 1 つのプロジェクト)のルールの上限。数えるのは保存先。
	MaxRulesPerLayer = 100
)

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid rule id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// Name はルールの名前。trim 後 1〜100 文字。
type Name struct {
	v string
}

func NewName(raw string) (Name, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxNameLength {
		return Name{}, fmt.Errorf("%w: rule name must be 1-%d characters", domain.ErrValidation, maxNameLength)
	}
	return Name{v: v}, nil
}

func (n Name) String() string {
	return n.v
}

// Scope はルールの層。ゼロ値はワークスペースの層。
type Scope struct {
	project   project.ID
	isProject bool
}

// WorkspaceScope はワークスペースの層を返す。
func WorkspaceScope() Scope {
	return Scope{}
}

// ProjectScope はプロジェクト id の層を返す。
func ProjectScope(id project.ID) Scope {
	return Scope{project: id, isProject: true}
}

// IsProject はプロジェクトの層かを返す。
func (s Scope) IsProject() bool { return s.isProject }

// Project はプロジェクトの層ならそのプロジェクトを返す。
func (s Scope) Project() (project.ID, bool) { return s.project, s.isProject }

// Rule は自動化ルール。Position は層の中での並び順(0 から)。
type Rule struct {
	ID          ID
	WorkspaceID workspace.ID
	Scope       Scope
	Name        Name
	Enabled     bool
	Position    int
	Trigger     Trigger
	Conditions  []Condition
	Actions     []Action
}

// Input は作成・更新で渡すルールの中身。
type Input struct {
	Name       Name
	Enabled    bool
	Trigger    Trigger
	Conditions []Condition
	Actions    []Action
}

// Create はルールを作る。hasProject なら ps のプロジェクトの層(PermProjectManage が要る)、そうでなければ ws の
// ワークスペースの層(PermWorkspaceConfigure が要る)。中身の形と、カタログ c と照らした参照先(Problems)を
// 確かめ、どちらかが合わなければ ErrValidation。並び順は保存先が末尾に決める。
func Create(ws access.WorkspaceScope, ps access.ProjectScope, hasProject bool, in Input, c Catalog) (Rule, error) {
	r := Rule{ID: NewID(), WorkspaceID: workspace.ID(ws.WorkspaceID()), Scope: WorkspaceScope()}
	if hasProject {
		r.WorkspaceID = workspace.ID(ps.Workspace().WorkspaceID())
		r.Scope = ProjectScope(project.ID(ps.ProjectID()))
	}
	if err := r.require(ws, ps, hasProject); err != nil {
		return Rule{}, err
	}
	return r.apply(in, c)
}

// Update は中身を in に置き換えたコピーを返す。権限と検証は Create と同じ。スコープが別のワークスペース・
// 別のプロジェクトなら、存在を漏らさないよう ErrNotFound。
func (r Rule) Update(ws access.WorkspaceScope, ps access.ProjectScope, hasProject bool, in Input, c Catalog) (Rule, error) {
	if err := r.require(ws, ps, hasProject); err != nil {
		return Rule{}, err
	}
	return r.apply(in, c)
}

// SetEnabled は有効・無効を変えたコピーを返す。権限は Update と同じ。
func (r Rule) SetEnabled(ws access.WorkspaceScope, ps access.ProjectScope, hasProject bool, enabled bool) (Rule, error) {
	if err := r.require(ws, ps, hasProject); err != nil {
		return Rule{}, err
	}
	r.Enabled = enabled
	return r, nil
}

// Delete はルールを消してよいかを確かめる。権限は Update と同じ。
func (r Rule) Delete(ws access.WorkspaceScope, ps access.ProjectScope, hasProject bool) error {
	return r.require(ws, ps, hasProject)
}

// CanEdit はスコープの行為者がこのルールを変えられる(Update・SetEnabled・Delete が権限で拒まれない)かを返す。
// 画面の出し分けに使う。
func (r Rule) CanEdit(ws access.WorkspaceScope, ps access.ProjectScope, hasProject bool) bool {
	return r.require(ws, ps, hasProject) == nil
}

// Reorder は同じ層のルール rules を ids の順に並べ、並び順を 0 から振り直したコピーを返す。権限は Update と同じ。
// ids が rules のすべての ID のちょうど並べ替えでなければ ErrValidation。
func Reorder(ws access.WorkspaceScope, ps access.ProjectScope, hasProject bool, rules []Rule, ids []ID) ([]Rule, error) {
	for _, r := range rules {
		if err := r.require(ws, ps, hasProject); err != nil {
			return nil, err
		}
	}
	// 空の層でも権限は確かめる。
	if hasProject {
		if err := ps.Require(access.PermProjectManage); err != nil {
			return nil, err
		}
	} else if err := ws.Require(access.PermWorkspaceConfigure); err != nil {
		return nil, err
	}
	if len(ids) != len(rules) {
		return nil, fmt.Errorf("%w: ids must list every rule exactly once", domain.ErrValidation)
	}
	out := make([]Rule, 0, len(ids))
	seen := make(map[ID]bool, len(ids))
	for i, id := range ids {
		j := slices.IndexFunc(rules, func(r Rule) bool { return r.ID == id })
		if j < 0 || seen[id] {
			return nil, fmt.Errorf("%w: ids must list every rule exactly once", domain.ErrValidation)
		}
		seen[id] = true
		r := rules[j]
		r.Position = i
		out = append(out, r)
	}
	return out, nil
}

// require はスコープがこのルールの層のものかと、その層を編集する権限を確かめる。層が違えば ErrNotFound。
func (r Rule) require(ws access.WorkspaceScope, ps access.ProjectScope, hasProject bool) error {
	pid, isProject := r.Scope.Project()
	if !isProject {
		if uuid.UUID(r.WorkspaceID) != ws.WorkspaceID() {
			return fmt.Errorf("%w: rule", domain.ErrNotFound)
		}
		return ws.Require(access.PermWorkspaceConfigure)
	}
	if !hasProject || uuid.UUID(pid) != ps.ProjectID() || uuid.UUID(r.WorkspaceID) != ps.Workspace().WorkspaceID() {
		return fmt.Errorf("%w: rule", domain.ErrNotFound)
	}
	return ps.Require(access.PermProjectManage)
}

// apply は in を検証して中身に入れたコピーを返す。スライスは in と共有しない。
func (r Rule) apply(in Input, c Catalog) (Rule, error) {
	if in.Name == (Name{}) {
		return Rule{}, fmt.Errorf("%w: rule name is required", domain.ErrValidation)
	}
	if len(in.Conditions) > MaxConditions {
		return Rule{}, fmt.Errorf("%w: a rule can have at most %d conditions", domain.ErrValidation, MaxConditions)
	}
	if len(in.Actions) < 1 || len(in.Actions) > MaxActions {
		return Rule{}, fmt.Errorf("%w: a rule must have 1-%d actions", domain.ErrValidation, MaxActions)
	}
	if err := in.Trigger.validate(); err != nil {
		return Rule{}, err
	}
	conds := make([]Condition, 0, len(in.Conditions))
	for _, x := range in.Conditions {
		x.Value = slices.Clone(x.Value)
		n, err := x.normalize(c.Properties)
		if err != nil {
			return Rule{}, err
		}
		conds = append(conds, n)
	}
	acts := make([]Action, 0, len(in.Actions))
	for _, x := range in.Actions {
		n, err := x.normalize(c)
		if err != nil {
			return Rule{}, err
		}
		acts = append(acts, n)
	}
	r.Name, r.Enabled, r.Trigger, r.Conditions, r.Actions = in.Name, in.Enabled, in.Trigger.clone(), conds, acts
	if ps := r.Problems(c); len(ps) > 0 {
		return Rule{}, fmt.Errorf("%w: rule refers to something unavailable: %v", domain.ErrValidation, ps)
	}
	return r, nil
}
