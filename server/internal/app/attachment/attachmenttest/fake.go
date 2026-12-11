// Package attachmenttest は添付のユースケースのテストで使うインメモリのフェイクを提供する。
package attachmenttest

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// TaskFinder はスコープのプロジェクトのタスクを引く(tasktest.Tasks が満たす)。
type TaskFinder interface {
	Find(ctx context.Context, ps access.ProjectScope, id task.ID) (apptask.TaskRecord, error)
}

// Attachments は appattachment.Repository のインメモリ実装。プロジェクトの中の読み書きは、tasks で ProjectScope の
// プロジェクトのタスクの添付かを確かめる。LocateTask は可視性を見ない(見られるかは Service が作る ProjectScope が
// 判定する。本物は visibleProjectIDs で絞る)。トランザクションとロックは持たない。
type Attachments struct {
	list  []attachment.Attachment
	tasks TaskFinder
}

var _ appattachment.Repository = (*Attachments)(nil)

func NewAttachments(tasks TaskFinder) *Attachments {
	return &Attachments{tasks: tasks}
}

func (f *Attachments) Create(_ context.Context, a attachment.Attachment) error {
	f.list = append(f.list, a)
	return nil
}

func (f *Attachments) FindForUpdate(ctx context.Context, ps access.ProjectScope, id attachment.ID) (attachment.Attachment, error) {
	return f.Find(ctx, ps, id)
}

func (f *Attachments) Find(ctx context.Context, ps access.ProjectScope, id attachment.ID) (attachment.Attachment, error) {
	i := f.indexOf(ctx, ps, id)
	if i < 0 {
		return attachment.Attachment{}, fmt.Errorf("%w: attachment", domain.ErrNotFound)
	}
	return f.list[i], nil
}

func (f *Attachments) ListByTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]attachment.Attachment, error) {
	out := []attachment.Attachment{}
	if _, err := f.tasks.Find(ctx, ps, t); err != nil {
		return out, nil
	}
	for _, a := range f.list {
		if a.TaskID == t {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *Attachments) Delete(ctx context.Context, ps access.ProjectScope, id attachment.ID) error {
	i := f.indexOf(ctx, ps, id)
	if i < 0 {
		return fmt.Errorf("%w: attachment", domain.ErrNotFound)
	}
	f.list = slices.Delete(f.list, i, i+1)
	return nil
}

func (f *Attachments) DeleteByTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]attachment.ObjectKey, error) {
	keys := []attachment.ObjectKey{}
	if _, err := f.tasks.Find(ctx, ps, t); err != nil {
		return keys, nil
	}
	f.list = slices.DeleteFunc(f.list, func(a attachment.Attachment) bool {
		if a.TaskID != t {
			return false
		}
		keys = append(keys, a.Key())
		return true
	})
	return keys, nil
}

func (f *Attachments) LocateTask(_ context.Context, scope access.WorkspaceScope, id attachment.ID) (task.ID, error) {
	for _, a := range f.list {
		if a.ID == id && uuid.UUID(a.WorkspaceID) == scope.WorkspaceID() {
			return a.TaskID, nil
		}
	}
	return task.ID{}, fmt.Errorf("%w: attachment", domain.ErrNotFound)
}

// indexOf はスコープのプロジェクトのタスクの添付 id の位置を返す。無ければ -1。
func (f *Attachments) indexOf(ctx context.Context, ps access.ProjectScope, id attachment.ID) int {
	for i, a := range f.list {
		if a.ID != id {
			continue
		}
		if _, err := f.tasks.Find(ctx, ps, a.TaskID); err != nil {
			return -1
		}
		return i
	}
	return -1
}

// NoopCleaner は apptask.AttachmentCleaner の何もしない実装。添付を扱わないタスクのテストで使う。
type NoopCleaner struct{}

var _ apptask.AttachmentCleaner = NoopCleaner{}

func (NoopCleaner) RemoveForTask(context.Context, access.ProjectScope, task.ID) error { return nil }
