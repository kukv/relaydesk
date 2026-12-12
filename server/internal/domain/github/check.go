package github

import (
	"fmt"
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
