package apptask

import (
	"context"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/github"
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

// SummaryRecord は本文を読まずに組んだタスクと、永続化のメタ。一覧の読み取りが返す。
type SummaryRecord struct {
	Task      task.Summary
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ImportedIssue は GitHub Issue から取り込み済みのタスク 1 件。Visible が偽のとき(行為者が見られないプロジェクトの
// タスク)は、取り込み済みという事実だけで、Task・Key はゼロ値。
type ImportedIssue struct {
	Number  int
	Task    task.ID
	Key     task.Key
	Visible bool
}

// Repository はタスクと、そのラベル・担当者・履歴の永続化。プロジェクトの中の読み書きは ProjectScope のプロジェクトの
// タスクだけを対象にし、範囲の外のタスクは ErrNotFound(存在を区別しない)。保存済みのプロパティの値は、使っている
// かどうかによらず(UsableIn を問わず)すべて読み、すべて書く。
type Repository interface {
	// Locate はタスクの所属プロジェクトを返す。ProjectScope を作るためだけに使う。スコープの行為者が見られる
	// プロジェクト(visibleProjectIDs)のタスクでなければ ErrNotFound。
	Locate(ctx context.Context, scope access.WorkspaceScope, id task.ID) (project.ID, error)
	// Create はタスクをラベル・担当者ごと保存する。同じプロジェクトに同じ番号があれば ErrConflict。取り込み元の Issue が
	// 同じワークスペースで取り込み済みなら、ErrConflict(issue already imported)。
	Create(ctx context.Context, ps access.ProjectScope, t task.Task) error
	// Find はスコープのプロジェクトのタスクを作成・更新日時つきで返す。無ければ ErrNotFound。
	Find(ctx context.Context, ps access.ProjectScope, id task.ID) (TaskRecord, error)
	// FindForUpdate はトランザクションの中でタスクの行を FOR UPDATE で押さえてから読む。スコープのプロジェクトの
	// タスクでなければ(ロックを待つ間に移されたものを含めて)ErrNotFound。
	FindForUpdate(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error)
	// FindShared はトランザクションの中でタスクの行を FOR SHARE で押さえてから読む(コメントを書く・変える操作が、
	// タスクの削除・移動と直列になるため)。スコープのプロジェクトのタスクでなければ(ロックを待つ間に移されたものを
	// 含めて)ErrNotFound。
	FindShared(ctx context.Context, ps access.ProjectScope, id task.ID) (task.Task, error)
	// LockPair は a と b の行を ID 昇順に FOR UPDATE で押さえてから読み、a・b の順に返す。どちらかがスコープの
	// プロジェクトのタスクでなければ ErrValidation(unknown task)。a と b が同じなら同じタスクを 2 つ返す。
	LockPair(ctx context.Context, ps access.ProjectScope, a, b task.ID) (task.Task, task.Task, error)
	// ListChildrenForUpdate はトランザクションの中で、parent とその子の行を 1 つの集合として ID 昇順に FOR UPDATE で
	// 押さえ、子(スコープのプロジェクトのもの)を ID 昇順に返す。子が無ければ空のスライス。ロックを待つ間に付いた子も押さえて返す。
	ListChildrenForUpdate(ctx context.Context, ps access.ProjectScope, parent task.ID) ([]task.Task, error)
	// HasChildren は id を親に持つタスクがあるかを返す。
	HasChildren(ctx context.Context, ps access.ProjectScope, id task.ID) (bool, error)
	// ListChildIDs はスコープのプロジェクトの、parent を親に持つタスクの ID を昇順に limit 件まで(0 なら全件)返す。
	// 行は押さえない。無ければ空のスライス。
	ListChildIDs(ctx context.Context, ps access.ProjectScope, parent task.ID, limit int) ([]task.ID, error)
	// Save は本体の列(番号・プロジェクト・作成者を除く)を上書きし、ラベルと担当者を差分で保存する(t に無い行を消し、
	// 無い行を足す。集合を丸ごと消して入れ直さない)。タスクの行を FOR UPDATE で押さえたトランザクションの中で呼ぶ。
	Save(ctx context.Context, ps access.ProjectScope, t task.Task) error
	// Move は from のプロジェクトのタスク t.ID を、t のプロジェクト(to のプロジェクト)・番号・マイルストーンに書き換える。
	// ほかの列は変えない。from のプロジェクトのタスクでなければ ErrNotFound、移し先に同じ番号があれば ErrConflict。
	// タスクの行と移し先のプロジェクトの行を FOR UPDATE で押さえたトランザクションの中で呼ぶ。
	Move(ctx context.Context, from, to access.ProjectScope, t task.Task) error
	// AddAlias は移す前のタスクの ID(プロジェクト pid の番号 n)を、タスク id への旧 ID として保存する。同じ旧 ID が
	// あれば ErrConflict。スコープを受けない書き込みの例外で、タスクを Move で移したのと同じトランザクションの中で、
	// Service だけが呼ぶ(読むときは FindByKey が今のタスクのプロジェクトで可視性を確かめる)。
	AddAlias(ctx context.Context, ws workspace.ID, pid project.ID, n task.Number, id task.ID) error
	// Delete はタスクを、ラベル・担当者・関連・履歴・旧 ID・コメント・購読・通知ごと消す。無ければ ErrNotFound。
	Delete(ctx context.Context, ps access.ProjectScope, id task.ID) error
	// ListByProject はスコープのプロジェクトのタスク(子タスクを含む)を番号順に、after より後ろから size 件まで返す。
	// さらに続きがあれば 2 つ目が true。after はゼロ値なら先頭で、番号だけを使う。無ければ空のスライス。本文は読まない。
	ListByProject(ctx context.Context, ps access.ProjectScope, after task.Cursor, size task.PageSize) ([]SummaryRecord, bool, error)
	// ListAssignedTo はスコープのワークスペースのタスクのうち、who 本人か teams のどれかが担当のものを、スコープの
	// 行為者が見られるプロジェクト(visibleProjectIDs)のものだけ、プロジェクトの作成順、その中は番号順に返す。
	// after・size と 2 つ目の戻り値は ListByProject と同じ(after はプロジェクトと番号を使う)。本文は読まない。
	ListAssignedTo(ctx context.Context, scope access.WorkspaceScope, who principal.Principal, teams []team.ID, after task.Cursor, size task.PageSize) ([]SummaryRecord, bool, error)
	// ListVisible はスコープのワークスペースのタスク(子タスクを含む)のうち、スコープの行為者が見られるプロジェクト
	// (visibleProjectIDs。アーカイブ済みは除く)のものを、プロジェクトの作成順、その中は番号順に返す。
	// after・size と 2 つ目の戻り値は ListAssignedTo と同じ。本文は読まない。
	ListVisible(ctx context.Context, scope access.WorkspaceScope, after task.Cursor, size task.PageSize) ([]SummaryRecord, bool, error)
	// FindByKey はスコープのワークスペースでキーのプロジェクトを引き、その番号のタスクを返す。その番号が移したタスクの
	// 旧 ID なら、移した先のタスクを返す。無い・スコープの行為者が今のタスクのプロジェクトを見られない(visibleProjectIDs
	// に入らない)ときは、区別せず ErrNotFound。
	FindByKey(ctx context.Context, scope access.WorkspaceScope, key task.Key) (task.Task, error)
	// ImportedIssues はスコープのワークスペースの、GitHub のリポジトリ repositoryID の Issue から取り込んだタスクを
	// Issue の番号順に返す。無ければ空のスライス。可視性の例外: 行為者が見られないプロジェクト(visibleProjectIDs に
	// 入らない)のタスクも返す(取り込み済みの印のため)が、Visible を偽にして Task・Key はゼロ値にする。
	ImportedIssues(ctx context.Context, scope access.WorkspaceScope, repositoryID int64) ([]ImportedIssue, error)
	// FindIDByNumber はスコープのプロジェクトの番号 n のタスクの ID を返す。旧 ID は見ない。無ければ ErrNotFound。
	// 行は押さえない。
	FindIDByNumber(ctx context.Context, ps access.ProjectScope, n task.Number) (task.ID, error)
	// LockForRelation は from と to の行を ID 昇順に FOR UPDATE で押さえてから読み、from・to の順に返す。from は
	// スコープのプロジェクトのタスク(ロックを待つ間に移されたものを含めて、違えば ErrNotFound)、to はスコープの
	// ワークスペースの、行為者が見られるプロジェクト(visibleProjectIDs)のタスク(無い・見えなければ ErrValidation の
	// unknown task)。from と to が同じなら同じタスクを 2 つ返す。
	LockForRelation(ctx context.Context, ps access.ProjectScope, from, to task.ID) (task.Task, task.Task, error)
	// CreateRelation は関連を保存する。同じ組・同じ種類の関連があれば ErrConflict。スコープを受けない書き込みの例外で、
	// 両方のタスクの行を LockForRelation(スコープで可視性を確かめる)で押さえた同じトランザクションの中で、Service
	// だけが呼ぶ。複製では、元を FindShared か LockPair で押さえ、複製を Create で保存した同じトランザクションの中で呼ぶ。
	// CreateSubtasksAsAgent では、両方のタスクを Create で保存した同じトランザクションの中で呼ぶ。
	CreateRelation(ctx context.Context, r task.Relation) error
	// DeleteRelation はスコープのプロジェクトのタスク id の関連 rid を消す。id の関連でなければ ErrNotFound。
	DeleteRelation(ctx context.Context, ps access.ProjectScope, id task.ID, rid task.RelationID) error
	// ListRelations はスコープのプロジェクトのタスク id の関連(id が From・To のどちらでも)を作成順に返す。相手の
	// タスクがスコープの行為者から見えない(visibleProjectIDs に入らない)関連は返さない。
	ListRelations(ctx context.Context, ps access.ProjectScope, id task.ID) ([]task.Relation, error)
	// ListBlockers はスコープのプロジェクトのタスク id をブロックしているタスクを、プロジェクト・番号の順に返す。無ければ
	// 空のスライス。可視性の例外: 相手のタスクがスコープの行為者に見えなくても(アーカイブ済みのプロジェクトでも)返す
	// (見えない前提を黙って通さないため)。Service.OpenBlockersAsAgent だけが呼び、ほかのプロジェクトのタスクは件数に
	// してから返す。行はロックしない。
	ListBlockers(ctx context.Context, ps access.ProjectScope, id task.ID) ([]Blocker, error)
	// AppendActivity は履歴の行を足す。
	AppendActivity(ctx context.Context, ws workspace.ID, e activity.Entry) error
	// ListActivities はスコープのプロジェクトのタスク id の履歴のうち、before より古い(ゼロ値なら一番新しい)ものから
	// size 件までを古い順に返す。2 つ目はさらに古い行が残っていること。無ければ空のスライス。本文(body)の変更は
	// From / To を持たない(nil か null。大きいので保存先から読まない)。RelatedTaskID の相手のタスクが
	// スコープの行為者から見えない(visibleProjectIDs に入らない)行は返さない。親(parent)の変更の From / To が
	// 見えないタスクを指すときは null に置き換える(親から外して別のプロジェクトへ移したタスクの、元の親を漏らさない)。
	ListActivities(ctx context.Context, ps access.ProjectScope, id task.ID, before activity.Cursor, size task.PageSize) ([]activity.Entry, bool, error)
	// RemoveTeamAssignee は ws のすべてのタスクの担当者からチーム id を外す。チームを削除するトランザクションの中
	// (TeamDeletionHook)だけが呼ぶ。担当者の差分保存がこの削除を書き戻さないよう、外す前に該当するタスクの行を
	// ID 昇順に FOR UPDATE で押さえる(ロック順はチーム → プロジェクト → タスク)。
	RemoveTeamAssignee(ctx context.Context, ws workspace.ID, id team.ID) error
}

// PullRequestCounts はタスクに紐づいたプルリクエストを状態ごとに数え、読む(appgithub の Repository が満たす)。CountForTask は
// 出来事の写し(閉じる紐づけだけを数える)に、CountsForTasks はタスクの表示(参照も数える)に、TaskPullRequests は
// エージェントの道具(PullRequestsAsAgent)に使う。
type PullRequestCounts interface {
	app.PullRequestCounter
	// CountsForTasks はスコープのプロジェクトのタスク ids それぞれの数を、参照も含めて返す。紐づいたプルリクエストが無い
	// タスクは入れない。
	CountsForTasks(ctx context.Context, ps access.ProjectScope, ids []task.ID) (map[task.ID]github.PullRequestCounts, error)
	// TaskPullRequests はスコープのプロジェクトのタスク t に紐づいたプルリクエストを、CI の結果つきで返す。
	TaskPullRequests(ctx context.Context, ps access.ProjectScope, t task.ID) ([]appgithub.PullRequestView, error)
}

// Notifier はタスクの作成・変更から通知を作り、自動の購読を足す(appnotification.Notifier が満たす)。タスクを
// 保存したのと同じトランザクションの中で、保存に使った ProjectScope と変更の行為者 by で呼ぶ。
type Notifier interface {
	// TaskCreated は作ったタスク t の作成者と担当者を購読にし、担当者へ通知する。
	TaskCreated(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task) error
	// TaskUpdated は before から after への変更で、足された担当者とステータスの変更を通知する。
	TaskUpdated(ctx context.Context, ps access.ProjectScope, by activity.Actor, before, after task.Task) error
}

// WorkRepoFinder はプロジェクトの作業するリポジトリを読む(appproject.WorkRepoRepository が満たす)。
type WorkRepoFinder interface {
	// Find はスコープのプロジェクトの作業するリポジトリを返す。無い・別のプロジェクトのものは ErrNotFound。
	Find(ctx context.Context, ps access.ProjectScope, id project.WorkRepositoryID) (project.WorkRepository, error)
}

// IssueReader は作業するリポジトリの GitHub Issue を読む(appgithub.Service が満たす)。GitHub を呼ぶので、
// トランザクションの外で、ProjectScope で PermTaskWrite を確かめた後にだけ呼ぶ。App が無い・連携が無効なら
// ErrValidation(github not configured)。
type IssueReader interface {
	// OpenIssues は w の開いている Issue を新しい順に返す(PR は除く)。
	OpenIssues(ctx context.Context, ws workspace.ID, w project.WorkRepository) ([]github.IssueObservation, error)
	// Issue は w の Issue を 1 件返す。PR のときも返す。無ければ ErrValidation(unknown issue)。
	Issue(ctx context.Context, ws workspace.ID, w project.WorkRepository, number int) (github.IssueObservation, error)
}

// AttachmentCleaner はタスクの添付を消す(appattachment.Service が満たす)。タスクを消すのと同じトランザクションの
// 中で、タスクの行を消す前に、削除に使った ProjectScope で呼ぶ。
type AttachmentCleaner interface {
	// RemoveForTask はタスク t の添付の行を消し、オブジェクトの削除をコミットの後に登録する。
	RemoveForTask(ctx context.Context, ps access.ProjectScope, t task.ID) error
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

// ProjectReader はプロジェクトとマイルストーンを読む(プロジェクトの Repository が満たす)。
type ProjectReader interface {
	// Find はプロジェクトを返す。可視性は見ないので、ProjectScope を作った後でだけ呼ぶ。
	Find(ctx context.Context, scope access.WorkspaceScope, id project.ID) (project.Project, error)
	// FindIDByKey はワークスペース ws の、今のキーが key のプロジェクトの ID を返す(旧 ID は見ない)。無ければ
	// ErrNotFound。スコープを受けない読み取りの例外で、プルリクエストの取り込み(worker。主体が無くスコープを作れない)の
	// FindForPullRequest だけが呼び、見つけたプロジェクトは AutomationScope で確かめ直す。可視性は見ない。
	FindIDByKey(ctx context.Context, ws workspace.ID, key project.Key) (project.ID, error)
	// FindForUpdate はトランザクションの中でプロジェクトの行を FOR UPDATE で読む。
	FindForUpdate(ctx context.Context, ps access.ProjectScope) (project.Project, error)
	// NextTaskNumber はプロジェクトの行を FOR UPDATE で押さえて連番を 1 つ取る。
	NextTaskNumber(ctx context.Context, ps access.ProjectScope) (int, error)
	// FindMilestoneShared はマイルストーンを FOR SHARE で読む。無い・別のプロジェクトのものは ErrValidation(unknown milestone)。
	FindMilestoneShared(ctx context.Context, ps access.ProjectScope, id project.MilestoneID) (project.Milestone, error)
}

// MembershipFinder はワークスペースの所属を調べる(ワークスペースの Repository が満たす)。
type MembershipFinder interface {
	// FindMembership は p のロールを返す。メンバーでなければ ErrNotFound。
	FindMembership(ctx context.Context, ws workspace.ID, p principal.Principal) (access.WorkspaceRole, error)
	// Find はスコープのワークスペースをメンバーごと返す(担当者の人がサービスアカウントかを見る)。
	Find(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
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
	// FindSharedManyForClone は ids の定義を ID 昇順に FOR SHARE で読む。そのプロジェクトで使えるかは問わない。複製で、
	// 元のタスクが保存済みの値を持つ定義(選択を外したものや、移す前のプロジェクト専用のものを含む)を押さえるためだけに
	// 使う。ワークスペースだけで絞る。無い・別のワークスペースのものは ErrValidation(unknown property)。
	FindSharedManyForClone(ctx context.Context, ps access.ProjectScope, ids []property.ID) ([]property.Definition, error)
	// ListForProject はプロジェクトから見た定義(共通の定義は選択済みかを付ける)を並び順に返す。
	ListForProject(ctx context.Context, ps access.ProjectScope) ([]appproperty.ProjectProperty, error)
}

// Blocker はタスクをブロックしているタスク 1 つ。
type Blocker struct {
	ProjectID project.ID
	Number    task.Number
	Title     task.Title
	StatusID  status.ID
}
