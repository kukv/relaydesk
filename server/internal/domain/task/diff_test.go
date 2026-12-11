package task_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// 昇順に並べたときの順が分かるよう、固定の ID を使う。
var (
	id1 = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	id2 = uuid.MustParse("00000000-0000-0000-0000-000000000002")
	id3 = uuid.MustParse("00000000-0000-0000-0000-000000000003")
)

func onlyChange(t *testing.T, changes []activity.Change, field activity.Field) activity.Change {
	t.Helper()
	if len(changes) != 1 || changes[0].Field != field {
		t.Fatalf("changes = %+v, want one %s change", changes, field)
	}
	return changes[0]
}

func assertJSON(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	if string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestDiff(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	before := newTask(t, f, f.ps(), 1)

	t.Run("タイトルだけ変える", func(t *testing.T) {
		after, err := before.Retitle(f.ps(), mustTitle(t, "新しい名前"))
		if err != nil {
			t.Fatal(err)
		}
		c := onlyChange(t, task.Diff(before, after), activity.FieldTitle)
		assertJSON(t, c.From, `"タスク"`)
		assertJSON(t, c.To, `"新しい名前"`)
	})

	t.Run("変えなければ空", func(t *testing.T) {
		if got := task.Diff(before, before); len(got) != 0 {
			t.Errorf("changes = %+v, want none", got)
		}
	})

	labels := func(ids ...uuid.UUID) []label.Label {
		out := make([]label.Label, 0, len(ids))
		for _, id := range ids {
			out = append(out, label.Label{ID: label.ID(id), WorkspaceID: f.ws})
		}
		return out
	}

	t.Run("ラベルの並びだけ違う", func(t *testing.T) {
		a, err := before.SetLabels(f.ps(), labels(id3, id1))
		if err != nil {
			t.Fatal(err)
		}
		b, err := before.SetLabels(f.ps(), labels(id1, id3))
		if err != nil {
			t.Fatal(err)
		}
		if got := task.Diff(a, b); len(got) != 0 {
			t.Errorf("changes = %+v, want none", got)
		}
		c := onlyChange(t, task.Diff(before, a), activity.FieldLabels)
		assertJSON(t, c.From, `[]`)
		assertJSON(t, c.To, `["`+id1.String()+`","`+id3.String()+`"]`)
	})

	t.Run("担当者を 1 人足す", func(t *testing.T) {
		a, err := before.SetAssignees(f.ps(), []task.Assignee{userA(user.ID(id3)), userA(user.ID(id2))}, allExist, f.p, noTeams)
		if err != nil {
			t.Fatal(err)
		}
		b, err := a.SetAssignees(f.ps(), []task.Assignee{userA(user.ID(id3)), userA(user.ID(id2)), userA(user.ID(id1))}, allExist, f.p, noTeams)
		if err != nil {
			t.Fatal(err)
		}
		c := onlyChange(t, task.Diff(a, b), activity.FieldAssignees)
		u := func(id uuid.UUID) string { return `{"kind":"user","id":"` + id.String() + `"}` }
		assertJSON(t, c.From, `[`+u(id2)+`,`+u(id3)+`]`)
		assertJSON(t, c.To, `[`+u(id1)+`,`+u(id2)+`,`+u(id3)+`]`)
	})

	t.Run("プロパティを消す", func(t *testing.T) {
		def := property.Definition{ID: property.NewID(), WorkspaceID: f.ws, ProjectID: f.p.ID, ProjectOnly: true, Type: property.TypeNumber}
		v, err := def.ParseValue(json.RawMessage(`3`), nil, property.Value{}, false)
		if err != nil {
			t.Fatal(err)
		}
		set, err := before.SetProperty(f.ps(), def, v, true)
		if err != nil {
			t.Fatal(err)
		}
		cleared, err := set.SetProperty(f.ps(), def, property.Value{}, false)
		if err != nil {
			t.Fatal(err)
		}
		c := onlyChange(t, task.Diff(set, cleared), activity.PropertyField(uuid.UUID(def.ID)))
		assertJSON(t, c.From, `3`)
		assertJSON(t, c.To, `null`)
	})

	t.Run("マイルストーンを外す", func(t *testing.T) {
		m := project.Milestone{ID: project.MilestoneID(id1), ProjectID: f.p.ID}
		set, err := before.SetMilestone(f.ps(), m, true)
		if err != nil {
			t.Fatal(err)
		}
		cleared, err := set.SetMilestone(f.ps(), project.Milestone{}, false)
		if err != nil {
			t.Fatal(err)
		}
		c := onlyChange(t, task.Diff(set, cleared), activity.FieldMilestone)
		assertJSON(t, c.From, `"`+id1.String()+`"`)
		assertJSON(t, c.To, `null`)
	})
}
