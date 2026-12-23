package db

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// commentRow はタスクへのコメント 1 件。プロジェクトは持たず、可視性は tasks を介して見る(タスクを移すとコメントも
// 付いていく)。メンションは保存せず、読むときに本文から作る。削除済みは body が空で deleted が立つ。
// 作者は author_*(人・エージェント)か rule_id(ルール)のどちらか一方で、もう一方は NULL。
type commentRow struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID  `gorm:"type:uuid;not null"`
	TaskID      uuid.UUID  `gorm:"type:uuid;not null;index:idx_comments_task"`
	ParentID    *uuid.UUID `gorm:"type:uuid"`
	AuthorKind  *string    `gorm:"type:text"`
	AuthorID    *uuid.UUID `gorm:"type:uuid"`
	RuleID      *uuid.UUID `gorm:"type:uuid"`
	Body        string     `gorm:"type:text;not null"`
	Deleted     bool       `gorm:"not null"`
	EditedAt    *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (commentRow) TableName() string { return "comments" }

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func toCommentRow(c comment.Comment) commentRow {
	row := commentRow{
		ID:          uuid.UUID(c.ID),
		WorkspaceID: uuid.UUID(c.WorkspaceID),
		TaskID:      uuid.UUID(c.TaskID),
		ParentID:    optionalUUID(uuid.UUID(c.ParentID), c.HasParent),
		RuleID:      optionalUUID(c.Rule, c.ByRule()),
		Body:        c.Body.String(),
		Deleted:     c.Deleted,
		EditedAt:    optionalTime(c.EditedAt),
	}
	row.AuthorKind, row.AuthorID = principalColumns(c.Author)
	return row
}

func (row commentRow) toDomain() (comment.Comment, error) {
	author, err := principalFromColumns(row.AuthorKind, row.AuthorID)
	if err != nil {
		return comment.Comment{}, err
	}
	c := comment.Comment{
		ID:          comment.ID(row.ID),
		WorkspaceID: workspace.ID(row.WorkspaceID),
		TaskID:      task.ID(row.TaskID),
		Author:      author,
		Deleted:     row.Deleted,
	}
	if row.RuleID != nil {
		c.Rule = *row.RuleID
	}
	if row.ParentID != nil {
		c.ParentID, c.HasParent = comment.ID(*row.ParentID), true
	}
	if row.EditedAt != nil {
		c.EditedAt = *row.EditedAt
	}
	// 削除済みの本文は空なので NewBody を通さない(ゼロ値のまま)。
	if !row.Deleted {
		if c.Body, err = comment.NewBody(row.Body); err != nil {
			return comment.Comment{}, err
		}
	}
	return c, nil
}

type CommentRepository struct{ DB *gorm.DB }

func NewCommentRepository(db *gorm.DB) *CommentRepository {
	return &CommentRepository{DB: db}
}

var _ appcomment.Repository = (*CommentRepository)(nil)

// inCommentProject はスコープのプロジェクトのタスクのコメントに絞る。JOIN でなく副問い合わせにするのは、FOR UPDATE で
// タスクの行まで押さえないため(同じタスクのコメントを同時に変える操作が、どちらもタスクの行を FOR SHARE で持っている)。
func (r *CommentRepository) inCommentProject(ctx context.Context, q *gorm.DB, ps access.ProjectScope) *gorm.DB {
	tasks := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}).Select("tasks.id"), ps)
	return q.Where("comments.workspace_id = ? AND comments.task_id IN (?)", ps.Workspace().WorkspaceID(), tasks)
}

func (r *CommentRepository) Create(ctx context.Context, c comment.Comment) error {
	row := toCommentRow(c)
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("create comment: %w", err)
	}
	return nil
}

func (r *CommentRepository) FindForUpdate(ctx context.Context, ps access.ProjectScope, id comment.ID) (comment.Comment, error) {
	var rows []commentRow
	err := r.inCommentProject(ctx, conn(ctx, r.DB).Model(&commentRow{}), ps).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("comments.id = ?", uuid.UUID(id)).Find(&rows).Error
	if err != nil {
		return comment.Comment{}, fmt.Errorf("find comment: %w", err)
	}
	if len(rows) == 0 {
		return comment.Comment{}, fmt.Errorf("%w: comment", domain.ErrNotFound)
	}
	return rows[0].toDomain()
}

func (r *CommentRepository) Find(ctx context.Context, ps access.ProjectScope, id comment.ID) (appcomment.CommentRecord, error) {
	var rows []commentRow
	err := r.inCommentProject(ctx, conn(ctx, r.DB).Model(&commentRow{}), ps).Where("comments.id = ?", uuid.UUID(id)).Find(&rows).Error
	if err != nil {
		return appcomment.CommentRecord{}, fmt.Errorf("find comment: %w", err)
	}
	if len(rows) == 0 {
		return appcomment.CommentRecord{}, fmt.Errorf("%w: comment", domain.ErrNotFound)
	}
	c, err := rows[0].toDomain()
	if err != nil {
		return appcomment.CommentRecord{}, err
	}
	return appcomment.CommentRecord{Comment: c, CreatedAt: rows[0].CreatedAt}, nil
}

func (r *CommentRepository) Save(ctx context.Context, ps access.ProjectScope, c comment.Comment) error {
	row := toCommentRow(c)
	// map で渡し、空の本文と false も書く(構造体の Updates はゼロ値を飛ばす)。
	res := r.inCommentProject(ctx, conn(ctx, r.DB).Model(&commentRow{}), ps).Where("comments.id = ?", row.ID).Updates(map[string]any{
		"body":       row.Body,
		"deleted":    row.Deleted,
		"edited_at":  row.EditedAt,
		"updated_at": time.Now(),
	})
	if res.Error != nil {
		return fmt.Errorf("save comment: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: comment", domain.ErrNotFound)
	}
	return nil
}

func (r *CommentRepository) ListByTask(ctx context.Context, ps access.ProjectScope, id task.ID) ([]appcomment.CommentRecord, error) {
	var rows []commentRow
	err := r.inCommentProject(ctx, conn(ctx, r.DB), ps).Where("comments.task_id = ?", uuid.UUID(id)).
		Order("comments.created_at, comments.id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list comments: %w", err)
	}
	return toCommentRecords(rows)
}

func (r *CommentRepository) ListPageByTask(ctx context.Context, ps access.ProjectScope, id task.ID, before comment.Cursor, size task.PageSize) ([]appcomment.CommentRecord, int, error) {
	query := func() *gorm.DB {
		q := r.inCommentProject(ctx, conn(ctx, r.DB).Model(&commentRow{}), ps).Where("comments.task_id = ?", uuid.UUID(id))
		if !before.IsZero() {
			q = q.Where("(comments.created_at, comments.id) < (?, ?)", before.CreatedAt(), uuid.UUID(before.ID()))
		}
		return q
	}
	var rows []commentRow
	// 1 件多く読んで、古いコメントが残っているかを確かめる。残っているときだけ件数を数える。
	if err := query().Order("comments.created_at DESC, comments.id DESC").Limit(size.Int() + 1).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list comments page: %w", err)
	}
	older := 0
	if len(rows) > size.Int() {
		var total int64
		if err := query().Count(&total).Error; err != nil {
			return nil, 0, fmt.Errorf("count comments: %w", err)
		}
		older, rows = int(total)-size.Int(), rows[:size.Int()]
	}
	slices.Reverse(rows)
	out, err := toCommentRecords(rows)
	if err != nil {
		return nil, 0, err
	}
	return out, older, nil
}

func toCommentRecords(rows []commentRow) ([]appcomment.CommentRecord, error) {
	out := make([]appcomment.CommentRecord, 0, len(rows))
	for _, row := range rows {
		c, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, appcomment.CommentRecord{Comment: c, CreatedAt: row.CreatedAt})
	}
	return out, nil
}

// LocateTask は visibleProjectIDs で絞るので、見えないプロジェクトのタスクのコメントは無いコメントと同じ ErrNotFound になる。
func (r *CommentRepository) LocateTask(ctx context.Context, scope access.WorkspaceScope, id comment.ID) (task.ID, error) {
	var ids []uuid.UUID
	err := conn(ctx, r.DB).Model(&commentRow{}).Joins("JOIN tasks ON tasks.id = comments.task_id").
		Where("comments.id = ? AND comments.workspace_id = ? AND tasks.workspace_id = ? AND tasks.project_id IN (?)",
			uuid.UUID(id), scope.WorkspaceID(), scope.WorkspaceID(), visibleProjectIDs(conn(ctx, r.DB), scope)).
		Pluck("comments.task_id", &ids).Error
	if err != nil {
		return task.ID{}, fmt.Errorf("locate comment: %w", err)
	}
	if len(ids) == 0 {
		return task.ID{}, fmt.Errorf("%w: comment", domain.ErrNotFound)
	}
	return task.ID(ids[0]), nil
}
