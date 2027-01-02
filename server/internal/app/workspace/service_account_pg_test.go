package appworkspace_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// removedHook は外れた行為者を記録し、err があれば返す。
type removedHook struct {
	err  error
	seen []principal.Principal
}

func (h *removedHook) MemberRemoved(_ context.Context, _ workspace.ID, who principal.Principal) error {
	h.seen = append(h.seen, who)
	return h.err
}

type saEnv struct {
	svc    *appworkspace.Service
	users  *db.UserRepository
	events *apptest.Recorder
	hook   *removedHook
	ws     workspace.ID
	admin  user.ID
	member user.ID
}

func newSAEnv(t *testing.T) saEnv {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	e := saEnv{users: db.NewUserRepository(gdb), events: &apptest.Recorder{}, hook: &removedHook{}}
	repo := db.NewWorkspaceRepository(gdb)
	e.svc = appworkspace.NewService(repo, e.users, db.Tx{DB: gdb}, nil, []appworkspace.MemberRemovedHook{e.hook}, time.Now, e.events)
	admin, member := saveUser(t, e.users, "A", true), saveUser(t, e.users, "M", false)
	e.admin, e.member = admin.ID, member.ID
	e.ws = e.newWorkspace(t, "開発")
	if err := repo.AddMember(ctx, e.ws, workspace.Member{Principal: member.ID.Principal(), DisplayName: member.Profile.DisplayName, Role: "member"}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e saEnv) newWorkspace(t *testing.T, raw string) workspace.ID {
	t.Helper()
	name, _ := workspace.NewName(raw)
	ws, err := e.svc.Create(context.Background(), e.admin, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	return ws.ID
}

func displayName(t *testing.T, raw string) user.DisplayName {
	t.Helper()
	n, err := user.NewDisplayName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func saDescription(t *testing.T, raw string) workspace.ServiceAccountDescription {
	t.Helper()
	d, err := workspace.NewServiceAccountDescription(raw)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e saEnv) create(t *testing.T, name string) workspace.ServiceAccount {
	t.Helper()
	a, err := e.svc.CreateServiceAccount(context.Background(), e.admin, e.ws, displayName(t, name), saDescription(t, "説明"))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestServiceAccount_CreateUpdateDelete(t *testing.T) {
	ctx := context.Background()
	e := newSAEnv(t)
	a := e.create(t, "脆弱性検知")

	w, err := e.svc.Get(ctx, e.member, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := w.MemberOf(a.ID.Principal()); !ok || !m.IsServiceAccount() || m.IsAutomation() || !m.Role.IsMember() {
		t.Errorf("member = %+v, %v", m, ok)
	}

	renamed := displayName(t, "検知")
	got, err := e.svc.UpdateServiceAccount(ctx, e.admin, e.ws, a.ID, appworkspace.ServiceAccountUpdate{Name: &renamed})
	if err != nil || got.Name != renamed || got.Description.String() != "説明" {
		t.Fatalf("rename = %+v, %v", got, err)
	}
	desc := saDescription(t, "")
	got, err = e.svc.UpdateServiceAccount(ctx, e.admin, e.ws, a.ID, appworkspace.ServiceAccountUpdate{Description: &desc})
	if err != nil || got.Name != renamed || got.Description.String() != "" {
		t.Fatalf("describe = %+v, %v", got, err)
	}

	if err := e.svc.DeleteServiceAccount(ctx, e.admin, e.ws, a.ID); err != nil {
		t.Fatal(err)
	}
	if w, err = e.svc.Get(ctx, e.admin, e.ws); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.MemberOf(a.ID.Principal()); ok {
		t.Error("still a member after delete")
	}
	list, err := e.svc.ListServiceAccounts(ctx, e.member, e.ws)
	if err != nil || len(list) != 1 || list[0].ID != a.ID || list[0].Name != renamed || !list[0].IsDeleted() {
		t.Fatalf("list = %+v, %v", list, err)
	}
	// 削除済みは変えられず、もう一度も消せない。
	if _, err := e.svc.UpdateServiceAccount(ctx, e.admin, e.ws, a.ID, appworkspace.ServiceAccountUpdate{Name: &renamed}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("update deleted: err = %v, want ErrNotFound", err)
	}
	if err := e.svc.DeleteServiceAccount(ctx, e.admin, e.ws, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete twice: err = %v, want ErrNotFound", err)
	}
	// 削除した名前は使い直せる。
	again := e.create(t, "検知")
	if list, err = e.svc.ListServiceAccounts(ctx, e.admin, e.ws); err != nil || len(list) != 2 || list[1].ID != again.ID || list[1].IsDeleted() {
		t.Errorf("list = %+v, %v", list, err)
	}
}

func TestServiceAccount_DeleteRunsHooks(t *testing.T) {
	ctx := context.Background()
	e := newSAEnv(t)
	a := e.create(t, "A")

	e.hook.err = domain.ErrConflict
	if err := e.svc.DeleteServiceAccount(ctx, e.admin, e.ws, a.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want the hook's error", err)
	}
	if list, err := e.svc.ListServiceAccounts(ctx, e.admin, e.ws); err != nil || list[0].IsDeleted() {
		t.Errorf("not rolled back: %+v, %v", list, err)
	}

	e.hook.err, e.hook.seen = nil, nil
	if err := e.svc.DeleteServiceAccount(ctx, e.admin, e.ws, a.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.hook.seen) != 1 || e.hook.seen[0] != a.ID.Principal() {
		t.Errorf("hook calls = %+v", e.hook.seen)
	}
	want := app.MembershipRevoked{WorkspaceID: e.ws, Principal: a.ID.Principal()}
	if evs := e.events.Events(); len(evs) != 1 || evs[0] != app.Event(want) {
		t.Errorf("events = %+v, want %+v", evs, want)
	}
}

func TestServiceAccount_Permissions(t *testing.T) {
	ctx := context.Background()
	e := newSAEnv(t)
	a := e.create(t, "A")
	outsider := saveUser(t, e.users, "O", false).ID
	other := e.newWorkspace(t, "別")
	name := displayName(t, "B")

	for _, tt := range []struct {
		label string
		actor user.ID
		ws    workspace.ID
		want  error
	}{
		{"member", e.member, e.ws, domain.ErrForbidden},
		{"outsider", outsider, e.ws, domain.ErrNotFound},
		{"account of another workspace", e.admin, other, domain.ErrNotFound},
	} {
		if _, err := e.svc.UpdateServiceAccount(ctx, tt.actor, tt.ws, a.ID, appworkspace.ServiceAccountUpdate{Name: &name}); !errors.Is(err, tt.want) {
			t.Errorf("%s update: err = %v, want %v", tt.label, err, tt.want)
		}
		if err := e.svc.DeleteServiceAccount(ctx, tt.actor, tt.ws, a.ID); !errors.Is(err, tt.want) {
			t.Errorf("%s delete: err = %v, want %v", tt.label, err, tt.want)
		}
	}
	if _, err := e.svc.CreateServiceAccount(ctx, e.member, e.ws, name, workspace.ServiceAccountDescription{}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member create: err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.ListServiceAccounts(ctx, outsider, e.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("outsider list: err = %v, want ErrNotFound", err)
	}
	if list, err := e.svc.ListServiceAccounts(ctx, e.admin, other); err != nil || len(list) != 0 {
		t.Errorf("other workspace list = %+v, %v; want empty", list, err)
	}
}

func TestServiceAccount_ConcurrentSameName(t *testing.T) {
	e := newSAEnv(t)
	name := displayName(t, "A")
	var errs [2]error
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = e.svc.CreateServiceAccount(context.Background(), e.admin, e.ws, name, workspace.ServiceAccountDescription{})
		})
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("errs = %v; want exactly one success", errs)
	}
	for _, err := range errs {
		if err != nil && !errors.Is(err, domain.ErrConflict) {
			t.Errorf("err = %v, want ErrConflict", err)
		}
	}
}

// 自動化は一覧に出ず、変えられず消せない。
func TestServiceAccount_AutomationUntouched(t *testing.T) {
	ctx := context.Background()
	e := newSAEnv(t)
	id, err := e.svc.EnsureServiceAccount(ctx, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	w, err := e.svc.Get(ctx, e.admin, e.ws)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := w.MemberOf(id.Principal()); !ok || !m.IsServiceAccount() || !m.IsAutomation() {
		t.Errorf("member = %+v, %v", m, ok)
	}
	if list, err := e.svc.ListServiceAccounts(ctx, e.admin, e.ws); err != nil || len(list) != 0 {
		t.Errorf("list = %+v, %v; want empty", list, err)
	}
	name := displayName(t, "B")
	if _, err := e.svc.UpdateServiceAccount(ctx, e.admin, e.ws, id, appworkspace.ServiceAccountUpdate{Name: &name}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("update: err = %v, want ErrForbidden", err)
	}
	if err := e.svc.DeleteServiceAccount(ctx, e.admin, e.ws, id); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("delete: err = %v, want ErrForbidden", err)
	}
	if u, err := e.users.FindByID(ctx, id); err != nil || u.Subject != user.ServiceAccountSubject(uuid.UUID(e.ws)) {
		t.Errorf("user = %+v, %v", u, err)
	}
}
