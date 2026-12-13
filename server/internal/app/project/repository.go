package appproject

import (
	"context"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repository はプロジェクトと参加者の永続化。同じワークスペースに同じキーのプロジェクトがあれば ErrConflict。
type Repository interface {
	// Create はプロジェクトを参加者ごと保存する。
	Create(ctx context.Context, p project.Project) error
	// Find はスコープのワークスペースのプロジェクトを返す。ワークスペースで絞るだけで、可視性は見ない
	// (ProjectScope を作るための読み取り。可視性は Service が RoleFor で判定する)。無ければ ErrNotFound。
	Find(ctx context.Context, scope access.WorkspaceScope, id project.ID) (project.Project, error)
	// FindForUpdate はトランザクションの中でプロジェクトの行を FOR UPDATE で読み、その後で参加者を読む。
	FindForUpdate(ctx context.Context, ps access.ProjectScope) (project.Project, error)
	// Save は本体の列(キー・連番を除く)を上書きし、参加者を差分で保存する(p に無い行を消し、無い行を足す。
	// 集合を丸ごと消して入れ直さない)。
	Save(ctx context.Context, ps access.ProjectScope, p project.Project) error
	// List はスコープの行為者が見られるプロジェクトを作成順に返す(visibleProjectIDs で絞る)。無ければ空のスライス。
	List(ctx context.Context, scope access.WorkspaceScope) ([]project.Project, error)
	// CreateMilestone はスコープのプロジェクトにマイルストーンを保存する。
	CreateMilestone(ctx context.Context, ps access.ProjectScope, m project.Milestone) error
	// FindMilestoneForUpdate はスコープのプロジェクトのマイルストーンの行を FOR UPDATE で読む。トランザクションの中で
	// 呼ぶ。無い・別のプロジェクトのものなら ErrNotFound(存在を区別しない)。
	FindMilestoneForUpdate(ctx context.Context, ps access.ProjectScope, id project.MilestoneID) (project.Milestone, error)
	// SaveMilestone はマイルストーンの名前・説明・期間・状態を上書きする。別のプロジェクトのものは ErrNotFound。
	SaveMilestone(ctx context.Context, ps access.ProjectScope, m project.Milestone) error
	// DeleteMilestone はスコープのプロジェクトのマイルストーンの行を消し、同じトランザクションの中でそのマイルストーンの
	// タスクから外す(tasks.milestone_id を NULL にする)。無い・別のプロジェクトのものなら ErrNotFound。
	DeleteMilestone(ctx context.Context, ps access.ProjectScope, id project.MilestoneID) error
	// ListMilestones はスコープのプロジェクトのマイルストーンを期限の昇順に返す(期限なしは最後、同じ期限は ID 順)。
	// 無ければ空のスライス。
	ListMilestones(ctx context.Context, ps access.ProjectScope) ([]project.Milestone, error)
	// FindMilestoneShared はタスクの本文で渡されたマイルストーンの参照用の読み取り。行を FOR SHARE で押さえる。
	// 無い・別のプロジェクトのものなら、区別せず ErrValidation(unknown milestone)。
	FindMilestoneShared(ctx context.Context, ps access.ProjectScope, id project.MilestoneID) (project.Milestone, error)
	// OwnedBy は uid が ws のどれかのプロジェクトのオーナーかを返す。スコープを持たないのは、ワークスペースから
	// メンバーを外すトランザクションの中(MemberRemovalHook)からだけ呼ぶため。
	OwnedBy(ctx context.Context, ws workspace.ID, uid user.ID) (bool, error)
	// RemoveUserParticipant は ws のすべてのプロジェクトの人の参加者から uid を外す。MemberRemovalHook だけが呼ぶ。
	RemoveUserParticipant(ctx context.Context, ws workspace.ID, uid user.ID) error
	// RemoveAgentParticipant は ws のすべてのプロジェクトのエージェントの参加者から id を外す。エージェントを消す
	// トランザクションの中(MemberRemovalHook)だけが呼ぶ。
	RemoveAgentParticipant(ctx context.Context, ws workspace.ID, id uuid.UUID) error
	// RemoveTeamParticipant は ws のすべてのプロジェクトの参加チームから id を外す。チームを削除するトランザクションの
	// 中(TeamDeletionHook)だけが呼ぶ。参加者の差分保存がこの削除を書き戻さないよう、外す前に該当するプロジェクトの
	// 行を ID 昇順に FOR UPDATE で押さえる(ロック順はチーム → プロジェクト)。
	RemoveTeamParticipant(ctx context.Context, ws workspace.ID, id team.ID) error
	// NextTaskNumber はプロジェクトの行を FOR UPDATE で押さえて next_task_number を 1 増やし、増やす前の値を返す。
	// トランザクションの中で呼ぶ。
	NextTaskNumber(ctx context.Context, ps access.ProjectScope) (int, error)
}

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
	// AgentScope はエージェント a のスコープを作る。ws のエージェントでなければ ErrNotFound。
	AgentScope(ctx context.Context, ws workspace.ID, a agent.ID) (access.WorkspaceScope, error)
}

// Agents はエージェントの存在を調べる(infra/db の AgentRepository が満たす)。
type Agents interface {
	// Exists は id が ws のエージェントかを返す。
	Exists(ctx context.Context, ws workspace.ID, id uuid.UUID) (bool, error)
}

// MembershipChecker はワークスペースの行を押さえ、所属とメンバーを調べる(ワークスペースの Repository が満たす)。
type MembershipChecker interface {
	// Find はスコープのワークスペースをメンバーごと返す。
	Find(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
	// LockWorkspaceShared はトランザクションの中でワークスペースの行を FOR SHARE で読む。無ければ ErrNotFound。
	LockWorkspaceShared(ctx context.Context, ws workspace.ID) error
	// FindMembership は p のロールを返す。メンバーでなければ ErrNotFound。
	FindMembership(ctx context.Context, ws workspace.ID, p principal.Principal) (access.WorkspaceRole, error)
}

// TeamFinder はチームを読む(チームの Repository が満たす)。appteam.Service に依存しないのは、appteam.Service が
// このパッケージのフックを受け取るため(構築の循環を避ける)。
type TeamFinder interface {
	// List はスコープのワークスペースのチームをメンバーごと返す。
	List(ctx context.Context, scope access.WorkspaceScope) ([]team.Team, error)
	// ListByMember は uid が入っているチームを返す。
	ListByMember(ctx context.Context, scope access.WorkspaceScope, uid user.ID) ([]team.Team, error)
	// FindSharedMany は ids のチームを ID 昇順に FOR SHARE で読む。無ければ ErrValidation(unknown team)。
	FindSharedMany(ctx context.Context, scope access.WorkspaceScope, ids []team.ID) ([]team.Team, error)
}
