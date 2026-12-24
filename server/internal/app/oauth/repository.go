package appoauth

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// Repository は OAuth の認可サーバの永続化(infra/db の OAuthRepository が満たす)。不在は domain.ErrNotFound を返す。
// 認可コードとトークンはハッシュだけを扱い、平文は持たない。
//
// 読み取りのスコープの例外: OAuth のデータはワークスペースに属さない(利用者に属する)ので、どのメソッドもスコープを
// 受けない。クライアント・申請・コード・トークンは、利用者がまだ分からない入口(/oauth/* と /mcp の認証)から、
// クライアントの ID・申請の ID・秘密のハッシュで引く。読んだ接続の利用者は Service が確かめる(承認・切断は actor の
// もの、ExchangeCode・Refresh は接続のクライアントと client_id の一致)。接続の一覧・まとめての切断は利用者の ID で絞る。
//
// ロック順: 承認は最初に、承認する利用者の行を FOR SHARE で押さえる(Users.FindByIDForShare。無効なら ErrForbidden)。
// 利用者の無効化(appuser.Service.DisableUser)は利用者の行を FOR UPDATE で押さえてからフック(RevokeAllForUser)で
// 接続を消すので、承認も 利用者 → 申請 → クライアント → 接続 の順に取る。無効化が先なら承認は無効を読んで接続を
// 作らず、承認が先なら無効化はその承認がコミットするのを待ってから、作られた接続ごと消す。
// 接続の行を 1 つの直列化の点にする。コード・トークンを使う・足す操作(承認・ExchangeCode・Refresh・取り消し)は、
// 先に LockConnection(承認は EnsureConnection)で接続の行を FOR UPDATE で押さえてから、子(コード・トークン)を読み書きする。
// ExchangeCode は、その押さえた下で接続の既存のトークンをすべて消してから新しい組を発行する(再承認で古い系統を残さない)。
// 承認は申請を消した後、接続より先にクライアントの行を UPDATE で押さえて接続したことの印を書く(MarkClientConnected)。
// 掃除のクライアントの削除とはこの行のロックで直列になり、先に消されていれば承認は ErrNotFound で接続を作らない。
// 切断(DeleteConnection・DeleteUserConnections)も接続の行を押さえて(消して)から子を消す。申請は接続より先に消す(TakeRequest)。
//
// PurgeStale は worker の掃除だけが呼ぶ。主体が無いので、利用者をまたいで期限切れの行、使えるトークンも
// コードも無く古い接続、一度も接続されていないクライアントを消し、読んだ値を返さない。申請・コード・トークンは、
// どの操作でも成功しなくなった行だけを消すので、接続の行は押さえない。使えなくなった接続は再承認で使い直されうるので、
// 接続の行を FOR UPDATE SKIP LOCKED で押さえてから条件を確かめ直して消す(押さえられている行は次の掃除に回す)。
// クライアントの削除は、承認の MarkClientConnected とクライアントの行のロックで直列になる。
type Repository interface {
	CreateClient(ctx context.Context, c oauth.Client) error
	FindClient(ctx context.Context, id oauth.ClientID) (oauth.Client, error)
	// MarkClientConnected はクライアントの行を UPDATE で押さえ、最初に接続した日時が無ければ at を書く。クライアントが
	// 無ければ ErrNotFound。承認のトランザクションの中で、接続を作る前に呼ぶ。
	MarkClientConnected(ctx context.Context, id oauth.ClientID, at time.Time) error

	CreateRequest(ctx context.Context, r oauth.Request) error
	// FindRequest は申請を読む。期限は見ない(判定は oauth.Request)。
	FindRequest(ctx context.Context, id oauth.RequestID) (oauth.Request, error)
	// TakeRequest は申請を消して、消した申請を返す(1 回限り)。すでに消えていれば ErrNotFound。トランザクションの中で呼ぶ。
	TakeRequest(ctx context.Context, id oauth.RequestID) (oauth.Request, error)

	// EnsureConnection は c の利用者 × クライアントの接続が無ければ c を足し、その接続を FOR UPDATE で押さえて返す
	// (あれば既存の接続)。トランザクションの中で呼ぶ。
	EnsureConnection(ctx context.Context, c oauth.Connection) (oauth.Connection, error)
	// LockConnection は接続を FOR UPDATE で読む。トランザクションの中で呼ぶ。
	LockConnection(ctx context.Context, id oauth.ConnectionID) (oauth.Connection, error)
	FindConnection(ctx context.Context, id oauth.ConnectionID) (oauth.Connection, error)
	// TouchConnection は接続の最後に使った日時を書く。接続が消えていれば何もしない。
	TouchConnection(ctx context.Context, c oauth.Connection) error
	// DeleteConnection は接続と、そのコード・トークンを消す。接続が無ければ ErrNotFound。トランザクションの中で呼ぶ。
	DeleteConnection(ctx context.Context, id oauth.ConnectionID) error
	// DeleteUserConnections は利用者の接続を ID 昇順に押さえてから、そのコード・トークンとともにすべて消す。
	// 無くてもエラーにしない。トランザクションの中で呼ぶ。
	DeleteUserConnections(ctx context.Context, u user.ID) error
	// ListConnections は利用者の接続を接続した順に返す。無ければ空のスライス。
	ListConnections(ctx context.Context, u user.ID) ([]oauth.ConnectionView, error)

	CreateCode(ctx context.Context, c oauth.Code) error
	FindCode(ctx context.Context, h oauth.SecretHash) (oauth.Code, error)
	// MarkCodeUsed はコードに使用済みの印(c.UsedAt)を書く。
	MarkCodeUsed(ctx context.Context, c oauth.Code) error

	CreateTokens(ctx context.Context, ts []oauth.Token) error
	FindToken(ctx context.Context, h oauth.SecretHash) (oauth.Token, error)
	// MarkTokenUsed はリフレッシュトークンに使用済みの印(t.UsedAt)を書く。
	MarkTokenUsed(ctx context.Context, t oauth.Token) error
	// DeleteConnectionTokens は接続のトークン(アクセス・リフレッシュ。使用済みも)をすべて消す。無くてもエラーにしない。
	// 接続の行を押さえたトランザクションの中で呼ぶ。
	DeleteConnectionTokens(ctx context.Context, id oauth.ConnectionID) error
	// DeleteToken はトークンを消す。無くてもエラーにしない。
	DeleteToken(ctx context.Context, h oauth.SecretHash) error

	// PurgeStale は期限切れの申請・認可コード・トークン(使用済みのリフレッシュトークンも、期限が来るまで残す)、
	// 使えるトークンもコードも無く connectionsBefore より前に接続して(最後に使って)からそのままの接続
	// (そのコード・トークンも)、clientsBefore より前に登録して一度も接続されておらず申請も無いクライアントを消す。
	PurgeStale(ctx context.Context, now, connectionsBefore, clientsBefore time.Time) error
}

// Users は承認する利用者の行を読む(infra/db の UserRepository が満たす)。利用者はワークスペースに属さないので、
// 生の利用者 ID で読む。呼ぶのは Approve だけで、読むのは承認する actor 本人の行だけ。
type Users interface {
	// FindByIDForShare は利用者の行を FOR SHARE で読む。無ければ ErrNotFound。トランザクションの中で呼ぶ。
	FindByIDForShare(ctx context.Context, id user.ID) (user.User, error)
}
