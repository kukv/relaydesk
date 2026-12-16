package appagentrun_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// findOnlyRuns は Find だけを持つ run の Repository。
type findOnlyRuns struct {
	appagentrun.Repository
	runs map[agentrun.ID]agentrun.Run
	err  error
}

func (f findOnlyRuns) Find(_ context.Context, id agentrun.ID) (agentrun.Run, error) {
	if f.err != nil {
		return agentrun.Run{}, f.err
	}
	r, ok := f.runs[id]
	if !ok {
		return agentrun.Run{}, domain.ErrNotFound
	}
	return r, nil
}

// 終わった run と見つからない run の作業場所を消し、実行中の run の作業場所は残す。
func TestSweep_RemovesEndedAndUnknown(t *testing.T) {
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	newRun := func() agentrun.Run {
		r := agentrun.New(task.Task{}, agent.Agent{}, user.ID{}, agentrun.DefaultTokenLimit(), agentrun.Override{})
		r, err := r.Start(now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	running := newRun()
	ended, err := newRun().End(agentrun.ReasonCompleted, now)
	if err != nil {
		t.Fatal(err)
	}
	unknown := agentrun.NewID()
	sb := &fakeSandbox{listed: []agentrun.ID{running.ID, ended.ID, unknown}}
	runs := findOnlyRuns{runs: map[agentrun.ID]agentrun.Run{running.ID: running, ended.ID: ended}}

	appagentrun.NewSweeper(sb, runs).Sweep(context.Background())

	if got, want := sb.Removed(), []agentrun.ID{ended.ID, unknown}; !slices.Equal(got, want) {
		t.Errorf("removed = %v, want %v", got, want)
	}
}

// run を読めない(ErrNotFound 以外の失敗)ときは、作業場所を残す(次の回に任せる)。
func TestSweep_KeepsPodWhenFindFails(t *testing.T) {
	sb := &fakeSandbox{listed: []agentrun.ID{agentrun.NewID()}}
	runs := findOnlyRuns{err: errors.New("connection refused")}

	appagentrun.NewSweeper(sb, runs).Sweep(context.Background())

	if got := sb.Removed(); len(got) != 0 {
		t.Errorf("removed = %v, want none", got)
	}
}

// 確認待ちの run の作業場所は消し(待ちに入るときに消し損ねたもの)、CI 待ちの run の作業場所は残す。
func TestSweep_RemovesWaitingReply(t *testing.T) {
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	newRun := func() agentrun.Run {
		r, err := agentrun.New(task.Task{}, agent.Agent{}, user.ID{}, agentrun.DefaultTokenLimit(), agentrun.Override{}).Start(now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	reply, err := newRun().WaitForReply(agentrun.ReplyWait{StepSeq: 1, ToolUseID: "tu1", Since: now})
	if err != nil {
		t.Fatal(err)
	}
	ci, err := newRun().WaitForCI(agentrun.CIWait{StepSeq: 1, ToolUseID: "tu1", SHA: ciSHA, Since: now})
	if err != nil {
		t.Fatal(err)
	}
	sb := &fakeSandbox{listed: []agentrun.ID{ci.ID, reply.ID}}
	runs := findOnlyRuns{runs: map[agentrun.ID]agentrun.Run{reply.ID: reply, ci.ID: ci}}

	appagentrun.NewSweeper(sb, runs).Sweep(context.Background())

	if got, want := sb.Removed(), []agentrun.ID{reply.ID}; !slices.Equal(got, want) {
		t.Errorf("removed = %v, want %v", got, want)
	}
}
