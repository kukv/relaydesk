package appagentrun

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
)

// Runner は Loop が使うもの(テストでフェイクを渡すため)。
type Runner interface {
	Ready(ctx context.Context, limit, maxPods int) ([]agentrun.ID, error)
	Run(ctx context.Context, id agentrun.ID) error
}

// NewLoopFor はテストのために、Executor の代わりに r で Loop を組む。
func NewLoopFor(r Runner, maxRuns, maxPods int) *Loop {
	return newLoop(r, maxRuns, maxPods)
}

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
