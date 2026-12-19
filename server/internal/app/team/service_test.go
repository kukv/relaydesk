package appteam_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	"github.com/kukv/relaydesk/server/internal/app/team/teamtest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type env struct {
	svc                    *appteam.Service
	teams                  *teamtest.Teams
	workspaces             *appworkspace.Service
	admin, member, outside user.User
	ws, other              workspace.ID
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

// newEnv は admin と member がいるワークスペース ws と、outside だけがいるワークスペース other を作る。
func newEnv(t *testing.T, onDeleted ...appteam.TeamDeletedHook) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(), nil, nil, time.Now, &apptest.Recorder{})
	teams := teamtest.NewTeams()
	e := env{
		svc:        appteam.NewService(teams, workspaces, wsRepo, wsRepo.Tx(), onDeleted),
		teams:      teams,
		workspaces: workspaces,
		admin:      seedUser(t, users, "Admin", true),
		member:     seedUser(t, users, "Member", false),
		outside:    seedUser(t, users, "Outside", true),
	}
	name, _ := workspace.NewName("開発")
	ws, err := workspaces.Create(ctx, e.admin.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	ws, err = ws.AddMember(workspace.Member{Principal: e.member.ID.Principal(), DisplayName: e.member.Profile.DisplayName, Role: access.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	other, err := workspaces.Create(ctx, e.outside.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.ws, e.other = ws.ID, other.ID
	return e
}

func (e env) createTeam(t *testing.T, actor user.User, ws workspace.ID, raw string) team.Team {
	t.Helper()
	n, _ := team.NewName(raw)
	tm, err := e.svc.Create(context.Background(), actor.ID, ws, n)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}

func hasMember(tm team.Team, u user.User) bool {
	for _, m := range tm.Members {
		if m.UserID == u.ID {
			return true
		}
	}
	return false
}

func TestMemberRemoved_RemovesFromTeams(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	t1 := e.createTeam(t, e.admin, e.ws, "開発")
	t2 := e.createTeam(t, e.admin, e.ws, "運用")
	for _, id := range []team.ID{t1.ID, t2.ID} {
		if _, err := e.svc.PutMember(ctx, e.admin.ID, e.ws, id, e.member.ID, access.TeamRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	// 別のワークスペースのチームの同じ人は外れない。
	ot := e.createTeam(t, e.outside, e.other, "開発")
	otScope := access.GrantWorkspace(uuid.UUID(e.other), e.outside.ID.Principal(), access.RoleAdmin)
	ot, _ = ot.PutMember(otScope, true, e.member.ID, access.TeamRoleMember)
	if err := e.teams.Save(ctx, otScope, ot); err != nil {
		t.Fatal(err)
	}

	hook := appteam.NewMemberRemovalHook(e.teams)
	// エージェントは何もしない。
	if err := hook.MemberRemoved(ctx, e.ws, principal.Principal{Kind: principal.KindAgent, ID: uuid.UUID(e.member.ID)}); err != nil {
		t.Fatal(err)
	}
	scope := access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)
	if got, _ := e.teams.ListByMember(ctx, scope, e.member.ID); len(got) != 2 {
		t.Fatalf("agent removal touched teams: %+v", got)
	}

	if err := hook.MemberRemoved(ctx, e.ws, e.member.ID.Principal()); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.teams.ListByMember(ctx, scope, e.member.ID); len(got) != 0 {
		t.Errorf("still in teams: %+v", got)
	}
	if got, _ := e.teams.Find(ctx, otScope, ot.ID); !hasMember(got, e.member) {
		t.Errorf("other workspace team lost the member: %+v", got.Members)
	}
	if got, _ := e.teams.Find(ctx, scope, t1.ID); !hasMember(got, e.admin) {
		t.Errorf("other members were removed: %+v", got.Members)
	}
}

func TestPutMember_ChecksWorkspaceMembership(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	tm := e.createTeam(t, e.admin, e.ws, "開発")
	if _, err := e.svc.PutMember(ctx, e.admin.ID, e.ws, tm.ID, e.outside.ID, access.TeamRoleMember); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("non workspace member: got %v, want ErrValidation", err)
	}
	got, err := e.svc.PutMember(ctx, e.admin.ID, e.ws, tm.ID, e.member.ID, access.TeamRoleAdmin)
	if err != nil || !hasMember(got, e.member) {
		t.Fatalf("workspace member: got %+v, %v", got, err)
	}
}

// サービスアカウントはワークスペースのメンバーでも、チームに入れられない(ErrForbidden。自動化の利用者で、チームの
// メンションで通知を受ける人ではない)。
func TestPutMember_RefusesServiceAccount(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	tm := e.createTeam(t, e.admin, e.ws, "開発")
	sa, err := e.workspaces.EnsureServiceAccount(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PutMember(ctx, e.admin.ID, e.ws, tm.ID, sa, access.TeamRoleMember); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("service account: got %v, want ErrForbidden", err)
	}
	got, err := e.svc.Get(ctx, e.admin.ID, e.ws, tm.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range got.Members {
		if m.UserID == sa {
			t.Errorf("members = %+v, want without the service account", got.Members)
		}
	}
}

// ワークスペースの非メンバーはどの操作も ErrNotFound。
func TestService_NonMemberGetsNotFound(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	tm := e.createTeam(t, e.admin, e.ws, "開発")
	n, _ := team.NewName("x")
	actor := e.outside.ID
	checks := map[string]error{}
	_, checks["Create"] = e.svc.Create(ctx, actor, e.ws, n)
	_, checks["List"] = e.svc.List(ctx, actor, e.ws)
	_, checks["Get"] = e.svc.Get(ctx, actor, e.ws, tm.ID)
	_, checks["Rename"] = e.svc.Rename(ctx, actor, e.ws, tm.ID, n)
	_, checks["PutMember"] = e.svc.PutMember(ctx, actor, e.ws, tm.ID, e.member.ID, access.TeamRoleMember)
	checks["RemoveMember"] = e.svc.RemoveMember(ctx, actor, e.ws, tm.ID, e.admin.ID)
	checks["Delete"] = e.svc.Delete(ctx, actor, e.ws, tm.ID)
	for op, err := range checks {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: got %v, want ErrNotFound", op, err)
		}
	}
}

func TestDelete_RequiresManageAny(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	tm := e.createTeam(t, e.admin, e.ws, "開発")
	if _, err := e.svc.PutMember(ctx, e.admin.ID, e.ws, tm.ID, e.member.ID, access.TeamRoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(ctx, e.member.ID, e.ws, tm.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("team admin: got %v, want ErrForbidden", err)
	}
	if err := e.svc.Delete(ctx, e.admin.ID, e.ws, tm.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Get(ctx, e.admin.ID, e.ws, tm.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after delete: got %v, want ErrNotFound", err)
	}
}

// deletedHook はチームの削除のフックの呼び出しを記録する。呼ばれた時点でチームがまだ残っているかも記録する。
type deletedHook struct {
	teams      *teamtest.Teams
	scope      access.WorkspaceScope
	calls      []team.ID
	stillThere bool
	err        error
}

func (h *deletedHook) TeamDeleted(ctx context.Context, ws workspace.ID, id team.ID) error {
	h.calls = append(h.calls, id)
	_, err := h.teams.Find(ctx, h.scope, id)
	h.stillThere = err == nil && uuid.UUID(ws) == h.scope.WorkspaceID()
	return h.err
}

// チームの削除は、チームの行を消す前に同じワークスペースとチームでフックを呼ぶ。フックが失敗すると削除しない。
func TestDelete_CallsHookBeforeDeleting(t *testing.T) {
	ctx := context.Background()
	h := &deletedHook{err: domain.ErrConflict}
	e := newEnv(t, h)
	h.teams = e.teams
	h.scope = access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)
	tm := e.createTeam(t, e.admin, e.ws, "開発")

	if err := e.svc.Delete(ctx, e.member.ID, e.ws, tm.ID); !errors.Is(err, domain.ErrForbidden) || len(h.calls) != 0 {
		t.Fatalf("forbidden delete: err = %v, calls = %v", err, h.calls)
	}
	if err := e.svc.Delete(ctx, e.admin.ID, e.ws, tm.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("failing hook: err = %v, want ErrConflict", err)
	}
	if _, err := e.svc.Get(ctx, e.admin.ID, e.ws, tm.ID); err != nil {
		t.Fatalf("team must remain when the hook fails: %v", err)
	}
	h.err = nil
	if err := e.svc.Delete(ctx, e.admin.ID, e.ws, tm.ID); err != nil {
		t.Fatal(err)
	}
	if len(h.calls) != 2 || h.calls[1] != tm.ID || !h.stillThere {
		t.Errorf("calls = %v, stillThere = %v", h.calls, h.stillThere)
	}
}
