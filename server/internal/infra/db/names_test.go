package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// 人・エージェント・チームの表示名が引ける。別のワークスペースのエージェント・チーム、メンバーでない人、無い ID は
// map に入らない。
func TestNameResolver(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	agents := db.NewAgentRepository(gdb)
	teams := db.NewTeamRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	outsider := saveUser(t, users, "o", "Outsider", true)
	ws := createWorkspace(t, wsRepo, alice, "W")
	other := createWorkspace(t, wsRepo, outsider, "X")

	mine := newAgent(t, ws.ID, "coder", "Coder")
	theirs := newAgent(t, other.ID, "writer", "Writer")
	for _, a := range []agent.Agent{mine, theirs} {
		if err := agents.Create(ctx, a, []byte("sealed")); err != nil {
			t.Fatal(err)
		}
	}
	myTeam := createTeam(t, teams, access.GrantWorkspace(uuid.UUID(ws.ID), alice.ID.Principal(), access.RoleAdmin), "dev")
	theirTeam := createTeam(t, teams, access.GrantWorkspace(uuid.UUID(other.ID), outsider.ID.Principal(), access.RoleAdmin), "ops")
	missing := principal.Principal{Kind: principal.KindUser, ID: uuid.New()}

	people, teamNames, err := db.NewNameResolver(gdb).Names(ctx, ws.ID,
		[]principal.Principal{alice.ID.Principal(), outsider.ID.Principal(), mine.Principal(), theirs.Principal(), missing},
		[]team.ID{myTeam.ID, theirTeam.ID, team.ID(uuid.New())})
	if err != nil {
		t.Fatal(err)
	}
	wantPeople := map[principal.Principal]string{alice.ID.Principal(): "Alice", mine.Principal(): "Coder"}
	if len(people) != len(wantPeople) {
		t.Errorf("people = %v, want %v", people, wantPeople)
	}
	for p, name := range wantPeople {
		if people[p] != name {
			t.Errorf("people[%v] = %q, want %q", p, people[p], name)
		}
	}
	if len(teamNames) != 1 || teamNames[myTeam.ID] != "dev" {
		t.Errorf("teams = %v, want only dev", teamNames)
	}

	people, teamNames, err = db.NewNameResolver(gdb).Names(ctx, ws.ID, nil, nil)
	if err != nil || len(people) != 0 || len(teamNames) != 0 {
		t.Errorf("empty input: %v, %v, %v", people, teamNames, err)
	}
}
