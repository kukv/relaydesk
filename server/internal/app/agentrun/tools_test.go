package appagentrun_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// fakeTasks は TaskActions のフェイク。err があれば各メソッドがそれを返す。
type fakeTasks struct {
	view     apptask.TaskView
	children []task.Task
	err      error
	readIDs  []task.ID
	patches  []apptask.Patch
}

func (f *fakeTasks) ReadAsAgent(_ context.Context, _ agentrun.Run, id task.ID) (apptask.TaskView, []task.Task, error) {
	f.readIDs = append(f.readIDs, id)
	if f.err != nil {
		return apptask.TaskView{}, nil, f.err
	}
	return f.view, f.children, nil
}

func (f *fakeTasks) UpdateAsAgent(_ context.Context, _ agentrun.Run, id task.ID, p apptask.Patch) (apptask.TaskView, error) {
	if f.err != nil {
		return apptask.TaskView{}, f.err
	}
	f.patches = append(f.patches, p)
	return f.view, nil
}

// fakeComments は CommentActions のフェイク。
type fakeComments struct {
	list   []appcomment.CommentRecord
	err    error
	posted []comment.Body
}

func (f *fakeComments) ListAsAgent(context.Context, agentrun.Run, task.ID) ([]appcomment.CommentRecord, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

func (f *fakeComments) PostAsAgent(_ context.Context, _ agentrun.Run, _ task.ID, b comment.Body) (appcomment.CommentRecord, error) {
	if f.err != nil {
		return appcomment.CommentRecord{}, f.err
	}
	f.posted = append(f.posted, b)
	return appcomment.CommentRecord{}, nil
}

type fakeStatuses status.Set

func (f fakeStatuses) LoadSet(context.Context, access.WorkspaceScope) (status.Set, error) {
	return status.Set(f), nil
}

type fakeScopes struct{}

func (fakeScopes) AgentScope(context.Context, workspace.ID, agent.ID) (access.WorkspaceScope, error) {
	return access.WorkspaceScope{}, nil
}

// fakeNames は渡された map にあるものだけを返す NameResolver のフェイク。
type fakeNames struct {
	people map[principal.Principal]string
	teams  map[team.ID]string
}

func (f fakeNames) Names(_ context.Context, _ workspace.ID, ps []principal.Principal, ts []team.ID) (map[principal.Principal]string, map[team.ID]string, error) {
	people := map[principal.Principal]string{}
	for _, p := range ps {
		if n, ok := f.people[p]; ok {
			people[p] = n
		}
	}
	teams := map[team.ID]string{}
	for _, t := range ts {
		if n, ok := f.teams[t]; ok {
			teams[t] = n
		}
	}
	return people, teams, nil
}

// toolsFixture はツールのテストで使う世界。進行中・未着手のステータス、担当者が人 1 人とチーム 1 つのタスク、
// 子タスク 1 つ、コメント 2 つ(うち 1 つは削除済み)を持つ。
type toolsFixture struct {
	run         agentrun.Run
	tasks       *fakeTasks
	comments    *fakeComments
	tools       *appagentrun.Tools
	todo, doing status.Status
	alice       user.ID
	ghost       user.ID
	devs        team.ID
	bot         agent.ID
}

func newToolsFixture(t *testing.T) *toolsFixture {
	t.Helper()
	f := &toolsFixture{alice: user.ID(uuid.New()), ghost: user.ID(uuid.New()), devs: team.ID(uuid.New()), bot: agent.ID(uuid.New())}
	f.todo = status.Status{ID: status.NewID(), Name: mustStatusName(t, "未着手"), Category: status.CategoryNotStarted}
	f.doing = status.Status{ID: status.NewID(), Name: mustStatusName(t, "進行中"), Category: status.CategoryInProgress}
	f.run = agentrun.Run{ID: agentrun.NewID(), WorkspaceID: workspace.ID(uuid.New()), TaskID: task.NewID(), AgentID: f.bot}

	pk, err := project.NewKey("WEB")
	if err != nil {
		t.Fatal(err)
	}
	body := "<@user:" + uuid.UUID(f.alice).String() + "> と <@user:" + uuid.UUID(f.ghost).String() + "> で <@team:" + uuid.UUID(f.devs).String() + "> に"
	tk := task.Task{
		ID: f.run.TaskID, Number: mustNumber(t, 7), Title: mustTitle(t, "ログインを直す"), Body: mustBody(t, body), StatusID: f.todo.ID,
		Assignees: []task.Assignee{{Kind: task.AssigneeUser, ID: uuid.UUID(f.alice)}, {Kind: task.AssigneeTeam, ID: uuid.UUID(f.devs)}},
	}
	child := task.Task{ID: task.NewID(), Number: mustNumber(t, 8), Title: mustTitle(t, "テストを足す"), StatusID: f.doing.ID}
	f.tasks = &fakeTasks{view: apptask.TaskView{Task: tk, Key: task.NewKey(pk, tk.Number)}, children: []task.Task{child}}

	at := time.Date(2026, 12, 13, 9, 30, 0, 0, time.UTC)
	cbody, err := comment.NewBody("<@agent:" + uuid.UUID(f.bot).String() + "> お願いします")
	if err != nil {
		t.Fatal(err)
	}
	f.comments = &fakeComments{list: []appcomment.CommentRecord{
		{Comment: comment.Comment{ID: comment.NewID(), Author: principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(f.alice)}, Body: cbody}, CreatedAt: at},
		{Comment: comment.Comment{ID: comment.NewID(), Author: principal.Principal{Kind: principal.KindUser, ID: uuid.UUID(f.alice)}, Deleted: true}, CreatedAt: at.Add(time.Minute)},
	}}
	names := fakeNames{
		people: map[principal.Principal]string{
			{Kind: principal.KindUser, ID: uuid.UUID(f.alice)}: "Alice",
			{Kind: principal.KindAgent, ID: uuid.UUID(f.bot)}:  "Bot",
		},
		teams: map[team.ID]string{f.devs: "開発"},
	}
	f.tools = appagentrun.NewTools(appagentrun.ToolsDeps{
		Tasks: f.tasks, Comments: f.comments, Statuses: fakeStatuses{Statuses: []status.Status{f.todo, f.doing}},
		Scopes: fakeScopes{}, Names: names,
	})
	return f
}

func (f *toolsFixture) call(t *testing.T, name, input string) (agentrun.ToolResult, error) {
	t.Helper()
	return f.tools.Run(context.Background(), f.run, appagentrun.ToolCall{ID: "toolu_1", Name: name, Input: json.RawMessage(input)})
}

func mustStatusName(t *testing.T, raw string) status.Name {
	t.Helper()
	n, err := status.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func mustNumber(t *testing.T, n int) task.Number {
	t.Helper()
	v, err := task.NewNumber(n)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func mustTitle(t *testing.T, raw string) task.Title {
	t.Helper()
	v, err := task.NewTitle(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func mustBody(t *testing.T, raw string) task.Body {
	t.Helper()
	v, err := task.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTools_Specs(t *testing.T) {
	specs := newToolsFixture(t).tools.Specs()
	var names []string
	for _, s := range specs {
		names = append(names, s.Name)
		if strings.Contains(s.Name, "delete") {
			t.Errorf("削除の道具がある: %s", s.Name)
		}
		if s.InputSchema["type"] != "object" || s.InputSchema["additionalProperties"] != false {
			t.Errorf("%s のスキーマ: %v", s.Name, s.InputSchema)
		}
		if s.Description == "" {
			t.Errorf("%s に説明が無い", s.Name)
		}
	}
	if want := []string{"read_task", "post_comment", "update_task", "ask_question", "propose_subtasks"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
}

func TestTools_ReadTask(t *testing.T) {
	f := newToolsFixture(t)
	res, err := f.call(t, "read_task", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || res.Summary != "タスクを読んだ" || res.Tool != "read_task" || res.ToolUseID != "toolu_1" || res.RunID != f.run.ID {
		t.Fatalf("result = %+v", res)
	}
	if !slices.Equal(f.tasks.readIDs, []task.ID{f.run.TaskID}) {
		t.Errorf("run のタスクを読んでいない: %v", f.tasks.readIDs)
	}
	var got struct {
		Key       string   `json:"key"`
		Title     string   `json:"title"`
		Body      string   `json:"body"`
		Status    string   `json:"status"`
		Statuses  []string `json:"statuses"`
		Assignees []struct {
			Kind, ID, Name string
		} `json:"assignees"`
		Children []struct {
			Key, Title, Status string
		} `json:"children"`
		Comments []struct {
			Author struct{ Kind, ID, Name string } `json:"author"`
			At     string                          `json:"at"`
			Body   string                          `json:"body"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(res.Content), &got); err != nil {
		t.Fatalf("content が JSON でない: %v\n%s", err, res.Content)
	}
	if got.Key != "WEB-7" || got.Title != "ログインを直す" || got.Status != "未着手" {
		t.Errorf("key/title/status = %q %q %q", got.Key, got.Title, got.Status)
	}
	if want := "@Alice と @(不明) で @開発 に"; got.Body != want {
		t.Errorf("body = %q, want %q", got.Body, want)
	}
	if !slices.Equal(got.Statuses, []string{"未着手", "進行中"}) {
		t.Errorf("statuses = %v", got.Statuses)
	}
	if len(got.Assignees) != 2 ||
		got.Assignees[0].Kind != "user" || got.Assignees[0].ID != uuid.UUID(f.alice).String() || got.Assignees[0].Name != "Alice" ||
		got.Assignees[1].Kind != "team" || got.Assignees[1].ID != uuid.UUID(f.devs).String() || got.Assignees[1].Name != "開発" {
		t.Errorf("assignees = %+v", got.Assignees)
	}
	if len(got.Children) != 1 || got.Children[0].Key != "WEB-8" || got.Children[0].Title != "テストを足す" || got.Children[0].Status != "進行中" {
		t.Errorf("children = %+v", got.Children)
	}
	if len(got.Comments) != 1 {
		t.Fatalf("削除済みを除いたコメントは 1 つ: %+v", got.Comments)
	}
	c := got.Comments[0]
	if c.Author.Kind != "user" || c.Author.Name != "Alice" || c.At != "2026-12-13T09:30:00Z" || c.Body != "@Bot お願いします" {
		t.Errorf("comment = %+v", c)
	}
}

func TestTools_ReadTask_UnknownNames(t *testing.T) {
	f := newToolsFixture(t)
	f.tasks.view.Task.Assignees = []task.Assignee{{Kind: task.AssigneeUser, ID: uuid.UUID(f.ghost)}}
	f.comments.list = nil
	res, err := f.call(t, "read_task", ``)
	if err != nil || res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if !strings.Contains(res.Content, `"name":"(不明)"`) || !strings.Contains(res.Content, `"comments":[]`) {
		t.Errorf("content = %s", res.Content)
	}
}

func TestTools_UpdateTask(t *testing.T) {
	f := newToolsFixture(t)
	bob := uuid.New()
	in := fmt.Sprintf(`{"status":"進行中","addAssignees":[{"kind":"agent","id":%q},{"kind":"user","id":%q}],"removeAssignees":[{"kind":"team","id":%q}]}`,
		uuid.UUID(f.bot).String(), bob.String(), uuid.UUID(f.devs).String())
	res, err := f.call(t, "update_task", in)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || res.Summary != "タスクを変えた(ステータス、担当者)" {
		t.Fatalf("result = %+v", res)
	}
	if len(f.tasks.patches) != 1 {
		t.Fatalf("patches = %v", f.tasks.patches)
	}
	p := f.tasks.patches[0]
	if !p.SetStatus || p.Status != f.doing.ID || p.SetTitle || p.SetBody {
		t.Errorf("patch = %+v", p)
	}
	want := []task.Assignee{
		{Kind: task.AssigneeUser, ID: uuid.UUID(f.alice)},
		{Kind: task.AssigneeAgent, ID: uuid.UUID(f.bot)},
		{Kind: task.AssigneeUser, ID: bob},
	}
	if !p.SetAssignees || !slices.Equal(p.Assignees, want) {
		t.Errorf("assignees = %v, want %v", p.Assignees, want)
	}
}

func TestTools_UpdateTask_TitleAndBody(t *testing.T) {
	f := newToolsFixture(t)
	res, err := f.call(t, "update_task", `{"title":"新しい題","body":""}`)
	if err != nil || res.IsError || res.Summary != "タスクを変えた(タイトル、本文)" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	p := f.tasks.patches[0]
	if !p.SetTitle || p.Title.String() != "新しい題" || !p.SetBody || p.Body.String() != "" || p.SetAssignees || p.SetStatus {
		t.Errorf("patch = %+v", p)
	}
	if len(f.tasks.readIDs) != 0 {
		t.Errorf("担当者を変えないなら読まない: %v", f.tasks.readIDs)
	}
}

func TestTools_UpdateTask_Errors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"知らないステータス", `{"status":"完了"}`},
		{"担当者の種類が不正", `{"addAssignees":[{"kind":"robot","id":"` + uuid.NewString() + `"}]}`},
		{"担当者の ID が不正", `{"addAssignees":[{"kind":"user","id":"x"}]}`},
		{"空のタイトル", `{"title":"  "}`},
		{"変える項目が無い", `{}`},
		{"タスクの ID を渡す", `{"taskId":"` + uuid.NewString() + `","title":"a"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newToolsFixture(t)
			res, err := f.call(t, "update_task", tt.input)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if !res.IsError || !strings.HasPrefix(res.Summary, "update_task が失敗: ") || res.Content == "" {
				t.Errorf("res = %+v", res)
			}
			if len(f.tasks.patches) != 0 {
				t.Errorf("変えてしまった: %v", f.tasks.patches)
			}
		})
	}
}

func TestTools_UpdateTask_DomainError(t *testing.T) {
	f := newToolsFixture(t)
	f.tasks.err = fmt.Errorf("%w: status is not allowed", domain.ErrForbidden)
	res, err := f.call(t, "update_task", `{"title":"a"}`)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "status is not allowed") {
		t.Errorf("res = %+v", res)
	}
}

func TestTools_PostComment(t *testing.T) {
	f := newToolsFixture(t)
	res, err := f.call(t, "post_comment", `{"body":"直しました"}`)
	if err != nil || res.IsError || res.Summary != "コメントを書いた" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.comments.posted) != 1 || f.comments.posted[0].String() != "直しました" {
		t.Errorf("posted = %v", f.comments.posted)
	}

	for _, in := range []string{`{"body":"   "}`, `{}`} {
		res, err = f.call(t, "post_comment", in)
		if err != nil || !res.IsError {
			t.Errorf("%s: res = %+v, err = %v", in, res, err)
		}
	}
	if len(f.comments.posted) != 1 {
		t.Errorf("空の本文を書いた: %v", f.comments.posted)
	}
}

func TestTools_TaskUnavailable(t *testing.T) {
	inputs := map[string]string{"read_task": `{}`, "post_comment": `{"body":"a"}`, "update_task": `{"title":"a"}`}
	for name, in := range inputs {
		t.Run(name, func(t *testing.T) {
			f := newToolsFixture(t)
			f.tasks.err = fmt.Errorf("%w: task", domain.ErrNotFound)
			f.comments.err = fmt.Errorf("%w: task", domain.ErrNotFound)
			_, err := f.call(t, name, in)
			if !errors.Is(err, appagentrun.ErrTaskUnavailable) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestTools_InternalErrorIsReturned(t *testing.T) {
	f := newToolsFixture(t)
	boom := errors.New("connection reset")
	f.comments.err = boom
	res, err := f.call(t, "post_comment", `{"body":"a"}`)
	if !errors.Is(err, boom) {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

func TestTools_UnknownAndBadInput(t *testing.T) {
	f := newToolsFixture(t)
	for _, c := range []struct{ name, input string }{
		{"delete_task", `{}`},
		{"post_comment", `{"body":`},
		{"post_comment", `{"body":1}`},
		{"read_task", `{"taskId":"x"}`},
	} {
		res, err := f.call(t, c.name, c.input)
		if err != nil || !res.IsError || !strings.HasPrefix(res.Summary, c.name+" が失敗: ") {
			t.Errorf("%s %s: res = %+v, err = %v", c.name, c.input, res, err)
		}
	}
}

func TestTools_SummaryIsShort(t *testing.T) {
	f := newToolsFixture(t)
	res, err := f.call(t, strings.Repeat("x", 500), `{}`)
	if err != nil || !res.IsError {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if n := len([]rune(res.Summary)); n > 200 {
		t.Errorf("summary は 200 文字まで: %d", n)
	}
}

func TestSystemPrompt(t *testing.T) {
	dn, err := user.NewDisplayName("レビュー係")
	if err != nil {
		t.Fatal(err)
	}
	a := agent.Agent{Name: "reviewer", DisplayName: dn}
	p := appagentrun.SystemPrompt(a, agentrun.Run{Mode: agentrun.ModeEdit}, false)
	if strings.Contains(p, "## 役割") {
		t.Errorf("指示文が空なのに役割の節がある:\n%s", p)
	}
	for _, s := range []string{"@レビュー係", "reviewer", "read_task", "削除"} {
		if !strings.Contains(p, s) {
			t.Errorf("%q が無い:\n%s", s, p)
		}
	}
	if p != appagentrun.SystemPrompt(a, agentrun.Run{Mode: agentrun.ModeEdit}, false) {
		t.Error("同じエージェントで文が変わる")
	}
	// 作業場所が無ければコードの道具は無いので、道具の名前を書かず、要るものをコメントに書かせる。
	for _, s := range []string{"push_branch", "create_pull_request", "clone_repository"} {
		if strings.Contains(p, s) {
			t.Errorf("コードの道具が無いのに %q がある:\n%s", s, p)
		}
	}
	if !strings.Contains(p, "道具はありません") {
		t.Errorf("コードの道具が無いことを書いていない:\n%s", p)
	}
	a.Instructions = "コードレビューをする"
	for _, codeTools := range []bool{false, true} {
		p = appagentrun.SystemPrompt(a, agentrun.Run{Mode: agentrun.ModeEdit}, codeTools)
		if !strings.HasSuffix(p, "## 役割\n\nコードレビューをする") {
			t.Errorf("役割の節(codeTools=%v):\n%s", codeTools, p)
		}
	}
}

func TestSystemPrompt_MentionsCodeTools(t *testing.T) {
	dn, err := user.NewDisplayName("レビュー係")
	if err != nil {
		t.Fatal(err)
	}
	a := agent.Agent{Name: "reviewer", DisplayName: dn}
	p := appagentrun.SystemPrompt(a, agentrun.Run{Mode: agentrun.ModeEdit}, true)
	for _, s := range []string{
		"@レビュー係", "read_task", "削除",
		"list_repositories", "clone_repository", "git commit", "push_branch", "create_pull_request",
		"refs/remotes/origin/", ".github/workflows/", "force push", "Docker", "CI", "別の組織",
	} {
		if !strings.Contains(p, s) {
			t.Errorf("%q が無い:\n%s", s, p)
		}
	}
	if strings.Contains(p, "道具はありません") {
		t.Errorf("コードの道具があるのに無いと書いている:\n%s", p)
	}
	if p != appagentrun.SystemPrompt(a, agentrun.Run{Mode: agentrun.ModeEdit}, true) {
		t.Error("同じエージェントで文が変わる")
	}
	if p == appagentrun.SystemPrompt(a, agentrun.Run{Mode: agentrun.ModeEdit}, false) {
		t.Error("コードの道具の有無で文が変わらない")
	}
}

// 作業場所のある Edit の指示文は、紐づいた PR を直す手順(読む・checkout・ジョブのログ)と、push した後に wait_for_ci で
// CI を待つことを書く。Explore の指示文は、紐づいた PR を読めることだけを書き、CI を待つ道具には触れない。
func TestSystemPrompt_PullRequestAndCI(t *testing.T) {
	dn, err := user.NewDisplayName("レビュー係")
	if err != nil {
		t.Fatal(err)
	}
	a := agent.Agent{Name: "reviewer", DisplayName: dn}
	edit := appagentrun.SystemPrompt(a, agentrun.Run{Mode: agentrun.ModeEdit}, true)
	for _, s := range []string{"wait_for_ci", "checkout_pull_request", "read_job_log", "3 回まで", "フォーク"} {
		if !strings.Contains(edit, s) {
			t.Errorf("edit に %q が無い:\n%s", s, edit)
		}
	}
	explore := appagentrun.SystemPrompt(a, agentrun.Run{Mode: agentrun.ModeExplore}, true)
	if strings.Contains(explore, "wait_for_ci") {
		t.Errorf("explore に wait_for_ci がある:\n%s", explore)
	}
	for _, s := range []string{"list_pull_requests", "read_pull_request", "read_job_log"} {
		if !strings.Contains(explore, s) {
			t.Errorf("explore に %q が無い:\n%s", s, explore)
		}
	}
}

func TestPromptText(t *testing.T) {
	alice := uuid.New()
	people := map[principal.Principal]string{{Kind: principal.KindUser, ID: alice}: "Alice"}
	body := "<@user:" + alice.String() + "> と <@team:" + uuid.NewString() + "> の件"

	got := appagentrun.PromptText(agentrun.Input{Seq: 0, Source: agentrun.SourceComment, Body: body}, "Alice", "WEB-7", people, nil)
	want := "Alice(依頼者)がタスク WEB-7 のコメントであなたをメンションしました。\n\n---\n@Alice と @(不明) の件\n---"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	got = appagentrun.PromptText(agentrun.Input{Seq: 0, Source: agentrun.SourceTaskBody, Body: "x"}, "Alice", "WEB-7", nil, nil)
	if !strings.HasPrefix(got, "Alice(依頼者)がタスク WEB-7 の本文であなたをメンションしました。") {
		t.Errorf("got %q", got)
	}
	got = appagentrun.PromptText(agentrun.Input{Seq: 1, Source: agentrun.SourceComment, Body: "追加"}, "Bob", "WEB-7", nil, nil)
	if want := "Bobから追加の依頼が届きました。\n\n---\n追加\n---"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Explore の run には、子タスクへの分け方の提案と、作業場所の書く道具(ファイルの書き換え・push・PR の作成・CI 待ち)だけを渡さない。タスクの道具と、作業場所の
// 調べる道具(clone・コマンド・読む)と、紐づいた PR を読む道具は渡す。Edit の run には submit_review(レビューの run だけに
// 渡す)のほかを全部渡す。PR を読む道具は create_pull_request の後に、CI 待ちと submit_review は最後に並ぶ。
func TestToolsForRealSpecs(t *testing.T) {
	specs := appagentrun.NewTools(appagentrun.ToolsDeps{Sandbox: &fakeSandbox{}}).Specs()
	names := func(ss []appagentrun.ToolSpec) []string {
		out := []string{}
		for _, s := range ss {
			out = append(out, s.Name)
		}
		return out
	}
	all := []string{
		"read_task", "post_comment", "update_task", "ask_question", "propose_subtasks",
		"list_repositories", "clone_repository", "run_command", "read_file", "write_file", "replace_in_file", "list_files",
		"push_branch", "create_pull_request", "list_pull_requests", "read_pull_request", "read_job_log", "checkout_pull_request",
		"wait_for_ci", "submit_review",
	}
	got := names(specs)
	if !slices.Equal(got, all) {
		t.Fatalf("specs = %v, want %v", got, all)
	}
	if edit, want := names(appagentrun.ToolsFor(agentrun.Run{Mode: agentrun.ModeEdit}, specs)), all[:len(all)-1]; !slices.Equal(edit, want) {
		t.Errorf("edit = %v, want %v", edit, want)
	}
	explore := []string{
		"read_task", "post_comment", "update_task", "ask_question",
		"list_repositories", "clone_repository", "run_command", "read_file", "list_files",
		"list_pull_requests", "read_pull_request", "read_job_log", "checkout_pull_request",
	}
	if got := names(appagentrun.ToolsFor(agentrun.Run{Mode: agentrun.ModeExplore}, specs)); !slices.Equal(got, explore) {
		t.Errorf("explore = %v, want %v", got, explore)
	}
}

// 自動化の run には、確認待ちになる道具(ask_question・propose_subtasks)を渡さない。ほかは Edit の run と同じ。
func TestToolsFor_AutomatedHasNoQuestion(t *testing.T) {
	specs := appagentrun.NewTools(appagentrun.ToolsDeps{Sandbox: &fakeSandbox{}}).Specs()
	automated := toolNames(appagentrun.ToolsFor(agentrun.Run{Mode: agentrun.ModeEdit, Automated: true}, specs))
	var want []string
	for _, n := range toolNames(appagentrun.ToolsFor(agentrun.Run{Mode: agentrun.ModeEdit}, specs)) {
		if n != "ask_question" && n != "propose_subtasks" {
			want = append(want, n)
		}
	}
	if !slices.Equal(automated, want) {
		t.Errorf("automated = %v, want %v", automated, want)
	}
}

func TestToolsForExploreDropsEditOnly(t *testing.T) {
	specs := []appagentrun.ToolSpec{{Name: "a"}, {Name: "b", EditOnly: true}}
	names := func(ss []appagentrun.ToolSpec) []string {
		out := []string{}
		for _, s := range ss {
			out = append(out, s.Name)
		}
		return out
	}
	if got, want := names(appagentrun.ToolsFor(agentrun.Run{Mode: agentrun.ModeExplore}, specs)), []string{"a"}; !slices.Equal(got, want) {
		t.Errorf("explore = %v, want %v", got, want)
	}
	if got, want := names(appagentrun.ToolsFor(agentrun.Run{Mode: agentrun.ModeEdit}, specs)), []string{"a", "b"}; !slices.Equal(got, want) {
		t.Errorf("edit = %v, want %v", got, want)
	}
}

// ask_question は、正しい入力なら返事を待つ要求(選択肢は前後の空白を除く)を返し、使えない入力なら is_error の結果にする。
func TestAskQuestion_Request(t *testing.T) {
	f := newToolsFixture(t)
	for _, tt := range []struct {
		name, input string
		options     []string
	}{
		{"選択肢あり", `{"question":"どちらにしますか?","options":[" 空にする ","断る"]}`, []string{"空にする", "断る"}},
		{"選択肢なし", `{"question":"どちらにしますか?"}`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.call(t, "ask_question", tt.input)
			var req *appagentrun.ReplyWaitRequest
			if !errors.As(err, &req) {
				t.Fatalf("err = %v, want *ReplyWaitRequest", err)
			}
			if req.Question != "どちらにしますか?" || !slices.Equal(req.Options, tt.options) {
				t.Errorf("request = %+v", req)
			}
		})
	}
	mentionOption, _ := json.Marshal(map[string]any{"question": "q", "options": []string{"a", "<@agent:" + uuid.UUID(f.bot).String() + ">"}})
	for name, input := range map[string]string{
		"question が無い":   `{"options":["a","b"]}`,
		"question が空白だけ": `{"question":" \n "}`,
		"選択肢が 1 個":       `{"question":"q","options":["a"]}`,
		"選択肢にメンション":      string(mentionOption),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := f.call(t, "ask_question", input)
			if err != nil || !res.IsError {
				t.Errorf("res = %+v, err = %v, want an error result", res, err)
			}
		})
	}
	if f.tools.External("ask_question") {
		t.Error("ask_question が時間のかかる道具になっている")
	}
}

// propose_subtasks は、正しい入力なら説明と番号付きの子タスクを本文にした要求を返し、使えない入力なら is_error の結果にする。
func TestProposeSubtasks_Request(t *testing.T) {
	f := newToolsFixture(t)
	sub := func(title string, after ...int) map[string]any {
		return map[string]any{"title": title, "body": title + "の本文", "after": after}
	}
	input := func(reason string, subs ...map[string]any) string {
		b, err := json.Marshal(map[string]any{"reason": reason, "subtasks": subs})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	_, err := f.call(t, "propose_subtasks", input("分けます。", sub("A"), sub("B", 1), sub("C", 2, 1)))
	var req *appagentrun.ReplyWaitRequest
	if !errors.As(err, &req) {
		t.Fatalf("err = %v, want *ReplyWaitRequest", err)
	}
	if want := "分けます。\n\n1. A\n2. B(1 の後)\n3. C(1、2 の後)"; req.Question != want {
		t.Errorf("question = %q, want %q", req.Question, want)
	}
	if len(req.Options) != 0 || len(req.Subtasks) != 3 || req.Subtasks[2].Title.String() != "C" ||
		req.Subtasks[2].Body.String() != "Cの本文" || !slices.Equal(req.Subtasks[2].After, []int{1, 2}) {
		t.Errorf("request = %+v", req)
	}
	for name, in := range map[string]string{
		"reason が無い":    `{"subtasks":[{"title":"A","body":"a"},{"title":"B","body":"b"}]}`,
		"reason が空白だけ":  input(" \n ", sub("A"), sub("B")),
		"reason にメンション": input("<@user:"+uuid.UUID(f.alice).String()+"> 分けます", sub("A"), sub("B")),
		"子タスクが 1 個":     input("分けます", sub("A")),
		"after が自分の番号":  input("分けます", sub("A"), sub("B", 2)),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := f.call(t, "propose_subtasks", in)
			if err != nil || !res.IsError || strings.Contains(res.Content, "知らない道具") {
				t.Errorf("res = %+v, err = %v, want an error result", res, err)
			}
		})
	}
	if f.tools.External("propose_subtasks") {
		t.Error("propose_subtasks が時間のかかる道具になっている")
	}
}
