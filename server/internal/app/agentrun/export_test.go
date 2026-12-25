package appagentrun

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

// Runner は Loop が使うもの(テストでフェイクを渡すため)。
type Runner interface {
	Ready(ctx context.Context, limit, maxPods int) ([]agentrun.ID, error)
	Run(ctx context.Context, id agentrun.ID) error
	Abandon(ctx context.Context, id agentrun.ID) error
}

// NewLoopFor はテストのために、Executor の代わりに r で、時計 now の Loop を組む。
func NewLoopFor(r Runner, maxRuns, maxPods int, now func() time.Time) *Loop {
	return newLoop(r, maxRuns, maxPods, now)
}

// AbandonMarked はテストのために、run id に終え直す印が付いているかを返す。
func (l *Loop) AbandonMarked(id agentrun.ID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failures[id].abandon
}

// SanitizeTurn はテストのために sanitizeTurn を出す。
var SanitizeTurn = sanitizeTurn

// ValidBranchName はテストのために validBranchName を出す。
var ValidBranchName = validBranchName

// ReviewableAuthor はテストのために reviewableAuthor を出す。
var ReviewableAuthor = reviewableAuthor

// EndedFlowText・ReviewRequestText・FixRequestText はテストのために、流れの文を作る関数を出す。
var (
	EndedFlowText     = endedFlowText
	ReviewRequestText = reviewRequestText
	FixRequestText    = fixRequestText
)

// ExternalFailureMessage はテストのために、externalFailure がモデルに返す文を出す。
func ExternalFailureMessage(err error) (string, bool) {
	res, ok := externalFailure(agentrun.Run{}, ToolCall{}, err)
	return res.Content, ok
}
