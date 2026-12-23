package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// getPage は一覧の 1 ページを読んで、キーと次のカーソル(無ければ空)と応答のバイト数を返す。
func getPage(t *testing.T, router http.Handler, path string) ([]string, string, int) {
	t.Helper()
	w := request(router, http.MethodGet, path, "owner", "")
	mustStatus(t, w, http.StatusOK, path)
	keys := []string{}
	for _, v := range decodeJSON[[]apiTask](t, w) {
		keys = append(keys, v.Key)
	}
	// 続きが無いときは、空の値ではなくヘッダそのものを付けない。
	values := w.Header().Values("X-Next-Cursor")
	if len(values) > 1 || len(values) == 1 && values[0] == "" {
		t.Errorf("%s: X-Next-Cursor = %q", path, values)
	}
	return keys, w.Header().Get("X-Next-Cursor"), w.Body.Len()
}

// mcpPage は一覧の道具の 1 ページを読んで、キーと次のカーソルと tasks のバイト数を返す。
func mcpPage(t *testing.T, cs *mcp.ClientSession, name string, ws uuid.UUID, cursor string) ([]string, string, int) {
	t.Helper()
	var out struct {
		Tasks      []map[string]any `json:"tasks"`
		Truncated  bool             `json:"truncated"`
		NextCursor string           `json:"nextCursor"`
	}
	args := map[string]any{"workspaceId": ws.String()}
	if cursor != "" {
		args["cursor"] = cursor
	}
	callOK(t, cs, name, args, &out)
	if out.Truncated != (out.NextCursor != "") {
		t.Errorf("%s: truncated = %v, nextCursor = %q", name, out.Truncated, out.NextCursor)
	}
	keys := []string{}
	for _, v := range out.Tasks {
		keys = append(keys, v["key"].(string))
	}
	raw, err := json.Marshal(out.Tasks)
	if err != nil {
		t.Fatal(err)
	}
	return keys, out.NextCursor, len(raw)
}

// createAssigned はオーナーが担当のタスクを p に n 件作る。
func (e mcpEnv) createAssigned(t *testing.T, p project.ID, n int) []task.ID {
	t.Helper()
	title, _ := task.NewTitle("担当")
	ids := make([]task.ID, 0, n)
	for range n {
		v, err := e.tasks.Create(context.Background(), e.owner.ID, e.wsA, p, apptask.NewTask{
			Title:  title,
			Fields: apptask.Fields{Assignees: []task.Assignee{{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}}, SetAssignees: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, v.Task.ID)
	}
	return ids
}

func keyRange(prefix string, from, to int) []string {
	out := []string{}
	for n := from; n <= to; n++ {
		out = append(out, fmt.Sprintf("%s-%d", prefix, n))
	}
	return out
}

// 一覧は上限の件数で区切り、カーソルで続きを読める。0 件・ちょうど上限・上限超え・プロジェクトをまたぐ並びの境界。
func TestListResponses_Pages(t *testing.T) {
	e := newMCPEnv(t)
	ws := uuid.UUID(e.wsA)
	cs := e.connect(t, e.issueToken(t, e.owner.ID))
	tasks, mine := tasksBase(e.wsA, e.pub.ID), myTasksPath(e.wsA)

	if keys, next, _ := getPage(t, e.router, mine); len(keys) != 0 || next != "" {
		t.Errorf("empty my-tasks = %v, next %q", keys, next)
	}
	if keys, next, _ := mcpPage(t, cs, "list_my_tasks", ws, ""); len(keys) != 0 || next != "" {
		t.Errorf("empty list_my_tasks = %v, next %q", keys, next)
	}

	// pub は PUB-1(担当なし)と PUB-2〜101 の 101 件、priv は PRIV-1(担当なし)と PRIV-2。
	ids := e.createAssigned(t, e.pub.ID, 100)
	e.createAssigned(t, e.priv.ID, 1)

	// 上限を超える件数は、1 ページ目が上限の件数になる。
	first, next, _ := getPage(t, e.router, tasks)
	if !slices.Equal(first, keyRange("PUB", 1, 100)) || next == "" {
		t.Fatalf("listTasks page 1 = %v, next %q", first, next)
	}
	if keys, last, _ := getPage(t, e.router, tasks+"?cursor="+next); !slices.Equal(keys, []string{"PUB-101"}) || last != "" {
		t.Errorf("listTasks page 2 = %v, next %q", keys, last)
	}
	// ちょうど上限なら続きは無い。
	mineKeys := append(keyRange("PUB", 2, 101), "PRIV-2")
	for name, get := range map[string]func(string) ([]string, string, int){
		"listMyTasks": func(c string) ([]string, string, int) {
			if c != "" {
				c = "?cursor=" + c
			}
			return getPage(t, e.router, mine+c)
		},
		"list_my_tasks": func(c string) ([]string, string, int) { return mcpPage(t, cs, "list_my_tasks", ws, c) },
	} {
		first, next, _ := get("")
		if !slices.Equal(first, mineKeys[:100]) || next == "" {
			t.Fatalf("%s page 1 = %v, next %q", name, first, next)
		}
		if keys, last, _ := get(next); !slices.Equal(keys, mineKeys[100:]) || last != "" {
			t.Errorf("%s page 2 = %v, next %q", name, keys, last)
		}
	}
	first, next, _ = mcpPage(t, cs, "list_tasks", ws, "")
	if len(first) != 100 || next == "" {
		t.Fatalf("list_tasks page 1 = %v, next %q", first, next)
	}
	if keys, last, _ := mcpPage(t, cs, "list_tasks", ws, next); !slices.Equal(keys, []string{"PUB-101", "PRIV-1", "PRIV-2"}) || last != "" {
		t.Errorf("list_tasks page 2 = %v, next %q", keys, last)
	}
	if keys, last, _ := getPage(t, e.router, tasks+"?limit=100&cursor="+next); len(keys) != 1 || last != "" {
		t.Errorf("listTasks after list_tasks cursor = %v, next %q", keys, last)
	}

	// 読み終えた行が消えても、続きはずれない。
	_, next, _ = getPage(t, e.router, mine+"?limit=99")
	mustStatus(t, request(e.router, http.MethodDelete, taskPath(e.wsA, ids[0]), "owner", ""), http.StatusNoContent, "delete")
	// プロジェクトをまたぐところで区切っても、次のプロジェクトへ進む。
	keys, next, _ := getPage(t, e.router, mine+"?limit=1&cursor="+next)
	if !slices.Equal(keys, []string{"PUB-101"}) || next == "" {
		t.Fatalf("after delete = %v, next %q", keys, next)
	}
	if keys, last, _ := getPage(t, e.router, mine+"?limit=1&cursor="+next); !slices.Equal(keys, []string{"PRIV-2"}) || last != "" {
		t.Errorf("next project = %v, next %q", keys, last)
	}

	for _, q := range []string{"?limit=0", "?limit=101", "?cursor=x", "?cursor="} {
		for _, path := range []string{tasks, mine} {
			w := request(e.router, http.MethodGet, path+q, "owner", "")
			if w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
				t.Errorf("GET %s: %d %s, want 400 validation", path+q, w.Code, w.Body.String())
			}
		}
	}
}

// 大きなプロパティの値やたくさんのラベルを持つタスクが並んでも、1 回の応答はバイト数の予算に収まり、続きを読めば
// すべて揃う。
func TestListResponses_ByteBudget(t *testing.T) {
	const (
		tasks, properties, labels = 30, 20, 250
		restLimit                 = 1<<20 + 1<<10 // タスクの予算と、配列の括弧の分。
		mcpLimit                  = 256 << 10
	)
	e := newMCPEnv(t)
	ws := uuid.UUID(e.wsA)
	e.createAssigned(t, e.pub.ID, tasks)

	values := map[string]string{}
	ids := []string{}
	for i := range properties {
		p := createProperty(t, e.router, propertiesBase(e.wsA), "adminNP", fmt.Sprintf(`{"name":"メモ%d","type":"text"}`, i))
		values[p.ID] = strings.Repeat("<", 2000) // JSON では 1 文字が 6 バイトになる。
		ids = append(ids, p.ID)
	}
	selection, _ := json.Marshal(map[string]any{"ids": ids})
	mustStatus(t, request(e.router, http.MethodPut, projectPropertiesBase(e.wsA, e.pub.ID)+"/selection", "owner", string(selection)), http.StatusOK, "select")
	for i := range labels {
		body := fmt.Sprintf(`{"name":"l%d","color":"#2563eb"}`, i)
		mustStatus(t, request(e.router, http.MethodPost, labelsBase(e.wsA), "adminNP", body), http.StatusCreated, "label")
	}
	raw, _ := json.Marshal(values)
	if err := e.gdb.Exec("UPDATE tasks SET properties = ?::jsonb WHERE project_id = ?", string(raw), uuid.UUID(e.pub.ID)).Error; err != nil {
		t.Fatal(err)
	}
	err := e.gdb.Exec(`INSERT INTO task_labels (task_id, label_id, workspace_id)
		SELECT t.id, l.id, t.workspace_id FROM tasks t JOIN labels l ON l.workspace_id = t.workspace_id
		WHERE t.project_id = ? ON CONFLICT DO NOTHING`, uuid.UUID(e.pub.ID)).Error
	if err != nil {
		t.Fatal(err)
	}

	cs := e.connect(t, e.issueToken(t, e.owner.ID))
	rest := func(path string) func(string) ([]string, string, int) {
		return func(c string) ([]string, string, int) {
			if c == "" {
				return getPage(t, e.router, path)
			}
			return getPage(t, e.router, path+"?cursor="+c)
		}
	}
	tool := func(name string) func(string) ([]string, string, int) {
		return func(c string) ([]string, string, int) { return mcpPage(t, cs, name, ws, c) }
	}
	for _, tc := range []struct {
		name  string
		get   func(string) ([]string, string, int)
		limit int
		want  int
	}{
		{"listTasks", rest(tasksBase(e.wsA, e.pub.ID)), restLimit, tasks + 1},
		{"listMyTasks", rest(myTasksPath(e.wsA)), restLimit, tasks},
		{"list_my_tasks", tool("list_my_tasks"), mcpLimit, tasks},
		{"list_tasks", tool("list_tasks"), mcpLimit, tasks + 2}, // priv の 1 件も含む。
	} {
		all, pages, cursor := []string{}, 0, ""
		for {
			keys, next, size := tc.get(cursor)
			if size > tc.limit {
				t.Fatalf("%s: response is %d bytes, want at most %d", tc.name, size, tc.limit)
			}
			all, pages, cursor = append(all, keys...), pages+1, next
			if cursor == "" || pages > tc.want {
				break
			}
		}
		unique := slices.Compact(slices.Sorted(slices.Values(all)))
		if len(all) != tc.want || len(unique) != tc.want || pages < 2 {
			t.Errorf("%s: %d tasks (%d unique) in %d pages, want %d tasks in 2 pages or more", tc.name, len(all), len(unique), pages, tc.want)
		}
	}
}
