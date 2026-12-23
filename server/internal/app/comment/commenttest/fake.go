// Package commenttest はコメントのユースケースのテストで使うインメモリのフェイクを提供する。
package commenttest

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// TaskFinder はスコープのプロジェクトのタスクを引く(tasktest.Tasks が満たす)。
type TaskFinder interface {
	Find(ctx context.Context, ps access.ProjectScope, id task.ID) (apptask.TaskRecord, error)
}

// Comments は appcomment.Repository のインメモリ実装。プロジェクトの中の読み書きは、tasks で ProjectScope の
// プロジェクトのタスクのコメントかを確かめる。LocateTask は可視性を見ない(見られるかは Service が作る ProjectScope が
// 判定する。本物は visibleProjectIDs で絞る)。トランザクションとロックは持たない。
type Comments struct {
	records []appcomment.CommentRecord
	tasks   TaskFinder
	now     func() time.Time
}

var _ appcomment.Repository = (*Comments)(nil)

func NewComments(tasks TaskFinder, now func() time.Time) *Comments {
	return &Comments{tasks: tasks, now: now}
}

func (f *Comments) Create(_ context.Context, c comment.Comment) error {
	f.records = append(f.records, appcomment.CommentRecord{Comment: c, CreatedAt: f.now()})
	return nil
}

func (f *Comments) FindForUpdate(ctx context.Context, ps access.ProjectScope, id comment.ID) (comment.Comment, error) {
	i := f.indexOf(ctx, ps, id)
	if i < 0 {
		return comment.Comment{}, fmt.Errorf("%w: comment", domain.ErrNotFound)
	}
	return f.records[i].Comment, nil
}

func (f *Comments) Find(ctx context.Context, ps access.ProjectScope, id comment.ID) (appcomment.CommentRecord, error) {
	i := f.indexOf(ctx, ps, id)
	if i < 0 {
		return appcomment.CommentRecord{}, fmt.Errorf("%w: comment", domain.ErrNotFound)
	}
	return f.records[i], nil
}

func (f *Comments) Save(ctx context.Context, ps access.ProjectScope, c comment.Comment) error {
	i := f.indexOf(ctx, ps, c.ID)
	if i < 0 {
		return fmt.Errorf("%w: comment", domain.ErrNotFound)
	}
	f.records[i].Comment = c
	return nil
}

func (f *Comments) ListByTask(ctx context.Context, ps access.ProjectScope, id task.ID) ([]appcomment.CommentRecord, error) {
	out := []appcomment.CommentRecord{}
	if _, err := f.tasks.Find(ctx, ps, id); err != nil {
		return out, nil
	}
	for _, r := range f.records {
		if r.Comment.TaskID == id {
			out = append(out, r)
		}
	}
	return out, nil
}

// ListPageByTask は作った順(作成の古い順)に持っている記録から、before より古いものの末尾を返す。
func (f *Comments) ListPageByTask(ctx context.Context, ps access.ProjectScope, id task.ID, before comment.Cursor, size task.PageSize) ([]appcomment.CommentRecord, int, error) {
	all, err := f.ListByTask(ctx, ps, id)
	if err != nil {
		return nil, 0, err
	}
	if !before.IsZero() {
		if i := slices.IndexFunc(all, func(r appcomment.CommentRecord) bool { return r.Comment.ID == before.ID() }); i >= 0 {
			all = all[:i]
		}
	}
	older := max(len(all)-size.Int(), 0)
	return all[older:], older, nil
}

func (f *Comments) LocateTask(_ context.Context, scope access.WorkspaceScope, id comment.ID) (task.ID, error) {
	for _, r := range f.records {
		if r.Comment.ID == id && uuid.UUID(r.Comment.WorkspaceID) == scope.WorkspaceID() {
			return r.Comment.TaskID, nil
		}
	}
	return task.ID{}, fmt.Errorf("%w: comment", domain.ErrNotFound)
}

// indexOf はスコープのプロジェクトのタスクのコメント id の位置を返す。無ければ -1。
func (f *Comments) indexOf(ctx context.Context, ps access.ProjectScope, id comment.ID) int {
	for i, r := range f.records {
		if r.Comment.ID != id {
			continue
		}
		if _, err := f.tasks.Find(ctx, ps, r.Comment.TaskID); err != nil {
			return -1
		}
		return i
	}
	return -1
}
