package appgithub_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

const (
	writerID   = 501
	outsiderID = 999
)

var (
	writerUser   = map[string]any{"id": writerID, "login": "alice", "type": "User"}
	outsiderUser = map[string]any{"id": outsiderID, "login": "mallory", "type": "User"}
)

// newPrivateEnv は、キー SEC-1 のタスクのある非公開のプロジェクトを足す(作業するリポジトリは workRepos)。リポジトリに
// 書き込めるのは writerID だけ。
func newPrivateEnv(t *testing.T, workRepos ...github.RepositoryID) (ingestEnv, task.ID) {
	t.Helper()
	e := newIngestEnv(t)
	secret := project.ID(uuid.New())
	e.keyLinks.SetPrivate(secret, workRepos...)
	e.api.Collaborators = map[string]github.Collaborator{"alice": {UserID: writerID, Permission: github.RepositoryPermissionWrite}}
	return e, e.tasks.AddTask(secret, "SEC-1")
}

func (e ingestEnv) commentRequests(t *testing.T) int {
	t.Helper()
	reqs, err := e.repo.ReadyCommentRequests(t.Context(), e.now.Add(time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(reqs)
}

// 書き込めない作者の PR に書いた非公開のプロジェクトのキーは、どの配信・どの場所のキーでも、無いキーと同じに何も起こさない。
func TestIngest_PrivateKeyFromOutsiderDoesNothing(t *testing.T) {
	base := prFields{Number: 1, Title: "直す", State: "open", Updated: t1, User: outsiderUser}
	with := func(f func(*prFields)) prFields { p := base; f(&p); return p }
	poll := func(p prFields) string {
		return mustJSON(appgithub.PollPayload{Announce: true, Observation: github.PullRequestObservation{
			Repository: 10, RepositoryName: "acct-a/x", Number: 1, Title: p.Title, URL: "https://github.example/acct-a/x/pull/1",
			State: github.PRStateOpen, Author: github.Author{ID: outsiderID, Login: "mallory"}, UpdatedAt: t1,
		}})
	}
	for name, d := range map[string]struct{ event, payload string }{
		"タイトル":     {"pull_request", prEvent(with(func(p *prFields) { p.Action, p.Title = "opened", "SEC-1" }))},
		"本文":       {"pull_request", prEvent(with(func(p *prFields) { p.Action, p.Body = "opened", "Closes SEC-1" }))},
		"参照":       {"pull_request", prEvent(with(func(p *prFields) { p.Action, p.Body = "opened", "Refs SEC-1" }))},
		"ブランチ名":    {"pull_request", prEvent(with(func(p *prFields) { p.Action, p.Ref = "opened", "sec-1-fix" }))},
		"edited":   {"pull_request", prEvent(with(func(p *prFields) { p.Action, p.Title = "edited", "SEC-1" }))},
		"closed":   {"pull_request", prEvent(with(func(p *prFields) { p.Action, p.Title, p.Merged = "closed", "SEC-1", true }))},
		"作者が分からない": {"pull_request", prEvent(with(func(p *prFields) { p.Action, p.Title, p.User = "opened", "SEC-1", nil }))},
		"レビュー": {"pull_request_review", reviewEvent(with(func(p *prFields) {
			p.Action, p.Title, p.ReviewID, p.Reviewer, p.ReviewState, p.Submitted = "submitted", "SEC-1", 5, 6, "approved", t1
		}))},
		"名前だけ書き込める人と同じ": {"pull_request", prEvent(with(func(p *prFields) {
			p.Action, p.Title, p.User = "opened", "SEC-1", map[string]any{"id": outsiderID, "login": "alice", "type": "User"}
		}))},
		"ログイン名が分からない": {"pull_request", prEvent(with(func(p *prFields) {
			p.Action, p.Title, p.User = "opened", "SEC-1", map[string]any{"id": writerID, "type": "User"}
		}))},
		"poll の配信": {appgithub.PollEvent, poll(with(func(p *prFields) { p.Title = "SEC-1" }))},
	} {
		t.Run(name, func(t *testing.T) {
			e, sec1 := newPrivateEnv(t)
			e.push(t, d.event, d.payload)
			if _, ok := e.repo.PullRequest(e.ws, 10, 1); ok {
				t.Error("the pull request was stored")
			}
			if len(e.tasks.Links()) != 0 || len(e.tasks.Occurrences()) != 0 || len(e.changedTasks()) != 0 || e.commentRequests(t) != 0 {
				t.Errorf("links = %+v, occurrences = %+v, changed = %v, comments = %d; want nothing for %v",
					e.tasks.Links(), e.tasks.Occurrences(), e.changedTasks(), e.commentRequests(t), sec1)
			}
			if e.api.CalledInTx {
				t.Error("github was called inside a transaction")
			}
		})
	}
}

// 公開のプロジェクトのキーと一緒に書いても、紐づくのは公開のものだけ。
func TestIngest_PrivateKeyBesidePublicKey(t *testing.T) {
	e, sec1 := newPrivateEnv(t)
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1 SEC-1", State: "open", Updated: t1, User: outsiderUser}))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "SEC-1 TM-1", State: "open", Updated: t2, User: outsiderUser}))
	pr := e.pr(t, 1)
	if _, ok := e.repo.LinkedBy(sec1, pr.ID); ok {
		t.Error("linked to the private task")
	}
	if _, ok := e.repo.LinkedBy(tm1, pr.ID); !ok {
		t.Error("not linked to the public task")
	}
	if got := e.occurred(map[task.ID]string{sec1: "SEC-1", tm1: "TM-1"}); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// リポジトリに書き込める作者の PR は、非公開のプロジェクトにも紐づき、作成の出来事を 1 つ出す。GitHub はトランザクションの
// 外で 1 回だけ読む。
func TestIngest_PrivateKeyFromWriterLinks(t *testing.T) {
	e, sec1 := newPrivateEnv(t)
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "SEC-1", State: "open", Updated: t1, User: writerUser}))
	if _, ok := e.repo.LinkedBy(sec1, e.pr(t, 1).ID); !ok {
		t.Fatal("not linked")
	}
	if got := e.occurred(map[task.ID]string{sec1: "SEC-1"}); !slices.Equal(got, []string{"SEC-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
	if len(e.tasks.Links()) != 1 || e.commentRequests(t) != 1 {
		t.Errorf("links = %+v, comments = %d", e.tasks.Links(), e.commentRequests(t))
	}
	if !slices.Equal(e.api.CollaboratorsRead, []string{"1:acct-a/x:alice"}) || e.api.CalledInTx {
		t.Errorf("collaborators read = %v, in tx = %v", e.api.CollaboratorsRead, e.api.CalledInTx)
	}
}

// 作者を確かめるのは、非公開のプロジェクトのキーに当たり、紐づけが変わりうるときだけ。作業するリポジトリの PR・公開の
// プロジェクトのキー・無いキー・手で外したタスクでは GitHub を呼ばない。
func TestIngest_AuthorCheckedOnlyWhenNeeded(t *testing.T) {
	e, sec1 := newPrivateEnv(t, 10)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "SEC-1 TM-1 XX-9", State: "open", Updated: t1, User: outsiderUser}))
	pr := e.pr(t, 1)
	if _, ok := e.repo.LinkedBy(sec1, pr.ID); !ok {
		t.Error("a pull request of the work repository was not linked")
	}
	e.repo.MarkUnlinked(sec1, pr.ID)
	e.keyLinks.SetPrivate(e.secret(t, sec1))
	e.push(t, "pull_request", prEvent(prFields{Action: "synchronize", Number: 1, Title: "SEC-1 TM-1 XX-9", State: "open", Updated: t2, User: outsiderUser}))
	if len(e.api.CollaboratorsRead) != 0 {
		t.Errorf("collaborators read = %v, want none", e.api.CollaboratorsRead)
	}
}

// secret はタスク id のプロジェクトを、紐づけの出来事から返す。
func (e ingestEnv) secret(t *testing.T, id task.ID) project.ID {
	t.Helper()
	for _, o := range e.tasks.Occurrences() {
		if o.Task == id {
			return o.Project
		}
	}
	t.Fatalf("no occurrence for %v", id)
	return project.ID{}
}

// すでに紐づいた PR は、作業するリポジトリから外れた・作者が書き込めなくなった後も、状態の変化を届け続ける(GitHub は
// 呼ばない)。種類の書き換えは新しい紐づけと同じに確かめ、書き込めない作者のものは変えない。
func TestIngest_LinkedPrivateTaskKeepsFollowing(t *testing.T) {
	e, sec1 := newPrivateEnv(t, 10)
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "SEC-1", State: "open", Updated: t1, User: outsiderUser}))
	e.keyLinks.SetPrivate(e.secret(t, sec1))
	e.push(t, "pull_request", prEvent(prFields{Action: "synchronize", Number: 1, Title: "SEC-1", State: "open", Updated: t1.Add(time.Second), User: outsiderUser}))
	if len(e.api.CollaboratorsRead) != 0 {
		t.Errorf("collaborators read = %v, want none while nothing changes", e.api.CollaboratorsRead)
	}
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "Refs SEC-1", State: "open", Updated: t2, User: outsiderUser}))
	e.push(t, "pull_request", prEvent(prFields{Action: "closed", Number: 1, Title: "Refs SEC-1", Merged: true, Updated: t3, User: outsiderUser}))
	if got := e.occurred(map[task.ID]string{sec1: "SEC-1"}); !slices.Equal(got, []string{"SEC-1:pull_request_opened", "SEC-1:pull_request_merged"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// 作者を確かめられない一時的な失敗では、紐づけも取りこぼしもせずに配信を失敗にし、試し直しで紐づける。
func TestIngest_PrivateKeyTransientFailureRetries(t *testing.T) {
	e, sec1 := newPrivateEnv(t)
	e.api.CollaboratorErr = fmt.Errorf("get collaborator: %w", appgithub.ErrTransient)
	e.deliver(t, "d", "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "SEC-1", State: "open", Updated: t1, User: writerUser}))
	e.drain(t)
	if d := e.state(t, "d"); d.Attempts != 1 || !d.ProcessedAt.IsZero() || !d.FailedAt.IsZero() {
		t.Fatalf("delivery = %+v, want waiting for a retry", d)
	}
	if _, ok := e.repo.PullRequest(e.ws, 10, 1); ok {
		t.Fatal("stored before the author was checked")
	}
	e.api.CollaboratorErr = nil
	*e.now = e.now.Add(time.Second)
	e.drain(t)
	if by, ok := e.repo.LinkedBy(sec1, e.pr(t, 1).ID); !ok || by != activity.ActorGitHub {
		t.Errorf("link after the retry = %v, %v", by, ok)
	}
	if got := e.occurred(map[task.ID]string{sec1: "SEC-1"}); !slices.Equal(got, []string{"SEC-1:pull_request_opened"}) {
		t.Errorf("occurrences = %v", got)
	}
}

// 試し直しても変わらない失敗(権限の不足・404)では、非公開のプロジェクトには紐づけず、ほかの取り込みは続ける。
func TestIngest_PrivateKeyPermanentFailureSkipsOnlyPrivate(t *testing.T) {
	for name, cause := range map[string]error{
		"403": fmt.Errorf("get collaborator: %w", appgithub.PermissionError{Needed: "metadata=read"}),
		"404": fmt.Errorf("get collaborator: %w", domain.ErrNotFound),
	} {
		t.Run(name, func(t *testing.T) {
			e, sec1 := newPrivateEnv(t)
			tm1 := e.tasks.AddTask(e.pid(), "TM-1")
			e.api.CollaboratorErr = cause
			e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "SEC-1 TM-1", State: "open", Updated: t1, User: writerUser}))
			pr := e.pr(t, 1)
			if _, ok := e.repo.LinkedBy(sec1, pr.ID); ok {
				t.Error("linked to the private task without checking the author")
			}
			if _, ok := e.repo.LinkedBy(tm1, pr.ID); !ok {
				t.Error("not linked to the public task")
			}
		})
	}
}

// Renovate の PR は、書き込める人に入らないので非公開のキーでは紐づかないが、自動修正がオンならキーの無い PR と同じに
// 保存する。
func TestIngest_PrivateKeyFromRenovateIsStoredUnlinked(t *testing.T) {
	e, _ := newPrivateEnv(t)
	e.autofix.Enable(e.ws, 10, t0)
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "SEC-1", State: "open", Updated: t1, User: renovateUser}))
	e.pr(t, 1)
	if len(e.tasks.Links()) != 0 || len(e.tasks.Occurrences()) != 0 {
		t.Errorf("links = %+v, occurrences = %+v", e.tasks.Links(), e.tasks.Occurrences())
	}
}

// failUntilLast は配信 id を、試行の間隔を進めながら最後の試行まで取り込む。
func (e ingestEnv) failUntilLast(t *testing.T, id string) {
	t.Helper()
	for i := range 4 {
		e.drain(t)
		if d := e.state(t, id); d.Attempts != i+1 || !d.ProcessedAt.IsZero() {
			t.Fatalf("after failure %d: attempts = %d, processed = %v", i+1, d.Attempts, d.ProcessedAt)
		}
		*e.now = e.now.Add(time.Minute)
	}
	e.drain(t)
	if d := e.state(t, id); d.ProcessedAt.IsZero() || !d.FailedAt.IsZero() {
		t.Fatalf("the last attempt gave up the delivery: processed = %v, failed = %v", d.ProcessedAt, d.FailedAt)
	}
}

// GitHub の一時的な失敗が最後の試行まで続いても、公開のタスクへの変化とコメントの依頼は、非公開のキーが無いときと同じに
// 残る。非公開のタスクには何も起きない。
func TestIngest_LastAttemptKeepsPublicChanges(t *testing.T) {
	down := fmt.Errorf("get collaborator: %w", appgithub.ErrTransient)
	fields := func(action string) prFields {
		return prFields{Action: action, Number: 1, Title: "TM-1 SEC-1", State: "open", Updated: t2, User: writerUser}
	}
	t.Run("opened", func(t *testing.T) {
		e, sec1 := newPrivateEnv(t)
		tm1 := e.tasks.AddTask(e.pid(), "TM-1")
		e.api.CollaboratorErr = down
		e.deliver(t, "d", "pull_request", prEvent(fields("opened")))
		e.failUntilLast(t, "d")
		if got := e.occurred(map[task.ID]string{tm1: "TM-1", sec1: "SEC-1"}); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
			t.Errorf("occurrences = %v", got)
		}
		if _, ok := e.repo.LinkedBy(sec1, e.pr(t, 1).ID); ok || e.commentRequests(t) != 1 {
			t.Errorf("linked to the private task = %v, comment requests = %d", ok, e.commentRequests(t))
		}
	})
	t.Run("closed", func(t *testing.T) {
		e, sec1 := newPrivateEnv(t)
		tm1 := e.tasks.AddTask(e.pid(), "TM-1")
		e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1, User: writerUser}))
		e.api.CollaboratorErr = down
		p := fields("closed")
		p.Merged = true
		e.deliver(t, "d", "pull_request", prEvent(p))
		e.failUntilLast(t, "d")
		want := []string{"TM-1:pull_request_opened", "TM-1:pull_request_merged"}
		if got := e.occurred(map[task.ID]string{tm1: "TM-1", sec1: "SEC-1"}); !slices.Equal(got, want) {
			t.Errorf("occurrences = %v, want %v", got, want)
		}
		if pr := e.pr(t, 1); !pr.State.IsMerged() {
			t.Errorf("state = %v, want merged", pr.State)
		}
	})
	t.Run("poll", func(t *testing.T) {
		e, sec1 := newPrivateEnv(t)
		tm1 := e.tasks.AddTask(e.pid(), "TM-1")
		e.api.CollaboratorErr = down
		e.deliver(t, "d", appgithub.PollEvent, writerPoll("TM-1 SEC-1"))
		e.failUntilLast(t, "d")
		if got := e.occurred(map[task.ID]string{tm1: "TM-1", sec1: "SEC-1"}); !slices.Equal(got, []string{"TM-1:pull_request_opened"}) {
			t.Errorf("occurrences = %v", got)
		}
	})
}

// writerPoll は書き込める作者が最近作った開いている PR 1 の、ポーリングの観測。
func writerPoll(title string) string {
	return mustJSON(appgithub.PollPayload{Announce: true, Observation: github.PullRequestObservation{
		Repository: 10, RepositoryName: "acct-a/x", Number: 1, Title: title, URL: "https://github.example/acct-a/x/pull/1",
		State: github.PRStateOpen, Author: github.Author{ID: writerID, Login: "alice"}, UpdatedAt: t2,
	}})
}

// 確かめられないまま取り込んだ書き込める作者の PR は、GitHub が戻った後の配信で非公開のタスクに紐づく。作成の出来事は、
// 公開のタスクで保存済みの PR なら edited でだけ、保存の無い PR なら最近作ったもののポーリングでも出る(README の説明)。
func TestIngest_LinksPrivateTaskAfterOutage(t *testing.T) {
	for name, tt := range map[string]struct {
		title, event, payload string
		opened, comments      int
	}{
		"保存済みに synchronize": {"TM-1 SEC-1", "pull_request", prEvent(prFields{Action: "synchronize", Number: 1, Title: "TM-1 SEC-1", State: "open", Updated: t2, User: writerUser}), 0, 1},
		"保存済みに edited":      {"TM-1 SEC-1", "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 SEC-1", State: "open", Updated: t2, User: writerUser}), 1, 1},
		"保存済みに poll":        {"TM-1 SEC-1", appgithub.PollEvent, writerPoll("TM-1 SEC-1"), 0, 1},
		"保存なしに synchronize": {"SEC-1", "pull_request", prEvent(prFields{Action: "synchronize", Number: 1, Title: "SEC-1", State: "open", Updated: t2, User: writerUser}), 0, 1},
		"保存なしに poll":        {"SEC-1", appgithub.PollEvent, writerPoll("SEC-1"), 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			e, sec1 := newPrivateEnv(t)
			e.tasks.AddTask(e.pid(), "TM-1")
			e.api.CollaboratorErr = fmt.Errorf("get collaborator: %w", appgithub.ErrTransient)
			e.deliver(t, "d", "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: tt.title, State: "open", Updated: t1, User: writerUser}))
			e.failUntilLast(t, "d")
			e.api.CollaboratorErr = nil
			e.push(t, tt.event, tt.payload)
			if _, ok := e.repo.LinkedBy(sec1, e.pr(t, 1).ID); !ok {
				t.Fatal("not linked after the outage")
			}
			if n := openedCount(e, sec1); n != tt.opened || e.commentRequests(t) != tt.comments {
				t.Errorf("opened = %d, comment requests = %d; want %d, %d", n, e.commentRequests(t), tt.opened, tt.comments)
			}
		})
	}
}

// 作者の確認が期限を過ぎたら、一時的な失敗として試し直す(列の後ろの配信を長く待たせない)。
func TestIngest_AuthorCheckTimesOut(t *testing.T) {
	defer appgithub.SetAuthorCheckTimeout(10 * time.Millisecond)()
	e, _ := newPrivateEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.api.CollaboratorHang = true
	e.deliver(t, "slow", "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "SEC-1", State: "open", Updated: t1, User: writerUser}))
	e.deliver(t, "next", "pull_request", prEvent(prFields{Action: "opened", Number: 2, Title: "TM-1", State: "open", Updated: t1}))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if n, err := e.ingestor.Drain(ctx); err != nil || n != 1 {
		t.Fatalf("drain = %d, %v; want only the next delivery", n, err)
	}
	if d := e.state(t, "slow"); d.Attempts != 1 || !d.ProcessedAt.IsZero() {
		t.Errorf("slow delivery: attempts = %d, processed = %v; want one failure", d.Attempts, d.ProcessedAt)
	}
}

// 確認が 1 度期限を過ぎたら、同じ回の残りの確認は GitHub を呼ばずに失敗にし、確認の要らない配信は同じ回に処理する。次の回では
// また呼ぶ。
func TestIngest_AuthorCheckTimesOutOncePerDrain(t *testing.T) {
	defer appgithub.SetAuthorCheckTimeout(10 * time.Millisecond)()
	e, _ := newPrivateEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.api.CollaboratorHang = true
	for n := 1; n <= 3; n++ {
		e.deliver(t, fmt.Sprintf("slow%d", n), "pull_request", prEvent(prFields{Action: "opened", Number: n, Title: "SEC-1", State: "open", Updated: t1, User: writerUser}))
	}
	e.deliver(t, "next", "pull_request", prEvent(prFields{Action: "opened", Number: 4, Title: "TM-1", State: "open", Updated: t1}))
	if n := e.drain(t); n != 1 || e.state(t, "next").ProcessedAt.IsZero() {
		t.Errorf("processed %d, want only the next delivery", n)
	}
	if n := len(e.api.CollaboratorsRead); n != 1 {
		t.Errorf("github was called %d times in a drain, want 1", n)
	}
	for n := 1; n <= 3; n++ {
		if d := e.state(t, fmt.Sprintf("slow%d", n)); d.Attempts != 1 || !d.ProcessedAt.IsZero() {
			t.Errorf("slow%d: attempts = %d, processed = %v; want one failure", n, d.Attempts, d.ProcessedAt)
		}
	}
	e.api.CollaboratorHang = false
	*e.now = e.now.Add(time.Second)
	if n := e.drain(t); n != 3 {
		t.Errorf("the next drain processed %d, want 3", n)
	}
}

// 最後の試行の途中で worker が止まったら、書き込めないとはみなさず、試行の回数も使わずに次の回へ残す。
func TestIngest_StopDuringLastAuthorCheck(t *testing.T) {
	e, _ := newPrivateEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.api.CollaboratorErr = fmt.Errorf("get collaborator: %w", appgithub.ErrTransient)
	e.deliver(t, "d", "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1 SEC-1", State: "open", Updated: t1, User: writerUser}))
	for range 4 {
		e.drain(t)
		*e.now = e.now.Add(time.Minute)
	}
	ctx, cancel := context.WithCancel(t.Context())
	e.api.CollaboratorHang, e.api.OnCall = true, cancel
	if _, err := e.ingestor.Drain(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("drain err = %v, want canceled", err)
	}
	if d := e.state(t, "d"); d.Attempts != 4 || !d.ProcessedAt.IsZero() || !d.FailedAt.IsZero() {
		t.Errorf("attempts = %d, processed = %v, failed = %v; want untouched", d.Attempts, d.ProcessedAt, d.FailedAt)
	}
}

// 作者の無い配信(user が null)では、保存した作者で確かめる。
func TestIngest_AuthorlessDeliveryUsesStoredAuthor(t *testing.T) {
	e, sec1 := newPrivateEnv(t)
	e.tasks.AddTask(e.pid(), "TM-1")
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1, User: writerUser}))
	e.push(t, "pull_request", prEvent(prFields{Action: "edited", Number: 1, Title: "TM-1 SEC-1", State: "open", Updated: t2}))
	if _, ok := e.repo.LinkedBy(sec1, e.pr(t, 1).ID); !ok {
		t.Error("not linked by the stored author")
	}
}
