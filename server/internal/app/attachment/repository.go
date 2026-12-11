package appattachment

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repository は添付の行の永続化。添付の表はプロジェクトを持たないので、プロジェクトの中の読み書きはタスクの表を
// 介して ProjectScope のプロジェクトのタスクの添付だけを対象にし、範囲の外の添付は ErrNotFound(存在を区別しない)。
type Repository interface {
	// Create は添付の行を保存する。スコープを受けない書き込みの例外で(ワークスペースとタスクは attachment.Attachment が
	// 持つ)、タスクの行を FindShared(ProjectScope で可視性を確かめる)で押さえた同じトランザクションの中で、Service
	// だけが呼ぶ。
	Create(ctx context.Context, a attachment.Attachment) error
	// FindForUpdate はトランザクションの中で添付の行を FOR UPDATE で押さえてから読む。スコープのプロジェクトのタスクの
	// 添付でなければ ErrNotFound。タスクの行は押さえない(呼ぶ側が先に FOR SHARE で押さえる)。
	FindForUpdate(ctx context.Context, ps access.ProjectScope, id attachment.ID) (attachment.Attachment, error)
	// Find はスコープのプロジェクトのタスクの添付を返す。無ければ ErrNotFound。
	Find(ctx context.Context, ps access.ProjectScope, id attachment.ID) (attachment.Attachment, error)
	// ListByTask はスコープのプロジェクトのタスク t の添付を古い順に返す。無ければ空のスライス。
	ListByTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]attachment.Attachment, error)
	// Delete はスコープのプロジェクトのタスクの添付 id の行を消す。無ければ ErrNotFound。
	Delete(ctx context.Context, ps access.ProjectScope, id attachment.ID) error
	// DeleteByTask はスコープのプロジェクトのタスク t の添付の行をすべて消し、消した添付のオブジェクトのキーを返す。
	// 無ければ空のスライス。タスクを消すのと同じトランザクションの中で、タスクの行を消す前に呼ぶ。
	DeleteByTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]attachment.ObjectKey, error)
	// LocateTask は添付のタスクを返す。ProjectScope を作るためだけに使う。スコープの行為者が見られるプロジェクト
	// (visibleProjectIDs)のタスクの添付でなければ ErrNotFound。
	LocateTask(ctx context.Context, scope access.WorkspaceScope, id attachment.ID) (task.ID, error)
}

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
}

// ProjectScoper はプロジェクトのスコープを作る(appproject.Service が満たす)。メンバーでない・プロジェクトが無い・
// 見られないのいずれも ErrNotFound。
type ProjectScoper interface {
	ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
	// LockedProjectScope はワークスペースの行を FOR SHARE で押さえてから ProjectScope を作る。
	LockedProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
}

// TaskLocator はタスクの所属を引き、行を押さえる(タスクの Repository が満たす)。
type TaskLocator interface {
	// Locate はタスクの所属プロジェクトを返す。見られるプロジェクト(visibleProjectIDs)のタスクでなければ ErrNotFound。
	Locate(ctx context.Context, scope access.WorkspaceScope, id task.ID) (project.ID, error)
	// FindShared はトランザクションの中でタスクの行を FOR SHARE で押さえてから読む。スコープのプロジェクトのタスクで
	// なければ ErrNotFound。
	FindShared(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error)
}
