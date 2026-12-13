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
}

func newCommentEnv(t *testing.T) commentEnv {
	t.Helper()
	e := commentEnv{ingestEnv: newIngestEnv(t)}
	tm1 := e.tasks.AddTask(e.pid(), "TM-1")
	key, err := task.ParseKey("TM-1")
	if err != nil {
		t.Fatal(err)
	}
	e.key = key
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
	if err := e.repo.RetryCommentRequest(context.Background(), e.prID, 9, *e.now); err != nil {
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
	if err := e.repo.RetryCommentRequest(context.Background(), e.prID, 7, *e.now); err != nil {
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
	if err := e.repo.FinishCommentRequest(ctx, e.prID); err != nil {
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
