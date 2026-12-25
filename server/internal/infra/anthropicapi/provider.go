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

// compactionTrigger はサーバ側の compaction が走る入力のトークン数(API の既定と同じ 150,000)。
const compactionTrigger = 150000

// compactionInstructions はサーバ側の compaction(閾値で文脈を要約する)の要約の指示。道具を持つ要求では、要約の途中で
// 道具を呼んで要約が空になることがあるので、資料の勧めどおり道具を呼ばないよう書く。続きに要るもの(clone した
// リポジトリ・ブランチ・push したもの・PR の URL)を残させる。既定の指示を置き換えるので、要約は前の thinking を見ない。
const compactionInstructions = "Summarize the transcript inside <summary></summary> tags. Include relevant information in the summary for continuing the task in the next context window: " +
	"the task and the requester's request, what has been done, the repositories cloned, the branches and commits pushed, the pull requests opened (with URLs), " +
	"what remains, and any constraints or decisions. Do not call any tools while writing this summary; respond with text only."

// bytesPerToken は、途中で切れた応答の本文と道具の入力の長さ(UTF-8)からトークン数を見積る割合。英語は 1 トークンが
// 3〜4 文字、日本語は 1 文字(3 バイト)前後とみなす。
const bytesPerToken = 3

// Provider は appagentrun.Provider の実装。
type Provider struct {
	client anthropic.Client
}

var _ appagentrun.Provider = (*Provider)(nil)

// MaxOutputTokens は 1 回の応答の出力の上限(要求の max_tokens)。
func (p *Provider) MaxOutputTokens() int64 { return maxTokens }

// CompactionTrigger は compaction の閾値(要求の trigger)。
func (p *Provider) CompactionTrigger() int64 { return compactionTrigger }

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
	stream := p.client.Beta.Messages.NewStreaming(ctx, params)
	defer func() { _ = stream.Close() }()
	var msg anthropic.BetaMessage
	var got received
	var accErr error
	for stream.Next() {
		got.add(stream.Current())
		if accErr == nil {
			accErr = msg.Accumulate(stream.Current())
		}
	}
	if err := stream.Err(); err != nil {
		return appagentrun.Reply{Usage: got.usage()}, classify(ctx, err)
	}
	if ctx.Err() != nil {
		return appagentrun.Reply{Usage: got.usage()}, ctx.Err()
	}
	if accErr != nil || msg.StopReason == "" {
		// 応答の組み立てに失敗した・ストリームが途中で切れた。呼び直せば通りうる。
		return appagentrun.Reply{Usage: got.usage()}, fmt.Errorf("%w: anthropic: incomplete stream", appagentrun.ErrTransient)
	}
	return toReply(msg)
}

// received は応答として返せなかったストリームの、それまでに受け取った使用量を数える。
type received struct {
	// msg は message_start と message_delta だけを積んだもの(ブロックの組み立てに失敗しても使用量を読めるように分ける)。
	msg anthropic.BetaMessage
	// thinking は thinking のトークン数の見積りの合計(API が送る)。bytes は本文・道具の入力・要約の長さ。
	thinking, bytes int64
	// compacting は compaction のブロックが始まったこと。
	compacting bool
}

func (r *received) add(ev anthropic.BetaRawMessageStreamEventUnion) {
	switch ev.Type {
	case "message_start", "message_delta":
		// この 2 つの積み上げは失敗しない。
		_ = r.msg.Accumulate(ev)
	case "content_block_start":
		r.compacting = r.compacting || ev.ContentBlock.Type == "compaction"
	case "content_block_delta":
		r.thinking += ev.Delta.EstimatedTokens
		r.bytes += int64(len(ev.Delta.Text) + len(ev.Delta.PartialJSON) + len(ev.Delta.Content))
	}
}

// usage は受け取った使用量。入力は message_start で決まるが、出力は最後の message_delta(止まった理由が付く)まで
// 決まらない。それより前に切れたら、受け取った数と、受け取った内容からの見積りの大きい方にする。
// API は道具の入力をキーと値がそろうまで溜めてから送るので、長い入力の生成中に切れると、出力は実際より少なく出る。
// compaction の使用量は最後の message_delta の iterations にしか入らないので、その前に切れたら、要約の入力として閾値を足す。
func (r *received) usage() agentrun.Usage {
	u := usageOf(r.msg)
	if r.msg.StopReason == "" {
		u.Output = max(u.Output, r.thinking+(r.bytes+bytesPerToken-1)/bytesPerToken)
	}
	if r.compacting && len(r.msg.Usage.Iterations) == 0 {
		u.Input += compactionTrigger
	}
	return u
}

// buildParams は要求を作る。compaction のブロックを送り返せるよう、beta の Messages API を使う。
func buildParams(c appagentrun.Call) (anthropic.BetaMessageNewParams, error) {
	messages := make([]anthropic.BetaMessageParam, 0, len(c.Messages))
	for i, raw := range c.Messages {
		var m anthropic.BetaMessageParam
		if err := json.Unmarshal(raw, &m); err != nil {
			return anthropic.BetaMessageNewParams{}, fmt.Errorf("%w: anthropic: message %d: %v", appagentrun.ErrRejected, i, err)
		}
		messages = append(messages, m)
	}
	tools := make([]anthropic.BetaToolUnionParam, 0, len(c.Tools))
	for _, t := range c.Tools {
		// type は常に object なので SDK の既定に任せ、残り(properties・required など)をそのまま渡す。
		schema := maps.Clone(t.InputSchema)
		delete(schema, "type")
		tools = append(tools, anthropic.BetaToolUnionParam{OfTool: &anthropic.BetaToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.BetaToolInputSchemaParam{ExtraFields: schema},
		}})
	}
	return anthropic.BetaMessageNewParams{
		Model:     anthropic.Model(c.Model),
		MaxTokens: maxTokens,
		// compaction で会話の側が変わっても道具と指示文のキャッシュを読めるよう、指示文の末尾にも区切りを置く。
		System:       []anthropic.BetaTextBlockParam{{Text: c.System, CacheControl: anthropic.NewBetaCacheControlEphemeralParam()}},
		Tools:        tools,
		Messages:     messages,
		CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffort(c.Effort)},
		// 入力が閾値(compactionTrigger)に達したら、サーバが前の文脈を compaction のブロックに要約して続ける。
		// エージェントが選べるモデルはどれも閾値の compaction に対応している。
		ContextManagement: anthropic.BetaContextManagementConfigParam{
			Edits: []anthropic.BetaContextManagementConfigEditUnionParam{
				{OfCompact20260112: &anthropic.BetaCompact20260112EditParam{
					Trigger:      anthropic.BetaInputTokensTriggerParam{Value: compactionTrigger},
					Instructions: anthropic.String(compactionInstructions),
				}},
			},
		},
		// thinking の文は既定で送られてこないので、途中で切れた呼び出しの出力を見積れるよう、トークン数の見積りを送らせる。
		Betas: []anthropic.AnthropicBeta{anthropic.AnthropicBetaCompact2026_01_12, anthropic.AnthropicBetaThinkingTokenCount2026_05_13},
	}, nil
}

func toReply(msg anthropic.BetaMessage) (appagentrun.Reply, error) {
	b, err := json.Marshal(msg.ToParam())
	if err != nil {
		return appagentrun.Reply{Usage: usageOf(msg)}, fmt.Errorf("%w: anthropic: marshal message: %v", appagentrun.ErrRejected, err)
	}
	r := appagentrun.Reply{Message: b, Stop: toStop(msg.StopReason), Usage: usageOf(msg), Context: contextOf(msg)}
	var text strings.Builder
	for _, block := range msg.Content {
		switch v := block.AsAny().(type) {
		case anthropic.BetaTextBlock:
			text.WriteString(v.Text)
		case anthropic.BetaToolUseBlock:
			r.ToolCalls = append(r.ToolCalls, appagentrun.ToolCall{ID: v.ID, Name: v.Name, Input: json.RawMessage(v.JSON.Input.Raw())})
		case anthropic.BetaCompactionBlock:
			// 要約が null のブロックは API が無視する(何も要約されていない)ので、前の手を送らなくてよい区切りにしない。
			if v.Content != "" {
				r.Compacted = true
			}
		}
	}
	r.Text = text.String()
	if r.Stop.IsRefusal() {
		r.RefusalCategory = string(msg.StopDetails.Category)
	}
	return r, nil
}

func toStop(s anthropic.BetaStopReason) appagentrun.Stop {
	switch s {
	case anthropic.BetaStopReasonEndTurn:
		return appagentrun.StopEndTurn
	case anthropic.BetaStopReasonToolUse:
		return appagentrun.StopToolUse
	case anthropic.BetaStopReasonMaxTokens:
		return appagentrun.StopMaxTokens
	case anthropic.BetaStopReasonRefusal:
		return appagentrun.StopRefusal
	default:
		return appagentrun.StopOther
	}
}

// usageOf は応答の使用量。usage.iterations があれば(compaction などサーバ側の処理が走ったとき)その合計を使う。
// 上の段の数は compaction の反復を含まない。
func usageOf(msg anthropic.BetaMessage) agentrun.Usage {
	if its := msg.Usage.Iterations; len(its) > 0 {
		var u agentrun.Usage
		for _, it := range its {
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

// contextOf は最後の message の反復の使用量(次の呼び出しが送り直す文脈)。compaction の反復は除く。
// iterations が無ければ上の段の数(compaction が無いのでそれが文脈)。
func contextOf(msg anthropic.BetaMessage) agentrun.Usage {
	its := msg.Usage.Iterations
	for i := len(its) - 1; i >= 0; i-- {
		if it := its[i]; it.Type != "compaction" {
			return agentrun.Usage{Input: it.InputTokens, CacheWrite: it.CacheCreationInputTokens, CacheRead: it.CacheReadInputTokens, Output: it.OutputTokens}
		}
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
