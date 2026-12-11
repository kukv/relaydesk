package apptask

import (
	"context"
	"time"

	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// TaskRecord はタスクと、永続化のメタ(作成・更新日時)。
type TaskRecord struct {
	Task      task.Task
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Repository はタスクと、そのラベル・担当者・履歴の永続化。プロジェクトの中の読み書きは ProjectScope のプロジェクトの
// タスクだけを対象にし、範囲の外のタスクは ErrNotFound(存在を区別しない)。保存済みのプロパティの値は、使っている
// かどうかによらず(UsableIn を問わず)すべて読み、すべて書く。
type Repository interface {
	// Locate はタスクの所属プロジェクトを返す。ProjectScope を作るためだけに使う。スコープの行為者が見られる
	// プロジェクト(visibleProjectIDs)のタスクでなければ ErrNotFound。
	Locate(ctx context.Context, scope access.WorkspaceScope, id task.ID) (project.ID, error)
	// Create はタスクをラベル・担当者ごと保存する。同じプロジェクトに同じ番号があれば ErrConflict。
	Create(ctx context.Context, ps access.ProjectScope, t task.Task) error
	// Find はスコープのプロジェクトのタスクを作成・更新日時つきで返す。無ければ ErrNotFound。
	Find(ctx context.Context, ps access.ProjectScope, id task.ID) (TaskRecord, error)
	// FindForUpdate はトランザクションの中でタスクの行を FOR UPDATE で押さえてから読む。スコープのプロジェクトの
	// タスクでなければ(ロックを待つ間に移されたものを含めて)ErrNotFound。
	FindForUpdate(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error)
	// LockPair は a と b の行を ID 昇順に FOR UPDATE で押さえてから読み、a・b の順に返す。どちらかがスコープの
	// プロジェクトのタスクでなければ ErrValidation(unknown task)。a と b が同じなら同じタスクを 2 つ返す。
	LockPair(ctx context.Context, ps access.ProjectScope, a, b task.ID) (task.Task, task.Task, error)
	// HasChildren は id を親に持つタスクがあるかを返す。
	HasChildren(ctx context.Context, ps access.ProjectScope, id task.ID) (bool, error)
	// Save は本体の列(番号・プロジェクト・作成者を除く)を上書きし、ラベルと担当者を差分で保存する(t に無い行を消し、
	// 無い行を足す。集合を丸ごと消して入れ直さない)。タスクの行を FOR UPDATE で押さえたトランザクションの中で呼ぶ。
	Save(ctx context.Context, ps access.ProjectScope, t task.Task) error
	// Delete はタスクを、ラベル・担当者・関連・履歴ごと消す。無ければ ErrNotFound。
	Delete(ctx context.Context, ps access.ProjectScope, id task.ID) error
	// ListByProject はスコープのプロジェクトのタスク(子タスクを含む)を番号順に返す。無ければ空のスライス。
	ListByProject(ctx context.Context, ps access.ProjectScope) ([]TaskRecord, error)
	// ListAssignedTo はスコープのワークスペースのタスクのうち、who 本人か teams のどれかが担当のものを、スコープの
	// 行為者が見られるプロジェクト(visibleProjectIDs)のものだけ、プロジェクトの作成順、その中は番号順に返す。
	// 無ければ空のスライス。
	ListAssignedTo(ctx context.Context, scope access.WorkspaceScope, who principal.Principal, teams []team.ID) ([]TaskRecord, error)
	// FindByKey はスコープのワークスペースでキーのプロジェクトを引き、その番号のタスクを返す。無い・スコープの行為者が
	// 見られないプロジェクト(visibleProjectIDs に入らない)のタスクは、区別せず ErrNotFound。
	FindByKey(ctx context.Context, scope access.WorkspaceScope, key task.Key) (task.Task, error)
	// LockForRelation は from と to の行を ID 昇順に FOR UPDATE で押さえてから読み、from・to の順に返す。from は
	// スコープのプロジェクトのタスク(ロックを待つ間に移されたものを含めて、違えば ErrNotFound)、to はスコープの
	// ワークスペースの、行為者が見られるプロジェクト(visibleProjectIDs)のタスク(無い・見えなければ ErrValidation の
	// unknown task)。from と to が同じなら同じタスクを 2 つ返す。
	LockForRelation(ctx context.Context, ps access.ProjectScope, from, to task.ID) (task.Task, task.Task, error)
	// CreateRelation は関連を保存する。同じ組・同じ種類の関連があれば ErrConflict。スコープを受けない書き込みの例外で、
	// 両方のタスクの行を LockForRelation(スコープで可視性を確かめる)で押さえた同じトランザクションの中で、Service
	// だけが呼ぶ。
	CreateRelation(ctx context.Context, r task.Relation) error
	// DeleteRelation はスコープのプロジェクトのタスク id の関連 rid を消す。id の関連でなければ ErrNotFound。
	DeleteRelation(ctx context.Context, ps access.ProjectScope, id task.ID, rid task.RelationID) error
	// ListRelations はスコープのプロジェクトのタスク id の関連(id が From・To のどちらでも)を作成順に返す。相手の
	// タスクがスコープの行為者から見えない(visibleProjectIDs に入らない)関連は返さない。
	ListRelations(ctx context.Context, ps access.ProjectScope, id task.ID) ([]task.Relation, error)
	// AppendActivity は履歴の行を足す。
	AppendActivity(ctx context.Context, ws workspace.ID, e activity.Entry) error
	// ListActivities はスコープのプロジェクトのタスク id の履歴を古い順に返す。RelatedTaskID の相手のタスクが
	// スコープの行為者から見えない(visibleProjectIDs に入らない)行は返さない。
	ListActivities(ctx context.Context, ps access.ProjectScope, id task.ID) ([]activity.Entry, error)
	// RemoveTeamAssignee は ws のすべてのタスクの担当者からチーム id を外す。チームを削除するトランザクションの中
	// (TeamDeletionHook)だけが呼ぶ。担当者の差分保存がこの削除を書き戻さないよう、外す前に該当するタスクの行を
	// ID 昇順に FOR UPDATE で押さえる(ロック順はチーム → プロジェクト → タスク)。
	RemoveTeamAssignee(ctx context.Context, ws workspace.ID, id team.ID) error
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

// ProjectReader はプロジェクトとマイルストーンを読む(プロジェクトの Repository が満たす)。
type ProjectReader interface {
	// Find はプロジェクトを返す。可視性は見ないので、ProjectScope を作った後でだけ呼ぶ。
	Find(ctx context.Context, scope access.WorkspaceScope, id project.ID) (project.Project, error)
	// NextTaskNumber はプロジェクトの行を FOR UPDATE で押さえて連番を 1 つ取る。
	NextTaskNumber(ctx context.Context, ps access.ProjectScope) (int, error)
	// FindMilestoneShared はマイルストーンを FOR SHARE で読む。無い・別のプロジェクトのものは ErrValidation(unknown milestone)。
	FindMilestoneShared(ctx context.Context, ps access.ProjectScope, id project.MilestoneID) (project.Milestone, error)
}

// MembershipFinder はワークスペースの所属を調べる(ワークスペースの Repository が満たす)。
type MembershipFinder interface {
	// FindMembership は p のロールを返す。メンバーでなければ ErrNotFound。
	FindMembership(ctx context.Context, ws workspace.ID, p principal.Principal) (access.WorkspaceRole, error)
}

// TeamFinder はチームを読む(チームの Repository が満たす)。
type TeamFinder interface {
	// FindSharedMany は ids のチームを ID 昇順に FOR SHARE で読む。1 つでも無ければ ErrValidation(unknown team)。
	FindSharedMany(ctx context.Context, scope access.WorkspaceScope, ids []team.ID) ([]team.Team, error)
	// ListByMember は uid が入っているチームを返す。
	ListByMember(ctx context.Context, scope access.WorkspaceScope, uid user.ID) ([]team.Team, error)
}

// StatusFinder はステータスを読む(ステータスの Repository が満たす)。
type StatusFinder interface {
	// LoadSet はワークスペースのステータスを並び順に返す。
	LoadSet(ctx context.Context, scope access.WorkspaceScope) (status.Set, error)
	// FindShared はステータスを FOR SHARE で読む。無い・別のワークスペースのものは ErrValidation(unknown status)。
	FindShared(ctx context.Context, scope access.WorkspaceScope, id status.ID) (status.Status, error)
}

// LabelFinder はラベルを読む(ラベルの Repository が満たす)。
type LabelFinder interface {
	// FindSharedMany は ids のラベルを ID 昇順に FOR SHARE で読む。1 つでも無ければ ErrValidation(unknown label)。
	FindSharedMany(ctx context.Context, scope access.WorkspaceScope, ids []label.ID) ([]label.Label, error)
}

// PropertyFinder はプロパティの定義を読む(プロパティの Repository が満たす)。
type PropertyFinder interface {
	// FindSharedMany は ids の定義を ID 昇順に FOR SHARE で読む。そのプロジェクトで使えないもの・無いものは
	// ErrValidation(unknown property)。
	FindSharedMany(ctx context.Context, ps access.ProjectScope, ids []property.ID) ([]property.Definition, error)
	// ListForProject はプロジェクトから見た定義(共通の定義は選択済みかを付ける)を並び順に返す。
	ListForProject(ctx context.Context, ps access.ProjectScope) ([]appproperty.ProjectProperty, error)
}
