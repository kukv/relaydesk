package appgithub_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

var t0 = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

type env struct {
	svc           *appgithub.Service
	repo          *githubtest.Repo
	api           *githubtest.API
	wsRepo        *workspacetest.Workspaces
	workspaces    *appworkspace.Service
	admin, member user.User
	ws, other     workspace.ID
	now           *time.Time
}

func seedUser(t *testing.T, users *usertest.Users, name string) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n}).GrantSystemAdmin()
	if err := users.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

// newEnv は admin(管理者)と member がいるワークスペース ws と、admin だけの別のワークスペース other を作る。
// GitHub では、利用者がアクセスできるインストールは 1(acct-a)と 2(acct-b)。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(), nil, nil, time.Now, &apptest.Recorder{})
	e := env{
		repo: githubtest.NewRepo(), wsRepo: wsRepo, workspaces: workspaces,
		admin: seedUser(t, users, "admin"), member: seedUser(t, users, "member"),
	}
	in1 := github.Installation{ID: 1, Account: "acct-a", AccountType: github.AccountOrganization}
	in2 := github.Installation{ID: 2, Account: "acct-b", AccountType: github.AccountUser}
	e.api = &githubtest.API{
		Code: "good", User: []github.Installation{in1, in2},
		Installs: map[github.InstallationID]github.Installation{1: in1, 2: in2},
		Repos: map[github.InstallationID][]github.Repository{
			1: {{ID: 10, Installation: 1, FullName: "acct-a/x"}, {ID: 11, Installation: 1, FullName: "acct-a/y"}},
		},
		InTx: workspacetest.InTx,
	}
	n, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, e.admin.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: e.member.ID.Principal(), DisplayName: e.member.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	n, _ = workspace.NewName("B")
	other, err := workspaces.Create(ctx, e.admin.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.other = other.ID
	now := t0
	e.now = &now
	e.svc = appgithub.NewService(appgithub.Deps{
		Repo: e.repo, API: e.api, Scopes: workspaces, Tx: wsRepo.Tx(), Events: &apptest.Recorder{},
		Config: appgithub.Settings{Enabled: true, WebURL: "https://github.example", Slug: "relay", ClientID: "cid"},
		Now:    func() time.Time { return *e.now },
	})
	return e
}

// verified は admin がインストールを始めて OAuth から戻った状態にする。
func (e env) verified(t *testing.T) []appgithub.Candidate {
	t.Helper()
	ctx := context.Background()
	if _, err := e.svc.StartInstall(ctx, e.admin.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	ws, cs, err := e.svc.VerifyOAuth(ctx, e.admin.ID, "good")
	if err != nil {
		t.Fatal(err)
	}
	if ws != e.ws {
		t.Fatalf("workspace = %v, want %v", ws, e.ws)
	}
	return cs
}

func TestStartInstall_URLsAndPermission(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u, err := e.svc.StartInstall(ctx, e.admin.ID, e.ws)
	if err != nil || u != "https://github.example/apps/relay/installations/new" {
		t.Errorf("install url = %q, %v", u, err)
	}
	u, err = e.svc.StartConnect(ctx, e.admin.ID, e.ws)
	if err != nil || u != "https://github.example/login/oauth/authorize?client_id=cid" {
		t.Errorf("connect url = %q, %v", u, err)
	}
	if len(e.repo.Intents()) != 2 {
		t.Errorf("intents = %+v", e.repo.Intents())
	}
	for _, i := range e.repo.Intents() {
		if i.User != e.admin.ID || i.Workspace != e.ws || !i.ExpiresAt.Equal(t0.Add(10*time.Minute)) {
			t.Errorf("intent = %+v", i)
		}
	}
	if _, err := e.svc.StartInstall(ctx, e.member.ID, e.ws); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.StartConnect(ctx, e.member.ID, e.other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("non-member: err = %v, want ErrNotFound", err)
	}
}

func TestStartInstall_Disabled(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	svc := appgithub.NewService(appgithub.Deps{Repo: e.repo, Scopes: e.workspaces, Tx: e.wsRepo.Tx(), Events: &apptest.Recorder{}, Now: time.Now})
	if _, err := svc.StartInstall(ctx, e.admin.ID, e.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("install: err = %v, want ErrNotFound", err)
	}
	if _, err := svc.StartConnect(ctx, e.admin.ID, e.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("connect: err = %v, want ErrNotFound", err)
	}
	if _, _, err := svc.VerifyOAuth(ctx, e.admin.ID, "good"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("verify: err = %v, want ErrNotFound", err)
	}
	if _, err := svc.CompleteInstall(ctx, e.admin.ID, 1); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("complete: err = %v, want ErrNotFound", err)
	}
	got, err := svc.Integration(ctx, e.member.ID, e.ws)
	if err != nil || got.Enabled || got.CanManage || len(got.Installations) != 0 {
		t.Errorf("integration = %+v, %v", got, err)
	}
	if len(e.repo.Intents()) != 0 {
		t.Errorf("intents = %+v", e.repo.Intents())
	}
}

func TestIntegration(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.verified(t)
	if _, err := e.svc.CompleteInstall(ctx, e.admin.ID, 1); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Integration(ctx, e.admin.ID, e.ws)
	if err != nil || !got.Enabled || !got.CanManage || len(got.Installations) != 1 || got.Installations[0].RepositoryCount != 2 {
		t.Errorf("admin = %+v, %v", got, err)
	}
	got, err = e.svc.Integration(ctx, e.member.ID, e.ws)
	if err != nil || !got.Enabled || got.CanManage || len(got.Installations) != 1 {
		t.Errorf("member = %+v, %v", got, err)
	}
	if _, err := e.svc.Integration(ctx, e.member.ID, e.other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("non-member: err = %v, want ErrNotFound", err)
	}
}

func TestVerifyOAuth_StoresCandidates(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// 1 はこのワークスペース、2 は別のワークスペースに結ばれている。
	if err := e.repo.BindInstallation(ctx, github.Installation{ID: 1, WorkspaceID: e.ws, Account: "acct-a", AccountType: github.AccountOrganization}, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.repo.BindInstallation(ctx, github.Installation{ID: 2, WorkspaceID: e.other, Account: "acct-b", AccountType: github.AccountUser}, nil); err != nil {
		t.Fatal(err)
	}
	cs := e.verified(t)
	if len(cs) != 2 {
		t.Fatalf("candidates = %+v", cs)
	}
	if c := cs[0]; c.Installation.ID != 1 || c.Installation.Account != "acct-a" || !c.BoundHere || c.BoundElsewhere {
		t.Errorf("candidate 1 = %+v", c)
	}
	if c := cs[1]; c.Installation.ID != 2 || c.BoundHere || !c.BoundElsewhere {
		t.Errorf("candidate 2 = %+v", c)
	}
	if e.api.Exchanges != 1 {
		t.Errorf("exchanges = %d, want 1", e.api.Exchanges)
	}
	in, err := e.repo.LatestIntent(ctx, e.admin.ID, t0)
	if err != nil || len(in.Verified) != 2 || in.Verified[0].ID != 1 || in.Verified[1].ID != 2 {
		t.Errorf("intent = %+v, %v", in, err)
	}
}

func TestVerifyOAuth_NoIntent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := e.svc.VerifyOAuth(ctx, e.admin.ID, "good"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
	// 失効した intent も無いのと同じ。
	if _, err := e.svc.StartInstall(ctx, e.admin.ID, e.ws); err != nil {
		t.Fatal(err)
	}
	*e.now = t0.Add(10 * time.Minute)
	if _, _, err := e.svc.VerifyOAuth(ctx, e.admin.ID, "good"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("expired: err = %v, want ErrValidation", err)
	}
	if e.api.Calls != 0 {
		t.Errorf("API calls = %d, want 0", e.api.Calls)
	}
}

func TestCompleteInstall_Binds(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.verified(t)
	ws, err := e.svc.CompleteInstall(ctx, e.admin.ID, 1)
	if err != nil || ws != e.ws {
		t.Fatalf("complete = %v, %v", ws, err)
	}
	views, _ := e.repo.Installations(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin))
	if len(views) != 1 || views[0].Installation.ID != 1 || views[0].Installation.WorkspaceID != e.ws || views[0].Installation.Account != "acct-a" {
		t.Errorf("installations = %+v", views)
	}
	if rs := e.repo.Repositories(1); len(rs) != 2 || rs[0].WorkspaceID != e.ws {
		t.Errorf("repositories = %+v", rs)
	}
	if len(e.repo.Intents()) != 0 {
		t.Errorf("intent remains: %+v", e.repo.Intents())
	}
}

func TestCompleteInstall_NotInCandidates(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.verified(t)
	e.api.Installs[99] = github.Installation{ID: 99, Account: "victim", AccountType: github.AccountOrganization}
	calls := e.api.Calls
	if _, err := e.svc.CompleteInstall(ctx, e.admin.ID, 99); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
	if got, _ := e.repo.InstallationWorkspaces(ctx, []github.InstallationID{99}); len(got) != 0 {
		t.Errorf("bound: %v", got)
	}
	if len(e.repo.Intents()) != 1 {
		t.Errorf("intent was taken: %+v", e.repo.Intents())
	}
	if e.api.Calls != calls {
		t.Errorf("API called %d times", e.api.Calls-calls)
	}
}

// 他人の intent で確かめたインストールは、intent の無い利用者には結べない。
func TestCompleteInstall_OtherUsersIntent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.verified(t)
	if _, err := e.svc.CompleteInstall(ctx, e.member.ID, 1); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
	if got, _ := e.repo.InstallationWorkspaces(ctx, []github.InstallationID{1}); len(got) != 0 {
		t.Errorf("bound: %v", got)
	}
}

func TestCompleteInstall_NoLongerAdmin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.verified(t)
	// 別の管理者を足してから、admin を member に下げる。
	ws, err := e.wsRepo.FindByIDForUpdate(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	scope := access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)
	if ws, err = ws.ChangeRole(scope, e.member.ID.Principal(), access.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.ChangeRole(scope, e.admin.ID.Principal(), access.RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := e.wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteInstall(ctx, e.admin.ID, 1); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
	if got, _ := e.repo.InstallationWorkspaces(ctx, []github.InstallationID{1}); len(got) != 0 {
		t.Errorf("bound: %v", got)
	}
}

func TestCompleteInstall_IntentSingleUse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.verified(t)
	if _, err := e.svc.CompleteInstall(ctx, e.admin.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteInstall(ctx, e.admin.ID, 2); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("second: err = %v, want ErrValidation", err)
	}
	if got, _ := e.repo.InstallationWorkspaces(ctx, []github.InstallationID{2}); len(got) != 0 {
		t.Errorf("bound: %v", got)
	}
}

func TestCompleteInstall_APIErrorKeepsIntent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.verified(t)
	e.api.RepositoryErr = errors.New("list installation repositories: 502")
	if _, err := e.svc.CompleteInstall(ctx, e.admin.ID, 1); err == nil {
		t.Fatal("want error")
	}
	if len(e.repo.Intents()) != 1 {
		t.Fatalf("intent was taken: %+v", e.repo.Intents())
	}
	if got, _ := e.repo.InstallationWorkspaces(ctx, []github.InstallationID{1}); len(got) != 0 {
		t.Errorf("bound: %v", got)
	}
	e.api.RepositoryErr = nil
	if _, err := e.svc.CompleteInstall(ctx, e.admin.ID, 1); err != nil {
		t.Errorf("retry: %v", err)
	}
}

func TestInstall_NoAPIInsideTx(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.verified(t)
	if _, err := e.svc.CompleteInstall(ctx, e.admin.ID, 1); err != nil {
		t.Fatal(err)
	}
	if e.api.Calls == 0 {
		t.Fatal("API was not called")
	}
	if e.api.CalledInTx {
		t.Error("GitHub API was called inside InTx")
	}
}
