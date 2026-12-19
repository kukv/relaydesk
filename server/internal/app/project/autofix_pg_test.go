package appproject_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

// 実 DB で、オンにするとサービスアカウントがワークスペースのメンバーとプロジェクトの参加者になり、オフにすると参加者から
// 外れる(メンバーには残る)。エージェントを消すフックは設定をオフにし、参加者からも外す。
func TestAutofix_PG_EnableDisableAndAgentRemoval(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	gdb := e.tx.DB
	workRepoRepo := db.NewWorkRepoRepository(gdb)
	settingsRepo := db.NewAutofixRepository(gdb)
	res := &fakeResolver{repos: []appgithub.RepositoryChoice{{ID: 11, FullName: "your-org/web", InstallationID: 1}}}
	workRepos := appproject.NewWorkRepoService(e.projects, workRepoRepo, res, e.tx)
	svc := appproject.NewAutofixService(e.projects, settingsRepo, workRepoRepo, e.workspaces, e.agentRepo, e.tx)

	p := e.createProject(t, "AF")
	bot := e.createAgent(t, e.ws, "fixer")
	for _, x := range []project.Participant{agentP(bot.ID), userP(e.bob.ID)} {
		if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, x); err != nil {
			t.Fatal(err)
		}
	}
	w, err := workRepos.CreateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, appproject.WorkRepoInput{FullName: "your-org/web", Description: "web"})
	if err != nil {
		t.Fatal(err)
	}
	in := appproject.AutofixInput{Enabled: true, WorkRepo: w.ID, Agent: bot.ID, Contact: e.bob.ID}
	if _, err := svc.Update(ctx, e.owner.ID, e.ws, p.ID, in); err != nil {
		t.Fatal(err)
	}
	sa, err := e.workspaces.ServiceAccount(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	participants := func() []project.Participant {
		t.Helper()
		v, err := e.projects.Get(ctx, e.owner.ID, e.ws, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return v.Project.Participants
	}
	if !slices.Contains(participants(), userP(sa)) {
		t.Fatalf("participants = %v, want the service account", participants())
	}
	target, err := svc.TargetFor(ctx, e.ws, 11)
	if err != nil || target.Repo.ID != w.ID || target.ServiceAccount != sa {
		t.Errorf("target = %+v, %v", target, err)
	}

	if _, err := svc.Update(ctx, e.owner.ID, e.ws, p.ID, appproject.AutofixInput{}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(participants(), userP(sa)) {
		t.Errorf("participants after disable = %v, want without the service account", participants())
	}
	if _, err := e.workspaces.ServiceAccount(ctx, e.ws); err != nil {
		t.Errorf("service account after disable: %v (stays a member)", err)
	}

	// もう一度オンにしてから、エージェントを消すフックを動かす。
	if _, err := svc.Update(ctx, e.owner.ID, e.ws, p.ID, in); err != nil {
		t.Fatal(err)
	}
	hook := appproject.NewAutofixAgentRemovalHook(settingsRepo)
	if err := e.tx.InTx(ctx, func(ctx context.Context) error { return hook.MemberRemoved(ctx, e.ws, bot.Principal()) }); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Settings.IsEnabled() || slices.Contains(participants(), userP(sa)) {
		t.Errorf("after agent removal: settings = %+v, participants = %v", v.Settings, participants())
	}
	if _, err := svc.TargetFor(ctx, e.ws, 11); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("target after agent removal err = %v, want ErrNotFound", err)
	}
}

// 作業リポジトリの登録を消すと、同じトランザクションでその登録を指すオンの設定をオフにし、参加者からサービスアカウントを
// 外す。同じ GitHub のリポジトリを別のプロジェクトでオンにできるようになる。
func TestAutofix_PG_DeleteWorkRepositoryDisables(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	gdb := e.tx.DB
	workRepoRepo := db.NewWorkRepoRepository(gdb)
	settingsRepo := db.NewAutofixRepository(gdb)
	res := &fakeResolver{repos: []appgithub.RepositoryChoice{{ID: 11, FullName: "your-org/web", InstallationID: 1}}}
	workRepos := appproject.NewWorkRepoService(e.projects, workRepoRepo, res, e.tx, appproject.NewAutofixWorkRepoDeletionHook(settingsRepo))
	svc := appproject.NewAutofixService(e.projects, settingsRepo, workRepoRepo, e.workspaces, e.agentRepo, e.tx)
	bot := e.createAgent(t, e.ws, "fixer")

	enable := func(key string) (project.Project, project.WorkRepository) {
		t.Helper()
		p := e.createProject(t, key)
		for _, x := range []project.Participant{agentP(bot.ID), userP(e.bob.ID)} {
			if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, x); err != nil {
				t.Fatal(err)
			}
		}
		w, err := workRepos.CreateWorkRepository(ctx, e.owner.ID, e.ws, p.ID, appproject.WorkRepoInput{FullName: "your-org/web", Description: "web"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Update(ctx, e.owner.ID, e.ws, p.ID, appproject.AutofixInput{Enabled: true, WorkRepo: w.ID, Agent: bot.ID, Contact: e.bob.ID}); err != nil {
			t.Fatal(err)
		}
		return p, w
	}
	p, w := enable("AF")
	sa, err := e.workspaces.ServiceAccount(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := workRepos.DeleteWorkRepository(ctx, e.owner.ID, e.ws, p.ID, w.ID); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.projects.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Settings.IsEnabled() || slices.Contains(got.Project.Participants, userP(sa)) {
		t.Errorf("after delete: settings = %+v, participants = %v", v.Settings, got.Project.Participants)
	}
	// 同じ GitHub のリポジトリを別のプロジェクトでオンにできる。
	q, _ := enable("BG")
	if v, err := svc.Get(ctx, e.owner.ID, e.ws, q.ID); err != nil || !v.Settings.IsEnabled() {
		t.Errorf("other project = %+v, %v, want enabled", v.Settings, err)
	}
}
