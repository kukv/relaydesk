package apprule

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// RuleView は画面に返すルール。Problems は今のカタログと照らした壊れている理由(空なら壊れていない)、CanEdit は
// 見ている人がそのルールを変えられるか。
type RuleView struct {
	Rule     rule.Rule
	Problems []rule.Problem
	CanEdit  bool
}

// RunView は実行の記録に、タスクの今のキーを付けたもの。
type RunView struct {
	Run     rule.Run
	TaskKey task.Key
}

// Repository はルール・実行の記録・処理済みの印・既定のルールの投入の印の永続化。ルールは 1 つの表に置き、プロジェクトが
// 無ければワークスペースの層。読み書きはスコープで絞り、範囲の外のルールは ErrNotFound(存在を区別しない)。
//
// 生のワークスペース ID・出来事 ID を受けるメソッド(EnabledWorkspaceRules・EnabledProjectRules・AppendRun・
// MarkProcessed・PurgeRuns・PurgeProcessed・InsertSeed・WorkspacesMissingSeed)は、server-architecture.md の
// 「読み取りのスコープ」の例外。worker の Engine と Seeder だけが呼び、人の操作の経路からは呼ばない。
type Repository interface {
	// ListWorkspace はスコープのワークスペースの層のルールを並び順に返す。無ければ空のスライス。
	ListWorkspace(ctx context.Context, scope access.WorkspaceScope) ([]rule.Rule, error)
	// ListProject はスコープのプロジェクトの層のルールを並び順に返す。無ければ空のスライス。
	ListProject(ctx context.Context, ps access.ProjectScope) ([]rule.Rule, error)
	// ListWorkspaceForUpdate はワークスペースの層のルールの行を ID 昇順に FOR UPDATE で押さえてから、並び順に返す。
	// 並べ替えどうしを直列にする。トランザクションの中で呼ぶ。
	ListWorkspaceForUpdate(ctx context.Context, scope access.WorkspaceScope) ([]rule.Rule, error)
	// ListProjectForUpdate はプロジェクトの層のルールの行を ID 昇順に FOR UPDATE で押さえてから、並び順に返す。
	// トランザクションの中で呼ぶ。
	ListProjectForUpdate(ctx context.Context, ps access.ProjectScope) ([]rule.Rule, error)
	// Find は ID でルールを読む(どちらの層も)。プロジェクトの層のルールは、行為者が見られるプロジェクト
	// (visibleProjectIDs)のものだけを返す。別のワークスペース・見られないプロジェクト・無いものは区別せず ErrNotFound。
	Find(ctx context.Context, scope access.WorkspaceScope, id rule.ID) (rule.Rule, error)
	// FindForUpdate は Find と同じ範囲のルールの行を FOR UPDATE で読む。トランザクションの中で呼ぶ。
	FindForUpdate(ctx context.Context, scope access.WorkspaceScope, id rule.ID) (rule.Rule, error)
	// Create はルールを層の末尾に足し、並び順を決めたルールを返す。
	Create(ctx context.Context, r rule.Rule) (rule.Rule, error)
	// Save はルールの中身・有効・並び順を上書きする。層は変えない。別のワークスペースのルールは ErrNotFound。
	Save(ctx context.Context, scope access.WorkspaceScope, r rule.Rule) error
	// Delete はルールと、その実行の記録を消す。別のワークスペースのルールは ErrNotFound。
	Delete(ctx context.Context, scope access.WorkspaceScope, id rule.ID) error
	// Runs はルール id の実行の記録を新しい順(ID の降順)に limit 件まで返す。hasBefore なら before より古いものだけ。
	// 行為者が見られるプロジェクト(visibleProjectIDs)のタスクの記録だけを返す。limit は Service が 1〜100 に揃えて渡す。
	Runs(ctx context.Context, scope access.WorkspaceScope, id rule.ID, before rule.RunID, hasBefore bool, limit int) ([]RunView, error)

	// EnabledWorkspaceRules はワークスペース ws の層の有効なルールを並び順に返す。worker の Engine だけが呼ぶ
	// (出来事を処理するとき。主体が無いのでスコープを作れない)。
	EnabledWorkspaceRules(ctx context.Context, ws workspace.ID) ([]rule.Rule, error)
	// EnabledProjectRules はプロジェクト p(ワークスペース ws)の層の有効なルールを並び順に返す。worker の Engine だけが呼ぶ。
	EnabledProjectRules(ctx context.Context, ws workspace.ID, p project.ID) ([]rule.Rule, error)
	// AppendRun は実行の記録を足すだけの書き込み(ワークスペースとタスクは rule.Run が持つ)。出来事を処理する
	// トランザクションの中で、worker の Engine だけが呼ぶ。
	AppendRun(ctx context.Context, r rule.Run) error
	// MarkProcessed は出来事 id を処理済みにする。初めてなら true、すでに印があれば false(二重に届いた出来事を
	// 落とすため)。出来事を処理するトランザクションの中で、worker の Engine だけが呼ぶ。
	MarkProcessed(ctx context.Context, id occurrence.ID, at time.Time) (bool, error)
	// PurgeRuns は before より前の実行の記録を消し、消した数を返す。worker の掃除だけが呼ぶ。
	PurgeRuns(ctx context.Context, before time.Time) (int64, error)
	// PurgeProcessed は before より前に付けた処理済みの印を消し、消した数を返す。worker の掃除だけが呼ぶ。
	PurgeProcessed(ctx context.Context, before time.Time) (int64, error)
	// InsertSeed はワークスペース ws に既定のルール s の投入の印を付け、初めてならルールを層の末尾に足して true を返す。
	// 印がすでにあれば何もせず false(並行する投入でも 1 件だけ入る。消された既定のルールも入れ直さない)。
	// ワークスペースを作るトランザクション(WorkspaceCreatedHook)と Backfill の中で、Seeder だけが呼ぶ。
	InsertSeed(ctx context.Context, ws workspace.ID, s rule.Seed) (bool, error)
	// WorkspacesMissingSeed は既定のルール key の投入の印が無いワークスペースを返す。Seeder の Backfill だけが呼ぶ。
	WorkspacesMissingSeed(ctx context.Context, key string) ([]workspace.ID, error)
}

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
}

// WorkspaceLocker はワークスペースの行を押さえる(ワークスペースの Repository が満たす)。
type WorkspaceLocker interface {
	// LockWorkspaceShared はトランザクションの中でワークスペースの行を FOR SHARE で読む。無ければ ErrNotFound。
	LockWorkspaceShared(ctx context.Context, ws workspace.ID) error
	// FindForUpdate はトランザクションの中でスコープのワークスペースの行を FOR UPDATE で読む。
	FindForUpdate(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
}

// ProjectLocker はプロジェクトの行を押さえる(プロジェクトの Repository が満たす)。
type ProjectLocker interface {
	// FindForUpdate はトランザクションの中でスコープのプロジェクトの行を FOR UPDATE で読む。
	FindForUpdate(ctx context.Context, ps access.ProjectScope) (project.Project, error)
}

// ProjectScoper はプロジェクトのスコープを作る(appproject.Service が満たす)。メンバーでない・プロジェクトが無い・
// 見られないのいずれも ErrNotFound。
type ProjectScoper interface {
	ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
	// LockedProjectScope はワークスペースの行を FOR SHARE で押さえてから ProjectScope を作る。
	LockedProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
}

// StatusReader はワークスペースのステータスを読む(ステータスの Repository が満たす)。
type StatusReader interface {
	LoadSet(ctx context.Context, scope access.WorkspaceScope) (status.Set, error)
}

// LabelReader はワークスペースのラベルを読む(ラベルの Repository が満たす)。
type LabelReader interface {
	List(ctx context.Context, scope access.WorkspaceScope) ([]label.Label, error)
}

// PropertyReader はプロパティの定義を読む(プロパティの Repository が満たす)。
type PropertyReader interface {
	// ListShared はワークスペースの共通の定義を(アーカイブ済みを含めて)返す。
	ListShared(ctx context.Context, scope access.WorkspaceScope) ([]property.Definition, error)
	// ListForProject は共通の定義と、そのプロジェクトの専用の定義を返す。
	ListForProject(ctx context.Context, ps access.ProjectScope) ([]appproperty.ProjectProperty, error)
}

// MemberReader はワークスペースとメンバーを読む(ワークスペースの Repository が満たす)。
type MemberReader interface {
	Find(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
}

// TeamReader はワークスペースのチームを読む(チームの Repository が満たす)。
type TeamReader interface {
	List(ctx context.Context, scope access.WorkspaceScope) ([]team.Team, error)
}

// SavepointRunner は app.TxRunner に、トランザクションの一部だけを巻き戻せる InSavepoint を足したもの(db.Tx が満たす)。
type SavepointRunner interface {
	app.TxRunner
	// InSavepoint は ctx のトランザクションの中で SAVEPOINT を置いて fn を呼ぶ。fn がエラーを返したら SAVEPOINT まで
	// 巻き戻してそのエラーを返し、外側のトランザクションは続けられる。fn の中で app.AfterCommit に登録した処理は、fn が
	// 成功したときだけ外側のコミットの後に呼ぶ。トランザクションの外で呼ぶとエラー。
	InSavepoint(ctx context.Context, fn func(ctx context.Context) error) error
}

// AutomationScoper は自動化のスコープを作る(appproject.Service が満たす)。プロジェクトが無ければ ErrNotFound。
type AutomationScoper interface {
	AutomationScope(ctx context.Context, ws workspace.ID, id project.ID) (access.ProjectScope, error)
}

// TaskAutomator はルールとしてタスクを変える(apptask.Service が満たす)。
type TaskAutomator interface {
	// ApplyAutomation はタスク id を押さえ、今のタスクから build で作った変更を行為者 by で当て、変わったかを返す。
	// タスクが無い・別のプロジェクトへ移されたときは build を呼ばず (false, nil)。
	ApplyAutomation(ctx context.Context, ws workspace.ID, pid project.ID, by activity.Actor, id task.ID,
		build func(cur task.Task) (apptask.Patch, bool, error)) (bool, error)
	// ChildIDs はタスク id の子タスクの ID を昇順に limit 件まで返す。
	ChildIDs(ctx context.Context, ps access.ProjectScope, id task.ID, limit int) ([]task.ID, error)
}

// CommentAutomator はルールとしてコメントを書く(appcomment.Service が満たす)。
type CommentAutomator interface {
	// PostAutomation はタスク id にルール rule のコメントを書き、書いたかを返す。タスクが無い・別のプロジェクトへ
	// 移されたときは (false, nil)。
	PostAutomation(ctx context.Context, ws workspace.ID, pid project.ID, rule uuid.UUID, id task.ID, body comment.Body) (bool, error)
}
