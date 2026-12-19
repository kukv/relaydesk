package appworkspace_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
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
			svc := appworkspace.NewService(repo, users, tx, nil, nil, time.Now, &apptest.Recorder{})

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

// 同じ招待への承認と取り消しが同時に来ても、ちょうど一方だけが成功し、最終の状態が成功した側と一致する。
// 外側のトランザクションで招待の行を押さえ、両方がロック待ちに入ってから放す。
func TestAcceptAndRevokeRace(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	repo := db.NewWorkspaceRepository(gdb)
	svc := appworkspace.NewService(repo, users, db.Tx{DB: gdb}, nil, nil, time.Now, &apptest.Recorder{})

	admin := saveUser(t, users, "Admin", true)
	wsName, _ := workspace.NewName("開発")
	ws, err := svc.Create(ctx, admin.ID, wsName, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}

	var accepted, revoked int
	for i := range 20 {
		invitee := saveVerifiedUser(t, users, fmt.Sprintf("invitee-%d", i), fmt.Sprintf("invitee-%d@example.com", i))
		email, _ := invitee.Profile.VerifiedEmail()
		inv, err := svc.Invite(ctx, admin.ID, ws.ID, email)
		if err != nil {
			t.Fatal(err)
		}

		var acceptErr, revokeErr error
		var wg sync.WaitGroup
		// 実装の FOR UPDATE に頼らず生の SQL で行を押さえる。ロックせずに読む実装では、両方が pending を読んでから
		// 保存の UPDATE で待つことになり、両方が成功する(この検査が失敗する)。
		err = gdb.Transaction(func(otx *gorm.DB) error {
			if err := otx.Exec("SELECT id FROM invitations WHERE id = ? FOR UPDATE", uuid.UUID(inv.ID)).Error; err != nil {
				return err
			}
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, acceptErr = svc.AcceptInvitation(context.Background(), invitee.ID, inv.ID)
			}()
			go func() {
				defer wg.Done()
				revokeErr = svc.RevokeInvitation(context.Background(), admin.ID, ws.ID, inv.ID)
			}()
			time.Sleep(50 * time.Millisecond)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		wg.Wait()

		_, memberErr := repo.FindMembership(ctx, ws.ID, invitee.ID.Principal())
		isMember := memberErr == nil
		if memberErr != nil && !errors.Is(memberErr, domain.ErrNotFound) {
			t.Fatal(memberErr)
		}
		status := invitationStatus(t, gdb, inv.ID)
		switch {
		case acceptErr == nil && errors.Is(revokeErr, domain.ErrConflict):
			accepted++
			if !status.IsAccepted() || !isMember {
				t.Errorf("#%d accept won: status = %s, member = %v", i, status, isMember)
			}
		case revokeErr == nil && errors.Is(acceptErr, domain.ErrNotFound):
			revoked++
			if !status.IsRevoked() || isMember {
				t.Errorf("#%d revoke won: status = %s, member = %v", i, status, isMember)
			}
		default:
			t.Errorf("#%d: accept err = %v, revoke err = %v; want exactly one to succeed", i, acceptErr, revokeErr)
		}
	}
	t.Logf("accepted = %d, revoked = %d", accepted, revoked)
}

func saveVerifiedUser(t *testing.T, users *db.UserRepository, name, email string) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	e, err := user.NewEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	u := user.Register(s, user.Profile{DisplayName: n, Email: e, HasEmail: true, EmailVerified: true})
	if err := users.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func invitationStatus(t *testing.T, gdb *gorm.DB, id workspace.InvitationID) workspace.InvitationStatus {
	t.Helper()
	var raw string
	if err := gdb.Raw("SELECT status FROM invitations WHERE id = ?", uuid.UUID(id)).Scan(&raw).Error; err != nil {
		t.Fatal(err)
	}
	s, err := workspace.ParseInvitationStatus(raw)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// サービスアカウントの用意は 2 回呼んでも同じ利用者を返し、メンバーの行は member の 1 つだけ。一覧では印が付く。
func TestEnsureServiceAccount_Idempotent(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	repo := db.NewWorkspaceRepository(gdb)
	tx := db.Tx{DB: gdb}
	svc := appworkspace.NewService(repo, users, tx, nil, nil, time.Now, &apptest.Recorder{})

	admin := saveUser(t, users, "A", true)
	wsName, _ := workspace.NewName("開発")
	ws, err := svc.Create(ctx, admin.ID, wsName, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}

	var ids [2]user.ID
	for i := range ids {
		err := tx.InTx(ctx, func(ctx context.Context) error {
			id, err := svc.EnsureServiceAccount(ctx, ws.ID)
			ids[i] = id
			return err
		})
		if err != nil {
			t.Fatalf("call #%d: %v", i+1, err)
		}
	}
	if ids[0] != ids[1] {
		t.Fatalf("ids differ: %s, %s", ids[0], ids[1])
	}
	sa, err := users.FindByID(ctx, ids[0])
	if err != nil || !sa.IsServiceAccount() || sa.Subject != user.ServiceAccountSubject(uuid.UUID(ws.ID)) {
		t.Fatalf("user = %+v, %v; want the workspace's service account", sa, err)
	}

	var rows int64
	if err := gdb.Raw("SELECT count(*) FROM workspace_members WHERE workspace_id = ? AND principal_id = ?",
		uuid.UUID(ws.ID), uuid.UUID(sa.ID)).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("member rows = %d, want 1", rows)
	}
	if role, err := repo.FindMembership(ctx, ws.ID, sa.ID.Principal()); err != nil || !role.IsMember() {
		t.Errorf("role = %s, %v; want member", role, err)
	}

	got, err := svc.Get(ctx, admin.ID, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := got.MemberOf(sa.ID.Principal())
	if !ok || !m.ServiceAccount || m.DisplayName.String() != "自動化" {
		t.Errorf("service account member = %+v, %v", m, ok)
	}
	if m, _ := got.MemberOf(admin.ID.Principal()); m.ServiceAccount {
		t.Error("human member is marked as a service account")
	}
}

// 無いワークスペースには作らない。
func TestEnsureServiceAccount_UnknownWorkspace(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	svc := appworkspace.NewService(db.NewWorkspaceRepository(gdb), users, db.Tx{DB: gdb}, nil, nil, time.Now, &apptest.Recorder{})

	ws := workspace.NewID()
	if _, err := svc.EnsureServiceAccount(ctx, ws); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if _, err := users.FindBySubject(ctx, user.ServiceAccountSubject(uuid.UUID(ws))); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("service account was created: err = %v", err)
	}
}

// 初めての用意が同時に 2 つ来ても、どちらも同じサービスアカウントを返し、メンバーの行は 1 つ。
// 先の方が利用者の行を足してコミットする前に、後の方が同じ sub の行を足しに来てロック待ちになったことを確かめてから、
// 先の方をコミットする。
func TestEnsureServiceAccount_ConcurrentFirstCalls(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	repo := db.NewWorkspaceRepository(gdb)
	tx := db.Tx{DB: gdb}
	svc := appworkspace.NewService(repo, users, tx, nil, nil, time.Now, &apptest.Recorder{})

	admin := saveUser(t, users, "A", true)
	wsName, _ := workspace.NewName("開発")
	ws, err := svc.Create(ctx, admin.ID, wsName, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}

	var ids [2]user.ID
	var errs [2]error
	inserted := make(chan struct{})
	var insertedOnce sync.Once
	commit := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// InTx は失敗するとやり直すので、合図の close は 1 回だけにする。
		defer insertedOnce.Do(func() { close(inserted) })
		errs[0] = tx.InTx(context.Background(), func(ctx context.Context) error {
			id, err := svc.EnsureServiceAccount(ctx, ws.ID)
			ids[0] = id
			insertedOnce.Do(func() { close(inserted) })
			if err != nil {
				return err
			}
			<-commit
			return nil
		})
	}()
	<-inserted
	wg.Add(1)
	go func() {
		defer wg.Done()
		errs[1] = tx.InTx(context.Background(), func(ctx context.Context) error {
			id, err := svc.EnsureServiceAccount(ctx, ws.ID)
			ids[1] = id
			return err
		})
	}()

	// 後の方の INSERT が、先の方の未コミットの行のロック待ちに入るまで待つ。
	waiting := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var n int64
		if err := gdb.Raw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").
			Scan(&n).Error; err != nil {
			close(commit)
			wg.Wait()
			t.Fatal(err)
		}
		if n > 0 {
			waiting = true
			break
		}
	}
	close(commit)
	wg.Wait()
	if !waiting {
		t.Fatalf("second call never waited for the first one's lock (errs = %v)", errs)
	}

	for i, err := range errs {
		if err != nil {
			t.Fatalf("call #%d: %v", i+1, err)
		}
	}
	if ids[0] != ids[1] {
		t.Fatalf("ids differ: %s, %s", ids[0], ids[1])
	}
	var rows int64
	if err := gdb.Raw("SELECT count(*) FROM workspace_members WHERE workspace_id = ? AND principal_id = ?",
		uuid.UUID(ws.ID), uuid.UUID(ids[0])).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("member rows = %d, want 1", rows)
	}
}
