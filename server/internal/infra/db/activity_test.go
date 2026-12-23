package db_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

// 履歴の一覧は LIMIT を掛けて読み、新しい方から区切って古い順に返す。本文の変更の値は DB の中で null にして受け取り、
// ほかの変更は順番も値もそのまま。
func TestTaskRepository_ListActivitiesPage(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	tk := f.newTask(t, f.pub, 1, "タスク")
	f.save(t, f.pub, tk)
	ps := ownerScope(f.pub, f.a)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ids []activity.ID
	for range 3 {
		// 日時はすべて同じにして、ID の順で区切れることも確かめる。
		e := activity.Entry{
			ID: activity.NewID(), TaskID: uuid.UUID(tk.ID), Kind: activity.EntryUpdated,
			Actor: activity.ByGitHub(), At: at,
			Changes: []activity.Change{
				{Field: activity.FieldBody, From: json.RawMessage(`"前"`), To: json.RawMessage(`"後"`)},
				{Field: activity.FieldTitle, From: json.RawMessage(`"旧"`), To: json.RawMessage(`"新"`)},
			},
		}
		if err := f.tasks.AppendActivity(ctx, workspace.ID(f.a.WorkspaceID()), e); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	size, err := task.NewPageSize(2)
	if err != nil {
		t.Fatal(err)
	}

	var sqls []string
	recorded := db.NewTaskRepository(f.gdb.Session(&gorm.Session{Logger: sqlRecorder{Interface: logger.Discard, sqls: &sqls}}))
	first, more, err := recorded.ListActivities(ctx, ps, tk.ID, activity.Cursor{}, size)
	if err != nil || len(first) != 2 || first[0].ID != ids[1] || first[1].ID != ids[2] || !more {
		t.Fatalf("page 1 = %+v, more %v, %v", first, more, err)
	}
	var listSQL string
	for _, q := range sqls {
		if strings.Contains(q, `FROM "task_activities"`) {
			listSQL = q
		}
	}
	if !strings.Contains(listSQL, "LIMIT 3") || strings.Contains(listSQL, "*") {
		t.Errorf("sql = %q, want explicit columns and LIMIT 3", listSQL)
	}
	c := first[0].Changes
	if len(c) != 2 || c[0].Field != activity.FieldBody || string(c[0].From) != "null" || string(c[0].To) != "null" ||
		c[1].Field != activity.FieldTitle || string(c[1].From) != `"旧"` || string(c[1].To) != `"新"` {
		t.Errorf("changes = %+v", c)
	}
	rest, more, err := f.tasks.ListActivities(ctx, ps, tk.ID, activity.CursorBefore(first[0].At, first[0].ID), size)
	if err != nil || len(rest) != 1 || rest[0].ID != ids[0] || more {
		t.Errorf("page 2 = %+v, more %v, %v", rest, more, err)
	}
}
