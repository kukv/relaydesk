package task

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/property"
)

// null は無い値(期限・マイルストーン・親・プロパティが無い)の JSON。
var null = json.RawMessage("null")

// Diff は before から after への変更を、変わった項目だけ決まった順に返す。値はそのタスク自身の値か ID で、
// 相手のタスクのキーやタイトルは入れない。ラベルと担当者は並びを無視して比べ、ID の昇順の配列で表す
// (担当者は {kind, id} の配列)。プロパティは定義 ID の昇順に、定義ごとに 1 つの Change にする。
func Diff(before, after Task) []activity.Change {
	out := []activity.Change{}
	add := func(f activity.Field, from, to json.RawMessage) {
		if !bytes.Equal(from, to) {
			out = append(out, activity.Change{Field: f, From: from, To: to})
		}
	}
	add(activity.FieldTitle, marshal(before.Title.String()), marshal(after.Title.String()))
	add(activity.FieldBody, marshal(before.Body.String()), marshal(after.Body.String()))
	add(activity.FieldStatus, marshal(before.StatusID.String()), marshal(after.StatusID.String()))
	add(activity.FieldStartDate, date(before.Period.Start()), date(after.Period.Start()))
	add(activity.FieldDueDate, date(before.Period.End()), date(after.Period.End()))
	add(activity.FieldLabels, labelsJSON(before), labelsJSON(after))
	add(activity.FieldAssignees, assigneesJSON(before), assigneesJSON(after))
	add(activity.FieldMilestone, optionalID(before.MilestoneID.String(), before.HasMilestone), optionalID(after.MilestoneID.String(), after.HasMilestone))
	add(activity.FieldParent, optionalID(before.ParentID.String(), before.HasParent), optionalID(after.ParentID.String(), after.HasParent))
	add(activity.FieldProject, marshal(before.ProjectID.String()), marshal(after.ProjectID.String()))
	add(activity.FieldNumber, marshal(before.Number.Int()), marshal(after.Number.Int()))
	for _, id := range propertyIDs(before, after) {
		add(activity.PropertyField(uuid.UUID(id)), propertyJSON(before, id), propertyJSON(after, id))
	}
	return out
}

func date(d calendar.Date, has bool) json.RawMessage {
	if !has {
		return null
	}
	return marshal(d.String())
}

func optionalID(id string, has bool) json.RawMessage {
	if !has {
		return null
	}
	return marshal(id)
}

func labelsJSON(t Task) json.RawMessage {
	ids := make([]string, 0, len(t.Labels))
	for _, id := range t.Labels {
		ids = append(ids, id.String())
	}
	slices.Sort(ids)
	return marshal(ids)
}

type assigneeJSON struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

func assigneesJSON(t Task) json.RawMessage {
	as := make([]assigneeJSON, 0, len(t.Assignees))
	for _, a := range t.Assignees {
		as = append(as, assigneeJSON{Kind: string(a.Kind), ID: a.ID.String()})
	}
	slices.SortFunc(as, func(x, y assigneeJSON) int {
		if c := strings.Compare(x.ID, y.ID); c != 0 {
			return c
		}
		return strings.Compare(x.Kind, y.Kind)
	})
	return marshal(as)
}

// propertyIDs は before と after のどちらかに値がある定義の ID を昇順に返す。
func propertyIDs(before, after Task) []property.ID {
	ids := make([]property.ID, 0, len(before.Properties)+len(after.Properties))
	for _, props := range []map[property.ID]property.Value{before.Properties, after.Properties} {
		for id := range props {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	slices.SortFunc(ids, func(a, b property.ID) int { return strings.Compare(a.String(), b.String()) })
	return ids
}

func propertyJSON(t Task, id property.ID) json.RawMessage {
	v, ok := t.Properties[id]
	if !ok {
		return null
	}
	return v.JSON()
}

// marshal は文字列・数・文字列の配列・担当者の配列だけを受けるので失敗しない。
func marshal(x any) json.RawMessage {
	b, _ := json.Marshal(x)
	return b
}
