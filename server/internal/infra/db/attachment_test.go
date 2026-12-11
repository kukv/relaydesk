package db_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func (f taskFixture) newAttachment(t *testing.T, repo *db.AttachmentRepository, p project.Project, tk task.Task, raw string, at time.Time) attachment.Attachment {
	t.Helper()
	name, _ := attachment.NewFileName(raw)
	ct, _ := attachment.NewContentType("text/html; charset=utf-8")
	size, _ := attachment.NewSize(42)
	a, err := attachment.Create(ownerScope(p, f.a), attachment.NewID(), tk, name, ct, size, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	return a
}

// 参加者でない人のスコープでは、非公開プロジェクトのタスクの添付は無い添付と同じ ErrNotFound になる。
func TestAttachmentRepository_LocateTaskHidesPrivate(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewAttachmentRepository(f.gdb)
	pubTask, privTask := f.newTask(t, f.pub, 1, "公開"), f.newTask(t, f.priv, 1, "非公開")
	f.save(t, f.pub, pubTask)
	f.save(t, f.priv, privTask)
	onPub := f.newAttachment(t, repo, f.pub, pubTask, "a.txt", time.Now())
	onPriv := f.newAttachment(t, repo, f.priv, privTask, "b.txt", time.Now())
	outsider := access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleAdmin)

	if id, err := repo.LocateTask(ctx, outsider, onPub.ID); err != nil || id != pubTask.ID {
		t.Errorf("public: %v, %v", id, err)
	}
	if _, err := repo.LocateTask(ctx, outsider, onPriv.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("private for a non-participant: got %v, want ErrNotFound", err)
	}
	if id, err := repo.LocateTask(ctx, f.a, onPriv.ID); err != nil || id != privTask.ID {
		t.Errorf("private for the owner: %v, %v", id, err)
	}
	if _, err := repo.LocateTask(ctx, f.b, onPub.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another workspace: got %v, want ErrNotFound", err)
	}
}

// 保存した添付を古い順に読み戻せる。別のプロジェクトのスコープでは読めず、消せない。
func TestAttachmentRepository_ListFindDelete(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewAttachmentRepository(f.gdb)
	tk := f.newTask(t, f.pub, 1, "タスク")
	f.save(t, f.pub, tk)
	ps, other := ownerScope(f.pub, f.a), ownerScope(f.priv, f.a)
	now := time.Now().Truncate(time.Microsecond)
	second := f.newAttachment(t, repo, f.pub, tk, "二番目.txt", now)
	first := f.newAttachment(t, repo, f.pub, tk, "最初.txt", now.Add(-time.Minute))

	list, err := repo.ListByTask(ctx, ps, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("list = %+v", list)
	}
	if got := list[1]; got.FileName != second.FileName || got.ContentType.String() != "text/html; charset=utf-8" ||
		got.Size != second.Size || got.Uploader != f.alice.ID.Principal() || !got.At.Equal(now) || got.WorkspaceID != tk.WorkspaceID {
		t.Errorf("read back = %+v, want %+v", got, second)
	}
	if other, err := repo.ListByTask(ctx, other, tk.ID); err != nil || len(other) != 0 {
		t.Errorf("other project's list: %+v, %v", other, err)
	}
	for name, err := range map[string]error{
		"find":            func() error { _, err := repo.Find(ctx, other, first.ID); return err }(),
		"find for update": func() error { _, err := repo.FindForUpdate(ctx, other, first.ID); return err }(),
		"delete":          repo.Delete(ctx, other, first.ID),
	} {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s in another project's scope: got %v, want ErrNotFound", name, err)
		}
	}
	if err := repo.Delete(ctx, ps, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Find(ctx, ps, first.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("find after delete: got %v, want ErrNotFound", err)
	}
}

// DeleteByTask はそのタスクの添付の行だけを消し、消した添付のキーを返す。別のプロジェクトのスコープでは何も消さない。
func TestAttachmentRepository_DeleteByTaskReturnsKeys(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewAttachmentRepository(f.gdb)
	tk, keep := f.newTask(t, f.pub, 1, "消す"), f.newTask(t, f.pub, 2, "残す")
	f.save(t, f.pub, tk)
	f.save(t, f.pub, keep)
	ps := ownerScope(f.pub, f.a)
	a1 := f.newAttachment(t, repo, f.pub, tk, "1.txt", time.Now())
	a2 := f.newAttachment(t, repo, f.pub, tk, "2.txt", time.Now())
	kept := f.newAttachment(t, repo, f.pub, keep, "3.txt", time.Now())

	if keys, err := repo.DeleteByTask(ctx, ownerScope(f.priv, f.a), tk.ID); err != nil || len(keys) != 0 {
		t.Errorf("other project's scope: %v, %v", keys, err)
	}
	keys, err := repo.DeleteByTask(ctx, ps, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []attachment.ObjectKey{a1.Key(), a2.Key()}
	byString := func(a, b attachment.ObjectKey) int { return strings.Compare(a.String(), b.String()) }
	slices.SortFunc(keys, byString)
	slices.SortFunc(want, byString)
	if !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
	if list, err := repo.ListByTask(ctx, ps, tk.ID); err != nil || len(list) != 0 {
		t.Errorf("left on the task: %+v, %v", list, err)
	}
	if _, err := repo.Find(ctx, ps, kept.ID); err != nil {
		t.Errorf("another task's attachment: %v", err)
	}
}
