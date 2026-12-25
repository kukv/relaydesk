package appproject_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

type inTxKey struct{}

// markTx は fn に渡す ctx に印を付ける(呼ばれた処理がトランザクションの中かをフェイクが見分けるため)。
type markTx struct{ inner app.TxRunner }

func (m markTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	return m.inner.InTx(ctx, func(ctx context.Context) error { return fn(context.WithValue(ctx, inTxKey{}, true)) })
}

// fakeResolver は appproject.RepoResolver のフェイク。名前は大文字小文字を区別せずに探し、呼ばれたときに
// トランザクションの中だったかを残す。今のインストールは repos のもの。onResolve があれば、リポジトリを探す間に呼ぶ
// (GitHub を読む間に起きる並行の変更を作るため)。
type fakeResolver struct {
	repos     []appgithub.RepositoryChoice
	onResolve func()

	mu       sync.Mutex
	calls    int
	calledIn bool
}

func (f *fakeResolver) ResolveRepository(ctx context.Context, _ workspace.ID, fullName string) (appgithub.RepositoryChoice, error) {
	return f.find(ctx, func(r appgithub.RepositoryChoice) bool { return strings.EqualFold(r.FullName, fullName) })
}

func (f *fakeResolver) ResolveRepositoryByID(ctx context.Context, _ workspace.ID, id int64) (appgithub.RepositoryChoice, error) {
	return f.find(ctx, func(r appgithub.RepositoryChoice) bool { return r.ID == id })
}

func (f *fakeResolver) HasInstallation(_ context.Context, _ workspace.ID, installation int64) (bool, error) {
	return slices.ContainsFunc(f.repos, func(r appgithub.RepositoryChoice) bool { return r.InstallationID == installation }), nil
}

func (f *fakeResolver) find(ctx context.Context, match func(appgithub.RepositoryChoice) bool) (appgithub.RepositoryChoice, error) {
	if f.onResolve != nil {
		f.onResolve()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if ctx.Value(inTxKey{}) != nil {
		f.calledIn = true
	}
	for _, r := range f.repos {
		if match(r) {
			return r, nil
		}
	}
	return appgithub.RepositoryChoice{}, fmt.Errorf("%w: unknown repository", domain.ErrValidation)
}

type workRepoEnv struct {
	pgEnv
	resolver *fakeResolver
	svc      *appproject.WorkRepoService
}

func newWorkRepoEnv(t *testing.T) workRepoEnv {
	t.Helper()
	e := newPGEnv(t)
	res := &fakeResolver{repos: []appgithub.RepositoryChoice{
		{ID: 11, FullName: "your-org/web", InstallationID: 1},
		{ID: 21, FullName: "your-org/api", Private: true, InstallationID: 2},
	}}
	repo := db.NewWorkRepoRepository(e.tx.DB)
	return workRepoEnv{pgEnv: e, resolver: res, svc: appproject.NewWorkRepoService(e.projects, repo, res, markTx{e.tx})}
}

// setOwnerRole はオーナーのワークスペースのロールを変える(イメージの欄は管理者だけが変えられるため)。
func (e workRepoEnv) setOwnerRole(t *testing.T, role access.WorkspaceRole) {
	t.Helper()
	if _, err := e.workspaces.ChangeRole(context.Background(), e.admin.ID, e.ws, e.owner.ID.Principal(), role); err != nil {
		t.Fatal(err)
	}
}

func (e workRepoEnv) create(t *testing.T, p project.ID, fullName string) project.WorkRepository {
	t.Helper()
	w, err := e.svc.CreateWorkRepository(context.Background(), e.owner.ID, e.ws, p, appproject.WorkRepoInput{FullName: fullName, Description: "API のサーバ"})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// 登録は Resolver が返したリポジトリの ID・インストール・GitHub の名前で保存する(名前の大小は問わない)。
func TestWorkRepos_CreateResolves(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	p := e.createProject(t, "PP")
	e.setOwnerRole(t, access.RoleAdmin)
	w, err := e.svc.CreateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, appproject.WorkRepoInput{
		FullName: "YOUR-ORG/API", Description: "  API のサーバ  ", SandboxImage: "ghcr.io/your-org/img:1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if w.GitHubRepositoryID != 21 || w.InstallationID != 2 || w.FullName != "your-org/api" || w.ProjectID != p.ID ||
		w.Description != "API のサーバ" || w.SandboxImage != "ghcr.io/your-org/img:1" {
		t.Errorf("created = %+v", w)
	}
	list, err := e.svc.ListWorkRepositories(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil || len(list) != 1 || list[0] != w {
		t.Errorf("list = %+v, %v", list, err)
	}
	internal, err := e.svc.WorkRepositoriesFor(ctx, e.ws, p.ID)
	if err != nil || len(internal) != 1 || internal[0] != w {
		t.Errorf("internal = %+v, %v", internal, err)
	}
	// 別のワークスペースの ID では読めない。
	if other, err := e.svc.WorkRepositoriesFor(ctx, workspace.ID(uuid.New()), p.ID); err != nil || len(other) != 0 {
		t.Errorf("other workspace = %+v, %v", other, err)
	}
}

func TestWorkRepos_Unknown(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	p := e.createProject(t, "PP")
	_, err := e.svc.CreateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, appproject.WorkRepoInput{FullName: "your-org/none", Description: "x"})
	if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown repository") {
		t.Errorf("err = %v, want unknown repository", err)
	}
	_, err = e.svc.CreateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, appproject.WorkRepoInput{FullName: "your-org/api", Description: " "})
	if !errors.Is(err, domain.ErrValidation) {
		t.Errorf("empty description err = %v, want ErrValidation", err)
	}
}

// 登録・変更・削除は持ち主だけ(参加者は 403)。一覧はプロジェクトが見える人。見えない非公開プロジェクトは 404。
// 権限が無ければ GitHub を読まない。
func TestWorkRepos_OwnerOnly(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	p := e.createProject(t, "PP")
	w := e.create(t, p.ID, "your-org/api")
	calls := e.resolver.calls
	desc := "x"

	// 非公開で参加者でない bob からは見えない。
	if _, err := e.svc.ListWorkRepositories(ctx, e.bob.ID, e.ws, p.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("invisible list err = %v, want ErrNotFound", err)
	}
	in := appproject.WorkRepoInput{FullName: "your-org/web", Description: "x"}
	if _, err := e.svc.CreateWorkRepository(ctx, e.bob.ID, e.ws, p.ID, in); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("invisible create err = %v, want ErrNotFound", err)
	}

	if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(e.bob.ID)}); err != nil {
		t.Fatal(err)
	}
	if list, err := e.svc.ListWorkRepositories(ctx, e.bob.ID, e.ws, p.ID); err != nil || len(list) != 1 {
		t.Errorf("participant list = %+v, %v", list, err)
	}
	if _, err := e.svc.CreateWorkRepository(ctx, e.bob.ID, e.ws, p.ID, in); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant create err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.UpdateWorkRepository(ctx, e.bob.ID, e.ws, p.ID, w.ID, appproject.WorkRepoPatch{Description: &desc}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant update err = %v, want ErrForbidden", err)
	}
	if err := e.svc.DeleteWorkRepository(ctx, e.bob.ID, e.ws, p.ID, w.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant delete err = %v, want ErrForbidden", err)
	}
	// 権限は入力の検証や登録の有無より先に確かめる。
	bad := "bad image"
	if _, err := e.svc.UpdateWorkRepository(ctx, e.bob.ID, e.ws, p.ID, w.ID, appproject.WorkRepoPatch{SandboxImage: &bad}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant invalid update err = %v, want ErrForbidden", err)
	}
	unknown := project.WorkRepositoryID(uuid.New())
	if _, err := e.svc.UpdateWorkRepository(ctx, e.bob.ID, e.ws, p.ID, unknown, appproject.WorkRepoPatch{Description: &desc}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant unknown update err = %v, want ErrForbidden", err)
	}
	if err := e.svc.DeleteWorkRepository(ctx, e.bob.ID, e.ws, p.ID, unknown); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant unknown delete err = %v, want ErrForbidden", err)
	}
	if e.resolver.calls != calls {
		t.Errorf("resolver was called %d times without permission", e.resolver.calls-calls)
	}
}

// 同じリポジトリを同じプロジェクトに 2 回登録すると 409。別のプロジェクトなら登録できる。
func TestWorkRepos_Duplicate(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	p, q := e.createProject(t, "PP"), e.createProject(t, "QQ")
	e.create(t, p.ID, "your-org/api")
	in := appproject.WorkRepoInput{FullName: "Your-Org/Api", Description: "x"}
	if _, err := e.svc.CreateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, in); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate err = %v, want ErrConflict", err)
	}
	if _, err := e.svc.CreateWorkRepository(ctx, e.owner.ID, e.ws, q.ID, in); err != nil {
		t.Errorf("another project: %v", err)
	}
}

// リポジトリの解決(GitHub の API)はトランザクションの外で呼ぶ。
func TestWorkRepos_ResolveOutsideTx(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	// 印が効くことを先に確かめる。
	if err := (markTx{e.tx}).InTx(ctx, func(ctx context.Context) error {
		_, err := e.resolver.ResolveRepository(ctx, e.ws, "your-org/api")
		return err
	}); err != nil || !e.resolver.calledIn {
		t.Fatalf("marker does not work: %v", err)
	}
	e.resolver.calledIn = false

	p := e.createProject(t, "PP")
	before := e.resolver.calls
	e.create(t, p.ID, "your-org/api")
	if e.resolver.calls == before {
		t.Fatal("resolver was not called")
	}
	if e.resolver.calledIn {
		t.Error("resolver was called inside a transaction")
	}
}

// 説明とイメージは渡したものだけ変える。別のプロジェクトのリポジトリの ID は 404。消すと一覧から無くなる。
func TestWorkRepos_UpdateDelete(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	p, q := e.createProject(t, "PP"), e.createProject(t, "QQ")
	w := e.create(t, p.ID, "your-org/api")
	img := "ghcr.io/your-org/img:2"
	e.setOwnerRole(t, access.RoleAdmin)
	got, err := e.svc.UpdateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, w.ID, appproject.WorkRepoPatch{SandboxImage: &img})
	if err != nil || got.SandboxImage != img || got.Description != w.Description {
		t.Errorf("update image = %+v, %v", got, err)
	}
	desc := " 新しい説明 "
	if got, err = e.svc.UpdateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, w.ID, appproject.WorkRepoPatch{Description: &desc}); err != nil ||
		got.Description != "新しい説明" || got.SandboxImage != img {
		t.Errorf("update description = %+v, %v", got, err)
	}
	bad := "bad image"
	if _, err := e.svc.UpdateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, w.ID, appproject.WorkRepoPatch{SandboxImage: &bad}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("bad image err = %v, want ErrValidation", err)
	}
	if _, err := e.svc.UpdateWorkRepository(ctx, e.owner.ID, e.ws, q.ID, w.ID, appproject.WorkRepoPatch{Description: &desc}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project update err = %v, want ErrNotFound", err)
	}
	if err := e.svc.DeleteWorkRepository(ctx, e.owner.ID, e.ws, q.ID, w.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project delete err = %v, want ErrNotFound", err)
	}
	if err := e.svc.DeleteWorkRepository(ctx, e.owner.ID, e.ws, p.ID, w.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := e.svc.ListWorkRepositories(ctx, e.owner.ID, e.ws, p.ID); err != nil || len(list) != 0 {
		t.Errorf("after delete = %+v, %v", list, err)
	}
	if err := e.svc.DeleteWorkRepository(ctx, e.owner.ID, e.ws, p.ID, w.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("second delete err = %v, want ErrNotFound", err)
	}
}

// イメージを変えられるのはワークスペースの管理者だけ。member のオーナーは、イメージを送らない・同じ値を送る更新なら通る。
func TestWorkRepos_ImageAdminOnly(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	p := e.createProject(t, "PP")
	img := "ghcr.io/your-org/img:1"
	in := appproject.WorkRepoInput{FullName: "your-org/api", Description: "x", SandboxImage: img}
	if _, err := e.svc.CreateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, in); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("member create with image err = %v, want ErrForbidden", err)
	}
	e.setOwnerRole(t, access.RoleAdmin)
	w, err := e.svc.CreateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	e.setOwnerRole(t, access.RoleMember)
	desc := "説明だけ変える"
	got, err := e.svc.UpdateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, w.ID, appproject.WorkRepoPatch{Description: &desc})
	if err != nil || got.Description != desc || got.SandboxImage != img {
		t.Errorf("member description only = %+v, %v", got, err)
	}
	if got, err = e.svc.UpdateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, w.ID, appproject.WorkRepoPatch{SandboxImage: &img}); err != nil || got.SandboxImage != img {
		t.Errorf("member same image = %+v, %v", got, err)
	}
	other, empty := "ghcr.io/your-org/img:2", ""
	for _, v := range []*string{&other, &empty} {
		if _, err := e.svc.UpdateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, w.ID, appproject.WorkRepoPatch{SandboxImage: v}); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("member image %q err = %v, want ErrForbidden", *v, err)
		}
	}
}

// つなぎ直しは、登録のインストールが今のものなら GitHub を読まず、違えばトランザクションの外で読んだ値を保存する。
func TestWorkRepos_Relink(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	p := e.createProject(t, "PP")
	w := e.create(t, p.ID, "your-org/api")
	calls := e.resolver.calls
	if got, err := e.svc.Relink(ctx, e.ws, w); err != nil || got != w || e.resolver.calls != calls {
		t.Errorf("今のインストール: %+v, %v(%d 回読んだ)", got, err, e.resolver.calls-calls)
	}

	e.resolver.repos = []appgithub.RepositoryChoice{{ID: 21, FullName: "your-org/renamed", InstallationID: 5}}
	want := w
	want.InstallationID, want.FullName = 5, "your-org/renamed"
	if got, err := e.svc.Relink(ctx, e.ws, w); err != nil || got != want {
		t.Errorf("relinked = %+v, %v, want %+v", got, err, want)
	}
	if list, err := e.svc.WorkRepositoriesFor(ctx, e.ws, p.ID); err != nil || len(list) != 1 || list[0] != want {
		t.Errorf("saved = %+v, %v, want %+v", list, err, want)
	}
	if e.resolver.calledIn {
		t.Error("resolver was called inside a transaction")
	}
}

// GitHub を読む間に登録が変わったら、新しい値を潰さずにそれで続ける(登録を外して入れ直したときも)。消えていれば
// ErrNotFound。
func TestWorkRepos_RelinkRaces(t *testing.T) {
	ctx := context.Background()
	stale := appgithub.RepositoryChoice{ID: 21, FullName: "your-org/stale", InstallationID: 5}
	fresh := appgithub.RepositoryChoice{ID: 21, FullName: "your-org/fresh", InstallationID: 6}
	cases := map[string]struct {
		during func(t *testing.T, e workRepoEnv, w project.WorkRepository)
		want   error
	}{
		"別の run がつなぎ直した": {during: func(t *testing.T, e workRepoEnv, w project.WorkRepository) {
			e.resolver.repos = []appgithub.RepositoryChoice{fresh}
			if _, err := e.svc.Relink(ctx, e.ws, w); err != nil {
				t.Error(err)
			}
		}},
		"外して入れ直した": {during: func(t *testing.T, e workRepoEnv, w project.WorkRepository) {
			e.resolver.repos = []appgithub.RepositoryChoice{fresh}
			if err := e.svc.DeleteWorkRepository(ctx, e.owner.ID, e.ws, w.ProjectID, w.ID); err != nil {
				t.Error(err)
			}
			e.create(t, w.ProjectID, fresh.FullName)
		}},
		"消えた": {want: domain.ErrNotFound, during: func(t *testing.T, e workRepoEnv, w project.WorkRepository) {
			if err := e.svc.DeleteWorkRepository(ctx, e.owner.ID, e.ws, w.ProjectID, w.ID); err != nil {
				t.Error(err)
			}
		}},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			e := newWorkRepoEnv(t)
			p := e.createProject(t, "PP")
			w := e.create(t, p.ID, "your-org/api")
			e.resolver.repos = []appgithub.RepositoryChoice{stale}
			e.resolver.onResolve = func() {
				e.resolver.onResolve = nil
				tt.during(t, e, w)
				e.resolver.repos = []appgithub.RepositoryChoice{stale} // 外側は、変わる前に読んだ古い値を受け取る。
			}

			got, err := e.svc.Relink(ctx, e.ws, w)

			list, lerr := e.svc.WorkRepositoriesFor(ctx, e.ws, p.ID)
			if lerr != nil {
				t.Fatal(lerr)
			}
			if tt.want != nil {
				if !errors.Is(err, tt.want) || len(list) != 0 {
					t.Errorf("got %+v, %v(list %+v), want %v", got, err, list, tt.want)
				}
				return
			}
			if err != nil || got.InstallationID != fresh.InstallationID || got.FullName != fresh.FullName || len(list) != 1 || list[0] != got {
				t.Errorf("got %+v, %v(list %+v), want %+v", got, err, list, fresh)
			}
		})
	}
}

// 公開のプロジェクトはどのリポジトリの PR も、非公開のプロジェクトは自分の作業するリポジトリの PR だけを、作者を問わずに
// キーで紐づけてよい。別のワークスペースの ID では ErrNotFound。
func TestWorkRepos_LinksByKeyFrom(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	p, other := e.createProject(t, "PP"), e.createProject(t, "QQ")
	e.create(t, p.ID, "your-org/api")
	e.create(t, other.ID, "your-org/web")
	check := func(want bool, repo github.RepositoryID) {
		t.Helper()
		if got, err := e.svc.LinksByKeyFrom(ctx, e.ws, p.ID, repo); err != nil || got != want {
			t.Errorf("repository %d = %v, %v; want %v", repo, got, err, want)
		}
	}
	check(true, 21)
	check(false, 11)
	if _, err := e.svc.LinksByKeyFrom(ctx, workspace.ID(uuid.New()), p.ID, 21); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another workspace err = %v, want ErrNotFound", err)
	}
	if _, err := e.projects.Update(ctx, e.owner.ID, e.ws, p.ID, p.Name, p.Description, p.Period, p.Status, project.VisibilityPublic); err != nil {
		t.Fatal(err)
	}
	check(true, 11)
}

// 登録の無いまま(紐づいた PR のリポジトリとして)扱ってよいのは、誰も登録していないリポジトリと、依頼者が登録したプロジェクトの
// どれかを見られるリポジトリだけ。依頼者が見られないプロジェクトにだけ登録があるリポジトリ(移したタスクの元のプロジェクト)は
// 扱えない。ワークスペースの管理者も、見られないプロジェクトの登録は使えない。
func TestWorkRepos_RepositoryUsableBy(t *testing.T) {
	ctx := context.Background()
	e := newWorkRepoEnv(t)
	secret, other := e.createProject(t, "PP"), e.createProject(t, "QQ")
	e.create(t, secret.ID, "your-org/api") // 21。非公開のプロジェクトにだけ登録がある。
	usable := func(who user.ID, repo int64) bool {
		t.Helper()
		got, err := e.svc.RepositoryUsableBy(ctx, who, e.ws, repo)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if !usable(e.owner.ID, 21) {
		t.Error("登録したプロジェクトの参加者が使えない")
	}
	if usable(e.bob.ID, 21) {
		t.Error("登録したプロジェクトを見られない人が使えた")
	}
	if usable(e.admin.ID, 21) {
		t.Error("ワークスペースの管理者でも、見られないプロジェクトの登録は使えない")
	}
	if !usable(e.bob.ID, 11) {
		t.Error("誰も登録していないリポジトリが使えない")
	}

	// 別のプロジェクトにも登録があり、それを見られるなら使える。
	e.create(t, other.ID, "your-org/api")
	if usable(e.bob.ID, 21) {
		t.Error("見られない別のプロジェクトにも登録があるだけで使えた")
	}
	if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, other.ID, project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(e.bob.ID)}); err != nil {
		t.Fatal(err)
	}
	if !usable(e.bob.ID, 21) {
		t.Error("登録したプロジェクトの 1 つに参加していても使えない")
	}

	// 別のワークスペースの登録は見ない。
	if got, err := e.svc.RepositoryUsableBy(ctx, e.bob.ID, workspace.ID(uuid.New()), 21); err != nil || !got {
		t.Errorf("another workspace = %v, %v; want true (no registration there)", got, err)
	}
}
