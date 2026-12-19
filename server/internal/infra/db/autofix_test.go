package db_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

type autofixFixture struct {
	projectFixture
	settings *db.AutofixRepository
	repos    *db.WorkRepoRepository
	now      time.Time
}

func newAutofixFixture(t *testing.T) autofixFixture {
	t.Helper()
	f := newProjectFixture(t)
	return autofixFixture{
		projectFixture: f, settings: db.NewAutofixRepository(f.gdb), repos: db.NewWorkRepoRepository(f.gdb),
		now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
	}
}

// project はスコープ scope のワークスペースにプロジェクトを作り、GitHub のリポジトリ ghID を作業リポジトリに登録する。
func (f autofixFixture) project(t *testing.T, scope access.WorkspaceScope, key string, ghID int64) (access.ProjectScope, project.WorkRepository) {
	t.Helper()
	p := newProject(t, scope, key, project.VisibilityPublic)
	if err := f.repo.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	ps := ownerScope(p, scope)
	w := newWorkRepo(t, ps, ghID, "your-org/app")
	if err := f.repos.Create(context.Background(), ps, w); err != nil {
		t.Fatal(err)
	}
	return ps, w
}

func (f autofixFixture) enabled(t *testing.T, ps access.ProjectScope, w project.WorkRepository, a agent.ID) project.AutofixSettings {
	t.Helper()
	s, err := project.DefaultAutofixSettings(project.ID(ps.ProjectID())).Enable(ps, w.ID, a, user.ID(uuid.New()), f.now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// 行が無ければオフの既定値。保存した値をそのまま読める(オフにしても選んだ値は残る)。
func TestAutofixRepository_FindAndSave(t *testing.T) {
	ctx := context.Background()
	f := newAutofixFixture(t)
	ps, w := f.project(t, f.a, "PP", 100)
	got, err := f.settings.Find(ctx, ps)
	if err != nil {
		t.Fatal(err)
	}
	if got != project.DefaultAutofixSettings(project.ID(ps.ProjectID())) {
		t.Errorf("default = %+v", got)
	}
	on := f.enabled(t, ps, w, agent.NewID())
	if err := f.settings.Save(ctx, ps, on); err != nil {
		t.Fatal(err)
	}
	if got, err = f.settings.FindForUpdate(ctx, ps); err != nil || got != on {
		t.Errorf("after save = %+v, %v, want %+v", got, err, on)
	}
	off, err := on.Disable(ps)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.settings.Save(ctx, ps, off); err != nil {
		t.Fatal(err)
	}
	if got, err = f.settings.Find(ctx, ps); err != nil || got != off {
		t.Errorf("after disable = %+v, %v, want %+v", got, err, off)
	}
	// スコープと違うプロジェクトの値は書かない。
	qs, _ := f.project(t, f.a, "QQ", 200)
	if err := f.settings.Save(ctx, qs, on); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("mismatched scope err = %v, want ErrNotFound", err)
	}
}

// オンの設定だけを GitHub のリポジトリ ID で引く。オフの行・別のワークスペースは ErrNotFound。
func TestAutofixRepository_EnabledForRepository(t *testing.T) {
	ctx := context.Background()
	f := newAutofixFixture(t)
	ps, w := f.project(t, f.a, "PP", 100)
	wsA, wsB := workspace.ID(f.a.WorkspaceID()), workspace.ID(f.b.WorkspaceID())
	if _, err := f.settings.EnabledForRepository(ctx, wsA, 100); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("no row err = %v, want ErrNotFound", err)
	}
	on := f.enabled(t, ps, w, agent.NewID())
	if err := f.settings.Save(ctx, ps, on); err != nil {
		t.Fatal(err)
	}
	if got, err := f.settings.EnabledForRepository(ctx, wsA, 100); err != nil || got != on {
		t.Errorf("enabled = %+v, %v, want %+v", got, err, on)
	}
	if _, err := f.settings.EnabledForRepository(ctx, wsB, 100); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace err = %v, want ErrNotFound", err)
	}
	if _, err := f.settings.EnabledForRepository(ctx, wsA, 101); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other repository err = %v, want ErrNotFound", err)
	}
	off, _ := on.Disable(ps)
	if err := f.settings.Save(ctx, ps, off); err != nil {
		t.Fatal(err)
	}
	if _, err := f.settings.EnabledForRepository(ctx, wsA, 100); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("off row err = %v, want ErrNotFound", err)
	}
}

// 同じワークスペースで同じ GitHub のリポジトリをオンにできるのは 1 つのプロジェクトだけ(同時にオンにしても、
// 後の方の保存が ErrConflict)。オフの行や、別のワークスペースは数えない。
func TestAutofixRepository_OneEnabledPerRepository(t *testing.T) {
	ctx := context.Background()
	f := newAutofixFixture(t)
	ps, pw := f.project(t, f.a, "PP", 100)
	qs, qw := f.project(t, f.a, "QQ", 100)
	bs, bw := f.project(t, f.b, "BB", 100)
	if err := f.settings.Save(ctx, ps, f.enabled(t, ps, pw, agent.NewID())); err != nil {
		t.Fatal(err)
	}
	q := f.enabled(t, qs, qw, agent.NewID())
	if err := f.settings.Save(ctx, qs, q); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("second enabled err = %v, want ErrConflict", err)
	}
	off, _ := q.Disable(qs)
	if err := f.settings.Save(ctx, qs, off); err != nil {
		t.Errorf("off row err = %v", err)
	}
	if err := f.settings.Save(ctx, bs, f.enabled(t, bs, bw, agent.NewID())); err != nil {
		t.Errorf("other workspace err = %v", err)
	}
}

// エージェントを消すと、そのエージェントを選んだオンの設定をオフにし、そのプロジェクトの参加者からサービスアカウントを
// 外す。ほかのエージェントの設定と、ほかのプロジェクトの参加者には触れない。
func TestAutofixRepository_DisableForAgent(t *testing.T) {
	ctx := context.Background()
	f := newAutofixFixture(t)
	users := db.NewUserRepository(f.gdb)
	sa := user.RegisterServiceAccount(f.a.WorkspaceID())
	if _, err := users.CreateIfSubjectAbsent(ctx, sa); err != nil {
		t.Fatal(err)
	}
	gone, kept := agent.NewID(), agent.NewID()
	ps, pw := f.project(t, f.a, "PP", 100)
	qs, qw := f.project(t, f.a, "QQ", 200)
	saPart := project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(sa.ID)}
	for _, x := range []struct {
		ps access.ProjectScope
		s  project.AutofixSettings
	}{{ps, f.enabled(t, ps, pw, gone)}, {qs, f.enabled(t, qs, qw, kept)}} {
		if err := f.settings.Save(ctx, x.ps, x.s); err != nil {
			t.Fatal(err)
		}
		p, err := f.repo.FindForUpdate(ctx, x.ps)
		if err != nil {
			t.Fatal(err)
		}
		p.Participants = append(p.Participants, saPart)
		if err := f.repo.Save(ctx, x.ps, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.settings.DisableForAgent(ctx, workspace.ID(f.a.WorkspaceID()), gone); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ps     access.ProjectScope
		wantOn bool
	}{{ps, false}, {qs, true}} {
		s, err := f.settings.Find(ctx, c.ps)
		if err != nil {
			t.Fatal(err)
		}
		p, err := f.repo.FindForUpdate(ctx, c.ps)
		if err != nil {
			t.Fatal(err)
		}
		if s.IsEnabled() != c.wantOn || slices.Contains(p.Participants, saPart) != c.wantOn {
			t.Errorf("project %v: enabled = %v, participants = %v, want on=%v", c.ps.ProjectID(), s.IsEnabled(), p.Participants, c.wantOn)
		}
	}
}

// 作業リポジトリの参照用の読み取りは、別のプロジェクトの登録を ErrValidation にする(404 にしない)。
func TestWorkRepoRepository_FindShared(t *testing.T) {
	ctx := context.Background()
	f := newAutofixFixture(t)
	ps, w := f.project(t, f.a, "PP", 100)
	qs, _ := f.project(t, f.a, "QQ", 200)
	if got, err := f.repos.FindShared(ctx, ps, w.ID); err != nil || got != w {
		t.Errorf("FindShared = %+v, %v", got, err)
	}
	if _, err := f.repos.FindShared(ctx, qs, w.ID); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("other project err = %v, want ErrValidation", err)
	}
}
