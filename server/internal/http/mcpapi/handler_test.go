package mcpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	httpapi "github.com/kukv/relaydesk/server/internal/http"
	"github.com/kukv/relaydesk/server/internal/http/inflight"
)

type fakeTokens struct{ id user.ID }

func (f fakeTokens) Authenticate(context.Context, string) (user.ID, error) { return f.id, nil }

type fakeUsers struct {
	u   user.User
	err error
}

func (f fakeUsers) Find(context.Context, user.ID) (user.User, error) { return f.u, f.err }

const metadataURL = "https://relaydesk.example/.well-known/oauth-protected-resource"

func postMCP(h http.Handler) *httptest.ResponseRecorder {
	return postMCPBody(h, "rdk_at_x", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
}

func postMCPBody(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// トークンは正しくても利用者の行が無ければ 401、利用者の読み取りが内部のエラーなら 500 で、本文は固定の文
// (内部のエラーの中身を出さない)。
func TestNewHandler_UserResolution(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantBody   string
	}{
		{"利用者の行が無い", fmt.Errorf("%w: user", domain.ErrNotFound), http.StatusUnauthorized, "invalid token: invalid or missing token\n"},
		{"内部のエラー", errors.New("pq: password authentication failed for user relaydesk"), http.StatusInternalServerError, "internal error\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(Deps{Tokens: fakeTokens{id: user.NewID()}, Users: fakeUsers{err: tc.err}, ResourceMetadataURL: metadataURL})
			w := postMCP(h)
			if w.Code != tc.wantStatus || w.Body.String() != tc.wantBody {
				t.Errorf("got %d %q, want %d %q", w.Code, w.Body.String(), tc.wantStatus, tc.wantBody)
			}
			if tc.wantStatus == http.StatusUnauthorized {
				if got, want := w.Header().Get("WWW-Authenticate"), `Bearer error="invalid_token", resource_metadata="`+metadataURL+`"`; got != want {
					t.Errorf("WWW-Authenticate = %q, want %q", got, want)
				}
			}
		})
	}
}

// JSON-RPC のバッチ(JSON 配列)は、版のヘッダの有無にかかわらず 400 で断り、道具を呼ばない。
func TestNewHandler_RejectsBatch(t *testing.T) {
	f := &fakes{view: sampleView()}
	h := NewHandler(Deps{Tokens: fakeTokens{id: testUser.ID}, Users: fakeUsers{u: testUser}, Tasks: tasksFake{f}, ResourceMetadataURL: metadataURL})
	batch := `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"ping"}]`
	for name, tc := range map[string]struct{ version, body string }{
		"版のヘッダ無し": {"", batch},
		"版のヘッダ有り": {"2025-03-26", batch},
		"先頭に空白":   {"", " \n\t" + batch},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer rdk_at_x")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if tc.version != "" {
				req.Header.Set("MCP-Protocol-Version", tc.version)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Errorf("got %d %q, want 400", w.Code, w.Body.String())
			}
		})
	}
	// 単一の要求は通る。
	if w := postMCP(h); w.Code != http.StatusOK {
		t.Errorf("single request: %d %s", w.Code, w.Body.String())
	}
}

// toolCallBody は道具を呼ぶ要求の本文を返す。args は arguments の JSON。
func toolCallBody(tool, args string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
}

// jsonArray は elem を n 個並べた JSON の配列を返す。
func jsonArray(elem string, n int) string {
	return "[" + strings.TrimSuffix(strings.Repeat(elem+",", n), ",") + "]"
}

// 値の数が多すぎる本文は、大きさの上限の中でも、go-sdk が展開する前に 400 で断る。欄を件数の上限まで埋めた要求は通る。
func TestNewHandler_TooManyValues(t *testing.T) {
	f := &fakes{view: sampleView()}
	h := NewHandler(Deps{Tokens: fakeTokens{id: testUser.ID}, Users: fakeUsers{u: testUser}, Tasks: tasksFake{f}, ResourceMetadataURL: metadataURL})
	for name, args := range map[string]string{
		"配列の要素":     `{"labelIds":` + jsonArray("{}", 400_000) + `}`,
		"小さい本文でも断る": `{"labelIds":` + jsonArray("0", maxBodyValues) + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := postMCPBody(h, "x", toolCallBody("list_tasks", args))
			if w.Code != http.StatusBadRequest || w.Body.String() != "request body has too many values\n" {
				t.Errorf("got %d %.200q, want 400", w.Code, w.Body.String())
			}
		})
	}

	// 件数に上限の無いステータスと担当者は、余裕を見た数にする(httpapi の TestJSONBodyLimits と同じ見積もり)。
	id := `"` + uuid.NewString() + `"`
	full := `{"workspaceId":` + id + `,"statusIds":` + jsonArray(id, 1000) + `,"labelIds":` + jsonArray(id, label.MaxPerWorkspace) +
		`,"assignees":` + jsonArray(`{"kind":"user","id":`+id+`}`, 100) + `,"dueFrom":"2026-01-01","dueTo":"2026-12-31"}`
	if w := postMCPBody(h, "x", toolCallBody("list_tasks", full)); w.Code != http.StatusOK || !slices.Contains(f.calls, "Tasks.Find") {
		t.Errorf("full request: got %d %.200q, calls %v", w.Code, w.Body.String(), f.calls)
	}
}

// タスクの欄を上限まで埋め、文字をいちばん長くエスケープした(BMP の外の文字を \uXXXX\uXXXX にした)本文も通る。
func TestNewHandler_FullTaskFits(t *testing.T) {
	f := &fakes{view: sampleView()}
	h := NewHandler(Deps{Tokens: fakeTokens{id: testUser.ID}, Users: fakeUsers{u: testUser}, Tasks: tasksFake{f}, ResourceMetadataURL: metadataURL})
	id, escaped := `"`+uuid.NewString()+`"`, `\ud83d\ude00`
	args := `{"workspaceId":` + id + `,"projectId":` + id + `,"title":"` + strings.Repeat(escaped, 200) + `","body":"` + strings.Repeat(escaped, 100_000) +
		`","statusId":` + id + `,"dueDate":"2026-12-31","labelIds":` + jsonArray(id, label.MaxPerWorkspace) +
		`,"assignees":` + jsonArray(`{"kind":"agent","id":`+id+`}`, 100) + `}`
	if w := postMCPBody(h, "x", toolCallBody("create_task", args)); w.Code != http.StatusOK || !slices.Contains(f.calls, "Tasks.Create") {
		t.Errorf("got %d %.200q, calls %v", w.Code, w.Body.String(), f.calls)
	}
}

// userTokens はトークンに書いた ID の利用者を返す。
type userTokens struct{}

func (userTokens) Authenticate(_ context.Context, token string) (user.ID, error) {
	return user.ParseID(token)
}

func (userTokens) Find(_ context.Context, id user.ID) (user.User, error) {
	return user.User{ID: id}, nil
}

// holdingTasks は release が閉じるまで、タスクの作成を処理中のままにする。
type holdingTasks struct {
	TaskManager
	entered, release chan struct{}
}

func (h holdingTasks) Create(context.Context, user.ID, workspace.ID, project.ID, apptask.NewTask) (apptask.TaskView, error) {
	h.entered <- struct{}{}
	<-h.release
	return sampleView(), nil
}

// 大きい本文の要求は、利用者ごとと全体で、小さい要求より少ない数に絞る。小さい要求の枠は減らさない。
func TestNewHandler_LargeBodiesLimited(t *testing.T) {
	tasks := holdingTasks{entered: make(chan struct{}, MaxConcurrentRequests), release: make(chan struct{})}
	h := NewHandler(Deps{Tokens: userTokens{}, Users: userTokens{}, Tasks: tasks, ResourceMetadataURL: metadataURL})
	body := func(n int) string {
		id := uuid.NewString()
		return toolCallBody("create_task", `{"workspaceId":"`+id+`","projectId":"`+id+`","title":"t","body":"`+strings.Repeat("a", n)+`"}`)
	}
	small, large := body(1), body(smallBodyBytes)
	a, b, c := user.NewID().String(), user.NewID().String(), user.NewID().String()

	var wg sync.WaitGroup
	hold := func(token, body string) {
		t.Helper()
		done := make(chan *httptest.ResponseRecorder, 1)
		wg.Go(func() { done <- postMCPBody(h, token, body) })
		select {
		case <-tasks.entered:
		case w := <-done:
			t.Errorf("held request finished early: %d %.200q", w.Code, w.Body.String())
		}
	}
	refused := func(what, token string) {
		t.Helper()
		done := make(chan *httptest.ResponseRecorder, 1)
		wg.Go(func() { done <- postMCPBody(h, token, large) })
		select {
		case <-tasks.entered:
			t.Errorf("%s: the request reached the tool, want 429", what)
		case w := <-done:
			if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
				t.Errorf("%s: got %d %.200q, want 429 with Retry-After", what, w.Code, w.Body.String())
			}
		}
	}
	hold(a, large)
	refused("2nd large request of one user", a)
	hold(a, small)
	hold(b, large)
	refused("over the process limit", c)
	hold(c, small)
	close(tasks.release)
	wg.Wait()
	if w := postMCPBody(h, c, large); w.Code != http.StatusOK {
		t.Errorf("after release: got %d, want 200", w.Code)
	}
}

// stuckTasks は ctx が終わるまで返らない道具の処理(止まった DB の問い合わせなど)。
type stuckTasks struct {
	TaskManager
	entered chan struct{}
	release chan struct{} // テストが失敗しても、srv.Close を待たせないために閉じる
}

func (s stuckTasks) Create(ctx context.Context, _ user.ID, _ workspace.ID, _ project.ID, _ apptask.NewTask) (apptask.TaskView, error) {
	close(s.entered)
	select {
	case <-ctx.Done():
	case <-s.release:
	}
	return apptask.TaskView{}, ctx.Err()
}

// 応答を読まない要求と、道具の処理が止まった要求も、期限が来たら打ち切って枠を戻す。本番と同じルータ(gin の
// ResponseWriter の包み)を通して確かめる。
func TestNewHandler_SlotReleasedAfterTimeout(t *testing.T) {
	old := requestTimeout
	requestTimeout = 4 * time.Second // 応答を作り始めるまでに、-race で 1 秒近く掛かる
	t.Cleanup(func() { requestTimeout = old })
	gin.SetMode(gin.TestMode)

	id := uuid.NewString()
	// 形の合わない引数を折り返す約 6 MB の応答。ソケットのバッファに収まらず、読まれなければ書き込みが止まる。
	unread := toolCallBody("list_tasks", `{"workspaceId":"`+id+`","assignees":[{"id":"x","kind":"`+strings.Repeat("\x7f", 1_250_000)+`"}]}`)
	stuck := toolCallBody("create_task", `{"workspaceId":"`+id+`","projectId":"`+id+`","title":"t","body":"`+strings.Repeat("a", smallBodyBytes)+`"}`)
	for name, body := range map[string]string{"応答を読まない": unread, "道具の処理が止まる": stuck} {
		t.Run(name, func(t *testing.T) {
			tasks := stuckTasks{entered: make(chan struct{}), release: make(chan struct{})}
			h := NewHandler(Deps{Tokens: userTokens{}, Users: userTokens{}, Tasks: tasks, ResourceMetadataURL: metadataURL})
			srv := httptest.NewServer(httpapi.NewMCPRouter(httpapi.MCPDeps{
				OAuth: httpapi.NewOAuthEndpoints(nil, "https://mcp.example", "https://relaydesk.example", time.Now), MCP: h,
			}))
			token := user.NewID().String()

			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(srv.Close)
			t.Cleanup(func() { close(tasks.release) })
			t.Cleanup(func() { _ = conn.Close() }) // 先に閉じる(srv.Close は処理中の要求を待つ)
			_ = conn.(*net.TCPConn).SetReadBuffer(4 << 10)
			_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
			if _, err := fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\n"+
				"Accept: application/json, text/event-stream\r\nContent-Length: %d\r\n\r\n%s", token, len(body), body); err != nil {
				t.Fatal(err)
			}
			// 枠を取って処理しているところまで待つ(応答は始まりだけを読み、続きを読まない)。
			if body == stuck {
				<-tasks.entered
			} else if _, err := io.ReadFull(conn, make([]byte, 512)); err != nil {
				t.Fatalf("response did not start: %v", err)
			}

			post := func() int {
				req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp",
					strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"`+strings.Repeat("a", smallBodyBytes)+`"}}`))
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = res.Body.Close() }()
				_, _ = io.Copy(io.Discard, res.Body)
				return res.StatusCode
			}
			if code := post(); code != http.StatusTooManyRequests {
				t.Fatalf("while the slot is held: got %d, want 429", code)
			}
			code := 0
			for end := time.Now().Add(20 * time.Second); code != http.StatusOK && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				code = post()
			}
			if code != http.StatusOK {
				t.Errorf("after the timeout: got %d, want 200", code)
			}
		})
	}
}

// 知らせの購読(subscriptions/listen)は、送る知らせが無いので、開いたままにせずすぐ終える(枠を握らせない)。
func TestNewHandler_ListenEndsImmediately(t *testing.T) {
	h := NewHandler(Deps{Tokens: fakeTokens{id: testUser.ID}, Users: fakeUsers{u: testUser}, ResourceMetadataURL: metadataURL})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true,"promptsListChanged":true,`+
			`"resourcesListChanged":true,"resourceSubscriptions":["x://y"]},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",`+
			`"io.modelcontextprotocol/clientInfo":{"name":"t","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}}}`))
	req.Header.Set("Authorization", "Bearer x")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if ctx.Err() != nil {
		t.Error("the listen stayed open until the request was cancelled")
	}
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"result"`) {
		t.Errorf("got %d %q, want a result", w.Code, w.Body.String())
	}
}

// 名乗る機能は道具とログだけで、道具の変更の知らせは名乗らない。
func TestNewHandler_Capabilities(t *testing.T) {
	h := NewHandler(Deps{Tokens: fakeTokens{id: testUser.ID}, Users: fakeUsers{u: testUser}, ResourceMetadataURL: metadataURL})
	w := postMCPBody(h, "x", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if want := `"capabilities":{"logging":{},"tools":{}}`; w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
		t.Errorf("got %d %s, want %s", w.Code, w.Body.String(), want)
	}
}

// 同時に処理する要求は、プロセスごと・利用者ごとの上限までで、超えた要求は待たせず 429 にする。終わった要求の枠は戻る。
func TestLimitConcurrency(t *testing.T) {
	const maxTotal, maxPerUser = 4, 2
	a, b, c := user.NewID(), user.NewID(), user.NewID()
	release := make(chan struct{})
	entered := make(chan struct{}, 16)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
	})
	h := auth.RequireBearerToken(func(ctx context.Context, _ string, r *http.Request) (*auth.TokenInfo, error) {
		id, _ := user.ParseID(r.Header.Get("X-User"))
		return &auth.TokenInfo{UserID: id.String(), Expiration: time.Now().Add(time.Minute), Extra: map[string]any{userKey: user.User{ID: id}}}, nil
	}, nil)(limitConcurrency(inflight.NewLimiter(maxTotal, maxPerUser), inner))

	do := func(id user.ID) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer x")
		req.Header.Set("X-User", id.String())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	var wg sync.WaitGroup
	start := func(id user.ID) {
		wg.Add(1)
		go func() { defer wg.Done(); do(id) }()
		<-entered
	}
	start(a)
	start(a)
	if w := do(a); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("3rd request of one user: %d, want 429 with Retry-After", w.Code)
	}
	start(b)
	start(b)
	// プロセスの上限(4)に達したので、枠の余っている利用者も断る。
	if w := do(c); w.Code != http.StatusTooManyRequests {
		t.Errorf("over the process limit: %d, want 429", w.Code)
	}
	close(release)
	wg.Wait()
	// 終わったあとは、また通る。
	release = make(chan struct{})
	close(release)
	if w := do(c); w.Code != http.StatusOK {
		t.Errorf("after release: %d, want 200", w.Code)
	}
}

// 要求を一斉に送っても、処理中の数がプロセスの上限を超えない。
func TestLimitConcurrency_NeverExceedsLimit(t *testing.T) {
	const maxTotal = 3
	var inFlight, peak atomic.Int32
	inner := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			continue
		}
		time.Sleep(5 * time.Millisecond)
	})
	l := inflight.NewLimiter(maxTotal, maxTotal)
	h := auth.RequireBearerToken(func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{Expiration: time.Now().Add(time.Minute), Extra: map[string]any{userKey: user.User{ID: user.NewID()}}}, nil
	}, nil)(limitConcurrency(l, inner))
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			req.Header.Set("Authorization", "Bearer x")
			h.ServeHTTP(httptest.NewRecorder(), req)
		}()
	}
	wg.Wait()
	if got := peak.Load(); got > maxTotal || got == 0 {
		t.Errorf("peak in flight = %d, want 1..%d", got, maxTotal)
	}
	// 終わった要求の枠はすべて戻っている(1 人で全部取れる)。
	id := user.NewID()
	for i := range maxTotal {
		if !l.Acquire(id) {
			t.Fatalf("slot %d is still taken after all requests finished", i)
		}
	}
}
