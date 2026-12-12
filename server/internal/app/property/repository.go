package appproperty

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ProjectProperty はプロジェクトから見たプロパティの定義。Selected はそのプロジェクトが共通の定義を選択しているか
// (選択は共通の定義だけのもので、専用の定義では常に false)。
type ProjectProperty struct {
	Definition property.Definition
	Selected   bool
}

// Repository はカスタムプロパティの定義と、プロジェクトでの選択の永続化。読み書きはすべてスコープで絞り、範囲の外の
// 定義は ErrNotFound(存在を区別しない)。同じワークスペースの共通の定義どうし、同じプロジェクトの専用の定義どうしで
// 同名があれば ErrConflict。
type Repository interface {
	// Create は定義を保存し、並び順を末尾(共通の定義どうし・同じプロジェクトの専用の定義どうし)に決めた定義を返す。
	Create(ctx context.Context, d property.Definition) (property.Definition, error)
	// FindSharedForUpdate はスコープのワークスペースの共通の定義の行を FOR UPDATE で読む。専用の定義・無いものは
	// ErrNotFound。トランザクションの中で呼ぶ。
	FindSharedForUpdate(ctx context.Context, scope access.WorkspaceScope, id property.ID) (property.Definition, error)
	// FindProjectForUpdate はスコープのプロジェクトの専用の定義の行を FOR UPDATE で読む。共通の定義・別のプロジェクトの
	// 専用の定義・無いものは ErrNotFound。トランザクションの中で呼ぶ。
	FindProjectForUpdate(ctx context.Context, ps access.ProjectScope, id property.ID) (property.Definition, error)
	// Save は名前・選択肢・並び順・アーカイブを上書きする。別のワークスペースの定義は ErrNotFound。
	Save(ctx context.Context, scope access.WorkspaceScope, d property.Definition) error
	// ListShared はスコープのワークスペースの共通の定義を(アーカイブ済みを含めて)並び順に返す。無ければ空のスライス。
	ListShared(ctx context.Context, scope access.WorkspaceScope) ([]property.Definition, error)
	// ListSharedForUpdate は共通の定義の行をすべて ID 昇順に FOR UPDATE で押さえてから、並び順に返す。
	// 並べ替えどうしを直列にする。トランザクションの中で呼ぶ。
	ListSharedForUpdate(ctx context.Context, scope access.WorkspaceScope) ([]property.Definition, error)
	// ListProjectForUpdate はスコープのプロジェクトの専用の定義の行をすべて ID 昇順に FOR UPDATE で押さえてから、
	// 並び順に返す。並べ替えどうしを直列にする。トランザクションの中で呼ぶ。
	ListProjectForUpdate(ctx context.Context, ps access.ProjectScope) ([]property.Definition, error)
	// ListForProject は共通の定義(並び順。選択済みかを付ける)と、そのプロジェクトの専用の定義(並び順)を返す。
	ListForProject(ctx context.Context, ps access.ProjectScope) ([]ProjectProperty, error)
	// FindSharedDefinitions は選択の変更で本文に渡された共通の定義を ID 昇順に FOR SHARE で読む。1 つでも無い・
	// 専用の定義・別のワークスペースのものなら ErrValidation(unknown property)。トランザクションの中で呼ぶ。
	FindSharedDefinitions(ctx context.Context, scope access.WorkspaceScope, ids []property.ID) ([]property.Definition, error)
	// SaveSelection はプロジェクトで選択する共通の定義を ids にする。差分で保存する(無くなった行を消し、増えた行を
	// 足す)。プロジェクトの行を FOR UPDATE で押さえたトランザクションの中で呼ぶ。
	SaveSelection(ctx context.Context, ps access.ProjectScope, ids []property.ID) error
	// Selected はプロジェクトが選択している共通の定義の ID を返す。無ければ空のスライス。
	Selected(ctx context.Context, ps access.ProjectScope) ([]property.ID, error)
	// FindSharedMany はタスクの本文で値を渡されたプロパティの定義を ID 昇順に FOR SHARE で読む。そのプロジェクトで
	// UsableIn でないもの・無いものは、区別せず ErrValidation(unknown property)。トランザクションの中で呼ぶ。
	FindSharedMany(ctx context.Context, ps access.ProjectScope, ids []property.ID) ([]property.Definition, error)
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

// ProjectScoper はプロジェクトのスコープを作る(appproject.Service が満たす)。メンバーでない・プロジェクトが無い・
// 見られないのいずれも ErrNotFound。
type ProjectScoper interface {
	ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
	// LockedProjectScope はワークスペースの行を FOR SHARE で押さえてから ProjectScope を作る。
	LockedProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
}

// ProjectLocker はプロジェクトの行を押さえる(プロジェクトの Repository が満たす)。
type ProjectLocker interface {
	// FindForUpdate はトランザクションの中でプロジェクトの行を FOR UPDATE で読む。
	FindForUpdate(ctx context.Context, ps access.ProjectScope) (project.Project, error)
}
