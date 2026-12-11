package appworkspace_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// 管理者 2 人が同時に互いを降格・削除しても、ちょうど 1 件だけ成功して管理者が 1 人残る。
// 外側のトランザクションでワークスペースの行を押さえ、両方がロック待ちに入ってから放す。
func TestConcurrentMutualDemotion_KeepsOneAdmin(t *testing.T) {
	ops := map[string]func(svc *appworkspace.Service, ctx context.Context, actor, target user.User, ws workspace.ID) error{
		"ChangeRole": func(svc *appworkspace.Service, ctx context.Context, actor, target user.User, ws workspace.ID) error {
			_, err := svc.ChangeRole(ctx, actor.ID, ws, target.ID.Principal(), access.RoleMember)
			return err
		},
		"RemoveMember": func(svc *appworkspace.Service, ctx context.Context, actor, target user.User, ws workspace.ID) error {
			return svc.RemoveMember(ctx, actor.ID, ws, target.ID.Principal())
		},
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			gdb := dbtest.New(t)
			users := db.NewUserRepository(gdb)
			repo := db.NewWorkspaceRepository(gdb)
			tx := db.Tx{DB: gdb}
			svc := appworkspace.NewService(repo, users, tx, nil)

			a := saveUser(t, users, "A", true)
			b := saveUser(t, users, "B", false)
			wsName, _ := workspace.NewName("開発")
			ws, err := svc.Create(ctx, a.ID, wsName, workspace.Description{})
			if err != nil {
				t.Fatal(err)
			}
			ws, err = ws.AddMember(workspace.Member{Principal: b.ID.Principal(), DisplayName: b.Profile.DisplayName, Role: access.RoleAdmin})
			if err != nil {
				t.Fatal(err)
			}
			if err := repo.Save(ctx, ws); err != nil {
				t.Fatal(err)
			}

			errs := make(chan error, 2)
			var wg sync.WaitGroup
			// 実装の FindForUpdate に頼らず生の SQL で行を押さえる。ロックの無い実装では両方が古い値で判定してから
			// 保存の UPDATE で待つことになり、admin が 0 人になる(この検査が失敗する)。
			err = gdb.Transaction(func(otx *gorm.DB) error {
				if err := otx.Exec("SELECT id FROM workspaces WHERE id = ? FOR UPDATE", uuid.UUID(ws.ID)).Error; err != nil {
					return err
				}
				for _, p := range [][2]user.User{{a, b}, {b, a}} {
					wg.Add(1)
					go func() {
						defer wg.Done()
						errs <- op(svc, context.Background(), p[0], p[1], ws.ID)
					}()
				}
				// 両方が Scope を通ってワークスペースの行のロック待ちに入る時間を取る。
				time.Sleep(300 * time.Millisecond)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			wg.Wait()
			close(errs)

			var ok, rejected int
			for err := range errs {
				switch {
				case err == nil:
					ok++
				case errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrForbidden), errors.Is(err, domain.ErrNotFound):
					rejected++
				default:
					t.Errorf("unexpected error: %v", err)
				}
			}
			if ok != 1 || rejected != 1 {
				t.Errorf("ok = %d, rejected = %d; want 1 and 1", ok, rejected)
			}
			got, err := repo.FindByIDForUpdate(ctx, ws.ID)
			if err != nil {
				t.Fatal(err)
			}
			admins := 0
			for _, m := range got.Members {
				if m.Role.IsAdmin() {
					admins++
				}
			}
			if admins != 1 {
				t.Errorf("admins = %d, want 1 (%+v)", admins, got.Members)
			}
		})
	}
}

func saveUser(t *testing.T, users *db.UserRepository, name string, admin bool) user.User {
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
