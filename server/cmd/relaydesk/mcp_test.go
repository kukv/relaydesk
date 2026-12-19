package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

const (
	testMCPURL    = "https://mcp.relaydesk.example"
	testPublicURL = "https://relaydesk.example"
	// testVerifier と testChallenge は RFC 7636 Appendix B の例。
	testVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	testChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	testRedirect  = "http://127.0.0.1:5555/callback"
)

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// mcp モードの配線(GitHub 連携・添付のストレージ・鍵なし)を実 DB で起こし、OAuth の口でトークンを取って、MCP の道具で
// タスクを作って読む(紐づいたプルリクエストも返る)。作ったタスクは REST と同じ経路(購読・送信箱)を通る。
func TestMCPServer_EndToEnd(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	s := newMCPServer(gdb, &apptest.Recorder{}, testMCPURL, testPublicURL, "https://github.com")
	srv := httptest.NewServer(s.router)
	t.Cleanup(srv.Close)

	// 準備: 利用者・ワークスペース・プロジェクト。
	sub, _ := user.NewAuthSubject("sub-owner")
	name, _ := user.NewDisplayName("owner")
	owner := user.Register(sub, user.Profile{DisplayName: name}).GrantSystemAdmin()
	if err := db.NewUserRepository(gdb).Save(ctx, owner); err != nil {
		t.Fatal(err)
	}
	wn, _ := workspace.NewName("A")
	ws, err := s.workspaces.Create(ctx, owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	k, _ := project.NewKey("TM")
	pn, _ := project.NewName("TM")
	pv, err := s.projects.Create(ctx, owner.ID, ws.ID, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}

	// OAuth: 登録 → 認可(承認画面へ)→ 承認(server の REST の代わりに Service)→ トークン。
	res, err := http.Post(srv.URL+"/oauth/register", "application/json",
		strings.NewReader(`{"client_name":"Claude","redirect_uris":["http://127.0.0.1/callback"]}`))
	if err != nil {
		t.Fatal(err)
	}
	var reg struct {
		ClientID string `json:"client_id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&reg); err != nil || res.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d %v", res.StatusCode, err)
	}
	_ = res.Body.Close()
	q := url.Values{
		"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {testRedirect},
		"code_challenge": {testChallenge}, "code_challenge_method": {"S256"}, "state": {"st"}, "resource": {testMCPURL + "/mcp"},
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err = noRedirect.Get(srv.URL + "/oauth/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil || res.StatusCode != http.StatusFound || !strings.HasPrefix(loc.String(), testPublicURL+"/oauth/consent?") {
		t.Fatalf("authorize: %d Location=%q", res.StatusCode, res.Header.Get("Location"))
	}
	reqID, err := oauth.ParseRequestID(loc.Query().Get("request"))
	if err != nil {
		t.Fatal(err)
	}
	to, err := s.oauth.Approve(ctx, owner.ID, reqID)
	if err != nil {
		t.Fatal(err)
	}
	back, _ := url.Parse(to)
	res, err = http.PostForm(srv.URL+"/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "client_id": {reg.ClientID}, "code": {back.Query().Get("code")},
		"code_verifier": {testVerifier}, "redirect_uri": {testRedirect}, "resource": {testMCPURL + "/mcp"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&tok); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("token: %d %v", res.StatusCode, err)
	}
	_ = res.Body.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok.AccessToken}}, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	call := func(name string, args map[string]any, out any) {
		t.Helper()
		r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, _ := json.Marshal(r.StructuredContent)
		if r.IsError {
			t.Fatalf("%s: isError %v", name, r.Content)
		}
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s: %s: %v", name, raw, err)
		}
	}

	wsID := ws.ID.String()
	var created struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	call("create_task", map[string]any{"workspaceId": wsID, "projectId": pv.Project.ID.String(), "title": "MCP から"}, &created)
	if created.Key != "TM-1" {
		t.Fatalf("created = %+v", created)
	}
	// GitHub 連携(App・秘密)が無くても、紐づいたプルリクエストは DB から返る。名前の無い行は URL から名前を出す。
	tm1, err := uuid.Parse(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	pr := github.PullRequest{
		ID: github.NewPullRequestID(), WorkspaceID: ws.ID, Repository: 1, Number: 7, Title: "直す", HeadRef: "fix",
		HeadSHA: "abc", URL: "https://github.com/o/a/pull/7", State: github.PRStateOpen, UpdatedAt: time.Now(), Review: github.ReviewNone,
	}
	if err := s.githubRepo.SavePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	if _, err := s.githubRepo.Link(ctx, ws.ID, task.ID(tm1), pr.ID, activity.ActorUser, github.LinkCloses); err != nil {
		t.Fatal(err)
	}
	var detail struct {
		Task struct {
			Title string `json:"title"`
		} `json:"task"`
		PullRequests []struct {
			Repository string `json:"repository"`
			Number     int    `json:"number"`
		} `json:"pullRequests"`
	}
	call("get_task", map[string]any{"workspaceId": wsID, "key": "TM-1"}, &detail)
	if detail.Task.Title != "MCP から" || len(detail.PullRequests) != 1 || detail.PullRequests[0].Repository != "o/a" || detail.PullRequests[0].Number != 7 {
		t.Errorf("get_task = %+v", detail)
	}
	var catalog struct {
		Statuses []any `json:"statuses"`
	}
	call("get_workspace_catalog", map[string]any{"workspaceId": wsID}, &catalog)
	if len(catalog.Statuses) == 0 {
		t.Errorf("catalog = %+v", catalog)
	}
	var found struct {
		Tasks []struct {
			Key string `json:"key"`
		} `json:"tasks"`
	}
	call("search_tasks", map[string]any{"workspaceId": wsID, "query": "MCP"}, &found)
	if len(found.Tasks) != 1 || found.Tasks[0].Key != "TM-1" {
		t.Errorf("search = %+v", found)
	}

	// REST と同じ配線: 作った人の購読と、出来事の送信箱の行ができる。
	for _, c := range []struct{ table, column, id string }{
		{"task_subscriptions", "task_id", created.ID},
		{"outbox", "workspace_id", wsID},
	} {
		var n int64
		if err := gdb.Table(c.table).Where(c.column+" = ?", c.id).Count(&n).Error; err != nil || n == 0 {
			t.Errorf("%s = %d, %v", c.table, n, err)
		}
	}
}
