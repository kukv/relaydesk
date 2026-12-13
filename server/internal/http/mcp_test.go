package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appoauth "github.com/kukv/relaydesk/server/internal/app/oauth"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/mcpapi"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

// mcpEnv は taskEnv の DB と Service に、OAuth と MCP の口を足したルータを httptest のサーバで動かす。
type mcpEnv struct {
	taskEnv
	mcpRouter http.Handler
	srv       *httptest.Server
	oauth     *appoauth.Service
}

func newMCPEnv(t *testing.T) mcpEnv {
	t.Helper()
	return newMCPEnvWith(t, func(*mcpapi.Deps) {})
}

// newMCPEnvWith は MCP の口の依存を edit で差し替えてから組む。
func newMCPEnvWith(t *testing.T, edit func(*mcpapi.Deps)) mcpEnv {
	t.Helper()
	e := mcpEnv{taskEnv: newTaskEnv(t)}
	e.oauth = appoauth.NewService(db.NewOAuthRepository(e.gdb), db.NewUserRepository(e.gdb), e.tx, MCPResource(oauthPublicURL), time.Now, rand.Reader)
	d := e.deps
	md := mcpapi.Deps{
		Tokens: e.oauth, Users: e.users, Workspaces: d.Workspaces, Projects: d.Projects, Statuses: d.Statuses,
		Labels: d.Labels, Tasks: d.Tasks, Comments: d.Comments, Search: d.Search, PullRequests: d.GitHub,
		ResourceMetadataURL: ProtectedResourceMetadataURL(oauthPublicURL),
	}
	edit(&md)
	e.mcpRouter = NewRouter(RouterDeps{
		API:   NewHandler(d),
		Auth:  Authenticate(tokenVerifier{}, e.users),
		OAuth: NewOAuthEndpoints(e.oauth, oauthPublicURL, time.Now),
		MCP:   mcpapi.NewHandler(md),
		SPA:   testSPA,
	})
	e.srv = httptest.NewServer(e.mcpRouter)
	t.Cleanup(e.srv.Close)
	return e
}

// issueToken は actor として OAuth の登録・承認・交換を Service で通し、アクセストークンを返す。
func (e mcpEnv) issueToken(t *testing.T, actor user.ID) string {
	t.Helper()
	ctx := context.Background()
	c, err := e.oauth.RegisterClient(ctx, "Claude Code", []string{"http://127.0.0.1/callback"})
	if err != nil {
		t.Fatal(err)
	}
	reqID, err := e.oauth.StartAuthorization(ctx, oauth.AuthorizeParams{
		ClientID: c.ID.String(), RedirectURI: oauthRedirect, ResponseType: "code", CodeChallenge: pkceChallenge,
		CodeChallengeMethod: "S256", State: "st", Resource: MCPResource(oauthPublicURL),
	})
	if err != nil {
		t.Fatal(err)
	}
	to, err := e.oauth.Approve(ctx, actor, reqID)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(to)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := e.oauth.ExchangeCode(ctx, c.ID.String(), u.Query().Get("code"), pkceVerifier, oauthRedirect)
	if err != nil {
		t.Fatal(err)
	}
	return pair.AccessToken
}

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// connect は token で MCP のクライアントを繋ぐ。
func (e mcpEnv) connect(t *testing.T, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: e.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{token}}, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// call は道具を呼び、結果を返す。プロトコルのエラーは失敗にする。
func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

// callOK は道具を呼び、isError でないことを確かめて structuredContent を out に読む。text の内容も同じ JSON であること。
func callOK(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, out any) {
	t.Helper()
	res := call(t, cs, name, args)
	if res.IsError {
		t.Fatalf("%s: isError %s", name, resultText(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s: %s: %v", name, raw, err)
	}
	if !json.Valid([]byte(resultText(res))) {
		t.Errorf("%s: text is not JSON: %s", name, resultText(res))
	}
}

// callErr は道具を呼び、isError の結果の本文を返す。
func callErr(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res := call(t, cs, name, args)
	if !res.IsError {
		t.Fatalf("%s: want isError, got %v", name, res.StructuredContent)
	}
	return resultText(res)
}

func resultText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// postInitialize は MCP の initialize を token で生の HTTP として送る。
func (e mcpEnv) postInitialize(t *testing.T, token string) *http.Response {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	req, err := http.NewRequest(http.MethodPost, e.srv.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

func TestMCP_Auth(t *testing.T) {
	e := newMCPEnv(t)

	t.Run("トークンが無ければ 401 と resource_metadata", func(t *testing.T) {
		res := e.postInitialize(t, "")
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d", res.StatusCode)
		}
		want := `Bearer resource_metadata="` + oauthPublicURL + `/.well-known/oauth-protected-resource"`
		if got := res.Header.Get("WWW-Authenticate"); got != want {
			t.Errorf("WWW-Authenticate = %q, want %q", got, want)
		}
	})

	t.Run("知らないトークンは 401", func(t *testing.T) {
		if res := e.postInitialize(t, "rdk_at_unknown"); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d", res.StatusCode)
		}
	})

	t.Run("有効なトークンは通る", func(t *testing.T) {
		if res := e.postInitialize(t, e.issueToken(t, e.owner.ID)); res.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", res.StatusCode)
		}
	})

	t.Run("切断した接続のトークンは 401", func(t *testing.T) {
		token := e.issueToken(t, e.viewer.ID)
		conns, err := e.oauth.ListConnections(context.Background(), e.viewer.ID)
		if err != nil || len(conns) != 1 {
			t.Fatalf("connections = %v, %v", conns, err)
		}
		if err := e.oauth.Disconnect(context.Background(), e.viewer.ID, conns[0].ID); err != nil {
			t.Fatal(err)
		}
		if res := e.postInitialize(t, token); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d", res.StatusCode)
		}
	})

	t.Run("無効の利用者は 403 account_disabled", func(t *testing.T) {
		// taskEnv の利用者の Service は無効化のフックを持たないので、無効にした後もトークンが残る(フックで接続を
		// 切りそこねた場合や、無効化と同時のリクエストに当たる)。
		dora := verifiedUser(t, db.NewUserRepository(e.gdb), "dora", "dora@example.com")
		token := e.issueToken(t, dora.ID)
		email, _ := user.NewEmail("dora@example.com")
		if _, err := e.users.DisableUser(context.Background(), e.adminB.ID, email); err != nil {
			t.Fatal(err)
		}
		res := e.postInitialize(t, token)
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d", res.StatusCode)
		}
		var body struct{ Code string }
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil || body.Code != "account_disabled" {
			t.Errorf("body code = %q, %v", body.Code, err)
		}
	})
}

func TestMCP_ToolsList(t *testing.T) {
	e := newMCPEnv(t)
	cs := e.connect(t, e.issueToken(t, e.owner.ID))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Description == "" {
			t.Errorf("%s: description is empty", tool.Name)
		}
	}
	slices.Sort(names)
	want := []string{
		"add_comment", "create_task", "get_project_context", "get_task", "get_workspace_catalog", "list_my_tasks",
		"list_projects", "list_workspaces", "search_tasks", "update_task",
	}
	if !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

type mcpTask struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	StatusID  string `json:"statusId"`
	DueDate   string `json:"dueDate"`
	LabelIDs  []string
	Assignees []struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	} `json:"assignees"`
}

type mcpCatalog struct {
	Statuses []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Category string `json:"category"`
	} `json:"statuses"`
	Labels  []struct{ ID string } `json:"labels"`
	Members []struct {
		Kind        string `json:"kind"`
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
	} `json:"members"`
}

// 見られるプロジェクトのタスクは読め、見られない(非公開で参加していない)プロジェクトのタスクは REST と同じく
// 見つからない扱いの道具のエラーになる。
func TestMCP_GetTask(t *testing.T) {
	e := newMCPEnv(t)
	ws := uuid.UUID(e.wsA).String()

	owner := e.connect(t, e.issueToken(t, e.owner.ID))
	var got struct {
		Task         mcpTask           `json:"task"`
		Comments     []json.RawMessage `json:"comments"`
		Relations    []json.RawMessage `json:"relations"`
		PullRequests []json.RawMessage `json:"pullRequests"`
	}
	callOK(t, owner, "get_task", map[string]any{"workspaceId": ws, "key": "PRIV-1"}, &got)
	if got.Task.Title != "非公開のタスク" || got.Task.ID != e.privTask.ID.String() {
		t.Errorf("task = %+v", got.Task)
	}
	if got.Comments == nil || got.Relations == nil || got.PullRequests == nil {
		t.Errorf("lists must be non-null: %+v", got)
	}

	member := e.connect(t, e.issueToken(t, e.memberNP.ID))
	if msg := callErr(t, member, "get_task", map[string]any{"workspaceId": ws, "key": "PRIV-1"}); msg != "not found" {
		t.Errorf("hidden task: %q", msg)
	}
	// 別のワークスペース(メンバーでない)も見つからない。
	if msg := callErr(t, owner, "get_task", map[string]any{"workspaceId": uuid.UUID(e.wsB).String(), "key": "PUBB-1"}); msg != "not found" {
		t.Errorf("other workspace: %q", msg)
	}
	// キーの形式不正は検証エラー(REST と同じ言い分)。
	if msg := callErr(t, owner, "get_task", map[string]any{"workspaceId": ws, "key": "nokey"}); !strings.HasPrefix(msg, "validation") {
		t.Errorf("malformed key: %q", msg)
	}
	if msg := callErr(t, owner, "get_task", map[string]any{"workspaceId": "not-a-uuid", "key": "PUB-1"}); !strings.HasPrefix(msg, "validation") {
		t.Errorf("malformed workspaceId: %q", msg)
	}
}

type mcpActivity struct {
	Kind  string `json:"kind"`
	Actor struct {
		Kind      string `json:"kind"`
		Principal *struct {
			ID string `json:"id"`
		} `json:"principal"`
	} `json:"actor"`
}

// update_task でステータスを変えると REST で読んだタスクにも反映され、履歴の行為者は本人。省いた項目は変わらない。
func TestMCP_UpdateTask(t *testing.T) {
	e := newMCPEnv(t)
	ws := uuid.UUID(e.wsA).String()
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))

	var cat mcpCatalog
	callOK(t, cs, "get_workspace_catalog", map[string]any{"workspaceId": ws}, &cat)
	var next string
	for _, s := range cat.Statuses {
		if s.Category == "in_progress" {
			next = s.ID
		}
	}
	if next == "" || len(cat.Members) == 0 {
		t.Fatalf("catalog = %+v", cat)
	}

	var updated mcpTask
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-1", "statusId": next, "dueDate": "2027-01-31"}, &updated)
	if updated.StatusID != next || updated.Title != "公開のタスク" || updated.DueDate != "2027-01-31" {
		t.Errorf("updated = %+v", updated)
	}

	w := request(e.mcpRouter, http.MethodGet, byKeyPath(e.wsA, "PUB-1"), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "get by key")
	if v := decodeTask(t, w); v.StatusID != next || v.Title != "公開のタスク" {
		t.Errorf("REST task = %+v", v)
	}
	w = request(e.mcpRouter, http.MethodGet, taskPath(e.wsA, e.pubTask.ID)+"/activities", "memberNP", "")
	mustStatus(t, w, http.StatusOK, "activities")
	var acts []mcpActivity
	if err := json.Unmarshal(w.Body.Bytes(), &acts); err != nil {
		t.Fatal(err)
	}
	var byMember bool
	for _, a := range acts {
		if a.Kind == "updated" && a.Actor.Kind == "user" && a.Actor.Principal != nil && a.Actor.Principal.ID == e.memberNP.ID.String() {
			byMember = true
		}
	}
	if !byMember {
		t.Errorf("activities = %s", w.Body.String())
	}

	// dueDate を空文字にすると期限を外す。
	var cleared mcpTask
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-1", "dueDate": ""}, &cleared)
	if cleared.DueDate != "" || cleared.StatusID != next {
		t.Errorf("cleared = %+v", cleared)
	}

	// 見られないプロジェクトのタスクは書けない(見つからない)。Viewer は権限が無い。
	if msg := callErr(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PRIV-1", "title": "x"}); msg != "not found" {
		t.Errorf("hidden task: %q", msg)
	}
	viewer := e.connect(t, e.issueToken(t, e.viewer.ID))
	if msg := callErr(t, viewer, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-1", "title": "x"}); msg != "forbidden" {
		t.Errorf("viewer: %q", msg)
	}
}

func TestMCP_CreateTaskAndComment(t *testing.T) {
	e := newMCPEnv(t)
	ws := uuid.UUID(e.wsA).String()
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))

	var created mcpTask
	callOK(t, cs, "create_task", map[string]any{
		"workspaceId": ws, "projectId": e.pub.ID.String(), "title": "MCP から", "body": "本文",
		"assignees": []map[string]any{{"kind": "user", "id": e.memberNP.ID.String()}},
	}, &created)
	if created.Key != "PUB-2" || created.Body != "本文" || len(created.Assignees) != 1 {
		t.Errorf("created = %+v", created)
	}
	// 担当者は省略すると変えず、空の配列で全員外す。
	var kept, emptied mcpTask
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-2", "title": "改題"}, &kept)
	if kept.Title != "改題" || len(kept.Assignees) != 1 {
		t.Errorf("kept = %+v", kept)
	}
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-2", "assignees": []any{}}, &emptied)
	if len(emptied.Assignees) != 0 || emptied.Title != "改題" {
		t.Errorf("emptied = %+v", emptied)
	}
	if msg := callErr(t, cs, "create_task", map[string]any{"workspaceId": ws, "projectId": e.pub.ID.String(), "title": ""}); !strings.HasPrefix(msg, "validation") {
		t.Errorf("empty title: %q", msg)
	}
	if msg := callErr(t, cs, "create_task", map[string]any{"workspaceId": ws, "projectId": e.priv.ID.String(), "title": "x"}); msg != "not found" {
		t.Errorf("hidden project: %q", msg)
	}

	var c struct {
		Body   string `json:"body"`
		Author struct {
			ID string `json:"id"`
		} `json:"author"`
	}
	callOK(t, cs, "add_comment", map[string]any{"workspaceId": ws, "key": "PUB-1", "body": "MCP のコメント"}, &c)
	if c.Body != "MCP のコメント" || c.Author.ID != e.memberNP.ID.String() {
		t.Errorf("comment = %+v", c)
	}
	w := request(e.mcpRouter, http.MethodGet, taskPath(e.wsA, e.pubTask.ID)+"/comments", "memberNP", "")
	mustStatus(t, w, http.StatusOK, "comments")
	if !strings.Contains(w.Body.String(), "MCP のコメント") {
		t.Errorf("REST comments = %s", w.Body.String())
	}
	if msg := callErr(t, cs, "add_comment", map[string]any{"workspaceId": ws, "key": "PRIV-1", "body": "x"}); msg != "not found" {
		t.Errorf("hidden task: %q", msg)
	}
}

// 読む道具は、見られるものだけを返す。
func TestMCP_ReadTools(t *testing.T) {
	e := newMCPEnv(t)
	ws := uuid.UUID(e.wsA).String()
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))

	var wss struct {
		Workspaces []struct{ ID string } `json:"workspaces"`
	}
	callOK(t, cs, "list_workspaces", nil, &wss)
	if len(wss.Workspaces) != 2 {
		t.Errorf("workspaces = %+v", wss)
	}

	var ps struct {
		Projects []struct{ Key string } `json:"projects"`
	}
	callOK(t, cs, "list_projects", map[string]any{"workspaceId": ws}, &ps)
	if len(ps.Projects) != 1 || ps.Projects[0].Key != "PUB" {
		t.Errorf("projects = %+v", ps)
	}

	var mine struct {
		Tasks []mcpTask `json:"tasks"`
	}
	callOK(t, cs, "list_my_tasks", map[string]any{"workspaceId": ws}, &mine)
	if mine.Tasks == nil {
		t.Errorf("my tasks must be non-null")
	}

	var hits struct {
		Tasks []struct{ Key string } `json:"tasks"`
	}
	callOK(t, cs, "search_tasks", map[string]any{"workspaceId": ws, "query": "タスク"}, &hits)
	if len(hits.Tasks) != 1 || hits.Tasks[0].Key != "PUB-1" {
		t.Errorf("search = %+v", hits)
	}

	var pc struct {
		Context string `json:"context"`
	}
	callOK(t, cs, "get_project_context", map[string]any{"workspaceId": ws, "projectId": e.pub.ID.String()}, &pc)
	if msg := callErr(t, cs, "get_project_context", map[string]any{"workspaceId": ws, "projectId": e.priv.ID.String()}); msg != "not found" {
		t.Errorf("hidden project context: %q", msg)
	}
}

// disabledGitHub は GitHub 連携が無効のときの PR の読み取り(ErrNotFound)。
type disabledGitHub struct{}

func (disabledGitHub) TaskPullRequests(context.Context, user.ID, workspace.ID, task.ID) ([]appgithub.PullRequestView, error) {
	return nil, fmt.Errorf("%w: github app integration is disabled", domain.ErrNotFound)
}

// GitHub 連携が無効でも get_task は読め、PR は空の一覧になる。
func TestMCP_GetTask_GitHubDisabled(t *testing.T) {
	e := newMCPEnvWith(t, func(d *mcpapi.Deps) { d.PullRequests = disabledGitHub{} })
	cs := e.connect(t, e.issueToken(t, e.owner.ID))
	var got struct {
		Task         mcpTask           `json:"task"`
		PullRequests []json.RawMessage `json:"pullRequests"`
	}
	callOK(t, cs, "get_task", map[string]any{"workspaceId": uuid.UUID(e.wsA).String(), "key": "PUB-1"}, &got)
	if got.Task.Key != "PUB-1" || got.PullRequests == nil || len(got.PullRequests) != 0 {
		t.Errorf("got = %+v", got)
	}
}

// team の担当者は get_task の assignees に出て、update_task でそのまま渡せば残る。
func TestMCP_TeamAssignee(t *testing.T) {
	e := newMCPEnv(t)
	ctx := context.Background()
	sub, _ := user.NewAuthSubject("adminNP")
	admin, err := db.NewUserRepository(e.gdb).FindBySubject(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	tn, _ := team.NewName("開発")
	tm, err := e.deps.Teams.Create(ctx, admin.ID, e.wsA, tn)
	if err != nil {
		t.Fatal(err)
	}
	teamAssignee := task.Assignee{Kind: task.AssigneeTeam, ID: uuid.UUID(tm.ID)}
	if _, err := e.deps.Tasks.Update(ctx, e.owner.ID, e.wsA, e.pubTask.ID, apptask.Patch{
		Fields: apptask.Fields{Assignees: []task.Assignee{teamAssignee}, SetAssignees: true},
	}); err != nil {
		t.Fatal(err)
	}

	ws := uuid.UUID(e.wsA).String()
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))
	var got struct {
		Task mcpTask `json:"task"`
	}
	callOK(t, cs, "get_task", map[string]any{"workspaceId": ws, "key": "PUB-1"}, &got)
	if len(got.Task.Assignees) != 1 || got.Task.Assignees[0].Kind != "team" || got.Task.Assignees[0].ID != tm.ID.String() {
		t.Fatalf("assignees = %+v", got.Task.Assignees)
	}
	var updated mcpTask
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-1", "assignees": []map[string]any{
		{"kind": "team", "id": tm.ID.String()}, {"kind": "user", "id": e.memberNP.ID.String()},
	}}, &updated)
	if len(updated.Assignees) != 2 {
		t.Errorf("assignees = %+v", updated.Assignees)
	}
}

// 本文が上限(1 MiB)を超える要求は 413 で打ち切る。
func TestMCP_BodyTooLarge(t *testing.T) {
	e := newMCPEnv(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("x", 1<<20) + `"}}`
	req, err := http.NewRequest(http.MethodPost, e.srv.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+e.issueToken(t, e.owner.ID))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d", res.StatusCode)
	}
}
