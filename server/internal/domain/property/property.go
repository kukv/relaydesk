// Package property はカスタムプロパティの定義のドメインモデル。定義はワークスペース共通のもの(プロジェクトが選択して
// 使う。ワークスペースの管理者が管理する)と、プロジェクト専用のもの(そのプロジェクトのオーナー相当が管理する)がある。
// 名前の一意性(共通どうし・同じプロジェクトの専用どうし)は保存先が守る。
package property

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const maxNameLength = 50

const (
	// MaxPerLayer は 1 つの層(ワークスペース共通、または 1 つのプロジェクトの専用)の定義の上限。定義は消せないので、
	// アーカイブ済みも数える。
	MaxPerLayer = 100
	// MaxOptions は 1 つの定義の選択肢の上限。選択肢は消せないので、アーカイブ済みも数える。
	MaxOptions = 100
)

// CheckSharedCount は、共通の定義がすでに existing 件あるワークスペースにもう 1 件足せるかを確かめる。上限に達して
// いれば ErrValidation。数えるのは保存先で、同時の作成は直列にしないので、同時に作った分だけ上限を超えることがある。
func CheckSharedCount(existing int) error {
	if existing >= MaxPerLayer {
		// web の limitMessage.ts がこのエラーの文言を見ている。変えるときは両方を直す。
		return fmt.Errorf("%w: a workspace can have at most %d shared properties", domain.ErrValidation, MaxPerLayer)
	}
	return nil
}

// CheckProjectCount は、専用の定義がすでに existing 件あるプロジェクトにもう 1 件足せるかを確かめる。扱いは
// CheckSharedCount と同じ。
func CheckProjectCount(existing int) error {
	if existing >= MaxPerLayer {
		// web の limitMessage.ts がこのエラーの文言を見ている。変えるときは両方を直す。
		return fmt.Errorf("%w: a project can have at most %d project properties", domain.ErrValidation, MaxPerLayer)
	}
	return nil
}

type ID uuid.UUID

// NewID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewID() ID {
	return ID(uuid.Must(uuid.NewV7()))
}

func ParseID(raw string) (ID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ID{}, fmt.Errorf("%w: invalid property id", domain.ErrValidation)
	}
	return ID(u), nil
}

func (id ID) String() string {
	return uuid.UUID(id).String()
}

// OptionID は選択肢の ID。
type OptionID uuid.UUID

// NewOptionID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewOptionID() OptionID {
	return OptionID(uuid.Must(uuid.NewV7()))
}

func ParseOptionID(raw string) (OptionID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return OptionID{}, fmt.Errorf("%w: invalid option id", domain.ErrValidation)
	}
	return OptionID(u), nil
}

func (id OptionID) String() string {
	return uuid.UUID(id).String()
}

// Name はプロパティと選択肢の名前。trim 後 1〜50 文字。
type Name struct {
	v string
}

func NewName(raw string) (Name, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > maxNameLength {
		return Name{}, fmt.Errorf("%w: property name must be 1-%d characters", domain.ErrValidation, maxNameLength)
	}
	return Name{v: v}, nil
}

func (n Name) String() string {
	return n.v
}

// Type はプロパティの型。作成後は変えられない。
type Type string

const (
	TypeText         Type = "text"
	TypeNumber       Type = "number"
	TypeDate         Type = "date"
	TypeSingleSelect Type = "single_select"
	TypeMultiSelect  Type = "multi_select"
	TypePerson       Type = "person"
	TypeURL          Type = "url"
	TypeCheckbox     Type = "checkbox"
)

var types = []Type{TypeText, TypeNumber, TypeDate, TypeSingleSelect, TypeMultiSelect, TypePerson, TypeURL, TypeCheckbox}

func ParseType(raw string) (Type, error) {
	t := Type(raw)
	if slices.Contains(types, t) {
		return t, nil
	}
	return "", fmt.Errorf("%w: invalid property type %q", domain.ErrValidation, raw)
}

// IsSelect は選択肢を持つ型か(single_select / multi_select)を返す。
func (t Type) IsSelect() bool { return t == TypeSingleSelect || t == TypeMultiSelect }

func (t Type) IsText() bool         { return t == TypeText }
func (t Type) IsNumber() bool       { return t == TypeNumber }
func (t Type) IsDate() bool         { return t == TypeDate }
func (t Type) IsSingleSelect() bool { return t == TypeSingleSelect }
func (t Type) IsMultiSelect() bool  { return t == TypeMultiSelect }
func (t Type) IsPerson() bool       { return t == TypePerson }
func (t Type) IsURL() bool          { return t == TypeURL }
func (t Type) IsCheckbox() bool     { return t == TypeCheckbox }

// Option は select 型の選択肢。消せず、アーカイブだけできる(アーカイブ済みは新しく選べない)。
type Option struct {
	ID       OptionID
	Name     Name
	Color    color.Color
	Archived bool
}

// OptionInput は作成・更新で渡す選択肢。HasID が false なら新しい選択肢、true なら既存の選択肢 ID の変更。
type OptionInput struct {
	ID       OptionID
	HasID    bool
	Name     Name
	Color    color.Color
	Archived bool
}

// Definition はカスタムプロパティの定義。ProjectOnly なら ProjectID のプロジェクト専用で、そうでなければ
// ワークスペース共通(ProjectID はゼロ値)。Position は共通の定義どうし・同じプロジェクトの専用どうしの並び順。
type Definition struct {
	ID          ID
	WorkspaceID workspace.ID
	ProjectID   project.ID
	ProjectOnly bool
	Name        Name
	Type        Type
	Options     []Option
	Position    int
	Archived    bool
}

// CreateShared はスコープのワークスペースに共通の定義を作る。PermWorkspaceConfigure が要る。
// 並び順は保存先が末尾に決める。
func CreateShared(scope access.WorkspaceScope, name Name, typ Type, options []OptionInput) (Definition, error) {
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return Definition{}, err
	}
	return newDefinition(Definition{WorkspaceID: workspace.ID(scope.WorkspaceID()), Name: name, Type: typ}, options)
}

// CreateForProject はスコープのプロジェクトに専用の定義を作る。PermProjectManage が要る。
func CreateForProject(ps access.ProjectScope, name Name, typ Type, options []OptionInput) (Definition, error) {
	if err := ps.Require(access.PermProjectManage); err != nil {
		return Definition{}, err
	}
	return newDefinition(Definition{
		WorkspaceID: workspace.ID(ps.Workspace().WorkspaceID()),
		ProjectID:   project.ID(ps.ProjectID()),
		ProjectOnly: true,
		Name:        name,
		Type:        typ,
	}, options)
}

func newDefinition(d Definition, options []OptionInput) (Definition, error) {
	opts, err := d.mergeOptions(options)
	if err != nil {
		return Definition{}, err
	}
	d.ID, d.Options = NewID(), opts
	return d, nil
}

// UpdateShared は共通の定義の名前・選択肢・アーカイブを変えたコピーを返す。PermWorkspaceConfigure が要る。
// 専用の定義・別のワークスペースの定義は、存在を漏らさないよう ErrNotFound。
func (d Definition) UpdateShared(scope access.WorkspaceScope, name Name, options []OptionInput, archived bool) (Definition, error) {
	if d.ProjectOnly || uuid.UUID(d.WorkspaceID) != scope.WorkspaceID() {
		return Definition{}, fmt.Errorf("%w: property", domain.ErrNotFound)
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return Definition{}, err
	}
	return d.update(name, options, archived)
}

// UpdateInProject はスコープのプロジェクトの専用の定義を変えたコピーを返す。PermProjectManage が要る。
// 共通の定義・別のプロジェクトの専用の定義は、存在を漏らさないよう ErrNotFound。
func (d Definition) UpdateInProject(ps access.ProjectScope, name Name, options []OptionInput, archived bool) (Definition, error) {
	if !d.ProjectOnly || uuid.UUID(d.ProjectID) != ps.ProjectID() || uuid.UUID(d.WorkspaceID) != ps.Workspace().WorkspaceID() {
		return Definition{}, fmt.Errorf("%w: property", domain.ErrNotFound)
	}
	if err := ps.Require(access.PermProjectManage); err != nil {
		return Definition{}, err
	}
	return d.update(name, options, archived)
}

func (d Definition) update(name Name, options []OptionInput, archived bool) (Definition, error) {
	opts, err := d.mergeOptions(options)
	if err != nil {
		return Definition{}, err
	}
	d.Name, d.Options, d.Archived = name, opts, archived
	return d, nil
}

// mergeOptions は入力の順に並べた新しい選択肢を返す。ID の無い入力は新しい選択肢になる。既存の選択肢は消せないので、
// 既存の ID が欠けていれば ErrValidation。知らない ID・重複した ID も ErrValidation。select 型でなければ選択肢は渡せない。
// 選択肢を増やして MaxOptions を超える入力も ErrValidation(すでに超えている定義は、増やさなければ変えられる)。
func (d Definition) mergeOptions(in []OptionInput) ([]Option, error) {
	if !d.Type.IsSelect() {
		if len(in) > 0 {
			return nil, fmt.Errorf("%w: only a select property can have options", domain.ErrValidation)
		}
		return []Option{}, nil
	}
	if len(in) > MaxOptions && len(in) > len(d.Options) {
		// web の limitMessage.ts がこのエラーの文言を見ている。変えるときは両方を直す。
		return nil, fmt.Errorf("%w: a property can have at most %d options", domain.ErrValidation, MaxOptions)
	}
	out := make([]Option, 0, len(in))
	seen := make(map[OptionID]bool, len(in))
	for _, o := range in {
		id := NewOptionID()
		if o.HasID {
			if seen[o.ID] || !slices.ContainsFunc(d.Options, func(x Option) bool { return x.ID == o.ID }) {
				return nil, fmt.Errorf("%w: unknown option", domain.ErrValidation)
			}
			seen[o.ID], id = true, o.ID
		}
		out = append(out, Option{ID: id, Name: o.Name, Color: o.Color, Archived: o.Archived})
	}
	if len(seen) != len(d.Options) {
		return nil, fmt.Errorf("%w: options cannot be removed, only archived", domain.ErrValidation)
	}
	return out, nil
}

// UsableIn はこの定義をプロジェクト projectID のタスクで使えるかを返す。selected はそのプロジェクトがこの定義を
// 選択しているか(共通の定義だけが意味を持つ)。アーカイブされておらず、専用ならそのプロジェクトのもの、共通なら
// 選択されていること。
func (d Definition) UsableIn(projectID project.ID, selected bool) bool {
	if d.Archived {
		return false
	}
	if d.ProjectOnly {
		return d.ProjectID == projectID
	}
	return selected
}

// ReorderShared は共通の定義 defs を ids の順に並べ替え、並び順を振り直したコピーを返す。PermWorkspaceConfigure が要る。
// ids は defs のすべての ID のちょうど並べ替えでなければ ErrValidation。
func ReorderShared(scope access.WorkspaceScope, defs []Definition, ids []ID) ([]Definition, error) {
	for _, d := range defs {
		if d.ProjectOnly || uuid.UUID(d.WorkspaceID) != scope.WorkspaceID() {
			return nil, fmt.Errorf("%w: property", domain.ErrNotFound)
		}
	}
	if err := scope.Require(access.PermWorkspaceConfigure); err != nil {
		return nil, err
	}
	return reorder(defs, ids)
}

// ReorderInProject はスコープのプロジェクトの専用の定義 defs を ids の順に並べ替え、並び順を振り直したコピーを返す。
// PermProjectManage が要る。共通の定義・別のプロジェクトの専用の定義が混ざれば、存在を漏らさないよう ErrNotFound。
// ids は defs のすべての ID のちょうど並べ替えでなければ ErrValidation。
func ReorderInProject(ps access.ProjectScope, defs []Definition, ids []ID) ([]Definition, error) {
	for _, d := range defs {
		if !d.ProjectOnly || uuid.UUID(d.ProjectID) != ps.ProjectID() || uuid.UUID(d.WorkspaceID) != ps.Workspace().WorkspaceID() {
			return nil, fmt.Errorf("%w: property", domain.ErrNotFound)
		}
	}
	if err := ps.Require(access.PermProjectManage); err != nil {
		return nil, err
	}
	return reorder(defs, ids)
}

// reorder は defs を ids の順に並べ、並び順を 0 から振り直す。ids が defs のすべての ID のちょうど並べ替えでなければ
// ErrValidation。
func reorder(defs []Definition, ids []ID) ([]Definition, error) {
	if len(ids) != len(defs) {
		return nil, fmt.Errorf("%w: ids must list every property exactly once", domain.ErrValidation)
	}
	out := make([]Definition, 0, len(ids))
	seen := make(map[ID]bool, len(ids))
	for i, id := range ids {
		j := slices.IndexFunc(defs, func(d Definition) bool { return d.ID == id })
		if j < 0 || seen[id] {
			return nil, fmt.Errorf("%w: ids must list every property exactly once", domain.ErrValidation)
		}
		seen[id] = true
		d := defs[j]
		d.Position = i
		out = append(out, d)
	}
	return out, nil
}

// Select はプロジェクトで使う共通の定義を ids に決め、重複を除いた ID を返す。PermProjectManage が要る。
// defs は ids の定義を読んだもので、ids のうち defs に無いもの・このワークスペースの共通の定義でないものは
// ErrValidation(unknown property)。アーカイブ済みの定義も選択に残せる(UsableIn が false なので使われない)。
func Select(ps access.ProjectScope, defs []Definition, ids []ID) ([]ID, error) {
	if err := ps.Require(access.PermProjectManage); err != nil {
		return nil, err
	}
	out := make([]ID, 0, len(ids))
	for _, id := range ids {
		if slices.Contains(out, id) {
			continue
		}
		ok := slices.ContainsFunc(defs, func(d Definition) bool {
			return d.ID == id && !d.ProjectOnly && uuid.UUID(d.WorkspaceID) == ps.Workspace().WorkspaceID()
		})
		if !ok {
			return nil, fmt.Errorf("%w: unknown property", domain.ErrValidation)
		}
		out = append(out, id)
	}
	return out, nil
}
