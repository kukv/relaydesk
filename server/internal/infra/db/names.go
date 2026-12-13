package db

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// NameResolver は appagentrun.NameResolver を満たす。人の表示名は users から、ワークスペースのメンバーの人だけを
// 引く。エージェントは agents、チームは teams から、そのワークスペースのものだけを引く。
type NameResolver struct {
	DB *gorm.DB
}

func NewNameResolver(db *gorm.DB) *NameResolver {
	return &NameResolver{DB: db}
}

var _ appagentrun.NameResolver = (*NameResolver)(nil)

type idName struct {
	ID   uuid.UUID
	Name string
}

// Names は ps の人・エージェントの表示名と、teams のチームの名前を返す。無いもの・ws のものでないものは map に入らない。
// 読み取りのスコープの例外(生のワークスペース ID)。理由は appagentrun.NameResolver の doc コメント。
func (r *NameResolver) Names(ctx context.Context, ws workspace.ID, ps []principal.Principal, teams []team.ID) (map[principal.Principal]string, map[team.ID]string, error) {
	var userIDs, agentIDs []uuid.UUID
	for _, p := range ps {
		switch {
		case p.Kind.IsUser():
			userIDs = append(userIDs, p.ID)
		case p.Kind.IsAgent():
			agentIDs = append(agentIDs, p.ID)
		}
	}
	people := map[principal.Principal]string{}
	if len(userIDs) > 0 {
		var rows []idName
		err := conn(ctx, r.DB).Table("users AS u").Select("u.id, u.display_name AS name").
			Joins("JOIN workspace_members AS wm ON wm.principal_id = u.id AND wm.principal_kind = ? AND wm.workspace_id = ?",
				string(principal.KindUser), uuid.UUID(ws)).
			Where("u.id IN ?", userIDs).Scan(&rows).Error
		if err != nil {
			return nil, nil, fmt.Errorf("resolve user names: %w", err)
		}
		for _, row := range rows {
			people[principal.Principal{Kind: principal.KindUser, ID: row.ID}] = row.Name
		}
	}
	if len(agentIDs) > 0 {
		var rows []idName
		err := conn(ctx, r.DB).Model(&agentRow{}).Select("id, display_name AS name").
			Where("workspace_id = ? AND id IN ?", uuid.UUID(ws), agentIDs).Scan(&rows).Error
		if err != nil {
			return nil, nil, fmt.Errorf("resolve agent names: %w", err)
		}
		for _, row := range rows {
			people[principal.Principal{Kind: principal.KindAgent, ID: row.ID}] = row.Name
		}
	}
	teamNames := map[team.ID]string{}
	if len(teams) > 0 {
		ids := make([]uuid.UUID, 0, len(teams))
		for _, id := range teams {
			ids = append(ids, uuid.UUID(id))
		}
		var rows []idName
		err := conn(ctx, r.DB).Model(&teamRow{}).Select("id, name").
			Where("workspace_id = ? AND id IN ?", uuid.UUID(ws), ids).Scan(&rows).Error
		if err != nil {
			return nil, nil, fmt.Errorf("resolve team names: %w", err)
		}
		for _, row := range rows {
			teamNames[team.ID(row.ID)] = row.Name
		}
	}
	return people, teamNames, nil
}
