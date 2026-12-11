package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// attachmentRow はタスクへの添付 1 件。プロジェクトは持たず、可視性は tasks を介して見る(タスクを移すと添付も
// 付いていく)。中身はオブジェクトストレージの workspaces/<workspace_id>/attachments/<id> に置く。created_at は
// アップロードした日時(attachment.Attachment.At)。
type attachmentRow struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID  uuid.UUID `gorm:"type:uuid;not null"`
	TaskID       uuid.UUID `gorm:"type:uuid;not null;index:idx_attachments_task"`
	UploaderKind string    `gorm:"type:text;not null"`
	UploaderID   uuid.UUID `gorm:"type:uuid;not null"`
	FileName     string    `gorm:"type:text;not null"`
	ContentType  string    `gorm:"type:text;not null"`
	Size         int64     `gorm:"not null"`
	CreatedAt    time.Time `gorm:"not null"`
}

func (attachmentRow) TableName() string { return "attachments" }

func toAttachmentRow(a attachment.Attachment) attachmentRow {
	return attachmentRow{
		ID:           uuid.UUID(a.ID),
		WorkspaceID:  uuid.UUID(a.WorkspaceID),
		TaskID:       uuid.UUID(a.TaskID),
		UploaderKind: string(a.Uploader.Kind),
		UploaderID:   a.Uploader.ID,
		FileName:     a.FileName.String(),
		ContentType:  a.ContentType.String(),
		Size:         a.Size.Int64(),
		CreatedAt:    a.At,
	}
}

func (row attachmentRow) toDomain() (attachment.Attachment, error) {
	kind, err := principal.ParseKind(row.UploaderKind)
	if err != nil {
		return attachment.Attachment{}, err
	}
	name, err := attachment.NewFileName(row.FileName)
	if err != nil {
		return attachment.Attachment{}, err
	}
	ct, err := attachment.NewContentType(row.ContentType)
	if err != nil {
		return attachment.Attachment{}, err
	}
	size, err := attachment.NewSize(row.Size)
	if err != nil {
		return attachment.Attachment{}, err
	}
	return attachment.Attachment{
		ID:          attachment.ID(row.ID),
		WorkspaceID: workspace.ID(row.WorkspaceID),
		TaskID:      task.ID(row.TaskID),
		Uploader:    principal.Principal{Kind: kind, ID: row.UploaderID},
		FileName:    name,
		ContentType: ct,
		Size:        size,
		At:          row.CreatedAt,
	}, nil
}

type AttachmentRepository struct{ DB *gorm.DB }

func NewAttachmentRepository(db *gorm.DB) *AttachmentRepository {
	return &AttachmentRepository{DB: db}
}

var _ appattachment.Repository = (*AttachmentRepository)(nil)

// inAttachmentProject はスコープのプロジェクトのタスクの添付に絞る。JOIN でなく副問い合わせにするのは、FOR UPDATE で
// タスクの行まで押さえないため(添付を消す操作はタスクの行を FOR SHARE で持っている)。
func (r *AttachmentRepository) inAttachmentProject(ctx context.Context, q *gorm.DB, ps access.ProjectScope) *gorm.DB {
	tasks := inTaskProject(conn(ctx, r.DB).Model(&taskRow{}).Select("tasks.id"), ps)
	return q.Where("attachments.workspace_id = ? AND attachments.task_id IN (?)", ps.Workspace().WorkspaceID(), tasks)
}

func (r *AttachmentRepository) Create(ctx context.Context, a attachment.Attachment) error {
	row := toAttachmentRow(a)
	if err := conn(ctx, r.DB).Create(&row).Error; err != nil {
		return fmt.Errorf("create attachment: %w", err)
	}
	return nil
}

func (r *AttachmentRepository) FindForUpdate(ctx context.Context, ps access.ProjectScope, id attachment.ID) (attachment.Attachment, error) {
	return r.find(ctx, ps, id, true)
}

func (r *AttachmentRepository) Find(ctx context.Context, ps access.ProjectScope, id attachment.ID) (attachment.Attachment, error) {
	return r.find(ctx, ps, id, false)
}

func (r *AttachmentRepository) find(ctx context.Context, ps access.ProjectScope, id attachment.ID, forUpdate bool) (attachment.Attachment, error) {
	q := r.inAttachmentProject(ctx, conn(ctx, r.DB).Model(&attachmentRow{}), ps).Where("attachments.id = ?", uuid.UUID(id))
	if forUpdate {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []attachmentRow
	if err := q.Find(&rows).Error; err != nil {
		return attachment.Attachment{}, fmt.Errorf("find attachment: %w", err)
	}
	if len(rows) == 0 {
		return attachment.Attachment{}, fmt.Errorf("%w: attachment", domain.ErrNotFound)
	}
	return rows[0].toDomain()
}

func (r *AttachmentRepository) ListByTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]attachment.Attachment, error) {
	var rows []attachmentRow
	err := r.inAttachmentProject(ctx, conn(ctx, r.DB), ps).Where("attachments.task_id = ?", uuid.UUID(t)).
		Order("attachments.created_at, attachments.id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list attachments: %w", err)
	}
	out := make([]attachment.Attachment, 0, len(rows))
	for _, row := range rows {
		a, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func (r *AttachmentRepository) Delete(ctx context.Context, ps access.ProjectScope, id attachment.ID) error {
	res := r.inAttachmentProject(ctx, conn(ctx, r.DB), ps).Where("attachments.id = ?", uuid.UUID(id)).Delete(&attachmentRow{})
	if res.Error != nil {
		return fmt.Errorf("delete attachment: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: attachment", domain.ErrNotFound)
	}
	return nil
}

// DeleteByTask は消した行を RETURNING で受け取り、そのキーを返す(読んでから消す間に増えた行を取りこぼさないため)。
func (r *AttachmentRepository) DeleteByTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]attachment.ObjectKey, error) {
	var rows []attachmentRow
	err := r.inAttachmentProject(ctx, conn(ctx, r.DB), ps).Where("attachments.task_id = ?", uuid.UUID(t)).
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}, {Name: "workspace_id"}}}).Delete(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("delete task attachments: %w", err)
	}
	keys := make([]attachment.ObjectKey, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, attachment.KeyOf(workspace.ID(row.WorkspaceID), attachment.ID(row.ID)))
	}
	return keys, nil
}

// LocateTask は visibleProjectIDs で絞るので、見えないプロジェクトのタスクの添付は無い添付と同じ ErrNotFound になる。
func (r *AttachmentRepository) LocateTask(ctx context.Context, scope access.WorkspaceScope, id attachment.ID) (task.ID, error) {
	var ids []uuid.UUID
	err := conn(ctx, r.DB).Model(&attachmentRow{}).Joins("JOIN tasks ON tasks.id = attachments.task_id").
		Where("attachments.id = ? AND attachments.workspace_id = ? AND tasks.workspace_id = ? AND tasks.project_id IN (?)",
			uuid.UUID(id), scope.WorkspaceID(), scope.WorkspaceID(), visibleProjectIDs(conn(ctx, r.DB), scope)).
		Pluck("attachments.task_id", &ids).Error
	if err != nil {
		return task.ID{}, fmt.Errorf("locate attachment: %w", err)
	}
	if len(ids) == 0 {
		return task.ID{}, fmt.Errorf("%w: attachment", domain.ErrNotFound)
	}
	return task.ID(ids[0]), nil
}
