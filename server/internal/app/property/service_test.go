package appproperty_test

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/app/project/projecttest"
	appproperty "github.com/kukv/relaydesk/server/internal/app/property"
	"github.com/kukv/relaydesk/server/internal/app/property/propertytest"
	"github.com/kukv/relaydesk/server/internal/app/team/teamtest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type env struct {
	svc                  *appproperty.Service
	rec                  *apptest.Recorder
	repo                 *propertytest.Properties
	admin, owner, member user.User
	ws                   workspace.ID
	pub, other           project.Project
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

// newEnv は admin(ワークスペース管理者)・owner と member(どちらも member)がいるワークスペースと、owner が
// オーナーの公開プロジェクト pub・other を作る。member は pub の participant になる。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	teams := teamtest.NewTeams()
	projectRepo := projecttest.NewProjects(teams)
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(), nil, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teams, projecttest.NoAgents{}, wsRepo.Tx(), &apptest.Recorder{})
	repo := propertytest.NewProperties()
	rec := &apptest.Recorder{}
	e := env{
		rec:    rec,
		svc:    appproperty.NewService(repo, workspaces, wsRepo, projects, projectRepo, wsRepo.Tx(), rec),
		repo:   repo,
		admin:  seedUser(t, users, "Admin", true),
		owner:  seedUser(t, users, "Owner", false),
		member: seedUser(t, users, "Member", false),
	}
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
	newProject := func(raw string) project.Project {
		key, _ := project.NewKey(raw)
		pn, _ := project.NewName(raw)
		v, err := projects.Create(ctx, e.owner.ID, e.ws, key, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
		if err != nil {
			t.Fatal(err)
		}
		return v.Project
	}
	e.pub, e.other = newProject("PUB"), newProject("OTHER")
	return e
}

func mustName(t *testing.T, raw string) property.Name {
	t.Helper()
	n, err := property.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e env) shared(t *testing.T, raw string) property.Definition {
	t.Helper()
	d, err := e.svc.CreateShared(context.Background(), e.admin.ID, e.ws, mustName(t, raw), property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e env) projectOnly(t *testing.T, p project.Project, raw string) property.Definition {
	t.Helper()
	d, err := e.svc.CreateForProject(context.Background(), e.owner.ID, e.ws, p.ID, mustName(t, raw), property.TypeNumber, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// 新しい定義は、共通どうし・同じプロジェクトの専用どうしの末尾に並ぶ。
func TestCreate_AppendsPosition(t *testing.T) {
	e := newEnv(t)
	a, b := e.shared(t, "A"), e.shared(t, "B")
	own := e.projectOnly(t, e.pub, "C")
	if a.Position != 0 || b.Position != 1 || own.Position != 0 {
		t.Errorf("positions: %d %d %d", a.Position, b.Position, own.Position)
	}
}

// 共通の経路で専用の定義を、プロジェクトの経路で別のプロジェクトの専用の定義や共通の定義を更新すると ErrNotFound。
func TestUpdate_WrongRouteIsNotFound(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	shared := e.shared(t, "A")
	own := e.projectOnly(t, e.pub, "B")
	if _, err := e.svc.UpdateShared(ctx, e.admin.ID, e.ws, own.ID, own.Name, nil, false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("UpdateShared on project-only: got %v, want ErrNotFound", err)
	}
	if _, err := e.svc.UpdateInProject(ctx, e.owner.ID, e.ws, e.other.ID, own.ID, own.Name, nil, false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("UpdateInProject from another project: got %v, want ErrNotFound", err)
	}
	if _, err := e.svc.UpdateInProject(ctx, e.owner.ID, e.ws, e.pub.ID, shared.ID, shared.Name, nil, false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("UpdateInProject on shared: got %v, want ErrNotFound", err)
	}
	got, err := e.svc.UpdateInProject(ctx, e.owner.ID, e.ws, e.pub.ID, own.ID, mustName(t, "見積もり"), nil, true)
	if err != nil || got.Name.String() != "見積もり" || !got.Archived {
		t.Errorf("UpdateInProject: %+v, %v", got, err)
	}
}

// 選択はプロジェクトの一覧の Selected に出て、選び直すと差し替わる。participant は選択を変えられず、専用の定義・
// 無い定義を選ぶと unknown property。
func TestSetSelection(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a, b := e.shared(t, "A"), e.shared(t, "B")
	own := e.projectOnly(t, e.pub, "C")

	list, err := e.svc.SetSelection(ctx, e.owner.ID, e.ws, e.pub.ID, []property.ID{a.ID})
	if err != nil {
		t.Fatal(err)
	}
	selected := map[property.ID]bool{}
	for _, pp := range list {
		selected[pp.Definition.ID] = pp.Selected
	}
	if len(list) != 3 || !selected[a.ID] || selected[b.ID] || selected[own.ID] {
		t.Errorf("list after select: %+v", list)
	}
	list, err = e.svc.SetSelection(ctx, e.owner.ID, e.ws, e.pub.ID, []property.ID{b.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, pp := range list {
		if want := pp.Definition.ID == b.ID; pp.Selected != want {
			t.Errorf("after reselect %s: selected %v, want %v", pp.Definition.Name.String(), pp.Selected, want)
		}
	}
	// 別のプロジェクトの選択には影響しない。
	others, err := e.svc.ListForProject(ctx, e.member.ID, e.ws, e.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, pp := range others {
		if pp.Selected {
			t.Errorf("other project: %s selected", pp.Definition.Name.String())
		}
	}

	// 権限の判定は本文の ID の検証より先(無い ID でも 403)。
	for name, ids := range map[string][]property.ID{"existing": {a.ID}, "missing": {property.NewID()}} {
		if _, err := e.svc.SetSelection(ctx, e.member.ID, e.ws, e.pub.ID, ids); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("participant %s: got %v, want ErrForbidden", name, err)
		}
	}
	for name, ids := range map[string][]property.ID{"project-only": {own.ID}, "missing": {property.NewID()}} {
		if _, err := e.svc.SetSelection(ctx, e.owner.ID, e.ws, e.pub.ID, ids); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: got %v, want ErrValidation", name, err)
		}
	}
}

func TestReorderShared(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a, b := e.shared(t, "A"), e.shared(t, "B")
	if _, err := e.svc.ReorderShared(ctx, e.member.ID, e.ws, []property.ID{b.ID, a.ID}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: got %v, want ErrForbidden", err)
	}
	if _, err := e.svc.ReorderShared(ctx, e.admin.ID, e.ws, []property.ID{b.ID, a.ID}); err != nil {
		t.Fatal(err)
	}
	list, err := e.svc.ListShared(ctx, e.member.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Errorf("list after reorder: %+v", list)
	}
}

// 専用の定義の並べ替えはオーナー相当だけで、プロジェクトの一覧の専用の定義の順が変わり、ProjectChanged を流す。
// 別のプロジェクトの専用の定義の ID を混ぜると ErrValidation(そのプロジェクトの定義のちょうど並べ替えでない)。
func TestReorderInProject(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a, b := e.projectOnly(t, e.pub, "A"), e.projectOnly(t, e.pub, "B")
	otherOwn := e.projectOnly(t, e.other, "C")
	if _, err := e.svc.ReorderInProject(ctx, e.member.ID, e.ws, e.pub.ID, []property.ID{b.ID, a.ID}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant: got %v, want ErrForbidden", err)
	}
	if _, err := e.svc.ReorderInProject(ctx, e.owner.ID, e.ws, e.pub.ID, []property.ID{b.ID, otherOwn.ID}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("other project's id: got %v, want ErrValidation", err)
	}
	n := len(e.rec.Events())
	list, err := e.svc.ReorderInProject(ctx, e.owner.ID, e.ws, e.pub.ID, []property.ID{b.ID, a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Definition.ID != b.ID || list[1].Definition.ID != a.ID {
		t.Errorf("list after reorder: %+v", list)
	}
	want := []app.Event{app.ProjectChanged{WorkspaceID: e.ws, ProjectID: e.pub.ID}}
	if got := e.rec.Events()[n:]; !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

func TestSetSelection_PublishesProjectChanged(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a := e.shared(t, "a")
	n := len(e.rec.Events())
	if _, err := e.svc.SetSelection(ctx, e.member.ID, e.ws, e.pub.ID, []property.ID{a.ID}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("got %v, want ErrForbidden", err)
	}
	if got := e.rec.Events()[n:]; len(got) != 0 {
		t.Fatalf("events after a failed selection = %+v, want none", got)
	}
	if _, err := e.svc.SetSelection(ctx, e.owner.ID, e.ws, e.pub.ID, []property.ID{a.ID}); err != nil {
		t.Fatal(err)
	}
	want := []app.Event{app.ProjectChanged{WorkspaceID: e.ws, ProjectID: e.pub.ID}}
	if got := e.rec.Events()[n:]; !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

// 上限は層ごと(共通、プロジェクトごとの専用)に数え、アーカイブ済みも含む。
func TestCreate_Limit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	first := e.shared(t, "0")
	if _, err := e.svc.UpdateShared(ctx, e.admin.ID, e.ws, first.ID, first.Name, nil, true); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < property.MaxPerLayer; i++ {
		e.shared(t, strconv.Itoa(i))
	}
	if _, err := e.svc.CreateShared(ctx, e.admin.ID, e.ws, mustName(t, "超過"), property.TypeText, nil); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("共通の上限を超える作成: got %v, want ErrValidation", err)
	}
	for i := range property.MaxPerLayer {
		e.projectOnly(t, e.pub, strconv.Itoa(i))
	}
	_, err := e.svc.CreateForProject(ctx, e.owner.ID, e.ws, e.pub.ID, mustName(t, "超過"), property.TypeText, nil)
	if !errors.Is(err, domain.ErrValidation) {
		t.Errorf("専用の上限を超える作成: got %v, want ErrValidation", err)
	}
	e.projectOnly(t, e.other, "別のプロジェクト")
}
