package apptask_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// pgEnv は実 DB で各サービスを main.go と同じフックで配線したもの。ワークスペースには admin(管理者)と
// owner(member。公開プロジェクト p のオーナー)がいる。
type pgEnv struct {
	tx         db.Tx
	deps       apptask.Deps
	taskRepo   *db.TaskRepository
	workspaces *appworkspace.Service
	teams      *appteam.Service
	projects   *appproject.Service
	statuses   *appstatus.Service
	labels     *applabel.Service
	tasks      *apptask.Service
	admin      user.User
	owner      user.User
	ws         workspace.ID
	p          project.Project
}

func savePGUser(t *testing.T, repo *db.UserRepository, name string, admin bool) user.User {
	t.Helper()
	s, _ := user.NewAuthSubject("sub-" + name)
	n, _ := user.NewDisplayName(name)
	u := user.Register(s, user.Profile{DisplayName: n})
	if admin {
		u = u.GrantSystemAdmin()
	}
	if err := repo.Save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func newPGEnv(t *testing.T) pgEnv {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	labelRepo := db.NewLabelRepository(gdb)
	e := pgEnv{tx: db.Tx{DB: gdb}, taskRepo: db.NewTaskRepository(gdb)}
	e.workspaces = appworkspace.NewService(wsRepo, userRepo, e.tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo)},
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo)}, time.Now)
	e.teams = appteam.NewService(teamRepo, e.workspaces, wsRepo, e.tx,
		[]appteam.TeamDeletedHook{appproject.NewTeamDeletionHook(projectRepo), apptask.NewTeamDeletionHook(e.taskRepo)})
	e.projects = appproject.NewService(projectRepo, e.workspaces, wsRepo, teamRepo, e.tx)
	e.statuses = appstatus.NewService(statusRepo, e.workspaces, wsRepo, e.tx)
	e.labels = applabel.NewService(labelRepo, e.workspaces, wsRepo, e.tx)
	e.deps = apptask.Deps{
		Repo: e.taskRepo, Scopes: e.workspaces, Projects: e.projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: labelRepo, Properties: db.NewPropertyRepository(gdb), Tx: e.tx, Now: time.Now,
	}
	e.tasks = apptask.NewService(e.deps)

	e.admin = savePGUser(t, userRepo, "admin", true)
	e.owner = savePGUser(t, userRepo, "owner", false)
	wn, _ := workspace.NewName("A")
	ws, err := e.workspaces.Create(ctx, e.admin.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	if ws, err = ws.AddMember(workspace.Member{Principal: e.owner.ID.Principal(), DisplayName: e.owner.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	k, _ := project.NewKey("TM")
	pn, _ := project.NewName("TM")
	v, err := e.projects.Create(ctx, e.owner.ID, e.ws, k, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	e.p = v.Project
	return e
}

func (e pgEnv) create(t *testing.T, raw string) task.Task {
	t.Helper()
	title, _ := task.NewTitle(raw)
	v, err := e.tasks.Create(context.Background(), e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return v.Task
}

func (e pgEnv) ownerScope() access.ProjectScope {
	scope := access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleMember)
	return access.GrantProject(scope, uuid.UUID(e.p.ID), access.ProjectRoleOwner)
}

// all はプロジェクトのタスクを DB から読み直す。
func (e pgEnv) all(t *testing.T) []task.Task {
	t.Helper()
	recs, err := e.taskRepo.ListByProject(context.Background(), e.ownerScope())
	if err != nil {
		t.Fatal(err)
	}
	out := make([]task.Task, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.Task)
	}
	return out
}

func (e pgEnv) find(t *testing.T, id task.ID) task.Task {
	t.Helper()
	rec, err := e.taskRepo.Find(context.Background(), e.ownerScope(), id)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Task
}

func (e pgEnv) setParent(child, parent task.ID) error {
	_, err := e.tasks.Update(context.Background(), e.owner.ID, e.ws, child, apptask.Patch{Parent: parent, HasParent: true, SetParent: true})
	return err
}

// race は a と b を同時に走らせ、両方の結果を返す。
func race(a, b func() error) (error, error) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	var errA, errB error
	wg.Add(2)
	go func() { defer wg.Done(); <-start; errA = a() }()
	go func() { defer wg.Done(); <-start; errB = b() }()
	close(start)
	wg.Wait()
	return errA, errB
}

// 2 台の server 相当(別々の Service)から同じプロジェクトに並行してタスクを作っても、番号は 1〜50 をちょうど 1 回ずつ使う。
func TestCreate_NumbersConcurrent(t *testing.T) {
	e := newPGEnv(t)
	services := []*apptask.Service{apptask.NewService(e.deps), apptask.NewService(e.deps)}
	const n = 50
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Go(func() {
			title, _ := task.NewTitle(fmt.Sprintf("t%02d", i))
			_, err := services[i%2].Create(context.Background(), e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got := []int{}
	for _, tk := range e.all(t) {
		got = append(got, tk.Number.Int())
	}
	slices.Sort(got)
	want := make([]int, n)
	for i := range want {
		want[i] = i + 1
	}
	if !slices.Equal(got, want) {
		t.Errorf("numbers = %v", got)
	}
}

// checkDepth は、親を持つタスクの親が親を持たないこと(親子が 2 段を超えないこと)を確かめる。
func (e pgEnv) checkDepth(t *testing.T, label string) {
	t.Helper()
	tasks := e.all(t)
	byID := map[task.ID]task.Task{}
	for _, tk := range tasks {
		byID[tk.ID] = tk
	}
	for _, tk := range tasks {
		if tk.HasParent && byID[tk.ParentID].HasParent {
			t.Fatalf("%s: %s -> %s -> %s exceeds two levels", label, tk.Title, byID[tk.ParentID].Title, byID[byID[tk.ParentID].ParentID].Title)
		}
	}
}

// okOrValidation は同時実行で負けた側が ErrValidation で拒まれていることを確かめる。
func okOrValidation(t *testing.T, label string, errs ...error) int {
	t.Helper()
	succeeded := 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case !errors.Is(err, domain.ErrValidation):
			t.Fatalf("%s: unexpected error %v", label, err)
		}
	}
	return succeeded
}

// 親子を付ける操作を同時に流しても、親子が 2 段を超えない。
func TestSetParentRace(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	for i := range 20 {
		// A を B の子にする操作と、B を A の子にする操作。多くとも一方だけが成功する。
		a, b := e.create(t, fmt.Sprintf("A%02d", i)), e.create(t, fmt.Sprintf("B%02d", i))
		errAB, errBA := race(func() error { return e.setParent(a.ID, b.ID) }, func() error { return e.setParent(b.ID, a.ID) })
		if n := okOrValidation(t, "A<->B", errAB, errBA); n > 1 {
			t.Fatalf("#%d: both A->B and B->A succeeded", i)
		}
		e.checkDepth(t, fmt.Sprintf("#%d A<->B", i))

		// T を X の子にする操作と、X を Y の子にする操作。
		tt, x, y := e.create(t, fmt.Sprintf("T%02d", i)), e.create(t, fmt.Sprintf("X%02d", i)), e.create(t, fmt.Sprintf("Y%02d", i))
		errTX, errXY := race(func() error { return e.setParent(tt.ID, x.ID) }, func() error { return e.setParent(x.ID, y.ID) })
		if n := okOrValidation(t, "T->X, X->Y", errTX, errXY); n > 1 {
			t.Fatalf("#%d: both T->X and X->Y succeeded", i)
		}
		e.checkDepth(t, fmt.Sprintf("#%d T->X->Y", i))

		// X の子を新しく作る操作と、X を Y の子にする操作。
		x2, y2 := e.create(t, fmt.Sprintf("X2%02d", i)), e.create(t, fmt.Sprintf("Y2%02d", i))
		errC, errXY2 := race(func() error {
			title, _ := task.NewTitle(fmt.Sprintf("C%02d", i))
			_, err := e.tasks.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title, Parent: x2.ID, HasParent: true})
			return err
		}, func() error { return e.setParent(x2.ID, y2.ID) })
		if n := okOrValidation(t, "create child of X, X->Y", errC, errXY2); n > 1 {
			t.Fatalf("#%d: both the child creation and X->Y succeeded", i)
		}
		e.checkDepth(t, fmt.Sprintf("#%d C->X->Y", i))
	}
}

func teamAssignee(id team.ID) task.Assignee {
	return task.Assignee{Kind: task.AssigneeTeam, ID: uuid.UUID(id)}
}

func (e pgEnv) assignTeam(t *testing.T, raw string) (team.Team, task.Task) {
	t.Helper()
	ctx := context.Background()
	n, _ := team.NewName(raw)
	tm, err := e.teams.Create(ctx, e.admin.ID, e.ws, n)
	if err != nil {
		t.Fatal(err)
	}
	tk := e.create(t, "担当 "+raw)
	_, err = e.tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, apptask.Patch{Fields: apptask.Fields{Assignees: []task.Assignee{teamAssignee(tm.ID)}, SetAssignees: true}})
	if err != nil {
		t.Fatal(err)
	}
	return tm, tk
}

// 担当のチームを削除すると担当者から消える。タスクの行を押さえて担当者を読んだ後にチームを削除しても、その後の保存
// (別のフィールドの更新)が消えたチームを書き戻さない。チームの削除のフックがタスクの行のロックを待つため。
func TestDeleteTeamRemovesAssignee(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tm, tk := e.assignTeam(t, "dev")
	if err := e.teams.Delete(ctx, e.admin.ID, e.ws, tm.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.find(t, tk.ID).Assignees; len(got) != 0 {
		t.Errorf("assignees after team deletion = %+v", got)
	}

	tm2, tk2 := e.assignTeam(t, "ops")
	deleteErr := make(chan error, 1)
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := e.projects.LockedProjectScope(ctx, e.owner.ID, e.ws, e.p.ID)
		if err != nil {
			return err
		}
		cur, err := e.taskRepo.FindForUpdate(ctx, ps, tk2.ID)
		if err != nil {
			return err
		}
		go func() { deleteErr <- e.teams.Delete(context.Background(), e.admin.ID, e.ws, tm2.ID) }()
		time.Sleep(300 * time.Millisecond)
		title, _ := task.NewTitle("改名")
		if cur, err = cur.Retitle(ps, title); err != nil {
			return err
		}
		return e.taskRepo.Save(ctx, ps, cur)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-deleteErr; err != nil {
		t.Fatalf("delete: %v", err)
	}
	got := e.find(t, tk2.ID)
	if slices.Contains(got.Assignees, teamAssignee(tm2.ID)) {
		t.Error("deleted team was written back as an assignee")
	}
	if got.Title.String() != "改名" {
		t.Errorf("title = %q", got.Title.String())
	}
}

// ラベルの削除も、タスクの行を押さえてラベルを読んだ後の保存が、消えたラベルを書き戻さない。
func TestDeleteLabelDuringSave_DoesNotWriteBack(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	ln, _ := label.NewName("bug")
	c, _ := color.New("#ff0000")
	l, err := e.labels.Create(ctx, e.admin.ID, e.ws, ln, c)
	if err != nil {
		t.Fatal(err)
	}
	tk := e.create(t, "ラベル付き")
	if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, apptask.Patch{Fields: apptask.Fields{Labels: []label.ID{l.ID}, SetLabels: true}}); err != nil {
		t.Fatal(err)
	}
	deleteErr := make(chan error, 1)
	err = e.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := e.projects.LockedProjectScope(ctx, e.owner.ID, e.ws, e.p.ID)
		if err != nil {
			return err
		}
		cur, err := e.taskRepo.FindForUpdate(ctx, ps, tk.ID)
		if err != nil {
			return err
		}
		go func() { deleteErr <- e.labels.Delete(context.Background(), e.admin.ID, e.ws, l.ID) }()
		time.Sleep(300 * time.Millisecond)
		title, _ := task.NewTitle("改名")
		if cur, err = cur.Retitle(ps, title); err != nil {
			return err
		}
		return e.taskRepo.Save(ctx, ps, cur)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-deleteErr; err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := e.find(t, tk.ID).Labels; len(got) != 0 {
		t.Errorf("deleted label was written back: %+v", got)
	}
}

// ステータス S の削除と、タスクを S にする更新を同時に流しても、S が消えたのにタスクが S を指す状態にならない。
func TestDeleteStatusWhileAssigning(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tk := e.create(t, "対象")
	c, _ := color.New("#00ff00")

	// 更新が先にステータスの行を押さえた場合: 削除は更新のコミットを待ち、タスクが使っているので ErrConflict になる。
	hn, _ := status.NewName("held")
	held, err := e.statuses.Create(ctx, e.admin.ID, e.ws, hn, c, status.CategoryInProgress, false)
	if err != nil {
		t.Fatal(err)
	}
	deleteErr := make(chan error, 1)
	err = e.tx.InTx(ctx, func(ctx context.Context) error {
		// 外側のトランザクションに参加するので、ステータスの FOR SHARE とタスクの行のロックをコミットまで持つ。
		if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, apptask.Patch{Fields: apptask.Fields{Status: held.ID, SetStatus: true}}); err != nil {
			return err
		}
		go func() { deleteErr <- e.statuses.Delete(context.Background(), e.admin.ID, e.ws, held.ID) }()
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-deleteErr; !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("delete of a status being assigned: got %v, want ErrConflict", err)
	}

	for i := range 20 {
		n, _ := status.NewName(fmt.Sprintf("S%02d", i))
		s, err := e.statuses.Create(ctx, e.admin.ID, e.ws, n, c, status.CategoryInProgress, false)
		if err != nil {
			t.Fatal(err)
		}
		deleteErr, updateErr := race(func() error {
			return e.statuses.Delete(ctx, e.admin.ID, e.ws, s.ID)
		}, func() error {
			_, err := e.tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, apptask.Patch{Fields: apptask.Fields{Status: s.ID, SetStatus: true}})
			return err
		})
		if deleteErr != nil && !errors.Is(deleteErr, domain.ErrConflict) {
			t.Fatalf("#%d delete: %v", i, deleteErr)
		}
		if updateErr != nil && !errors.Is(updateErr, domain.ErrValidation) {
			t.Fatalf("#%d update: %v", i, updateErr)
		}
		list, err := e.statuses.List(ctx, e.admin.ID, e.ws)
		if err != nil {
			t.Fatal(err)
		}
		exists := slices.ContainsFunc(list, func(x status.Status) bool { return x.ID == s.ID })
		if got := e.find(t, tk.ID); !exists && got.StatusID == s.ID {
			t.Fatalf("#%d: status deleted but the task still points to it (delete: %v, update: %v)", i, deleteErr, updateErr)
		}
	}
}

// タスクの行のロックを待つ間にプロジェクトが非公開にされたら、参加者でないワークスペース管理者の更新は、ロックした後の
// 状態で ProjectScope を作り直して ErrNotFound になり、見られなくなったタスクを書き換えない。
func TestUpdate_ConcurrentMadePrivate(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tk := e.create(t, "元の題")
	updateErr := make(chan error, 1)
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		if _, err := e.taskRepo.FindForUpdate(ctx, e.ownerScope(), tk.ID); err != nil {
			return err
		}
		n, _ := project.NewName("非公開")
		if _, err := e.projects.Update(ctx, e.owner.ID, e.ws, e.p.ID, n, e.p.Description, e.p.Period, e.p.Status, project.VisibilityPrivate); err != nil {
			return err
		}
		go func() {
			title, _ := task.NewTitle("乗っ取り")
			_, err := e.tasks.Update(context.Background(), e.admin.ID, e.ws, tk.ID, apptask.Patch{Title: title, SetTitle: true})
			updateErr <- err
		}()
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-updateErr; !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("admin's update: got %v, want ErrNotFound", err)
	}
	if got := e.find(t, tk.ID); got.Title.String() != "元の題" {
		t.Errorf("title = %q", got.Title.String())
	}
}
