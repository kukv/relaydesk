package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// 一覧の応答は、本文の大きいタスクがいくつあっても本文を含まず、小さいままにする(RELAYDESK-33。含めると '<' が
// JSON で 6 バイトに膨らみ、server と mcp の Pod のメモリ上限を超える)。1 件の取得は本文を返す。
func TestListResponses_ExcludeBody(t *testing.T) {
	const (
		tasks = 20
		limit = 100 << 10 // 一覧の応答 1 回のバイト数の上限。本文を 1 件でも含めば超える。
	)
	e := newMCPEnv(t)
	// '<' は 90,000 バイト、全体は 120,000 バイトで、本文の上限(100,000 文字)いっぱい。
	raw := strings.Repeat("<", 90000) + strings.Repeat("あ", 10000)
	body, err := task.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	title, _ := task.NewTitle("大きな本文")
	var id task.ID
	for range tasks {
		v, err := e.tasks.Create(context.Background(), e.owner.ID, e.wsA, e.pub.ID, apptask.NewTask{
			Title: title, Body: body,
			Fields: apptask.Fields{Assignees: []task.Assignee{{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}}, SetAssignees: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		id = v.Task.ID
	}

	// noBody は items の件数と、どれにも body が無いことを確かめる。
	noBody := func(name string, items []map[string]any) {
		t.Helper()
		if len(items) < tasks {
			t.Errorf("%s: %d items, want at least %d", name, len(items), tasks)
		}
		for _, item := range items {
			if _, ok := item["body"]; ok {
				t.Errorf("%s: item has body", name)
				return
			}
		}
	}

	for name, path := range map[string]string{"listTasks": tasksBase(e.wsA, e.pub.ID), "listMyTasks": myTasksPath(e.wsA)} {
		w := request(e.router, http.MethodGet, path, "owner", "")
		mustStatus(t, w, http.StatusOK, name)
		if w.Body.Len() > limit {
			t.Fatalf("%s: response is %d bytes, want at most %d", name, w.Body.Len(), limit)
		}
		var items []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
			t.Fatal(err)
		}
		noBody(name, items)
	}

	cs := e.connect(t, e.issueToken(t, e.owner.ID))
	for _, name := range []string{"list_my_tasks", "list_tasks"} {
		res := call(t, cs, name, map[string]any{"workspaceId": uuid.UUID(e.wsA).String()})
		if res.IsError {
			t.Fatalf("%s: isError %s", name, resultText(res))
		}
		// 結果は structuredContent と text の両方に同じ内容を持つので、結果全体の大きさで確かめる。
		whole, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		if len(whole) > limit {
			t.Fatalf("%s: result is %d bytes, want at most %d", name, len(whole), limit)
		}
		var out struct {
			Tasks []map[string]any `json:"tasks"`
		}
		callOK(t, cs, name, map[string]any{"workspaceId": uuid.UUID(e.wsA).String()}, &out)
		noBody(name, out.Tasks)
	}

	w := request(e.router, http.MethodGet, taskPath(e.wsA, id), "owner", "")
	mustStatus(t, w, http.StatusOK, "getTask")
	var got struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Body != raw {
		t.Errorf("getTask: body is %d bytes, want %d", len(got.Body), len(raw))
	}
}
