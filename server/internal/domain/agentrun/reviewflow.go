package agentrun

import (
	"bytes"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// maxReviewRounds は 1 つの流れで見る回数の上限。レビューは 2 回まで、修正は 1 回まで。
const maxReviewRounds = 2

// ReviewFlowID はレビューの流れの ID。
type ReviewFlowID uuid.UUID

// NewReviewFlowID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewReviewFlowID() ReviewFlowID {
	return ReviewFlowID(uuid.Must(uuid.NewV7()))
}

func ParseReviewFlowID(raw string) (ReviewFlowID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ReviewFlowID{}, fmt.Errorf("%w: invalid review flow id", domain.ErrValidation)
	}
	return ReviewFlowID(u), nil
}

func (id ReviewFlowID) String() string {
	return uuid.UUID(id).String()
}

// FlowPhase は流れの段階。waiting_ci → waiting_review → reviewing → waiting_fix → fixing → waiting_ci(2 回目)→ … → ended。
type FlowPhase string

const (
	PhaseWaitingCI     FlowPhase = "waiting_ci"
	PhaseWaitingReview FlowPhase = "waiting_review"
	PhaseReviewing     FlowPhase = "reviewing"
	PhaseWaitingFix    FlowPhase = "waiting_fix"
	PhaseFixing        FlowPhase = "fixing"
	PhaseEnded         FlowPhase = "ended"
)

func ParseFlowPhase(raw string) (FlowPhase, error) {
	switch p := FlowPhase(raw); p {
	case PhaseWaitingCI, PhaseWaitingReview, PhaseReviewing, PhaseWaitingFix, PhaseFixing, PhaseEnded:
		return p, nil
	}
	return "", fmt.Errorf("%w: invalid review flow phase %q", domain.ErrValidation, raw)
}

func (p FlowPhase) IsWaitingCI() bool     { return p == PhaseWaitingCI }
func (p FlowPhase) IsWaitingReview() bool { return p == PhaseWaitingReview }
func (p FlowPhase) IsReviewing() bool     { return p == PhaseReviewing }
func (p FlowPhase) IsWaitingFix() bool    { return p == PhaseWaitingFix }
func (p FlowPhase) IsFixing() bool        { return p == PhaseFixing }
func (p FlowPhase) IsEnded() bool         { return p == PhaseEnded }

// IsWaiting は run を立てる前の待ち(waiting_ci・waiting_review・waiting_fix)であることを表す。
func (p FlowPhase) IsWaiting() bool {
	return p.IsWaitingCI() || p.IsWaitingReview() || p.IsWaitingFix()
}

// FlowEnd は流れが終わった理由。
type FlowEnd string

const (
	// EndClean は直すべき指摘が無かったこと。
	EndClean FlowEnd = "clean"
	// EndFindingsLeft は 2 回目のレビューでも直すべき指摘が残ったこと。
	EndFindingsLeft FlowEnd = "findings_left"
	// EndNotFixed は修正の run がどの PR にも push しなかったこと。
	EndNotFixed FlowEnd = "not_fixed"
	// EndNoReview はレビューの run がレビューを書かずに終わったこと。
	EndNoReview FlowEnd = "no_review"
	// EndNoAutoFix は PR を出したエージェントが 2 つ以上で、直す役が決まらなかったこと。
	EndNoAutoFix FlowEnd = "no_auto_fix"
	// EndNoPullRequest は見る PR が残らなかったこと。
	EndNoPullRequest FlowEnd = "no_pull_request"
	EndAgentGone     FlowEnd = "agent_gone"
	// EndRunEnded は流れの中の run が完了以外で終わったこと。
	EndRunEnded FlowEnd = "run_ended"
	// EndRequesterLostAccess は、待つ間に依頼者がタスクを書けなくなって(無効にされた・自動化なら設定をオフにしたことも)、
	// 次の run を立てずに終わったこと。
	EndRequesterLostAccess FlowEnd = "requester_lost_access"
	EndCanceledByUser      FlowEnd = "canceled_by_user"
	// EndSuperseded は人が新しいレビューを頼んだこと。
	EndSuperseded FlowEnd = "superseded"
	EndTaskGone   FlowEnd = "task_gone"
	// EndTaskMoved は、待つ間にタスクが別のプロジェクトへ移されて、次の run を立てずに終わったこと。
	EndTaskMoved FlowEnd = "task_moved"
)

func ParseFlowEnd(raw string) (FlowEnd, error) {
	switch e := FlowEnd(raw); e {
	case EndClean, EndFindingsLeft, EndNotFixed, EndNoReview, EndNoAutoFix, EndNoPullRequest, EndAgentGone, EndRunEnded,
		EndRequesterLostAccess, EndCanceledByUser, EndSuperseded, EndTaskGone, EndTaskMoved:
		return e, nil
	}
	return "", fmt.Errorf("%w: invalid review flow end %q", domain.ErrValidation, raw)
}

func (e FlowEnd) IsClean() bool               { return e == EndClean }
func (e FlowEnd) IsFindingsLeft() bool        { return e == EndFindingsLeft }
func (e FlowEnd) IsNotFixed() bool            { return e == EndNotFixed }
func (e FlowEnd) IsNoReview() bool            { return e == EndNoReview }
func (e FlowEnd) IsNoAutoFix() bool           { return e == EndNoAutoFix }
func (e FlowEnd) IsNoPullRequest() bool       { return e == EndNoPullRequest }
func (e FlowEnd) IsAgentGone() bool           { return e == EndAgentGone }
func (e FlowEnd) IsRunEnded() bool            { return e == EndRunEnded }
func (e FlowEnd) IsRequesterLostAccess() bool { return e == EndRequesterLostAccess }
func (e FlowEnd) IsCanceledByUser() bool      { return e == EndCanceledByUser }
func (e FlowEnd) IsSuperseded() bool          { return e == EndSuperseded }
func (e FlowEnd) IsTaskGone() bool            { return e == EndTaskGone }
func (e FlowEnd) IsTaskMoved() bool           { return e == EndTaskMoved }

// FlowDrop は PR が流れから外れた理由。ゼロ値は外れていない。
type FlowDrop string

const (
	DropTooLarge         FlowDrop = "too_large"
	DropCIFailed         FlowDrop = "ci_failed"
	DropCITimeout        FlowDrop = "ci_timeout"
	DropNotLinked        FlowDrop = "not_linked"
	DropNoApp            FlowDrop = "no_app"
	DropClosed           FlowDrop = "closed"
	DropClean            FlowDrop = "clean"
	DropNotFixed         FlowDrop = "not_fixed"
	DropOnePerRepository FlowDrop = "one_per_repository"
	// DropNotReviewed はほかの PR にはレビューが書かれたのに、この PR には書かれなかったこと。
	DropNotReviewed FlowDrop = "not_reviewed"
)

func ParseFlowDrop(raw string) (FlowDrop, error) {
	switch d := FlowDrop(raw); d {
	case "", DropTooLarge, DropCIFailed, DropCITimeout, DropNotLinked, DropNoApp, DropClosed, DropClean, DropNotFixed,
		DropOnePerRepository, DropNotReviewed:
		return d, nil
	}
	return "", fmt.Errorf("%w: invalid review flow drop %q", domain.ErrValidation, raw)
}

// IsNone は PR が外れていない(流れに残っている)ことを表す。
func (d FlowDrop) IsNone() bool { return d == "" }

// IsTooLarge は変更行数が上限を超えて外れたことを表す。
func (d FlowDrop) IsTooLarge() bool { return d == DropTooLarge }

// Reported は外れた理由を、流れが終わるときのコメントで伝えることを表す。外れていない・閉じた・指摘が無かった PR は
// 伝えない。
func (d FlowDrop) Reported() bool {
	return !d.IsNone() && d != DropClosed && d != DropClean
}

// FlowPR は流れが見る PR。
type FlowPR struct {
	RepositoryID   int64
	InstallationID int64
	FullName       string
	Number         int
	// HeadSHA は修正の run を始めたときの PR の先頭のコミット。
	HeadSHA string
	// Lines は変更行数(GitHub の additions + deletions)。Must と Optional は直近のレビューの指摘の数。
	Lines    int
	Must     int
	Optional int
	Drop     FlowDrop
	// PushedByRun は、run が出した PR ではなく、run が push した(直した)既存の PR であること。作者が許した bot(今は
	// Renovate)でもレビューしてよい印。
	PushedByRun bool
}

// ReviewFlow は、エージェントが出した PR を、CI の後に別のエージェントがレビューし、指摘を実装役が直す流れ。
// 次に何をするかは、この記録の値だけで決める。
//
// Run は今動いている run(段階が reviewing・fixing のとき)、LastRun は直前に終わった run。Implementer のゼロ値は、
// 実装のエージェントが 2 つ以上で決まらないこと。Reviewer のモデルと effort が空なら、エージェントの設定を使う。
// Since は waiting_ci に入った時刻(CI 待ちの時間切れを数える)。
type ReviewFlow struct {
	ID          ReviewFlowID
	WorkspaceID workspace.ID
	TaskID      task.ID
	Trigger     ID
	Requester   user.ID
	// Manual は人がレビューを頼んで始まった流れ(自動ではない)。
	Manual bool

	Implementer       agent.ID
	ImplementerModel  agent.Model
	ImplementerEffort agent.Effort
	Reviewer          agent.ID
	ReviewerModel     agent.Model
	ReviewerEffort    agent.Effort

	Phase   FlowPhase
	Round   int
	Run     ID
	LastRun ID
	Since   time.Time
	End     FlowEnd
	PRs     []FlowPR
}

// NewAutoFlow は実装の run impl が出した PR prs を、reviewer がレビューする自動の流れを waiting_ci の 1 回目で作る。
// PR が無い・impl が流れの中にある・reviewer が impl のエージェントと同じ・同じリポジトリの PR が 2 つある場合は
// ErrValidation(流れの中の run が出した PR では新しい流れを始めない)。
func NewAutoFlow(impl Run, reviewer agent.ID, prs []FlowPR, now time.Time) (ReviewFlow, error) {
	switch {
	case len(prs) == 0:
		return ReviewFlow{}, fmt.Errorf("%w: review flow needs a pull request", domain.ErrValidation)
	case impl.InFlow():
		return ReviewFlow{}, fmt.Errorf("%w: run is already in a review flow", domain.ErrValidation)
	case reviewer == impl.AgentID:
		return ReviewFlow{}, fmt.Errorf("%w: reviewer must differ from the implementer", domain.ErrValidation)
	}
	seen := map[int64]bool{}
	for _, p := range prs {
		if seen[p.RepositoryID] {
			return ReviewFlow{}, fmt.Errorf("%w: review flow takes one pull request per repository", domain.ErrValidation)
		}
		seen[p.RepositoryID] = true
	}
	return ReviewFlow{
		ID: NewReviewFlowID(), WorkspaceID: impl.WorkspaceID, TaskID: impl.TaskID, Trigger: impl.ID, Requester: impl.Requester,
		Implementer: impl.AgentID, ImplementerModel: impl.Model, ImplementerEffort: impl.Effort,
		Reviewer: reviewer, Phase: PhaseWaitingCI, Round: 1, Since: now, PRs: append([]FlowPR(nil), prs...),
	}, nil
}

// OpenedPR は人が頼んだレビューで見る PR と、それを出した run。
type OpenedPR struct {
	PR FlowPR
	By Run
}

// NewManualFlow は人が頼んだレビューの run review を、reviewing の 1 回目の流れとして作る。同じリポジトリの開いている PR が
// 2 つ以上なら、番号がいちばん大きいものだけを残し、ほかは one_per_repository で外す(1 つの run が checkout できる PR は、
// リポジトリごとに 1 つ)。直す役は、流れに残った PR を出した run だけで決める(外した PR を出した run は数えない): 同じ
// エージェントだけなら新しい run のモデルと effort を使い、2 つ以上のエージェントなら Implementer はゼロ値になる。PR が
// 無ければ ErrValidation。
func NewManualFlow(review Run, opened []OpenedPR, now time.Time) (ReviewFlow, error) {
	if len(opened) == 0 {
		return ReviewFlow{}, fmt.Errorf("%w: review flow needs a pull request", domain.ErrValidation)
	}
	prs := make([]FlowPR, 0, len(opened))
	for _, o := range opened {
		prs = append(prs, o.PR)
	}
	f := ReviewFlow{
		ID: NewReviewFlowID(), WorkspaceID: review.WorkspaceID, TaskID: review.TaskID, Trigger: review.ID, Requester: review.Requester,
		Manual:   true,
		Reviewer: review.AgentID, ReviewerModel: review.Model, ReviewerEffort: review.Effort,
		Phase: PhaseReviewing, Round: 1, Run: review.ID, Since: now, PRs: prs,
	}
	largest := map[int64]int{}
	for _, p := range f.PRs {
		if p.Drop.IsNone() && p.Number > largest[p.RepositoryID] {
			largest[p.RepositoryID] = p.Number
		}
	}
	for i, p := range f.PRs {
		if p.Drop.IsNone() && p.Number != largest[p.RepositoryID] {
			f.PRs[i].Drop = DropOnePerRepository
		}
	}
	var implementers []Run
	for i, o := range opened {
		if f.PRs[i].Drop.IsNone() {
			implementers = append(implementers, o.By)
		}
	}
	if newest, ok := newestOfOneAgent(implementers); ok {
		f.Implementer, f.ImplementerModel, f.ImplementerEffort = newest.AgentID, newest.Model, newest.Effort
	}
	return f, nil
}

// newestOfOneAgent は runs が 1 つのエージェントだけのとき、いちばん新しい run(ID は時刻順)を返す。
func newestOfOneAgent(runs []Run) (Run, bool) {
	if len(runs) == 0 {
		return Run{}, false
	}
	newest := runs[0]
	for _, r := range runs[1:] {
		if r.AgentID != newest.AgentID {
			return Run{}, false
		}
		if a, b := uuid.UUID(r.ID), uuid.UUID(newest.ID); bytes.Compare(a[:], b[:]) > 0 {
			newest = r
		}
	}
	return newest, true
}

// Open は流れに残っている(外れていない)PR を返す。リポジトリごとに 1 つまで。
func (f ReviewFlow) Open() []FlowPR {
	var out []FlowPR
	for _, p := range f.PRs {
		if p.Drop.IsNone() {
			out = append(out, p)
		}
	}
	return out
}

// DropPR は PR を why で流れから外す。外れていない PR だけが対象で、無ければ何もしない。
func (f ReviewFlow) DropPR(repo int64, number int, why FlowDrop) ReviewFlow {
	f.PRs = append([]FlowPR(nil), f.PRs...)
	for i, p := range f.PRs {
		if p.Drop.IsNone() && p.RepositoryID == repo && p.Number == number {
			f.PRs[i].Drop = why
		}
	}
	return f
}

// Tracks は PR を流れが見る PR(外したものを含む)に持つことを表す。
func (f ReviewFlow) Tracks(repo int64, number int) bool {
	for _, p := range f.PRs {
		if p.RepositoryID == repo && p.Number == number {
			return true
		}
	}
	return false
}

// WithLines は残っている PR の変更行数を lines にする。
func (f ReviewFlow) WithLines(repo int64, number, lines int) ReviewFlow {
	f.PRs = append([]FlowPR(nil), f.PRs...)
	for i, p := range f.PRs {
		if p.Drop.IsNone() && p.RepositoryID == repo && p.Number == number {
			f.PRs[i].Lines = lines
		}
	}
	return f
}

// TooLarge は変更行数 lines の PR を、上限 limit を超えるので外すことを表す。上限が効くのは自動の流れの 1 回目だけ。
func (f ReviewFlow) TooLarge(lines int, limit MaxReviewLines) bool {
	return !f.Manual && f.Round == 1 && limit.Exceeded(lines)
}

// DecideCI は、GitHub の CI の状態 ci と、PR がタスクに紐づいているか linked から、waiting_ci の PR の待ちを終えるか(true)と、
// 外すならその理由を決める。失敗なら ci_failed で外す。紐づいていて、通ったか、CI が見つからないまま CINoneAfter を過ぎたら、
// 外さずに終える。CIWaitLimit を過ぎても決まらなければ、紐づいていないなら not_linked、そうでなければ ci_timeout で外す。
func (f ReviewFlow) DecideCI(ci github.CIState, linked bool, now time.Time) (FlowDrop, bool) {
	outcome, done := CIWait{Since: f.Since}.Decide(ci, now)
	switch {
	case done && outcome.IsFailed():
		return DropCIFailed, true
	case done && linked && !outcome.IsTimedOut():
		return "", true
	case now.Sub(f.Since) < CIWaitLimit:
		return "", false
	case !linked:
		return DropNotLinked, true
	}
	return DropCITimeout, true
}

// Next は次に動かすエージェントと、その run のモード・モデル・effort を返す(モデルと effort の空は、エージェントの設定を
// 使うこと)。waiting_fix なら実装役が edit で直し、ほかの段階ではレビュー役が review で見る。
func (f ReviewFlow) Next() (agent.ID, Override) {
	if f.Phase.IsWaitingFix() {
		return f.Implementer, Override{Mode: ModeEdit, Model: f.ImplementerModel, Effort: f.ImplementerEffort}
	}
	return f.Reviewer, Override{Mode: ModeReview, Model: f.ReviewerModel, Effort: f.ReviewerEffort}
}

// ReviewerReplaced は、自動の流れのレビュー役が、ワークスペースの今のレビュー役 current でなくなったことを表す(修正を待つ間も、
// 直した後に見るエージェントが居なくなる)。人が頼んだ流れのレビュー役は人が選んだものなので、設定に左右されない。
func (f ReviewFlow) ReviewerReplaced(current agent.ID) bool {
	return !f.Manual && f.Reviewer != current
}

// CIReady は CI を待ち終えて waiting_review へ進める。残る PR が無ければ no_pull_request で終わる。waiting_ci 以外は
// 何もしない。
func (f ReviewFlow) CIReady() ReviewFlow {
	if !f.Phase.IsWaitingCI() {
		return f
	}
	if len(f.Open()) == 0 {
		return f.end(EndNoPullRequest)
	}
	f.Phase = PhaseWaitingReview
	return f
}

// Started は run を始めたことを記録する。waiting_review は reviewing に、waiting_fix は fixing に進み、heads(リポジトリの
// ID → 先頭のコミット)を残っている PR の HeadSHA にする。ほかの段階は ErrConflict。
func (f ReviewFlow) Started(run ID, heads map[int64]string) (ReviewFlow, error) {
	switch {
	case f.Phase.IsWaitingReview():
		f.Phase = PhaseReviewing
	case f.Phase.IsWaitingFix():
		f.Phase = PhaseFixing
		f.PRs = append([]FlowPR(nil), f.PRs...)
		for i, p := range f.PRs {
			if sha, ok := heads[p.RepositoryID]; ok && p.Drop.IsNone() {
				f.PRs[i].HeadSHA = sha
			}
		}
	default:
		return ReviewFlow{}, fmt.Errorf("%w: review flow is %s", domain.ErrConflict, f.Phase)
	}
	f.Run = run
	return f, nil
}

// Reviewed はレビューの結果 reviews から次を決める。reviewing 以外は ErrConflict。見るのは残っている PR のレビューだけで、
// 上から順に:
//  1. レビューが 1 件も無ければ no_review で終わる。1 件でもあれば、レビューの無い PR は not_reviewed で外し(見ていないものを
//     指摘なしとしない。件数は前のレビューのまま)、残りで次を決める
//  2. 「直すべき」の合計が 0 なら clean で終わる
//  3. Round が 2 なら findings_left で終わる
//  4. Implementer がゼロ値なら no_auto_fix で終わる
//  5. それ以外は waiting_fix に進み、「直すべき」が 0 の PR は clean で外す
func (f ReviewFlow) Reviewed(reviews []RunReview) (ReviewFlow, error) {
	if !f.Phase.IsReviewing() {
		return ReviewFlow{}, fmt.Errorf("%w: review flow is %s", domain.ErrConflict, f.Phase)
	}
	f.PRs = append([]FlowPR(nil), f.PRs...)
	anyReviewed, must := false, 0
	var missing []int
	for i, p := range f.PRs {
		if !p.Drop.IsNone() {
			continue
		}
		found, m, o := false, 0, 0
		for _, r := range reviews {
			if r.RepositoryID == p.RepositoryID && r.Number == p.Number {
				rm, ro := r.Counts()
				found, m, o = true, m+rm, o+ro
			}
		}
		if !found {
			missing = append(missing, i)
			continue
		}
		anyReviewed = true
		f.PRs[i].Must, f.PRs[i].Optional = m, o
		must += m
	}
	if !anyReviewed {
		return f.end(EndNoReview), nil
	}
	for _, i := range missing {
		f.PRs[i].Drop = DropNotReviewed
	}
	switch {
	case must == 0:
		return f.end(EndClean), nil
	case f.Round >= maxReviewRounds:
		return f.end(EndFindingsLeft), nil
	case f.Implementer == (agent.ID{}):
		return f.end(EndNoAutoFix), nil
	}
	for i, p := range f.PRs {
		if p.Drop.IsNone() && p.Must == 0 {
			f.PRs[i].Drop = DropClean
		}
	}
	f.Phase = PhaseWaitingFix
	f.LastRun, f.Run = f.Run, ID{}
	return f, nil
}

// Fixed は修正の run の結果を記録する。moved(リポジトリの ID → push で PR の先頭が動いたか)で動いた PR だけを残し、
// 動かなかった PR は not_fixed で外して、waiting_ci の 2 回目へ進む(now から CI を待つ)。1 つも動かなければ not_fixed で
// 終わる。fixing 以外は ErrConflict。
func (f ReviewFlow) Fixed(moved map[int64]bool, now time.Time) (ReviewFlow, error) {
	if !f.Phase.IsFixing() {
		return ReviewFlow{}, fmt.Errorf("%w: review flow is %s", domain.ErrConflict, f.Phase)
	}
	f.PRs = append([]FlowPR(nil), f.PRs...)
	anyMoved := false
	for i, p := range f.PRs {
		if !p.Drop.IsNone() {
			continue
		}
		if moved[p.RepositoryID] {
			anyMoved = true
		} else {
			f.PRs[i].Drop = DropNotFixed
		}
	}
	if !anyMoved {
		return f.end(EndNotFixed), nil
	}
	f.Phase = PhaseWaitingCI
	f.Round++
	f.Since = now
	f.LastRun, f.Run = f.Run, ID{}
	return f, nil
}

// NeedsHuman は、終わった流れが解決しないまま終わり、人に任せる(自動化の run が始めた流れなら、タスクを人に戻す)ことを
// 表す。直すべき指摘が残った・直されなかった・レビューが書かれなかった・直す役が決まらなかった・エージェントが居なくなった・
// 流れの中の run が完了以外で終わった・見る PR が伝える理由で外れた(CI の失敗など)のどれか。指摘が無かった・
// 人が止めた・人が新しいレビューを頼んだ・タスクが消えた・PR が閉じただけ・大きすぎて外れただけ(SkippedTooLarge)なら
// false。依頼者が書けなくなったときとタスクが移されたときも、Run.NeedsHuman と同じ理由で false。終わっていない流れも false。
func (f ReviewFlow) NeedsHuman() bool {
	if !f.Phase.IsEnded() {
		return false
	}
	switch {
	case f.End.IsFindingsLeft(), f.End.IsNotFixed(), f.End.IsNoReview(), f.End.IsNoAutoFix(), f.End.IsAgentGone(), f.End.IsRunEnded():
		return true
	case f.End.IsNoPullRequest():
		return slices.ContainsFunc(f.PRs, func(p FlowPR) bool { return p.Drop.Reported() }) && !f.SkippedTooLarge()
	}
	return false
}

// SkippedTooLarge は、見る PR が残らずに終わった流れで、伝える理由で外れた PR がすべて変更の行数の上限を超えたものであること
// (レビューせずに終わった)を表す。大きすぎて外すのは自動の流れの 1 回目だけ。自動化の run が始めた流れは、最後の CI 待ちが
// 通って完了した run からしか始まらない(Run.NeedsHuman)ので、そのときの CI は通っている。
func (f ReviewFlow) SkippedTooLarge() bool {
	if !f.Phase.IsEnded() || !f.End.IsNoPullRequest() {
		return false
	}
	tooLarge := false
	for _, p := range f.PRs {
		switch {
		case p.Drop.IsTooLarge():
			tooLarge = true
		case p.Drop.Reported():
			return false
		}
	}
	return tooLarge
}

// NewRun は流れの次の run を、タスク t のエージェント a で待機の状態で作る(依頼者は流れの依頼者、モードなどは o)。流れを
// 始めた run trigger が自動化の run なら、自動化の印を引き継ぐ(質問の道具を渡さず、1 手ごとに設定を確かめ、人に戻す)。
// プロジェクトも trigger のものにする(見回りが確かめた後にタスクが移されても、立った run が Run.LeftProject で止まるように)。
func (f ReviewFlow) NewRun(t task.Task, a agent.Agent, trigger Run, limit TokenLimit, o Override) Run {
	r := New(t, a, f.Requester, limit, o)
	r.Flow = f.ID
	r.ProjectID = trigger.ProjectID
	r.Automated = trigger.IsAutomated()
	return r
}

// Stop は流れを why で終える。終わっていれば ErrConflict。
func (f ReviewFlow) Stop(why FlowEnd) (ReviewFlow, error) {
	if f.Phase.IsEnded() {
		return ReviewFlow{}, fmt.Errorf("%w: review flow already ended", domain.ErrConflict)
	}
	return f.end(why), nil
}

// CancelByUser は人が、run を立てる前の待ち(waiting_ci・waiting_review・waiting_fix)にある流れをやめることを
// canceled_by_user で終える。待っていない流れ(run が動いている・終わっている)は ErrConflict。
func (f ReviewFlow) CancelByUser() (ReviewFlow, error) {
	if !f.Phase.IsWaiting() {
		return ReviewFlow{}, fmt.Errorf("%w: review flow is %s", domain.ErrConflict, f.Phase)
	}
	return f.end(EndCanceledByUser), nil
}

// URL は PR の GitHub の URL。名前は、Markdown やメンションとして効かないように URL の書き方にする。
func (p FlowPR) URL() string {
	owner, name, _ := strings.Cut(p.FullName, "/")
	return fmt.Sprintf("https://github.com/%s/%s/pull/%d", url.PathEscape(owner), url.PathEscape(name), p.Number)
}

// end は流れを why で終える。今の run があれば LastRun に移す。
func (f ReviewFlow) end(why FlowEnd) ReviewFlow {
	f.Phase = PhaseEnded
	f.End = why
	if f.Run != (ID{}) {
		f.LastRun, f.Run = f.Run, ID{}
	}
	return f
}
