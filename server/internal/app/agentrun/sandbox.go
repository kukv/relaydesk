package appagentrun

import (
	"context"
	"errors"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

// Sandbox は run ごとの使い捨ての作業場所。エージェントのコマンドが動くコンテナと、GitHub からリポジトリを取るだけの
// 取得用のコンテナの 2 つからなる。取得用のコンテナは fetchedDir にだけ書け、エージェントのコンテナはそこを読むだけで
// 書けない。秘密を渡せるのは取得用のコンテナだけ(ExecCommand には秘密の口が無い)。
type Sandbox interface {
	// Ensure は run の作業場所が無ければ image で立て、動くまで待つ。あれば何もしない。
	// 立てられないとき(イメージが取れない・時間内に動き始めない・クラスタが拒んだ)は *SandboxStartError を返す。
	// このプロセスが立てた作業場所が消えていたら、作り直さずに ErrSandboxGone を返す(次の呼び出しで作り直す)。
	Ensure(ctx context.Context, id agentrun.ID, image string) error
	// Exec はエージェントのコンテナでコマンドを動かす。作業場所を立てていなければ ErrNoSandbox、立てた作業場所が消えていたら ErrSandboxGone。
	// クラスタの失敗は ErrSandboxDenied・ErrSandboxUnavailable・ErrSandboxInterrupted のどれかで包む。
	Exec(ctx context.Context, id agentrun.ID, cmd ExecCommand) (ExecResult, error)
	// Fetch は取得用のコンテナでコマンドを動かす。エラーは Exec と同じ。
	Fetch(ctx context.Context, id agentrun.ID, cmd FetchCommand) (ExecResult, error)
	// Remove は作業場所を消す。無ければ何もしない。
	Remove(ctx context.Context, id agentrun.ID) error
	// List は relaydesk が立てた作業場所の run の ID を返す(掃除に使う)。
	List(ctx context.Context) ([]agentrun.ID, error)
}

// ExecCommand はエージェントのコンテナで動かすコマンド。そこの git の設定・フック・プロセスはエージェントが決められるので、
// 秘密を渡さない。
type ExecCommand struct {
	Args  []string
	Stdin []byte
	// Timeout はコマンドが動ける時間。過ぎたらコンテナの中のプロセスを止める。
	Timeout time.Duration
}

// FetchCommand は取得用のコンテナで動かすコマンド。
// Secrets は標準入力で渡し、コンテナの中で環境変数にしてから Args を exec する(引数には載せない)。
// Secrets の名前は環境変数の名前の形、値は 1 行(改行を含まない)に限る。
type FetchCommand struct {
	Args    []string
	Secrets map[string]string
	// Timeout はコマンドが動ける時間。過ぎたらコンテナの中のプロセスを止める。
	Timeout time.Duration
}

// ExecResult はコマンドの結果。Stdout・Stderr は末尾の決まった長さだけを持つ。それより前を捨てたときは、先頭に
// 「…(先頭の N バイトを省略)」の行が付く。
type ExecResult struct {
	Stdout, Stderr []byte
	ExitCode       int
	// TimedOut は Timeout を過ぎて止めたとき true。
	TimedOut bool
}

var (
	ErrNoSandbox   = errors.New("agent run: no sandbox")
	ErrSandboxGone = errors.New("agent run: sandbox gone")
	// ErrSandboxDenied は作業場所の操作をクラスタが拒んだこと(権限の不足・認証の失敗)。呼び直しても変わらない。
	ErrSandboxDenied = errors.New("agent run: sandbox operation denied")
	// ErrSandboxUnavailable はコマンドを動かす前の作業場所の操作が失敗したこと(クラスタに繋がらないなど)。
	// 呼び直せば通りうる。
	ErrSandboxUnavailable = errors.New("agent run: sandbox unavailable")
	// ErrSandboxInterrupted はコマンドを動かす途中で作業場所との通信が切れたこと。コマンドが動いたかわからないので
	// 呼び直さない。
	ErrSandboxInterrupted = errors.New("agent run: sandbox exec interrupted")
)

// SandboxStartError は作業場所を立てられなかったこと。Reason は利用者に見せられる理由の文。Err はクラスタの API の
// 生のエラー(ログにだけ出す。無ければ nil)。
type SandboxStartError struct {
	Reason string
	Err    error
}

func (e *SandboxStartError) Error() string {
	if e.Err != nil {
		return "agent run: sandbox start failed: " + e.Reason + ": " + e.Err.Error()
	}
	return "agent run: sandbox start failed: " + e.Reason
}

func (e *SandboxStartError) Unwrap() error { return e.Err }
