package appteam

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repository はチームとメンバーの永続化。読み書きはすべてスコープのワークスペースで絞り、別のワークスペースの
// チームは ErrNotFound(存在を区別しない)。同じワークスペースに同名のチームがあれば ErrConflict。
// メンバーの表示名は読み出し時に埋める(保存はしない)。
type Repository interface {
	// Create はチームをメンバーごと保存する。
	Create(ctx context.Context, t team.Team) error
	Find(ctx context.Context, scope access.WorkspaceScope, id team.ID) (team.Team, error)
	// FindForUpdate はトランザクションの中でチームの行を FOR UPDATE で読み、その後でメンバーを読む。
	FindForUpdate(ctx context.Context, scope access.WorkspaceScope, id team.ID) (team.Team, error)
	// Save は名前を上書きし、メンバーを t.Members と同じにする。
	Save(ctx context.Context, scope access.WorkspaceScope, t team.Team) error
	// Delete はチームをメンバーごと消す。
	Delete(ctx context.Context, scope access.WorkspaceScope, id team.ID) error
	// List はスコープのワークスペースのチームを作成順に返す。無ければ空のスライス。
	List(ctx context.Context, scope access.WorkspaceScope) ([]team.Team, error)
	// FindSharedMany は本文で参照するチームを ID 昇順に FOR SHARE で読む(プロジェクトの参加者の追加などが使う)。
	// 1 つでも無い・別のワークスペースのものなら ErrValidation(unknown team)で、404 にしない。トランザクションの中で呼ぶ。
	FindSharedMany(ctx context.Context, scope access.WorkspaceScope, ids []team.ID) ([]team.Team, error)
	// ListByMember は uid が入っているチームを作成順に返す。無ければ空のスライス。
	ListByMember(ctx context.Context, scope access.WorkspaceScope, uid user.ID) ([]team.Team, error)
	// RemoveUserFromAll は ws のすべてのチームから uid を外す。スコープを持たない唯一の操作で、
	// ワークスペースからメンバーを外すトランザクションの中(MemberRemovalHook)からだけ呼ぶ。
	RemoveUserFromAll(ctx context.Context, ws workspace.ID, uid user.ID) error
}

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
}

// MembershipChecker は p がワークスペースのメンバーかを調べる(ワークスペースの Repository が満たす)。
type MembershipChecker interface {
	// LockWorkspaceShared はトランザクションの中でワークスペースの行を FOR SHARE で読む。メンバーを外す操作
	// (行を FOR UPDATE で押さえる)と直列にし、所属やメンバーを読んだ後で外されることを防ぐ。無ければ ErrNotFound。
	LockWorkspaceShared(ctx context.Context, ws workspace.ID) error
	// FindMembership は p のロールを返す。メンバーでなければ ErrNotFound。
	FindMembership(ctx context.Context, ws workspace.ID, p principal.Principal) (access.WorkspaceRole, error)
	// Find はスコープのワークスペースをメンバーごと読む(チームに入れる相手がサービスアカウントかを見る)。
	Find(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
}

// TeamDeletedHook はチームを削除するときに呼ばれる。削除と同じトランザクションの中で、チームの行を消す前に呼び、
// エラーを返すと削除ごとロールバックする(プロジェクトの参加チームから外す、など)。
type TeamDeletedHook interface {
	TeamDeleted(ctx context.Context, ws workspace.ID, id team.ID) error
}
