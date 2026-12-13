// Package anthropicapi は Anthropic の Messages API で appagentrun.Provider を満たす。
// 認証は Workload Identity Federation(WIF)。投影トークンをアクセストークンに交換し、デプロイ全体で 1 つを使う。
package anthropicapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

// maxTokens は 1 回の応答の出力の上限。
const maxTokens = 64000

// Provider は appagentrun.Provider の実装。
type Provider struct {
	client anthropic.Client
}

var _ appagentrun.Provider = (*Provider)(nil)

// MaxOutputTokens は 1 回の応答の出力の上限(要求の max_tokens)。
func (p *Provider) MaxOutputTokens() int64 { return maxTokens }

// Federation は WIF の設定。TokenFile は投影トークンのファイルのパス。ServiceAccountID と WorkspaceID は任意。
type Federation struct {
	TokenFile, RuleID, OrganizationID, ServiceAccountID, WorkspaceID string
}

// exchangePath は SDK がアクセストークンの交換に使うパス。
const exchangePath = "/v1/oauth/token"

// errIdentityUnreadable は投影トークンを読めない印。SDK の文(パスを含む)の代わりに返す。
var errIdentityUnreadable = errors.New("anthropic: identity token unreadable")

// exchangeStatusError は交換の応答が拒否(400・401・403)か、サーバのエラー(5xx)だった印。SDK の交換の失敗の型は
// 外から見えないので、自分の印を SDK に %w で包ませて classify で見分ける。文には状態コードだけを入れる。
type exchangeStatusError struct {
	status int
}

func (e *exchangeStatusError) Error() string {
	return fmt.Sprintf("anthropic: token exchange status %d", e.status)
}

// exchangeTransport は交換の応答の 400・401・403 と 5xx を exchangeStatusError に変える。ほかの要求と応答は素通しにする。
type exchangeTransport struct {
	next http.RoundTripper
}

func (t exchangeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err != nil || req.URL.Path != exchangePath {
		return resp, err
	}
	switch code := resp.StatusCode; {
	case code == http.StatusBadRequest, code == http.StatusUnauthorized, code == http.StatusForbidden, code >= 500:
		_ = resp.Body.Close()
		return nil, &exchangeStatusError{status: code}
	}
	return resp, nil
}

// New は Provider を作る。環境変数(ANTHROPIC_API_KEY・ANTHROPIC_BASE_URL など)は読まない。
// 交換したアクセストークンは SDK が持ち、切れる前に交換し直す。
// opts はテストで送り先を変えるときなどに使う。SDK の再試行は既定(2 回)のまま。
// 交換が拒まれたときも、SDK が再試行(MaxRetries)してから ErrUnauthorized を返す。
func New(f Federation, opts ...option.RequestOption) *Provider {
	// 前の既定(http.DefaultClient)と同じく、時間切れは付けずに DefaultTransport を使う。
	// 交換は SDK がこのクライアントで送るので、WithFederationTokenProvider より前に渡す。
	client := &http.Client{Transport: exchangeTransport{next: http.DefaultTransport}}
	readToken := option.IdentityTokenFile(f.TokenFile)
	identity := func(ctx context.Context) (string, error) {
		token, err := readToken(ctx)
		if err != nil {
			// SDK の文(パスを含む)は捨て、印だけを返す。
			return "", errIdentityUnreadable
		}
		return token, nil
	}
	base := []option.RequestOption{
		option.WithoutEnvironmentDefaults(),
		option.WithHTTPClient(client),
		option.WithFederationTokenProvider(identity, option.FederationOptions{
			FederationRuleID: f.RuleID,
			OrganizationID:   f.OrganizationID,
			ServiceAccountID: f.ServiceAccountID,
			WorkspaceID:      f.WorkspaceID,
		}),
	}
	return &Provider{client: anthropic.NewClient(append(base, opts...)...)}
}

func (p *Provider) Next(ctx context.Context, c appagentrun.Call) (appagentrun.Reply, error) {
	params, err := buildParams(c)
	if err != nil {
		return appagentrun.Reply{}, err
	}
	stream := p.client.Messages.NewStreaming(ctx, params)
	defer func() { _ = stream.Close() }()
	var msg anthropic.Message
	var accErr error
	for stream.Next() {
		if accErr == nil {
			accErr = msg.Accumulate(stream.Current())
		}
	}
	if err := stream.Err(); err != nil {
		return appagentrun.Reply{}, classify(ctx, err)
	}
	if ctx.Err() != nil {
		return appagentrun.Reply{}, ctx.Err()
	}
	if accErr != nil || msg.StopReason == "" {
		// 応答の組み立てに失敗した・ストリームが途中で切れた。呼び直せば通りうる。
		return appagentrun.Reply{}, fmt.Errorf("%w: anthropic: incomplete stream", appagentrun.ErrTransient)
	}
	return toReply(msg)
}

func buildParams(c appagentrun.Call) (anthropic.MessageNewParams, error) {
	messages := make([]anthropic.MessageParam, 0, len(c.Messages))
	for i, raw := range c.Messages {
		var m anthropic.MessageParam
		if err := json.Unmarshal(raw, &m); err != nil {
			return anthropic.MessageNewParams{}, fmt.Errorf("%w: anthropic: message %d: %v", appagentrun.ErrRejected, i, err)
		}
		messages = append(messages, m)
	}
	tools := make([]anthropic.ToolUnionParam, 0, len(c.Tools))
	for _, t := range c.Tools {
		// type は常に object なので SDK の既定に任せ、残り(properties・required など)をそのまま渡す。
		schema := maps.Clone(t.InputSchema)
		delete(schema, "type")
		tools = append(tools, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.ToolInputSchemaParam{ExtraFields: schema},
		}})
	}
	return anthropic.MessageNewParams{
		Model:        anthropic.Model(c.Model),
		MaxTokens:    maxTokens,
		System:       []anthropic.TextBlockParam{{Text: c.System}},
		Tools:        tools,
		Messages:     messages,
		CacheControl: anthropic.NewCacheControlEphemeralParam(),
		OutputConfig: anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffort(c.Effort)},
	}, nil
}

func toReply(msg anthropic.Message) (appagentrun.Reply, error) {
	b, err := json.Marshal(msg.ToParam())
	if err != nil {
		return appagentrun.Reply{}, fmt.Errorf("%w: anthropic: marshal message: %v", appagentrun.ErrRejected, err)
	}
	r := appagentrun.Reply{Message: b, Stop: toStop(msg.StopReason), Usage: usageOf(msg)}
	var text strings.Builder
	for _, block := range msg.Content {
		switch v := block.AsAny().(type) {
		case anthropic.TextBlock:
			text.WriteString(v.Text)
		case anthropic.ToolUseBlock:
			r.ToolCalls = append(r.ToolCalls, appagentrun.ToolCall{ID: v.ID, Name: v.Name, Input: json.RawMessage(v.JSON.Input.Raw())})
		}
	}
	r.Text = text.String()
	if r.Stop.IsRefusal() {
		r.RefusalCategory = string(msg.StopDetails.Category)
	}
	return r, nil
}

func toStop(s anthropic.StopReason) appagentrun.Stop {
	switch s {
	case anthropic.StopReasonEndTurn:
		return appagentrun.StopEndTurn
	case anthropic.StopReasonToolUse:
		return appagentrun.StopToolUse
	case anthropic.StopReasonMaxTokens:
		return appagentrun.StopMaxTokens
	case anthropic.StopReasonRefusal:
		return appagentrun.StopRefusal
	default:
		return appagentrun.StopOther
	}
}

// iterationUsage は usage.iterations の 1 つ。SDK の(beta でない)Usage には無いので、応答の JSON から読む。
type iterationUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
}

// usageOf は応答の使用量。usage.iterations があれば(サーバ側の処理が走ったとき)その合計を使う。
func usageOf(msg anthropic.Message) agentrun.Usage {
	var raw struct {
		Usage struct {
			Iterations []iterationUsage `json:"iterations"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(msg.RawJSON()), &raw); err == nil && len(raw.Usage.Iterations) > 0 {
		var u agentrun.Usage
		for _, it := range raw.Usage.Iterations {
			u = u.Add(agentrun.Usage{Input: it.InputTokens, CacheWrite: it.CacheCreationInputTokens, CacheRead: it.CacheReadInputTokens, Output: it.OutputTokens})
		}
		return u
	}
	return agentrun.Usage{
		Input:      msg.Usage.InputTokens,
		CacheWrite: msg.Usage.CacheCreationInputTokens,
		CacheRead:  msg.Usage.CacheReadInputTokens,
		Output:     msg.Usage.OutputTokens,
	}
}

// classify は SDK のエラーを 3 つの印に包む。SDK のエラーの値は要求の写し(トークンを含みうる)を
// 文に含めることがあるので包まず、状態コードだけを文に残す。
func classify(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errIdentityUnreadable) {
		// 投影トークンを読めない。設定を直すまで通らない。
		return fmt.Errorf("%w: %w", appagentrun.ErrUnauthorized, errIdentityUnreadable)
	}
	var exerr *exchangeStatusError
	if errors.As(err, &exerr) {
		if exerr.status >= 500 {
			// 交換の先のサーバのエラー。時間を置けば通りうる。
			return fmt.Errorf("%w: anthropic: token exchange unavailable (status %d)", appagentrun.ErrTransient, exerr.status)
		}
		// 交換が拒まれた。設定を直すまで通らない。
		return fmt.Errorf("%w: anthropic: token exchange rejected (status %d)", appagentrun.ErrUnauthorized, exerr.status)
	}
	var apierr *anthropic.Error
	if !errors.As(err, &apierr) {
		// 接続の失敗など、API から応答の無かったもの。
		return fmt.Errorf("%w: anthropic: connection failed", appagentrun.ErrTransient)
	}
	switch code := apierr.StatusCode; {
	case code == 401:
		return fmt.Errorf("%w: anthropic: status %d", appagentrun.ErrUnauthorized, code)
	case code == 429 || code >= 500:
		return fmt.Errorf("%w: anthropic: status %d", appagentrun.ErrTransient, code)
	case code >= 400:
		return fmt.Errorf("%w: anthropic: status %d", appagentrun.ErrRejected, code)
	default:
		// ストリームの途中の error イベント(状態コードは 200 か 0)。過負荷などの一時的なもの。
		return fmt.Errorf("%w: anthropic: stream error", appagentrun.ErrTransient)
	}
}

func (p *Provider) UserTurn(texts []string, results []appagentrun.ToolOutput) (json.RawMessage, error) {
	blocks := make([]anthropic.ContentBlockParamUnion, 0, len(results)+len(texts))
	for _, r := range results {
		blocks = append(blocks, anthropic.NewToolResultBlock(r.ToolUseID, r.Content, r.IsError))
	}
	for _, t := range texts {
		blocks = append(blocks, anthropic.NewTextBlock(t))
	}
	b, err := json.Marshal(anthropic.NewUserMessage(blocks...))
	if err != nil {
		return nil, fmt.Errorf("anthropic: marshal user turn: %w", err)
	}
	return b, nil
}
