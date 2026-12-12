package rule

import (
	"slices"

	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
)

// Catalog はルールが参照するものの今の一覧(ワークスペースのステータス・ラベル・プロパティの定義と、
// メンバー・チーム)。ルールが壊れているかは、保存せずにこれと照らして求める。
type Catalog struct {
	Statuses   map[status.ID]status.Status
	Labels     map[label.ID]label.Label
	Properties map[property.ID]property.Definition
	Members    map[principal.Principal]bool
	Teams      map[team.ID]bool
}

// hasAssignee は担当者 a が今もワークスペースにいるか(人・エージェントはメンバー、チームはワークスペースの
// チーム)を返す。
func (c Catalog) hasAssignee(a task.Assignee) bool {
	switch {
	case a.Kind.IsUser():
		return c.Members[principal.Principal{Kind: principal.KindUser, ID: a.ID}]
	case a.Kind.IsAgent():
		return c.Members[principal.Principal{Kind: principal.KindAgent, ID: a.ID}]
	case a.Kind.IsTeam():
		return c.Teams[team.ID(a.ID)]
	}
	return false
}

// Problem はルールが壊れている理由。
type Problem string

const (
	ProblemMissingStatus   Problem = "missing_status"
	ProblemMissingLabel    Problem = "missing_label"
	ProblemMissingProperty Problem = "missing_property"
	ProblemArchivedOption  Problem = "archived_option"
	ProblemMissingAssignee Problem = "missing_assignee"
)

// problems は Problems が返す順。
var problems = []Problem{ProblemMissingStatus, ProblemMissingLabel, ProblemMissingProperty, ProblemArchivedOption, ProblemMissingAssignee}

func (p Problem) IsMissingStatus() bool   { return p == ProblemMissingStatus }
func (p Problem) IsMissingLabel() bool    { return p == ProblemMissingLabel }
func (p Problem) IsMissingProperty() bool { return p == ProblemMissingProperty }
func (p Problem) IsArchivedOption() bool  { return p == ProblemArchivedOption }
func (p Problem) IsMissingAssignee() bool { return p == ProblemMissingAssignee }

// Problems はルールをカタログ c と照らし、壊れている理由を重複なく決まった順で返す。空なら壊れていない。
//
//   - missing_status: 個別に指定したステータスが無い。set_status の個別の指定が重複扱いになった。set_status の
//     分類に、重複扱いでないステータスが無い
//   - missing_label: ラベルが無い
//   - missing_property: プロパティの定義が無いか、アーカイブされた
//   - archived_option: 条件・アクションの値の選択肢がアーカイブされた
//   - missing_assignee: アクションの担当者・人のプロパティの値の人が、ワークスペースにいない
func (r Rule) Problems(c Catalog) []Problem {
	found := map[Problem]bool{}
	for _, ref := range r.Trigger.statusRefs() {
		if !c.knowsStatus(ref) {
			found[ProblemMissingStatus] = true
		}
	}
	for _, cond := range r.Conditions {
		switch {
		case cond.Kind.IsStatus():
			if !c.knowsStatus(cond.Status) {
				found[ProblemMissingStatus] = true
			}
		case cond.Kind.IsLabel():
			if _, ok := c.Labels[cond.Label]; !ok {
				found[ProblemMissingLabel] = true
			}
		case cond.Kind.IsProperty():
			c.checkProperty(cond.Property, cond.Value, found)
		}
	}
	for _, a := range r.Actions {
		switch {
		case a.Kind.IsSetStatus():
			if _, ok := resolve(a.Status, c.Statuses); !ok {
				found[ProblemMissingStatus] = true
			}
		case a.Kind.IsAddLabel(), a.Kind.IsRemoveLabel():
			if _, ok := c.Labels[a.Label]; !ok {
				found[ProblemMissingLabel] = true
			}
		case a.Kind.IsSetProperty():
			c.checkProperty(a.Property, a.Value, found)
		case a.Kind.IsAddAssignee(), a.Kind.IsRemoveAssignee():
			if !c.hasAssignee(a.Assignee) {
				found[ProblemMissingAssignee] = true
			}
		}
	}
	out := []Problem{}
	for _, p := range problems {
		if found[p] {
			out = append(out, p)
		}
	}
	return out
}

// knowsStatus は指定が今のステータスを指せるかを返す。分類の指定はいつも指せる(各分類に 1 つ以上ある)。
func (c Catalog) knowsStatus(ref StatusRef) bool {
	id, ok := ref.Status()
	if !ok {
		return true
	}
	_, ok = c.Statuses[id]
	return ok
}

// checkProperty はプロパティ id と、その値 raw に含まれる選択肢・人を確かめ、見つけた問題を found に入れる。
func (c Catalog) checkProperty(id property.ID, raw []byte, found map[Problem]bool) {
	def, ok := c.Properties[id]
	if !ok || def.Archived {
		found[ProblemMissingProperty] = true
		return
	}
	for _, x := range ids(raw) {
		switch {
		case def.Type.IsSelect():
			i := slices.IndexFunc(def.Options, func(o property.Option) bool { return o.ID == property.OptionID(x) })
			if i >= 0 && def.Options[i].Archived {
				found[ProblemArchivedOption] = true
			}
		case def.Type.IsPerson():
			if !c.hasAssignee(task.Assignee{Kind: task.AssigneeUser, ID: x}) {
				found[ProblemMissingAssignee] = true
			}
		}
	}
}

// UsesOnly は条件とアクションのプロパティが、すべて selected(プロジェクトで使うプロパティ)にあるかを返す。
func (r Rule) UsesOnly(selected map[property.ID]bool) bool {
	for _, c := range r.Conditions {
		if c.Kind.IsProperty() && !selected[c.Property] {
			return false
		}
	}
	for _, a := range r.Actions {
		if a.Kind.IsSetProperty() && !selected[a.Property] {
			return false
		}
	}
	return true
}
