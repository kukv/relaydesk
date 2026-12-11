package appstatus_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// 同時に足しても、ステータスの行のロックで直列になり、どれも消えず並び順も重ならない。
func TestCreate_ConcurrentAddsAllKept(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	tx := db.Tx{DB: gdb}
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo)}, nil, time.Now, &apptest.Recorder{})
	svc := appstatus.NewService(statusRepo, workspaces, wsRepo, tx)

	sub, _ := user.NewAuthSubject("admin")
	dn, _ := user.NewDisplayName("admin")
	admin := user.Register(sub, user.Profile{DisplayName: dn}).GrantSystemAdmin()
	if err := userRepo.Save(ctx, admin); err != nil {
		t.Fatal(err)
	}
	wn, _ := workspace.NewName("開発")
	ws, err := workspaces.Create(ctx, admin.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}

	const n = 8
	c := mustColor(t, "#000000")
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		name := mustName(t, fmt.Sprintf("追加%d", i))
		wg.Go(func() {
			_, errs[i] = svc.Create(ctx, admin.ID, ws.ID, name, c, status.CategoryInProgress, false)
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("create %d: %v", i, err)
		}
	}
	list, err := svc.List(ctx, admin.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 7+n {
		t.Fatalf("len = %d, want %d", len(list), 7+n)
	}
	for i, s := range list {
		if s.Position != i {
			t.Errorf("%s: position %d, want %d", s.Name.String(), s.Position, i)
		}
	}
}
