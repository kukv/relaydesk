package appcomment

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// CommentRecord はコメントと、永続化のメタ(作成日時)。
type CommentRecord struct {
	Comment   comment.Comment
	CreatedAt time.Time
}

// Repository はコメントの永続化。コメントの表はプロジェクトを持たないので、プロジェクトの中の読み書きはタスクの表を
// 介して ProjectScope のプロジェクトのタスクのコメントだけを対象にし、範囲の外のコメントは ErrNotFound(存在を区別しない)。
type Repository interface {
	// Create はコメントを保存する。スコープを受けない書き込みの例外で(ワークスペースとタスクは comment.Comment が
	// 持つ)、タスクの行を FindShared(ProjectScope で可視性を確かめる)で押さえた同じトランザクションの中で、Service
	// だけが呼ぶ。
	Create(ctx context.Context, c comment.Comment) error
	// FindForUpdate はトランザクションの中でコメントの行を FOR UPDATE で押さえてから読む。スコープのプロジェクトの
	// タスクのコメントでなければ ErrNotFound。タスクの行は押さえない(呼ぶ側が先に FOR SHARE で押さえる)。
	FindForUpdate(ctx context.Context, ps access.ProjectScope, id comment.ID) (comment.Comment, error)
	// Save は本文・削除の印・編集日時を上書きする。スコープのプロジェクトのタスクのコメントでなければ ErrNotFound。
	Save(ctx context.Context, ps access.ProjectScope, c comment.Comment) error
	// ListByTask はスコープのプロジェクトのタスク id のコメントを、削除済みも含めて作成順に返す。無ければ空のスライス。
	ListByTask(ctx context.Context, ps access.ProjectScope, id task.ID) ([]CommentRecord, error)
	// LocateTask はコメントのタスクを返す。ProjectScope を作るためだけに使う。スコープの行為者が見られるプロジェクト
	// (visibleProjectIDs)のタスクのコメントでなければ ErrNotFound。
	LocateTask(ctx context.Context, scope access.WorkspaceScope, id comment.ID) (task.ID, error)
}

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
	// AgentScope はエージェント a のスコープを作る。ws のエージェントでなければ ErrNotFound。
	AgentScope(ctx context.Context, ws workspace.ID, a agent.ID) (access.WorkspaceScope, error)
}

// ProjectScoper はプロジェクトのスコープを作る(appproject.Service が満たす)。メンバーでない・プロジェクトが無い・
// 見られないのいずれも ErrNotFound。
type ProjectScoper interface {
	ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
	// LockedProjectScope はワークスペースの行を FOR SHARE で押さえてから ProjectScope を作る。
	LockedProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
	// AutomationScope はワークスペースの行を FOR SHARE で押さえてから、自動化のスコープを作る。プロジェクトが無ければ
	// ErrNotFound。
	AutomationScope(ctx context.Context, ws workspace.ID, id project.ID) (access.ProjectScope, error)
	// AgentProjectScope はエージェント a のスコープを作る。見られなければ ErrNotFound。
	AgentProjectScope(ctx context.Context, ws workspace.ID, a agent.ID, id project.ID) (access.ProjectScope, error)
	// LockedAgentProjectScope はワークスペースの行を FOR SHARE で押さえてから AgentProjectScope を作る。
	LockedAgentProjectScope(ctx context.Context, ws workspace.ID, a agent.ID, id project.ID) (access.ProjectScope, error)
}

// TaskLocator はタスクの所属を引き、行を押さえる(タスクの Repository が満たす)。
type TaskLocator interface {
	// Locate はタスクの所属プロジェクトを返す。見られるプロジェクト(visibleProjectIDs)のタスクでなければ ErrNotFound。
	Locate(ctx context.Context, scope access.WorkspaceScope, id task.ID) (project.ID, error)
	// FindShared はトランザクションの中でタスクの行を FOR SHARE で押さえてから読む。スコープのプロジェクトのタスクで
	// なければ ErrNotFound。
	FindShared(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error)
}
