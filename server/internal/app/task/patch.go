package apptask

import (
	"encoding/json"

	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// PropertyInput は 1 つのプロパティに渡す値。Clear なら値を消し、そうでなければ Raw を定義の型の値として検証する。
type PropertyInput struct {
	Raw   json.RawMessage
	Clear bool
}

// Fields は作成と更新で共通の、任意の項目。Set* が false の項目は指定されていない(変えない)。Has* は値があるか
// (false なら消す)。開始日と期限は片方だけを変えられるよう別々に持つ。Properties に無い定義の値は変えない。
type Fields struct {
	Status    status.ID
	SetStatus bool

	Start              calendar.Date
	HasStart, SetStart bool
	Due                calendar.Date
	HasDue, SetDue     bool

	Labels    []label.ID
	SetLabels bool

	Assignees    []task.Assignee
	SetAssignees bool

	Milestone                  project.MilestoneID
	HasMilestone, SetMilestone bool

	Properties map[property.ID]PropertyInput
}

// Patch はタスクの更新で変える項目。Set* が false の項目は変えない。
type Patch struct {
	Title    task.Title
	SetTitle bool
	Body     task.Body
	SetBody  bool

	// Parent は HasParent なら新しい親、そうでなければ親から外す(SetParent のときだけ)。
	Parent               task.ID
	HasParent, SetParent bool

	// DuplicateOf は HasDuplicateOf なら重複元のタスク。Fields のステータスが重複扱いのときに要り、このタスクから
	// 重複元への duplicate の関連を同じトランザクションで作る。
	DuplicateOf    task.ID
	HasDuplicateOf bool

	Fields
}

// NewTask はタスクの作成で渡す値。HasParent なら Parent の子にする。Fields は作成と同時に決める任意の値で、
// ステータスを指定しなければ「未着手」の分類の既定のステータスになる。
type NewTask struct {
	Title     task.Title
	Body      task.Body
	Parent    task.ID
	HasParent bool
	Fields
}

// period は cur の開始日と期限のうち、指定された方だけを差し替えた期間を返す。どちらも指定されていなければ
// changed は false。開始日が期限より後になれば ErrValidation。
func (f Fields) period(cur calendar.Period) (p calendar.Period, changed bool, err error) {
	if !f.SetStart && !f.SetDue {
		return cur, false, nil
	}
	start, hasStart := cur.Start()
	if f.SetStart {
		start, hasStart = f.Start, f.HasStart
	}
	due, hasDue := cur.End()
	if f.SetDue {
		due, hasDue = f.Due, f.HasDue
	}
	p, err = calendar.NewPeriod(start, hasStart, due, hasDue)
	if err != nil {
		return calendar.Period{}, false, err
	}
	return p, true, nil
}

// propertyIDs は値を渡されたプロパティの定義の ID を返す。
func (f Fields) propertyIDs() []property.ID {
	ids := make([]property.ID, 0, len(f.Properties))
	for id := range f.Properties {
		ids = append(ids, id)
	}
	return ids
}
