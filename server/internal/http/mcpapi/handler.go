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
	"net/http"
	"sync"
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

// ProjectReader は見られるプロジェクトの一覧を読む。
type ProjectReader interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID) ([]appproject.View, error)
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
	server := mcp.NewServer(&mcp.Implementation{Name: "relaydesk", Version: "1.0.0"}, nil)
	registerTools(server, d)
	// go-sdk の DNS rebinding の防御(ループバックで受けた要求の Host がループバックでなければ 403)は外す。同じホストの
	// リバースプロキシやトンネルが公開のホスト名(MCP_URL)の Host で 127.0.0.1 へ転送すると、正しいトークンでも 403 になる
	// ため。どの要求も Authorization の Bearer が要り、Cookie のような自動で付く認証は無いので、rebinding したページは 401 になる。
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	v := verifier{tokens: d.Tokens, users: d.Users}
	// go-sdk は WWW-Authenticate の resource_metadata を自分で quoted-string にするので、URL をそのまま渡す。
	opts := &auth.RequireBearerTokenOptions{ResourceMetadataURL: d.ResourceMetadataURL}
	l := newLimiter(MaxConcurrentRequests, maxConcurrentPerUser)
	return auth.RequireBearerToken(v.verify, opts)(rejectDisabled(limitConcurrency(l, limitBody(streamable))))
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

// limiter は処理中の要求の数を、プロセス全体と利用者ごとに数える。待たせず、上限を超える要求はすぐ断る。
type limiter struct {
	mu      sync.Mutex
	total   int
	perUser map[user.ID]int

	maxTotal, maxPerUser int
}

func newLimiter(maxTotal, maxPerUser int) *limiter {
	return &limiter{perUser: map[user.ID]int{}, maxTotal: maxTotal, maxPerUser: maxPerUser}
}

// acquire は枠を取れたら true を返す。取れたら、処理が終わったときに release を呼ぶ。
func (l *limiter) acquire(id user.ID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.maxTotal || l.perUser[id] >= l.maxPerUser {
		return false
	}
	l.total++
	l.perUser[id]++
	return true
}

func (l *limiter) release(id user.ID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if l.perUser[id]--; l.perUser[id] <= 0 {
		delete(l.perUser, id)
	}
}

// limitConcurrency は同時に処理する要求を、プロセスごと・利用者ごとに絞る。超えた要求は待たせず 429 と Retry-After で
// 断る(待たせると、待つ要求が接続と goroutine を握り続ける)。利用者は rejectDisabled を通ったものを使う。
func limitConcurrency(l *limiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := userFrom(auth.TokenInfoFromContext(r.Context()))
		if !ok {
			writeError(w, http.StatusInternalServerError, api.Error{Code: api.ErrorCodeInternal, Message: errInternal.Error()})
			return
		}
		if !l.acquire(u.ID) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "too many concurrent requests", http.StatusTooManyRequests)
			return
		}
		defer l.release(u.ID)
		next.ServeHTTP(w, r)
	})
}

// maxBodyBytes は /mcp の要求の本文の上限。server の認証付きの API の本文の上限(httpapi の maxJSONBody)と同じ値と根拠に
// 揃える: タスクの本文(10 万字)を JSON でいちばん長くエスケープしても(BMP の外の文字をサロゲートペアの \uXXXX\uXXXX に
// すると 1 文字 12 バイト)約 1.2MB なので、ほかの欄と JSON-RPC の包みを足しても収まる。httpapi のテストが mcpapi を
// import するので、定数は共有できない(import が循環する)。
const maxBodyBytes = 2 << 20

// limitBody は本文を maxBodyBytes まで読み、超えたら 413 で、JSON の配列(バッチ)なら 400 で打ち切る。go-sdk の上限(4 MiB)より小さく、go-sdk の
// Content-Type などの検査より先に掛けるため、先に読み切って渡す。
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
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
			if isJSONArray(body) {
				http.Error(w, "JSON-RPC batch is not supported", http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		next.ServeHTTP(w, r)
	})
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
