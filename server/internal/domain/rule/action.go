package rule

import (
	"encoding/json"
	"fmt"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// ActionKind はアクションの種類。
type ActionKind string

const (
	ActionSetStatus      ActionKind = "set_status"
	ActionSetProperty    ActionKind = "set_property"
	ActionAddLabel       ActionKind = "add_label"
	ActionRemoveLabel    ActionKind = "remove_label"
	ActionAddAssignee    ActionKind = "add_assignee"
	ActionRemoveAssignee ActionKind = "remove_assignee"
	ActionPostComment    ActionKind = "post_comment"
)

func ParseActionKind(raw string) (ActionKind, error) {
	switch k := ActionKind(raw); k {
	case ActionSetStatus, ActionSetProperty, ActionAddLabel, ActionRemoveLabel, ActionAddAssignee, ActionRemoveAssignee, ActionPostComment:
		return k, nil
	}
	return "", fmt.Errorf("%w: invalid action kind %q", domain.ErrValidation, raw)
}

func (k ActionKind) IsSetStatus() bool      { return k == ActionSetStatus }
func (k ActionKind) IsSetProperty() bool    { return k == ActionSetProperty }
func (k ActionKind) IsAddLabel() bool       { return k == ActionAddLabel }
func (k ActionKind) IsRemoveLabel() bool    { return k == ActionRemoveLabel }
func (k ActionKind) IsAddAssignee() bool    { return k == ActionAddAssignee }
func (k ActionKind) IsRemoveAssignee() bool { return k == ActionRemoveAssignee }
func (k ActionKind) IsPostComment() bool    { return k == ActionPostComment }

// Target はアクションを当てるタスク。self は出来事のタスク、children はその直下の子タスクすべて。
type Target string

const (
	TargetSelf     Target = "self"
	TargetChildren Target = "children"
)

func ParseTarget(raw string) (Target, error) {
	switch t := Target(raw); t {
	case TargetSelf, TargetChildren:
		return t, nil
	}
	return "", fmt.Errorf("%w: invalid action target %q", domain.ErrValidation, raw)
}

func (t Target) IsSelf() bool     { return t == TargetSelf }
func (t Target) IsChildren() bool { return t == TargetChildren }

// Action はルールのアクション。Kind に応じて次を使う。
//
//   - set_status: Status(分類か、重複扱いでない個別のステータス)
//   - set_property: Property と Value(定義の型の値の JSON。null は使えない)
//   - add_label・remove_label: Label
//   - add_assignee・remove_assignee: Assignee
//   - post_comment: Body(固定の文)
type Action struct {
	Kind     ActionKind
	Target   Target
	Status   StatusRef
	Property property.ID
	Value    json.RawMessage
	Label    label.ID
	Assignee task.Assignee
	Body     comment.Body
}

// normalize は種類に合った指定があることを確かめ、プロパティの値を定義の型の正規の JSON にしたアクションを返す。
// 参照先がカタログにあるか・使えるか(消えた・アーカイブした・重複扱い)は Rule.Problems が見る。
func (a Action) normalize(c Catalog) (Action, error) {
	if _, err := ParseActionKind(string(a.Kind)); err != nil {
		return Action{}, err
	}
	if _, err := ParseTarget(string(a.Target)); err != nil {
		return Action{}, err
	}
	switch {
	case a.Kind.IsSetStatus():
		if err := a.Status.validate(); err != nil {
			return Action{}, err
		}
		// 重複扱いのステータスは重複元を指定できないので、ルールでは選べない。
		if id, ok := a.Status.Status(); ok && c.Statuses[id].Duplicate {
			return Action{}, fmt.Errorf("%w: a duplicate status cannot be set by a rule", domain.ErrValidation)
		}
	case a.Kind.IsSetProperty():
		def, ok := c.Properties[a.Property]
		if !ok {
			return Action{}, fmt.Errorf("%w: unknown property", domain.ErrValidation)
		}
		v, err := def.ParseValue(a.Value, func(id user.ID) bool { return c.Members[id.Principal()] }, property.Value{}, false)
		if err != nil {
			return Action{}, err
		}
		a.Value = v.JSON()
	case a.Kind.IsAddAssignee(), a.Kind.IsRemoveAssignee():
		if _, err := task.ParseAssigneeKind(string(a.Assignee.Kind)); err != nil {
			return Action{}, err
		}
	case a.Kind.IsPostComment():
		if a.Body == (comment.Body{}) {
			return Action{}, fmt.Errorf("%w: comment body must not be empty", domain.ErrValidation)
		}
	}
	return a, nil
}
