package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/search"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// 道具のエラーは REST(http/errors.go)と同じ言い分にし、内部のエラーの中身は出さない。
func TestToolError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: title is required", domain.ErrValidation), "validation failed: title is required"},
		{fmt.Errorf("%w: role", domain.ErrForbidden), "forbidden"},
		{fmt.Errorf("%w: task secret-key", domain.ErrNotFound), "not found"},
		{fmt.Errorf("%w: duplicate", domain.ErrConflict), "conflict"},
		{fmt.Errorf("%w: token", domain.ErrUnauthenticated), "invalid or missing token"},
		{errors.New("pq: connection refused to 10.0.0.1"), "internal error"},
	} {
		if got := toolError(context.Background(), "get_task", tc.err).Error(); got != tc.want {
			t.Errorf("toolError(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

// fakes は道具が呼ぶユースケースの偽物。呼ばれた順に calls に名前を足し、受けた入力を残す。err を置くと、どれも err を返す。
type fakes struct {
	calls []string
	err   error

	workspaces []workspace.Workspace
	workspace  workspace.Workspace
	projects   []appproject.View
	milestones []project.Milestone
	statuses   []status.Status
	labels     []label.Label
	view       apptask.TaskView
	byKey      map[string]apptask.TaskView
	byID       map[task.ID]apptask.TaskView
	getErr     error
	myTasks    []apptask.SummaryView
	found      []apptask.SummaryView
	next       task.Cursor
	gotPage    apptask.PageRequest
	relations  []task.Relation
	comments   []appcomment.CommentRecord
	result     appsearch.Result
	prs        []appgithub.PullRequestView
	prErr      error

	gotProject project.ID
	gotNew     apptask.NewTask
	gotID      task.ID
	gotPatch   apptask.Patch
	gotKey     task.Key
	gotBody    comment.Body
	gotQuery   search.Query
	gotFilter  task.Filter
}

func (f *fakes) call(name string) error {
	f.calls = append(f.calls, name)
	return f.err
}

type workspacesFake struct{ *fakes }

func (f workspacesFake) ListMine(context.Context, user.ID) ([]workspace.Workspace, error) {
	return f.workspaces, f.call("Workspaces.ListMine")
}

func (f workspacesFake) Get(context.Context, user.ID, workspace.ID) (workspace.Workspace, error) {
	return f.workspace, f.call("Workspaces.Get")
}

type projectsFake struct{ *fakes }

func (f projectsFake) List(context.Context, user.ID, workspace.ID) ([]appproject.View, error) {
	return f.projects, f.call("Projects.List")
}

func (f projectsFake) ListMilestones(_ context.Context, _ user.ID, _ workspace.ID, id project.ID) ([]project.Milestone, error) {
	f.gotProject = id
	return f.milestones, f.call("Projects.ListMilestones")
}

type statusesFake struct{ *fakes }

func (f statusesFake) List(context.Context, user.ID, workspace.ID) ([]status.Status, error) {
	return f.statuses, f.call("Statuses.List")
}

type labelsFake struct{ *fakes }

func (f labelsFake) List(context.Context, user.ID, workspace.ID) ([]label.Label, error) {
	return f.labels, f.call("Labels.List")
}

type tasksFake struct{ *fakes }

func (f tasksFake) Create(_ context.Context, _ user.ID, _ workspace.ID, pid project.ID, in apptask.NewTask) (apptask.TaskView, error) {
	f.gotProject, f.gotNew = pid, in
	return f.view, f.call("Tasks.Create")
}

// GetByKey は view を返す。byKey を置くと、そこにあるタスクを返し、無ければ ErrNotFound(見られない・無い)。
func (f tasksFake) GetByKey(_ context.Context, _ user.ID, _ workspace.ID, key task.Key) (apptask.TaskView, error) {
	f.gotKey = key
	if err := f.call("Tasks.GetByKey"); err != nil || f.byKey == nil {
		return f.view, err
	}
	v, ok := f.byKey[key.String()]
	if !ok {
		return apptask.TaskView{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return v, nil
}

// Get は byID にあるタスクを返し、無ければ ErrNotFound(見られない・消えた)。getErr を置くとそれを返す。
func (f tasksFake) Get(_ context.Context, _ user.ID, _ workspace.ID, id task.ID) (apptask.TaskView, error) {
	if err := f.call("Tasks.Get"); err != nil {
		return apptask.TaskView{}, err
	}
	if f.getErr != nil {
		return apptask.TaskView{}, f.getErr
	}
	v, ok := f.byID[id]
	if !ok {
		return apptask.TaskView{}, fmt.Errorf("%w: task", domain.ErrNotFound)
	}
	return v, nil
}

func (f tasksFake) MyTasks(context.Context, user.ID, workspace.ID, apptask.PageRequest) (apptask.SummaryPage, error) {
	return apptask.SummaryPage{Items: f.myTasks}, f.call("Tasks.MyTasks")
}

func (f tasksFake) Find(_ context.Context, _ user.ID, _ workspace.ID, filter task.Filter, page apptask.PageRequest) (apptask.SummaryPage, error) {
	f.gotFilter, f.gotPage = filter, page
	return apptask.SummaryPage{Items: f.found, Next: f.next}, f.call("Tasks.Find")
}

func (f tasksFake) Update(_ context.Context, _ user.ID, _ workspace.ID, id task.ID, p apptask.Patch) (apptask.TaskView, error) {
	f.gotID, f.gotPatch = id, p
	return f.view, f.call("Tasks.Update")
}

func (f tasksFake) Relations(context.Context, user.ID, workspace.ID, task.ID) ([]task.Relation, error) {
	return f.relations, f.call("Tasks.Relations")
}

type commentsFake struct{ *fakes }

func (f commentsFake) List(context.Context, user.ID, workspace.ID, task.ID, appcomment.PageRequest) (appcomment.Page, error) {
	return appcomment.Page{Items: f.comments}, f.call("Comments.List")
}

func (f commentsFake) Create(_ context.Context, _ user.ID, _ workspace.ID, id task.ID, _ comment.ID, hasParent bool, body comment.Body, _ map[agent.ID]agentrun.Override) (appcomment.CommentRecord, error) {
	f.gotID, f.gotBody = id, body
	if hasParent {
		return appcomment.CommentRecord{}, errors.New("add_comment must not reply")
	}
	return appcomment.CommentRecord{Comment: comment.Comment{ID: comment.NewID(), TaskID: id, Body: body}}, f.call("Comments.Create")
}

type searchFake struct{ *fakes }

func (f searchFake) Search(_ context.Context, _ user.ID, _ workspace.ID, q search.Query) (appsearch.Result, error) {
	f.gotQuery = q
	return f.result, f.call("Search.Search")
}

type prsFake struct{ *fakes }

func (f prsFake) TaskPullRequests(context.Context, user.ID, workspace.ID, task.ID) ([]appgithub.PullRequestView, error) {
	if err := f.call("PullRequests.TaskPullRequests"); err != nil {
		return nil, err
	}
	return f.prs, f.prErr
}

type bearer struct{}

func (bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer rdk_at_x")
	return http.DefaultTransport.RoundTrip(r)
}

// serveTools は f を依存にした /mcp を httptest で動かし、u としてつないだクライアントを返す。
func serveTools(t *testing.T, f *fakes, u user.User) *mcp.ClientSession {
	t.Helper()
	h := NewHandler(Deps{
		Tokens: fakeTokens{id: u.ID}, Users: fakeUsers{u: u},
		Workspaces: workspacesFake{f}, Projects: projectsFake{f}, Statuses: statusesFake{f}, Labels: labelsFake{f},
		Tasks: tasksFake{f}, Comments: commentsFake{f}, Search: searchFake{f}, PullRequests: prsFake{f},
		ResourceMetadataURL: metadataURL,
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: &http.Client{Transport: bearer{}}, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error %v", name, err)
	}
	return res
}

func toolText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// callInto は道具を呼び、isError でないことを確かめて structuredContent を out に読む。
func callInto(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, out any) {
	t.Helper()
	res := callTool(t, cs, name, args)
	if res.IsError {
		t.Fatalf("%s: isError %s", name, toolText(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s: %s: %v", name, raw, err)
	}
}

func callFails(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res := callTool(t, cs, name, args)
	if !res.IsError {
		t.Fatalf("%s: want isError, got %v", name, res.StructuredContent)
	}
	return toolText(res)
}

var (
	testWS   = uuid.NewString()
	testUser = user.User{ID: user.NewID()}
)

// sampleSummary は sampleView の一覧の形。
func sampleSummary() apptask.SummaryView {
	v := sampleView()
	return apptask.SummaryView{
		Task: task.Summary(v.Task), Key: v.Key, Properties: v.Properties, PullRequests: v.PullRequests,
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

func sampleView() apptask.TaskView {
	return apptask.TaskView{
		Task: task.Task{ID: task.NewID(), ProjectID: project.NewID(), Title: must(task.NewTitle("ログインを直す"))},
		Key:  must(task.ParseKey("PUB-1")),
	}
}

// Claude が道具を使い分けられるよう、説明文に使い方の手がかりを書く。
func TestTools_Descriptions(t *testing.T) {
	cs := serveTools(t, &fakes{}, testUser)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	desc := map[string]string{}
	for _, tool := range res.Tools {
		desc[tool.Name] = tool.Description
	}
	for _, tc := range []struct{ name, phrase string }{
		{"search_tasks", "言い換えて何度か呼ぶ"},
		{"create_task", "先に get_workspace_catalog で候補を取る"},
		{"list_my_tasks", "category で絞る"},
		{"list_tasks", "dueTo に昨日の日付"},
		{"list_tasks", "nextCursor を cursor に渡して"},
		{"list_my_tasks", "nextCursor を cursor に渡して"},
		{"get_workspace_catalog", "担当者にできるメンバー"},
		{"get_task", "get_task で続けて読める"},
		{"get_task", fmt.Sprintf("%d 件目の相手からは taskId だけ", maxRelatedReads+1)},
	} {
		if !strings.Contains(desc[tc.name], tc.phrase) {
			t.Errorf("%s: description %q must contain %q", tc.name, desc[tc.name], tc.phrase)
		}
	}
}

// 入力の形の不正は、ユースケースを呼ぶ前に検証エラーの isError にする(プロトコルのエラーにしない)。
func TestTools_InvalidInput(t *testing.T) {
	pid := uuid.NewString()
	for _, tc := range []struct {
		name string
		tool string
		args map[string]any
	}{
		{"list_projects の workspaceId", "list_projects", map[string]any{"workspaceId": "not-a-uuid"}},
		{"list_milestones の workspaceId", "list_milestones", map[string]any{"workspaceId": "x", "projectId": pid}},
		{"list_milestones の projectId", "list_milestones", map[string]any{"workspaceId": testWS, "projectId": "PUB"}},
		{"list_my_tasks の workspaceId", "list_my_tasks", map[string]any{"workspaceId": ""}},
		{"get_workspace_catalog の workspaceId", "get_workspace_catalog", map[string]any{"workspaceId": "x"}},
		{"search_tasks の workspaceId", "search_tasks", map[string]any{"workspaceId": "x", "query": "ログイン"}},
		{"空の query", "search_tasks", map[string]any{"workspaceId": testWS, "query": ""}},
		{"空白だけの query", "search_tasks", map[string]any{"workspaceId": testWS, "query": "   "}},
		{"list_tasks の workspaceId", "list_tasks", map[string]any{"workspaceId": "x"}},
		{"list_tasks の cursor", "list_tasks", map[string]any{"workspaceId": testWS, "cursor": "x"}},
		{"list_my_tasks の cursor", "list_my_tasks", map[string]any{"workspaceId": testWS, "cursor": "x"}},
		{"list_tasks の statusIds", "list_tasks", map[string]any{"workspaceId": testWS, "statusIds": []string{"未着手"}}},
		{"list_tasks の labelIds", "list_tasks", map[string]any{"workspaceId": testWS, "labelIds": []string{"バグ"}}},
		{"list_tasks の担当者の kind", "list_tasks", map[string]any{
			"workspaceId": testWS, "assignees": []map[string]any{{"kind": "robot", "id": uuid.NewString()}},
		}},
		{"list_tasks の dueFrom", "list_tasks", map[string]any{"workspaceId": testWS, "dueFrom": "2026/12/01"}},
		{"list_tasks の逆の期限の範囲", "list_tasks", map[string]any{"workspaceId": testWS, "dueFrom": "2026-12-31", "dueTo": "2026-12-01"}},
		{"list_tasks の noDue と範囲", "list_tasks", map[string]any{"workspaceId": testWS, "noDue": true, "dueTo": "2026-12-01"}},
		{"get_task の workspaceId", "get_task", map[string]any{"workspaceId": "x", "key": "PUB-1"}},
		{"get_task の key", "get_task", map[string]any{"workspaceId": testWS, "key": "nokey"}},
		{"create_task の workspaceId", "create_task", map[string]any{"workspaceId": "x", "projectId": pid, "title": "t"}},
		{"create_task の projectId", "create_task", map[string]any{"workspaceId": testWS, "projectId": "PUB", "title": "t"}},
		{"create_task の空の title", "create_task", map[string]any{"workspaceId": testWS, "projectId": pid, "title": ""}},
		{"create_task の statusId", "create_task", map[string]any{"workspaceId": testWS, "projectId": pid, "title": "t", "statusId": "未着手"}},
		{"create_task の dueDate", "create_task", map[string]any{"workspaceId": testWS, "projectId": pid, "title": "t", "dueDate": "2027/01/31"}},
		{"create_task の labelIds", "create_task", map[string]any{"workspaceId": testWS, "projectId": pid, "title": "t", "labelIds": []string{"バグ"}}},
		{"create_task の milestoneId", "create_task", map[string]any{"workspaceId": testWS, "projectId": pid, "title": "t", "milestoneId": "v1"}},
		{"create_task の担当者の kind", "create_task", map[string]any{
			"workspaceId": testWS, "projectId": pid, "title": "t",
			"assignees": []map[string]any{{"kind": "robot", "id": uuid.NewString()}},
		}},
		{"create_task の担当者の id", "create_task", map[string]any{
			"workspaceId": testWS, "projectId": pid, "title": "t",
			"assignees": []map[string]any{{"kind": "user", "id": "alice"}},
		}},
		{"update_task の workspaceId", "update_task", map[string]any{"workspaceId": "x", "key": "PUB-1"}},
		{"update_task の key", "update_task", map[string]any{"workspaceId": testWS, "key": "PUB"}},
		{"update_task の空の title", "update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "title": " "}},
		{"update_task の dueDate", "update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "dueDate": "来週"}},
		{"update_task の milestoneId", "update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "milestoneId": "v1"}},
		{"update_task の parentKey", "update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "parentKey": "PUB"}},
		{"add_comment の workspaceId", "add_comment", map[string]any{"workspaceId": "x", "key": "PUB-1", "body": "b"}},
		{"add_comment の key", "add_comment", map[string]any{"workspaceId": testWS, "key": "1", "body": "b"}},
		{"add_comment の空の本文", "add_comment", map[string]any{"workspaceId": testWS, "key": "PUB-1", "body": " "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakes{}
			cs := serveTools(t, f, testUser)
			if msg := callFails(t, cs, tc.tool, tc.args); !strings.HasPrefix(msg, "validation failed") {
				t.Errorf("message = %q", msg)
			}
			if len(f.calls) != 0 {
				t.Errorf("use cases must not be called: %v", f.calls)
			}
		})
	}
}

// ユースケースのエラーは REST と同じ言い分の isError になる。
func TestTools_UseCaseErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: task", domain.ErrNotFound), "not found"},
		{fmt.Errorf("%w: role", domain.ErrForbidden), "forbidden"},
		{errors.New("pq: broken"), "internal error"},
	} {
		cs := serveTools(t, &fakes{err: tc.err}, testUser)
		for _, call := range []struct {
			tool string
			args map[string]any
		}{
			{"list_workspaces", nil},
			{"list_projects", map[string]any{"workspaceId": testWS}},
			{"list_milestones", map[string]any{"workspaceId": testWS, "projectId": uuid.NewString()}},
			{"list_my_tasks", map[string]any{"workspaceId": testWS}},
			{"list_tasks", map[string]any{"workspaceId": testWS}},
			{"search_tasks", map[string]any{"workspaceId": testWS, "query": "x"}},
			{"get_task", map[string]any{"workspaceId": testWS, "key": "PUB-1"}},
			{"get_workspace_catalog", map[string]any{"workspaceId": testWS}},
			{"create_task", map[string]any{"workspaceId": testWS, "projectId": uuid.NewString(), "title": "t"}},
			{"update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "title": "t"}},
			{"add_comment", map[string]any{"workspaceId": testWS, "key": "PUB-1", "body": "b"}},
		} {
			if msg := callFails(t, cs, call.tool, call.args); msg != tc.want {
				t.Errorf("%s with %v: %q, want %q", call.tool, tc.err, msg, tc.want)
			}
		}
	}
}

// 読む道具は、ユースケースの結果を一覧として返し、検索のキーワードは前後の空白を除いて渡す。
func TestTools_Read(t *testing.T) {
	v := sampleView()
	f := &fakes{
		workspaces: []workspace.Workspace{{ID: workspace.ID(uuid.New())}},
		projects:   []appproject.View{{Project: project.Project{ID: v.Task.ProjectID, Key: must(project.NewKey("PUB"))}}},
		myTasks:    []apptask.SummaryView{sampleSummary()},
		result:     appsearch.Result{Tasks: []appsearch.TaskHit{{TaskID: v.Task.ID, Key: v.Key, Title: v.Task.Title}}},
	}
	cs := serveTools(t, f, testUser)

	var wss workspacesOut
	callInto(t, cs, "list_workspaces", nil, &wss)
	var ps projectsOut
	callInto(t, cs, "list_projects", map[string]any{"workspaceId": testWS}, &ps)
	var mine listTasksOut
	callInto(t, cs, "list_my_tasks", map[string]any{"workspaceId": testWS}, &mine)
	var hits searchOut
	callInto(t, cs, "search_tasks", map[string]any{"workspaceId": testWS, "query": "  ログイン "}, &hits)
	if len(wss.Workspaces) != 1 || len(ps.Projects) != 1 || ps.Projects[0].Key != "PUB" || len(mine.Tasks) != 1 || mine.Tasks[0].Key != "PUB-1" {
		t.Errorf("workspaces = %+v, projects = %+v, mine = %+v", wss, ps, mine)
	}
	if len(hits.Tasks) != 1 || hits.Tasks[0].Key != "PUB-1" || hits.Comments == nil || f.gotQuery.String() != "ログイン" {
		t.Errorf("hits = %+v, query = %q", hits, f.gotQuery.String())
	}
}

// list_tasks は入力を条件とカーソルにして渡し、続きがあれば truncated を立てて nextCursor を返す。
func TestTools_ListTasks(t *testing.T) {
	v := sampleSummary()
	st, lb, who := uuid.NewString(), uuid.NewString(), uuid.NewString()
	f := &fakes{found: []apptask.SummaryView{v}}
	cs := serveTools(t, f, testUser)
	var got listTasksOut
	callInto(t, cs, "list_tasks", map[string]any{
		"workspaceId": testWS, "statusIds": []string{st}, "labelIds": []string{lb},
		"assignees": []map[string]any{{"kind": "agent", "id": who}}, "dueFrom": "2026-12-01", "dueTo": "2026-12-31",
	}, &got)
	if len(got.Tasks) != 1 || got.Tasks[0].Key != "PUB-1" || got.Truncated {
		t.Errorf("got = %+v", got)
	}
	// 渡した条件で、範囲の中のタスクに合い、ほかの担当者・範囲の外には合わない。
	agentID := uuid.MustParse(who)
	in := task.Task{
		StatusID: status.ID(uuid.MustParse(st)), Labels: []label.ID{label.ID(uuid.MustParse(lb))},
		Assignees: []task.Assignee{{Kind: task.AssigneeAgent, ID: agentID}},
	}
	period := func(raw string) calendar.Period {
		d, _ := calendar.ParseDate(raw)
		p, _ := calendar.NewPeriod(calendar.Date{}, false, d, true)
		return p
	}
	in.Period = period("2026-12-31")
	if !f.gotFilter.Matches(in) {
		t.Errorf("filter must match %+v", in)
	}
	out := in
	out.Period = period("2027-01-01")
	other := in
	other.Assignees = []task.Assignee{{Kind: task.AssigneeUser, ID: agentID}}
	if f.gotFilter.Matches(out) || f.gotFilter.Matches(other) {
		t.Errorf("filter must not match out of range or another kind of assignee")
	}

	n, _ := task.NewNumber(100)
	f.next = task.CursorAfter(v.Task.ProjectID, n)
	callInto(t, cs, "list_tasks", map[string]any{"workspaceId": testWS, "noDue": true, "cursor": f.next.String()}, &got)
	if !got.Truncated || got.NextCursor != f.next.String() || f.gotPage.After != f.next {
		t.Errorf("truncated = %v, nextCursor = %q, page = %+v", got.Truncated, got.NextCursor, f.gotPage)
	}
	if f.gotFilter.Matches(in) || !f.gotFilter.Matches(task.Task{}) {
		t.Errorf("noDue must match only tasks without due")
	}
}

// get_task は、キーで読んだタスクにコメント・関連・紐づいた PR を付けて返す。関連先と親は、本人として読めたものに
// キーとタイトルを付ける(読めなければ ID だけ)。
func TestTools_GetTask(t *testing.T) {
	v := sampleView()
	other, gone, parent := task.NewID(), task.NewID(), task.NewID()
	v.Task.ParentID, v.Task.HasParent = parent, true
	f := &fakes{
		view: v,
		byID: map[task.ID]apptask.TaskView{
			other:  {Task: task.Task{ID: other, Title: must(task.NewTitle("ブロックしている"))}, Key: must(task.ParseKey("PUB-7"))},
			parent: {Task: task.Task{ID: parent, Title: must(task.NewTitle("親"))}, Key: must(task.ParseKey("PUB-2"))},
		},
		comments: []appcomment.CommentRecord{{Comment: comment.Comment{ID: comment.NewID(), Body: must(comment.NewBody("見ます"))}}},
		relations: []task.Relation{
			{ID: task.NewRelationID(), From: other, To: v.Task.ID, Kind: task.RelationBlocks},
			{ID: task.NewRelationID(), From: v.Task.ID, To: gone, Kind: task.RelationRelated},
		},
		prs: []appgithub.PullRequestView{
			{PullRequest: github.PullRequest{Number: 1, State: github.PRStateOpen}, Kind: github.LinkCloses},
			{PullRequest: github.PullRequest{Number: 2, State: github.PRStateMerged}, Kind: github.LinkRefs},
		},
	}
	cs := serveTools(t, f, testUser)
	var got taskDetailOut
	callInto(t, cs, "get_task", map[string]any{"workspaceId": testWS, "key": "PUB-1"}, &got)
	if f.gotKey.String() != "PUB-1" || got.Task.ID != v.Task.ID.String() || len(got.Comments) != 1 {
		t.Errorf("key = %s, got = %+v", f.gotKey, got)
	}
	if len(got.Relations) != 2 {
		t.Fatalf("relations = %+v", got.Relations)
	}
	if r := got.Relations[0]; r.Direction != "incoming" || r.TaskID != other.String() || r.TaskKey != "PUB-7" || r.TaskTitle != "ブロックしている" {
		t.Errorf("relations = %+v", got.Relations)
	}
	if r := got.Relations[1]; r.TaskID != gone.String() || r.TaskKey != "" || r.TaskTitle != "" {
		t.Errorf("unreadable counterpart = %+v", r)
	}
	if got.Parent == nil || got.Parent.ID != parent.String() || got.Parent.Key != "PUB-2" || got.Parent.Title != "親" {
		t.Errorf("parent = %+v", got.Parent)
	}
	if len(got.PullRequests) != 2 || got.PullRequests[0].Kind != "closes" || got.PullRequests[1].Kind != "refs" {
		t.Errorf("pullRequests = %+v", got.PullRequests)
	}

	// PR の読み取りが ErrNotFound(読んだ後にタスクが消えた)なら PR は空、それ以外のエラーは道具のエラー。
	f.prErr = fmt.Errorf("%w: task", domain.ErrNotFound)
	callInto(t, cs, "get_task", map[string]any{"workspaceId": testWS, "key": "PUB-1"}, &got)
	if got.PullRequests == nil || len(got.PullRequests) != 0 {
		t.Errorf("pullRequests = %+v", got.PullRequests)
	}
	f.prErr = errors.New("pq: broken")
	if msg := callFails(t, cs, "get_task", map[string]any{"workspaceId": testWS, "key": "PUB-1"}); msg != "internal error" {
		t.Errorf("message = %q", msg)
	}

	// 親を読めなければ parent を省く(parentId は task に残る)。関連先・親の読み取りの内部のエラーは道具のエラー。
	f.prErr = nil
	delete(f.byID, parent)
	got = taskDetailOut{}
	callInto(t, cs, "get_task", map[string]any{"workspaceId": testWS, "key": "PUB-1"}, &got)
	if got.Parent != nil || got.Task.ParentID != parent.String() {
		t.Errorf("unreadable parent = %+v / %s", got.Parent, got.Task.ParentID)
	}
	f.getErr = errors.New("pq: broken")
	if msg := callFails(t, cs, "get_task", map[string]any{"workspaceId": testWS, "key": "PUB-1"}); msg != "internal error" {
		t.Errorf("message = %q", msg)
	}
}

// 関連の相手は相手ごとに 1 回だけ読み(同じ相手との関連が 2 種類あっても 1 回)、親が関連の相手でもあれば読み直さない。
// 読み足す相手は maxRelatedReads までで、超えた相手はキーを付けずに ID だけにする。
func TestTools_GetTask_RelatedReads(t *testing.T) {
	v := sampleView()
	other := task.NewID()
	v.Task.ParentID, v.Task.HasParent = other, true
	f := &fakes{
		view: v,
		byID: map[task.ID]apptask.TaskView{other: {Task: task.Task{ID: other, Title: must(task.NewTitle("相手"))}, Key: must(task.ParseKey("PUB-7"))}},
		relations: []task.Relation{
			{ID: task.NewRelationID(), From: v.Task.ID, To: other, Kind: task.RelationBlocks},
			{ID: task.NewRelationID(), From: v.Task.ID, To: other, Kind: task.RelationRelated},
		},
	}
	cs := serveTools(t, f, testUser)
	var got taskDetailOut
	callInto(t, cs, "get_task", map[string]any{"workspaceId": testWS, "key": "PUB-1"}, &got)
	if n := countCalls(f.calls, "Tasks.Get"); n != 1 {
		t.Errorf("Tasks.Get calls = %d, want 1", n)
	}
	if len(got.Relations) != 2 || got.Relations[0].TaskKey != "PUB-7" || got.Relations[1].TaskKey != "PUB-7" || got.Parent == nil || got.Parent.Key != "PUB-7" {
		t.Errorf("relations = %+v, parent = %+v", got.Relations, got.Parent)
	}

	// 上限を 1 つ超える数の相手: 上限の数だけ読み、最後の相手は ID だけ。
	v.Task.HasParent = false
	f = &fakes{view: v, byID: map[task.ID]apptask.TaskView{}}
	for i := range maxRelatedReads + 1 {
		id := task.NewID()
		f.byID[id] = apptask.TaskView{Task: task.Task{ID: id}, Key: must(task.ParseKey(fmt.Sprintf("PUB-%d", i+2)))}
		f.relations = append(f.relations, task.Relation{ID: task.NewRelationID(), From: v.Task.ID, To: id, Kind: task.RelationRelated})
	}
	cs = serveTools(t, f, testUser)
	got = taskDetailOut{}
	callInto(t, cs, "get_task", map[string]any{"workspaceId": testWS, "key": "PUB-1"}, &got)
	if n := countCalls(f.calls, "Tasks.Get"); n != maxRelatedReads {
		t.Errorf("Tasks.Get calls = %d, want %d", n, maxRelatedReads)
	}
	if len(got.Relations) != maxRelatedReads+1 {
		t.Fatalf("relations = %d", len(got.Relations))
	}
	if last := got.Relations[maxRelatedReads]; last.TaskKey != "" || last.TaskID == "" || got.Relations[maxRelatedReads-1].TaskKey == "" {
		t.Errorf("over the limit = %+v / within = %+v", last, got.Relations[maxRelatedReads-1])
	}
}

func countCalls(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}

// コメント・関連・PR の無いタスクの get_task の結果(structuredContent と text)に null が無い(一覧は空の配列)。
func TestTools_GetTask_EmptyDetailHasNoNull(t *testing.T) {
	cs := serveTools(t, &fakes{view: sampleView()}, testUser)
	res := callTool(t, cs, "get_task", map[string]any{"workspaceId": testWS, "key": "PUB-1"})
	if res.IsError {
		t.Fatalf("isError %s", toolText(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{string(raw), toolText(res)} {
		if strings.Contains(s, "null") {
			t.Errorf("must not contain null: %s", s)
		}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"comments", "relations", "pullRequests"} {
		if l, ok := m[k].([]any); !ok || len(l) != 0 {
			t.Errorf("%s must be an empty array: %s", k, raw)
		}
	}
}

// カタログは、ステータス・ラベル・担当者にできるメンバー(サービスアカウントと閲覧者を除く)を返す。
func TestTools_Catalog(t *testing.T) {
	person := uuid.New()
	f := &fakes{
		statuses: []status.Status{{ID: status.NewID(), Name: must(status.NewName("進行中")), Category: status.Category("in_progress")}},
		labels:   []label.Label{{ID: label.NewID(), Name: must(label.NewName("バグ"))}},
		workspace: workspace.Workspace{Members: []workspace.Member{
			{Principal: principal.Principal{Kind: principal.KindUser, ID: person}, Role: access.RoleMember},
			{Principal: principal.Principal{Kind: principal.KindUser, ID: uuid.New()}, Role: access.RoleMember, ServiceAccount: true},
			{Principal: principal.Principal{Kind: principal.KindUser, ID: uuid.New()}, Role: access.RoleViewer},
		}},
	}
	cs := serveTools(t, f, testUser)
	var got catalogOut
	callInto(t, cs, "get_workspace_catalog", map[string]any{"workspaceId": testWS}, &got)
	if len(got.Statuses) != 1 || got.Statuses[0].Category != "in_progress" || len(got.Labels) != 1 || got.Labels[0].Name != "バグ" {
		t.Errorf("catalog = %+v", got)
	}
	if len(got.Members) != 1 || got.Members[0].ID != person.String() {
		t.Errorf("members = %+v", got.Members)
	}
}

// create_task は、指定した項目だけを立てた NewTask でユースケースを呼ぶ。
func TestTools_CreateTask(t *testing.T) {
	f := &fakes{view: sampleView()}
	cs := serveTools(t, f, testUser)
	pid, st, lb, who := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	var got taskOut
	callInto(t, cs, "create_task", map[string]any{
		"workspaceId": testWS, "projectId": pid.String(), "title": "ログインを直す", "body": "手順",
		"statusId": st.String(), "dueDate": "2027-01-31", "labelIds": []string{lb.String()},
		"assignees": []map[string]any{{"kind": "agent", "id": who.String()}},
	}, &got)
	n := f.gotNew
	if uuid.UUID(f.gotProject) != pid || n.Title.String() != "ログインを直す" || n.Body.String() != "手順" || got.Key != "PUB-1" {
		t.Errorf("project = %s, new = %+v", f.gotProject, n)
	}
	if !n.SetStatus || uuid.UUID(n.Status) != st || !n.SetDue || !n.HasDue || n.Due.String() != "2027-01-31" {
		t.Errorf("status/due = %+v", n.Fields)
	}
	if !n.SetLabels || !slices.Equal(n.Labels, []label.ID{label.ID(lb)}) || !n.SetAssignees ||
		!slices.Equal(n.Assignees, []task.Assignee{{Kind: task.AssigneeAgent, ID: who}}) {
		t.Errorf("labels/assignees = %+v", n.Fields)
	}

	// 省いた項目は立てない(既定のステータス・期限なし・ラベルと担当者なし)。
	callInto(t, cs, "create_task", map[string]any{"workspaceId": testWS, "projectId": pid.String(), "title": "最小"}, &got)
	if n := f.gotNew; n.SetStatus || n.SetDue || n.SetLabels || n.SetAssignees || n.Body.String() != "" {
		t.Errorf("minimal = %+v", n)
	}
}

// update_task は、キーで引いたタスクに、指定した項目だけを立てた Patch を当てる。空の期限は期限を外し、空の一覧は全部外す。
func TestTools_UpdateTask(t *testing.T) {
	v := sampleView()
	f := &fakes{view: v}
	cs := serveTools(t, f, testUser)
	var got taskOut
	callInto(t, cs, "update_task", map[string]any{
		"workspaceId": testWS, "key": "PUB-1", "title": "改題", "dueDate": "", "labelIds": []string{},
	}, &got)
	p := f.gotPatch
	if f.gotID != v.Task.ID || !slices.Equal(f.calls, []string{"Tasks.GetByKey", "Tasks.Update"}) {
		t.Errorf("id = %s, calls = %v", f.gotID, f.calls)
	}
	if !p.SetTitle || p.Title.String() != "改題" || p.SetBody || p.SetStatus || p.SetAssignees {
		t.Errorf("patch = %+v", p)
	}
	if !p.SetDue || p.HasDue || !p.SetLabels || len(p.Labels) != 0 {
		t.Errorf("due/labels = %+v", p.Fields)
	}

	callInto(t, cs, "update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "body": "", "assignees": []any{}}, &got)
	if p := f.gotPatch; p.SetTitle || !p.SetBody || p.Body.String() != "" || !p.SetAssignees || len(p.Assignees) != 0 || p.SetDue {
		t.Errorf("patch = %+v", p)
	}
}

// update_task の parentKey は、キーで引いたタスクを親にし、空文字で親から外す。省略すると親を変えない。
func TestTools_UpdateTask_Parent(t *testing.T) {
	child, parent := sampleView(), sampleView()
	f := &fakes{byKey: map[string]apptask.TaskView{"PUB-1": child, "PUB-2": parent}}
	cs := serveTools(t, f, testUser)
	var got taskOut
	callInto(t, cs, "update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "parentKey": "PUB-2"}, &got)
	if p := f.gotPatch; f.gotID != child.Task.ID || !p.SetParent || !p.HasParent || p.Parent != parent.Task.ID {
		t.Errorf("link: id = %s, patch = %+v", f.gotID, p)
	}

	callInto(t, cs, "update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "parentKey": ""}, &got)
	if p := f.gotPatch; !p.SetParent || p.HasParent {
		t.Errorf("unlink: patch = %+v", p)
	}

	callInto(t, cs, "update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "title": "改題"}, &got)
	if p := f.gotPatch; p.SetParent {
		t.Errorf("omitted: patch = %+v", p)
	}

	// 見られない親は、更新するタスクが無いとき(not found)と区別できるエラーにし、更新しない。
	f.calls = nil
	msg := callFails(t, cs, "update_task", map[string]any{"workspaceId": testWS, "key": "PUB-1", "parentKey": "PRIV-1"})
	if msg != "validation failed: unknown parentKey" || slices.Contains(f.calls, "Tasks.Update") {
		t.Errorf("unknown parent: msg = %q, calls = %v", msg, f.calls)
	}
}

// list_milestones は、指定したプロジェクトのマイルストーンの ID と名前を返す。
func TestTools_ListMilestones(t *testing.T) {
	m := project.Milestone{ID: project.NewMilestoneID(), Name: must(project.NewMilestoneName("v1"))}
	f := &fakes{milestones: []project.Milestone{m}}
	cs := serveTools(t, f, testUser)
	pid := uuid.New()
	var got milestonesOut
	callInto(t, cs, "list_milestones", map[string]any{"workspaceId": testWS, "projectId": pid.String()}, &got)
	if uuid.UUID(f.gotProject) != pid || !slices.Equal(got.Milestones, []milestoneOut{{ID: m.ID.String(), Name: "v1"}}) {
		t.Errorf("project = %s, milestones = %+v", f.gotProject, got)
	}
}

// milestoneId は、create_task と update_task で指定したマイルストーンに紐づけ、update_task の空文字で外す。省略すると立てない。
func TestTools_TaskMilestone(t *testing.T) {
	f := &fakes{view: sampleView()}
	cs := serveTools(t, f, testUser)
	mid := project.NewMilestoneID()
	create := map[string]any{"workspaceId": testWS, "projectId": uuid.NewString(), "title": "t"}
	update := map[string]any{"workspaceId": testWS, "key": "PUB-1"}
	var got taskOut

	callInto(t, cs, "create_task", create, &got)
	if n := f.gotNew; n.SetMilestone {
		t.Errorf("create, omitted: %+v", n.Fields)
	}
	create["milestoneId"] = mid.String()
	callInto(t, cs, "create_task", create, &got)
	if n := f.gotNew; !n.SetMilestone || !n.HasMilestone || n.Milestone != mid {
		t.Errorf("create: %+v", n.Fields)
	}

	callInto(t, cs, "update_task", update, &got)
	if p := f.gotPatch; p.SetMilestone {
		t.Errorf("update, omitted: %+v", p.Fields)
	}
	update["milestoneId"] = mid.String()
	callInto(t, cs, "update_task", update, &got)
	if p := f.gotPatch; !p.SetMilestone || !p.HasMilestone || p.Milestone != mid {
		t.Errorf("update: %+v", p.Fields)
	}
	update["milestoneId"] = ""
	callInto(t, cs, "update_task", update, &got)
	if p := f.gotPatch; !p.SetMilestone || p.HasMilestone {
		t.Errorf("update, cleared: %+v", p.Fields)
	}
}

// add_comment は、キーで引いたタスクに返信でないコメントを書く。
func TestTools_AddComment(t *testing.T) {
	v := sampleView()
	f := &fakes{view: v}
	cs := serveTools(t, f, testUser)
	var got commentOut
	callInto(t, cs, "add_comment", map[string]any{"workspaceId": testWS, "key": "PUB-1", "body": "見ました"}, &got)
	if f.gotID != v.Task.ID || f.gotBody.String() != "見ました" || got.Body != "見ました" {
		t.Errorf("id = %s, body = %q, got = %+v", f.gotID, f.gotBody.String(), got)
	}
}

// 無効の利用者は道具を呼べず 403 {code: account_disabled}、上限を超える本文は 413 にする。
func TestNewHandler_RejectsDisabledAndLargeBody(t *testing.T) {
	disabled := user.User{ID: user.NewID(), DisabledAt: time.Now()}
	h := NewHandler(Deps{Tokens: fakeTokens{id: disabled.ID}, Users: fakeUsers{u: disabled}, ResourceMetadataURL: metadataURL})
	w := postMCP(h)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"account_disabled"`) {
		t.Errorf("disabled: %d %s", w.Code, w.Body.String())
	}

	h = NewHandler(Deps{Tokens: fakeTokens{id: testUser.ID}, Users: fakeUsers{u: testUser}, ResourceMetadataURL: metadataURL})
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(strings.Repeat("x", maxBodyBytes+1)))
	req.Header.Set("Authorization", "Bearer rdk_at_x")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large body: %d", rec.Code)
	}
}

// 最大長(10 万字)の本文を、JSON でいちばん長くなるエスケープ(BMP の外の文字のサロゲートペア。1 文字 12 バイト)で
// 書いた create_task も、本文の上限で 413 にならずに通る。
func TestNewHandler_CreateTaskWithLongestEscapedBody(t *testing.T) {
	f := &fakes{view: sampleView()}
	srv := httptest.NewServer(NewHandler(Deps{
		Tokens: fakeTokens{id: testUser.ID}, Users: fakeUsers{u: testUser}, Tasks: tasksFake{f},
		ResourceMetadataURL: metadataURL,
	}))
	t.Cleanup(srv.Close)
	const runes = 100000
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_task","arguments":{"workspaceId":"` +
		testWS + `","projectId":"` + uuid.NewString() + `","title":"長い本文","body":"` +
		strings.Repeat(`\ud83d\ude00`, runes) + `"}}}`
	req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer rdk_at_x")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	got, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || strings.Contains(string(got), `"isError":true`) {
		t.Fatalf("request of %d bytes: %d %s", len(body), res.StatusCode, got)
	}
	if n := utf8.RuneCountInString(f.gotNew.Body.String()); n != runes {
		t.Errorf("body = %d characters, want %d", n, runes)
	}
}

// 同じホストのリバースプロキシ(ループバックへつなぐ)が公開のホスト名の Host で転送しても通り、旧いプロトコル
// (2025-06-18)のクライアントが initialize を別の要求で送ったあとの tools/list も、stateless で結果を返す。
func TestNewHandler_LoopbackProxyAndLegacyProtocol(t *testing.T) {
	srv := httptest.NewServer(NewHandler(Deps{Tokens: fakeTokens{id: testUser.ID}, Users: fakeUsers{u: testUser}, ResourceMetadataURL: metadataURL}))
	t.Cleanup(srv.Close)
	post := func(t *testing.T, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "mcp-relaydesk.example"
		req.Header.Set("Authorization", "Bearer rdk_at_x")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		var b strings.Builder
		if _, err := io.Copy(&b, res.Body); err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, b.String()
	}
	if code, body := post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`); code != http.StatusOK || !strings.Contains(body, `"protocolVersion":"2025-06-18"`) {
		t.Fatalf("initialize: %d %s", code, body)
	}
	if code, body := post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); code != http.StatusOK || !strings.Contains(body, `"list_workspaces"`) {
		t.Errorf("tools/list: %d %s", code, body)
	}
}

// クライアントが中断した呼び出しは、応答は内部エラーのまま、ERROR では記録しない。中断でないエラーは ERROR で記録する。
func TestToolError_ClientCanceledIsNotLoggedAsError(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name      string
		ctx       context.Context
		err       error
		wantError bool
	}{
		{"client canceled", canceled, fmt.Errorf("find task: %w", context.Canceled), false},
		{"db down", context.Background(), errors.New("connection refused"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
			defer slog.SetDefault(prev)

			if got := toolError(tc.ctx, "get_task", tc.err); got != errInternal {
				t.Errorf("toolError = %v, want %v", got, errInternal)
			}
			if got := strings.Contains(buf.String(), `"level":"ERROR"`); got != tc.wantError {
				t.Errorf("ERROR logged = %t, want %t; log: %s", got, tc.wantError, buf.String())
			}
		})
	}
}
