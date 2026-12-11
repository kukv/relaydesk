package applabel

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repository はワークスペースのラベルの永続化。読み書きはすべてスコープのワークスペースで絞り、別のワークスペースの
// ラベルは ErrNotFound(存在を区別しない)。同じワークスペースに同名のラベルがあれば ErrConflict。
type Repository interface {
	Create(ctx context.Context, l label.Label) error
	// FindForUpdate はトランザクションの中でラベルの行を FOR UPDATE で読む。無ければ ErrNotFound。
	FindForUpdate(ctx context.Context, scope access.WorkspaceScope, id label.ID) (label.Label, error)
	// Save は名前と色を上書きする。
	Save(ctx context.Context, scope access.WorkspaceScope, l label.Label) error
	// Delete はラベルを消す。付いていたタスクからも外す(task_labels の行を消す。差分保存が書き戻さないよう、
	// 先に該当するタスクの行を ID 昇順に FOR UPDATE で押さえる)。
	Delete(ctx context.Context, scope access.WorkspaceScope, id label.ID) error
	// List はスコープのワークスペースのラベルを名前順に返す。無ければ空のスライス。
	List(ctx context.Context, scope access.WorkspaceScope) ([]label.Label, error)
	// FindSharedMany は本文で参照するラベルを ID 昇順に FOR SHARE で読む(タスクの更新が使う)。1 つでも無い・
	// 別のワークスペースのものなら ErrValidation(unknown label)で、404 にしない。トランザクションの中で呼ぶ。
	FindSharedMany(ctx context.Context, scope access.WorkspaceScope, ids []label.ID) ([]label.Label, error)
}

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
}

// WorkspaceLocker はワークスペースの行を押さえる(ワークスペースの Repository が満たす)。
type WorkspaceLocker interface {
	// LockWorkspaceShared はトランザクションの中でワークスペースの行を FOR SHARE で読む。無ければ ErrNotFound。
	LockWorkspaceShared(ctx context.Context, ws workspace.ID) error
}
