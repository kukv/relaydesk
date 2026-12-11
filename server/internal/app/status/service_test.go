package appstatus_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	"github.com/kukv/relaydesk/server/internal/app/status/statustest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type env struct {
	svc                    *appstatus.Service
	statuses               *statustest.Statuses
	admin, member, outside user.User
	ws                     workspace.ID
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

// newEnv は admin と member がいるワークスペース ws を、既定のステータスを入れるフック付きで作る。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	statuses := statustest.NewStatuses()
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(),
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statuses)}, nil, time.Now, &apptest.Recorder{})
	e := env{
		svc:      appstatus.NewService(statuses, workspaces, wsRepo, wsRepo.Tx()),
		statuses: statuses,
		admin:    seedUser(t, users, "Admin", true),
		member:   seedUser(t, users, "Member", false),
		outside:  seedUser(t, users, "Outside", true),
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
	e.ws = ws.ID
	return e
}

func (e env) list(t *testing.T) []status.Status {
	t.Helper()
	list, err := e.svc.List(context.Background(), e.member.ID, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func mustName(t *testing.T, raw string) status.Name {
	t.Helper()
	n, err := status.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func mustColor(t *testing.T, raw string) color.Color {
	t.Helper()
	c, err := color.New(raw)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSeeder_InsertsDefaultsOnCreate(t *testing.T) {
	e := newEnv(t)
	list := e.list(t)
	if len(list) != 7 || list[0].Name.String() != "Backlog" || list[6].Name.String() != "Duplicate" {
		t.Errorf("seeded = %+v", list)
	}
}

func TestService_NonMemberIsNotFound(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := e.list(t)[1].ID
	n, c := mustName(t, "x"), mustColor(t, "#000000")
	checks := map[string]error{}
	_, checks["list"] = e.svc.List(ctx, e.outside.ID, e.ws)
	_, checks["create"] = e.svc.Create(ctx, e.outside.ID, e.ws, n, c, status.CategoryDone, false)
	_, checks["update"] = e.svc.Update(ctx, e.outside.ID, e.ws, id, n, c, false)
	checks["delete"] = e.svc.Delete(ctx, e.outside.ID, e.ws, id)
	_, checks["reorder"] = e.svc.Reorder(ctx, e.outside.ID, e.ws, []status.ID{id})
	for op, err := range checks {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", op, err)
		}
	}
}

func TestService_MemberIsForbidden(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, err := e.svc.Create(ctx, e.member.ID, e.ws, mustName(t, "x"), mustColor(t, "#000000"), status.CategoryDone, false); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
	if len(e.list(t)) != 7 {
		t.Error("statuses changed")
	}
}

// Delete は InUse の結果を集約に渡し、使用中なら ErrConflict で消さない。
func TestDelete_InUseIsConflict(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	todo := e.list(t)[1]
	e.statuses.MarkInUse(todo.ID)
	if err := e.svc.Delete(ctx, e.admin.ID, e.ws, todo.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
	if len(e.list(t)) != 7 {
		t.Error("in-use status deleted")
	}
}

func TestService_Lifecycle(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	created, err := e.svc.Create(ctx, e.admin.ID, e.ws, mustName(t, "保留"), mustColor(t, "#123456"), status.CategoryInProgress, false)
	if err != nil {
		t.Fatal(err)
	}
	if created.Position != 7 || created.WorkspaceID != e.ws {
		t.Errorf("created = %+v", created)
	}
	updated, err := e.svc.Update(ctx, e.admin.ID, e.ws, created.ID, mustName(t, "待ち"), mustColor(t, "#654321"), false)
	if err != nil || updated.Name.String() != "待ち" || updated.Color.String() != "#654321" {
		t.Fatalf("updated = %+v, %v", updated, err)
	}
	list := e.list(t)
	ids := make([]status.ID, 0, len(list))
	ids = append(ids, list[len(list)-1].ID)
	for _, s := range list[:len(list)-1] {
		ids = append(ids, s.ID)
	}
	reordered, err := e.svc.Reorder(ctx, e.admin.ID, e.ws, ids)
	if err != nil || reordered[0].ID != created.ID {
		t.Fatalf("reordered = %+v, %v", reordered, err)
	}
	if err := e.svc.Delete(ctx, e.admin.ID, e.ws, created.ID); err != nil {
		t.Fatal(err)
	}
	list = e.list(t)
	if len(list) != 7 || list[0].Name.String() != "Backlog" || list[0].Position != 0 {
		t.Errorf("after delete = %+v", list)
	}
}
