package appgithub_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

const commentPublicURL = "https://relaydesk.example"

// commentEnv は取り込みの環境に、Webhook の opened で TM-1 に紐づいた PR #1 と、その依頼を置いたもの。
type commentEnv struct {
	ingestEnv
	commenter *appgithub.Commenter
	prID      github.PullRequestID
	key       task.Key
	tm1       task.ID
}

func newCommentEnv(t *testing.T) commentEnv {
	t.Helper()
	e := commentEnv{ingestEnv: newIngestEnv(t)}
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	key, err := task.ParseKey("TM-1")
	if err != nil {
		t.Fatal(err)
	}
	e.key, e.tm1 = key, tm1
	e.repo.SetTaskKey(tm1, key)
	e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: 1, Title: "TM-1", State: "open", Updated: t1}))
	e.prID = e.pr(t, 1).ID
	e.commenter = appgithub.NewCommenter(e.repo, githubtest.Resolver{Apps: e.repo, API: e.api}, commentPublicURL, func() time.Time { return *e.now })
	return e
}

func (e commentEnv) flush(t *testing.T) int {
	t.Helper()
	n, err := e.commenter.Flush(context.Background())
	if err != nil {
		t.Fatalf("flush: %v", err)
	}
	if e.api.CalledInTx {
		t.Error("GitHub API was called inside a transaction")
	}
	return n
}

// request は PR #1 の積まれた依頼を返す。
func (e commentEnv) request(t *testing.T) appgithub.CommentRequest {
	t.Helper()
	for _, c := range e.repo.CommentRequests() {
		if c.PullRequest == e.prID {
			return c.CommentRequest
		}
	}
	t.Fatal("no comment request for #1")
	return appgithub.CommentRequest{}
}

func (e commentEnv) commentID(t *testing.T) int64 {
	t.Helper()
	p, err := e.repo.FindPullRequest(context.Background(), e.prID)
	if err != nil {
		t.Fatal(err)
	}
	return p.CommentID
}

func (e commentEnv) wantBody() string {
	return github.RenderLinkComment(commentPublicURL, e.ws, []github.CommentLink{{Key: e.key, Kind: github.LinkCloses}})
}

// 依頼があればコメントを作り、その ID を保存して依頼を消す。本文は RenderLinkComment の文面。
func TestCommenter_Creates(t *testing.T) {
	e := newCommentEnv(t)
	if n := e.flush(t); n != 1 {
		t.Errorf("flushed = %d, want 1", n)
	}
	want := githubtest.CommentWrite{Installation: 1, FullName: "acct-a/x", Number: 1, CommentID: 1000, Body: e.wantBody()}
	if got := e.api.CreatedComments; len(got) != 1 || got[0] != want {
		t.Fatalf("created = %+v, want %+v", got, want)
	}
	if id := e.commentID(t); id != 1000 {
		t.Errorf("comment id = %d, want 1000", id)
	}
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
}

// コメントの ID があれば、作らずに書き換える。
func TestCommenter_Updates(t *testing.T) {
	e := newCommentEnv(t)
	if err := e.repo.SavePullRequestComment(context.Background(), e.prID, 55); err != nil {
		t.Fatal(err)
	}
	e.flush(t)
	want := githubtest.CommentWrite{Installation: 1, FullName: "acct-a/x", CommentID: 55, Body: e.wantBody()}
	if got := e.api.UpdatedComments; len(got) != 1 || got[0] != want {
		t.Fatalf("updated = %+v, want %+v", got, want)
	}
	if len(e.api.CreatedComments) != 0 || e.commentID(t) != 55 {
		t.Errorf("created = %+v, comment id = %d", e.api.CreatedComments, e.commentID(t))
	}
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
}

// 書き換えようとしたコメントが消えていれば(404)、作り直して ID を置き換える。
func TestCommenter_UpdateNotFoundRecreates(t *testing.T) {
	e := newCommentEnv(t)
	if err := e.repo.SavePullRequestComment(context.Background(), e.prID, 55); err != nil {
		t.Fatal(err)
	}
	e.api.UpdateCommentErr = fmt.Errorf("%w: comment", domain.ErrNotFound)
	e.flush(t)
	if got := e.api.CreatedComments; len(got) != 1 || got[0].Body != e.wantBody() {
		t.Fatalf("created = %+v", got)
	}
	if id := e.commentID(t); id != 1000 {
		t.Errorf("comment id = %d, want 1000", id)
	}
}

// コメントの ID の無い PR は、書く前に紐づけが全て外れていて、PR にこの App の relaydesk のコメントも無ければ、何も
// 書かずに依頼を消す(「ありません」のコメントを新しく作らない)。
func TestCommenter_NoLinksWithoutCommentFinishes(t *testing.T) {
	e := newCommentEnv(t)
	e.repo.MarkUnlinked(e.tm1, e.prID)
	e.flush(t)
	if len(e.api.CreatedComments) != 0 || len(e.api.UpdatedComments) != 0 {
		t.Errorf("created = %+v, updated = %+v, want none", e.api.CreatedComments, e.api.UpdatedComments)
	}
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
	if id := e.commentID(t); id != 0 {
		t.Errorf("comment id = %d, want 0", id)
	}
}

// コメントを作った後に ID を保存できず、試し直す前に紐づけが全て外れても、PR に残ったこの App の relaydesk のコメントを
// 「ありません」の文面に書き換えて ID を保存する(古いリンクを残さない)。
func TestCommenter_NoLinksRewritesExistingComment(t *testing.T) {
	e := newCommentEnv(t)
	e.repo.MarkUnlinked(e.tm1, e.prID)
	e.api.LinkCommentID = 77
	if n := e.flush(t); n != 1 {
		t.Errorf("flushed = %d, want 1", n)
	}
	if len(e.api.CreatedComments) != 0 {
		t.Errorf("created = %+v, want none", e.api.CreatedComments)
	}
	want := githubtest.CommentWrite{Installation: 1, FullName: "acct-a/x", CommentID: 77, Body: github.RenderLinkComment(commentPublicURL, e.ws, nil)}
	if got := e.api.UpdatedComments; len(got) != 1 || got[0] != want {
		t.Fatalf("updated = %+v, want %+v", got, want)
	}
	if id := e.commentID(t); id != 77 {
		t.Errorf("comment id = %d, want 77", id)
	}
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
}

// 1 回の Flush は、始めてから 5 秒を過ぎたら次の依頼を取らない(残りは次の Flush で書く)。
func TestCommenter_StopsAfterBudget(t *testing.T) {
	e := newCommentEnv(t)
	for _, n := range []int{2, 3} {
		e.push(t, "pull_request", prEvent(prFields{Action: "opened", Number: n, Title: "TM-1", State: "open", Updated: t1}))
	}
	if got := e.repo.CommentRequests(); len(got) != 3 {
		t.Fatalf("requests = %d, want 3", len(got))
	}
	// GitHub の呼び出し(コメントの一覧と作成)のたびに 1.5 秒、依頼 1 件で 3 秒かかる。
	e.api.OnCall = func() { *e.now = e.now.Add(1500 * time.Millisecond) }
	if n := e.flush(t); n != 2 {
		t.Errorf("flushed = %d, want 2", n)
	}
	if got := e.repo.CommentRequests(); len(got) != 1 {
		t.Errorf("requests left = %d, want 1", len(got))
	}
	if n := e.flush(t); n != 1 {
		t.Errorf("second flush = %d, want 1", n)
	}
}

// GitHub が受け付けなければ(ErrRejected)、試し直さずに依頼を消す。ID は 0 のまま。
func TestCommenter_RejectedDrops(t *testing.T) {
	e := newCommentEnv(t)
	e.api.CreateCommentErr = fmt.Errorf("%w: 403", github.ErrRejected)
	e.flush(t)
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
	if id := e.commentID(t); id != 0 {
		t.Errorf("comment id = %d, want 0", id)
	}
}

// コメントを作ろうとして 404(PR が無い)なら、試し直さずに依頼を消す。ID は 0 のまま。
func TestCommenter_CreateNotFoundDrops(t *testing.T) {
	e := newCommentEnv(t)
	e.api.CreateCommentErr = fmt.Errorf("%w: pull request", domain.ErrNotFound)
	e.flush(t)
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
	if id := e.commentID(t); id != 0 {
		t.Errorf("comment id = %d, want 0", id)
	}
}

// ID を保存する前に止まっていても、PR にこの App の relaydesk のコメントがあれば、作らずにそれを書き換えて ID を保存する。
func TestCommenter_ReusesExistingComment(t *testing.T) {
	e := newCommentEnv(t)
	e.api.LinkCommentID = 77
	if n := e.flush(t); n != 1 {
		t.Errorf("flushed = %d, want 1", n)
	}
	if len(e.api.CreatedComments) != 0 {
		t.Errorf("created = %+v, want none", e.api.CreatedComments)
	}
	if got := e.api.LinkCommentReads; len(got) != 1 || got[0] != "1:acct-a/x#1" {
		t.Errorf("link comment reads = %v, want [1:acct-a/x#1]", got)
	}
	want := githubtest.CommentWrite{Installation: 1, FullName: "acct-a/x", CommentID: 77, Body: e.wantBody()}
	if got := e.api.UpdatedComments; len(got) != 1 || got[0] != want {
		t.Fatalf("updated = %+v, want %+v", got, want)
	}
	if id := e.commentID(t); id != 77 {
		t.Errorf("comment id = %d, want 77", id)
	}
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
}

// 保存済みの ID のコメントが消えていても(書き換えで 404)、PR にこの App の relaydesk のコメントが別にあれば、作らずに
// それを書き換えて ID を置き換える。
func TestCommenter_UpdateNotFoundReusesExistingComment(t *testing.T) {
	e := newCommentEnv(t)
	if err := e.repo.SavePullRequestComment(context.Background(), e.prID, 55); err != nil {
		t.Fatal(err)
	}
	e.api.UpdateCommentErrs = map[int64]error{55: fmt.Errorf("%w: comment", domain.ErrNotFound)}
	e.api.LinkCommentID = 77
	e.flush(t)
	if len(e.api.CreatedComments) != 0 {
		t.Errorf("created = %+v, want none", e.api.CreatedComments)
	}
	want := githubtest.CommentWrite{Installation: 1, FullName: "acct-a/x", CommentID: 77, Body: e.wantBody()}
	if got := e.api.UpdatedComments; len(got) != 1 || got[0] != want {
		t.Fatalf("updated = %+v, want %+v", got, want)
	}
	if id := e.commentID(t); id != 77 {
		t.Errorf("comment id = %d, want 77", id)
	}
}

// PR のコメントの一覧が 404 以外で失敗したら、作らずに attempts を 1 にして試し直す(コメントを 2 つにしない)。
func TestCommenter_FindLinkCommentErrorRetries(t *testing.T) {
	e := newCommentEnv(t)
	e.api.LinkCommentErr = errors.New("boom")
	e.flush(t)
	if len(e.api.CreatedComments) != 0 {
		t.Errorf("created = %+v, want none", e.api.CreatedComments)
	}
	if got := e.repo.CommentRequests(); len(got) != 1 || got[0].Attempts != 1 {
		t.Errorf("requests = %+v, want attempts 1", got)
	}
}

// 一時的な失敗では attempts を 1 にして残し、次の時刻(2 分後)まで Flush しても GitHub を呼ばない。次の時刻が来たら
// 書く。
func TestCommenter_TransientRetries(t *testing.T) {
	e := newCommentEnv(t)
	e.api.CreateCommentErr = errors.New("boom")
	e.flush(t)
	got := e.repo.CommentRequests()
	if len(got) != 1 || got[0].Attempts != 1 || !got[0].NextAttemptAt.Equal(e.now.Add(2*time.Minute)) {
		t.Fatalf("requests = %+v, want attempts 1 at +2m", got)
	}
	calls := e.api.Calls
	*e.now = e.now.Add(time.Minute)
	if n := e.flush(t); n != 0 || e.api.Calls != calls {
		t.Fatalf("flushed %d before the next time, calls %d -> %d", n, calls, e.api.Calls)
	}
	e.api.CreateCommentErr = nil
	*e.now = e.now.Add(time.Minute)
	if n := e.flush(t); n != 1 || len(e.api.CreatedComments) != 1 {
		t.Errorf("flushed = %d, created = %+v", n, e.api.CreatedComments)
	}
}

// 10 回目の失敗で諦めて依頼を消す。
func TestCommenter_GivesUpAtTenthAttempt(t *testing.T) {
	e := newCommentEnv(t)
	if err := e.repo.RetryCommentRequest(context.Background(), e.request(t), 9, *e.now); err != nil {
		t.Fatal(err)
	}
	e.api.CreateCommentErr = errors.New("boom")
	e.flush(t)
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
}

// 次の時刻の間隔は 2^attempts 分で、1 時間で頭打ちになる。
func TestCommenter_BackoffCapped(t *testing.T) {
	e := newCommentEnv(t)
	if err := e.repo.RetryCommentRequest(context.Background(), e.request(t), 7, *e.now); err != nil {
		t.Fatal(err)
	}
	e.api.CreateCommentErr = errors.New("boom")
	e.flush(t)
	got := e.repo.CommentRequests()
	if len(got) != 1 || got[0].Attempts != 8 || !got[0].NextAttemptAt.Equal(e.now.Add(time.Hour)) {
		t.Errorf("requests = %+v, want attempts 8 at +1h", got)
	}
}

// owner(大文字小文字を区別しない)のインストールを使う。インストールが無い・PR が無ければ、GitHub を呼ばずに依頼を消す。
func TestCommenter_Installation(t *testing.T) {
	e := newCommentEnv(t)
	ctx := context.Background()
	if err := e.repo.FinishCommentRequest(ctx, e.request(t)); err != nil {
		t.Fatal(err)
	}
	upper := github.PullRequest{
		ID: github.PullRequestID(uuid.New()), WorkspaceID: e.ws, Repository: 10, RepositoryName: "ACCT-A/x", Number: 2, State: github.PRStateOpen,
	}
	other := github.PullRequest{
		ID: github.PullRequestID(uuid.New()), WorkspaceID: e.ws, Repository: 20, RepositoryName: "acct-z/y", Number: 3, State: github.PRStateOpen,
	}
	e.repo.SeedPullRequest(upper)
	e.repo.SeedPullRequest(other)
	if err := e.repo.Tx().InTx(ctx, func(ctx context.Context) error {
		for _, id := range []github.PullRequestID{upper.ID, other.ID} {
			if _, err := e.repo.Link(ctx, e.ws, e.tm1, id, activity.ActorUser, github.LinkCloses); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []github.PullRequestID{upper.ID, other.ID, github.PullRequestID(uuid.New())} {
		if err := e.repo.RequestComment(ctx, e.ws, id, *e.now); err != nil {
			t.Fatal(err)
		}
	}
	e.flush(t)
	if got := e.api.CreatedComments; len(got) != 1 || got[0].Installation != 1 || got[0].FullName != "ACCT-A/x" || got[0].Number != 2 {
		t.Errorf("created = %+v, want one for ACCT-A/x#2", got)
	}
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
}

// GitHub に書いている間に依頼が積み直されたら(紐づけが変わった)、書き終えても依頼を消さず、次の Flush で書き直す。
func TestCommenter_KeepsRequestRequeuedDuringWrite(t *testing.T) {
	e := newCommentEnv(t)
	requeue := func() {
		if err := e.repo.RequestComment(context.Background(), e.ws, e.prID, e.now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	e.api.OnCall = requeue
	if n := e.flush(t); n != 1 || len(e.api.CreatedComments) != 1 {
		t.Fatalf("flushed = %d, created = %+v", n, e.api.CreatedComments)
	}
	if got := e.repo.CommentRequests(); len(got) != 1 || got[0].Attempts != 0 {
		t.Fatalf("requests = %+v, want the re-queued one", got)
	}
	e.api.OnCall = nil
	*e.now = e.now.Add(time.Second)
	e.flush(t)
	if got := e.api.UpdatedComments; len(got) != 1 || got[0].CommentID != 1000 {
		t.Errorf("updated = %+v, want the created comment rewritten", got)
	}
	if got := e.repo.CommentRequests(); len(got) != 0 {
		t.Errorf("requests = %+v, want none", got)
	}
}

// 失敗している間に積み直されたら、失敗の回数を上書きしない。
func TestCommenter_FailureKeepsRequeuedRequest(t *testing.T) {
	e := newCommentEnv(t)
	e.api.CreateCommentErr = errors.New("boom")
	e.api.OnCall = func() {
		if err := e.repo.RequestComment(context.Background(), e.ws, e.prID, e.now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	e.flush(t)
	got := e.repo.CommentRequests()
	if len(got) != 1 || got[0].Attempts != 0 || !got[0].NextAttemptAt.Equal(e.now.Add(time.Second)) {
		t.Errorf("requests = %+v, want the re-queued one untouched", got)
	}
}

// リポジトリの名前の無い PR は owner が分からないので、GitHub を呼ばずに依頼を消す。
func TestCommenter_NoRepositoryNameDrops(t *testing.T) {
	e := newCommentEnv(t)
	ctx := context.Background()
	if err := e.repo.FinishCommentRequest(ctx, e.request(t)); err != nil {
		t.Fatal(err)
	}
	p := github.PullRequest{ID: github.PullRequestID(uuid.New()), WorkspaceID: e.ws, Repository: 10, Number: 2, State: github.PRStateOpen}
	e.repo.SeedPullRequest(p)
	if err := e.repo.RequestComment(ctx, e.ws, p.ID, *e.now); err != nil {
		t.Fatal(err)
	}
	e.flush(t)
	if e.api.Calls != 0 || len(e.repo.CommentRequests()) != 0 {
		t.Errorf("calls = %d, requests = %+v", e.api.Calls, e.repo.CommentRequests())
	}
}

// フェイクの SavePullRequest も実装と同じく、すでにある PR の CommentID を書き換えない。
func TestFakeRepo_SavePullRequestKeepsCommentID(t *testing.T) {
	e := newCommentEnv(t)
	if err := e.repo.SavePullRequestComment(context.Background(), e.prID, 55); err != nil {
		t.Fatal(err)
	}
	p := e.pr(t, 1)
	p.CommentID, p.Title = 0, "更新"
	if err := e.repo.Tx().InTx(context.Background(), func(ctx context.Context) error { return e.repo.SavePullRequest(ctx, p) }); err != nil {
		t.Fatal(err)
	}
	if got := e.pr(t, 1); got.CommentID != 55 || got.Title != "更新" {
		t.Errorf("after save = %+v", got)
	}
}
