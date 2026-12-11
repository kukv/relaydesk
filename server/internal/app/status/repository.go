package appstatus

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repository はワークスペースのステータスの永続化。読み書きはすべてスコープのワークスペースで絞る。
// 同じワークスペースに同名のステータスがあれば ErrConflict。
type Repository interface {
	// LoadSet はスコープのワークスペースのステータスを並び順に返す。
	LoadSet(ctx context.Context, scope access.WorkspaceScope) (status.Set, error)
	// LoadSetForUpdate はトランザクションの中でワークスペースのステータスの行をすべて(ID 昇順に)FOR UPDATE で
	// 押さえてから、並び順に読む。ステータスを変える操作どうしを直列にする。
	LoadSetForUpdate(ctx context.Context, scope access.WorkspaceScope) (status.Set, error)
	// SaveSet はステータスを差分で保存する(set に無い行を消し、ある行を挿入・上書きする)。
	// 別のワークスペースのステータスを含めば ErrNotFound。
	SaveSet(ctx context.Context, scope access.WorkspaceScope, set status.Set) error
	// InsertDefaults は新しいワークスペースに set を入れる。スコープを持たないのは、ワークスペースを作る
	// トランザクションの中(WorkspaceCreatedHook の Seeder)からだけ呼ぶシード専用の操作だから。
	InsertDefaults(ctx context.Context, set status.Set) error
	// InUse はタスクが id のステータスを使っているかを返す。
	InUse(ctx context.Context, scope access.WorkspaceScope, id status.ID) (bool, error)
	// FindShared は本文で参照するステータスを FOR SHARE で読む(タスクの更新が使う)。無い・別のワークスペースの
	// ものなら ErrValidation(unknown status)で、404 にしない。
	FindShared(ctx context.Context, scope access.WorkspaceScope, id status.ID) (status.Status, error)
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
