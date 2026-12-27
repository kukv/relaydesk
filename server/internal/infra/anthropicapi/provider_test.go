package anthropicapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2/option"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/infra/anthropicapi"
)

// fakeJWT は投影トークンの代わり。エラーの文に漏れないことを確かめる。gitleaks が本物の JWT と見なさないよう、
// JWT の形(eyJ で始まる 3 つの部分)にはしない。
const fakeJWT = "fake-header.fake-payload.fake-signature"

// accessToken は交換で返すアクセストークン。
const accessToken = "sk-ant-oat01-test"

// fakeAPI は Messages API とトークンの交換の口の代わり。受けた要求を残し、決めた応答を順に返す。
// bodies と headers は Messages の要求だけを残す。交換は exchange が答え(nil なら成功)、exchanges に本文を残す。
type fakeAPI struct {
	t         *testing.T
	mu        sync.Mutex
	responses []func(w http.ResponseWriter)
	bodies    [][]byte
	headers   []http.Header
	exchange  func(w http.ResponseWriter)
	exchanges [][]byte
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	if r.URL.Path == "/v1/oauth/token" {
		f.exchanges = append(f.exchanges, body)
		exchange := f.exchange
		f.mu.Unlock()
		if exchange == nil {
			exchange = exchanged
		}
		exchange(w)
		return
	}
	n := len(f.bodies)
	f.bodies = append(f.bodies, body)
	f.headers = append(f.headers, r.Header.Clone())
	f.mu.Unlock()
	if r.URL.Path != "/v1/messages" || n >= len(f.responses) {
		f.t.Errorf("想定外の要求 %d: %s %s", n, r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.responses[n](w)
}

// exchanged は交換の成功の応答。
func exchanged(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"access_token":"` + accessToken + `","token_type":"Bearer","expires_in":600}`))
}

// sse は testdata の SSE を返す応答。
func sse(t *testing.T, name string) func(w http.ResponseWriter) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)
	}
}

// status は状態コードと API のエラーの本文を返す応答。本文にトークンを含め、エラーの文に漏れないことを確かめる。
func status(code int) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"some_error","message":"bad token ` + fakeJWT + ` ` + accessToken + `"}}`))
	}
}

// tokenFile は投影トークンを置いたファイルのパス。
func tokenFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(fakeJWT+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func federation(path string) anthropicapi.Federation {
	return anthropicapi.Federation{TokenFile: path, RuleID: "fdrl_example", OrganizationID: "00000000-0000-0000-0000-000000000000"}
}

func newFake(t *testing.T, responses ...func(w http.ResponseWriter)) (*fakeAPI, *anthropicapi.Provider) {
	t.Helper()
	return newFakeWith(t, tokenFile(t), nil, responses...)
}

// newFakeWith は投影トークンのパスと交換の応答を決めて newFake する。
func newFakeWith(t *testing.T, path string, exchange func(w http.ResponseWriter), responses ...func(w http.ResponseWriter)) (*fakeAPI, *anthropicapi.Provider) {
	t.Helper()
	f := &fakeAPI{t: t, responses: responses, exchange: exchange}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, anthropicapi.New(federation(path), option.WithBaseURL(srv.URL), option.WithMaxRetries(0))
}

// assertNoSecret はエラーの文に投影トークンもアクセストークンも無いことを確かめる。
func assertNoSecret(t *testing.T, err error) {
	t.Helper()
	if strings.Contains(err.Error(), fakeJWT) || strings.Contains(err.Error(), accessToken) {
		t.Errorf("エラーの文にトークンが入っている: %v", err)
	}
}

func userText(t *testing.T, p *anthropicapi.Provider, text string) json.RawMessage {
	t.Helper()
	m, err := p.UserTurn([]string{text}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func baseCall(t *testing.T, p *anthropicapi.Provider) appagentrun.Call {
	return appagentrun.Call{
		Model:  agent.ModelOpus55,
		Effort: agent.EffortHigh,
		System: "あなたはエージェントです。",
		Tools: []appagentrun.ToolSpec{{
			Name:        "read_task",
			Description: "タスクを読む",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"key": map[string]any{"type": "string"}},
				"required":   []string{"key"},
			},
		}},
		Messages: []json.RawMessage{userText(t, p, "見てください")},
	}
}

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("JSON を読めない: %v: %s", err, b)
	}
	return m
}

func TestProvider_ToolUse(t *testing.T) {
	f, p := newFake(t, sse(t, "tool_use.sse"))

	got, err := p.Next(t.Context(), baseCall(t, p))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Stop.IsToolUse() {
		t.Errorf("Stop = %q", got.Stop)
	}
	if len(got.ToolCalls) != 1 {
		t.Fatalf("ToolCalls = %+v", got.ToolCalls)
	}
	tc := got.ToolCalls[0]
	if tc.ID != "toolu_01" || tc.Name != "read_task" || string(tc.Input) != `{"key":"T-1"}` {
		t.Errorf("ToolCall = %+v (%s)", tc, tc.Input)
	}
	if got.Text != "タスクを読みます。" {
		t.Errorf("Text = %q", got.Text)
	}
	if want := (agentrun.Usage{Input: 100, CacheWrite: 20, CacheRead: 30, Output: 50}); got.Usage != want || got.Context != want {
		t.Errorf("Usage = %+v, Context = %+v, want %+v", got.Usage, got.Context, want)
	}

	if len(f.bodies) != 1 {
		t.Fatalf("要求の数 = %d", len(f.bodies))
	}
	// 交換したアクセストークンを Authorization の Bearer で送る。
	if k := f.headers[0].Get("Authorization"); k != "Bearer "+accessToken {
		t.Errorf("authorization = %q", k)
	}
	req := decode(t, f.bodies[0])
	if req["model"] != "claude-opus-5-5" {
		t.Errorf("model = %v", req["model"])
	}
	if req["max_tokens"] != float64(64000) {
		t.Errorf("max_tokens = %v", req["max_tokens"])
	}
	if oc, _ := req["output_config"].(map[string]any); oc["effort"] != "high" {
		t.Errorf("output_config = %v", req["output_config"])
	}
	if cc, _ := req["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
		t.Errorf("cache_control = %v", req["cache_control"])
	}
	if req["stream"] != true {
		t.Errorf("stream = %v", req["stream"])
	}
	tools, _ := req["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %v", req["tools"])
	}
	tool := tools[0].(map[string]any)
	schema, _ := tool["input_schema"].(map[string]any)
	if tool["name"] != "read_task" || tool["description"] != "タスクを読む" || schema["type"] != "object" ||
		schema["properties"] == nil || len(schema["required"].([]any)) != 1 {
		t.Errorf("tool = %v", tool)
	}
	sys, _ := req["system"].([]any)
	if len(sys) != 1 || sys[0].(map[string]any)["text"] != "あなたはエージェントです。" {
		t.Errorf("system = %v", req["system"])
	}
	// compaction で会話の側が変わっても、道具と指示文のキャッシュを読めるよう、指示文の末尾にも区切りを置く。
	if cc, _ := sys[0].(map[string]any)["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
		t.Errorf("system cache_control = %v", sys[0])
	}
	for _, k := range []string{"thinking", "tool_choice", "fallbacks"} {
		if _, ok := req[k]; ok {
			t.Errorf("%s を送っている: %v", k, req[k])
		}
	}
	// Bearer の認証に SDK が足す beta と、compaction と thinking の見積りの beta だけを送る。
	if b := strings.Join(f.headers[0].Values("Anthropic-Beta"), ","); b != "compact-2026-01-12,thinking-token-count-2026-05-13,oauth-2025-04-20" {
		t.Errorf("anthropic-beta = %q", b)
	}
}

// 長い作業の文脈をサーバ側で整理する(閾値の compaction)。道具を持つ要求で要約が道具を呼ばないよう、要約の指示を渡す。
func TestProvider_EnablesCompaction(t *testing.T) {
	for _, model := range []agent.Model{agent.ModelOpus56, agent.ModelSonnet56, agent.ModelOpus55, agent.ModelSonnet55, agent.ModelHaiku55, agent.ModelFable52} {
		t.Run(string(model), func(t *testing.T) {
			f, p := newFake(t, sse(t, "end_turn.sse"))
			call := baseCall(t, p)
			call.Model = model
			if _, err := p.Next(t.Context(), call); err != nil {
				t.Fatal(err)
			}
			// thinking-token-count は、途中で切れた呼び出しの thinking を見積るのに要る(TestProvider_PartialUsage)。
			for _, beta := range []string{"compact-2026-01-12", "thinking-token-count-2026-05-13"} {
				if !slices.Contains(strings.Split(strings.Join(f.headers[0].Values("Anthropic-Beta"), ","), ","), beta) {
					t.Errorf("anthropic-beta = %v, want %s", f.headers[0].Values("Anthropic-Beta"), beta)
				}
			}
			req := decode(t, f.bodies[0])
			cm, _ := req["context_management"].(map[string]any)
			edits, _ := cm["edits"].([]any)
			if len(edits) != 1 {
				t.Fatalf("context_management = %v", req["context_management"])
			}
			edit := edits[0].(map[string]any)
			if edit["type"] != "compact_20260112" {
				t.Errorf("edit = %v", edit)
			}
			if ins, _ := edit["instructions"].(string); !strings.Contains(ins, "<summary>") || !strings.Contains(ins, "Do not call any tools") {
				t.Errorf("instructions = %q", edit["instructions"])
			}
			// 閾値は CompactionTrigger(見積りに使う)と同じ。要約の後も止めずに続ける。
			if tr, _ := edit["trigger"].(map[string]any); tr["type"] != "input_tokens" || tr["value"] != float64(p.CompactionTrigger()) || p.CompactionTrigger() != 150_000 {
				t.Errorf("trigger = %v, CompactionTrigger = %d", edit["trigger"], p.CompactionTrigger())
			}
			if _, ok := edit["pause_after_compaction"]; ok {
				t.Errorf("pause_after_compaction を送っている: %v", edit["pause_after_compaction"])
			}
		})
	}
}

// compaction の反復の使用量も合計に入れる(上限と月の予算を正しく数えるため)。
func TestProvider_CompactionUsage(t *testing.T) {
	_, p := newFake(t, sse(t, "compaction.sse"))

	got, err := p.Next(t.Context(), baseCall(t, p))
	if err != nil {
		t.Fatal(err)
	}
	if want := (agentrun.Usage{Input: 182000, CacheWrite: 300, Output: 3540}); got.Usage != want {
		t.Errorf("Usage = %+v, want %+v", got.Usage, want)
	}
	// 次の呼び出しが送り直す文脈は、compaction の後の message の反復だけ。
	if want := (agentrun.Usage{Input: 2000, CacheWrite: 300, Output: 40}); got.Context != want {
		t.Errorf("Context = %+v, want %+v", got.Context, want)
	}
	if !got.Stop.IsEndTurn() || got.Text != "続けます。" || len(got.ToolCalls) != 0 {
		t.Errorf("reply = %+v", got)
	}
}

// compaction のブロックは、保存した手(Reply.Message)からそのまま送り返す。testdata の compaction のストリームの形は、
// 資料に例が無いので SDK の Accumulate(compaction_delta が content と encrypted_content を運ぶ)から推した。要約の無いブロックは content を null のまま返す。
func TestProvider_CompactionRoundTrip(t *testing.T) {
	tests := []struct {
		fixture   string
		want      string
		compacted bool
	}{
		{"compaction.sse", `{"type":"compaction","content":"<summary>WEB-7 を直している。</summary>","encrypted_content":"ZW5jcnlwdGVk","signature":"c2lnLWNvbXBhY3Q=","tool_changes":[]}`, true},
		// 要約の無いブロックは API が無視するので、前の手を送らずに済ませる区切りにはしない。
		{"compaction_null.sse", `{"type":"compaction","content":null,"encrypted_content":null,"signature":null}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			f, p := newFake(t, sse(t, tt.fixture), sse(t, "end_turn.sse"))

			call := baseCall(t, p)
			first, err := p.Next(t.Context(), call)
			if err != nil {
				t.Fatal(err)
			}
			var stored struct {
				Content []json.RawMessage `json:"content"`
			}
			if err := json.Unmarshal(first.Message, &stored); err != nil {
				t.Fatal(err)
			}
			if len(stored.Content) != 2 {
				t.Fatalf("message = %s", first.Message)
			}
			assertSameJSON(t, stored.Content[0], []byte(tt.want))
			if first.Compacted != tt.compacted {
				t.Errorf("Compacted = %v, want %v", first.Compacted, tt.compacted)
			}

			call.Messages = append(call.Messages, first.Message, userText(t, p, "続けて"))
			if _, err := p.Next(t.Context(), call); err != nil {
				t.Fatal(err)
			}
			var req struct {
				Messages []json.RawMessage `json:"messages"`
			}
			if err := json.Unmarshal(f.bodies[1], &req); err != nil {
				t.Fatal(err)
			}
			if len(req.Messages) != 3 {
				t.Fatalf("messages = %d", len(req.Messages))
			}
			assertSameJSON(t, req.Messages[1], first.Message)
		})
	}
}

func TestProvider_Refusal(t *testing.T) {
	_, p := newFake(t, sse(t, "refusal.sse"))

	got, err := p.Next(t.Context(), baseCall(t, p))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Stop.IsRefusal() || got.RefusalCategory != "cyber" {
		t.Errorf("Stop = %q, RefusalCategory = %q", got.Stop, got.RefusalCategory)
	}
	if len(got.ToolCalls) != 0 {
		t.Errorf("ToolCalls = %+v", got.ToolCalls)
	}
}

func TestProvider_UsageIterations(t *testing.T) {
	_, p := newFake(t, sse(t, "iterations.sse"))

	got, err := p.Next(t.Context(), baseCall(t, p))
	if err != nil {
		t.Fatal(err)
	}
	if want := (agentrun.Usage{Input: 30, CacheWrite: 5, CacheRead: 7, Output: 9}); got.Usage != want {
		t.Errorf("Usage = %+v, want %+v", got.Usage, want)
	}
	// 文脈は最後の message の反復。
	if want := (agentrun.Usage{Input: 20, CacheWrite: 4, CacheRead: 5, Output: 6}); got.Context != want {
		t.Errorf("Context = %+v, want %+v", got.Context, want)
	}
	if !got.Stop.IsEndTurn() {
		t.Errorf("Stop = %q", got.Stop)
	}
}

func TestProvider_Errors(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	tests := []struct {
		name string
		p    func(t *testing.T) *anthropicapi.Provider
		want error
	}{
		// SDK は 401 のときに一度交換し直して再送するので、応答を 2 つ用意する。
		{"401", func(t *testing.T) *anthropicapi.Provider { _, p := newFake(t, status(401), status(401)); return p }, appagentrun.ErrUnauthorized},
		{"429", func(t *testing.T) *anthropicapi.Provider { _, p := newFake(t, status(429)); return p }, appagentrun.ErrTransient},
		{"500", func(t *testing.T) *anthropicapi.Provider { _, p := newFake(t, status(500)); return p }, appagentrun.ErrTransient},
		{"529", func(t *testing.T) *anthropicapi.Provider { _, p := newFake(t, status(529)); return p }, appagentrun.ErrTransient},
		{"400", func(t *testing.T) *anthropicapi.Provider { _, p := newFake(t, status(400)); return p }, appagentrun.ErrRejected},
		{"403", func(t *testing.T) *anthropicapi.Provider { _, p := newFake(t, status(403)); return p }, appagentrun.ErrRejected},
		{"ストリームの途中のエラー", func(t *testing.T) *anthropicapi.Provider { _, p := newFake(t, sse(t, "overloaded.sse")); return p }, appagentrun.ErrTransient},
		{"接続の失敗", func(t *testing.T) *anthropicapi.Provider {
			return anthropicapi.New(federation(tokenFile(t)), option.WithBaseURL(closedURL), option.WithMaxRetries(0))
		}, appagentrun.ErrTransient},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.p(t)
			got, err := p.Next(t.Context(), baseCall(t, p))
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			assertNoSecret(t, err)
			// 課金されうるのはストリームが始まった後の失敗だけ。
			if want := tt.name == "ストリームの途中のエラー"; (got.Usage != agentrun.Usage{}) != want {
				t.Errorf("Usage = %+v, want counted = %v", got.Usage, want)
			}
		})
	}
}

func TestProvider_Messages401Reexchanges(t *testing.T) {
	f, p := newFake(t, status(401), status(401))

	if _, err := p.Next(t.Context(), baseCall(t, p)); !errors.Is(err, appagentrun.ErrUnauthorized) {
		t.Fatalf("err = %v", err)
	}
	// SDK は 401 のときに一度交換し直して再送する。
	if len(f.exchanges) != 2 || len(f.bodies) != 2 {
		t.Errorf("交換 %d 回・Messages %d 回", len(f.exchanges), len(f.bodies))
	}
}

func TestProvider_ExchangesOnce(t *testing.T) {
	f, p := newFake(t, sse(t, "end_turn.sse"), sse(t, "end_turn.sse"))

	for range 2 {
		if _, err := p.Next(t.Context(), baseCall(t, p)); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.exchanges) != 1 || len(f.bodies) != 2 {
		t.Errorf("交換 %d 回・Messages %d 回", len(f.exchanges), len(f.bodies))
	}
}

func TestProvider_ExchangeSendsIdentityToken(t *testing.T) {
	f, p := newFake(t, sse(t, "end_turn.sse"))

	if _, err := p.Next(t.Context(), baseCall(t, p)); err != nil {
		t.Fatal(err)
	}
	if len(f.exchanges) != 1 {
		t.Fatalf("交換 %d 回", len(f.exchanges))
	}
	req := decode(t, f.exchanges[0])
	if req["grant_type"] != "urn:ietf:params:oauth:grant-type:jwt-bearer" || req["assertion"] != fakeJWT ||
		req["federation_rule_id"] != "fdrl_example" || req["organization_id"] != "00000000-0000-0000-0000-000000000000" {
		t.Errorf("交換の要求 = %v", req)
	}
	for _, k := range []string{"service_account_id", "workspace_id"} {
		if _, ok := req[k]; ok {
			t.Errorf("%s を送っている: %v", k, req[k])
		}
	}
}

func TestProvider_ExchangeRejected(t *testing.T) {
	for _, code := range []int{400, 401, 403} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			f, p := newFakeWith(t, tokenFile(t), status(code))

			_, err := p.Next(t.Context(), baseCall(t, p))
			if !errors.Is(err, appagentrun.ErrUnauthorized) {
				t.Fatalf("err = %v", err)
			}
			assertNoSecret(t, err)
			if want := fmt.Sprintf("token exchange rejected (status %d)", code); !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want %q を含む", err, want)
			}
			if len(f.bodies) != 0 {
				t.Errorf("Messages を %d 回呼んだ", len(f.bodies))
			}
		})
	}
}

func TestProvider_ExchangeServerError(t *testing.T) {
	_, p := newFakeWith(t, tokenFile(t), status(503))

	_, err := p.Next(t.Context(), baseCall(t, p))
	if !errors.Is(err, appagentrun.ErrTransient) {
		t.Fatalf("err = %v", err)
	}
	assertNoSecret(t, err)
	if !strings.Contains(err.Error(), "token exchange unavailable (status 503)") {
		t.Errorf("err = %v, 交換の 5xx と分からない", err)
	}
}

// 交換の先に繋がらなければ、交換の 5xx とは別の文(接続の失敗)にする。
func TestProvider_ExchangeConnectionFailed(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	p := anthropicapi.New(federation(tokenFile(t)), option.WithBaseURL(closedURL), option.WithMaxRetries(0))

	_, err := p.Next(t.Context(), baseCall(t, p))
	if !errors.Is(err, appagentrun.ErrTransient) {
		t.Fatalf("err = %v", err)
	}
	assertNoSecret(t, err)
	if !strings.Contains(err.Error(), "connection failed") || strings.Contains(err.Error(), "token exchange") {
		t.Errorf("err = %v, 接続の失敗と分からない", err)
	}
}

func TestProvider_TokenFileMissing(t *testing.T) {
	for name, path := range map[string]func(t *testing.T) string{
		"無い": func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing") },
		"空": func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "token")
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		},
	} {
		t.Run(name, func(t *testing.T) {
			file := path(t)
			f, p := newFakeWith(t, file, nil)

			_, err := p.Next(t.Context(), baseCall(t, p))
			if !errors.Is(err, appagentrun.ErrUnauthorized) {
				t.Fatalf("err = %v", err)
			}
			if !strings.Contains(err.Error(), "identity token unreadable") || strings.Contains(err.Error(), "token exchange rejected") {
				t.Errorf("err = %v, 投影トークンを読めないと分からない", err)
			}
			if strings.Contains(err.Error(), file) {
				t.Errorf("エラーの文にパスが入っている: %v", err)
			}
			if len(f.exchanges) != 0 || len(f.bodies) != 0 {
				t.Errorf("交換 %d 回・Messages %d 回", len(f.exchanges), len(f.bodies))
			}
		})
	}
}

func TestProvider_Canceled(t *testing.T) {
	_, p := newFake(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Next(ctx, baseCall(t, p)); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// events は SSE のイベント(data の JSON)をこの順に返し、そこで接続を閉じる応答。
func events(data ...string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, d := range data {
			var e struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal([]byte(d), &e)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, d)
		}
	}
}

const (
	evStart    = `{"type":"message_start","message":{"id":"msg_09","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":2000,"cache_creation_input_tokens":300,"cache_read_input_tokens":5000,"output_tokens":3}}}`
	evThinking = `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`
	evThought  = `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"","estimated_tokens":150}}`
	evNoCount  = `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"","estimated_tokens":null}}`
	evSigned   = `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"c2lnbmF0dXJl"}}`
	evText     = `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`
	evWrote    = `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"直しました。"}}`
	evTool     = `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_9","name":"read_task","input":{}}}`
	evInput    = `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"key\":\"TM-1\"}"}}`
	evProgress = `{"type":"message_delta","delta":{"stop_reason":null,"stop_sequence":null,"stop_details":null},"usage":{"output_tokens":900}}`
	evEnd      = `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null,"stop_details":null},"usage":{"output_tokens":70}}`
	evCompact  = `{"type":"content_block_start","index":0,"content_block":{"type":"compaction","content":null,"encrypted_content":null,"signature":null}}`
	evError    = `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`
)

// 途中で切れた・失敗したストリームは、受け取った使用量をエラーと一緒に返す。出力は、確定値(止まった理由の付いた
// message_delta)が無ければ、受け取った usage と、thinking の見積りと本文の長さ(3 バイトで 1 トークン)の大きい方。
func TestProvider_PartialUsage(t *testing.T) {
	started := agentrun.Usage{Input: 2000, CacheWrite: 300, CacheRead: 5000}
	with := func(output int64) agentrun.Usage {
		u := started
		u.Output = output
		return u
	}
	tests := []struct {
		name   string
		events []string
		want   agentrun.Usage
	}{
		{"始まってすぐ切れた", []string{evStart}, with(3)},
		{"thinking の途中で切れた", []string{evStart, evThinking, evThought, evNoCount, evThought}, with(300)},
		// 本文は 18 バイト、道具の入力は 14 バイト(合わせて 32 バイトで 11 トークン)。
		{"本文と道具の入力", []string{evStart, evThinking, evThought, evSigned, evText, evWrote, evTool, evInput}, with(161)},
		{"途中の message_delta の方が大きい", []string{evStart, evThinking, evThought, evProgress}, with(900)},
		{"API のエラー", []string{evStart, evThinking, evThought, evError}, with(150)},
		// 組み立てに失敗しても(ブロックの始まりが抜けている)、確定値はその後の message_delta から読む。
		{"組み立ての失敗", []string{evStart, evThinking, evThought, evThought, evInput, evEnd}, with(70)},
		// 要約の入力は最後の message_delta の iterations にしか入らないので、閾値(150,000)を読んだとみなす。
		{"compaction の途中で切れた", []string{evStart, evCompact}, agentrun.Usage{Input: 152_000, CacheWrite: 300, CacheRead: 5000, Output: 3}},
		{"始まる前に切れた", nil, agentrun.Usage{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, p := newFake(t, events(tt.events...))
			got, err := p.Next(t.Context(), baseCall(t, p))
			if !errors.Is(err, appagentrun.ErrTransient) {
				t.Fatalf("err = %v, want ErrTransient", err)
			}
			if got.Usage != tt.want {
				t.Errorf("Usage = %+v, want %+v", got.Usage, tt.want)
			}
		})
	}
}

// cancelAtEOF は Messages の応答の本文を読み終えたところで cancel を呼び、続きを待っていた読み取りが取り消された形にする。
type cancelAtEOF struct{ cancel context.CancelFunc }

func (c cancelAtEOF) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && r.URL.Path == "/v1/messages" {
		resp.Body = &canceledBody{ReadCloser: resp.Body, cancel: c.cancel}
	}
	return resp, err
}

type canceledBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *canceledBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		b.cancel()
		err = context.Canceled
	}
	return n, err
}

// 呼び出しの途中で取り消したら、ctx のエラーと一緒に、それまでの使用量を返す。
func TestProvider_CanceledReturnsPartialUsage(t *testing.T) {
	srv := httptest.NewServer(&fakeAPI{t: t, responses: []func(w http.ResponseWriter){events(evStart, evThinking, evThought)}})
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := anthropicapi.New(federation(tokenFile(t)), option.WithBaseURL(srv.URL), option.WithMaxRetries(0),
		option.WithHTTPClient(&http.Client{Transport: cancelAtEOF{cancel: cancel}}))

	got, err := p.Next(ctx, baseCall(t, p))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if want := (agentrun.Usage{Input: 2000, CacheWrite: 300, CacheRead: 5000, Output: 150}); got.Usage != want {
		t.Errorf("Usage = %+v, want %+v", got.Usage, want)
	}
}

func TestProvider_UserTurn(t *testing.T) {
	p := anthropicapi.New(anthropicapi.Federation{})
	got, err := p.UserTurn([]string{"続けてください"}, []appagentrun.ToolOutput{
		{ToolUseID: "toolu_01", Content: "結果 1"},
		{ToolUseID: "toolu_02", Content: "失敗した", IsError: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Role    string `json:"role"`
		Content []struct {
			Type      string `json:"type"`
			ToolUseID string `json:"tool_use_id"`
			IsError   bool   `json:"is_error"`
			Text      string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatal(err)
	}
	if m.Role != "user" || len(m.Content) != 3 {
		t.Fatalf("message = %s", got)
	}
	c := m.Content
	if c[0].Type != "tool_result" || c[0].ToolUseID != "toolu_01" || c[0].IsError ||
		c[1].Type != "tool_result" || c[1].ToolUseID != "toolu_02" || !c[1].IsError ||
		c[2].Type != "text" || c[2].Text != "続けてください" {
		t.Errorf("content = %s", got)
	}
	if !strings.Contains(string(got), "結果 1") {
		t.Errorf("ツールの結果の文が無い: %s", got)
	}
}

func TestProvider_HistoryRoundTrip(t *testing.T) {
	f, p := newFake(t, sse(t, "tool_use.sse"), sse(t, "end_turn.sse"), sse(t, "end_turn.sse"))

	call := baseCall(t, p)
	first, err := p.Next(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	result, err := p.UserTurn(nil, []appagentrun.ToolOutput{{ToolUseID: "toolu_01", Content: "{}"}})
	if err != nil {
		t.Fatal(err)
	}
	call.Messages = append(call.Messages, first.Message, result)
	second, err := p.Next(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Stop.IsEndTurn() || second.Text != "終わりました。" {
		t.Errorf("second = %+v", second)
	}

	var req struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(f.bodies[1], &req); err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 3 {
		t.Fatalf("messages = %d", len(req.Messages))
	}
	assertSameJSON(t, req.Messages[1], first.Message)
	assertSameJSON(t, req.Messages[2], result)

	// thinking のブロックが署名ごと残っている。
	var assistant struct {
		Role    string           `json:"role"`
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(req.Messages[1], &assistant); err != nil {
		t.Fatal(err)
	}
	if assistant.Role != "assistant" || len(assistant.Content) != 3 {
		t.Fatalf("assistant = %s", req.Messages[1])
	}
	th := assistant.Content[0]
	if th["type"] != "thinking" || th["thinking"] != "タスクを読む。" || th["signature"] != "c2lnbmF0dXJlLTE=" {
		t.Errorf("thinking = %v", th)
	}
	tu := assistant.Content[2]
	if tu["type"] != "tool_use" || tu["id"] != "toolu_01" || tu["input"].(map[string]any)["key"] != "T-1" {
		t.Errorf("tool_use = %v", tu)
	}

	// 考えの文が省かれた(空の)thinking のブロックも、空の文と署名のまま戻る。
	call.Messages = append(call.Messages, second.Message, userText(t, p, "もう一度"))
	if _, err := p.Next(t.Context(), call); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(f.bodies[2], &req); err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 5 {
		t.Fatalf("messages = %d", len(req.Messages))
	}
	assertSameJSON(t, req.Messages[3], second.Message)
	if err := json.Unmarshal(req.Messages[3], &assistant); err != nil {
		t.Fatal(err)
	}
	text, ok := assistant.Content[0]["thinking"]
	if !ok || text != "" || assistant.Content[0]["type"] != "thinking" || assistant.Content[0]["signature"] != "c2lnbmF0dXJlLTI=" {
		t.Errorf("empty thinking = %v", assistant.Content[0])
	}
}

func assertSameJSON(t *testing.T, got, want []byte) {
	t.Helper()
	// 一度値に読んでから書き直し、空白とキーの順の違いを無くして比べる。
	normalize := func(b []byte) []byte {
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatalf("JSON を読めない: %v: %s", err, b)
		}
		out, _ := json.Marshal(v)
		return out
	}
	if !bytes.Equal(normalize(got), normalize(want)) {
		t.Errorf("JSON が違う:\n got  %s\n want %s", got, want)
	}
}

// Call の effort を output_config.effort で送る。
func TestBuildParamsUsesCallEffort(t *testing.T) {
	f, p := newFake(t, sse(t, "tool_use.sse"))
	c := baseCall(t, p)
	c.Effort = agent.EffortMax

	if _, err := p.Next(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if len(f.bodies) != 1 {
		t.Fatalf("要求の数 = %d", len(f.bodies))
	}
	if oc, _ := decode(t, f.bodies[0])["output_config"].(map[string]any); oc["effort"] != "max" {
		t.Errorf("output_config = %v", decode(t, f.bodies[0])["output_config"])
	}
}
