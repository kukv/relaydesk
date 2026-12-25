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

// RenovateBotID は Renovate のボット(renovate[bot])の GitHub の user.id。
const RenovateBotID int64 = 29139614

// Author はプルリクエストの作者(GitHub の user)。ID が 0 なら分からない(作者を運ばない観測)。Bot は GitHub の
// type が Bot か。PullRequest を != で比べるので、比較できる型のままにする。
type Author struct {
	ID    int64
	Login string
	Bot   bool
}

// IsKnown は作者が分かっているかを返す。
func (a Author) IsKnown() bool { return a.ID != 0 }

// Is は作者が GitHub の user.id が id の利用者かを返す。分からない作者はどの id とも一致しない。
func (a Author) Is(id int64) bool { return a.IsKnown() && a.ID == id }

// CanLookUp は作者の権限を GitHub で引けるか(ID とログイン名が分かっているか)を返す。
func (a Author) CanLookUp() bool { return a.IsKnown() && a.Login != "" }

// CanWrite は、作者のログイン名で引いた利用者 c が作者本人で、リポジトリに書き込めるかを返す。ログイン名は変えられ、
// 空いた名前は別の人が取れるので、user.id も比べる。
func (a Author) CanWrite(c Collaborator) bool { return a.Is(c.UserID) && c.Permission.CanWrite() }

// Collaborator はログイン名で引いた利用者(user.id)と、リポジトリでの権限。
type Collaborator struct {
	UserID     int64
	Permission RepositoryPermission
}

// RepositoryPermission はリポジトリでの権限(GitHub の従来の基本の役割)。maintain は write、triage は read に写る。
type RepositoryPermission string

const (
	RepositoryPermissionNone  RepositoryPermission = "none"
	RepositoryPermissionRead  RepositoryPermission = "read"
	RepositoryPermissionWrite RepositoryPermission = "write"
	RepositoryPermissionAdmin RepositoryPermission = "admin"
)

func ParseRepositoryPermission(raw string) (RepositoryPermission, error) {
	switch p := RepositoryPermission(raw); p {
	case RepositoryPermissionNone, RepositoryPermissionRead, RepositoryPermissionWrite, RepositoryPermissionAdmin:
		return p, nil
	}
	return "", fmt.Errorf("%w: unknown repository permission %q", domain.ErrValidation, raw)
}

// CanWrite はリポジトリに書き込める権限かを返す。
func (p RepositoryPermission) CanWrite() bool {
	return p == RepositoryPermissionWrite || p == RepositoryPermissionAdmin
}

// PullRequestObservation は GitHub から観測したプルリクエストの値(Webhook・ポーリング・手動の取得で共通)。
// Body は紐づけの検索にだけ使い、保存しない。CreatedAt はポーリングで初めて見たときに変化を出すかの判定にだけ使い、
// 保存しない。
type PullRequestObservation struct {
	Repository RepositoryID
	// RepositoryName は owner/repo。リネームに追従するため、空でなければ取り込む。
	RepositoryName string
	Number         int
	Title          string
	Body           string
	HeadRef        string
	HeadSHA        string
	URL            string
	State          PRState
	Draft          bool
	// Author は作者。作者を運ばない観測(作者を持つ前のポーリングの配信など)ではゼロ値。
	Author    Author
	CreatedAt time.Time
	UpdatedAt time.Time
}

// PullRequestHead は、エージェントの道具が GitHub から読むプルリクエストの今の head(保存しない)。
// HeadRepositoryID は head のリポジトリの ID(消されていれば 0)、BaseRepositoryID は base のリポジトリの ID。AuthorID は
// 投稿者の user.id(投稿者が無ければ 0)、Additions・Deletions は GitHub の足した行数と削除した行数。
type PullRequestHead struct {
	Number           int
	Title, URL       string
	State            PRState
	Draft            bool
	HeadRef, HeadSHA string
	HeadRepositoryID int64
	BaseRepositoryID int64
	AuthorID         int64
	Additions        int
	Deletions        int
}

// Lines は変更の行数(GitHub の additions + deletions)。
func (h PullRequestHead) Lines() int {
	return h.Additions + h.Deletions
}

// FromFork は head のリポジトリが base と違うか、消されて分からない(0)かを返す。
func (h PullRequestHead) FromFork() bool {
	return h.HeadRepositoryID == 0 || h.HeadRepositoryID != h.BaseRepositoryID
}

// PullRequest は保存するプルリクエストの状態。OpenedAnnounced は、今のレビューを求められる状態(open かつドラフトで
// ない)について作成の変化をもう出したか。ドラフトに戻ると false に戻る。
type PullRequest struct {
	ID          PullRequestID
	WorkspaceID workspace.ID
	Repository  RepositoryID
	// RepositoryName は owner/repo。
	RepositoryName string
	Number         int
	Title          string
	HeadRef        string
	HeadSHA        string
	URL            string
	State          PRState
	Draft          bool
	// Author は作者。作者の分からない観測では書き換えない(Observe)。
	Author    Author
	UpdatedAt time.Time
	Review    ReviewDecision
	// OpenedAnnounced は表示しない(Observe の updated に数えない)。
	OpenedAnnounced bool
	// CommentID は relaydesk が PR に付けたコメントの ID(GitHub が採番)。0 は未作成。表示しない。
	CommentID int64
}

// AnnouncesFirstSight は、初めて見たプルリクエストの変化を出してよい配信かを返す。
// Webhook の pull_request の opened・ready_for_review・closed だけが true。それ以外(edited・synchronize、
// レビュー・CI の配信、ポーリング、手動の紐づけ)は保存だけをして変化を出さない(基準線)。ただし edited と手動の
// 紐づけでは、新しく紐づいたタスクに OpenedForLink の作成の変化を出す。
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

// AnnouncesOpened は、保存済みのプルリクエストにも作成の変化を出してよい配信かを返す。Webhook の pull_request の
// opened・ready_for_review だけが true。先に別の配信(labeled・synchronize・ポーリング等)が変化を出さずに保存して
// いても、この配信で作成を一度だけ知らせる(AnnounceOpened)。
func AnnouncesOpened(event, action string) bool {
	if event != "pull_request" {
		return false
	}
	return action == "opened" || action == "ready_for_review"
}

// OpensOnLink は、プルリクエストが新しくタスクに紐づいたときに、そのタスクへ作成の変化を出してよい配信かを返す。
// Webhook の pull_request の edited(タイトル・本文の書き換えで ID が入る)だけが true。ポーリングなどで初めて見た
// 既存のプルリクエストは基準線のまま(App を入れた直後に多くのタスクがいっせいに動かないように)。
func OpensOnLink(event, action string) bool {
	return event == "pull_request" && action == "edited"
}

// isReady は「open かつドラフトでない」(レビューを求められる状態)。
func (o PullRequestObservation) isReady() bool {
	return o.State.IsOpen() && !o.Draft
}

func (p PullRequest) isReady() bool {
	return p.State.IsOpen() && !p.Draft
}

// IsNewerThan は、保存した状態が観測 o より新しい(o が古い観測)かを返す。
func (p PullRequest) IsNewerThan(o PullRequestObservation) bool {
	return o.UpdatedAt.Before(p.UpdatedAt)
}

// NewPullRequest は初めて見たプルリクエストを作る。announce が false なら変化を出さない。
func NewPullRequest(ws workspace.ID, o PullRequestObservation, announce bool) (PullRequest, []Change) {
	p := PullRequest{
		ID:             NewPullRequestID(),
		WorkspaceID:    ws,
		Repository:     o.Repository,
		RepositoryName: o.RepositoryName,
		Number:         o.Number,
		Title:          o.Title,
		HeadRef:        o.HeadRef,
		HeadSHA:        o.HeadSHA,
		URL:            o.URL,
		State:          o.State,
		Draft:          o.Draft,
		Author:         o.Author,
		UpdatedAt:      o.UpdatedAt,
		Review:         ReviewNone,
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
		p.OpenedAnnounced = true
		return p, []Change{{Kind: ChangeOpened}}
	}
	return p, nil
}

// Observe は新しい観測を取り込み、次の状態・変化・項目が変わったかを返す。
// 保存済みより古い観測は無視する(next == p、変化なし、updated は false)。
func (p PullRequest) Observe(o PullRequestObservation) (next PullRequest, changes []Change, updated bool) {
	if p.IsNewerThan(o) {
		return p, nil, false
	}
	next = p
	if o.RepositoryName != "" {
		next.RepositoryName = o.RepositoryName
	}
	next.Title = o.Title
	next.HeadRef = o.HeadRef
	next.HeadSHA = o.HeadSHA
	next.URL = o.URL
	next.State = o.State
	next.Draft = o.Draft
	if o.Author.IsKnown() {
		next.Author = o.Author
	}
	next.UpdatedAt = o.UpdatedAt
	if next.Draft {
		// ドラフトに戻したら、次に Ready にしたときにまた作成を知らせる。
		next.OpenedAnnounced = false
	}

	wasReady := p.isReady()
	switch {
	case !p.State.IsMerged() && o.State.IsMerged():
		changes = append(changes, Change{Kind: ChangeMerged})
	case p.State.IsOpen() && o.State.IsClosed():
		changes = append(changes, Change{Kind: ChangeClosed})
	case p.State.IsOpen() && !wasReady && o.isReady():
		// ドラフトから Ready へ。クローズからの再オープンでは出さない。
		next, changes = next.AnnounceOpened()
	}

	// UpdatedAt・OpenedAnnounced だけの変化は「項目が変わった」に数えない。
	cmp := next
	cmp.UpdatedAt = p.UpdatedAt
	cmp.OpenedAnnounced = p.OpenedAnnounced
	updated = cmp != p
	return next, changes, updated
}

// AnnounceOpened は、レビューを求められる状態(open かつドラフトでない)で、まだ作成を知らせていなければ作成の変化を
// 出し、知らせた印を付ける。それ以外では何もしない(同じ配信の再送や、閉じた・ドラフトの PR では出さない)。
func (p PullRequest) AnnounceOpened() (PullRequest, []Change) {
	if !p.isReady() || p.OpenedAnnounced {
		return p, nil
	}
	p.OpenedAnnounced = true
	return p, []Change{{Kind: ChangeOpened}}
}

// OpenedForLink は、新しく紐づいたタスクに出す作成の変化を返す。レビューを求められる状態なら、作成をもう知らせて
// いても出し(知らせた先は前から紐づいたタスク)、作成を知らせた印を立てる(後から届いた opened で二重に出さない)。
func (p PullRequest) OpenedForLink() (PullRequest, []Change) {
	if !p.isReady() {
		return p, nil
	}
	p.OpenedAnnounced = true
	return p, []Change{{Kind: ChangeOpened}}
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
