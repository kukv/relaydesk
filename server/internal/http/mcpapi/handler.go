// Package mcpapi は MCP の口(/mcp)。ローカルの AI エージェントが、OAuth のアクセストークンの利用者本人として
// app のサービスを呼ぶ。REST(httpapi)と同格の入口で、権限の判定は app に任せる。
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
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/search"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
	"github.com/kukv/relaydesk/server/internal/http/inflight"
	"github.com/kukv/relaydesk/server/internal/http/jsonlimit"
	"github.com/kukv/relaydesk/server/internal/http/reqcancel"
)

// TokenAuthenticator はアクセストークンの利用者を返す(appoauth.Service が満たす)。不正・期限切れ・切断済みは
// domain.ErrUnauthenticated。
type TokenAuthenticator interface {
	Authenticate(ctx context.Context, accessToken string) (user.ID, error)
}

// UserFinder は ID の利用者を返す(appuser.Service が満たす)。
type UserFinder interface {
	Find(ctx context.Context, id user.ID) (user.User, error)
}

// WorkspaceReader はワークスペースの一覧と、メンバーを含むワークスペースを読む。
type WorkspaceReader interface {
	ListMine(ctx context.Context, actor user.ID) ([]workspace.Workspace, error)
	Get(ctx context.Context, actor user.ID, ws workspace.ID) (workspace.Workspace, error)
}

// ProjectReader は見られるプロジェクトの一覧と、プロジェクトのマイルストーンを読む。見られないプロジェクトは ErrNotFound。
type ProjectReader interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID) ([]appproject.View, error)
	ListMilestones(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) ([]project.Milestone, error)
}

// StatusLister はワークスペースのステータスを読む。
type StatusLister interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID) ([]status.Status, error)
}

// LabelLister はワークスペースのラベルを読む。
type LabelLister interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID) ([]label.Label, error)
}

// TaskManager はタスクの読み書き。見られないプロジェクトのタスクは実装側が ErrNotFound にする。
type TaskManager interface {
	Get(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (apptask.TaskView, error)
	Create(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID, in apptask.NewTask) (apptask.TaskView, error)
	GetByKey(ctx context.Context, actor user.ID, ws workspace.ID, key task.Key) (apptask.TaskView, error)
	MyTasks(ctx context.Context, actor user.ID, ws workspace.ID, page apptask.PageRequest) (apptask.SummaryPage, error)
	Find(ctx context.Context, actor user.ID, ws workspace.ID, f task.Filter, page apptask.PageRequest) (apptask.SummaryPage, error)
	Update(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, p apptask.Patch) (apptask.TaskView, error)
	Relations(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]task.Relation, error)
}

// CommentManager はタスクのコメントの一覧と作成。overrides はメンションしたエージェントごとの指定(MCP からは渡さず nil)。
type CommentManager interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, page appcomment.PageRequest) (appcomment.Page, error)
	Create(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, parent comment.ID, hasParent bool, body comment.Body, overrides map[agent.ID]agentrun.Override) (appcomment.CommentRecord, error)
}

// Searcher はワークスペースのキーワード検索。見られないプロジェクトのタスクは結果に含めない。
type Searcher interface {
	Search(ctx context.Context, actor user.ID, ws workspace.ID, q search.Query) (appsearch.Result, error)
}

// PullRequestLister はタスクに紐づいたプルリクエストを読む(appgithub.PullRequestReader が満たす。DB だけを読み、GitHub
// 連携の有無に関わらず読める)。見られない・無いタスクは ErrNotFound。
type PullRequestLister interface {
	TaskPullRequests(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]appgithub.PullRequestView, error)
}

// Deps は MCP の口が使うユースケースと、401 で示す保護されたリソースのメタデータの URL。
type Deps struct {
	Tokens       TokenAuthenticator
	Users        UserFinder
	Workspaces   WorkspaceReader
	Projects     ProjectReader
	Statuses     StatusLister
	Labels       LabelLister
	Tasks        TaskManager
	Comments     CommentManager
	Search       Searcher
	PullRequests PullRequestLister
	// ResourceMetadataURL は <MCP_URL>/.well-known/oauth-protected-resource。
	ResourceMetadataURL string
}

// NewHandler は /mcp の http.Handler を返す。Streamable HTTP(stateless)の MCP サーバを、Bearer のアクセストークンの
// 検証(不正・期限切れ・切断済みは 401 と WWW-Authenticate の resource_metadata)と、無効の利用者の拒否(403)で包む。
func NewHandler(d Deps) http.Handler {
	// 道具は起動の後に変わらないので、変更の知らせ(ListChanged)を名乗らない。名乗ると、クライアントが送られない知らせを
	// subscriptions/listen で待ち続け、同時処理数の枠を握る。Logging は、Capabilities を渡さないときの go-sdk の既定。
	server := mcp.NewServer(&mcp.Implementation{Name: "relaydesk", Version: "1.0.0"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{
			Logging: &mcp.LoggingCapabilities{}, //nolint:staticcheck // 非推奨だが、go-sdk の既定の宣言を変えない
			Tools:   &mcp.ToolCapabilities{},
		},
	})
	registerTools(server, d)
	// go-sdk の DNS rebinding の防御(ループバックで受けた要求の Host がループバックでなければ 403)は外す。同じホストの
	// リバースプロキシやトンネルが公開のホスト名(MCP_URL)の Host で 127.0.0.1 へ転送すると、正しいトークンでも 403 になる
	// ため。どの要求も Authorization の Bearer が要り、Cookie のような自動で付く認証は無いので、rebinding したページは 401 になる。
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	v := verifier{tokens: d.Tokens, users: d.Users}
	// go-sdk は WWW-Authenticate の resource_metadata を自分で quoted-string にするので、URL をそのまま渡す。
	opts := &auth.RequireBearerTokenOptions{ResourceMetadataURL: d.ResourceMetadataURL}
	l := inflight.NewLimiter(MaxConcurrentRequests, maxConcurrentPerUser)
	large := inflight.NewLimiter(maxLargeRequests, maxLargePerUser)
	return auth.RequireBearerToken(v.verify, opts)(rejectDisabled(limitConcurrency(l, limitBody(large, streamable))))
}

const (
	// MaxConcurrentRequests は 1 つの mcp プロセスが同時に処理する /mcp の要求(道具の呼び出し)の上限。道具は 1 回の
	// 呼び出しで DB の接続を 1 本使うので、DB の接続の上限(cmd/relaydesk の mcpMaxOpenConns)はこれより大きくして、
	// 認証の読み取りの分を残す。
	MaxConcurrentRequests = 6
	// maxConcurrentPerUser は利用者 1 人が同時に処理させられる /mcp の要求の上限。1 人が上限を使い切って、ほかの利用者を
	// 締め出さないようにする。
	maxConcurrentPerUser = 3
)

// requestTimeout は枠を取った要求を、本文の読み取りから応答を書き終えるまでで打ち切る期限(テストで縮める)。応答を読まない
// クライアントや止まった道具の処理に、枠を握り続けさせない。本文の読み取りの期限(httpapi の bodyReadTimeout、30 秒)に、
// 道具の処理と応答の書き込みの分を足した長さ。
var requestTimeout = 60 * time.Second

// deadlineKey は要求の期限(time.Time)を道具に渡す ctx のキー。go-sdk は道具の ctx に要求の ctx の値だけを引き継ぎ、期限と
// 取り消しは外すので、addTool がこの値から掛け直す。
type deadlineKey struct{}

// limitConcurrency は同時に処理する要求を、プロセスごと・利用者ごとに絞る。超えた要求は待たせず 429 と Retry-After で
// 断る(待たせると、待つ要求が接続と goroutine を握り続ける)。枠を取った要求には requestTimeout を掛ける。
// 利用者は rejectDisabled を通ったものを使う。
func limitConcurrency(l *inflight.Limiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := userFrom(auth.TokenInfoFromContext(r.Context()))
		if !ok {
			writeError(w, http.StatusInternalServerError, api.Error{Code: api.ErrorCodeInternal, Message: errInternal.Error()})
			return
		}
		if !l.Acquire(u.ID) {
			tooManyRequests(w)
			return
		}
		defer l.Release(u.ID)
		// 書き込みで止まった要求は ctx では、応答を待つ要求は書き込みの期限では終わらないので、両方に掛ける。書き込みの期限は、
		// 応答を終えると net/http が外す。
		deadline := time.Now().Add(requestTimeout)
		ctx, cancel := context.WithDeadline(context.WithValue(r.Context(), deadlineKey{}, deadline), deadline)
		defer cancel()
		if err := http.NewResponseController(w).SetWriteDeadline(deadline); err != nil &&
			!errors.Is(err, http.ErrNotSupported) {
			slog.WarnContext(ctx, "set mcp write deadline", "error", err)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// maxBodyBytes は /mcp の要求の本文の上限。いちばん大きいのは create_task・update_task で、タスクの本文(10 万字)を JSON で
// いちばん長くエスケープすると(BMP の外の文字をサロゲートペアの \uXXXX\uXXXX にすると 1 文字 12 バイト)1.2MB、ほかの欄
// (タイトル・ラベル 500 件・担当者 100 件)と JSON-RPC の包みは約 35KB。REST と違ってプロパティは受けないので、その上限より
// 小さくする。
const maxBodyBytes = 1280 << 10

const (
	// smallBodyBytes を超える本文の要求は、MaxConcurrentRequests の枠に加えて、maxLargeRequests の枠も取る。普段の道具の
	// 呼び出し(エスケープしない日本語の本文なら約 2 万字まで)は、少ない枠を取り合わない。
	smallBodyBytes = 64 << 10
	// maxLargeRequests・maxLargePerUser は、大きい本文の要求の同時処理数の上限(プロセスごと・利用者ごと)。値の数が少なくても、
	// go-sdk は本文を何度も写し、形の合わない引数はその値をエラーの文に入れて返す(上限までの制御文字は、エスケープで約 6 MiB の
	// 応答になる)。この形の 2 件と、小さい要求 4 件(64KB の折り返しか、約 4,900 個の値)で枠をすべて埋め続けたとき
	// (Linux、GOMAXPROCS=2、DB は偽物)の最大 RSS は 144〜165MiB で、Pod の上限(256Mi)に収まる。
	maxLargeRequests = 2
	maxLargePerUser  = 1
	// maxBodyValues は 1 つの本文の値の数(jsonlimit の数え方)の上限。go-sdk は引数を map[string]any に展開し、スキーマの検証用に
	// もう 1 つ写しを作るので、値の数に応じて膨らむ。正当な要求でいちばん多いのは list_tasks の約 1,800(ステータス 1,000 件、
	// ラベル 500 件、担当者 100 件。件数に上限の無いステータスと担当者は見積もり)。
	maxBodyValues = 5_000
)

// limitBody は本文を maxBodyBytes まで読み、超えたら 413 で、JSON の配列(バッチ)か値の数が多すぎれば 400 で打ち切る。
// smallBodyBytes を超える本文は large の枠も取り、取れなければ 429 で断る。go-sdk の上限(4 MiB)より小さく、go-sdk の
// Content-Type などの検査より先に掛けるため、先に読み切って渡す。limitConcurrency の内側に置く(利用者はそこで確かめ済み)。
func limitBody(large *inflight.Limiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			limited := http.MaxBytesReader(w, r.Body, maxBodyBytes)
			var buf bytes.Buffer
			_, err := buf.ReadFrom(io.LimitReader(limited, smallBodyBytes+1))
			if err == nil && buf.Len() > smallBodyBytes {
				u, _ := userFrom(auth.TokenInfoFromContext(r.Context()))
				if !large.Acquire(u.ID) {
					tooManyRequests(w)
					return
				}
				defer large.Release(u.ID)
				_, err = buf.ReadFrom(limited)
			}
			var tooLarge *http.MaxBytesError
			switch {
			case errors.As(err, &tooLarge):
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			case err != nil:
				http.Error(w, "failed to read body", http.StatusBadRequest)
				return
			}
			// JSON-RPC のバッチ(JSON 配列)は受けない。1 回の要求で道具を何本も同時に動かせてしまう(MCP も 2025-06-18 の版で
			// バッチをやめている)。go-sdk は版のヘッダが無いと配列を受けるので、ここで先に断る。
			if isJSONArray(buf.Bytes()) {
				http.Error(w, "JSON-RPC batch is not supported", http.StatusBadRequest)
				return
			}
			if jsonlimit.TooManyValues(buf.Bytes(), maxBodyValues) {
				http.Error(w, "request body has too many values", http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(&buf)
		}
		next.ServeHTTP(w, r)
	})
}

// tooManyRequests は同時処理数の上限を超えた要求を断る。
func tooManyRequests(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	http.Error(w, "too many concurrent requests", http.StatusTooManyRequests)
}

// isJSONArray は body の最初の空白でない文字が [ か(JSON の配列か)を返す。
func isJSONArray(body []byte) bool {
	b := bytes.TrimLeft(body, " \t\r\n")
	return len(b) > 0 && b[0] == '['
}

// userKey は TokenInfo.Extra に解決した利用者(user.User)を置くキー。
const userKey = "relaydesk_user"

// tokenLifetime は TokenInfo の期限。期限はトークンの検証(Authenticate)が確かめ済みで、go-sdk のミドルウェアが
// 零値と過去の期限を 401 にするので、このリクエストを通すだけの値を入れる。
const tokenLifetime = time.Minute

var (
	// go-sdk は検証関数のエラーの文をそのまま本文に書くので、固定の文にする(トークンや内部のエラーを出さない)。
	errInvalidToken = fmt.Errorf("%w: invalid or missing token", auth.ErrInvalidToken)
	errInternal     = errors.New("internal error")
)

type verifier struct {
	tokens TokenAuthenticator
	users  UserFinder
}

// verify はアクセストークンの利用者を解決する。無効の利用者もここでは通し、rejectDisabled が 403 にする
// (go-sdk の検証関数のエラーは 401・400・500 にしかならないため)。
func (v verifier) verify(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	id, err := v.tokens.Authenticate(ctx, token)
	if err != nil {
		return nil, verifyError(ctx, err)
	}
	u, err := v.users.Find(ctx, id)
	if err != nil {
		return nil, verifyError(ctx, err)
	}
	return &auth.TokenInfo{
		UserID:     id.String(),
		Expiration: time.Now().Add(tokenLifetime),
		Extra:      map[string]any{userKey: u},
	}, nil
}

// verifyError は不正なトークンと、利用者が消えていたときを 401 に、それ以外を原因をログに残して 500 にする。
func verifyError(ctx context.Context, err error) error {
	if errors.Is(err, domain.ErrUnauthenticated) || errors.Is(err, domain.ErrNotFound) {
		return errInvalidToken
	}
	reqcancel.LogError(ctx, "mcp auth internal error", err)
	return errInternal
}

// rejectDisabled は無効の利用者を、REST と同じ 403 {code: account_disabled} で打ち切る。
func rejectDisabled(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := userFrom(auth.TokenInfoFromContext(r.Context()))
		if !ok {
			writeError(w, http.StatusInternalServerError, api.Error{Code: api.ErrorCodeInternal, Message: errInternal.Error()})
			return
		}
		if u.Disabled() {
			writeError(w, http.StatusForbidden, api.Error{Code: api.ErrorCodeAccountDisabled, Message: "account is disabled"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func userFrom(info *auth.TokenInfo) (user.User, bool) {
	if info == nil {
		return user.User{}, false
	}
	u, ok := info.Extra[userKey].(user.User)
	return u, ok
}

func writeError(w http.ResponseWriter, status int, body api.Error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
