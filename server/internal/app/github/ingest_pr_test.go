package appgithub_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// prFields は配信のプルリクエストの値。Repo が 0 ならリポジトリ 10(acct-a/x)。Installation が 0 なら
// インストール 1(記録済みのもの)、負なら本文に installation を入れない。
type prFields struct {
	Installation       int64
	Action             string
	Repo               int64
	Number             int
	Title, Body, Ref   string
	SHA, State         string
	Draft, Merged      bool
	Updated            time.Time
	ReviewID, Reviewer int64
	ReviewState        string
	Submitted          time.Time
	URL                string         // 空なら https://github.example/acct-a/x/pull/{Number}
	User               map[string]any // nil なら pull_request に user を入れない
}

func (p prFields) repo() int64 {
	if p.Repo == 0 {
		return 10
	}
	return p.Repo
}

// repoName はリポジトリの owner/repo。10 は acct-a/x。
func (p prFields) repoName() string {
	if p.repo() == 10 {
		return "acct-a/x"
	}
	return fmt.Sprintf("acct-a/r%d", p.repo())
}

// envelope は配信の本文に repository と installation を足す。
func (p prFields) envelope(body map[string]any) map[string]any {
	body["repository"] = map[string]any{"id": p.repo(), "full_name": p.repoName()}
	switch {
	case p.Installation == 0:
		body["installation"] = map[string]any{"id": 1}
	case p.Installation > 0:
		body["installation"] = map[string]any{"id": p.Installation}
	}
	return body
}

func (p prFields) pullRequest() map[string]any {
	var mergedAt any
	if p.Merged {
		mergedAt = p.Updated
	}
	state := p.State
	if p.Merged {
		state = "closed"
	}
	url := p.URL
	if url == "" {
		url = fmt.Sprintf("https://github.example/acct-a/x/pull/%d", p.Number)
	}
	pr := map[string]any{
		"number": p.Number, "title": p.Title, "body": p.Body, "state": state, "draft": p.Draft, "merged_at": mergedAt,
		"updated_at": p.Updated, "html_url": url,
		"head": map[string]any{"ref": p.Ref, "sha": p.SHA},
	}
	if p.User != nil {
		pr["user"] = p.User
	}
	return pr
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func prEvent(p prFields) string {
	return mustJSON(p.envelope(map[string]any{"action": p.Action, "number": p.Number, "pull_request": p.pullRequest()}))
}

// reviewEvent は pull_request_review の配信(review.state は GitHub の Webhook と同じく小文字)。
func reviewEvent(p prFields) string {
	pr := p.pullRequest()
	return mustJSON(p.envelope(map[string]any{
		"action": p.Action,
		"review": map[string]any{
			"id": p.ReviewID, "state": p.ReviewState, "submitted_at": p.Submitted, "user": map[string]any{"id": p.Reviewer},
		},
		"pull_request": pr,
	}))
}

func pollEvent(t *testing.T, p prFields, reviews []github.ReviewObservation, checks []github.CheckObservation) string {
	t.Helper()
	state := github.PRState(p.State)
	if p.Merged {
		state = github.PRStateMerged
	}
	return mustJSON(appgithub.PollPayload{
		Observation: github.PullRequestObservation{
			Repository: github.RepositoryID(p.repo()), RepositoryName: p.repoName(), Number: p.Number, Title: p.Title, Body: p.Body, HeadRef: p.Ref, HeadSHA: p.SHA,
			URL: fmt.Sprintf("https://github.example/acct-a/x/pull/%d", p.Number), State: state, Draft: p.Draft, UpdatedAt: p.Updated,
		},
		Reviews: reviews, Checks: checks,
	})
}

var seq int

// push は配信を 1 件入れて取り込む。
func (e ingestEnv) push(t *testing.T, event, payload string) {
	t.Helper()
	seq++
	id := fmt.Sprintf("d%d", seq)
	e.deliver(t, id, event, payload)
	e.drain(t)
	if d := e.state(t, id); d.ProcessedAt.IsZero() {
		t.Fatalf("delivery %s (%s) was not processed: %+v", id, event, d)
	}
}

func (e ingestEnv) pid() project.ID { return project.ID(e.project) }

// occurred は記録した出来事を「キー:種類[:レビュー]」の形で返す。
func (e ingestEnv) occurred(names map[task.ID]string) []string {
	out := []string{}
	for _, o := range e.tasks.Occurrences() {
		s := names[o.Task] + ":" + string(o.Kind)
		if o.Review != "" {
			s += ":" + string(o.Review)
		}
		out = append(out, s)
	}
	return out
}

func (e ingestEnv) pr(t *testing.T, number int) github.PullRequest {
	t.Helper()
	p, ok := e.repo.PullRequest(e.ws, 10, number)
	if !ok {
		t.Fatalf("pull request #%d was not stored", number)
	}
	return p
}

// changedTasks は TaskChanged を出したタスクを出した順に返す。
func (e ingestEnv) changedTasks() []task.ID {
	out := []task.ID{}
	for _, ev := range e.events.Events() {
		if c, ok := ev.(app.TaskChanged); ok {
			out = append(out, c.TaskID)
		}
	}
	return out
}

var (
	t1 = t0.Add(time.Minute)
	t2 = t0.Add(2 * time.Minute)
	t3 = t0.Add(3 * time.Minute)
)

// タイトルに TM-1 のある非ドラフトの opened は、TM-1 に紐づき(行為者 GitHub)、TM-1 に作成の出来事を 1 つ出す。
func TestIngest_OpenedLinksThenOccurs(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.tasks.AddTask(e.pid(), "TM-2")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 7, Title: "TM-1 を直す", Ref: "fix", SHA: "a", State: "open", Updated: t1}))

	pr := e.pr(t, 7)
	if by, ok := e.repo.LinkedBy(tm1, pr.ID); !ok || by != activity.ActorGitHub {
		t.Fatalf("link = %v, %v", by, ok)
	}
	want := activity.PullRequestRef{Repository: "acct-a/x", Number: 7, URL: "https://github.example/acct-a/x/pull/7"}
	if got := e.tasks.Links(); len(got) != 1 || got[0].Task != tm1 || !got[0].Linked || got[0].By != activity.ByGitHub() || got[0].Ref != want {
		t.Errorf("link records = %+v", got)
	}
	if got := e.occurred(map[task.ID]string{tm1: "TM-1"}); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
	if pr.State != github.PRStateOpen || pr.Title != "TM-1 を直す" || pr.HeadSHA != "a" || pr.WorkspaceID != e.ws {
		t.Errorf("stored = %+v", pr)
	}
}

// ドラフトの opened では出来事を出さず、ready_for_review で作成の出来事を出す。
func TestIngest_DraftThenReady(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	names := map[task.ID]string{tm1: "TM-1"}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Draft: true, Updated: t1}))
	if got := e.occurred(names); len(got) != 0 {
		t.Fatalf("draft opened: %v", got)
	}
	before := len(e.changedTasks())
	e.push(t, "pull_request", prEvent(prFields{Action: "ready_for_review", Number: 1, Title: "TM-1", State: "open", Updated: t2}))
	if got := e.occurred(names); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
	if got := e.changedTasks()[before:]; !slices.Equal(got, []task.ID{tm1}) {
		t.Errorf("TaskChanged = %v, want once for TM-1", got)
	}
}

// ID の無い PR の opened では何も保存しない。後で edited でタイトルに ID が入ると保存して紐づき、PR がレビューを
// 求められる状態(open かつドラフトでない)なので、紐づいたタスクに作成の出来事を 1 つ出す。edited の再送では出さない。
func TestIngest_EditedLinkOpens(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "直す", State: "open", Updated: t1}))
	if _, ok := e.repo.PullRequest(e.ws, 10, 1); ok {
		t.Fatal("stored a pull request without a key")
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 直す", State: "open", Updated: t2}))
	if _, ok := e.repo.LinkedBy(tm1, e.pr(t, 1).ID); !ok {
		t.Fatal("edited did not link")
	}
	if n := openedCount(e, tm1); n != 1 {
		t.Fatalf("opened = %d, want 1", n)
	}
	if !e.pr(t, 1).OpenedAnnounced {
		t.Error("OpenedAnnounced was not stored")
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 直す", State: "open", Updated: t2}))
	if n := openedCount(e, tm1); n != 1 {
		t.Errorf("redelivered edited: %d, want still 1", n)
	}
}

// edited が opened より先に届いて紐づけと作成の出来事を出したら、後から届いた opened では出さない。
func TestIngest_EditedBeforeOpenedOpensOnce(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 直す", State: "open", Updated: t2}))
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "直す", State: "open", Updated: t1}))
	if n := openedCount(e, tm1); n != 1 {
		t.Errorf("opened = %d, want 1", n)
	}
}

// ドラフトや閉じた PR に edited で ID が入っても、紐づけるだけで作成の出来事は出さない。ドラフトは ready_for_review で出す。
func TestIngest_EditedLinkNotReady(t *testing.T) {
	e := newIngestEnv(t)
	tm1, tm2 := e.tasks.AddTask(e.pid(), "TM-1"), e.tasks.AddTask(e.pid(), "TM-2")
	names := map[task.ID]string{tm1: "TM-1", tm2: "TM-2"}
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1", State: "open", Draft: true, Updated: t1}))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 2, Title: "TM-2", State: "closed", Updated: t1}))
	if _, ok := e.repo.LinkedBy(tm1, e.pr(t, 1).ID); !ok {
		t.Fatal("draft was not linked")
	}
	if _, ok := e.repo.LinkedBy(tm2, e.pr(t, 2).ID); !ok {
		t.Fatal("closed was not linked")
	}
	if got := e.occurred(names); len(got) != 0 {
		t.Fatalf("occurrences = %v", got)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "ready_for_review", Number: 1, Title: "TM-1", State: "open", Updated: t2}))
	if got := e.occurred(names); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// 作成を知らせ済みの PR に edited で別の ID を足すと、新しく紐づいたタスクにだけ作成の出来事を出す。
func TestIngest_EditedSecondKeyOpensOnlyNewTask(t *testing.T) {
	e := newIngestEnv(t)
	tm1, tm2 := e.tasks.AddTask(e.pid(), "TM-1"), e.tasks.AddTask(e.pid(), "TM-2")
	names := map[task.ID]string{tm1: "TM-1", tm2: "TM-2"}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 TM-2", State: "open", Updated: t2}))
	if got := e.occurred(names); !slices.Equal(got, []string{"TM-1:pull_request_opened", "TM-2:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// 紐づけ以外の配信(synchronize)で初めて見た PR は、レビューを求められる状態でも作成の出来事を出さない(基準線のまま)。
func TestIngest_SynchronizeFirstSightDoesNotOpen(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "synchronize", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	if n := openedCount(e, tm1); n != 0 {
		t.Errorf("opened = %d, want 0", n)
	}
}

// 保存の無い PR を synchronize・poll(マージ済み、承認のレビューつき)で初めて見ると、保存と紐づけだけで出来事は出ない。
// その後の poll で open → merged に変われば、マージの出来事を出す。本文とブランチ名のキーでも紐づく。
func TestIngest_FirstSightBaseline(t *testing.T) {
	e := newIngestEnv(t)
	tm1, tm2 := e.tasks.AddTask(e.pid(), "TM-1"), e.tasks.AddTask(e.pid(), "TM-2")
	names := map[task.ID]string{tm1: "TM-1", tm2: "TM-2"}
	e.push(t, "pull_request", prEvent(prFields{Action: "synchronize", Number: 2, Title: "fix", Ref: "feature/tm-1-x", State: "open", Updated: t1}))
	approved := []github.ReviewObservation{{Reviewer: 5, ReviewID: 50, State: github.ReviewStateApproved, SubmittedAt: t0}}
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 3, Title: "old", Body: "closes TM-2", State: "closed", Merged: true, Updated: t1}, approved, nil))

	if p := e.pr(t, 2); p.State != github.PRStateOpen {
		t.Errorf("#2 = %+v", p)
	}
	if p := e.pr(t, 3); p.State != github.PRStateMerged || p.Review != github.ReviewApproved {
		t.Errorf("#3 = %+v", p)
	}
	if _, ok := e.repo.LinkedBy(tm1, e.pr(t, 2).ID); !ok {
		t.Error("#2 is not linked to TM-1 by the branch name")
	}
	if _, ok := e.repo.LinkedBy(tm2, e.pr(t, 3).ID); !ok {
		t.Error("#3 is not linked to TM-2 by the body")
	}
	if got := e.occurred(names); len(got) != 0 {
		t.Fatalf("first sight produced occurrences: %v", got)
	}

	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 2, Title: "fix", Ref: "feature/tm-1-x", State: "closed", Merged: true, Updated: t2}, nil, nil))
	if got := e.occurred(names); !slices.Equal(got, []string{"TM-1:pull_request_merged"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// closed の後に古い opened が届いても、PR は閉じたまま、作成の出来事は出ない。
func TestIngest_StaleOpenedAfterClosed(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	names := map[task.ID]string{tm1: "TM-1"}
	e.push(t, "pull_request", prEvent(prFields{Action: "closed", Number: 1, Title: "TM-1", State: "closed", Updated: t2}))
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	if p := e.pr(t, 1); p.State != github.PRStateClosed || !p.UpdatedAt.Equal(t2) {
		t.Errorf("stored = %+v", p)
	}
	if got := e.occurred(names); !slices.Equal(got, []string{"TM-1:pull_request_closed"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// 項目の変わらない新しい観測でも、時刻は進める(後から届く、その間の古い観測を無視するため)。
func TestIngest_AdvancesUpdatedAt(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1 x", State: "open", Updated: t1}))
	e.push(t, "pull_request", prEvent(prFields{Action: "labeled", Number: 1, Title: "TM-1 x", State: "open", Updated: t3}))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 古い", State: "open", Updated: t2}))
	if p := e.pr(t, 1); !p.UpdatedAt.Equal(t3) || p.Title != "TM-1 x" {
		t.Errorf("stored = %+v", p)
	}
}

// 手で外した印があるタスクは、edited でもポーリングでも紐づけ直さない。
func TestIngest_UnlinkedNotRelinked(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	pr := e.pr(t, 1)
	e.repo.MarkUnlinked(tm1, pr.ID)
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 直す", State: "open", Updated: t2}))
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1 直す", State: "closed", Merged: true, Updated: t3}, nil, nil))
	if _, ok := e.repo.LinkedBy(tm1, pr.ID); ok {
		t.Error("relinked after a manual unlink")
	}
	if got := e.occurred(map[task.ID]string{tm1: "TM-1"}); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// リポジトリの紐づけなしで、ワークスペースのどのプロジェクトのキーでも紐づく。今のキーでないキー(旧 ID)では紐づかない
// (今のキーとの照合は apptask の FindForPullRequest のテストが確かめる)。
func TestIngest_KeySearchAcrossProjects(t *testing.T) {
	e := newIngestEnv(t)
	web, api := project.ID(uuid.New()), project.ID(uuid.New())
	web1, api3 := e.tasks.AddTask(web, "WEB-1"), e.tasks.AddTask(api, "API-3")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Repo: 11, Number: 1, Title: "WEB-1 と API-3", Body: "OLD-4", State: "open", Updated: t1}))
	p, ok := e.repo.PullRequest(e.ws, 11, 1)
	if !ok {
		t.Fatal("the pull request was not stored")
	}
	for _, id := range []task.ID{web1, api3} {
		if _, ok := e.repo.LinkedBy(id, p.ID); !ok {
			t.Errorf("task %v is not linked", id)
		}
	}
	got := e.occurred(map[task.ID]string{web1: "WEB-1", api3: "API-3"})
	slices.Sort(got)
	if want := []string{"API-3:pull_request_opened", "WEB-1:pull_request_opened"}; !slices.Equal(got, want) {
		t.Errorf("occurrences = %v, want %v", got, want)
	}
	if len(e.tasks.Links()) != 2 {
		t.Errorf("links = %+v, want only WEB-1 and API-3", e.tasks.Links())
	}
}

// 承認のレビューで pull_request_reviewed(approved)。同じ人の 2 回目の承認・コメントでは出ない。別の人の変更の要求で
// changes_requested、それを却下(dismissed。同じレビュー ID)すると承認に戻る。
func TestIngest_ReviewApproved(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	names := map[task.ID]string{tm1: "TM-1"}
	base := prFields{Action: "submitted", Number: 1, Title: "TM-1", State: "open", Updated: t1}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	review := func(id, reviewer int64, state string, at time.Time, action string) string {
		r := base
		r.Action, r.ReviewID, r.Reviewer, r.ReviewState, r.Submitted = action, id, reviewer, state, at
		return reviewEvent(r)
	}
	e.push(t, "pull_request_review", review(100, 5, "approved", t1, "submitted"))
	before := len(e.changedTasks())
	// 同じ人の 2 回目の承認は、人ごとの最新を置き換えるが、結果は変わらないので合図も出さない。
	e.push(t, "pull_request_review", review(101, 5, "approved", t2, "submitted"))
	if got := e.changedTasks()[before:]; len(got) != 0 {
		t.Errorf("TaskChanged after the same approval = %v", got)
	}
	e.push(t, "pull_request_review", review(102, 6, "commented", t2, "submitted"))
	e.push(t, "pull_request_review", review(103, 6, "changes_requested", t3, "submitted"))
	e.push(t, "pull_request_review", review(103, 6, "dismissed", t3, "dismissed"))

	want := []string{
		"TM-1:pull_request_opened", "TM-1:pull_request_reviewed:approved",
		"TM-1:pull_request_reviewed:changes_requested", "TM-1:pull_request_reviewed:approved",
	}
	if got := e.occurred(names); !slices.Equal(got, want) {
		t.Errorf("occurrences = %v, want %v", got, want)
	}
	if p := e.pr(t, 1); p.Review != github.ReviewApproved {
		t.Errorf("review = %v", p.Review)
	}
}

// check suite・status の配信は出来事を出さず、head がその SHA の PR に紐づいたタスクに TaskChanged だけを出す。
// CI の結果が変わらない配信では合図も出さない。
func TestIngest_CheckSuiteOnlySignals(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", SHA: "abc", State: "open", Updated: t1}))
	before := len(e.changedTasks())
	suite := func(status, conclusion string, at time.Time) string {
		var c any
		if conclusion != "" {
			c = conclusion
		}
		return mustJSON(map[string]any{
			"action":      "completed",
			"check_suite": map[string]any{"id": 9, "head_sha": "abc", "status": status, "conclusion": c, "updated_at": at, "pull_requests": []any{}},
			"repository":  map[string]any{"id": 10}, "installation": map[string]any{"id": 1},
		})
	}
	e.push(t, "check_suite", suite("in_progress", "", t1))
	e.push(t, "check_suite", suite("in_progress", "", t2))
	e.push(t, "status", mustJSON(map[string]any{"sha": "abc", "state": "failure", "context": "ci/x", "updated_at": t2, "repository": map[string]any{"id": 10}, "installation": map[string]any{"id": 1}}))
	e.push(t, "check_suite", suite("completed", "success", t3))

	if got := e.tasks.Occurrences(); len(got) != 1 {
		t.Errorf("occurrences = %+v, want only the opened one", got)
	}
	// none → pending → failure(status) → failure のまま(suite の成功)。
	if got := e.changedTasks()[before:]; !slices.Equal(got, []task.ID{tm1, tm1}) {
		t.Errorf("TaskChanged = %v, want twice for TM-1", got)
	}
}

// head がその SHA の保存済みの PR が無い check_suite・status は、CI の行を書かず、合図も出さない(PR より先に届いた
// CI は捨てる)。
func TestIngest_CheckWithoutPullRequest(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "check_suite", mustJSON(map[string]any{
		"action":      "completed",
		"check_suite": map[string]any{"id": 9, "head_sha": "abc", "status": "completed", "conclusion": "success", "updated_at": t1},
		"repository":  map[string]any{"id": 10}, "installation": map[string]any{"id": 1},
	}))
	e.push(t, "status", mustJSON(map[string]any{"sha": "abc", "state": "failure", "context": "ci/x", "updated_at": t1, "repository": map[string]any{"id": 10}, "installation": map[string]any{"id": 1}}))
	if got, err := e.repo.ChecksFor(context.Background(), e.ws, 10, "abc"); err != nil || len(got) != 0 {
		t.Errorf("checks = %+v, %v; want none", got, err)
	}
	// 後から PR が開いても、捨てた CI は結果に入らない。
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", SHA: "abc", State: "open", Updated: t2}))
	if got, _ := e.repo.ChecksFor(context.Background(), e.ws, 10, "abc"); len(got) != 0 {
		t.Errorf("checks after the pull request = %+v", got)
	}
	if got := e.changedTasks(); len(got) != 0 {
		t.Errorf("TaskChanged = %v", got)
	}
}

// 初めて見た PR の保存が、同じ PR を手で紐づけた保存とぶつかったら(ErrConflict)、配信を試し直す。
func TestIngest_ConflictOnFirstSaveRetried(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.repo.SavePullRequestErr = fmt.Errorf("%w: pull request already exists", domain.ErrConflict)
	e.deliver(t, "c", "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	e.drain(t)
	if d := e.state(t, "c"); d.Attempts != 1 || !d.FailedAt.IsZero() || !d.ProcessedAt.IsZero() {
		t.Fatalf("after the conflict: %+v, want a retry", d)
	}
	// 手動の紐づけが保存した行(変化を出さない基準線)を置いてから試し直す。
	manual, _ := github.NewPullRequest(e.ws, github.PullRequestObservation{
		Repository: 10, Number: 1, Title: "TM-1", URL: "https://github.example/acct-a/x/pull/1", State: github.PRStateOpen, UpdatedAt: t1,
	}, false)
	if err := e.repo.Tx().InTx(context.Background(), func(ctx context.Context) error { return e.repo.SavePullRequest(ctx, manual) }); err != nil {
		t.Fatal(err)
	}
	*e.now = e.now.Add(time.Second)
	e.drain(t)
	if d := e.state(t, "c"); d.ProcessedAt.IsZero() {
		t.Fatalf("retry was not processed: %+v", d)
	}
	if _, ok := e.repo.LinkedBy(tm1, manual.ID); !ok {
		t.Error("the retry did not link the stored pull request")
	}
	// 手動の紐づけは作成を知らせずに保存したので、試し直した opened で作成の出来事を 1 つ出す。
	if got := e.occurred(map[task.ID]string{tm1: "TM-1"}); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// プルリクエストの無い・状態の分からない配信は、試し直さずに失敗にする。
func TestIngest_CorruptPullRequest(t *testing.T) {
	e := newIngestEnv(t)
	e.deliver(t, "a", "pull_request", `{"action":"opened","repository":{"id":10},"installation":{"id":1}}`)
	e.deliver(t, "b", "pull_request", prEvent(prFields{Action: "opened", Number: 1, State: "weird", Updated: t1}))
	e.deliver(t, "c", appgithub.PollEvent, `{"Observation":{"Repository":10}}`)
	e.deliver(t, "d", "status", `{"sha":"x","state":"success","repository":{"id":10},"installation":{"id":1}}`)
	e.drain(t)
	for _, id := range []string{"a", "b", "c", "d"} {
		if d := e.state(t, id); d.FailedAt.IsZero() || d.Attempts != 1 {
			t.Errorf("delivery %s = %+v, want failed at once", id, d)
		}
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 1); ok {
		t.Error("a corrupt delivery stored a pull request")
	}
}

// openedCount は TM-1 の作成の出来事の数。
func openedCount(e ingestEnv, tm1 task.ID) int {
	n := 0
	for _, s := range e.occurred(map[task.ID]string{tm1: "TM-1"}) {
		if s == "TM-1:pull_request_opened" {
			n++
		}
	}
	return n
}

// labeled が先に PR を(変化を出さずに)保存しても、後の opened で作成の出来事を 1 つ出す。opened の再送では出さない。
func TestIngest_OpenedAfterSilentFirstSight(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "labeled", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	if n := openedCount(e, tm1); n != 0 {
		t.Fatalf("labeled produced %d opened", n)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	if n := openedCount(e, tm1); n != 1 {
		t.Fatalf("opened = %d, want 1", n)
	}
	if !e.pr(t, 1).OpenedAnnounced {
		t.Error("OpenedAnnounced was not stored")
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	if n := openedCount(e, tm1); n != 1 {
		t.Errorf("redelivered opened: %d, want still 1", n)
	}
}

// 基準線のポーリングが先に PR を保存しても、後の opened で作成の出来事を 1 つ出す。
func TestIngest_OpenedAfterBaselinePoll(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1", State: "open", Updated: t2}, nil, nil))
	if n := openedCount(e, tm1); n != 0 {
		t.Fatalf("baseline poll produced %d opened", n)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	if n := openedCount(e, tm1); n != 1 {
		t.Errorf("opened = %d, want 1", n)
	}
}

// opened が一度失敗し、その間に後の synchronize が保存しても、試し直した(古くなった)opened で作成の出来事を 1 つ出す。
func TestIngest_OpenedRetriedAfterLaterDelivery(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.repo.SavePullRequestErr = fmt.Errorf("temporary")
	e.deliver(t, "o", "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", SHA: "a", State: "open", Updated: t1}))
	e.drain(t)
	if d := e.state(t, "o"); d.Attempts != 1 || !d.ProcessedAt.IsZero() {
		t.Fatalf("opened = %+v, want a retry", d)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "synchronize", Number: 1, Title: "TM-1", SHA: "b", State: "open", Updated: t2}))
	if n := openedCount(e, tm1); n != 0 {
		t.Fatalf("synchronize produced %d opened", n)
	}
	*e.now = e.now.Add(time.Second)
	e.drain(t)
	if d := e.state(t, "o"); d.ProcessedAt.IsZero() {
		t.Fatalf("retry was not processed: %+v", d)
	}
	if n := openedCount(e, tm1); n != 1 {
		t.Errorf("opened = %d, want 1", n)
	}
	if p := e.pr(t, 1); p.HeadSHA != "b" || !p.UpdatedAt.Equal(t2) {
		t.Errorf("the stale opened overwrote the stored pull request: %+v", p)
	}
}

// Ready → ドラフト → Ready では作成の出来事を 2 つ出す。
func TestIngest_ReadyDraftReadyTwice(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	e.push(t, "pull_request", prEvent(prFields{Action: "converted_to_draft", Number: 1, Title: "TM-1", State: "open", Draft: true, Updated: t2}))
	e.push(t, "pull_request", prEvent(prFields{Action: "ready_for_review", Number: 1, Title: "TM-1", State: "open", Updated: t3}))
	if n := openedCount(e, tm1); n != 2 {
		t.Errorf("opened = %d, want 2", n)
	}
}

// ポーリングの配信で初めて見た PR は、Announce が立っていれば作成の出来事を出し、立っていなければ出さない(基準線)。
func TestIngest_PollFirstSightAnnounce(t *testing.T) {
	e := newIngestEnv(t)
	tm1, tm2 := e.tasks.AddTask(e.pid(), "TM-1"), e.tasks.AddTask(e.pid(), "TM-2")
	poll := func(number int, title string, announce bool) string {
		return mustJSON(appgithub.PollPayload{Observation: github.PullRequestObservation{
			Repository: 10, RepositoryName: "acct-a/x", Number: number, Title: title, State: github.PRStateOpen, UpdatedAt: t1,
			URL: fmt.Sprintf("https://github.example/acct-a/x/pull/%d", number),
		}, Announce: announce})
	}
	e.push(t, appgithub.PollEvent, poll(1, "TM-1", true))
	e.push(t, appgithub.PollEvent, poll(2, "TM-2", false))
	got := e.occurred(map[task.ID]string{tm1: "TM-1", tm2: "TM-2"})
	if !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v, want only TM-1 opened", got)
	}
	if p := e.pr(t, 1); p.RepositoryName != "acct-a/x" {
		t.Errorf("repository name = %q", p.RepositoryName)
	}
}

// 保存より古い観測のタイトル・本文・ブランチ名では紐づけない。保存した今のタイトルとブランチ名では紐づける。
func TestIngest_StaleObservationDoesNotLink(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.tasks.AddTask(e.pid(), "TM-2")
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-2 fix", Ref: "feature/tm-3-x", State: "open", Updated: t2}))
	pr := e.pr(t, 1)
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 fix", Body: "closes TM-1", Ref: "tm-1", State: "open", Updated: t1}))
	if _, ok := e.repo.LinkedBy(tm1, pr.ID); ok {
		t.Error("a stale observation linked TM-1")
	}
	// 後から作られた TM-3 は、古い配信でも保存したブランチ名で紐づく。
	tm3 := e.tasks.AddTask(e.pid(), "TM-3")
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 fix", Ref: "tm-1", State: "open", Updated: t1}))
	if _, ok := e.repo.LinkedBy(tm3, pr.ID); !ok {
		t.Error("the stored branch name did not link TM-3")
	}
	if _, ok := e.repo.LinkedBy(tm1, pr.ID); ok {
		t.Error("a stale observation linked TM-1")
	}
}

// 1 つの PR が自動で紐づくタスクは 10 件まで。本文に 12 件のキーがあっても、タイトルとブランチ名のキーを先に、
// 10 件だけ紐づける。後の edited で別のキーが増えても、11 件目は紐づけない。
func TestIngest_LinksAtMostTenTasks(t *testing.T) {
	e := newIngestEnv(t)
	ids := map[string]task.ID{}
	for n := 1; n <= 13; n++ {
		k := fmt.Sprintf("TM-%d", n)
		ids[k] = e.tasks.AddTask(e.pid(), k)
	}
	body := ""
	for n := 1; n <= 12; n++ {
		body += fmt.Sprintf("TM-%d ", n)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "直す", Ref: "tm-12-fix", Body: body, State: "open", Updated: t1}))
	pr := e.pr(t, 1)
	linked := func() []string {
		out := []string{}
		for k, id := range ids {
			if _, ok := e.repo.LinkedBy(id, pr.ID); ok {
				out = append(out, k)
			}
		}
		slices.Sort(out)
		return out
	}
	want := []string{"TM-1", "TM-12", "TM-2", "TM-3", "TM-4", "TM-5", "TM-6", "TM-7", "TM-8", "TM-9"}
	if got := linked(); !slices.Equal(got, want) {
		t.Fatalf("linked = %v, want %v", got, want)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-13 直す", Ref: "tm-12-fix", Body: body, State: "open", Updated: t2}))
	if got := linked(); !slices.Equal(got, want) {
		t.Errorf("after edited linked = %v, want %v", got, want)
	}
}

// PR の URL が GitHub の PR の URL の形でない配信(javascript: など)は、すぐに諦めて何も保存しない。
func TestIngest_PullRequestURLMustBeGitHub(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	for i, u := range []string{"javascript:alert(1)", "https://evil.example/acct-a/x/pull/1", "https://github.example/acct-a/x/issues/1"} {
		id := fmt.Sprintf("bad-url-%d", i)
		e.deliver(t, id, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1, URL: u}))
		e.drain(t)
		if d := e.state(t, id); d.FailedAt.IsZero() || d.Attempts != 1 {
			t.Errorf("%q: delivery = %+v, want failed at once", u, d)
		}
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 1); ok {
		t.Error("stored a pull request with a bad url")
	}
}

// linkKind はタスク t とプルリクエスト pr の紐づけの種類。紐づいていなければテストを止める。
func (e ingestEnv) linkKind(t *testing.T, tk task.ID, pr github.PullRequestID) github.LinkKind {
	t.Helper()
	linked, err := e.repo.LinkedTaskIDs(context.Background(), pr)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range linked {
		if l.Task == tk {
			return l.Kind
		}
	}
	t.Fatalf("task %v is not linked to %v", tk, pr)
	return ""
}

// 本文の Refs だけで紐づいたタスクには、作成・マージの出来事を出さない。
func TestIngest_RefsDoesNotFireRules(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	names := map[task.ID]string{tm1: "TM-1"}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "直す", Body: "Refs TM-1", State: "open", Updated: t1}))
	if k := e.linkKind(t, tm1, e.pr(t, 1).ID); k != github.LinkRefs {
		t.Errorf("kind = %q, want refs", k)
	}
	if got := e.occurred(names); len(got) != 0 {
		t.Fatalf("opened occurrences = %v", got)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "closed", Number: 1, Title: "直す", Body: "Refs TM-1", State: "closed", Merged: true, Updated: t2}))
	if got := e.occurred(names); len(got) != 0 {
		t.Errorf("merged occurrences = %v", got)
	}
}

// タイトルのキー(閉じる)と本文の Refs のキー(参照)がある PR は、閉じるタスクにだけ出来事を出す。
func TestIngest_ClosesAndRefsInOnePR(t *testing.T) {
	e := newIngestEnv(t)
	tm1, tm2 := e.tasks.AddTask(e.pid(), "TM-1"), e.tasks.AddTask(e.pid(), "TM-2")
	names := map[task.ID]string{tm1: "TM-1", tm2: "TM-2"}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", Body: "Refs TM-2", State: "open", Updated: t1}))
	if got := e.occurred(names); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// 参照で紐づいたタスクが edited で閉じるに変われば、作成の出来事を 1 つ出し、以後のマージも出す。
func TestIngest_RefsToClosesOpens(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	names := map[task.ID]string{tm1: "TM-1"}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "直す", Body: "Refs TM-1", State: "open", Updated: t1}))
	if got := e.occurred(names); len(got) != 0 {
		t.Fatalf("occurrences = %v", got)
	}
	before := len(e.changedTasks())
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "直す", Body: "TM-1", State: "open", Updated: t2}))
	if k := e.linkKind(t, tm1, e.pr(t, 1).ID); k != github.LinkCloses {
		t.Errorf("kind = %q, want closes", k)
	}
	// 本文だけの変更でも、種類は画面に出るので TaskChanged を出す。
	if got := e.changedTasks()[before:]; !slices.Equal(got, []task.ID{tm1}) {
		t.Errorf("changed tasks = %v, want TM-1", got)
	}
	if got := e.occurred(names); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Fatalf("occurrences = %v", got)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "closed", Number: 1, Title: "直す", Body: "TM-1", State: "closed", Merged: true, Updated: t3}))
	if got := e.occurred(names); !slices.Equal(got, []string{"TM-1:pull_request_opened", "TM-1:pull_request_merged"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// 閉じるで紐づいたタスクが edited で参照に変われば、以後のマージの出来事を出さない。
func TestIngest_ClosesToRefsSilences(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	names := map[task.ID]string{tm1: "TM-1"}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "直す", Body: "Refs TM-1", State: "open", Updated: t2}))
	if k := e.linkKind(t, tm1, e.pr(t, 1).ID); k != github.LinkRefs {
		t.Errorf("kind = %q, want refs", k)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "closed", Number: 1, Title: "直す", Body: "Refs TM-1", State: "closed", Merged: true, Updated: t3}))
	if got := e.occurred(names); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// 保存より古い観測では、既存の紐づけの種類を変えない。
func TestIngest_StaleObservationKeepsKind(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "Refs TM-1", State: "open", Updated: t2}))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "直す", Body: "TM-1", State: "open", Updated: t1}))
	if k := e.linkKind(t, tm1, e.pr(t, 1).ID); k != github.LinkRefs {
		t.Errorf("kind = %q, want refs", k)
	}
	// 保存したタイトルでは参照でも、本文で閉じるになった紐づけは、古い観測で参照に戻さない。
	tm2 := e.tasks.AddTask(e.pid(), "TM-2")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 2, Title: "Refs TM-2", Body: "TM-2", State: "open", Updated: t2}))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 2, Title: "Refs TM-2", State: "open", Updated: t1}))
	if k := e.linkKind(t, tm2, e.pr(t, 2).ID); k != github.LinkCloses {
		t.Errorf("kind = %q, want closes", k)
	}
}

// 手で閉じるとして紐づけたタスクは、本文の Refs で参照に変えない。
func TestIngest_ManualLinkKeepsCloses(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.tasks.AddTask(e.pid(), "TM-2")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-2", State: "open", Updated: t1}))
	pr := e.pr(t, 1).ID
	if err := e.repo.Tx().InTx(context.Background(), func(ctx context.Context) error {
		_, err := e.repo.Link(ctx, e.ws, tm1, pr, activity.ActorUser, github.LinkCloses)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-2", Body: "Refs TM-1", State: "open", Updated: t2}))
	if k := e.linkKind(t, tm1, pr); k != github.LinkCloses {
		t.Errorf("kind = %q, want closes", k)
	}
}

// requested はコメントの書き直しの依頼が積まれたプルリクエストを返す。
func (e ingestEnv) requested() []github.PullRequestID {
	out := []github.PullRequestID{}
	for _, c := range e.repo.CommentRequests() {
		out = append(out, c.PullRequest)
	}
	return out
}

// Webhook の opened でキーのタスクに紐づくと、開いている PR なのでコメントの依頼を 1 つ積む。紐づけの変わらない
// synchronize では積まない。
func TestIngest_CommentRequestedOnWebhookLink(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Draft: true, Updated: t1}))
	pr := e.pr(t, 1)
	if got := e.requested(); !slices.Equal(got, []github.PullRequestID{pr.ID}) {
		t.Fatalf("requests = %v, want one for #1", got)
	}
	if err := e.repo.FinishCommentRequest(context.Background(), e.repo.CommentRequests()[0].CommentRequest); err != nil {
		t.Fatal(err)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "synchronize", Number: 1, Title: "TM-1", SHA: "b", State: "open", Draft: true, Updated: t2}))
	if got := e.requested(); len(got) != 0 {
		t.Errorf("synchronize requested %v", got)
	}
}

// ポーリングで初めて見て紐づけても、マージ済みの PR の edited で紐づけても、コメントの無い PR には依頼を積まない。
func TestIngest_CommentNotRequestedWithoutWebhookOpen(t *testing.T) {
	e := newIngestEnv(t)
	tm1, tm2 := e.tasks.AddTask(e.pid(), "TM-1"), e.tasks.AddTask(e.pid(), "TM-2")
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1", State: "open", Updated: t1}, nil, nil))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 2, Title: "TM-2", State: "closed", Merged: true, Updated: t1}))
	if _, ok := e.repo.LinkedBy(tm1, e.pr(t, 1).ID); !ok {
		t.Fatal("poll did not link")
	}
	if _, ok := e.repo.LinkedBy(tm2, e.pr(t, 2).ID); !ok {
		t.Fatal("merged edited did not link")
	}
	if got := e.requested(); len(got) != 0 {
		t.Errorf("requests = %v, want none", got)
	}
}

// コメントのある PR は、ポーリングで紐づけが増えても依頼を積む。
func TestIngest_CommentRequestedOnPollWhenCommented(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.tasks.AddTask(e.pid(), "TM-2")
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1", State: "closed", Updated: t1}, nil, nil))
	pr := e.pr(t, 1)
	if err := e.repo.SavePullRequestComment(context.Background(), pr.ID, 55); err != nil {
		t.Fatal(err)
	}
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1 TM-2", State: "closed", Updated: t2}, nil, nil))
	if got := e.requested(); !slices.Equal(got, []github.PullRequestID{pr.ID}) {
		t.Errorf("requests = %v, want one for #1", got)
	}
}

// コメントのある PR は、紐づけの種類が変わるだけ(参照 → 閉じる)でも依頼を積む。
func TestIngest_CommentRequestedOnKindChange(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "直す", Body: "Refs TM-1", State: "closed", Updated: t1}, nil, nil))
	pr := e.pr(t, 1)
	if got := e.requested(); len(got) != 0 {
		t.Fatalf("requests = %v, want none before the comment", got)
	}
	if err := e.repo.SavePullRequestComment(context.Background(), pr.ID, 55); err != nil {
		t.Fatal(err)
	}
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "直す", Body: "TM-1", State: "closed", Updated: t2}, nil, nil))
	if got := e.requested(); !slices.Equal(got, []github.PullRequestID{pr.ID}) {
		t.Errorf("requests = %v, want one for #1", got)
	}
}

// コメントの無い開いた PR は、Webhook で紐づけの種類が変わるだけ(閉じる → 参照)なら依頼を積まない(新しく書くのは
// 紐づくタスクが増えたときだけ)。
func TestIngest_CommentNotRequestedOnKindChangeWithoutComment(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "直す", Body: "TM-1", State: "open", Updated: t1}, nil, nil))
	pr := e.pr(t, 1)
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "直す", Body: "Refs TM-1", State: "open", Updated: t2}))
	if k := e.linkKind(t, tm1, pr.ID); k != github.LinkRefs {
		t.Fatalf("kind = %q, want refs", k)
	}
	if got := e.requested(); len(got) != 0 {
		t.Errorf("requests = %v, want none", got)
	}
}

// pull_request_review の配信も Webhook なので、開いている PR に紐づけが増えれば依頼を積む。
func TestIngest_CommentRequestedOnReview(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request_review", reviewEvent(prFields{
		Action: "submitted", Number: 1, Title: "TM-1", State: "open", Updated: t1, ReviewID: 100, Reviewer: 5, ReviewState: "commented", Submitted: t1,
	}))
	if got := e.requested(); !slices.Equal(got, []github.PullRequestID{e.pr(t, 1).ID}) {
		t.Errorf("requests = %v, want one for #1", got)
	}
}

// コメントの無い開いた PR は、Webhook で紐づけの種類が変わるだけ(参照 → 閉じる)でも依頼を積まない。
func TestIngest_CommentNotRequestedOnRefsToClosesWithoutComment(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "直す", Body: "Refs TM-1", State: "open", Updated: t1}, nil, nil))
	pr := e.pr(t, 1)
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "直す", Body: "TM-1", State: "open", Updated: t2}))
	if k := e.linkKind(t, tm1, pr.ID); k != github.LinkCloses {
		t.Fatalf("kind = %q, want closes", k)
	}
	if got := e.requested(); len(got) != 0 {
		t.Errorf("requests = %v, want none", got)
	}
}

// コメントのある PR でも、ポーリングで紐づけが何も変わらなければ依頼を積まない。
func TestIngest_CommentNotRequestedOnUnchangedPoll(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1", State: "open", Updated: t1}, nil, nil))
	pr := e.pr(t, 1)
	if err := e.repo.SavePullRequestComment(context.Background(), pr.ID, 55); err != nil {
		t.Fatal(err)
	}
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "TM-1", State: "open", Updated: t2}, nil, nil))
	if got := e.requested(); len(got) != 0 {
		t.Errorf("requests = %v, want none", got)
	}
}

// ドラフトの PR に参照として紐づいたタスクが、Ready にする edited で閉じるに変われば、作成の出来事は 1 つだけ出す
// (この配信の作成の変化に、紐づけの分を重ねない)。
func TestIngest_RefsToClosesWithOpenedOpensOnce(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, appgithub.PollEvent, pollEvent(t, prFields{Number: 1, Title: "直す", Body: "Refs TM-1", State: "open", Draft: true, Updated: t1}, nil, nil))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "直す", Body: "TM-1", State: "open", Updated: t2}))
	if k := e.linkKind(t, tm1, e.pr(t, 1).ID); k != github.LinkCloses {
		t.Fatalf("kind = %q, want closes", k)
	}
	if got := e.occurred(map[task.ID]string{tm1: "TM-1"}); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// commented のレビュー(レビュー用の App が書くコメントだけのレビュー)の配信は、PR のレビューの結果も出来事も変えず、
// タスクの変更の合図も出さない。
func TestIngest_CommentedReviewNoChange(t *testing.T) {
	e := newIngestEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	names := map[task.ID]string{tm1: "TM-1"}
	base := prFields{Action: "submitted", Number: 1, Title: "TM-1", State: "open", Updated: t1}
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	review := func(id, reviewer int64, state string, at time.Time) string {
		r := base
		r.ReviewID, r.Reviewer, r.ReviewState, r.Submitted = id, reviewer, state, at
		return reviewEvent(r)
	}
	commented := func(id int64, at time.Time) {
		t.Helper()
		before, occurred := len(e.changedTasks()), e.occurred(names)
		e.push(t, "pull_request_review", review(id, 6, "commented", at))
		if got := e.changedTasks()[before:]; len(got) != 0 {
			t.Errorf("TaskChanged after a commented review = %v", got)
		}
		if got := e.occurred(names); !slices.Equal(got, occurred) {
			t.Errorf("occurrences = %v, want %v", got, occurred)
		}
	}

	commented(100, t1)
	if p := e.pr(t, 1); p.Review != github.ReviewNone {
		t.Errorf("review after commented only = %v, want none", p.Review)
	}
	e.push(t, "pull_request_review", review(101, 5, "approved", t2))
	commented(102, t3)
	if p := e.pr(t, 1); p.Review != github.ReviewApproved {
		t.Errorf("review after approved then commented = %v, want approved", p.Review)
	}
}

// pull_request の配信の user から作者が入る(type が Bot ならボット)。
func TestIngest_WebhookAuthor(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{
		Action: "opened", Number: 7, Title: "TM-1 を直す", State: "open", Updated: t1,
		User: map[string]any{"id": 29139614, "login": "renovate[bot]", "type": "Bot"},
	}))
	want := github.Author{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true}
	if got := e.pr(t, 7).Author; got != want {
		t.Errorf("author = %+v, want %+v", got, want)
	}
}

// ポーリングの配信は作者を本文に入れて運び、取り込むと作者が残る。作者の無い後の配信では消えない。
func TestIngest_PollAuthorRoundTrip(t *testing.T) {
	e := newIngestEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	alice := github.Author{ID: 42, Login: "alice"}
	poll := func(author github.Author, at time.Time) string {
		return mustJSON(appgithub.PollPayload{Observation: github.PullRequestObservation{
			Repository: 10, RepositoryName: "acct-a/x", Number: 1, Title: "TM-1", State: github.PRStateOpen, UpdatedAt: at,
			URL: "https://github.example/acct-a/x/pull/1", Author: author,
		}})
	}
	e.push(t, appgithub.PollEvent, poll(alice, t1))
	if got := e.pr(t, 1).Author; got != alice {
		t.Fatalf("author = %+v, want %+v", got, alice)
	}
	e.push(t, appgithub.PollEvent, poll(github.Author{}, t2))
	if got := e.pr(t, 1).Author; got != alice {
		t.Errorf("after a poll without author = %+v, want kept %+v", got, alice)
	}
}

// ポーリングの本文の JSON は作者を往復させる。
func TestPollPayload_AuthorJSON(t *testing.T) {
	in := appgithub.PollPayload{Observation: github.PullRequestObservation{
		Repository: 10, Number: 1, State: github.PRStateOpen, UpdatedAt: t1,
		Author: github.Author{ID: github.RenovateBotID, Login: "renovate[bot]", Bot: true},
	}}
	var out appgithub.PollPayload
	if err := json.Unmarshal([]byte(mustJSON(in)), &out); err != nil {
		t.Fatal(err)
	}
	if out.Observation.Author != in.Observation.Author {
		t.Errorf("author = %+v, want %+v", out.Observation.Author, in.Observation.Author)
	}
}
