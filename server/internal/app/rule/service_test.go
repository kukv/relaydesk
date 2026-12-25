package apprule_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/label/labeltest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/app/project/projecttest"
	"github.com/kukv/relaydesk/server/internal/app/property/propertytest"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	"github.com/kukv/relaydesk/server/internal/app/rule/ruletest"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	"github.com/kukv/relaydesk/server/internal/app/status/statustest"
	"github.com/kukv/relaydesk/server/internal/app/team/teamtest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type env struct {
	svc                  *apprule.Service
	rules                *ruletest.Rules
	labels               *labeltest.Labels
	properties           *propertytest.Properties
	statuses             *statustest.Statuses
	wsRepo               *workspacetest.Workspaces
	teams                *teamtest.Teams
	projects             *appproject.Service
	admin, owner, member user.User
	ws                   workspace.ID
	pub, priv            project.Project
}

func seedUser(t *testing.T, users *usertest.Users, name string, admin bool) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n})
	if admin {
		u = u.GrantSystemAdmin()
	}
	if err := users.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

// newEnv は admin(ワークスペース管理者)と owner・member(どちらも member)がいるワークスペースに、owner がオーナーの
// 公開プロジェクト pub と非公開プロジェクト priv(参加者は owner だけ)を作る。既定のステータスは入れ、既定のルールは入れない。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	teams := teamtest.NewTeams()
	statuses := statustest.NewStatuses()
	projectRepo := projecttest.NewProjects(teams)
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(),
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statuses)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teams, projecttest.NoAgents{}, wsRepo.Tx(), &apptest.Recorder{})
	e := env{
		rules:      ruletest.NewRules(),
		labels:     labeltest.NewLabels(),
		properties: propertytest.NewProperties(),
		statuses:   statuses,
		wsRepo:     wsRepo,
		teams:      teams,
		projects:   projects,
		admin:      seedUser(t, users, "Admin", true),
		owner:      seedUser(t, users, "Owner", false),
		member:     seedUser(t, users, "Member", false),
	}
	e.svc = apprule.NewService(apprule.Deps{
		Repo: e.rules, Scopes: workspaces, Locks: wsRepo, Projects: projects, ProjectRows: projectRepo,
		Statuses: statuses, Labels: e.labels, Properties: e.properties, Members: wsRepo, Teams: teams, Tx: wsRepo.Tx(),
	})
	name, _ := workspace.NewName("開発")
	ws, err := workspaces.Create(ctx, e.admin.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []user.User{e.owner, e.member} {
		if ws, err = ws.AddMember(workspace.Member{Principal: u.ID.Principal(), DisplayName: u.Profile.DisplayName, Role: access.RoleMember}); err != nil {
			t.Fatal(err)
		}
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	newProject := func(raw string, vis project.Visibility) project.Project {
		key, _ := project.NewKey(raw)
		pn, _ := project.NewName(raw)
		v, err := projects.Create(ctx, e.owner.ID, e.ws, key, pn, project.Description{}, calendar.Period{}, vis)
		if err != nil {
			t.Fatal(err)
		}
		return v.Project
	}
	e.pub, e.priv = newProject("PUB", project.VisibilityPublic), newProject("PRIV", project.VisibilityPrivate)
	return e
}

func mustRuleName(t *testing.T, raw string) rule.Name {
	t.Helper()
	n, err := rule.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// doneInput は「作られたら完了にする」ルールの中身(カタログの個別の値を使わない)。
func doneInput(t *testing.T) rule.Input {
	t.Helper()
	return rule.Input{
		Name:    mustRuleName(t, "完了にする"),
		Enabled: true,
		Trigger: rule.Trigger{Kind: rule.TriggerTaskCreated},
		Actions: []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByCategory(status.CategoryDone)}},
	}
}

func (e env) scope() access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)
}

func (e env) label(t *testing.T, raw string) label.Label {
	t.Helper()
	n, _ := label.NewName(raw)
	c, _ := color.New("#123456")
	l, err := label.Create(e.scope(), n, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.labels.Create(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestService_CreateWorkspaceRule_AdminOnly(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, err := e.svc.CreateWorkspaceRule(ctx, e.member.ID, e.ws, doneInput(t)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
	v, err := e.svc.CreateWorkspaceRule(ctx, e.admin.ID, e.ws, doneInput(t))
	if err != nil {
		t.Fatal(err)
	}
	if !v.CanEdit || len(v.Problems) != 0 || v.Rule.Scope.IsProject() {
		t.Errorf("created = %+v", v)
	}
	list, err := e.svc.ListWorkspaceRules(ctx, e.member.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].CanEdit {
		t.Errorf("member list = %+v, want 1 rule that the member cannot edit", list)
	}
	if _, err := e.svc.CreateWorkspaceRule(ctx, e.admin.ID, workspace.NewID(), doneInput(t)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown workspace: err = %v, want ErrNotFound", err)
	}
}

// 見られないプロジェクトのルールは、一覧・作成・並べ替え・ID での読み書き・記録のどれも ErrNotFound。
func TestService_ListProjectRules_Hidden(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v, err := e.svc.CreateProjectRule(ctx, e.owner.ID, e.ws, e.priv.ID, doneInput(t))
	if err != nil {
		t.Fatal(err)
	}
	id := v.Rule.ID
	checks := map[string]error{}
	_, checks["list"] = e.svc.ListProjectRules(ctx, e.member.ID, e.ws, e.priv.ID)
	_, checks["create"] = e.svc.CreateProjectRule(ctx, e.member.ID, e.ws, e.priv.ID, doneInput(t))
	_, checks["reorder"] = e.svc.ReorderProjectRules(ctx, e.member.ID, e.ws, e.priv.ID, []rule.ID{id})
	_, checks["get"] = e.svc.Get(ctx, e.member.ID, e.ws, id)
	_, checks["update"] = e.svc.Update(ctx, e.member.ID, e.ws, id, doneInput(t))
	_, checks["enable"] = e.svc.SetEnabled(ctx, e.member.ID, e.ws, id, false)
	checks["delete"] = e.svc.Delete(ctx, e.member.ID, e.ws, id)
	_, checks["runs"] = e.svc.Runs(ctx, e.member.ID, e.ws, id, rule.RunID{}, false, 0)
	for name, err := range checks {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", name, err)
		}
	}
	if got := e.rules.All(); len(got) != 1 || !got[0].Enabled {
		t.Errorf("rules after = %+v", got)
	}
	// 公開プロジェクトでは、管理できない member も読めるが変えられない。
	if _, err := e.svc.CreateProjectRule(ctx, e.member.ID, e.ws, e.pub.ID, doneInput(t)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member on public project: err = %v, want ErrForbidden", err)
	}
	if list, err := e.svc.ListProjectRules(ctx, e.member.ID, e.ws, e.pub.ID); err != nil || len(list) != 0 {
		t.Errorf("member list on public project = %+v, %v", list, err)
	}
}

// 一覧は、消えたラベルを使うルールに missing_label を付ける。壊れたルールは有効・無効だけは変えられ、中身の更新は
// ErrValidation になる。
func TestService_List_ReportsProblems(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	l := e.label(t, "bug")
	in := doneInput(t)
	in.Actions = []rule.Action{{Kind: rule.ActionAddLabel, Target: rule.TargetSelf, Label: l.ID}}
	v, err := e.svc.CreateWorkspaceRule(ctx, e.admin.ID, e.ws, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.labels.Delete(ctx, e.scope(), l.ID); err != nil {
		t.Fatal(err)
	}
	list, err := e.svc.ListWorkspaceRules(ctx, e.member.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !reflect.DeepEqual(list[0].Problems, []rule.Problem{rule.ProblemMissingLabel}) {
		t.Errorf("list = %+v, want missing_label", list)
	}
	got, err := e.svc.Get(ctx, e.member.ID, e.ws, v.Rule.ID)
	if err != nil || !reflect.DeepEqual(got.Problems, []rule.Problem{rule.ProblemMissingLabel}) {
		t.Errorf("get = %+v, %v", got, err)
	}
	off, err := e.svc.SetEnabled(ctx, e.admin.ID, e.ws, v.Rule.ID, false)
	if err != nil || off.Rule.Enabled || len(off.Problems) != 1 {
		t.Errorf("SetEnabled on a broken rule = %+v, %v", off, err)
	}
	if _, err := e.svc.Update(ctx, e.admin.ID, e.ws, v.Rule.ID, in); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("Update keeping the missing label: err = %v, want ErrValidation", err)
	}
}

func TestService_Create_LayerLimit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	for i := range rule.MaxRulesPerLayer {
		if _, err := e.svc.CreateWorkspaceRule(ctx, e.admin.ID, e.ws, doneInput(t)); err != nil {
			t.Fatalf("rule %d: %v", i+1, err)
		}
		if _, err := e.svc.CreateProjectRule(ctx, e.owner.ID, e.ws, e.pub.ID, doneInput(t)); err != nil {
			t.Fatalf("project rule %d: %v", i+1, err)
		}
	}
	if _, err := e.svc.CreateWorkspaceRule(ctx, e.admin.ID, e.ws, doneInput(t)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("101st workspace rule: err = %v, want ErrValidation", err)
	}
	if _, err := e.svc.CreateProjectRule(ctx, e.owner.ID, e.ws, e.pub.ID, doneInput(t)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("101st project rule: err = %v, want ErrValidation", err)
	}
	// 権限の無い人には、層が一杯でも 403 を返す(件数を見せない)。
	if _, err := e.svc.CreateWorkspaceRule(ctx, e.member.ID, e.ws, doneInput(t)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member on a full layer: err = %v, want ErrForbidden", err)
	}
	// 別のプロジェクトの層は数に入らない。
	if _, err := e.svc.CreateProjectRule(ctx, e.owner.ID, e.ws, e.priv.ID, doneInput(t)); err != nil {
		t.Errorf("other project: %v", err)
	}
}

// プロジェクトのルールが使えるのは、共通の定義とそのプロジェクトの専用の定義だけ。別のプロジェクトの専用の定義は、
// 無い定義と同じ ErrValidation。ワークスペースのルールは専用の定義を使えない。
func TestService_CreateProjectRule_Properties(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	shared := e.sharedProperty(t, "共通")
	own := e.projectProperty(t, e.pub, "pub 専用")
	foreign := e.projectProperty(t, e.priv, "priv 専用")
	withProperty := func(id property.ID) rule.Input {
		in := doneInput(t)
		in.Conditions = []rule.Condition{{Kind: rule.ConditionProperty, Op: rule.OpNotEmpty, Property: id}}
		return in
	}
	for _, id := range []property.ID{shared.ID, own.ID} {
		if _, err := e.svc.CreateProjectRule(ctx, e.owner.ID, e.ws, e.pub.ID, withProperty(id)); err != nil {
			t.Errorf("property %v: %v", id, err)
		}
	}
	if _, err := e.svc.CreateProjectRule(ctx, e.owner.ID, e.ws, e.pub.ID, withProperty(foreign.ID)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("other project's property: err = %v, want ErrValidation", err)
	}
	if _, err := e.svc.CreateWorkspaceRule(ctx, e.admin.ID, e.ws, withProperty(own.ID)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("workspace rule with a project-only property: err = %v, want ErrValidation", err)
	}
}

func (e env) sharedProperty(t *testing.T, raw string) property.Definition {
	t.Helper()
	n, _ := property.NewName(raw)
	d, err := property.CreateShared(e.scope(), n, property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.properties.Create(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func (e env) projectProperty(t *testing.T, p project.Project, raw string) property.Definition {
	t.Helper()
	n, _ := property.NewName(raw)
	ps := access.GrantProject(e.scope(), uuid.UUID(p.ID), access.ProjectRoleOwner)
	d, err := property.CreateForProject(ps, n, property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.properties.Create(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestService_Reorder(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a, _ := e.svc.CreateWorkspaceRule(ctx, e.admin.ID, e.ws, doneInput(t))
	b, _ := e.svc.CreateWorkspaceRule(ctx, e.admin.ID, e.ws, doneInput(t))
	got, err := e.svc.ReorderWorkspaceRules(ctx, e.admin.ID, e.ws, []rule.ID{b.Rule.ID, a.Rule.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Rule.ID != b.Rule.ID || got[0].Rule.Position != 0 {
		t.Errorf("reordered = %+v", got)
	}
	list, _ := e.svc.ListWorkspaceRules(ctx, e.admin.ID, e.ws)
	if list[0].Rule.ID != b.Rule.ID || list[1].Rule.ID != a.Rule.ID {
		t.Errorf("list after reorder = %+v", list)
	}
	if _, err := e.svc.ReorderWorkspaceRules(ctx, e.member.ID, e.ws, []rule.ID{a.Rule.ID, b.Rule.ID}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: err = %v, want ErrForbidden", err)
	}
}

func TestService_Runs_Limit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	v, err := e.svc.CreateWorkspaceRule(ctx, e.admin.ID, e.ws, doneInput(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{-1, 101} {
		if _, err := e.svc.Runs(ctx, e.member.ID, e.ws, v.Rule.ID, rule.RunID{}, false, limit); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("limit %d: err = %v, want ErrValidation", limit, err)
		}
	}
	if runs, err := e.svc.Runs(ctx, e.member.ID, e.ws, v.Rule.ID, rule.RunID{}, false, 0); err != nil || len(runs) != 0 {
		t.Errorf("runs = %+v, %v", runs, err)
	}
}

func TestSeeder_WorkspaceCreated(t *testing.T) {
	ctx := context.Background()
	repo := ruletest.NewRules()
	seeder := apprule.NewSeeder(repo, workspacetest.NewWorkspaces().Tx())
	ws := workspace.NewID()
	if err := seeder.WorkspaceCreated(ctx, ws); err != nil {
		t.Fatal(err)
	}
	got := repo.All()
	keys := []string{rule.SeedCancelChildren, rule.SeedPullRequestOpened, rule.SeedPullRequestMerged}
	triggers := []rule.TriggerKind{rule.TriggerStatusChanged, rule.TriggerPullRequestOpened, rule.TriggerPullRequestMerged}
	if len(got) != len(keys) {
		t.Fatalf("seeded = %+v", got)
	}
	for i, r := range got {
		if r.WorkspaceID != ws || !r.Enabled || r.Scope.IsProject() || r.Trigger.Kind != triggers[i] {
			t.Errorf("seeded[%d] = %+v", i, r)
		}
		if !repo.Seeded(ws, keys[i]) {
			t.Errorf("seed %q is not recorded", keys[i])
		}
	}
}

// 記録のあるワークスペースでは、既定のルールを消しても Backfill で入れ直さない。記録の無いワークスペースには入れ、
// 2 回流しても既定のルールごとに 1 件のまま。
func TestSeeder_Backfill_DoesNotResurrect(t *testing.T) {
	ctx := context.Background()
	repo := ruletest.NewRules()
	seeder := apprule.NewSeeder(repo, workspacetest.NewWorkspaces().Tx())
	seeded, fresh := workspace.NewID(), workspace.NewID()
	repo.Workspaces = []workspace.ID{seeded, fresh}
	if err := seeder.WorkspaceCreated(ctx, seeded); err != nil {
		t.Fatal(err)
	}
	scope := access.GrantWorkspace(uuid.UUID(seeded), user.NewID().Principal(), access.RoleAdmin)
	if err := repo.Delete(ctx, scope, repo.All()[0].ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := seeder.Backfill(ctx); err != nil {
			t.Fatal(err)
		}
	}
	count := map[workspace.ID]int{}
	for _, r := range repo.All() {
		count[r.WorkspaceID]++
	}
	if count[seeded] != 2 || count[fresh] != 3 {
		t.Errorf("after backfill = %v, want 2 rules in the seeded workspace and 3 in the fresh one", count)
	}
	for _, key := range []string{rule.SeedCancelChildren, rule.SeedPullRequestOpened, rule.SeedPullRequestMerged} {
		if !repo.Seeded(fresh, key) {
			t.Errorf("fresh workspace seed %q is not recorded", key)
		}
	}
}
