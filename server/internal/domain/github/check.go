package github

import (
	"fmt"
	"strings"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// CheckState は 1 つの CI(check suite・commit status)の状態。
type CheckState string

const (
	CheckPending CheckState = "pending"
	CheckSuccess CheckState = "success"
	CheckFailure CheckState = "failure"
)

func ParseCheckState(raw string) (CheckState, error) {
	switch s := CheckState(raw); s {
	case CheckPending, CheckSuccess, CheckFailure:
		return s, nil
	}
	return "", fmt.Errorf("%w: unknown check state %q", domain.ErrValidation, raw)
}

func (s CheckState) IsPending() bool { return s == CheckPending }
func (s CheckState) IsSuccess() bool { return s == CheckSuccess }
func (s CheckState) IsFailure() bool { return s == CheckFailure }

// CheckObservation はコミットの 1 つの CI の観測。Key は check suite なら "check_suite:<ID>"、
// commit status なら "status:<context>"。
type CheckObservation struct {
	Repository RepositoryID
	SHA        string
	Key        string
	State      CheckState
	UpdatedAt  time.Time
}

// statusKeyPrefix は commit status の観測のキーの接頭辞(続きは context)。
const statusKeyPrefix = "status:"

// CheckResult は名前の付いたチェック 1 つの状態。Name は check run の名前か commit status の context。PR で落ちた
// チェックを、既定のブランチの同じ名前のチェックと比べるのに使う。
type CheckResult struct {
	Name  string
	State CheckState
}

// StatusResult は commit status の観測なら、context を名前にした結果を返す。check suite の観測(名前を持たない)なら
// ok は偽。
func (c CheckObservation) StatusResult() (CheckResult, bool) {
	name, ok := strings.CutPrefix(c.Key, statusKeyPrefix)
	if !ok {
		return CheckResult{}, false
	}
	return CheckResult{Name: name, State: c.State}, true
}

// CheckRun はコミットの 1 つの check run(エージェントの道具が GitHub から読む。保存しない)。Status・Conclusion は
// GitHub の値(Conclusion は終わっていなければ空)、App は作った App のスラッグ。
type CheckRun struct {
	ID                            int64
	Name, Status, Conclusion, App string
}

// IsActionsJob は GitHub Actions の check run か(その ID はジョブの ID と同じで、ジョブのログを読める)。
func (c CheckRun) IsActionsJob() bool {
	return c.App == "github-actions"
}

// State は check run の状態。check suite と同じく、completed 以外は実行中、success・neutral・skipped は成功、ほかの結論は失敗。
func (c CheckRun) State() CheckState {
	return SuiteCheckState(c.Status, c.Conclusion)
}

// Result は check run の名前と状態。
func (c CheckRun) Result() CheckResult {
	return CheckResult{Name: c.Name, State: c.State()}
}

// Job は GitHub Actions のジョブ(保存しない)。失敗した check run が、ジョブが実際に動いて落ちたのか、動き出さずに
// 落ちた(Actions の課金の失敗など。steps も runner_name も空のまま failure になる)のかを見分けるために読む。
type Job struct {
	ID         int64
	Steps      int
	RunnerName string
}

// Started はジョブが実際に動き出したか(ステップがあるか、ランナーが割り当たったか)。
func (j Job) Started() bool {
	return j.Steps > 0 || j.RunnerName != ""
}

// CIState はプルリクエストの CI の結果。
type CIState string

const (
	CINone    CIState = "none"
	CIPending CIState = "pending"
	CISuccess CIState = "success"
	CIFailure CIState = "failure"
)

func (s CIState) IsNone() bool    { return s == CINone }
func (s CIState) IsPending() bool { return s == CIPending }
func (s CIState) IsSuccess() bool { return s == CISuccess }
func (s CIState) IsFailure() bool { return s == CIFailure }

// AggregateCI は head の SHA の CI の行から結果を求める。無ければ none、1 つでも失敗なら failure、
// 1 つでも実行中なら pending、それ以外は success。
func AggregateCI(checks []CheckObservation) CIState {
	if len(checks) == 0 {
		return CINone
	}
	pending := false
	for _, c := range checks {
		switch {
		case c.State.IsFailure():
			return CIFailure
		case c.State.IsPending():
			pending = true
		}
	}
	if pending {
		return CIPending
	}
	return CISuccess
}

// SuiteCheckState は check suite の status と conclusion を CI の状態に写す。completed 以外は実行中、
// completed の success・neutral・skipped は成功、それ以外の結論は失敗。
func SuiteCheckState(status, conclusion string) CheckState {
	if status != "completed" {
		return CheckPending
	}
	switch conclusion {
	case "success", "neutral", "skipped":
		return CheckSuccess
	}
	return CheckFailure
}

// StatusCheckState は commit status の state を CI の状態に写す。pending は実行中、success は成功、
// それ以外(failure・error)は失敗。
func StatusCheckState(state string) CheckState {
	switch state {
	case "success":
		return CheckSuccess
	case "pending":
		return CheckPending
	}
	return CheckFailure
}
