package task_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func TestParseRelationKind(t *testing.T) {
	for _, raw := range []string{"duplicate", "blocks", "related", "cloned"} {
		if _, err := task.ParseRelationKind(raw); err != nil {
			t.Errorf("ParseRelationKind(%q) error: %v", raw, err)
		}
	}
	for _, raw := range []string{"", "Blocks", "parent"} {
		if _, err := task.ParseRelationKind(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseRelationKind(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

// cloned は複製の操作だけが作るので、Relate では ErrValidation。
func TestRelate_RejectsCloned(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	y := newTask(t, f, f.ps(), 2)
	if _, err := task.Relate(f.ps(), x, y, task.RelationCloned); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
}

// 自分自身との関連は ErrValidation。
func TestRelate_Self(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x := newTask(t, f, f.ps(), 1)
	for _, k := range []task.RelationKind{task.RelationBlocks, task.RelationRelated, task.RelationDuplicate} {
		if _, err := task.Relate(f.ps(), x, x, k); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", k, err)
		}
	}
}

// related は向きが無いので From < To に並べ替える。blocks は向きを保つ。別のプロジェクトのタスクとも関連づけられる。
func TestRelate_RelatedNormalized(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	a := newTask(t, f, f.ps(), 1)
	other := f.otherProject(t)
	b := newTask(t, f, f.scope(other, access.ProjectRoleParticipant), 1)
	lo, hi := a, b
	if bytes.Compare(a.ID[:], b.ID[:]) > 0 {
		lo, hi = b, a
	}
	for _, from := range []task.Task{a, b} {
		to := b
		if from.ID == b.ID {
			to = a
		}
		ps := f.scope(project.Project{ID: from.ProjectID}, access.ProjectRoleParticipant)
		r, err := task.Relate(ps, from, to, task.RelationRelated)
		if err != nil {
			t.Fatal(err)
		}
		if r.From != lo.ID || r.To != hi.ID || r.WorkspaceID != f.ws {
			t.Errorf("related from %s = %+v, want %s -> %s", from.ID, r, lo.ID, hi.ID)
		}
	}
	r, err := task.Relate(f.scope(project.Project{ID: hi.ProjectID}, access.ProjectRoleParticipant), hi, lo, task.RelationBlocks)
	if err != nil {
		t.Fatal(err)
	}
	if r.From != hi.ID || r.To != lo.ID {
		t.Errorf("blocks = %+v, want %s -> %s", r, hi.ID, lo.ID)
	}
	if other, outgoing := r.CounterpartOf(hi.ID); other != lo.ID || !outgoing {
		t.Errorf("CounterpartOf(from) = %s, %v", other, outgoing)
	}
	if other, outgoing := r.CounterpartOf(lo.ID); other != hi.ID || outgoing {
		t.Errorf("CounterpartOf(to) = %s, %v", other, outgoing)
	}
}

// 別のワークスペースのタスクは unknown task。Viewer は ErrForbidden、from のプロジェクトでないスコープは ErrNotFound。
func TestRelate_Rejects(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	a, b := newTask(t, f, f.ps(), 1), newTask(t, f, f.ps(), 2)
	foreign := b
	foreign.WorkspaceID = workspace.NewID()
	if _, err := task.Relate(f.ps(), a, foreign, task.RelationBlocks); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("foreign: err = %v, want ErrValidation", err)
	}
	if _, err := task.Relate(f.scope(f.p, access.ProjectRoleViewer), a, b, task.RelationBlocks); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer: err = %v, want ErrForbidden", err)
	}
	if _, err := task.Relate(f.scope(f.otherProject(t), access.ProjectRoleOwner), a, b, task.RelationBlocks); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project scope: err = %v, want ErrNotFound", err)
	}
}

// MarkDuplicate は重複扱いのステータスでなければ ErrValidation、自分自身の重複にもできない。重複扱いのステータスなら
// ステータスを変え、自分から相手への duplicate の関連を返す。
func TestMarkDuplicate_RequiresDuplicateStatus(t *testing.T) {
	f := newFixture(t, project.VisibilityPublic)
	x, orig := newTask(t, f, f.ps(), 1), newTask(t, f, f.ps(), 2)
	for _, s := range []status.Status{f.statuses.DefaultOf(status.CategoryCanceled), f.backlog(), {}} {
		if _, _, err := x.MarkDuplicate(f.ps(), s, orig); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("status %q: err = %v, want ErrValidation", s.Name.String(), err)
		}
	}
	if _, _, err := x.MarkDuplicate(f.ps(), f.duplicate(), x); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("self: err = %v, want ErrValidation", err)
	}
	got, r, err := x.MarkDuplicate(f.ps(), f.duplicate(), orig)
	if err != nil {
		t.Fatal(err)
	}
	if got.StatusID != f.duplicate().ID || x.StatusID == got.StatusID {
		t.Errorf("status = %s (before %s)", got.StatusID, x.StatusID)
	}
	if r.From != x.ID || r.To != orig.ID || !r.Kind.IsDuplicate() {
		t.Errorf("relation = %+v", r)
	}
}
