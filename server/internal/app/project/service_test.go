package appproject_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/app/project/projecttest"
	"github.com/kukv/relaydesk/server/internal/app/team/teamtest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type env struct {
	svc                  *appproject.Service
	rec                  *apptest.Recorder
	projects             *projecttest.Projects
	workspaces           *appworkspace.Service
	wsRepo               *workspacetest.Workspaces
	teams                *teamtest.Teams
	admin, owner, member user.User
	ws                   workspace.ID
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

// newEnv は admin(ワークスペース管理者)・owner と member(どちらも member)がいるワークスペースを作る。
// ワークスペースからメンバーを外すとプロジェクトのフックが呼ばれる。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	teams := teamtest.NewTeams()
	projects := projecttest.NewProjects(teams)
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(), nil,
		[]appworkspace.MemberRemovedHook{appproject.NewMemberRemovalHook(projects)}, time.Now, &apptest.Recorder{})
	rec := &apptest.Recorder{}
	e := env{
		rec:        rec,
		svc:        appproject.NewService(projects, workspaces, wsRepo, teams, projecttest.NoAgents{}, wsRepo.Tx(), rec),
		projects:   projects,
		workspaces: workspaces,
		wsRepo:     wsRepo,
		teams:      teams,
		admin:      seedUser(t, users, "Admin", true),
		owner:      seedUser(t, users, "Owner", false),
		member:     seedUser(t, users, "Member", false),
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
	return e
}

func (e env) create(t *testing.T, actor user.User, raw string, vis project.Visibility) project.Project {
	t.Helper()
	key, err := project.NewKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := project.NewName(raw)
	v, err := e.svc.Create(context.Background(), actor.ID, e.ws, key, name, project.Description{}, calendar.Period{}, vis)
	if err != nil {
		t.Fatal(err)
	}
	return v.Project
}

// 非公開プロジェクトは、参加者でなければワークスペース管理者でも ProjectScope を作れず、存在しないプロジェクトと
// 同じ ErrNotFound になる。参加者に加えると作れる。
func TestProjectScope_PrivateNonParticipantIsNotFound(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.create(t, e.owner, "SEC", project.VisibilityPrivate)

	for _, u := range []user.User{e.admin, e.member} {
		if _, err := e.svc.ProjectScope(ctx, u.ID, e.ws, p.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: got %v, want ErrNotFound", u.Profile.DisplayName.String(), err)
		}
	}
	if _, err := e.svc.ProjectScope(ctx, e.member.ID, e.ws, project.NewID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown project: got %v, want ErrNotFound", err)
	}
	if list, err := e.svc.List(ctx, e.admin.ID, e.ws); err != nil || len(list) != 0 {
		t.Errorf("admin's list: %+v, %v", list, err)
	}

	member := project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(e.member.ID)}
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, member); err != nil {
		t.Fatal(err)
	}
	ps, err := e.svc.ProjectScope(ctx, e.member.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !ps.Role().IsParticipant() || ps.ProjectID() != uuid.UUID(p.ID) {
		t.Errorf("scope = %+v", ps)
	}
}

// プロジェクトのオーナーはワークスペースから外せず(ErrConflict)、メンバーのまま残る。オーナーでない参加者は
// 外せて、参加者からも外れる。
func TestMemberRemovalHook_OwnerConflict(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.create(t, e.owner, "SEC", project.VisibilityPrivate)
	member := project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(e.member.ID)}
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, member); err != nil {
		t.Fatal(err)
	}

	if err := e.workspaces.RemoveMember(ctx, e.admin.ID, e.ws, e.owner.ID.Principal()); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("remove owner: got %v, want ErrConflict", err)
	}
	if _, err := e.workspaces.Scope(ctx, e.owner.ID, e.ws); err != nil {
		t.Errorf("owner must stay a member: %v", err)
	}

	if err := e.workspaces.RemoveMember(ctx, e.admin.ID, e.ws, e.member.ID.Principal()); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Get(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range got.Project.Participants {
		if x == member {
			t.Errorf("removed member is still a participant: %+v", got.Project.Participants)
		}
	}
}

// 参加者を加える操作は、権限の判定を相手の存在の判定より先に行う(権限の無い人に相手の有無を漏らさない)。
func TestAddParticipant_PermissionBeforeExistence(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.create(t, e.owner, "PUB", project.VisibilityPublic)
	unknownTeam := project.Participant{Kind: project.ParticipantTeam, ID: uuid.New()}
	if _, err := e.svc.AddParticipant(ctx, e.member.ID, e.ws, p.ID, unknownTeam); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant: got %v, want ErrForbidden", err)
	}
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, unknownTeam); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("owner: got %v, want ErrValidation", err)
	}
}

// オーナーを移すと、返す実効ロールは移した後のもの(元のオーナーは participant)になる。
func TestTransferOwner_MyRoleAfter(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.create(t, e.owner, "PUB", project.VisibilityPublic)
	v, err := e.svc.TransferOwner(ctx, e.owner.ID, e.ws, p.ID, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Project.Owner != e.member.ID || !v.MyRole.IsParticipant() {
		t.Errorf("owner = %v, myRole = %q", v.Project.Owner, v.MyRole)
	}
}

// leakyList は List がワークスペースのすべてのプロジェクトを返す Repository。一覧の SQL と RoleFor が
// (同時更新で)食い違ったときを再現する。
type leakyList struct {
	*projecttest.Projects
	all []project.ID
}

func (r leakyList) List(ctx context.Context, scope access.WorkspaceScope) ([]project.Project, error) {
	out := []project.Project{}
	for _, id := range r.all {
		p, err := r.Find(ctx, scope, id)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// 一覧の SQL が返したが RoleFor では見えないプロジェクトは、エラーにせず一覧から除く。
func TestList_OmitsRowsNotVisibleByRoleFor(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	private := e.create(t, e.owner, "SEC", project.VisibilityPrivate)
	public := e.create(t, e.owner, "PUB", project.VisibilityPublic)
	repo := leakyList{Projects: e.projects, all: []project.ID{private.ID, public.ID}}
	svc := appproject.NewService(repo, e.workspaces, e.wsRepo, e.teams, projecttest.NoAgents{}, e.wsRepo.Tx(), &apptest.Recorder{})

	list, err := svc.List(ctx, e.member.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Project.ID != public.ID {
		t.Errorf("list = %+v, want only the public project", list)
	}
}

// マイルストーンの作成・変更・削除は PermTaskWrite が要り、Viewer は 403(ErrForbidden)、見られないプロジェクトは
// ErrNotFound。読むのは Viewer でもよい。
func TestMilestone_Service(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.create(t, e.owner, "MS", project.VisibilityPublic)
	name, _ := project.NewName("v1")

	m, err := e.svc.CreateMilestone(ctx, e.member.ID, e.ws, p.ID, name, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	renamed, _ := project.NewName("v1.1")
	m, err = e.svc.UpdateMilestone(ctx, e.member.ID, e.ws, p.ID, m.ID, renamed, project.Description{}, calendar.Period{}, project.StatusDone)
	if err != nil || m.Name.String() != "v1.1" || !m.Status.IsDone() {
		t.Fatalf("update: %+v, %v", m, err)
	}
	if list, err := e.svc.ListMilestones(ctx, e.admin.ID, e.ws, p.ID); err != nil || len(list) != 1 || list[0].ID != m.ID {
		t.Errorf("list: %+v, %v", list, err)
	}
	if _, err := e.svc.UpdateMilestone(ctx, e.member.ID, e.ws, project.NewID(), m.ID, renamed, project.Description{}, calendar.Period{}, project.StatusDone); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown project: %v, want ErrNotFound", err)
	}
	other := e.create(t, e.owner, "OT", project.VisibilityPublic)
	if err := e.svc.DeleteMilestone(ctx, e.owner.ID, e.ws, other.ID, m.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project's path: %v, want ErrNotFound", err)
	}
	if err := e.svc.DeleteMilestone(ctx, e.member.ID, e.ws, p.ID, m.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.svc.ListMilestones(ctx, e.member.ID, e.ws, p.ID); len(list) != 0 {
		t.Errorf("after delete: %+v", list)
	}

	// 非公開で参加者でない人は ErrNotFound。
	priv := e.create(t, e.owner, "PV", project.VisibilityPrivate)
	if _, err := e.svc.ListMilestones(ctx, e.member.ID, e.ws, priv.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("private list: %v, want ErrNotFound", err)
	}
	if _, err := e.svc.CreateMilestone(ctx, e.admin.ID, e.ws, priv.ID, name, project.Description{}, calendar.Period{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("private create: %v, want ErrNotFound", err)
	}
}

// 参加者の追加と、マイルストーンの削除は ProjectChanged を出す。権限が無くて失敗した操作は何も出さない。
func TestAddParticipant_PublishesProjectChanged(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.create(t, e.owner, "EV", project.VisibilityPublic)
	n := len(e.rec.Events())
	x := project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(e.member.ID)}
	if _, err := e.svc.AddParticipant(ctx, e.member.ID, e.ws, p.ID, x); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("got %v, want ErrForbidden", err)
	}
	if got := e.rec.Events()[n:]; len(got) != 0 {
		t.Fatalf("events after a failed add = %+v, want none", got)
	}
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, x); err != nil {
		t.Fatal(err)
	}
	want := []app.Event{app.ProjectChanged{WorkspaceID: e.ws, ProjectID: p.ID}}
	if got := e.rec.Events()[n:]; !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

func TestDeleteMilestone_PublishesProjectChanged(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.create(t, e.owner, "EM", project.VisibilityPublic)
	name, _ := project.NewName("v1")
	m, err := e.svc.CreateMilestone(ctx, e.owner.ID, e.ws, p.ID, name, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	n := len(e.rec.Events())
	if err := e.svc.DeleteMilestone(ctx, user.ID(uuid.New()), e.ws, p.ID, m.ID); err == nil {
		t.Fatal("delete by an outsider succeeded")
	}
	if got := e.rec.Events()[n:]; len(got) != 0 {
		t.Fatalf("events after a failed delete = %+v, want none", got)
	}
	if err := e.svc.DeleteMilestone(ctx, e.owner.ID, e.ws, p.ID, m.ID); err != nil {
		t.Fatal(err)
	}
	want := []app.Event{app.ProjectChanged{WorkspaceID: e.ws, ProjectID: p.ID}}
	if got := e.rec.Events()[n:]; !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
}

// 非公開プロジェクトのメンション候補は、人の参加者と参加チームのメンバー、参加チームだけ。参加していないチームの
// メンバーは、ワークスペース管理者でも出ない。参加していない人には ErrNotFound。
func TestMentionCandidates_PrivateProject(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.create(t, e.owner, "SEC", project.VisibilityPrivate)
	newTeam := func(raw string, member user.User) team.Team {
		n, _ := team.NewName(raw)
		tm := team.Team{ID: team.NewID(), WorkspaceID: e.ws, Name: n, Members: []team.Member{{UserID: member.ID, Role: access.TeamRoleMember}}}
		if err := e.teams.Create(ctx, tm); err != nil {
			t.Fatal(err)
		}
		return tm
	}
	joined := newTeam("joined", e.member)
	newTeam("other", e.admin)
	if _, err := e.svc.AddParticipant(ctx, e.owner.ID, e.ws, p.ID, project.Participant{Kind: project.ParticipantTeam, ID: uuid.UUID(joined.ID)}); err != nil {
		t.Fatal(err)
	}

	got, err := e.svc.MentionCandidates(ctx, e.member.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	members := []user.ID{}
	for _, m := range got.Members {
		members = append(members, user.ID(m.Principal.ID))
	}
	// 名前順(Member < Owner)。
	if want := []user.ID{e.member.ID, e.owner.ID}; !reflect.DeepEqual(members, want) {
		t.Errorf("members = %v, want %v", members, want)
	}
	if len(got.Teams) != 1 || got.Teams[0].ID != joined.ID {
		t.Errorf("teams = %+v", got.Teams)
	}
	if _, err := e.svc.MentionCandidates(ctx, e.admin.ID, e.ws, p.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("non-participant: got %v, want ErrNotFound", err)
	}
}

// サービスアカウントはプロジェクトを見られても、メンションの候補に出さない(自動化の利用者で、メンションしても誰も読まない)。
func TestMentionCandidates_ExcludesServiceAccount(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.create(t, e.owner, "PUB", project.VisibilityPublic)
	sa, err := e.workspaces.EnsureServiceAccount(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.MentionCandidates(ctx, e.member.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	members := []user.ID{}
	for _, m := range got.Members {
		members = append(members, user.ID(m.Principal.ID))
	}
	// 名前順(Admin < Member < Owner)。
	if want := []user.ID{e.admin.ID, e.member.ID, e.owner.ID}; !reflect.DeepEqual(members, want) {
		t.Errorf("members = %v, want %v (without the service account %v)", members, want, sa)
	}
}

// オーナーはアーカイブ・解除でき、それぞれ ProjectChanged を 1 回出す。参加者は ErrForbidden、無い ID は ErrNotFound。
func TestArchive_Lifecycle(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	e.svc.SetNow(func() time.Time { return at })
	p := e.create(t, e.owner, "AR", project.VisibilityPublic)
	n := len(e.rec.Events())
	want := []app.Event{app.ProjectChanged{WorkspaceID: e.ws, ProjectID: p.ID}}

	if _, err := e.svc.Archive(ctx, e.member.ID, e.ws, p.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("member archive: got %v, want ErrForbidden", err)
	}
	if _, err := e.svc.Archive(ctx, e.owner.ID, e.ws, project.ID(uuid.New())); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown id: got %v, want ErrNotFound", err)
	}
	if got := e.rec.Events()[n:]; len(got) != 0 {
		t.Fatalf("events after failures = %+v, want none", got)
	}

	v, err := e.svc.Archive(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Project.IsArchived() {
		t.Error("project is not archived after Archive")
	}
	if v.Project.ArchivedAt == nil || !v.Project.ArchivedAt.Equal(at) {
		t.Errorf("ArchivedAt = %v, want %v", v.Project.ArchivedAt, at)
	}
	if got := e.rec.Events()[n:]; !reflect.DeepEqual(got, want) {
		t.Errorf("events after archive = %+v, want %+v", got, want)
	}

	n = len(e.rec.Events())
	v, err = e.svc.Unarchive(ctx, e.owner.ID, e.ws, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Project.IsArchived() {
		t.Error("project is still archived after Unarchive")
	}
	if got := e.rec.Events()[n:]; !reflect.DeepEqual(got, want) {
		t.Errorf("events after unarchive = %+v, want %+v", got, want)
	}
	if _, err := e.svc.Unarchive(ctx, e.member.ID, e.ws, p.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("member unarchive: got %v, want ErrForbidden", err)
	}
}
