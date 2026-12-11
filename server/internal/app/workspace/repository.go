package appworkspace

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repository はワークスペースとメンバーの永続化。不在は domain.ErrNotFound、一意制約違反は domain.ErrConflict を返す。
// メンバーの表示名は読み出し時に埋める(保存はしない)。
type Repository interface {
	Create(ctx context.Context, ws workspace.Workspace) error
	// FindForUpdate はトランザクションの中でワークスペースの行を FOR UPDATE で読み、その後でメンバーを読む。
	FindForUpdate(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
	Find(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
	// Save は名前・説明を上書きし、メンバーを ws.Members と同じにする。ワークスペースが無ければ ErrNotFound。
	Save(ctx context.Context, ws workspace.Workspace) error
	// ListByPrincipal は p がメンバーであるワークスペースを返す。無ければ空のスライス。
	ListByPrincipal(ctx context.Context, p principal.Principal) ([]workspace.Workspace, error)
	// FindMembership は p のロールを返す。メンバーでない、またはワークスペースが無ければ ErrNotFound(区別しない)。
	FindMembership(ctx context.Context, ws workspace.ID, p principal.Principal) (access.WorkspaceRole, error)
	// FindByIDForUpdate はスコープを持たずに行を FOR UPDATE で読む。招待の承認だけが使う。
	// 承認する人はまだメンバーではなく Scope を作れないため、これがスコープを通らない唯一の読み取りになる。
	FindByIDForUpdate(ctx context.Context, id workspace.ID) (workspace.Workspace, error)
}

// MemberRemovedHook はメンバーがワークスペースから外れたときに呼ばれる。外す操作と同じトランザクションの中で呼び、
// エラーを返すと外す操作ごとロールバックする(チームからも外す、など)。
type MemberRemovedHook interface {
	MemberRemoved(ctx context.Context, ws workspace.ID, who principal.Principal) error
}
