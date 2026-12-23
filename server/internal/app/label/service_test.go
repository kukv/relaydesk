package applabel_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	"github.com/kukv/relaydesk/server/internal/app/label/labeltest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type env struct {
	svc                    *applabel.Service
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

// newEnv は admin と member がいるワークスペース ws を作る。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(), nil, nil, time.Now, &apptest.Recorder{})
	e := env{
		svc:     applabel.NewService(labeltest.NewLabels(), workspaces, wsRepo, wsRepo.Tx()),
		admin:   seedUser(t, users, "Admin", true),
		member:  seedUser(t, users, "Member", false),
		outside: seedUser(t, users, "Outside", true),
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

func mustName(t *testing.T, raw string) label.Name {
	t.Helper()
	n, err := label.NewName(raw)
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

func TestService_NonMemberIsNotFound(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	created, err := e.svc.Create(ctx, e.admin.ID, e.ws, mustName(t, "バグ"), mustColor(t, "#000000"))
	if err != nil {
		t.Fatal(err)
	}
	n, c := mustName(t, "x"), mustColor(t, "#000000")
	checks := map[string]error{}
	_, checks["list"] = e.svc.List(ctx, e.outside.ID, e.ws)
	_, checks["create"] = e.svc.Create(ctx, e.outside.ID, e.ws, n, c)
	_, checks["update"] = e.svc.Update(ctx, e.outside.ID, e.ws, created.ID, n, c)
	checks["delete"] = e.svc.Delete(ctx, e.outside.ID, e.ws, created.ID)
	for op, err := range checks {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", op, err)
		}
	}
}

func TestService_MemberReadsButCannotChange(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	created, err := e.svc.Create(ctx, e.admin.ID, e.ws, mustName(t, "バグ"), mustColor(t, "#000000"))
	if err != nil {
		t.Fatal(err)
	}
	n, c := mustName(t, "x"), mustColor(t, "#000000")
	if list, err := e.svc.List(ctx, e.member.ID, e.ws); err != nil || len(list) != 1 {
		t.Errorf("list = %+v, %v", list, err)
	}
	if _, err := e.svc.Create(ctx, e.member.ID, e.ws, n, c); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("create: err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.Update(ctx, e.member.ID, e.ws, created.ID, n, c); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("update: err = %v, want ErrForbidden", err)
	}
	if err := e.svc.Delete(ctx, e.member.ID, e.ws, created.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("delete: err = %v, want ErrForbidden", err)
	}
}

func TestService_Lifecycle(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	created, err := e.svc.Create(ctx, e.admin.ID, e.ws, mustName(t, "バグ"), mustColor(t, "#123456"))
	if err != nil || created.WorkspaceID != e.ws {
		t.Fatalf("created = %+v, %v", created, err)
	}
	if _, err := e.svc.Create(ctx, e.admin.ID, e.ws, mustName(t, "バグ"), mustColor(t, "#000000")); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate: err = %v, want ErrConflict", err)
	}
	updated, err := e.svc.Update(ctx, e.admin.ID, e.ws, created.ID, mustName(t, "不具合"), mustColor(t, "#654321"))
	if err != nil || updated.ID != created.ID || updated.Name.String() != "不具合" || updated.Color.String() != "#654321" {
		t.Fatalf("updated = %+v, %v", updated, err)
	}
	if err := e.svc.Delete(ctx, e.admin.ID, e.ws, created.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := e.svc.List(ctx, e.admin.ID, e.ws); err != nil || len(list) != 0 {
		t.Errorf("after delete = %+v, %v", list, err)
	}
	if err := e.svc.Delete(ctx, e.admin.ID, e.ws, created.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete again: err = %v, want ErrNotFound", err)
	}
}

func TestService_CreateLimit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	c, err := color.New("#112233")
	if err != nil {
		t.Fatal(err)
	}
	for i := range label.MaxPerWorkspace {
		if _, err := e.svc.Create(ctx, e.admin.ID, e.ws, mustName(t, strconv.Itoa(i)), c); err != nil {
			t.Fatalf("%d 件目: %v", i+1, err)
		}
	}
	if _, err := e.svc.Create(ctx, e.admin.ID, e.ws, mustName(t, "超過"), c); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("上限を超える作成: got %v, want ErrValidation", err)
	}
	// 権限の無い人には件数の上限より先に ErrForbidden を返す。
	if _, err := e.svc.Create(ctx, e.member.ID, e.ws, mustName(t, "超過"), c); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member: got %v, want ErrForbidden", err)
	}
}
