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
	"gorm.io/gorm"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	appoauth "github.com/kukv/relaydesk/server/internal/app/oauth"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appuser "github.com/kukv/relaydesk/server/internal/app/user"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/mcpapi"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// mcpEnv は taskEnv の DB で組んだ mcp モードのルータ(OAuth と MCP の口)を httptest のサーバで動かす。mcp モードの側(道具が
// 呼ぶサービスと OAuth の口)は本番と同じく、付与を絞ったロール(db.MCPRole)の接続で組む(付与が漏れていれば落ちる)。
// REST(server)は taskEnv の router と、所有者の接続の oauth(承認・接続の一覧・切断)で叩く。
type mcpEnv struct {
	taskEnv
	srv *httptest.Server
	// oauth は server の側(所有者の接続)、mcpOAuth は mcp モードの側(絞った接続)の OAuth の Service。
	oauth    *appoauth.Service
	mcpOAuth *appoauth.Service
}

func newMCPEnv(t *testing.T) mcpEnv {
	t.Helper()
	return newMCPEnvWith(t, func(*mcpapi.Deps) {})
}

// newMCPEnvWith は MCP の口の依存を edit で差し替えてから組む。
func newMCPEnvWith(t *testing.T, edit func(*mcpapi.Deps)) mcpEnv {
	t.Helper()
	// NewMCP は付与を揃えるだけで、表は newTaskEnv(dbtest.New)が空にしてから用意する。
	_, restricted := dbtest.NewMCP(t)
	e := mcpEnv{taskEnv: newTaskEnv(t)}
	e.oauth = appoauth.NewService(db.NewOAuthRepository(e.gdb), db.NewUserRepository(e.gdb), e.tx, MCPResource(oauthMCPURL), time.Now, rand.Reader)
	md, mcpOAuth := newMCPDeps(restricted)
	e.mcpOAuth = mcpOAuth
	edit(&md)
	e.srv = httptest.NewServer(NewMCPRouter(MCPDeps{
		OAuth: NewOAuthEndpoints(e.mcpOAuth, oauthMCPURL, oauthWebURL, time.Now),
		MCP:   mcpapi.NewHandler(md),
	}))
	t.Cleanup(e.srv.Close)
	return e
}

// newMCPDeps は MCP の道具が呼ぶサービスを gdb で組む。配線は本番の mcp モード(cmd の newCore と newMCPServer)と同じ:
// フックは server と同じで、メンションから run を立てる Dispatcher を持ち、GitHub 連携と添付のストレージは持たない。
// cmd の newCore の配線を写している(httpapi から cmd は import できない)。newCore を変えたらここも直す。
// 道具の依存と、OAuth の口の Service を返す。
func newMCPDeps(gdb *gorm.DB) (mcpapi.Deps, *appoauth.Service) {
	events := &apptest.Recorder{}
	tx := db.Tx{DB: gdb}
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	labelRepo := db.NewLabelRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	notificationRepo := db.NewNotificationRepository(gdb)
	ruleRepo := db.NewRuleRepository(gdb)
	outboxRepo := db.NewOutboxRepository(gdb)
	githubRepo := db.NewGitHubRepository(gdb)
	agentRepo := db.NewAgentRepository(gdb)
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo), apprule.NewSeeder(ruleRepo, tx)},
		[]appworkspace.MemberRemovedHook{
			appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo),
			appnotification.NewMemberRemovalHook(notificationRepo),
		}, time.Now, events)
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, agentRepo, tx, events)
	notifier := appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: notificationRepo, Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: events, Now: time.Now,
	})
	attachments := appattachment.NewService(appattachment.Deps{
		Repo: db.NewAttachmentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: events, Now: time.Now,
	})
	dispatcher := appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
		Repo: db.NewAgentRunRepository(gdb), Agents: agentRepo, Projects: projectRepo, Events: events, Now: time.Now,
	})
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: labelRepo, Properties: db.NewPropertyRepository(gdb), Tx: tx, Now: time.Now, Events: events,
		Notifier: notifier, Attachments: attachments, Occurrences: outboxRepo, PullRequests: githubRepo, Agents: dispatcher,
	})
	comments := appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: events, Now: time.Now,
		Notifier: notifier, Occurrences: outboxRepo, PullRequests: githubRepo, Agents: dispatcher,
	})
	oauthService := appoauth.NewService(db.NewOAuthRepository(gdb), userRepo, tx, MCPResource(oauthMCPURL), time.Now, rand.Reader)
	return mcpapi.Deps{
		Tokens: oauthService, Users: appuser.NewService(userRepo, tx, nil, oauthService.RevokeAllForUser),
		Workspaces: workspaces, Projects: projects,
		Statuses: appstatus.NewService(statusRepo, workspaces, wsRepo, tx), Labels: applabel.NewService(labelRepo, workspaces, wsRepo, tx),
		Tasks: tasks, Comments: comments, Search: appsearch.NewService(db.NewSearchRepository(gdb), workspaces),
		PullRequests:        appgithub.NewPullRequestReader(githubRepo, tasks, tx, "https://github.com"),
		ResourceMetadataURL: ProtectedResourceMetadataURL(oauthMCPURL),
	}, oauthService
}

// issueToken は actor として OAuth の登録・認可・交換を mcp モードの側の Service で、承認を server の側の Service で通し、
// アクセストークンを返す。
func (e mcpEnv) issueToken(t *testing.T, actor user.ID) string {
	t.Helper()
	ctx := context.Background()
	c, err := e.mcpOAuth.RegisterClient(ctx, "Claude Code", []string{"http://127.0.0.1/callback"})
	if err != nil {
		t.Fatal(err)
	}
	reqID, err := e.mcpOAuth.StartAuthorization(ctx, oauth.AuthorizeParams{
		ClientID: c.ID.String(), RedirectURI: oauthRedirect, ResponseType: "code", CodeChallenge: pkceChallenge,
		CodeChallengeMethod: "S256", State: "st", Resources: []string{MCPResource(oauthMCPURL)},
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
	pair, err := e.mcpOAuth.ExchangeCode(ctx, c.ID.String(), u.Query().Get("code"), pkceVerifier, oauthRedirect, nil)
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
		want := `Bearer resource_metadata="` + oauthMCPURL + `/.well-known/oauth-protected-resource"`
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
		"add_comment", "create_task", "get_task", "get_workspace_catalog", "list_milestones", "list_my_tasks",
		"list_projects", "list_tasks", "list_workspaces", "search_tasks", "update_task",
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

	w := request(e.router, http.MethodGet, byKeyPath(e.wsA, "PUB-1"), "memberNP", "")
	mustStatus(t, w, http.StatusOK, "get by key")
	if v := decodeTask(t, w); v.StatusID != next || v.Title != "公開のタスク" {
		t.Errorf("REST task = %+v", v)
	}
	w = request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID)+"/activities", "memberNP", "")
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
	w := request(e.router, http.MethodGet, taskPath(e.wsA, e.pubTask.ID)+"/comments", "memberNP", "")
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

	// 条件で探すときも、参加していない非公開プロジェクトのタスクは出ない。メンバーでないワークスペースは not found。
	var listed struct {
		Tasks     []struct{ Key string } `json:"tasks"`
		Truncated bool                   `json:"truncated"`
	}
	callOK(t, cs, "list_tasks", map[string]any{"workspaceId": ws}, &listed)
	if len(listed.Tasks) != 1 || listed.Tasks[0].Key != "PUB-1" || listed.Truncated {
		t.Errorf("list_tasks = %+v", listed)
	}
	if msg := callErr(t, cs, "list_tasks", map[string]any{"workspaceId": uuid.NewString()}); msg != "not found" {
		t.Errorf("other workspace: %q", msg)
	}
}

// notFoundPullRequests は ErrNotFound を返す PR の読み取り(タスクを読んだ後に消えた・見られなくなった)。
type notFoundPullRequests struct{}

func (notFoundPullRequests) TaskPullRequests(context.Context, user.ID, workspace.ID, task.ID) ([]appgithub.PullRequestView, error) {
	return nil, fmt.Errorf("%w: task", domain.ErrNotFound)
}

// PR の読み取りが ErrNotFound でも get_task は読め、PR は空の一覧になる。
func TestMCP_GetTask_PullRequestsNotFound(t *testing.T) {
	e := newMCPEnvWith(t, func(d *mcpapi.Deps) { d.PullRequests = notFoundPullRequests{} })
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

// 本文が上限(1.25 MiB)を超える要求は 413 で打ち切る。
func TestMCP_BodyTooLarge(t *testing.T) {
	e := newMCPEnv(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("x", 1280<<10) + `"}}`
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

// 書く道具の、ラベルの付け外しと利用者のメンション(通知)も、付与を絞ったロールで通る。
func TestMCP_LabelsAndMentions(t *testing.T) {
	e := newMCPEnv(t)
	ctx := context.Background()
	sub, _ := user.NewAuthSubject("adminNP")
	admin, err := db.NewUserRepository(e.gdb).FindBySubject(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	ln, _ := label.NewName("バグ")
	lc, _ := color.New("#ff0000")
	l, err := e.deps.Labels.Create(ctx, admin.ID, e.wsA, ln, lc)
	if err != nil {
		t.Fatal(err)
	}

	ws := uuid.UUID(e.wsA).String()
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))
	var created mcpTask
	callOK(t, cs, "create_task", map[string]any{
		"workspaceId": ws, "projectId": e.pub.ID.String(), "title": "ラベルつき",
		"body": "<@user:" + e.owner.ID.String() + "> 見て", "labelIds": []string{l.ID.String()},
	}, &created)
	if len(created.LabelIDs) != 1 {
		t.Errorf("created labels = %+v", created)
	}
	var updated mcpTask
	callOK(t, cs, "update_task", map[string]any{
		"workspaceId": ws, "key": created.Key, "labelIds": []string{}, "body": "<@user:" + e.viewer.ID.String() + "> も",
	}, &updated)
	if len(updated.LabelIDs) != 0 {
		t.Errorf("updated labels = %+v", updated)
	}
	var c struct {
		Body string `json:"body"`
	}
	callOK(t, cs, "add_comment", map[string]any{"workspaceId": ws, "key": created.Key, "body": "<@user:" + e.owner.ID.String() + "> 返事を"}, &c)
	for _, to := range []user.User{e.owner, e.viewer} {
		var n int64
		if err := e.gdb.Table("notifications").Where("recipient_id = ?", to.ID.String()).Count(&n).Error; err != nil || n == 0 {
			t.Errorf("notifications for %s = %d, %v", to.ID, n, err)
		}
	}
}

// エージェントをメンションすると、REST と同じく run が立ち、動いている run への 2 度目のメンションは依頼を足す。
func TestMCP_AgentMention(t *testing.T) {
	e := newMCPEnv(t)
	ws := uuid.UUID(e.wsA).String()
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))
	body := "<@agent:" + e.coder.ID.String() + "> 見て"
	var c struct {
		Body string `json:"body"`
	}
	callOK(t, cs, "add_comment", map[string]any{"workspaceId": ws, "key": "PUB-1", "body": body}, &c)
	callOK(t, cs, "add_comment", map[string]any{"workspaceId": ws, "key": "PUB-1", "body": body}, &c)
	var runs, inputs int64
	if err := e.gdb.Table("agent_runs").Where("task_id = ?", e.pubTask.ID.String()).Count(&runs).Error; err != nil || runs != 1 {
		t.Errorf("agent_runs = %d, %v", runs, err)
	}
	if err := e.gdb.Table("agent_run_inputs").Count(&inputs).Error; err != nil || inputs != 2 {
		t.Errorf("agent_run_inputs = %d, %v", inputs, err)
	}
}

// 付与の無いテーブルに触る道具(ここでは comments の INSERT を外した add_comment)は、プロトコルのエラーではなく isError の
// 道具の結果になり、サーバは続けて道具を受ける。付与は次の dbtest.NewMCP が一覧どおりに戻す。
func TestMCPTools_PermissionErrorIsToolError(t *testing.T) {
	e := newMCPEnv(t)
	if err := e.gdb.Exec(`REVOKE INSERT ON comments FROM "` + db.MCPRole + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.ApplyMCPGrantsForTest(e.gdb); err != nil {
			t.Error(err)
		}
	})
	ws := uuid.UUID(e.wsA).String()
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))
	if msg := callErr(t, cs, "add_comment", map[string]any{"workspaceId": ws, "key": "PUB-1", "body": "x"}); msg != "internal error" {
		t.Errorf("add_comment: %q", msg)
	}
	var got struct {
		Task mcpTask `json:"task"`
	}
	callOK(t, cs, "get_task", map[string]any{"workspaceId": ws, "key": "PUB-1"}, &got)
}

// 返事を待っている run のエージェントをメンションすると、REST と同じく run が実行中に戻り、待っていた道具の結果が保存される。
func TestMCP_AgentMentionResumesWaitingRun(t *testing.T) {
	e := newMCPEnv(t)
	ctx := context.Background()
	id := e.queueRun(t, e.pubTask)
	r, err := e.runs.Find(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = r.Start(time.Now()); err != nil {
		t.Fatal(err)
	}
	q := agentrun.Question{RunID: r.ID, AgentID: r.AgentID, CommentID: comment.NewID()}
	if err := e.runs.SaveQuestion(ctx, q); err != nil {
		t.Fatal(err)
	}
	waiting, err := r.WaitForReply(agentrun.ReplyWait{StepSeq: 1, ToolUseID: "toolu_1", CommentID: q.CommentID, Since: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.runs.Save(ctx, waiting); err != nil {
		t.Fatal(err)
	}

	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))
	var c struct {
		Body string `json:"body"`
	}
	callOK(t, cs, "add_comment", map[string]any{
		"workspaceId": uuid.UUID(e.wsA).String(), "key": "PUB-1", "body": "<@agent:" + e.coder.ID.String() + "> 続けて",
	}, &c)
	got, err := e.runs.Find(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.State.IsWaitingReply() || !got.State.IsActive() {
		t.Errorf("state = %s, want running", got.State)
	}
	results, err := e.runs.ToolResults(ctx, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].ToolUseID != "toolu_1" {
		t.Errorf("tool results = %+v", results)
	}
}

// count は表 table の、where に当たる行の数を所有者の接続で数える。
func (e mcpEnv) count(t *testing.T, table, where string, args ...any) int64 {
	t.Helper()
	var n int64
	q := e.gdb.Table(table)
	if where != "" {
		q = q.Where(where, args...)
	}
	if err := q.Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// MCP から担当者つきで作ったタスクは、REST と同じ配線で担当者に通知が届き、送信箱(outbox)に出来事が積まれる。
func TestMCP_CreateTaskNotifiesAssigneeAndWritesOutbox(t *testing.T) {
	e := newMCPEnv(t)
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))
	outbox := e.count(t, "outbox", "")

	var created mcpTask
	callOK(t, cs, "create_task", map[string]any{
		"workspaceId": uuid.UUID(e.wsA).String(), "projectId": e.pub.ID.String(), "title": "担当をお願い",
		"assignees": []map[string]any{{"kind": "user", "id": e.owner.ID.String()}},
	}, &created)
	if got := e.count(t, "notifications", "recipient_id = ? AND task_id = ?", e.owner.ID.String(), created.ID); got == 0 {
		t.Errorf("notifications for the assignee = %d", got)
	}
	if got := e.count(t, "outbox", ""); got <= outbox {
		t.Errorf("outbox rows = %d, before %d", got, outbox)
	}
}

// get_workspace_catalog のメンバーにサービスアカウント(担当者にできない)は出さない。
func TestMCP_CatalogExcludesServiceAccount(t *testing.T) {
	e := newMCPEnv(t)
	workspaces, ok := e.deps.Workspaces.(*appworkspace.Service)
	if !ok {
		t.Fatalf("workspaces = %T", e.deps.Workspaces)
	}
	sa, err := workspaces.EnsureServiceAccount(context.Background(), e.wsA)
	if err != nil {
		t.Fatal(err)
	}
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))
	var cat mcpCatalog
	callOK(t, cs, "get_workspace_catalog", map[string]any{"workspaceId": uuid.UUID(e.wsA).String()}, &cat)
	if len(cat.Members) == 0 {
		t.Fatal("members are empty")
	}
	for _, m := range cat.Members {
		if m.ID == sa.String() {
			t.Errorf("service account must not be listed: %+v", cat.Members)
		}
	}
}

// GitHub の Issue から取り込んだタスクは、get_task に取り込み元が出る(付与を絞ったロールで Issue の列を読める)。
func TestMCP_GetTaskShowsImportedIssue(t *testing.T) {
	e := newMCPEnv(t)
	if err := e.gdb.Exec(`UPDATE tasks SET issue_repository_id = 42, issue_repository_name = 'kukv/relaydesk', issue_number = 12,
		issue_url = 'https://github.com/kukv/relaydesk/issues/12' WHERE id = ?`, e.pubTask.ID.String()).Error; err != nil {
		t.Fatal(err)
	}
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))
	var got struct {
		Task struct {
			Issue *struct {
				RepositoryFullName string `json:"repositoryFullName"`
				Number             int    `json:"number"`
				URL                string `json:"url"`
			} `json:"issue"`
		} `json:"task"`
	}
	callOK(t, cs, "get_task", map[string]any{"workspaceId": uuid.UUID(e.wsA).String(), "key": "PUB-1"}, &got)
	if i := got.Task.Issue; i == nil || i.RepositoryFullName != "kukv/relaydesk" || i.Number != 12 || i.URL != "https://github.com/kukv/relaydesk/issues/12" {
		t.Errorf("issue = %+v", got.Task.Issue)
	}
}

type mcpDetailRefs struct {
	Task struct {
		ParentID string `json:"parentId"`
	} `json:"task"`
	Parent *struct {
		ID    string `json:"id"`
		Key   string `json:"key"`
		Title string `json:"title"`
	} `json:"parent"`
	Relations []struct {
		TaskID    string `json:"taskId"`
		TaskKey   string `json:"taskKey"`
		TaskTitle string `json:"taskTitle"`
	} `json:"relations"`
}

// get_task の関連先と親にはキーとタイトルが付き、get_task でたどれる(付与を絞ったロールで読める)。見られないタスクとの
// 関連は REST と同じく出さない。
func TestMCP_GetTaskRelationAndParentKeys(t *testing.T) {
	e := newMCPEnv(t)
	ctx := context.Background()
	if _, err := e.tasks.AddRelation(ctx, e.owner.ID, e.wsA, e.pubTask.ID, e.privTask.ID, task.RelationRelated); err != nil {
		t.Fatal(err)
	}
	title, _ := task.NewTitle("子のタスク")
	child, err := e.tasks.Create(ctx, e.owner.ID, e.wsA, e.pub.ID, apptask.NewTask{Title: title, Parent: e.pubTask.ID, HasParent: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.AddRelation(ctx, e.owner.ID, e.wsA, child.Task.ID, e.pubTask.ID, task.RelationBlocks); err != nil {
		t.Fatal(err)
	}
	ws := uuid.UUID(e.wsA).String()

	owner := e.connect(t, e.issueToken(t, e.owner.ID))
	var got mcpDetailRefs
	callOK(t, owner, "get_task", map[string]any{"workspaceId": ws, "key": "PUB-1"}, &got)
	keys := map[string]string{}
	for _, r := range got.Relations {
		keys[r.TaskKey] = r.TaskTitle
	}
	if len(got.Relations) != 2 || keys["PRIV-1"] != "非公開のタスク" || keys[child.Key.String()] != "子のタスク" {
		t.Errorf("owner relations = %+v", got.Relations)
	}

	member := e.connect(t, e.issueToken(t, e.memberNP.ID))
	got = mcpDetailRefs{}
	callOK(t, member, "get_task", map[string]any{"workspaceId": ws, "key": "PUB-1"}, &got)
	if len(got.Relations) != 1 || got.Relations[0].TaskKey != child.Key.String() {
		t.Errorf("member relations = %+v", got.Relations)
	}
	got = mcpDetailRefs{}
	callOK(t, member, "get_task", map[string]any{"workspaceId": ws, "key": child.Key.String()}, &got)
	if p := got.Parent; p == nil || p.ID != e.pubTask.ID.String() || p.Key != "PUB-1" || p.Title != "公開のタスク" || got.Task.ParentID != e.pubTask.ID.String() {
		t.Errorf("parent = %+v", got.Parent)
	}
}

// update_task の parentKey で、既存のタスクを子タスクにして外せる(付与を絞ったロールで書ける)。親にできないタスクは理由を返す。
func TestMCP_UpdateTaskParent(t *testing.T) {
	e := newMCPEnv(t)
	ctx := context.Background()
	title, _ := task.NewTitle("既存のタスク")
	existing, err := e.tasks.Create(ctx, e.owner.ID, e.wsA, e.pub.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	key := existing.Key.String()
	ws := uuid.UUID(e.wsA).String()
	cs := e.connect(t, e.issueToken(t, e.owner.ID))

	var linked struct {
		ParentID string `json:"parentId"`
	}
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": key, "parentKey": "PUB-1"}, &linked)
	if linked.ParentID != e.pubTask.ID.String() {
		t.Errorf("linked parentId = %q", linked.ParentID)
	}
	for _, tc := range []struct{ key, parentKey, want string }{
		{"PUB-1", "PUB-1", "own parent"},
		{"PUB-1", key, "top-level"},
		{key, "PRIV-1", "unknown task"}, // 別のプロジェクト
	} {
		if msg := callErr(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": tc.key, "parentKey": tc.parentKey}); !strings.Contains(msg, tc.want) {
			t.Errorf("%s -> %s: %q must contain %q", tc.key, tc.parentKey, msg, tc.want)
		}
	}

	linked.ParentID = ""
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": key, "parentKey": ""}, &linked)
	if linked.ParentID != "" {
		t.Errorf("unlinked parentId = %q", linked.ParentID)
	}
}

// 名前からマイルストーンを探し、新しいタスクと既存のタスクを紐づけ、外せる(付与を絞ったロールで読み書きできる)。見られない
// プロジェクトのマイルストーンは、一覧に出ず、指定もできない。
func TestMCP_TaskMilestone(t *testing.T) {
	e := newMCPEnv(t)
	ctx := context.Background()
	name, _ := project.NewMilestoneName("v1")
	want, err := e.projects.CreateMilestone(ctx, e.owner.ID, e.wsA, e.pub.ID, name, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := e.projects.CreateMilestone(ctx, e.owner.ID, e.wsA, e.priv.ID, name, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	ws := uuid.UUID(e.wsA).String()
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))

	var list struct {
		Milestones []struct{ ID, Name string } `json:"milestones"`
	}
	callOK(t, cs, "list_milestones", map[string]any{"workspaceId": ws, "projectId": e.pub.ID.String()}, &list)
	if len(list.Milestones) != 1 || list.Milestones[0].ID != want.ID.String() || list.Milestones[0].Name != "v1" {
		t.Fatalf("milestones = %+v", list)
	}
	mid := list.Milestones[0].ID

	type linked struct {
		MilestoneID string `json:"milestoneId"`
	}
	var created, updated, kept, cleared linked
	callOK(t, cs, "create_task", map[string]any{"workspaceId": ws, "projectId": e.pub.ID.String(), "title": "新しい", "milestoneId": mid}, &created)
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-1", "milestoneId": mid}, &updated)
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-1", "title": "改題"}, &kept)
	callOK(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-1", "milestoneId": ""}, &cleared)
	if created.MilestoneID != mid || updated.MilestoneID != mid || kept.MilestoneID != mid || cleared.MilestoneID != "" {
		t.Errorf("created = %+v, updated = %+v, kept = %+v, cleared = %+v", created, updated, kept, cleared)
	}

	if msg := callErr(t, cs, "list_milestones", map[string]any{"workspaceId": ws, "projectId": e.priv.ID.String()}); msg != "not found" {
		t.Errorf("hidden project: %q", msg)
	}
	for _, id := range []string{hidden.ID.String(), e.foreignMilestone.String()} {
		if msg := callErr(t, cs, "create_task", map[string]any{"workspaceId": ws, "projectId": e.pub.ID.String(), "title": "x", "milestoneId": id}); msg != "validation failed: unknown milestone" {
			t.Errorf("create with hidden milestone: %q", msg)
		}
		if msg := callErr(t, cs, "update_task", map[string]any{"workspaceId": ws, "key": "PUB-1", "milestoneId": id}); msg != "validation failed: unknown milestone" {
			t.Errorf("update with hidden milestone: %q", msg)
		}
	}
}

// get_workspace_catalog のメンバーは担当者の候補なので、閲覧者(viewer)を出さない(web の担当者の候補と同じ)。
func TestMCP_CatalogExcludesViewer(t *testing.T) {
	e := newMCPEnv(t)
	cs := e.connect(t, e.issueToken(t, e.memberNP.ID))
	var cat mcpCatalog
	callOK(t, cs, "get_workspace_catalog", map[string]any{"workspaceId": uuid.UUID(e.wsA).String()}, &cat)
	var self bool
	for _, m := range cat.Members {
		if m.ID == e.viewer.ID.String() {
			t.Errorf("viewer must not be listed: %+v", cat.Members)
		}
		self = self || m.ID == e.memberNP.ID.String()
	}
	if !self {
		t.Errorf("member must be listed: %+v", cat.Members)
	}
}
