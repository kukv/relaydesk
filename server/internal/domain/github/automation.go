package github

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// AutomationKind はプルリクエストの観測から積む自動化の依頼の種類。
type AutomationKind string

// AutomationRenovateCIFix は、Renovate の PR の CI の失敗を自動で直す依頼。
const AutomationRenovateCIFix AutomationKind = "renovate_ci_fix"

func ParseAutomationKind(raw string) (AutomationKind, error) {
	if k := AutomationKind(raw); k.IsRenovateCIFix() {
		return k, nil
	}
	return "", fmt.Errorf("%w: unknown automation kind %q", domain.ErrValidation, raw)
}

func (k AutomationKind) IsRenovateCIFix() bool { return k == AutomationRenovateCIFix }

// AutomationState は依頼の状態。待ち(pending)から、処理して済み(done)か見送り(skipped)になる。
type AutomationState string

const (
	AutomationPending AutomationState = "pending"
	AutomationDone    AutomationState = "done"
	AutomationSkipped AutomationState = "skipped"
)

func ParseAutomationState(raw string) (AutomationState, error) {
	switch s := AutomationState(raw); s {
	case AutomationPending, AutomationDone, AutomationSkipped:
		return s, nil
	}
	return "", fmt.Errorf("%w: unknown automation state %q", domain.ErrValidation, raw)
}

func (s AutomationState) IsPending() bool { return s == AutomationPending }
func (s AutomationState) IsDone() bool    { return s == AutomationDone }
func (s AutomationState) IsSkipped() bool { return s == AutomationSkipped }

// AutomationRequestID は自動化の依頼の ID。
type AutomationRequestID uuid.UUID

// NewAutomationRequestID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewAutomationRequestID() AutomationRequestID {
	return AutomationRequestID(uuid.Must(uuid.NewV7()))
}

func (id AutomationRequestID) String() string {
	return uuid.UUID(id).String()
}

// AutomationRequest はプルリクエストの head の SHA について積んだ自動化の依頼 1 件。同じ PR・SHA・種類の依頼は 1 件だけ。
// FailedAt は CI が落ちた時刻(GitHub のチェックの時刻)。Reason は見送りの理由。NextAttemptAt は待ちの依頼を次に
// 処理する時刻。FinishedAt は済み・見送りにした時刻(待ちならゼロ値)。MainPendingSince は、既定のブランチの同じチェックの
// 結果を待ち始めた時刻(待っていなければゼロ値)。
type AutomationRequest struct {
	ID               AutomationRequestID
	WorkspaceID      workspace.ID
	Kind             AutomationKind
	PullRequest      PullRequestID
	HeadSHA          string
	FailedAt         time.Time
	CreatedAt        time.Time
	State            AutomationState
	Reason           string
	NextAttemptAt    time.Time
	FinishedAt       time.Time
	MainPendingSince time.Time
}

// NewAutomationRequest は待ちの依頼を作る。now に積み、now から処理できる。
func NewAutomationRequest(ws workspace.ID, kind AutomationKind, pr PullRequestID, sha string, failedAt, now time.Time) AutomationRequest {
	return AutomationRequest{
		ID: NewAutomationRequestID(), WorkspaceID: ws, Kind: kind, PullRequest: pr, HeadSHA: sha, FailedAt: failedAt,
		CreatedAt: now, State: AutomationPending, NextAttemptAt: now,
	}
}

// Done は依頼を now に済みにする。
func (r AutomationRequest) Done(now time.Time) AutomationRequest {
	r.State, r.FinishedAt = AutomationDone, now
	return r
}

// Skip は依頼を now に理由 reason で見送りにする。
func (r AutomationRequest) Skip(reason string, now time.Time) AutomationRequest {
	r.State, r.Reason, r.FinishedAt = AutomationSkipped, reason, now
	return r
}

// Defer は依頼を待ちのまま、next まで処理しないようにする。
func (r AutomationRequest) Defer(next time.Time) AutomationRequest {
	r.NextAttemptAt = next
	return r
}

// WaitForMain は、既定のブランチの同じチェックの結果がまだ出ていないことを now に見たコピーを返す。待ち始めた時刻は
// 最初に見たときだけ入れる(待つ上限 MainPendingLimit はそこから数える)。
func (r AutomationRequest) WaitForMain(now time.Time) AutomationRequest {
	if r.MainPendingSince.IsZero() {
		r.MainPendingSince = now
	}
	return r
}

// RetryExpired は、積んだ時刻(CreatedAt。最後に失敗した時刻ではない)から FixRequestLimit が過ぎ、処理の失敗をもう試し
// 直さないことを表す。
func (r AutomationRequest) RetryExpired(now time.Time) bool {
	return !now.Before(r.CreatedAt.Add(FixRequestLimit))
}

// IsSameAttempt は、o が r と同じ処理の回の依頼か(待ちのままで、次の時刻と main を待ち始めた時刻が変わっていない)を
// 返す。トランザクションの外で読んだ依頼 r を、押さえ直した o と比べ、その間にほかが処理していないかを確かめる。
func (r AutomationRequest) IsSameAttempt(o AutomationRequest) bool {
	return r.ID == o.ID && r.State.IsPending() && o.State.IsPending() && r.NextAttemptAt.Equal(o.NextAttemptAt) &&
		r.MainPendingSince.Equal(o.MainPendingSince)
}

// IsAutomationAuthor は、作者だけで見て、プルリクエストが自動化の対象になりうるか(今は Renovate のボットか)を返す。作者の
// 分からない PR はなりえない。偽なら、リポジトリの自動修正の設定を読むまでもなく AcceptsUnkeyed・RequestsAutofix は偽になる。
func IsAutomationAuthor(author Author) bool {
	return author.Is(RenovateBotID)
}

// AcceptsUnkeyed は、タスクのキーの無いプルリクエストを保存してよいか(自動化の入口に当てはまるか)を返す。今の入口は、
// 作者が自動化の対象になりうる(IsAutomationAuthor)うえで、リポジトリの自動修正がオン(targetEnabled)であること。
func AcceptsUnkeyed(author Author, targetEnabled bool) bool {
	return IsAutomationAuthor(author) && targetEnabled
}

// RequestsAutofix は、保存したプルリクエスト(キーで紐づいたものも)の CI の失敗で、自動修正の依頼を積む対象かを返す。
// 作者が自動化の対象になりうる(IsAutomationAuthor)うえで、リポジトリの自動修正がオン(targetEnabled)であること。積む
// 時機は ShouldRequestFix が決める。
func RequestsAutofix(author Author, targetEnabled bool) bool {
	return IsAutomationAuthor(author) && targetEnabled
}

// ShouldRequestFix は、CI の結果が before から after に変わったときに、自動修正の依頼を積むかを返す。失敗でない状態から
// 失敗に変わり、落ちた時刻 failedAt が自動修正をオンにした時刻 enabledAt より後のときだけ積む(オンにする前から落ちて
// いた CI は拾わない)。
func ShouldRequestFix(before, after CIState, failedAt, enabledAt time.Time) bool {
	return !before.IsFailure() && after.IsFailure() && failedAt.After(enabledAt)
}

// LatestFailureAt は CI の行のうち、失敗したものの GitHub の時刻の最大を返す。失敗が無ければゼロ値。
func LatestFailureAt(checks []CheckObservation) time.Time {
	var at time.Time
	for _, c := range checks {
		if c.State.IsFailure() && c.UpdatedAt.After(at) {
			at = c.UpdatedAt
		}
	}
	return at
}
