package github

import (
	"fmt"
	"maps"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// ReviewState は 1 件のレビューの状態。
type ReviewState string

const (
	ReviewStateApproved         ReviewState = "approved"
	ReviewStateChangesRequested ReviewState = "changes_requested"
	ReviewStateCommented        ReviewState = "commented"
	ReviewStateDismissed        ReviewState = "dismissed"
)

func ParseReviewState(raw string) (ReviewState, error) {
	switch s := ReviewState(raw); s {
	case ReviewStateApproved, ReviewStateChangesRequested, ReviewStateCommented, ReviewStateDismissed:
		return s, nil
	}
	return "", fmt.Errorf("%w: unknown review state %q", domain.ErrValidation, raw)
}

func (s ReviewState) IsApproved() bool         { return s == ReviewStateApproved }
func (s ReviewState) IsChangesRequested() bool { return s == ReviewStateChangesRequested }
func (s ReviewState) IsCommented() bool        { return s == ReviewStateCommented }
func (s ReviewState) IsDismissed() bool        { return s == ReviewStateDismissed }

// ReviewDecision はプルリクエストのレビューの結果。
type ReviewDecision string

const (
	ReviewNone             ReviewDecision = "none"
	ReviewApproved         ReviewDecision = "approved"
	ReviewChangesRequested ReviewDecision = "changes_requested"
)

func ParseReviewDecision(raw string) (ReviewDecision, error) {
	switch d := ReviewDecision(raw); d {
	case ReviewNone, ReviewApproved, ReviewChangesRequested:
		return d, nil
	}
	return "", fmt.Errorf("%w: unknown review decision %q", domain.ErrValidation, raw)
}

func (d ReviewDecision) IsNone() bool             { return d == ReviewNone }
func (d ReviewDecision) IsApproved() bool         { return d == ReviewApproved }
func (d ReviewDecision) IsChangesRequested() bool { return d == ReviewChangesRequested }

// ReviewObservation はレビュアー 1 人の 1 件のレビュー。
type ReviewObservation struct {
	Reviewer    int64
	ReviewID    int64
	State       ReviewState
	SubmittedAt time.Time
}

// ReviewDetail はエージェントの道具が GitHub から読む 1 件のレビュー(保存しない)。State は GitHub の値の小文字、
// Author は書いた人のログイン名。
type ReviewDetail struct {
	Author, State, Body string
	SubmittedAt         time.Time
}

// ReviewComment はエージェントの道具が GitHub から読む、行ごとのレビューコメント 1 件(保存しない)。InReplyTo は
// 返信先のコメントの ID(返信でなければ 0)、Line は今の差分の行(無ければ元の差分の行)。
type ReviewComment struct {
	ID, InReplyTo int64
	Author, Path  string
	Line          int
	Body          string
	CreatedAt     time.Time
}

// Reviewers はエージェントにレビューを渡してよい投稿者の集まり。GitHub の user.id だけで比べる(ログイン名は変えられる)。
// ゼロ値は誰も通さない。
type Reviewers struct {
	ids map[int64]struct{}
}

// NewReviewers はリポジトリに書き込める人 writers(user.id)と、ワークスペースで許可した App apps を通す Reviewers を返す。
func NewReviewers(writers []int64, apps []ReviewApp) Reviewers {
	ids := make(map[int64]struct{}, len(writers)+len(apps))
	for _, id := range writers {
		ids[id] = struct{}{}
	}
	for _, a := range apps {
		ids[a.UserID] = struct{}{}
	}
	return Reviewers{ids: ids}
}

// Allows は投稿者 userID のレビューをエージェントに渡してよいかを返す。0(投稿者の無いレビュー)はいつも渡さない。
func (r Reviewers) Allows(userID int64) bool {
	if userID == 0 {
		return false
	}
	_, ok := r.ids[userID]
	return ok
}

// Decide は人ごとの最新のレビューから結果を求める。1 人でも変更の要求なら変更の要求、
// そうでなく 1 人でも承認なら承認、それ以外は none。
func Decide(latest map[int64]ReviewObservation) ReviewDecision {
	approved := false
	for _, r := range latest {
		switch {
		case r.State.IsChangesRequested():
			return ReviewChangesRequested
		case r.State.IsApproved():
			approved = true
		}
	}
	if approved {
		return ReviewApproved
	}
	return ReviewNone
}

// MergeReview は人ごとの最新のレビューに o を取り込み、変わったかを返す。入力の map は書き換えない。
// 置き換えるのは submitted_at が新しいとき、または同じレビュー ID のとき(時刻によらない。dismissed は
// 元のレビューと同じ ID・同じ時刻で届きうる)。commented は人の結果を変えない。dismissed はその人を消す。
func MergeReview(latest map[int64]ReviewObservation, o ReviewObservation) (map[int64]ReviewObservation, bool) {
	if o.State.IsCommented() {
		return latest, false
	}
	cur, ok := latest[o.Reviewer]
	if !ok {
		if o.State.IsDismissed() {
			return latest, false
		}
	} else if !o.SubmittedAt.After(cur.SubmittedAt) && o.ReviewID != cur.ReviewID {
		return latest, false
	}
	next := maps.Clone(latest)
	if next == nil {
		next = map[int64]ReviewObservation{}
	}
	if o.State.IsDismissed() {
		delete(next, o.Reviewer)
	} else {
		next[o.Reviewer] = o
	}
	return next, true
}
