package apptask_test

import (
	"context"
	"errors"
	"testing"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

func (e pgEnv) setStatus(t *testing.T, id task.ID, sid status.ID) {
	t.Helper()
	if _, err := e.tasks.Update(context.Background(), e.owner.ID, e.ws, id, apptask.Patch{Fields: apptask.Fields{Status: sid, SetStatus: true}}); err != nil {
		t.Fatal(err)
	}
}

func (e pgEnv) block(t *testing.T, blocker, blocked task.ID) {
	t.Helper()
	if _, err := e.tasks.AddRelation(context.Background(), e.owner.ID, e.ws, blocker, blocked, task.RelationBlocks); err != nil {
		t.Fatal(err)
	}
}

// 前提のステータスの分類が「完了」のときだけ、終わっていない前提にならない。キャンセルのときだけ Canceled が立つ。
func TestOpenBlockersAsAgent_Categories(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	parent := e.create(t, "親")
	child := e.createChild(t, "子", parent.ID)
	blocker := e.create(t, "前提")
	e.block(t, blocker.ID, child.ID)
	_, ra := e.agentRun(t, child)
	set, err := e.deps.Statuses.LoadSet(ctx, e.ownerScope().Workspace())
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []status.Category{
		status.CategoryBacklog, status.CategoryNotStarted, status.CategoryInProgress, status.CategoryOnHold,
		status.CategoryInReview, status.CategoryDone, status.CategoryCanceled,
	} {
		st := set.DefaultOf(c)
		e.setStatus(t, blocker.ID, st.ID)
		got, err := e.tasks.OpenBlockersAsAgent(ctx, ra)
		if err != nil {
			t.Fatalf("%s: %v", c, err)
		}
		if c.IsDone() {
			if got.Any() {
				t.Errorf("%s: Any = true, got %+v", c, got)
			}
			continue
		}
		if len(got.Same) != 1 || got.Others != 0 {
			t.Fatalf("%s: got %+v, want 1 same", c, got)
		}
		o := got.Same[0]
		if o.Key.String() != "TM-3" || o.Title != blocker.Title || o.Status != st.Name {
			t.Errorf("%s: blocker = %+v", c, o)
		}
		if got.Canceled != c.IsCanceled() {
			t.Errorf("%s: Canceled = %v", c, got.Canceled)
		}
		if !got.Any() {
			t.Errorf("%s: Any = false", c)
		}
	}
}

// 終わっていない前提だけが残り、番号順に並ぶ。
func TestOpenBlockersAsAgent_OnlyRemaining(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	parent := e.create(t, "親")
	child := e.createChild(t, "子", parent.ID)
	b1 := e.create(t, "前提1")
	b2 := e.create(t, "前提2")
	e.block(t, b2.ID, child.ID) // 関連を作る順は番号と逆
	e.block(t, b1.ID, child.ID)
	_, ra := e.agentRun(t, child)

	got, err := e.tasks.OpenBlockersAsAgent(ctx, ra)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Same) != 2 || got.Same[0].Key.String() != "TM-3" || got.Same[1].Key.String() != "TM-4" {
		t.Errorf("both open: got %+v", got.Same)
	}

	e.setStatus(t, b1.ID, e.statusOf(t, status.CategoryDone))
	got, err = e.tasks.OpenBlockersAsAgent(ctx, ra)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Same) != 1 || got.Same[0].Key.String() != "TM-4" {
		t.Errorf("one done: got %+v", got.Same)
	}
}

// ブロックされていない子タスク、親を持たないタスクは、終わっていない前提が無い。
func TestOpenBlockersAsAgent_NotBlocked(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	var a agent.Agent
	check := func(label string, tk task.Task) {
		t.Helper()
		var ra agentrun.Run
		if a.ID == (agent.ID{}) {
			a, ra = e.agentRun(t, tk)
		} else {
			ra = agentrun.New(tk, a, e.owner.ID, agentrun.DefaultTokenLimit(), agentrun.Override{})
		}
		got, err := e.tasks.OpenBlockersAsAgent(ctx, ra)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if got.Any() {
			t.Errorf("%s: Any = true, got %+v", label, got)
		}
	}

	parent := e.create(t, "親")
	other := e.create(t, "前提")
	e.block(t, other.ID, parent.ID)
	check("親を持たない", parent)

	blocking := e.createChild(t, "ほかをブロックする", parent.ID)
	sibling := e.createChild(t, "ブロックされる", parent.ID)
	e.block(t, blocking.ID, sibling.ID)
	check("ブロックしている側", blocking)

	related := e.createChild(t, "関連だけ", parent.ID)
	if _, err := e.tasks.AddRelation(ctx, e.owner.ID, e.ws, other.ID, related.ID, task.RelationRelated); err != nil {
		t.Fatal(err)
	}
	check("related", related)

	blocked := e.createChild(t, "前提を消される", parent.ID)
	gone := e.create(t, "消える前提")
	e.block(t, gone.ID, blocked.ID)
	e.block(t, other.ID, blocked.ID)
	e.setStatus(t, other.ID, e.statusOf(t, status.CategoryDone))
	if err := e.tasks.Delete(ctx, e.owner.ID, e.ws, gone.ID); err != nil {
		t.Fatal(err)
	}
	check("前提を削除した後", blocked)
}

// ほかのプロジェクトの前提は件数だけ。エージェントに見えるかどうかも、アーカイブされているかも問わない。
func TestOpenBlockersAsAgent_OtherProjects(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	parent := e.create(t, "親")
	child := e.createChild(t, "子", parent.ID)
	_, ra := e.agentRun(t, child)

	visible := e.newProject(t, "VIS", project.VisibilityPublic)
	private := e.newProject(t, "PRV", project.VisibilityPrivate)
	b1 := e.create(t, "見える前提")
	b2 := e.create(t, "見えない前提")
	e.block(t, b1.ID, child.ID)
	e.block(t, b2.ID, child.ID)
	if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, b1.ID, visible.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, b2.ID, private.ID); err != nil {
		t.Fatal(err)
	}

	got, err := e.tasks.OpenBlockersAsAgent(ctx, ra)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Same) != 0 || got.Others != 2 || got.Canceled || !got.Any() {
		t.Errorf("got %+v, want Others=2 only", got)
	}

	e.setStatus(t, b2.ID, e.statusOf(t, status.CategoryCanceled))
	if got, err = e.tasks.OpenBlockersAsAgent(ctx, ra); err != nil || !got.Canceled || got.Others != 2 {
		t.Errorf("canceled: got %+v, %v", got, err)
	}

	if _, err := e.projects.Archive(ctx, e.owner.ID, e.ws, private.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = e.tasks.OpenBlockersAsAgent(ctx, ra); err != nil || got.Others != 2 {
		t.Errorf("archived: got %+v, %v", got, err)
	}
}

// 子タスク自身がエージェントに見えなければ ErrNotFound。
func TestOpenBlockersAsAgent_Hidden(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	parent := e.create(t, "親")
	child := e.createChild(t, "子", parent.ID)
	_, ra := e.agentRun(t, child)
	private := e.newProject(t, "PRV", project.VisibilityPrivate)
	if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, parent.ID, private.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.OpenBlockersAsAgent(ctx, ra); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
