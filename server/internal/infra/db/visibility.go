package db

import (
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

// visibleProjectIDs は scope の行為者が見られるプロジェクトの ID を返す副問い合わせ。scope のワークスペースの
// プロジェクトのうち、公開のもの、本人が人の参加者のもの、本人が入っているチームが参加チームのものを返す。
// エージェントの行為者は、公開のものと、本人がエージェントの参加者のものだけ(エージェントはチームに入らない)。
// ワークスペース管理者も例外にしない。
// domain の Project.RoleFor(VisibleTo)と同じ条件で、プロジェクトをまたいで読むメソッドはすべてこれで絞る。
// c には新しいセッション(conn の戻り値)を渡す。
func visibleProjectIDs(c *gorm.DB, scope access.WorkspaceScope) *gorm.DB {
	ws := scope.WorkspaceID()
	public := string(project.VisibilityPublic)
	q := c.Model(&projectRow{}).Select("projects.id").Where("projects.workspace_id = ?", ws)
	who := scope.Principal()
	if !who.Kind.IsUser() {
		return q.Where(`(projects.visibility = ? OR EXISTS (
			SELECT 1 FROM project_participants AS pp
			WHERE pp.project_id = projects.id AND pp.workspace_id = ? AND pp.kind = ? AND pp.participant_id = ?))`,
			public, ws, string(project.ParticipantAgent), who.ID)
	}
	return q.Where(`(projects.visibility = ? OR EXISTS (
		SELECT 1 FROM project_participants AS pp
		WHERE pp.project_id = projects.id AND pp.workspace_id = ? AND (
			(pp.kind = ? AND pp.participant_id = ?) OR
			(pp.kind = ? AND pp.participant_id IN (
				SELECT tm.team_id FROM team_members AS tm WHERE tm.workspace_id = ? AND tm.user_id = ?)))))`,
		public, ws, string(project.ParticipantUser), who.ID, string(project.ParticipantTeam), ws, who.ID)
}
