package comment_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func mustBody(t *testing.T, raw string) comment.Body {
	t.Helper()
	b, err := comment.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNewBody(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"空", "", false},
		{"空白だけ", " \n\t\u3000", false},
		{"20000 文字", strings.Repeat("あ", 20000), true},
		{"20001 文字", strings.Repeat("あ", 20001), false},
		{"前後の空白は文字数に数える", " " + strings.Repeat("a", 20000), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := comment.NewBody(tt.raw)
			if tt.ok && err != nil {
				t.Fatalf("err = %v", err)
			}
			if !tt.ok && !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
		})
	}
	b, err := comment.NewBody("  本文\n")
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != "  本文\n" {
		t.Errorf("trim 前の文字列を保つはず: %q", b.String())
	}
}

type fixture struct {
	ws   workspace.ID
	proj project.ID
	who  principal.Principal
	task task.Task
}

func newFixture() fixture {
	f := fixture{ws: workspace.NewID(), proj: project.NewID(), who: principal.Principal{Kind: principal.KindUser, ID: uuid.New()}}
	f.task = task.Task{ID: task.NewID(), WorkspaceID: f.ws, ProjectID: f.proj}
	return f
}

func (f fixture) scopeAs(who principal.Principal, role access.ProjectRole) access.ProjectScope {
	ws := access.GrantWorkspace(uuid.UUID(f.ws), who, access.RoleMember)
	return access.GrantProject(ws, uuid.UUID(f.proj), role)
}

func (f fixture) ps() access.ProjectScope { return f.scopeAs(f.who, access.ProjectRoleParticipant) }

func (f fixture) create(t *testing.T, parent comment.Comment, hasParent bool) comment.Comment {
	t.Helper()
	c, err := comment.Create(f.ps(), f.task, parent, hasParent, mustBody(t, "本文"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCreate_ReplyToReplyAttachesToRoot(t *testing.T) {
	f := newFixture()
	root := f.create(t, comment.Comment{}, false)
	if root.HasParent || root.Author != f.who || root.TaskID != f.task.ID {
		t.Fatalf("根のコメントが想定と違う: %+v", root)
	}
	reply := f.create(t, root, true)
	if !reply.HasParent || reply.ParentID != root.ID {
		t.Fatalf("返信の親は根のはず: %+v", reply)
	}
	nested := f.create(t, reply, true)
	if !nested.HasParent || nested.ParentID != root.ID {
		t.Errorf("返信への返信は根への返信になるはず: parent=%v root=%v", nested.ParentID, root.ID)
	}
}

func TestCreate_ParentOfOtherTaskIsUnknown(t *testing.T) {
	f := newFixture()
	other := f
	other.task = task.Task{ID: task.NewID(), WorkspaceID: f.ws, ProjectID: f.proj}
	parent := other.create(t, comment.Comment{}, false)

	_, err := comment.Create(f.ps(), f.task, parent, true, mustBody(t, "返信"))
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
}

func TestCreate_ViewerForbidden(t *testing.T) {
	f := newFixture()
	_, err := comment.Create(f.scopeAs(f.who, access.ProjectRoleViewer), f.task, comment.Comment{}, false, mustBody(t, "本文"))
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
}

func TestCreate_TaskOfOtherProjectNotFound(t *testing.T) {
	f := newFixture()
	other := f.task
	other.ProjectID = project.NewID()
	_, err := comment.Create(f.ps(), other, comment.Comment{}, false, mustBody(t, "本文"))
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	// 見えないタスクには、権限が足りなくても 403 でなく 404。
	_, err = comment.Create(f.scopeAs(f.who, access.ProjectRoleViewer), other, comment.Comment{}, false, mustBody(t, "本文"))
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("viewer: err = %v, want ErrNotFound", err)
	}
}

func TestEdit_OnlyAuthor(t *testing.T) {
	f := newFixture()
	c := f.create(t, comment.Comment{}, false)
	stranger := principal.Principal{Kind: principal.KindUser, ID: uuid.New()}
	if _, err := c.Edit(f.scopeAs(stranger, access.ProjectRoleOwner), mustBody(t, "改ざん"), time.Now()); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("他人の編集: err = %v, want ErrForbidden", err)
	}
	if _, err := c.Delete(f.scopeAs(stranger, access.ProjectRoleOwner)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("他人の削除: err = %v, want ErrForbidden", err)
	}
	// 本人でも PermTaskWrite が無ければ(閲覧のみに下げられた)できない。
	if _, err := c.Edit(f.scopeAs(f.who, access.ProjectRoleViewer), mustBody(t, "編集"), time.Now()); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("閲覧者の編集: err = %v, want ErrForbidden", err)
	}
	if _, err := c.Delete(f.scopeAs(f.who, access.ProjectRoleViewer)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("閲覧者の削除: err = %v, want ErrForbidden", err)
	}
}

func TestEdit_DeletedIsNotFound(t *testing.T) {
	f := newFixture()
	c, err := f.create(t, comment.Comment{}, false).Delete(f.ps())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Edit(f.ps(), mustBody(t, "編集"), time.Now()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Edit: err = %v, want ErrNotFound", err)
	}
	if _, err := c.Delete(f.ps()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Delete: err = %v, want ErrNotFound", err)
	}
	// 削除済みは、他人・閲覧者でも 403 でなく 404。
	if _, err := c.Edit(f.scopeAs(f.who, access.ProjectRoleViewer), mustBody(t, "編集"), time.Now()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("閲覧者の Edit: err = %v, want ErrNotFound", err)
	}
}

func TestEdit_SetsEditedAt(t *testing.T) {
	f := newFixture()
	c := f.create(t, comment.Comment{}, false)
	if !c.EditedAt.IsZero() {
		t.Fatal("作った直後は未編集のはず")
	}
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	got, err := c.Edit(f.ps(), mustBody(t, "直した"), now)
	if err != nil {
		t.Fatal(err)
	}
	if !got.EditedAt.Equal(now) || got.Body.String() != "直した" {
		t.Errorf("got %+v", got)
	}
	if !c.EditedAt.IsZero() || c.Body.String() != "本文" {
		t.Error("元の値を変えてはならない")
	}
}

func TestDelete_ClearsBody(t *testing.T) {
	f := newFixture()
	c := f.create(t, comment.Comment{}, false)
	got, err := c.Delete(f.ps())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Deleted || got.Body != (comment.Body{}) {
		t.Errorf("got %+v", got)
	}
	if c.Deleted || c.Body.String() != "本文" {
		t.Error("元の値を変えてはならない")
	}
}

// ルールが書いたコメントは ByRule で、作者の主体を持たない。人のスコープでも自動化のスコープでも編集・削除できない。
func TestComment_RuleAuthor(t *testing.T) {
	f := newFixture()
	rule := uuid.New()
	c := comment.PostByRule(f.ws, f.task.ID, rule, mustBody(t, "自動のコメント"))
	if !c.ByRule() || c.Rule != rule || c.Author != (principal.Principal{}) || c.TaskID != f.task.ID || c.WorkspaceID != f.ws || c.HasParent {
		t.Fatalf("got %+v", c)
	}
	if f.create(t, comment.Comment{}, false).ByRule() {
		t.Error("人のコメントが ByRule() = true")
	}
	for name, ps := range map[string]access.ProjectScope{
		"オーナー": f.scopeAs(f.who, access.ProjectRoleOwner),
		"自動化":  access.GrantAutomation(uuid.UUID(f.ws), uuid.UUID(f.proj)),
	} {
		if _, err := c.Edit(ps, mustBody(t, "編集"), time.Now()); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("%s の Edit: err = %v, want ErrForbidden", name, err)
		}
		if _, err := c.Delete(ps); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("%s の Delete: err = %v, want ErrForbidden", name, err)
		}
	}
}

// エージェントのスコープで書くと、書き手はそのエージェントの根のコメントになる。人・自動化のスコープでは ErrValidation。
// 別のプロジェクトのタスクは ErrNotFound、閲覧者は ErrForbidden(Create と同じ判定)。
func TestPostByAgent(t *testing.T) {
	f := newFixture()
	ag := principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}
	c, err := comment.PostByAgent(f.scopeAs(ag, access.ProjectRoleParticipant), f.task, mustBody(t, "済みました"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Author != ag || c.HasParent || c.ByRule() || c.TaskID != f.task.ID || c.WorkspaceID != f.ws {
		t.Errorf("comment = %+v", c)
	}

	for name, ps := range map[string]access.ProjectScope{
		"人":   f.ps(),
		"自動化": access.GrantAutomation(uuid.UUID(f.ws), uuid.UUID(f.proj)),
	} {
		if _, err := comment.PostByAgent(ps, f.task, mustBody(t, "x")); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}
	other := f.task
	other.ProjectID = project.NewID()
	if _, err := comment.PostByAgent(f.scopeAs(ag, access.ProjectRoleParticipant), other, mustBody(t, "x")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project: err = %v, want ErrNotFound", err)
	}
	if _, err := comment.PostByAgent(f.scopeAs(ag, access.ProjectRoleViewer), f.task, mustBody(t, "x")); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer: err = %v, want ErrForbidden", err)
	}
}
