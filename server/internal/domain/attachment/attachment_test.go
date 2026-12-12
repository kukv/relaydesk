package attachment_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func TestNewFileName(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"日本語", "設計書.pdf", true},
		{"255 文字", strings.Repeat("あ", 255), true},
		{"256 文字", strings.Repeat("あ", 256), false},
		{"前後の空白は数えない", "  " + strings.Repeat("a", 255) + " ", true},
		{"空", "", false},
		{"空白だけ", " \t\u3000", false},
		{"改行を含む", "a\nb.txt", false},
		{"制御文字を含む", "a\x00b.txt", false},
		{"双方向制御 U+202E を含む", "a\u202efdp.exe", false},
		{"右から左への印 U+200F を含む", "a\u200fb.txt", false},
		{"スラッシュを含む", "dir/a.txt", false},
		{"バックスラッシュを含む", `dir\a.txt`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := attachment.NewFileName(tt.raw)
			if tt.ok && err != nil {
				t.Fatalf("err = %v", err)
			}
			if !tt.ok && !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
		})
	}
	n, err := attachment.NewFileName("  設計書.pdf\n")
	if err != nil {
		t.Fatal(err)
	}
	if n.String() != "設計書.pdf" {
		t.Errorf("trim した名前を保つはず: %q", n.String())
	}
}

func TestNewSize(t *testing.T) {
	tests := []struct {
		n  int64
		ok bool
	}{
		{0, false},
		{1, true},
		{10485760, true},
		{10485761, false},
	}
	for _, tt := range tests {
		_, err := attachment.NewSize(tt.n)
		if tt.ok && err != nil {
			t.Errorf("NewSize(%d): err = %v", tt.n, err)
		}
		if !tt.ok && !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewSize(%d): err = %v, want ErrValidation", tt.n, err)
		}
	}
	if _, err := attachment.NewSize(attachment.MaxBytes + 1); err == nil || !strings.Contains(err.Error(), "file too large") {
		t.Errorf("上限超えは file too large のはず: %v", err)
	}
}

func TestNewContentType(t *testing.T) {
	ct, err := attachment.NewContentType("Text/HTML; Charset=utf-8")
	if err != nil {
		t.Fatal(err)
	}
	if ct.String() != "text/html; charset=utf-8" {
		t.Errorf("種類を小文字にし、パラメータを残すはず: %q", ct.String())
	}
	for _, raw := range []string{"", "text", "/png", "text/html; charset"} {
		if _, err := attachment.NewContentType(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewContentType(%q): err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestContentType_IsInlineImage(t *testing.T) {
	tests := []struct {
		raw  string
		want bool
	}{
		{"image/png", true},
		{"IMAGE/PNG", true},
		{"image/jpeg", true},
		{"image/gif", true},
		{"image/webp", true},
		{"image/svg+xml", false},
		{"text/html; charset=utf-8", false},
		{"application/pdf", false},
	}
	for _, tt := range tests {
		ct, err := attachment.NewContentType(tt.raw)
		if err != nil {
			t.Fatalf("NewContentType(%q): %v", tt.raw, err)
		}
		if got := ct.IsInlineImage(); got != tt.want {
			t.Errorf("IsInlineImage(%q) = %v, want %v", tt.raw, got, tt.want)
		}
	}
}

func TestKeyOf(t *testing.T) {
	ws := workspace.ID(uuid.MustParse("0190a000-0000-7000-8000-000000000001"))
	id := attachment.ID(uuid.MustParse("0190a000-0000-7000-8000-000000000002"))
	want := "workspaces/0190a000-0000-7000-8000-000000000001/attachments/0190a000-0000-7000-8000-000000000002"
	if got := attachment.KeyOf(ws, id).String(); got != want {
		t.Errorf("KeyOf = %q, want %q", got, want)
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

func (f fixture) scope(role access.ProjectRole) access.ProjectScope {
	ws := access.GrantWorkspace(uuid.UUID(f.ws), f.who, access.RoleMember)
	return access.GrantProject(ws, uuid.UUID(f.proj), role)
}

func (f fixture) create(ps access.ProjectScope, t task.Task) (attachment.Attachment, error) {
	name, _ := attachment.NewFileName("a.png")
	ct, _ := attachment.NewContentType("image/png")
	size, _ := attachment.NewSize(10)
	return attachment.Create(ps, attachment.NewID(), t, name, ct, size, time.Now())
}

func TestCreate(t *testing.T) {
	f := newFixture()
	a, err := f.create(f.scope(access.ProjectRoleParticipant), f.task)
	if err != nil {
		t.Fatal(err)
	}
	if a.WorkspaceID != f.ws || a.TaskID != f.task.ID || a.Uploader != f.who {
		t.Errorf("タスクのワークスペース・タスク・行為者を持つはず: %+v", a)
	}
	if a.Key() != attachment.KeyOf(f.ws, a.ID) {
		t.Errorf("Key = %v", a.Key())
	}
}

func TestCreate_ViewerForbidden(t *testing.T) {
	f := newFixture()
	if _, err := f.create(f.scope(access.ProjectRoleViewer), f.task); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
}

func TestCreate_TaskOutsideScopeIsNotFound(t *testing.T) {
	f := newFixture()
	other := f.task
	other.ProjectID = project.NewID()
	if _, err := f.create(f.scope(access.ProjectRoleParticipant), other); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("別プロジェクト: err = %v, want ErrNotFound", err)
	}
	other = f.task
	other.WorkspaceID = workspace.NewID()
	if _, err := f.create(f.scope(access.ProjectRoleParticipant), other); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("別ワークスペース: err = %v, want ErrNotFound", err)
	}
}

func TestCanDelete(t *testing.T) {
	f := newFixture()
	a, err := f.create(f.scope(access.ProjectRoleParticipant), f.task)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CanDelete(f.scope(access.ProjectRoleParticipant)); err != nil {
		t.Errorf("参加者は消せるはず: %v", err)
	}
	if err := a.CanDelete(f.scope(access.ProjectRoleViewer)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("閲覧者: err = %v, want ErrForbidden", err)
	}
}
