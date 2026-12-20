package rule

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// RunID は実行の記録の ID。UUIDv7 なので新しい順に並べられる。
type RunID uuid.UUID

// NewRunID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewRunID() RunID {
	return RunID(uuid.Must(uuid.NewV7()))
}

func ParseRunID(raw string) (RunID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return RunID{}, fmt.Errorf("%w: invalid rule run id", domain.ErrValidation)
	}
	return RunID(u), nil
}

func (id RunID) String() string {
	return uuid.UUID(id).String()
}

// RunOutcome は実行の結果。
type RunOutcome string

const (
	// OutcomeApplied は 1 つ以上のタスクが変わった・コメントを投稿した。
	OutcomeApplied RunOutcome = "applied"
	// OutcomeNoChange は当たったが、どのタスクもすでにその値だった。
	OutcomeNoChange RunOutcome = "no_change"
	// OutcomeSkipped はプロジェクトで使っていないプロパティを使う・タスクが消えたなどで何もしなかった。
	OutcomeSkipped RunOutcome = "skipped"
	// OutcomeBroken は参照先が消えていて(Problems)何もしなかった。
	OutcomeBroken RunOutcome = "broken"
	// OutcomeDepthLimit は連鎖の上限(5 段)に達していて何もしなかった。ルールの変更でルールを動かさなくなったので今は
	// 記録せず、それより前の記録を読むためだけに残す。
	OutcomeDepthLimit RunOutcome = "depth_limit"
	// OutcomeFailed は再試行しても処理に失敗した。
	OutcomeFailed RunOutcome = "failed"
)

func ParseRunOutcome(raw string) (RunOutcome, error) {
	switch o := RunOutcome(raw); o {
	case OutcomeApplied, OutcomeNoChange, OutcomeSkipped, OutcomeBroken, OutcomeDepthLimit, OutcomeFailed:
		return o, nil
	}
	return "", fmt.Errorf("%w: invalid rule run outcome %q", domain.ErrValidation, raw)
}

func (o RunOutcome) IsApplied() bool    { return o == OutcomeApplied }
func (o RunOutcome) IsNoChange() bool   { return o == OutcomeNoChange }
func (o RunOutcome) IsSkipped() bool    { return o == OutcomeSkipped }
func (o RunOutcome) IsBroken() bool     { return o == OutcomeBroken }
func (o RunOutcome) IsDepthLimit() bool { return o == OutcomeDepthLimit }
func (o RunOutcome) IsFailed() bool     { return o == OutcomeFailed }

// Run はルールの 1 回の実行の記録。TaskID は出来事のタスク。Detail は結果の補足(失敗の理由など)。
type Run struct {
	ID           RunID
	WorkspaceID  workspace.ID
	RuleID       ID
	OccurrenceID occurrence.ID
	TaskID       task.ID
	Outcome      RunOutcome
	Detail       string
	At           time.Time
}

// NewRun は出来事 o でルール r を実行した記録を作る。
func NewRun(r Rule, o occurrence.Occurrence, outcome RunOutcome, detail string, at time.Time) Run {
	return Run{
		ID:           NewRunID(),
		WorkspaceID:  r.WorkspaceID,
		RuleID:       r.ID,
		OccurrenceID: o.ID,
		TaskID:       o.TaskID,
		Outcome:      outcome,
		Detail:       detail,
		At:           at,
	}
}
