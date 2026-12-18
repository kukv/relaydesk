package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func newWorkRepo(t *testing.T, ps access.ProjectScope, ghID int64, fullName string) project.WorkRepository {
	t.Helper()
	w, err := project.NewWorkRepository(ps, ghID, fullName, 7, "説明", "")
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// 同じプロジェクトに同じリポジトリは 1 つだけ(ErrConflict)。別のプロジェクトなら置ける。一覧は名前の順で、
// スコープのプロジェクトのものだけ。
func TestWorkRepoRepository_UniqueAndList(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	repo := db.NewWorkRepoRepository(f.gdb)
	p, q := newProject(t, f.a, "PP", project.VisibilityPublic), newProject(t, f.a, "QQ", project.VisibilityPublic)
	for _, x := range []project.Project{p, q} {
		if err := f.repo.Create(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	ps, qs := ownerScope(p, f.a), ownerScope(q, f.a)
	web, api := newWorkRepo(t, ps, 11, "your-org/web"), newWorkRepo(t, ps, 21, "your-org/api")
	for _, w := range []project.WorkRepository{web, api} {
		if err := repo.Create(ctx, ps, w); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.Create(ctx, ps, newWorkRepo(t, ps, 21, "your-org/api")); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate err = %v, want ErrConflict", err)
	}
	if err := repo.Create(ctx, qs, newWorkRepo(t, qs, 21, "your-org/api")); err != nil {
		t.Errorf("another project: %v", err)
	}
	// スコープと違うプロジェクトの値は書かない。
	if err := repo.Create(ctx, qs, newWorkRepo(t, ps, 31, "your-org/x")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("mismatched scope err = %v, want ErrNotFound", err)
	}

	got, err := repo.List(ctx, ps)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != api || got[1] != web {
		t.Errorf("list = %+v", got)
	}
	got, err = repo.ListForWorker(ctx, workspace.ID(f.a.WorkspaceID()), p.ID)
	if err != nil || len(got) != 2 {
		t.Errorf("for worker = %+v, %v", got, err)
	}
	if got, err := repo.ListForWorker(ctx, workspace.ID(f.b.WorkspaceID()), p.ID); err != nil || len(got) != 0 {
		t.Errorf("other workspace = %+v, %v", got, err)
	}
}

// FOR UPDATE・保存・削除は、別のプロジェクトのものを ErrNotFound にする。保存は説明とイメージだけを書く。
func TestWorkRepoRepository_OtherProject(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	repo := db.NewWorkRepoRepository(f.gdb)
	p, q := newProject(t, f.a, "PP", project.VisibilityPublic), newProject(t, f.a, "QQ", project.VisibilityPublic)
	for _, x := range []project.Project{p, q} {
		if err := f.repo.Create(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	ps, qs := ownerScope(p, f.a), ownerScope(q, f.a)
	w := newWorkRepo(t, ps, 11, "your-org/web")
	if err := repo.Create(ctx, ps, w); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FindForUpdate(ctx, qs, w.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindForUpdate err = %v, want ErrNotFound", err)
	}
	if err := repo.Save(ctx, qs, w); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Save err = %v, want ErrNotFound", err)
	}
	if err := repo.Delete(ctx, qs, w.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Delete err = %v, want ErrNotFound", err)
	}

	changed, err := w.Update(ps, "新しい説明", "ghcr.io/your-org/img:1")
	if err != nil {
		t.Fatal(err)
	}
	changed.FullName = "your-org/renamed"
	if err := repo.Save(ctx, ps, changed); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindForUpdate(ctx, ps, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != "新しい説明" || got.SandboxImage != "ghcr.io/your-org/img:1" || got.FullName != "your-org/web" {
		t.Errorf("saved = %+v", got)
	}
	if err := repo.Delete(ctx, ps, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FindForUpdate(ctx, ps, w.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after delete err = %v, want ErrNotFound", err)
	}
}

// つなぎ直しは、読んだときのインストールのままの行だけを変える(説明とイメージは変えない)。変わった・別のワークスペースの・
// 無い行には何もしない。
func TestWorkRepoRepository_RelinkForWorker(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	repo := db.NewWorkRepoRepository(f.gdb)
	p := newProject(t, f.a, "PP", project.VisibilityPublic)
	if err := f.repo.Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	ps, ws := ownerScope(p, f.a), workspace.ID(f.a.WorkspaceID())
	w, other := newWorkRepo(t, ps, 11, "your-org/web"), newWorkRepo(t, ps, 21, "your-org/api")
	for _, x := range []project.WorkRepository{w, other} {
		if err := repo.Create(ctx, ps, x); err != nil {
			t.Fatal(err)
		}
	}
	relink := func(ws workspace.ID, installation int64, name string, want project.WorkRepository) {
		t.Helper()
		if err := repo.RelinkForWorker(ctx, ws, w, installation, name); err != nil {
			t.Fatal(err)
		}
		got, err := repo.List(ctx, ps)
		if err != nil || len(got) != 2 || got[0] != other || got[1] != want {
			t.Errorf("list = %+v, %v, want %+v と %+v", got, err, other, want)
		}
	}
	relink(workspace.ID(f.b.WorkspaceID()), 8, "your-org/web2", w)
	linked := w
	linked.InstallationID, linked.FullName = 8, "your-org/web2"
	relink(ws, 8, "your-org/web2", linked)
	relink(ws, 9, "your-org/web3", linked) // w はもう古い値(インストール 7)。

	if err := repo.Delete(ctx, ps, w.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.RelinkForWorker(ctx, ws, linked, 9, "your-org/web3"); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.List(ctx, ps); err != nil || len(got) != 1 {
		t.Errorf("list = %+v, %v, want 1 row", got, err)
	}
}

// Find は行を押さえずに読む。別のプロジェクトの ID・無い ID は ErrNotFound。
func TestWorkRepoRepository_Find(t *testing.T) {
	ctx := context.Background()
	f := newProjectFixture(t)
	repo := db.NewWorkRepoRepository(f.gdb)
	p, q := newProject(t, f.a, "PP", project.VisibilityPublic), newProject(t, f.a, "QQ", project.VisibilityPublic)
	for _, x := range []project.Project{p, q} {
		if err := f.repo.Create(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	ps, qs := ownerScope(p, f.a), ownerScope(q, f.a)
	w := newWorkRepo(t, ps, 11, "your-org/web")
	if err := repo.Create(ctx, ps, w); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Find(ctx, ps, w.ID)
	if err != nil || got.ID != w.ID || got.FullName != "your-org/web" {
		t.Errorf("Find = %+v, %v", got, err)
	}
	if _, err := repo.Find(ctx, qs, w.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project: %v, want ErrNotFound", err)
	}
	if _, err := repo.Find(ctx, ps, project.NewWorkRepositoryID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown id: %v, want ErrNotFound", err)
	}
}
