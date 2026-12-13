package db_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

func newAgent(t *testing.T, ws workspace.ID, name, display string) agent.Agent {
	t.Helper()
	n, err := agent.NewName(name)
	if err != nil {
		t.Fatal(err)
	}
	d, err := user.NewDisplayName(display)
	if err != nil {
		t.Fatal(err)
	}
	return agent.Agent{ID: agent.NewID(), WorkspaceID: ws, Name: n, DisplayName: d, Model: agent.DefaultModel, Effort: agent.DefaultEffort}
}

func TestAgentRepository_CreateFindList(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	ws := createWorkspace(t, wsRepo, alice, "W")

	first := newAgent(t, ws.ID, "coder", "Coder")
	first.Instructions = "やること"
	second := newAgent(t, ws.ID, "writer", "Writer")
	for _, a := range []agent.Agent{first, second} {
		if err := repo.Create(ctx, a); err != nil {
			t.Fatal(err)
		}
	}

	got, err := repo.Find(ctx, ws.ID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CreatedAt.IsZero() {
		t.Error("CreatedAt not set")
	}
	got.CreatedAt = first.CreatedAt
	if got != first {
		t.Errorf("got %+v, want %+v", got, first)
	}
	list, err := repo.List(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Errorf("list = %+v", list)
	}
	role, err := wsRepo.FindMembership(ctx, ws.ID, first.Principal())
	if err != nil || role != access.RoleMember {
		t.Errorf("membership = %q, %v", role, err)
	}
	if first.Principal().Kind != principal.KindAgent {
		t.Errorf("kind = %q", first.Principal().Kind)
	}
}

func TestAgentRepository_DuplicateName(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	w1 := createWorkspace(t, wsRepo, alice, "W1")
	w2 := createWorkspace(t, wsRepo, alice, "W2")

	if err := repo.Create(ctx, newAgent(t, w1.ID, "coder", "Coder")); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, newAgent(t, w1.ID, "coder", "Other")); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
	if err := repo.Create(ctx, newAgent(t, w2.ID, "coder", "Coder")); err != nil {
		t.Errorf("other workspace: %v", err)
	}
}

func TestAgentRepository_Update(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	ws := createWorkspace(t, wsRepo, alice, "W")
	a := newAgent(t, ws.ID, "coder", "Coder")
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}

	a.Model = agent.ModelHaiku55
	a.Instructions = "変えた"
	if err := repo.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Find(ctx, ws.ID, a.ID)
	if err != nil || got.Model != agent.ModelHaiku55 || got.Instructions != "変えた" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestAgentRepository_OtherWorkspace(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	w1 := createWorkspace(t, wsRepo, alice, "W1")
	w2 := createWorkspace(t, wsRepo, alice, "W2")
	a := newAgent(t, w1.ID, "coder", "Coder")
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}

	if _, err := repo.Find(ctx, w2.ID, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Find err = %v, want ErrNotFound", err)
	}
	if err := repo.Delete(ctx, w2.ID, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Delete err = %v, want ErrNotFound", err)
	}
	moved := a
	moved.WorkspaceID = w2.ID
	if err := repo.Update(ctx, moved); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Update err = %v, want ErrNotFound", err)
	}
	if _, err := repo.Find(ctx, w1.ID, a.ID); err != nil {
		t.Errorf("agent must remain: %v", err)
	}
	if _, err := repo.Find(ctx, w1.ID, agent.ID(uuid.New())); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown id err = %v", err)
	}
}

func TestAgentRepository_DeleteRemovesMember(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	ws := createWorkspace(t, wsRepo, alice, "W")
	a := newAgent(t, ws.ID, "coder", "Coder")
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, ws.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Find(ctx, ws.ID, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Find err = %v", err)
	}
	if _, err := wsRepo.FindMembership(ctx, ws.ID, a.Principal()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("membership err = %v, want ErrNotFound", err)
	}
}

func TestWorkspaceRepository_MembersIncludeAgent(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	ws := createWorkspace(t, wsRepo, alice, "W")
	a := newAgent(t, ws.ID, "coder", "コーダー")
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}

	got, err := wsRepo.Find(ctx, access.GrantWorkspace(uuid.UUID(ws.ID), alice.ID.Principal(), access.RoleAdmin))
	if err != nil {
		t.Fatal(err)
	}
	want := workspace.Member{Principal: a.Principal(), DisplayName: a.DisplayName, Role: access.RoleMember}
	var found bool
	for _, m := range got.Members {
		if m == want {
			found = true
		}
	}
	if !found || len(got.Members) != 2 {
		t.Errorf("members = %+v, want to include %+v", got.Members, want)
	}
	list, err := wsRepo.ListByPrincipal(ctx, alice.ID.Principal())
	if err != nil || len(list) != 1 || len(list[0].Members) != 2 {
		t.Errorf("ListByPrincipal = %+v, %v", list, err)
	}
}

func TestWorkspaceRepository_SaveKeepsAgent(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	bob := saveUser(t, users, "b", "Bob", false)
	ws := createWorkspace(t, wsRepo, alice, "W")
	ws.Members = append(ws.Members, memberOf(bob, access.RoleMember))
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	a := newAgent(t, ws.ID, "coder", "Coder")
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}

	loaded, err := wsRepo.Find(ctx, access.GrantWorkspace(uuid.UUID(ws.ID), alice.ID.Principal(), access.RoleAdmin))
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range loaded.Members {
		if m.Principal == bob.ID.Principal() {
			loaded.Members[i].Role = access.RoleAdmin
		}
	}
	if err := wsRepo.Save(ctx, loaded); err != nil {
		t.Fatal(err)
	}
	if role, err := wsRepo.FindMembership(ctx, ws.ID, a.Principal()); err != nil || role != access.RoleMember {
		t.Errorf("agent membership = %q, %v", role, err)
	}
	if role, _ := wsRepo.FindMembership(ctx, ws.ID, bob.ID.Principal()); role != access.RoleAdmin {
		t.Errorf("bob role = %q", role)
	}
}

// Save は人のメンバーの行だけを書く。エージェントを読む前・消す前に読んだ集約で保存しても、エージェントのメンバーの行を
// 消したり書き戻したりしない。
func TestWorkspaceRepository_SaveIgnoresAgentRows(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	bob := saveUser(t, users, "b", "Bob", false)
	ws := createWorkspace(t, wsRepo, alice, "W")
	ws.Members = append(ws.Members, memberOf(bob, access.RoleMember))
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	scope := access.GrantWorkspace(uuid.UUID(ws.ID), alice.ID.Principal(), access.RoleAdmin)
	promoteBob := func(w workspace.Workspace) {
		t.Helper()
		for i, m := range w.Members {
			if m.Principal == bob.ID.Principal() {
				w.Members[i].Role = access.RoleAdmin
			}
		}
		if err := wsRepo.Save(ctx, w); err != nil {
			t.Fatal(err)
		}
	}

	// (a) エージェントを作る前に読んだ集約で保存しても、作ったエージェントのメンバーの行は残る。
	before, err := wsRepo.Find(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	a := newAgent(t, ws.ID, "coder", "Coder")
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	promoteBob(before)
	if role, err := wsRepo.FindMembership(ctx, ws.ID, a.Principal()); err != nil || role != access.RoleMember {
		t.Errorf("agent membership after stale save = %q, %v; want member", role, err)
	}

	// (b) エージェントを消す前に読んだ集約で保存しても、消したエージェントのメンバーの行を書き戻さない。
	withAgent, err := wsRepo.Find(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, ws.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	promoteBob(withAgent)
	if _, err := wsRepo.FindMembership(ctx, ws.ID, a.Principal()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("deleted agent membership after stale save: err = %v, want ErrNotFound", err)
	}
}

// Exists はそのワークスペースのエージェントだけを true にする。
func TestAgentRepository_Exists(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	w1 := createWorkspace(t, wsRepo, alice, "W1")
	w2 := createWorkspace(t, wsRepo, alice, "W2")
	a := newAgent(t, w1.ID, "coder", "Coder")
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		ws   workspace.ID
		id   uuid.UUID
		want bool
	}{
		{"同じワークスペース", w1.ID, uuid.UUID(a.ID), true},
		{"別のワークスペース", w2.ID, uuid.UUID(a.ID), false},
		{"無い ID", w1.ID, uuid.New(), false},
		{"人の ID", w1.ID, uuid.UUID(alice.ID), false},
	}
	for _, c := range cases {
		got, err := repo.Exists(ctx, c.ws, c.id)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v, %v, want %v", c.name, got, err, c.want)
		}
	}
}

// RemoveAgentParticipant はそのワークスペースのエージェントの参加者の行だけを消す。
func TestProjectRepository_RemoveAgentParticipant(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	id := uuid.New()
	asAgent := project.Participant{Kind: project.ParticipantAgent, ID: id}
	asUser := project.Participant{Kind: project.ParticipantUser, ID: id}
	pa := newProject(t, f.a, "PA", project.VisibilityPrivate)
	pa, err := pa.AddParticipant(ownerScope(pa, f.a), asAgent, true)
	if err != nil {
		t.Fatal(err)
	}
	if pa, err = pa.AddParticipant(ownerScope(pa, f.a), asUser, true); err != nil {
		t.Fatal(err)
	}
	pb := newProject(t, f.b, "PB", project.VisibilityPrivate)
	if pb, err = pb.AddParticipant(ownerScope(pb, f.b), asAgent, true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []project.Project{pa, pb} {
		if err := f.repo.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	if err := f.repo.RemoveAgentParticipant(ctx, workspace.ID(f.a.WorkspaceID()), id); err != nil {
		t.Fatal(err)
	}
	gotA, err := f.repo.Find(ctx, f.a, pa.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(gotA.Participants, asAgent) || !slices.Contains(gotA.Participants, asUser) {
		t.Errorf("A participants = %+v, want the agent removed and the user kept", gotA.Participants)
	}
	gotB, err := f.repo.Find(ctx, f.b, pb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(gotB.Participants, asAgent) {
		t.Errorf("B participants = %+v, want the agent kept", gotB.Participants)
	}
}

func TestAgentRepositoryRoundTripsEffort(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	repo := db.NewAgentRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	ws := createWorkspace(t, wsRepo, alice, "W")
	a := newAgent(t, ws.ID, "coder", "Coder")
	a.Effort = agent.EffortLow
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Find(ctx, ws.ID, a.ID)
	if err != nil || got.Effort != agent.EffortLow {
		t.Fatalf("created effort: got %+v, %v", got, err)
	}

	a.Effort = agent.EffortMax
	if err := repo.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err = repo.Find(ctx, ws.ID, a.ID)
	if err != nil || got.Effort != agent.EffortMax {
		t.Fatalf("updated effort: got %+v, %v", got, err)
	}
}

// effort の列が無いころの agents の行は、AutoMigrate で列を足したときに high が入る。
func TestAgentExistingRowsDefaultToHighEffort(t *testing.T) {
	gdb := dbtest.New(t)
	t.Cleanup(func() { _ = db.Migrate(gdb) })
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	alice := saveUser(t, users, "a", "Alice", true)
	ws := createWorkspace(t, wsRepo, alice, "W")
	if err := gdb.Exec("ALTER TABLE agents DROP COLUMN effort").Error; err != nil {
		t.Fatal(err)
	}
	// 列を消した表に、旧い形の行を直接入れる(この表を読む文を、列を足す前に準備させない)。
	id := uuid.New()
	err := gdb.Exec(
		"INSERT INTO agents (id, workspace_id, name, display_name, model, created_at, updated_at) VALUES (?, ?, ?, ?, ?, now(), now())",
		id, uuid.UUID(ws.ID), "coder", "Coder", string(agent.DefaultModel)).Error
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(gdb); err != nil {
		t.Fatal(err)
	}
	// 共有の接続に残った準備済みの文は列の変更に追いつけないので、Find は通さず列を直接読む。
	var got struct{ Effort string }
	if err := gdb.Raw("SELECT effort FROM agents WHERE id = ?", id).Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Effort != string(agent.EffortHigh) {
		t.Errorf("effort = %q, want high", got.Effort)
	}
}
