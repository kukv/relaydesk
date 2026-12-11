// Package appsearch はタスクとコメントのキーワード検索のユースケース。
package appsearch

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/search"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// TaskHit はキーワードに当たったタスク 1 件。
type TaskHit struct {
	TaskID    task.ID
	ProjectID project.ID
	Key       task.Key
	Title     task.Title
	UpdatedAt time.Time
}

// CommentHit はキーワードに当たったコメント 1 件。タスクのキーとタイトルは今のもの。
type CommentHit struct {
	CommentID comment.ID
	TaskID    task.ID
	Key       task.Key
	TaskTitle task.Title
	Body      comment.Body
	CreatedAt time.Time
}

// Repository は検索の読み取り。どちらも scope の行為者が見られるプロジェクト(visibleProjectIDs)のタスクだけを対象にし、
// 見られないものは無いものと同じ。
type Repository interface {
	// Tasks はタイトルか本文が q に部分一致するタスクを更新の新しい順に limit 件まで返す。
	Tasks(ctx context.Context, scope access.WorkspaceScope, q search.Query, limit int) ([]TaskHit, error)
	// Comments は本文が q に部分一致する、削除されていないコメントを作成の新しい順に limit 件まで返す。
	Comments(ctx context.Context, scope access.WorkspaceScope, q search.Query, limit int) ([]CommentHit, error)
}

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
}
