package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/search"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// SearchRepository はタスクとコメントのキーワード検索。PostgreSQL の拡張は使わず ILIKE の部分一致で引く
// (C ロケールでも日本語が引け、この規模なら索引なしで足りる)。
type SearchRepository struct{ DB *gorm.DB }

func NewSearchRepository(db *gorm.DB) *SearchRepository {
	return &SearchRepository{DB: db}
}

type taskHitRow struct {
	ID         uuid.UUID
	ProjectID  uuid.UUID
	Number     int
	Title      string
	UpdatedAt  time.Time
	ProjectKey string
}

type commentHitRow struct {
	ID         uuid.UUID
	TaskID     uuid.UUID
	Body       string
	CreatedAt  time.Time
	Number     int
	Title      string
	ProjectKey string
}

func taskKey(projectKey string, number int) (task.Key, error) {
	pk, err := project.NewKey(projectKey)
	if err != nil {
		return task.Key{}, err
	}
	n, err := task.NewNumber(number)
	if err != nil {
		return task.Key{}, err
	}
	return task.NewKey(pk, n), nil
}

func (row taskHitRow) toDomain() (appsearch.TaskHit, error) {
	corrupt := func(err error) (appsearch.TaskHit, error) {
		return appsearch.TaskHit{}, fmt.Errorf("corrupt task %s: %v", row.ID, err)
	}
	key, err := taskKey(row.ProjectKey, row.Number)
	if err != nil {
		return corrupt(err)
	}
	title, err := task.NewTitle(row.Title)
	if err != nil {
		return corrupt(err)
	}
	return appsearch.TaskHit{
		TaskID: task.ID(row.ID), ProjectID: project.ID(row.ProjectID), Key: key, Title: title, UpdatedAt: row.UpdatedAt,
	}, nil
}

func (row commentHitRow) toDomain() (appsearch.CommentHit, error) {
	corrupt := func(err error) (appsearch.CommentHit, error) {
		return appsearch.CommentHit{}, fmt.Errorf("corrupt comment %s: %v", row.ID, err)
	}
	key, err := taskKey(row.ProjectKey, row.Number)
	if err != nil {
		return corrupt(err)
	}
	title, err := task.NewTitle(row.Title)
	if err != nil {
		return corrupt(err)
	}
	body, err := comment.NewBody(row.Body)
	if err != nil {
		return corrupt(err)
	}
	return appsearch.CommentHit{
		CommentID: comment.ID(row.ID), TaskID: task.ID(row.TaskID), Key: key, TaskTitle: title, Body: body, CreatedAt: row.CreatedAt,
	}, nil
}

func (r *SearchRepository) Tasks(ctx context.Context, scope access.WorkspaceScope, q search.Query, limit int) ([]appsearch.TaskHit, error) {
	pattern := q.LikePattern()
	var rows []taskHitRow
	err := conn(ctx, r.DB).Model(&taskRow{}).
		Select("tasks.id, tasks.project_id, tasks.number, tasks.title, tasks.updated_at, projects.key AS project_key").
		Joins("JOIN projects ON projects.id = tasks.project_id").
		Where("tasks.workspace_id = ? AND tasks.project_id IN (?)", scope.WorkspaceID(), visibleProjectIDs(conn(ctx, r.DB), scope)).
		Where(`(tasks.title ILIKE ? ESCAPE '\' OR tasks.body ILIKE ? ESCAPE '\')`, pattern, pattern).
		Order("tasks.updated_at DESC, tasks.id DESC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("search tasks: %w", err)
	}
	out := make([]appsearch.TaskHit, 0, len(rows))
	for _, row := range rows {
		h, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

func (r *SearchRepository) Comments(ctx context.Context, scope access.WorkspaceScope, q search.Query, limit int) ([]appsearch.CommentHit, error) {
	var rows []commentHitRow
	err := conn(ctx, r.DB).Model(&commentRow{}).
		Select("comments.id, comments.task_id, comments.body, comments.created_at, tasks.number, tasks.title, projects.key AS project_key").
		Joins("JOIN tasks ON tasks.id = comments.task_id").
		Joins("JOIN projects ON projects.id = tasks.project_id").
		Where("comments.workspace_id = ? AND tasks.workspace_id = ? AND tasks.project_id IN (?)",
			scope.WorkspaceID(), scope.WorkspaceID(), visibleProjectIDs(conn(ctx, r.DB), scope)).
		Where(`NOT comments.deleted AND comments.body ILIKE ? ESCAPE '\'`, q.LikePattern()).
		Order("comments.created_at DESC, comments.id DESC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("search comments: %w", err)
	}
	out := make([]appsearch.CommentHit, 0, len(rows))
	for _, row := range rows {
		h, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}
