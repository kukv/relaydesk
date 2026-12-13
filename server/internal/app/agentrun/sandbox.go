package appagentrun

import (
	"context"
	"errors"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

// Sandbox は run ごとの使い捨ての作業場所。
type Sandbox interface {
	// Ensure は run の作業場所が無ければ image で立て、動くまで待つ。あれば何もしない。
	// 立てられないとき(イメージが取れない・時間内に動き始めない)は *SandboxStartError を返す。
	Ensure(ctx context.Context, id agentrun.ID, image string) error
	// Exec はコマンドを動かす。作業場所を立てていなければ ErrNoSandbox、立てた作業場所が消えていたら ErrSandboxGone。
	Exec(ctx context.Context, id agentrun.ID, cmd ExecCommand) (ExecResult, error)
	// Remove は作業場所を消す。無ければ何もしない。
	Remove(ctx context.Context, id agentrun.ID) error
	// List は relaydesk が立てた作業場所の run の ID を返す(掃除に使う)。
	List(ctx context.Context) ([]agentrun.ID, error)
}

// ExecCommand は作業場所で動かすコマンド。
// Secrets は標準入力の先頭で渡し、コンテナの中で環境変数にしてから Args を exec する(引数には載せない)。
// Secrets の名前は環境変数の名前の形、値は 1 行(改行を含まない)に限る。
type ExecCommand struct {
	Args    []string
	Secrets map[string]string
	Stdin   []byte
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
)

// SandboxStartError は作業場所を立てられなかったこと。Reason は利用者に見せられる理由の文。
type SandboxStartError struct {
	Reason string
}

func (e *SandboxStartError) Error() string {
	return "agent run: sandbox start failed: " + e.Reason
}
