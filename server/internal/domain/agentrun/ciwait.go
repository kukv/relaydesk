package agentrun

import (
	"fmt"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

const (
	// CINoneAfter は push から CI が 1 つも見つからないまま待つ時間。過ぎたら「CI が無い」として再開する。
	CINoneAfter = 5 * time.Minute
	// CIWaitLimit は CI 待ち 1 回の上限。過ぎたら時間切れとして再開する。
	CIWaitLimit = 30 * time.Minute
	// MaxCIRetries は CI の失敗を受けて直し直す回数の上限。
	MaxCIRetries = 3
)

// CIWait は run が待っている CI。ToolUseID の道具の結果は、CI の結果が出たときに返す。
type CIWait struct {
	StepSeq      int
	ToolUseID    string
	RepositoryID int64
	FullName     string
	SHA          string
	PullRequest  int
	Since        time.Time
}

// CIOutcome は CI 待ちが終わった理由。
type CIOutcome string

const (
	CIPassed   CIOutcome = "passed"
	CIFailed   CIOutcome = "failed"
	CINotFound CIOutcome = "not_found"
	CITimedOut CIOutcome = "timed_out"
)

// ParseCIOutcome は保存した最後の CI 待ちの結果を読む。空はまだ待っていない(か、待った後に push した)こと。
func ParseCIOutcome(raw string) (CIOutcome, error) {
	switch o := CIOutcome(raw); o {
	case "", CIPassed, CIFailed, CINotFound, CITimedOut:
		return o, nil
	}
	return "", fmt.Errorf("%w: invalid CI outcome %q", domain.ErrValidation, raw)
}

func (o CIOutcome) IsPassed() bool   { return o == CIPassed }
func (o CIOutcome) IsFailed() bool   { return o == CIFailed }
func (o CIOutcome) IsNotFound() bool { return o == CINotFound }
func (o CIOutcome) IsTimedOut() bool { return o == CITimedOut }

// Decide は GitHub の CI の状態 ci から、待ちを終えるか(true)を決める。none を先に見て、CINoneAfter を過ぎたら
// not_found。pending(none のまま CIWaitLimit も)は CIWaitLimit を過ぎたら timed_out。
func (w CIWait) Decide(ci github.CIState, now time.Time) (CIOutcome, bool) {
	elapsed := now.Sub(w.Since)
	switch {
	case ci.IsSuccess():
		return CIPassed, true
	case ci.IsFailure():
		return CIFailed, true
	case ci.IsNone() && elapsed >= CINoneAfter:
		return CINotFound, true
	case elapsed >= CIWaitLimit:
		return CITimedOut, true
	}
	return "", false
}

// WaitForCI は run を CI 待ちにして、待ち先 w を持たせる。実行中以外は ErrConflict、SHA が空なら ErrValidation。
func (r Run) WaitForCI(w CIWait) (Run, error) {
	if !r.State.IsRunning() {
		return Run{}, fmt.Errorf("%w: agent run is not running", domain.ErrConflict)
	}
	if w.SHA == "" {
		return Run{}, fmt.Errorf("%w: CI を待つコミットが決まっていません", domain.ErrValidation)
	}
	r.State = StateWaitingCI
	r.CIWait = w
	return r, nil
}

// ResumeFromCI は CI 待ちを終えて run を実行中に戻し、待ち先を消して、結果 o を最後の CI 待ちの結果にする。o が failed
// なら失敗の回数を 1 足す。CI 待ち以外は ErrConflict。
func (r Run) ResumeFromCI(o CIOutcome) (Run, error) {
	if !r.State.IsWaitingCI() {
		return Run{}, fmt.Errorf("%w: agent run is not waiting for CI", domain.ErrConflict)
	}
	r.State = StateRunning
	r.CIWait = CIWait{}
	r.LastCI = o
	if o.IsFailed() {
		r.CIFailures++
	}
	return r, nil
}

// Pushed は run がブランチの先頭を動かした(push した)ことを記録する。最後の CI 待ちの結果は、push する前のコミットの
// ものになるので消す。
func (r Run) Pushed() Run {
	r.LastCI = ""
	return r
}

// CIRetriesLeft は CI の失敗を受けて直し直せる残りの回数。失敗の前も MaxCIRetries を返す。
func (r Run) CIRetriesLeft() int {
	return min(MaxCIRetries, max(0, MaxCIRetries+1-r.CIFailures))
}

// CIRetriesExhausted は CI の失敗が MaxCIRetries を超えて、もう直し直さないことを表す。
func (r Run) CIRetriesExhausted() bool { return r.CIFailures > MaxCIRetries }
