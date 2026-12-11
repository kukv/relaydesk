package appnotification

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repository はタスクの購読と通知の永続化。購読と通知の表はプロジェクトを持たないので、プロジェクトの中の読み書きは
// タスクの表を介して ProjectScope のプロジェクトのタスクの行だけを対象にする。
type Repository interface {
	// Subscribe は users をタスク t の購読者にする。既に購読していれば何もしない(エラーにしない)。users が空なら
	// 何もしない。スコープを受けない書き込みの例外で(行を足すだけで読まない)、タスクの行を押さえた(apptask・
	// appcomment が ProjectScope で可視性を確かめた、または Service が FindShared で押さえた)同じトランザクションの
	// 中でだけ呼ぶ。
	Subscribe(ctx context.Context, ws workspace.ID, t task.ID, users []user.ID) error
	// Unsubscribe はスコープのプロジェクトのタスク t の u の購読を消す。購読していなくてもエラーにしない。
	Unsubscribe(ctx context.Context, ps access.ProjectScope, t task.ID, u user.ID) error
	// IsSubscribed は u がスコープのプロジェクトのタスク t を購読しているかを返す。
	IsSubscribed(ctx context.Context, ps access.ProjectScope, t task.ID, u user.ID) (bool, error)
	// Subscribers はスコープのプロジェクトのタスク t の購読者を返す。無ければ空のスライス。
	Subscribers(ctx context.Context, ps access.ProjectScope, t task.ID) ([]user.ID, error)
	// Insert は通知を保存する。ns が空なら何もしない。スコープを受けない書き込みの例外で(ワークスペースとタスクは
	// notification.Notification が持つ。行を足すだけで読まない)、タスク(とコメント)を変えたのと同じトランザクションの
	// 中で Notifier だけが呼ぶ。
	Insert(ctx context.Context, ns []notification.Notification) error
	// RemoveUser は ws での u の購読と、u に宛てた通知をすべて消す。メンバー削除のフック(MemberRemovalHook)の
	// 中だけで呼ぶ。
	RemoveUser(ctx context.Context, ws workspace.ID, u user.ID) error
}

// ProjectReader はプロジェクトを読む(プロジェクトの Repository が満たす)。
type ProjectReader interface {
	// Find はプロジェクトを返す。可視性は見ないので、ProjectScope を作った後でだけ呼ぶ。
	Find(ctx context.Context, scope access.WorkspaceScope, id project.ID) (project.Project, error)
}

// MemberReader はワークスペースのメンバーを読む(ワークスペースの Repository が満たす)。
type MemberReader interface {
	// Find はスコープのワークスペースをメンバーごと返す。
	Find(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
}

// TeamLister はチームを読む(チームの Repository が満たす)。
type TeamLister interface {
	// List はスコープのワークスペースのチームをメンバーごと返す。
	List(ctx context.Context, scope access.WorkspaceScope) ([]team.Team, error)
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
