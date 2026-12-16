package agentrun_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
)

func TestNewQuestionOptions(t *testing.T) {
	for _, raw := range [][]string{nil, {}} {
		if got, err := agentrun.NewQuestionOptions(raw); err != nil || len(got) != 0 {
			t.Errorf("NewQuestionOptions(%#v) = %#v, %v, want empty", raw, got, err)
		}
	}
	got, err := agentrun.NewQuestionOptions([]string{" はい ", "いいえ"})
	if want := []string{"はい", "いいえ"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("trim = %#v, %v, want %#v", got, err, want)
	}
	ok := [][]string{
		{strings.Repeat("あ", 80), "b"},
		{"1", "2", "3", "4", "5"},
	}
	for _, raw := range ok {
		if _, err := agentrun.NewQuestionOptions(raw); err != nil {
			t.Errorf("NewQuestionOptions(%q) err = %v, want nil", raw, err)
		}
	}
	bad := map[string][]string{
		"one":       {"はい"},
		"six":       {"1", "2", "3", "4", "5", "6"},
		"blank":     {"はい", "  "},
		"81 chars":  {strings.Repeat("あ", 81), "b"},
		"newline":   {"は\nい", "いいえ"},
		"duplicate": {"はい", " はい"},
		"mention":   {"<@agent:" + uuid.NewString() + ">", "いいえ"},
	}
	for name, raw := range bad {
		if _, err := agentrun.NewQuestionOptions(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}
}

var t0 = time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)

func startedRun(t *testing.T) agentrun.Run {
	t.Helper()
	r, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	started, err := r.Start(t0)
	if err != nil {
		t.Fatal(err)
	}
	return started
}

func TestOverdue_ExcludesReplyWait(t *testing.T) {
	r := startedRun(t)
	waiting, err := r.WaitForReply(agentrun.ReplyWait{StepSeq: 2, ToolUseID: "toolu_q", CommentID: comment.NewID(), Since: t0.Add(30 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if waiting.Overdue(t0.Add(240 * time.Hour)) {
		t.Error("a run waiting for a reply must never be overdue")
	}
	resumed, err := waiting.ResumeFromReply(t0.Add(3*time.Hour + 30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Waited != 3*time.Hour {
		t.Fatalf("Waited = %v, want 3h", resumed.Waited)
	}
	if resumed.Overdue(t0.Add(4*time.Hour + 59*time.Minute)) {
		t.Error("4:59 should not be overdue")
	}
	if !resumed.Overdue(t0.Add(5 * time.Hour)) {
		t.Error("5:00 should be overdue")
	}
}

func TestOverdue_IncludesCIWait(t *testing.T) {
	r := startedRun(t)
	waiting, err := r.WaitForCI(agentrun.CIWait{SHA: "abc", Since: t0.Add(30 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := waiting.ResumeFromCI(agentrun.CIPassed)
	if err != nil {
		t.Fatal(err)
	}
	if !resumed.Overdue(t0.Add(2 * time.Hour)) {
		t.Error("CI wait must count toward the limit")
	}
}

func TestWaitForReply_States(t *testing.T) {
	w := agentrun.ReplyWait{StepSeq: 1, ToolUseID: "toolu_q", CommentID: comment.NewID(), Since: t0}
	queued, _, _ := newRun(t, agentrun.DefaultTokenLimit())
	running := startedRun(t)
	ci, err := running.WaitForCI(agentrun.CIWait{SHA: "abc", Since: t0})
	if err != nil {
		t.Fatal(err)
	}
	ended, err := running.End(agentrun.ReasonCompleted, t0)
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]agentrun.Run{"queued": queued, "waiting_ci": ci, "ended": ended} {
		if _, err := r.WaitForReply(w); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("%s: err = %v, want ErrConflict", name, err)
		}
	}

	waiting, err := running.WaitForReply(w)
	if err != nil {
		t.Fatal(err)
	}
	if !waiting.State.IsWaitingReply() || !waiting.State.IsActive() || waiting.ReplyWait != w {
		t.Errorf("waiting = %+v", waiting)
	}
	if _, err := waiting.WaitForReply(w); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("waiting again: err = %v, want ErrConflict", err)
	}
	if _, err := running.ResumeFromReply(t0); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("resume a running run: err = %v, want ErrConflict", err)
	}
	if !waiting.AwaitsReplyTo(w.CommentID) || waiting.AwaitsReplyTo(comment.NewID()) || running.AwaitsReplyTo(w.CommentID) {
		t.Error("AwaitsReplyTo is wrong")
	}

	end, err := waiting.End(agentrun.ReasonCanceledByUser, t0)
	if err != nil {
		t.Fatal(err)
	}
	if end.ReplyWait != (agentrun.ReplyWait{}) {
		t.Errorf("ReplyWait after End = %+v, want zero", end.ReplyWait)
	}
}

// 時計が戻っていても、Waited は減らない。
func TestResumeFromReply_ClockGoingBackwards(t *testing.T) {
	waiting, err := startedRun(t).WaitForReply(agentrun.ReplyWait{CommentID: comment.NewID(), Since: t0.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	waiting.Waited = time.Minute
	resumed, err := waiting.ResumeFromReply(t0)
	if err != nil || resumed.Waited != time.Minute {
		t.Errorf("Waited = %v, %v, want 1m", resumed.Waited, err)
	}
}

func TestSourceReply(t *testing.T) {
	got, err := agentrun.ParseSource("reply")
	if err != nil || !got.IsReply() || agentrun.SourceComment.IsReply() {
		t.Errorf("ParseSource(reply) = %q, %v", got, err)
	}
	if got, err := agentrun.ParseState("waiting_reply"); err != nil || !got.IsWaitingReply() {
		t.Errorf("ParseState(waiting_reply) = %q, %v", got, err)
	}
}
