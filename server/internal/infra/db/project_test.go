package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

func newProject(t *testing.T, scope access.WorkspaceScope, key string, vis project.Visibility) project.Project {
	t.Helper()
	k, err := project.NewKey(key)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := project.NewName(key)
	p, err := project.Create(scope, k, n, project.Description{}, calendar.Period{}, vis)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ownerScope(p project.Project, scope access.WorkspaceScope) access.ProjectScope {
	return access.GrantProject(scope, uuid.UUID(p.ID), access.ProjectRoleOwner)
}

type projectFixture struct {
	gdb        *gorm.DB
	repo       *db.ProjectRepository
	alice, bob user.User
	a, b       access.WorkspaceScope
}

func newProjectFixture(t *testing.T) projectFixture {
	t.Helper()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	f := projectFixture{gdb: gdb, repo: db.NewProjectRepository(gdb)}
	f.alice = saveUser(t, users, "a", "Alice", true)
	f.bob = saveUser(t, users, "b", "Bob", true)
	f.a = adminScope(createWorkspace(t, wsRepo, f.alice, "A"), f.alice)
	f.b = adminScope(createWorkspace(t, wsRepo, f.bob, "B"), f.bob)
	return f
}

func TestProjectRepository_KeyUniquePerWorkspace(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	if err := f.repo.Create(ctx, newProject(t, f.a, "TM", project.VisibilityPublic)); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Create(ctx, newProject(t, f.a, "TM", project.VisibilityPrivate)); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("same key in the same workspace: got %v, want ErrConflict", err)
	}
	if err := f.repo.Create(ctx, newProject(t, f.b, "TM", project.VisibilityPublic)); err != nil {
		t.Errorf("same key in another workspace: %v", err)
	}
}

// 期間・状態・参加者などを保存して読み戻せる。連番は保存で戻らない。別のワークスペースのスコープでは読めない。
func TestProjectRepository_SaveAndFind(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	p := newProject(t, f.a, "TM", project.VisibilityPrivate)
	if err := f.repo.Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	ps := ownerScope(p, f.a)
	tx := db.Tx{DB: f.gdb}
	err := tx.InTx(ctx, func(ctx context.Context) error {
		n, err := f.repo.NextTaskNumber(ctx, ps)
		if err != nil || n != 1 {
			t.Errorf("first number = %d, %v", n, err)
		}
		n, err = f.repo.NextTaskNumber(ctx, ps)
		if err != nil || n != 2 {
			t.Errorf("second number = %d, %v", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	start, _ := calendar.ParseDate("2026-12-01")
	end, _ := calendar.ParseDate("2026-12-31")
	period, _ := calendar.NewPeriod(start, true, end, true)
	name, _ := project.NewName("改名")
	bobP := project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(f.bob.ID)}
	err = tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := f.repo.FindForUpdate(ctx, ps)
		if err != nil {
			return err
		}
		cur, err = cur.Update(ps, name, cur.Description, period, project.StatusInProgress, project.VisibilityPublic)
		if err != nil {
			return err
		}
		if cur, err = cur.AddParticipant(ps, bobP, true); err != nil {
			return err
		}
		if cur, err = cur.EditContext(ps, mustContext(t, "# 方針")); err != nil {
			return err
		}
		return f.repo.Save(ctx, ps, cur)
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := f.repo.Find(ctx, f.a, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := got.Period.Start()
	ge, _ := got.Period.End()
	if got.Name.String() != "改名" || gs.String() != "2026-12-01" || ge.String() != "2026-12-31" ||
		!got.Status.IsInProgress() || !got.Visibility.IsPublic() || got.Context.String() != "# 方針" ||
		got.Owner != f.alice.ID || len(got.Participants) != 2 || got.Key.String() != "TM" {
		t.Errorf("got %+v", got)
	}
	if _, err := f.repo.Find(ctx, f.b, p.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace: got %v, want ErrNotFound", err)
	}
	err = tx.InTx(ctx, func(ctx context.Context) error {
		if n, err := f.repo.NextTaskNumber(ctx, ps); err != nil || n != 3 {
			t.Errorf("number after save = %d, %v", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 参加者を外す保存は、その行だけを消す。
	err = tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := f.repo.FindForUpdate(ctx, ps)
		if err != nil {
			return err
		}
		if cur, err = cur.RemoveParticipant(ps, bobP); err != nil {
			return err
		}
		return f.repo.Save(ctx, ps, cur)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := f.repo.Find(ctx, f.a, p.ID); len(got.Participants) != 1 || got.Participants[0].ID != uuid.UUID(f.alice.ID) {
		t.Errorf("participants after remove: %+v", got.Participants)
	}
}

func mustContext(t *testing.T, raw string) project.Context {
	t.Helper()
	c, err := project.NewContext(raw)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// アーカイブは日時ごと保存して読み戻せ、解除すると未アーカイブに戻る。
func TestProjectRepository_SaveArchived(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	p := newProject(t, f.a, "TM", project.VisibilityPublic)
	if err := f.repo.Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	ps := ownerScope(p, f.a)
	tx := db.Tx{DB: f.gdb}
	now := time.Date(2026, 12, 13, 10, 20, 30, 0, time.UTC)
	err := tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := f.repo.FindForUpdate(ctx, ps)
		if err != nil {
			return err
		}
		if cur, err = cur.Archive(ps, now); err != nil {
			return err
		}
		return f.repo.Save(ctx, ps, cur)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Find(ctx, f.a, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsArchived() || !got.ArchivedAt.Truncate(time.Second).Equal(now) {
		t.Errorf("archived_at = %v, want %v", got.ArchivedAt, now)
	}

	err = tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := f.repo.FindForUpdate(ctx, ps)
		if err != nil {
			return err
		}
		if cur, err = cur.Unarchive(ps); err != nil {
			return err
		}
		return f.repo.Save(ctx, ps, cur)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err = f.repo.Find(ctx, f.a, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.IsArchived() {
		t.Errorf("archived_at = %v, want nil", got.ArchivedAt)
	}
}

// エージェントの行為者には、公開のものと、エージェントとして直接参加している非公開のものだけを返す。
func TestVisibleProjectIDs_AgentParticipant(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	agentID := uuid.New()
	joined := newProject(t, f.a, "JOIN", project.VisibilityPrivate)
	joined, err := joined.AddParticipant(ownerScope(joined, f.a), project.Participant{Kind: project.ParticipantAgent, ID: agentID}, true)
	if err != nil {
		t.Fatal(err)
	}
	notJoined := newProject(t, f.a, "SEC", project.VisibilityPrivate)
	// 人の参加者として同じ ID がいても、エージェントには見えない。
	notJoined, err = notJoined.AddParticipant(ownerScope(notJoined, f.a), project.Participant{Kind: project.ParticipantUser, ID: agentID}, true)
	if err != nil {
		t.Fatal(err)
	}
	public := newProject(t, f.a, "PUB", project.VisibilityPublic)
	for _, p := range []project.Project{joined, notJoined, public} {
		if err := f.repo.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	scope := access.GrantWorkspace(f.a.WorkspaceID(), principal.Principal{Kind: principal.KindAgent, ID: agentID}, access.RoleMember)
	list, err := f.repo.List(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	got := map[project.ID]bool{}
	for _, p := range list {
		got[p.ID] = true
	}
	if len(list) != 2 || !got[joined.ID] || !got[public.ID] {
		t.Errorf("visible = %+v, want the joined private and the public project", got)
	}
}
