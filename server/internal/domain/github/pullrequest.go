package github

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// PullRequestID は relaydesk の中のプルリクエストの ID。
type PullRequestID uuid.UUID

// NewPullRequestID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewPullRequestID() PullRequestID {
	return PullRequestID(uuid.Must(uuid.NewV7()))
}

func ParsePullRequestID(raw string) (PullRequestID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return PullRequestID{}, fmt.Errorf("%w: invalid pull request id", domain.ErrValidation)
	}
	return PullRequestID(u), nil
}

func (id PullRequestID) String() string {
	return uuid.UUID(id).String()
}

// PRState はプルリクエストの状態。
type PRState string

const (
	PRStateOpen   PRState = "open"
	PRStateClosed PRState = "closed"
	PRStateMerged PRState = "merged"
)

func ParsePRState(raw string) (PRState, error) {
	switch s := PRState(raw); s {
	case PRStateOpen, PRStateClosed, PRStateMerged:
		return s, nil
	}
	return "", fmt.Errorf("%w: unknown pull request state %q", domain.ErrValidation, raw)
}

func (s PRState) IsOpen() bool   { return s == PRStateOpen }
func (s PRState) IsClosed() bool { return s == PRStateClosed }
func (s PRState) IsMerged() bool { return s == PRStateMerged }

// ChangeKind はプルリクエストの変化の種類。ルールの出来事になる。
type ChangeKind string

const (
	ChangeOpened                 ChangeKind = "opened"
	ChangeMerged                 ChangeKind = "merged"
	ChangeClosed                 ChangeKind = "closed"
	ChangeReviewApproved         ChangeKind = "review_approved"
	ChangeReviewChangesRequested ChangeKind = "review_changes_requested"
)

func ParseChangeKind(raw string) (ChangeKind, error) {
	switch k := ChangeKind(raw); k {
	case ChangeOpened, ChangeMerged, ChangeClosed, ChangeReviewApproved, ChangeReviewChangesRequested:
		return k, nil
	}
	return "", fmt.Errorf("%w: unknown change kind %q", domain.ErrValidation, raw)
}

func (k ChangeKind) IsOpened() bool                 { return k == ChangeOpened }
func (k ChangeKind) IsMerged() bool                 { return k == ChangeMerged }
func (k ChangeKind) IsClosed() bool                 { return k == ChangeClosed }
func (k ChangeKind) IsReviewApproved() bool         { return k == ChangeReviewApproved }
func (k ChangeKind) IsReviewChangesRequested() bool { return k == ChangeReviewChangesRequested }

// Change はプルリクエストに起きた、ルールが扱う変化。
type Change struct {
	Kind ChangeKind
}

// PullRequestObservation は GitHub から観測したプルリクエストの値(Webhook・ポーリング・手動の取得で共通)。
// Body は紐づけの検索にだけ使い、保存しない。
type PullRequestObservation struct {
	Repository RepositoryID
	Number     int
	Title      string
	Body       string
	HeadRef    string
	HeadSHA    string
	URL        string
	State      PRState
	Draft      bool
	UpdatedAt  time.Time
}

// PullRequest は保存するプルリクエストの状態。
type PullRequest struct {
	ID          PullRequestID
	WorkspaceID workspace.ID
	Repository  RepositoryID
	Number      int
	Title       string
	HeadRef     string
	HeadSHA     string
	URL         string
	State       PRState
	Draft       bool
	UpdatedAt   time.Time
	Review      ReviewDecision
}

// AnnouncesFirstSight は、初めて見たプルリクエストの変化を出してよい配信かを返す。
// Webhook の pull_request の opened・ready_for_review・closed だけが true。それ以外(edited・synchronize、
// レビュー・CI の配信、ポーリング、手動の紐づけ)は保存だけをして変化を出さない(基準線)。
func AnnouncesFirstSight(event, action string) bool {
	if event != "pull_request" {
		return false
	}
	switch action {
	case "opened", "ready_for_review", "closed":
		return true
	}
	return false
}

// isReady は「open かつドラフトでない」(レビューを求められる状態)。
func (o PullRequestObservation) isReady() bool {
	return o.State.IsOpen() && !o.Draft
}

// NewPullRequest は初めて見たプルリクエストを作る。announce が false なら変化を出さない。
func NewPullRequest(ws workspace.ID, o PullRequestObservation, announce bool) (PullRequest, []Change) {
	p := PullRequest{
		ID:          NewPullRequestID(),
		WorkspaceID: ws,
		Repository:  o.Repository,
		Number:      o.Number,
		Title:       o.Title,
		HeadRef:     o.HeadRef,
		HeadSHA:     o.HeadSHA,
		URL:         o.URL,
		State:       o.State,
		Draft:       o.Draft,
		UpdatedAt:   o.UpdatedAt,
		Review:      ReviewNone,
	}
	if !announce {
		return p, nil
	}
	switch {
	case o.State.IsMerged():
		return p, []Change{{Kind: ChangeMerged}}
	case o.State.IsClosed():
		return p, []Change{{Kind: ChangeClosed}}
	case o.isReady():
		return p, []Change{{Kind: ChangeOpened}}
	}
	return p, nil
}

// Observe は新しい観測を取り込み、次の状態・変化・項目が変わったかを返す。
// 保存済みより古い観測は無視する(next == p、変化なし、updated は false)。
func (p PullRequest) Observe(o PullRequestObservation) (next PullRequest, changes []Change, updated bool) {
	if o.UpdatedAt.Before(p.UpdatedAt) {
		return p, nil, false
	}
	next = p
	next.Title = o.Title
	next.HeadRef = o.HeadRef
	next.HeadSHA = o.HeadSHA
	next.URL = o.URL
	next.State = o.State
	next.Draft = o.Draft
	next.UpdatedAt = o.UpdatedAt

	wasReady := p.State.IsOpen() && !p.Draft
	switch {
	case !p.State.IsMerged() && o.State.IsMerged():
		changes = append(changes, Change{Kind: ChangeMerged})
	case p.State.IsOpen() && o.State.IsClosed():
		changes = append(changes, Change{Kind: ChangeClosed})
	case p.State.IsOpen() && !wasReady && o.isReady():
		// ドラフトから Ready へ。クローズからの再オープンでは出さない。
		changes = append(changes, Change{Kind: ChangeOpened})
	}

	// UpdatedAt だけの進みは「項目が変わった」に数えない。
	cmp := next
	cmp.UpdatedAt = p.UpdatedAt
	updated = cmp != p
	return next, changes, updated
}

// WithReview はレビューの結果を置き換える。承認または変更の要求に変わったときだけ変化を出す。
func (p PullRequest) WithReview(d ReviewDecision) (PullRequest, []Change) {
	if p.Review == d {
		return p, nil
	}
	p.Review = d
	switch {
	case d.IsApproved():
		return p, []Change{{Kind: ChangeReviewApproved}}
	case d.IsChangesRequested():
		return p, []Change{{Kind: ChangeReviewChangesRequested}}
	}
	return p, nil
}

// PullRequestCounts はタスクに紐づいたプルリクエストの状態ごとの数。
type PullRequestCounts struct {
	Open, Draft, Merged, Closed int
}

func (c PullRequestCounts) Total() int {
	return c.Open + c.Draft + c.Merged + c.Closed
}

// AllMerged は 1 件以上あり、すべてマージ済みのとき true。
func (c PullRequestCounts) AllMerged() bool {
	return c.Total() > 0 && c.Merged == c.Total()
}
