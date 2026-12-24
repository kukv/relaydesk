package appgithub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// PollEvent はポーリングの観測を受信の箱に書くときのイベント名(Webhook のイベントではない)。本文は PollPayload の JSON。
const PollEvent = "poll"

// PollPayload はポーリングで観測した 1 つのプルリクエストと、そのレビュー・head の SHA の CI。Announce は、まだ保存の
// 無いプルリクエストだったときに変化を出すか(Poller が決める。保存済みのプルリクエストでは使わない)。
type PollPayload struct {
	Observation github.PullRequestObservation
	Reviews     []github.ReviewObservation
	Checks      []github.CheckObservation
	Announce    bool
}

// pollPayloadJSON は PollPayload の保存形式。ドメインの型の Go のフィールド名に、保存した行を依存させない。
type pollPayloadJSON struct {
	Observation struct {
		Repository     int64     `json:"repository"`
		RepositoryName string    `json:"repository_name"`
		Number         int       `json:"number"`
		Title          string    `json:"title"`
		Body           string    `json:"body"`
		HeadRef        string    `json:"head_ref"`
		HeadSHA        string    `json:"head_sha"`
		URL            string    `json:"url"`
		State          string    `json:"state"`
		Draft          bool      `json:"draft"`
		AuthorID       int64     `json:"author_id"`
		AuthorLogin    string    `json:"author_login"`
		AuthorBot      bool      `json:"author_bot"`
		CreatedAt      time.Time `json:"created_at"`
		UpdatedAt      time.Time `json:"updated_at"`
	} `json:"observation"`
	Reviews  []pollReviewJSON `json:"reviews"`
	Checks   []pollCheckJSON  `json:"checks"`
	Announce bool             `json:"announce"`
}

type pollReviewJSON struct {
	Reviewer    int64     `json:"reviewer"`
	ReviewID    int64     `json:"review_id"`
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submitted_at"`
}

type pollCheckJSON struct {
	Repository int64     `json:"repository"`
	SHA        string    `json:"sha"`
	Key        string    `json:"key"`
	State      string    `json:"state"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// MarshalJSON は PollPayload を保存形式(小文字の snake_case)にする。
func (p PollPayload) MarshalJSON() ([]byte, error) {
	var j pollPayloadJSON
	o := p.Observation
	j.Observation.Repository, j.Observation.RepositoryName, j.Observation.Number = int64(o.Repository), o.RepositoryName, o.Number
	j.Observation.Title, j.Observation.Body = o.Title, o.Body
	j.Observation.HeadRef, j.Observation.HeadSHA, j.Observation.URL = o.HeadRef, o.HeadSHA, o.URL
	j.Observation.State, j.Observation.Draft, j.Observation.UpdatedAt = string(o.State), o.Draft, o.UpdatedAt
	j.Observation.AuthorID, j.Observation.AuthorLogin, j.Observation.AuthorBot = o.Author.ID, o.Author.Login, o.Author.Bot
	j.Observation.CreatedAt, j.Announce = o.CreatedAt, p.Announce
	for _, r := range p.Reviews {
		j.Reviews = append(j.Reviews, pollReviewJSON{r.Reviewer, r.ReviewID, string(r.State), r.SubmittedAt})
	}
	for _, c := range p.Checks {
		j.Checks = append(j.Checks, pollCheckJSON{int64(c.Repository), c.SHA, c.Key, string(c.State), c.UpdatedAt})
	}
	return json.Marshal(j)
}

// UnmarshalJSON は保存形式を読む。レビューと CI の状態が未知なら失敗する(decode が errCorruptPayload にする)。
func (p *PollPayload) UnmarshalJSON(raw []byte) error {
	var j pollPayloadJSON
	if err := json.Unmarshal(raw, &j); err != nil {
		return err
	}
	o := j.Observation
	state, err := github.ParsePRState(o.State)
	if err != nil {
		return err
	}
	out := PollPayload{Observation: github.PullRequestObservation{
		Repository: github.RepositoryID(o.Repository), RepositoryName: o.RepositoryName, Number: o.Number, Title: o.Title, Body: o.Body, HeadRef: o.HeadRef,
		HeadSHA: o.HeadSHA, URL: o.URL, State: state, Draft: o.Draft, Author: github.Author{ID: o.AuthorID, Login: o.AuthorLogin, Bot: o.AuthorBot},
		CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt,
	}, Announce: j.Announce}
	for _, r := range j.Reviews {
		st, err := github.ParseReviewState(r.State)
		if err != nil {
			return err
		}
		out.Reviews = append(out.Reviews, github.ReviewObservation{Reviewer: r.Reviewer, ReviewID: r.ReviewID, State: st, SubmittedAt: r.SubmittedAt})
	}
	for _, c := range j.Checks {
		st, err := github.ParseCheckState(c.State)
		if err != nil {
			return err
		}
		out.Checks = append(out.Checks, github.CheckObservation{
			Repository: github.RepositoryID(c.Repository), SHA: c.SHA, Key: c.Key, State: st, UpdatedAt: c.UpdatedAt,
		})
	}
	*p = out
	return nil
}

// TaskLinker はプルリクエストの取り込みと手動の紐づけが使うタスクの操作(apptask.Service が満たす)。どれも
// 呼び出し元のトランザクションの中で呼ぶ。
type TaskLinker interface {
	TaskLocker
	// FindForPullRequest は自動化のスコープで、ワークスペース ws のプロジェクトの今のキーで key のタスクを探す(旧 ID は
	// 見ない)。無ければ (_, false, nil)。
	FindForPullRequest(ctx context.Context, ws workspace.ID, key task.Key) (LinkedTask, bool, error)
	// RecordPullRequestLink は紐づけ(linked が false なら外し)の履歴を足し、TaskChanged を出す。タスクの行を
	// FOR SHARE で押さえ、無ければ ErrNotFound。
	RecordPullRequestLink(ctx context.Context, ps access.ProjectScope, by activity.Actor, id task.ID, ref activity.PullRequestRef, linked bool) error
	// RecordPullRequestOccurrence はタスクを FOR SHARE で読み、紐づいたプルリクエストの今の数を写しに入れた出来事を
	// 送信箱に書く。タスクが無ければ何もしない。
	RecordPullRequestOccurrence(ctx context.Context, ws workspace.ID, pid project.ID, id task.ID, kind occurrence.Kind, review occurrence.Review) error
}

// WorkspaceLocker はワークスペースの行を FOR SHARE で押さえる(ワークスペースの Repository が満たす)。無ければ
// ErrNotFound。
type WorkspaceLocker interface {
	LockWorkspaceShared(ctx context.Context, ws workspace.ID) error
}

// ---- 配信の本文

// repositoryRef は配信の repository。FullName は owner/repo(プルリクエストの行に持たせる)。
type repositoryRef struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
}

// pullRequestJSON は配信の pull_request。pull_request_review の配信のものは merged を持たないので、マージは
// merged_at で判定する。User は作者(無ければゼロ値で、作者は分からない)。
type pullRequestJSON struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	Body      *string    `json:"body"`
	State     string     `json:"state"`
	Draft     bool       `json:"draft"`
	MergedAt  *time.Time `json:"merged_at"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	HTMLURL   string     `json:"html_url"`
	User      userJSON   `json:"user"`
	Head      struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
}

// userJSON は配信の user。Type が Bot ならボット。
type userJSON struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (u userJSON) author() github.Author {
	return github.Author{ID: u.ID, Login: u.Login, Bot: u.Type == "Bot"}
}

func (p *pullRequestJSON) observation(repo repositoryRef) (github.PullRequestObservation, error) {
	if p == nil || p.Number <= 0 || repo.ID <= 0 {
		return github.PullRequestObservation{}, fmt.Errorf("%w: pull request without number or repository", errCorruptPayload)
	}
	state := github.PRStateOpen
	switch {
	case p.MergedAt != nil:
		state = github.PRStateMerged
	case p.State == "closed":
		state = github.PRStateClosed
	case p.State != "open":
		return github.PullRequestObservation{}, fmt.Errorf("%w: unknown pull request state %q", errCorruptPayload, p.State)
	}
	o := github.PullRequestObservation{
		Repository: github.RepositoryID(repo.ID), RepositoryName: repo.FullName, Number: p.Number, Title: p.Title,
		HeadRef: p.Head.Ref, HeadSHA: p.Head.SHA, URL: p.HTMLURL, State: state, Draft: p.Draft, Author: p.User.author(),
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
	if p.Body != nil {
		o.Body = *p.Body
	}
	return o, nil
}

type pullRequestEvent struct {
	Action      string           `json:"action"`
	PullRequest *pullRequestJSON `json:"pull_request"`
	Repository  repositoryRef    `json:"repository"`
}

type reviewEvent struct {
	Review struct {
		ID          int64      `json:"id"`
		State       string     `json:"state"`
		SubmittedAt *time.Time `json:"submitted_at"`
		User        *struct {
			ID int64 `json:"id"`
		} `json:"user"`
	} `json:"review"`
	PullRequest *pullRequestJSON `json:"pull_request"`
	Repository  repositoryRef    `json:"repository"`
}

type checkSuiteEvent struct {
	CheckSuite struct {
		ID         int64     `json:"id"`
		HeadSHA    string    `json:"head_sha"`
		Status     *string   `json:"status"`
		Conclusion *string   `json:"conclusion"`
		UpdatedAt  time.Time `json:"updated_at"`
	} `json:"check_suite"`
	Repository repositoryRef `json:"repository"`
}

type statusEvent struct {
	SHA        string        `json:"sha"`
	State      string        `json:"state"`
	Context    string        `json:"context"`
	UpdatedAt  time.Time     `json:"updated_at"`
	Repository repositoryRef `json:"repository"`
}

// decode は配信の本文を読む。読めなければ errCorruptPayload(本文はエラーに入れない)。
func decode(raw []byte, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%w: %v", errCorruptPayload, err)
	}
	return nil
}

// pullRequest は pull_request の配信を取り込む。初めて見たプルリクエストの変化は opened・ready_for_review・closed
// のときだけ出す。opened・ready_for_review は、保存済みでまだ作成を知らせていないプルリクエストにも作成の変化を出す。
func (i *Ingestor) pullRequest(ctx context.Context, ws workspace.ID, raw []byte, author authorCheck) error {
	var p pullRequestEvent
	if err := decode(raw, &p); err != nil {
		return err
	}
	o, err := p.PullRequest.observation(p.Repository)
	if err != nil {
		return err
	}
	return i.observe(ctx, ws, prInput{
		pr: o, announce: github.AnnouncesFirstSight("pull_request", p.Action), opening: github.AnnouncesOpened("pull_request", p.Action),
		linkOpens: github.OpensOnLink("pull_request", p.Action), webhook: true, author: author,
	})
}

// review は pull_request_review の配信を取り込む。提出前・投稿者の無い・未知の状態のレビューは人の結果に入れず、
// プルリクエストの観測だけを当てる。
func (i *Ingestor) review(ctx context.Context, ws workspace.ID, raw []byte, author authorCheck) error {
	var p reviewEvent
	if err := decode(raw, &p); err != nil {
		return err
	}
	o, err := p.PullRequest.observation(p.Repository)
	if err != nil {
		return err
	}
	in := prInput{pr: o, webhook: true, author: author}
	r := p.Review
	state, err := github.ParseReviewState(strings.ToLower(r.State))
	// dismissed は元のレビューと同じ ID で置き換えるので、提出の時刻が無くてもよい。
	if err == nil && r.User != nil && r.ID > 0 && (r.SubmittedAt != nil || state.IsDismissed()) {
		ro := github.ReviewObservation{Reviewer: r.User.ID, ReviewID: r.ID, State: state}
		if r.SubmittedAt != nil {
			ro.SubmittedAt = *r.SubmittedAt
		}
		in.reviews = []github.ReviewObservation{ro}
	}
	return i.observe(ctx, ws, in)
}

// poll はポーリングの観測を取り込む。初めて見たプルリクエストは、Poller が Announce を立てたときだけ変化を出し、
// それ以外は保存と紐づけだけをする。
func (i *Ingestor) poll(ctx context.Context, ws workspace.ID, raw []byte, author authorCheck) error {
	var p PollPayload
	if err := decode(raw, &p); err != nil {
		return err
	}
	if p.Observation.Repository <= 0 || p.Observation.Number <= 0 {
		return fmt.Errorf("%w: poll without repository or number", errCorruptPayload)
	}
	if _, err := github.ParsePRState(string(p.Observation.State)); err != nil {
		return fmt.Errorf("%w: %v", errCorruptPayload, err)
	}
	return i.observe(ctx, ws, prInput{pr: p.Observation, announce: p.Announce, reviews: p.Reviews, checks: p.Checks, author: author})
}

// checkSuite は check_suite の配信を CI の行にする。
func (i *Ingestor) checkSuite(ctx context.Context, ws workspace.ID, raw []byte) error {
	var p checkSuiteEvent
	if err := decode(raw, &p); err != nil {
		return err
	}
	s := p.CheckSuite
	if p.Repository.ID <= 0 || s.ID <= 0 || s.HeadSHA == "" {
		return fmt.Errorf("%w: check suite without repository, id or head sha", errCorruptPayload)
	}
	var status, conclusion string
	if s.Status != nil {
		status = *s.Status
	}
	if s.Conclusion != nil {
		conclusion = *s.Conclusion
	}
	return i.check(ctx, ws, github.CheckObservation{
		Repository: github.RepositoryID(p.Repository.ID), SHA: s.HeadSHA, Key: fmt.Sprintf("check_suite:%d", s.ID),
		State: github.SuiteCheckState(status, conclusion), UpdatedAt: s.UpdatedAt,
	})
}

// status は status の配信を CI の行にする。
func (i *Ingestor) status(ctx context.Context, ws workspace.ID, raw []byte) error {
	var p statusEvent
	if err := decode(raw, &p); err != nil {
		return err
	}
	if p.Repository.ID <= 0 || p.SHA == "" || p.Context == "" {
		return fmt.Errorf("%w: status without repository, sha or context", errCorruptPayload)
	}
	return i.check(ctx, ws, github.CheckObservation{
		Repository: github.RepositoryID(p.Repository.ID), SHA: p.SHA, Key: "status:" + p.Context,
		State: github.StatusCheckState(p.State), UpdatedAt: p.UpdatedAt,
	})
}

// ---- 取り込み

// prInput は 1 配信で観測したプルリクエストと、そのレビュー・CI。announce は初めて見たときに変化を出すか。opening は
// 保存済みのプルリクエストにも、まだ知らせていない作成の変化を出すか(Webhook の opened・ready_for_review)。linkOpens は
// この配信で新しく紐づいたタスクに作成の変化を出すか(Webhook の edited)。webhook は Webhook の配信(pull_request・
// pull_request_review)か(ポーリングでは false。コメントを新しく作るかの判定に使う)。author は作者を確かめた結果。
type prInput struct {
	pr        github.PullRequestObservation
	announce  bool
	opening   bool
	linkOpens bool
	webhook   bool
	reviews   []github.ReviewObservation
	checks    []github.CheckObservation
	author    authorCheck
}

// authorCheck は、プルリクエストの作者がリポジトリに書き込めるかを GitHub で確かめた結果。checked が偽なら、まだ確かめて
// いない。
type authorCheck struct {
	checked, canWrite bool
}

// authorRound は 1 回の Drain の中での作者の確認の様子。timedOut は、確認が 1 度期限を過ぎたこと。
type authorRound struct {
	timedOut bool
}

// errAuthorUnchecked は、リポジトリ repository(owner/repo)のプルリクエストを非公開のプロジェクトのタスクに紐づけてよいかを
// 決めるのに、作者 author が書き込めるかをまだ確かめていないこと。GitHub の API はトランザクションの中で呼べないので、
// observe は何かを書く前にこれを返し、ingest が確かめてから処理し直す。
type errAuthorUnchecked struct {
	repository string
	author     github.Author
}

func (errAuthorUnchecked) Error() string { return "pull request author is not checked yet" }

// linkTarget は紐づいた(または紐づける)タスク。Kind はこの配信の後の種類。fresh はこの配信で紐づけるもの。
// kindChanged は、既存の紐づけの種類をこの配信で Kind に変えるもの。
type linkTarget struct {
	LinkedTask
	fresh       bool
	kindChanged bool
}

// observe はプルリクエストの観測を 1 配信分取り込む。配信のワークスペース ws の行だけを読み書きする。URL が
// GitHub の PR の URL の形でなければ errCorruptPayload。ロック順は、
// ワークスペース(FOR SHARE)→ プルリクエストの行(FOR UPDATE)→ 紐づいたタスク(FOR SHARE、ID 昇順)。
//
//  0. キーで見つかった ws のタスクから、この PR を紐づけてはいけない非公開のプロジェクトのものを除く(linkable。以下、無い
//     キーと同じに扱う)。作者を確かめる必要があり、まだなら、何も書かずに errAuthorUnchecked を返す
//  1. 保存していないプルリクエストは、タイトル・本文・ブランチ名のキーで ws のタスクが 1 つも見つからず、自動化の入口
//     (github.AcceptsUnkeyed。作者が Renovate で、リポジトリの自動修正がオン)にも当てはまらなければ何も書かない。入口で
//     保存した PR は、タスクに紐づくまで紐づけ・出来事・合図・コメントの依頼を出さない
//  2. 観測・レビューを当て、変わっていれば保存する(初めて見たプルリクエストは announce が false なら変化を出さない。
//     opening なら、まだ知らせていない作成の変化を出す)
//  3. キー(古い観測なら保存したタイトル・ブランチ名のキー)で見つかった ws のタスクに、判定した種類(閉じる/参照)で
//     紐づける(手で外した印があるものは除く。自動では外さない。紐づくタスクは合わせて github.MaxLinkedTasks 件まで)。
//     古い観測でなければ、自動の既存の紐づけのうちキーが見つかったものの種類を判定に合わせる(手の紐づけは変えない)
//  4. 紐づいたタスク(3 で足したものを含む)のうち種類が閉じるものごとに ID 昇順で、変化の出来事を書く。linkOpens なら、
//     3 で閉じるとして足したタスクと参照から閉じるに変えたタスクに作成の出来事も書き(レビューを求められる状態の
//     ときだけ。変化に作成があれば重ねない)、作成を知らせた印を保存する
//  5. 表示が変わったら、紐づいたタスクに TaskChanged を出す(紐づけの種類が変わったタスクにも出す)
//  6. 紐づけが増えたか種類が変わったとき、PR にコメントがあるか、Webhook の配信で PR が開いて(ドラフトを含む)いれば、
//     コメントの書き直しの依頼を積む(ポーリングだけではコメントを新しく作らない)
//
// CI を保存して head の CI の結果が変わったら、自動修正の依頼を積むかを判定する(requestFix。紐づけの有無を問わない)。
func (i *Ingestor) observe(ctx context.Context, ws workspace.ID, in prInput) error {
	fullName, _, err := github.ParsePullRequestURL(i.webURL, in.pr.URL)
	if err != nil {
		// 画面がリンクにする値なので、GitHub の PR の URL の形でなければ取り込まない(javascript: などを通さない)。
		return fmt.Errorf("%w: pull request url is not a github pull request url", errCorruptPayload)
	}
	if err := i.locks.LockWorkspaceShared(ctx, ws); err != nil {
		return err
	}
	cur, err := i.repo.FindPullRequestForUpdate(ctx, ws, in.pr.Repository, in.pr.Number)
	stored := err == nil
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	stale := stored && cur.IsNewerThan(in.pr)
	refs := github.ClassifyKeys(in.pr.Title, in.pr.HeadRef, in.pr.Body)
	if stale {
		// 古い観測の値では紐づけない。保存した今のタイトルとブランチ名で探す(本文は保存しないので使わない)。
		refs = github.ClassifyKeys(cur.Title, cur.HeadRef, "")
	}
	found, err := i.findTasks(ctx, ws, refs)
	if err != nil {
		return err
	}
	var linked []LinkedTask
	if stored {
		if linked, err = i.repo.LinkedTaskIDs(ctx, cur.ID); err != nil {
			return err
		}
	}
	unchecked := errAuthorUnchecked{repository: fullName, author: in.pr.Author}
	if stored && !in.pr.Author.IsKnown() {
		unchecked.author = cur.Author
	}
	// 古い観測では、既存の紐づけの種類を変えない(本文の無い保存の値では判定が欠けるため)。
	if found, err = i.linkable(ctx, ws, in, cur.ID, found, linked, !stale, unchecked); err != nil {
		return err
	}
	if !stored && len(found) == 0 {
		if !github.IsAutomationAuthor(in.pr.Author) {
			return nil
		}
		_, enabled, err := i.autofixFor(ctx, ws, in.pr.Repository)
		if err != nil || !github.AcceptsUnkeyed(in.pr.Author, enabled) {
			return err
		}
	}

	var next github.PullRequest
	var changes []github.Change
	displayed := true
	if stored {
		next, changes, displayed = cur.Observe(in.pr)
	} else {
		next, changes = github.NewPullRequest(ws, in.pr, in.announce)
	}
	if in.opening {
		// 観測が古くても、保存した今の状態で判定する(先に後の配信が保存していても、作成を一度は知らせる)。
		var oc []github.Change
		next, oc = next.AnnounceOpened()
		changes = append(changes, oc...)
	}
	latest := map[int64]github.ReviewObservation{}
	if stored {
		if latest, err = i.repo.Reviews(ctx, next.ID); err != nil {
			return err
		}
	}
	reviewed := false
	for _, r := range in.reviews {
		var changed bool
		latest, changed = github.MergeReview(latest, r)
		reviewed = reviewed || changed
	}
	if reviewed {
		before := next.Review
		var rc []github.Change
		next, rc = next.WithReview(github.Decide(latest))
		changes = append(changes, rc...)
		displayed = displayed || next.Review != before
	}
	if !stored && !in.announce {
		// 基準線: 初めて見たプルリクエストは、レビューの結果も含めて変化を出さない。
		changes = nil
	}

	if !stored || next != cur {
		if err := i.repo.SavePullRequest(ctx, next); err != nil {
			if !stored && errors.Is(err, domain.ErrConflict) {
				// 手動の紐づけが同じプルリクエストを先に保存した。配信を試し直せば、その行を読んで続ける。
				return fmt.Errorf("pull request was saved concurrently, retry: %w", err)
			}
			return err
		}
	}
	if reviewed {
		if err := i.repo.SaveReviews(ctx, next.ID, latest); err != nil {
			return err
		}
	}
	if len(in.checks) > 0 {
		before, after, saved, err := i.saveChecks(ctx, ws, next.Repository, next.HeadSHA, in.checks)
		if err != nil {
			return err
		}
		if before != after {
			displayed = true
			if err := i.requestFix(ctx, ws, next, before, after, saved); err != nil {
				return err
			}
		}
	}

	targets := linkTargets(linked, found, !stale)
	ref := activity.PullRequestRef{Repository: next.RepositoryName, Number: next.Number, URL: next.URL}
	saved := next
	opened := slices.ContainsFunc(changes, func(c github.Change) bool { return c.Kind.IsOpened() })
	// grew は紐づくタスクが増えたこと、relinked は種類が変わったことも含めて紐づけが変わったこと。
	grew, relinked := false, false
	for _, t := range targets {
		own := changes
		if t.fresh {
			added, err := i.link(ctx, ws, t.LinkedTask, next.ID, ref)
			if err != nil {
				return err
			}
			if !added {
				continue
			}
			grew, relinked = true, true
		}
		if t.kindChanged {
			if err := i.repo.SetLinkKind(ctx, ws, t.Task, next.ID, t.Kind); err != nil {
				return err
			}
			relinked = true
		}
		if t.Kind.IsRefs() {
			// 参照の紐づけには、PR の変化の出来事を出さない。
			own = nil
		} else if (t.fresh || t.kindChanged) && in.linkOpens && !opened {
			var oc []github.Change
			next, oc = next.OpenedForLink()
			own = append(slices.Clip(changes), oc...)
		}
		for _, c := range own {
			kind, review := occurrenceOf(c.Kind)
			if err := i.tasks.RecordPullRequestOccurrence(ctx, ws, t.Project, t.Task, kind, review); err != nil {
				return err
			}
		}
		// この配信で紐づけたタスクには、RecordPullRequestLink が合図を出している。
		if (displayed || t.kindChanged) && !t.fresh {
			i.events.Publish(ctx, app.TaskChanged{WorkspaceID: ws, ProjectID: t.Project, TaskID: t.Task})
		}
	}
	// コメントを新しく書くのは、紐づくタスクが増えたときだけ。種類が変わるだけなら、あるコメントを書き直す。
	if (grew && in.webhook && next.State.IsOpen()) || (relinked && next.CommentID != 0) {
		if err := i.repo.RequestComment(ctx, ws, next.ID, i.now()); err != nil {
			return err
		}
	}
	if next != saved {
		return i.repo.SavePullRequest(ctx, next)
	}
	return nil
}

// saveChecks はワークスペース ws の CI の観測を保存し、保存の前と後の sha の CI の結果と、保存した後の sha の CI の行を返す。
func (i *Ingestor) saveChecks(ctx context.Context, ws workspace.ID, repo github.RepositoryID, sha string, checks []github.CheckObservation) (before, after github.CIState, saved []github.CheckObservation, err error) {
	prev, err := i.repo.ChecksFor(ctx, ws, repo, sha)
	if err != nil {
		return "", "", nil, err
	}
	for _, c := range checks {
		if err := i.repo.SaveCheck(ctx, ws, c); err != nil {
			return "", "", nil, err
		}
	}
	saved, err = i.repo.ChecksFor(ctx, ws, repo, sha)
	if err != nil {
		return "", "", nil, err
	}
	return github.AggregateCI(prev), github.AggregateCI(saved), saved, nil
}

// autofixFor はワークスペース ws でリポジトリ repo の自動修正がオンなら、その設定と true を返す。オンの設定が無ければ
// (ErrNotFound)false。
func (i *Ingestor) autofixFor(ctx context.Context, ws workspace.ID, repo github.RepositoryID) (project.AutofixSettings, bool, error) {
	return autofixFor(ctx, i.autofix, ws, repo)
}

func autofixFor(ctx context.Context, targets AutofixTargets, ws workspace.ID, repo github.RepositoryID) (project.AutofixSettings, bool, error) {
	s, err := targets.AutofixSettingsFor(ctx, ws, int64(repo))
	if errors.Is(err, domain.ErrNotFound) {
		return project.AutofixSettings{}, false, nil
	}
	if err != nil {
		return project.AutofixSettings{}, false, err
	}
	return s, true, nil
}

// requestFix は保存したプルリクエスト p の head の CI の結果が before から after に変わったとき、p が自動修正の依頼の
// 対象で(github.RequestsAutofix。保存した作者で判定する。キーで紐づいた PR も同じ)、github.ShouldRequestFix が積むと
// 判定すれば、自動修正の依頼を積む。作者が対象になりえなければ設定を読まない。落ちた時刻は、保存した後の head の
// CI の行 saved のうち失敗したものの GitHub の時刻の最大。同じ SHA の依頼があれば何もしない。
func (i *Ingestor) requestFix(ctx context.Context, ws workspace.ID, p github.PullRequest, before, after github.CIState, saved []github.CheckObservation) error {
	if !github.IsAutomationAuthor(p.Author) {
		return nil
	}
	settings, enabled, err := i.autofixFor(ctx, ws, p.Repository)
	if err != nil || !github.RequestsAutofix(p.Author, enabled) {
		return err
	}
	failedAt := github.LatestFailureAt(saved)
	if !github.ShouldRequestFix(before, after, failedAt, settings.EnabledAt) {
		return nil
	}
	return i.repo.EnqueueAutomation(ctx, github.NewAutomationRequest(ws, github.AutomationRenovateCIFix, p.ID, p.HeadSHA, failedAt, i.now()))
}

// findTasks はキー refs で、ワークスペース ws のタスクを探し、Kind に判定の種類を入れる(同じタスクは 1 つにし、
// どれかのキーが閉じるなら閉じる)。
func (i *Ingestor) findTasks(ctx context.Context, ws workspace.ID, refs []github.KeyRef) ([]LinkedTask, error) {
	var out []LinkedTask
	for _, r := range refs {
		l, ok, err := i.tasks.FindForPullRequest(ctx, ws, r.Key)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if j := slices.IndexFunc(out, func(x LinkedTask) bool { return x.Task == l.Task }); j >= 0 {
			if !r.Kind.IsRefs() {
				out[j].Kind = github.LinkCloses
			}
			continue
		}
		l.Kind = r.Kind
		out = append(out, l)
	}
	return out, nil
}

// linkable はキーで見つかったタスク found から、紐づけてよいものを返す。プロジェクトが作者を問わずに受けるリポジトリの PR
// (KeyLinkPolicy)ならそのまま残し、そうでなければ作者が書き込めるときだけ残す。作者を確かめても紐づけが変わらないタスク
// (もう紐づいていて種類も変わらない・手で外した印がある)は、確かめずに除く(もう紐づいたものは linked にあるので、除いても
// 外れない)。確かめる必要があって、まだなら unchecked を返す。作者の ID かログイン名の分からない PR は確かめず、書き込めない
// とみなす。
// linked は保存済みの PR cur にもう紐づいたタスク、retype は既存の紐づけの種類を変える配信か。
func (i *Ingestor) linkable(ctx context.Context, ws workspace.ID, in prInput, cur github.PullRequestID, found, linked []LinkedTask, retype bool, unchecked errAuthorUnchecked) ([]LinkedTask, error) {
	out := make([]LinkedTask, 0, len(found))
	for _, t := range found {
		open, err := i.keyLinks.LinksByKeyFrom(ctx, ws, t.Project, in.pr.Repository)
		if err != nil {
			return nil, err
		}
		if open {
			out = append(out, t)
			continue
		}
		if j := slices.IndexFunc(linked, func(x LinkedTask) bool { return x.Task == t.Task }); j >= 0 {
			if !retype || linked[j].Manual || linked[j].Kind == t.Kind {
				continue
			}
		} else {
			unlinked, err := i.repo.IsUnlinked(ctx, t.Task, cur)
			if err != nil {
				return nil, err
			}
			if unlinked {
				continue
			}
		}
		if !in.author.checked && unchecked.author.CanLookUp() {
			return nil, unchecked
		}
		if in.author.canWrite {
			out = append(out, t)
		}
	}
	return out, nil
}

// checkAuthor は配信 d のプルリクエストの作者が、リポジトリに書き込めるか(write・maintain・admin)を GitHub で確かめる。
// トランザクションの外で呼び、authorCheckTimeout で打ち切る。一時的な失敗(期限切れを含む)はエラーを返し、配信の試し直しに
// 任せる。最後の試行でも一時的に失敗したときと、試し直しても変わらない失敗(権限の不足・インストールが無いなど)では、記録して
// 書き込めないとみなす。配信ごと諦めると、同じ PR の公開のタスクへの変化まで失われ、非公開のキーがあることも外から分かる
// ため。止める合図で失敗したときは、最後の試行でもエラーを返す(次の回に残す)。round で 1 度期限を過ぎていれば、GitHub を
// 呼ばずに一時的な失敗とする(期限切れが並んで、後ろの配信を待たせないように)。
func (i *Ingestor) checkAuthor(ctx context.Context, d Delivery, u errAuthorUnchecked, round *authorRound) (authorCheck, error) {
	api, _, err := i.apps.APIForRegistration(ctx, d.Registration)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return authorCheck{}, err
	}
	var installation int64
	if err == nil {
		installation, err = installationByOwner(ctx, i.repo, d.Registration, u.repository)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return authorCheck{}, err
		}
	}
	var c github.Collaborator
	switch {
	case err != nil:
	case round.timedOut:
		err = fmt.Errorf("%w: skipped after a timeout", ErrTransient)
	default:
		tctx, cancel := context.WithTimeout(ctx, authorCheckTimeout)
		c, err = api.Collaborator(tctx, installation, u.repository, u.author.Login)
		round.timedOut = err != nil && tctx.Err() != nil
		cancel()
	}
	transient := round.timedOut || errors.Is(err, ErrTransient)
	switch {
	case err == nil:
		return authorCheck{checked: true, canWrite: u.author.CanWrite(c)}, nil
	case ctx.Err() != nil, transient && !d.isLastAttempt():
		return authorCheck{}, fmt.Errorf("check pull request author: %w", err)
	}
	slog.WarnContext(ctx, "cannot check pull request author, private projects are not linked", "delivery", d.ID, "repository", u.repository, "error", err)
	return authorCheck{checked: true}, nil
}

// linkTargets は、すでに紐づいたタスク linked と、キーで見つかったタスク found のうちまだ紐づいていないもの(fresh)を、
// タスクの ID 昇順に返す。fresh は、合わせて github.MaxLinkedTasks 件になるまで found の順に取る。retype なら、
// 自動の既存の紐づけのうち found にあって種類が違うものを、found の種類に変える(kindChanged)。
func linkTargets(linked, found []LinkedTask, retype bool) []linkTarget {
	out := make([]linkTarget, 0, len(linked)+len(found))
	seen := map[task.ID]bool{}
	for _, l := range linked {
		target := linkTarget{LinkedTask: l}
		if j := slices.IndexFunc(found, func(x LinkedTask) bool { return x.Task == l.Task }); retype && !l.Manual && j >= 0 && found[j].Kind != l.Kind {
			target.Kind, target.kindChanged = found[j].Kind, true
		}
		out = append(out, target)
		seen[l.Task] = true
	}
	for _, l := range found {
		if len(out) >= github.MaxLinkedTasks {
			break
		}
		if !seen[l.Task] {
			seen[l.Task] = true
			out = append(out, linkTarget{LinkedTask: l, fresh: true})
		}
	}
	slices.SortFunc(out, func(a, b linkTarget) int { return bytes.Compare(a.Task[:], b.Task[:]) })
	return out
}

// link はタスク t にプルリクエスト pr を GitHub 連携として t.Kind の種類で紐づけ、履歴を足す。手で外した印があれば
// 紐づけず false。
func (i *Ingestor) link(ctx context.Context, ws workspace.ID, t LinkedTask, pr github.PullRequestID, ref activity.PullRequestRef) (bool, error) {
	unlinked, err := i.repo.IsUnlinked(ctx, t.Task, pr)
	if err != nil || unlinked {
		return false, err
	}
	added, err := i.repo.Link(ctx, ws, t.Task, pr, activity.ActorGitHub, t.Kind)
	if err != nil || !added {
		return false, err
	}
	ps, err := i.scopes.AutomationScope(ctx, ws, t.Project)
	if err != nil {
		return false, err
	}
	if err := i.tasks.RecordPullRequestLink(ctx, ps, activity.ByGitHub(), t.Task, ref, true); err != nil {
		return false, err
	}
	return true, nil
}

// occurrenceOf はプルリクエストの変化を出来事の種類とレビューの結果にする。
func occurrenceOf(k github.ChangeKind) (occurrence.Kind, occurrence.Review) {
	switch {
	case k.IsOpened():
		return occurrence.KindPullRequestOpened, ""
	case k.IsMerged():
		return occurrence.KindPullRequestMerged, ""
	case k.IsClosed():
		return occurrence.KindPullRequestClosed, ""
	case k.IsReviewApproved():
		return occurrence.KindPullRequestReviewed, occurrence.ReviewApproved
	}
	return occurrence.KindPullRequestReviewed, occurrence.ReviewChangesRequested
}

// check はワークスペース ws の CI の観測を保存し、head がその SHA のプルリクエストの CI の結果が変わったら、プルリクエスト
// ごとに自動修正の依頼を積むかを判定し(requestFix。紐づけの有無を問わない)、紐づいたタスクに TaskChanged だけを出す
// (出来事は出さない)。ws に head がその SHA の保存済みのプルリクエストが無ければ何もしない(プルリクエストより先に
// 届いた CI は捨て、ポーリングで取り直す)。
func (i *Ingestor) check(ctx context.Context, ws workspace.ID, c github.CheckObservation) error {
	if err := i.locks.LockWorkspaceShared(ctx, ws); err != nil {
		return err
	}
	prs, err := i.repo.PullRequestsWithHead(ctx, ws, c.Repository, c.SHA)
	if err != nil || len(prs) == 0 {
		return err
	}
	before, after, saved, err := i.saveChecks(ctx, ws, c.Repository, c.SHA, []github.CheckObservation{c})
	if err != nil || before == after {
		return err
	}
	for _, pr := range prs {
		if err := i.requestFix(ctx, ws, pr, before, after, saved); err != nil {
			return err
		}
		linked, err := i.repo.LinkedTaskIDs(ctx, pr.ID)
		if err != nil {
			return err
		}
		for _, l := range linked {
			i.events.Publish(ctx, app.TaskChanged{WorkspaceID: ws, ProjectID: l.Project, TaskID: l.Task})
		}
	}
	return nil
}
