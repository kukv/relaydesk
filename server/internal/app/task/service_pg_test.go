package apptask_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	applabel "github.com/kukv/relaydesk/server/internal/app/label"
	"github.com/kukv/relaydesk/server/internal/app/notification/notificationtest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appteam "github.com/kukv/relaydesk/server/internal/app/team"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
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
	outbox     *db.OutboxRepository
	workspaces *appworkspace.Service
	teams      *appteam.Service
	projects   *appproject.Service
	statuses   *appstatus.Service
	labels     *applabel.Service
	tasks      *apptask.Service
	agents     *db.AgentRepository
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
	e := pgEnv{tx: db.Tx{DB: gdb}, taskRepo: db.NewTaskRepository(gdb), outbox: db.NewOutboxRepository(gdb), agents: db.NewAgentRepository(gdb)}
	e.workspaces = appworkspace.NewService(wsRepo, userRepo, e.tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo)},
		[]appworkspace.MemberRemovedHook{appteam.NewMemberRemovalHook(teamRepo), appproject.NewMemberRemovalHook(projectRepo)}, time.Now, &apptest.Recorder{})
	e.teams = appteam.NewService(teamRepo, e.workspaces, wsRepo, e.tx,
		[]appteam.TeamDeletedHook{appproject.NewTeamDeletionHook(projectRepo), apptask.NewTeamDeletionHook(e.taskRepo)})
	e.projects = appproject.NewService(projectRepo, e.workspaces, wsRepo, teamRepo, e.agents, e.tx, &apptest.Recorder{})
	e.statuses = appstatus.NewService(statusRepo, e.workspaces, wsRepo, e.tx)
	e.labels = applabel.NewService(labelRepo, e.workspaces, wsRepo, e.tx)
	e.deps = apptask.Deps{
		Repo: e.taskRepo, Scopes: e.workspaces, Projects: e.projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teamRepo, Statuses: statusRepo, Labels: labelRepo, Properties: db.NewPropertyRepository(gdb), Tx: e.tx, Now: time.Now, Events: &apptest.Recorder{}, Notifier: notificationtest.Noop{}, Attachments: attachmenttest.NoopCleaner{},
		Occurrences: e.outbox, PullRequests: db.NewGitHubRepository(gdb),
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
	recs, _, err := e.taskRepo.ListByProject(context.Background(), e.ownerScope(), task.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]task.Task, 0, len(recs))
	for _, r := range recs {
		// 一覧は本文を読まないので、1 件ずつ読み直す。
		out = append(out, e.find(t, r.Task.ID))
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

// newProject は owner がオーナーのプロジェクトを作る。
func (e pgEnv) newProject(t *testing.T, key string, vis project.Visibility) project.Project {
	t.Helper()
	k, _ := project.NewKey(key)
	pn, _ := project.NewName(key)
	v, err := e.projects.Create(context.Background(), e.owner.ID, e.ws, k, pn, project.Description{}, calendar.Period{}, vis)
	if err != nil {
		t.Fatal(err)
	}
	return v.Project
}

func (e pgEnv) scopeOf(p project.Project) access.ProjectScope {
	scope := access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleMember)
	return access.GrantProject(scope, uuid.UUID(p.ID), access.ProjectRoleOwner)
}

func (e pgEnv) createChild(t *testing.T, raw string, parent task.ID) task.Task {
	t.Helper()
	title, _ := task.NewTitle(raw)
	v, err := e.tasks.Create(context.Background(), e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title, Parent: parent, HasParent: true})
	if err != nil {
		t.Fatal(err)
	}
	return v.Task
}

// 子を持つ親を移すと、親と子は移し先の連番(親、子は ID 順)になり、親子関係とステータスは保たれ、マイルストーンは
// 外れる。旧キーは新しいタスクを返す。各タスクの履歴に moved(project と number)が 1 行ずつ残る。子だけは移せない。
func TestMove_ParentWithChildren(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	mv := e.newProject(t, "MV", project.VisibilityPublic)
	title, _ := task.NewTitle("先にあるタスク")
	if _, err := e.tasks.Create(ctx, e.owner.ID, e.ws, mv.ID, apptask.NewTask{Title: title}); err != nil {
		t.Fatal(err)
	}
	// older は親より ID が小さい子(後から親に付ける)。
	older := e.create(t, "古い子") // TM-1
	parent := e.create(t, "親")  // TM-2
	mn, _ := project.NewName("M1")
	m, err := e.projects.CreateMilestone(ctx, e.owner.ID, e.ws, e.p.ID, mn, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, parent.ID, apptask.Patch{Fields: apptask.Fields{Milestone: m.ID, HasMilestone: true, SetMilestone: true}}); err != nil {
		t.Fatal(err)
	}
	c1 := e.createChild(t, "子1", parent.ID) // TM-3。親のマイルストーンを引き継ぐ
	c2 := e.createChild(t, "子2", parent.ID) // TM-4
	if err := e.setParent(older.ID, parent.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, c1.ID, mv.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("move a subtask: got %v, want ErrConflict", err)
	}
	v, err := e.tasks.Move(ctx, e.owner.ID, e.ws, parent.ID, mv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Key.String() != "MV-2" || v.Task.HasMilestone {
		t.Errorf("moved = %s milestone %v", v.Key.String(), v.Task.HasMilestone)
	}
	if left := e.all(t); len(left) != 0 {
		t.Errorf("tasks left in TM: %d", len(left))
	}
	recs, _, err := e.taskRepo.ListByProject(ctx, e.scopeOf(mv), task.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[task.ID]task.Task{}
	for _, r := range recs {
		got[r.Task.ID] = task.Task(r.Task)
	}
	for _, w := range []struct {
		t      task.Task
		number int
	}{{parent, 2}, {older, 3}, {c1, 4}, {c2, 5}} {
		g, ok := got[w.t.ID]
		if !ok {
			t.Fatalf("%s is not in MV", w.t.Title.String())
		}
		if g.Number.Int() != w.number || g.HasMilestone || g.StatusID != w.t.StatusID {
			t.Errorf("%s: number %d milestone %v status %v", w.t.Title.String(), g.Number.Int(), g.HasMilestone, g.StatusID)
		}
		if w.t.ID != parent.ID && (!g.HasParent || g.ParentID != parent.ID) {
			t.Errorf("%s lost its parent", w.t.Title.String())
		}
	}

	for old, want := range map[string]task.ID{"TM-1": older.ID, "TM-2": parent.ID, "TM-3": c1.ID, "TM-4": c2.ID} {
		k, _ := task.ParseKey(old)
		v, err := e.tasks.GetByKey(ctx, e.owner.ID, e.ws, k)
		if err != nil {
			t.Fatalf("%s: %v", old, err)
		}
		if v.Task.ID != want || v.Task.ProjectID != mv.ID {
			t.Errorf("%s resolved to %s", old, v.Key.String())
		}
	}

	actsPage, err := e.tasks.Activities(ctx, e.owner.ID, e.ws, c1.ID, apptask.ActivityPageRequest{})
	acts := actsPage.Items
	if err != nil {
		t.Fatal(err)
	}
	last := acts[len(acts)-1]
	if !last.Kind.IsMoved() || len(last.Changes) != 3 {
		t.Fatalf("last activity of c1 = %+v", last)
	}
	for i, w := range []struct {
		field    activity.Field
		from, to string
	}{
		{activity.FieldMilestone, `"` + m.ID.String() + `"`, "null"},
		{activity.FieldProject, `"` + e.p.ID.String() + `"`, `"` + mv.ID.String() + `"`},
		{activity.FieldNumber, "3", "4"},
	} {
		c := last.Changes[i]
		if c.Field != w.field || string(c.From) != w.from || string(c.To) != w.to {
			t.Errorf("change %d = %s %s -> %s, want %s %s -> %s", i, c.Field, c.From, c.To, w.field, w.from, w.to)
		}
	}
}

// タスクを消すと旧キーも消える。
func TestDelete_RemovesAlias(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	mv := e.newProject(t, "MV", project.VisibilityPublic)
	tk := e.create(t, "移して消す")
	if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, tk.ID, mv.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.tasks.Delete(ctx, e.owner.ID, e.ws, tk.ID); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := e.tx.DB.Table("task_aliases").Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("aliases left: %d", n)
	}
}

// 移動と更新を同時に流す。更新する admin は公開の TM を書けるが、移し先の非公開プロジェクトを見られない。更新は移動の
// 前に成功するか、ロックを待つ間に移されて ErrNotFound になり、移し先のタスクに移し元の権限で書かない。
func TestUpdateDuringMove(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	pv := e.newProject(t, "PV", project.VisibilityPrivate)
	update := func(id task.ID) error {
		title, _ := task.NewTitle("乗っ取り")
		_, err := e.tasks.Update(ctx, e.admin.ID, e.ws, id, apptask.Patch{Title: title, SetTitle: true})
		return err
	}
	check := func(label string, id task.ID, updateErr error) {
		t.Helper()
		if updateErr != nil && !errors.Is(updateErr, domain.ErrNotFound) {
			t.Fatalf("%s: update: %v", label, updateErr)
		}
		rec, err := e.taskRepo.Find(ctx, e.scopeOf(pv), id)
		if err != nil {
			t.Fatalf("%s: the task is not in PV: %v", label, err)
		}
		acts, _, err := e.taskRepo.ListActivities(ctx, e.scopeOf(pv), id, activity.Cursor{}, task.PageSize{})
		if err != nil {
			t.Fatal(err)
		}
		kinds := make([]string, 0, len(acts))
		for _, a := range acts {
			kinds = append(kinds, string(a.Kind))
		}
		if updateErr == nil {
			if rec.Task.Title.String() != "乗っ取り" || !slices.Equal(kinds, []string{"created", "updated", "moved"}) {
				t.Fatalf("%s: update succeeded but title %q, activities %v", label, rec.Task.Title.String(), kinds)
			}
			return
		}
		if rec.Task.Title.String() != "元の題" || !slices.Equal(kinds, []string{"created", "moved"}) {
			t.Fatalf("%s: written after the move: title %q, activities %v", label, rec.Task.Title.String(), kinds)
		}
	}

	// 移動が先にタスクの行を押さえた場合: 更新はロックを待ち、移された後で ErrNotFound になる。
	tk := e.create(t, "元の題")
	updateErr := make(chan error, 1)
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, tk.ID, pv.ID); err != nil {
			return err
		}
		go func() { updateErr <- update(tk.ID) }()
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	uerr := <-updateErr
	if !errors.Is(uerr, domain.ErrNotFound) {
		t.Fatalf("update while moving: got %v, want ErrNotFound", uerr)
	}
	check("held", tk.ID, uerr)

	for i := range 20 {
		tk := e.create(t, "元の題")
		moveErr, updateErr := race(func() error {
			_, err := e.tasks.Move(ctx, e.owner.ID, e.ws, tk.ID, pv.ID)
			return err
		}, func() error { return update(tk.ID) })
		if moveErr != nil {
			t.Fatalf("#%d move: %v", i, moveErr)
		}
		check(fmt.Sprintf("#%d", i), tk.ID, updateErr)
	}
}

// 移動が親の行のロックを待つ間に付いた子も、親と一緒に移る。
func TestMove_ChildAttachedWhileWaiting(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	mv := e.newProject(t, "MV", project.VisibilityPublic)
	parent, late := e.create(t, "親"), e.create(t, "後から付く子")
	moveErr := make(chan error, 1)
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		// 外側のトランザクションに参加するので、親と子の行のロックをコミットまで持つ。
		if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, late.ID, apptask.Patch{Parent: parent.ID, HasParent: true, SetParent: true}); err != nil {
			return err
		}
		go func() {
			_, err := e.tasks.Move(context.Background(), e.owner.ID, e.ws, parent.ID, mv.ID)
			moveErr <- err
		}()
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-moveErr; err != nil {
		t.Fatalf("move: %v", err)
	}
	rec, err := e.taskRepo.Find(ctx, e.scopeOf(mv), late.ID)
	if err != nil {
		t.Fatalf("the late child was left behind: %v", err)
	}
	if !rec.Task.HasParent || rec.Task.ParentID != parent.ID {
		t.Errorf("late child lost its parent: %+v", rec.Task)
	}
}

// 同じタスクを同時に変えると、送信箱の出来事は seq の順がコミットの順と一致する(タスクの行のロックで直列になる)。
// 最後の出来事のタイトルの変更が、タスクの今のタイトルになっている。
func TestUpdate_OutboxFollowsCommitOrder(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tk := e.create(t, "最初")
	rename := func(raw string) func() error {
		return func() error {
			title, _ := task.NewTitle(raw)
			_, err := e.tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, apptask.Patch{Title: title, SetTitle: true})
			return err
		}
	}
	if errA, errB := race(rename("A"), rename("B")); errA != nil || errB != nil {
		t.Fatalf("errA = %v, errB = %v", errA, errB)
	}

	msgs, err := db.NewOutboxRepository(e.tx.DB).Unsent(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, m := range msgs {
		o, err := db.DecodeOccurrence(m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if c, ok := o.Changed(activity.FieldTitle); ok && o.TaskID == tk.ID {
			var to string
			if err := json.Unmarshal(c.To, &to); err != nil {
				t.Fatal(err)
			}
			titles = append(titles, to)
		}
	}
	if cur := e.find(t, tk.ID).Title.String(); len(titles) != 2 || titles[1] != cur {
		t.Errorf("title changes in seq order = %v, current title = %q", titles, cur)
	}
}

// addLabel は今のタスクのラベルに l を足す build。
func addLabel(l label.ID) func(task.Task) (apptask.Patch, bool, error) {
	return func(cur task.Task) (apptask.Patch, bool, error) {
		if slices.Contains(cur.Labels, l) {
			return apptask.Patch{}, false, nil
		}
		return apptask.Patch{Fields: apptask.Fields{Labels: append(slices.Clone(cur.Labels), l), SetLabels: true}}, true, nil
	}
}

func (e pgEnv) newLabel(t *testing.T, raw string) label.Label {
	t.Helper()
	n, _ := label.NewName(raw)
	c, _ := color.New("#123456")
	l, err := e.labels.Create(context.Background(), e.admin.ID, e.ws, n, c)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// 人の Update(タイトル)とルールの ApplyAutomation(今のラベルに足す)を同じタスクに並べて走らせても、両方が
// 成功し、両方の変更が残って、履歴は 2 行になる。
func TestApplyAutomation_ConcurrentWithUserUpdate(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	auto := e.newLabel(t, "自動")
	for i := range 5 {
		tk := e.create(t, fmt.Sprintf("並行%d", i))
		title, _ := task.NewTitle(fmt.Sprintf("人が変えた%d", i))
		errA, errB := race(
			func() error {
				_, err := e.tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, apptask.Patch{Title: title, SetTitle: true})
				return err
			},
			func() error {
				return e.tx.InTx(ctx, func(ctx context.Context) error {
					_, err := e.tasks.ApplyAutomation(ctx, e.ws, e.p.ID, activity.ByRule(uuid.New()), tk.ID, addLabel(auto.ID))
					return err
				})
			},
		)
		if errA != nil || errB != nil {
			t.Fatalf("update = %v, automation = %v", errA, errB)
		}
		got := e.find(t, tk.ID)
		if got.Title.String() != title.String() || !slices.Contains(got.Labels, auto.ID) {
			t.Errorf("task = %+v", got)
		}
		listPage, err := e.tasks.Activities(ctx, e.owner.ID, e.ws, tk.ID, apptask.ActivityPageRequest{})
		list := listPage.Items
		if err != nil {
			t.Fatal(err)
		}
		updated := 0
		for _, a := range list {
			if a.Kind.IsUpdated() {
				updated++
			}
		}
		if updated != 2 {
			t.Errorf("updated entries = %d, want 2", updated)
		}
	}
}

// 非公開のプロジェクトでも、ルールは可視性で絞られずに書ける(主体を持たない)。ルールが起こした変更なので、出来事は
// 送信箱に書かない。
func TestApplyAutomation_PrivateProject(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	priv := e.newProject(t, "PRIV", project.VisibilityPrivate)
	title, _ := task.NewTitle("非公開")
	v, err := e.tasks.Create(ctx, e.owner.ID, e.ws, priv.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	l := e.newLabel(t, "自動")
	by := activity.ByRule(uuid.New())
	var changed bool
	err = e.tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		changed, err = e.tasks.ApplyAutomation(ctx, e.ws, priv.ID, by, v.Task.ID, addLabel(l.ID))
		return err
	})
	if err != nil || !changed {
		t.Fatalf("ApplyAutomation = %v, %v", changed, err)
	}
	rec, err := e.taskRepo.Find(ctx, e.scopeOf(priv), v.Task.ID)
	if err != nil || !slices.Equal(rec.Task.Labels, []label.ID{l.ID}) {
		t.Errorf("task = %+v, %v", rec.Task, err)
	}
	// 履歴には、ルールの行為者がそのまま残る。
	entries, _, err := e.taskRepo.ListActivities(ctx, e.scopeOf(priv), v.Task.ID, activity.Cursor{}, task.PageSize{})
	if err != nil || len(entries) != 2 || entries[1].Actor != by {
		t.Errorf("activities = %+v, %v", entries, err)
	}
	msgs, err := e.outbox.Unsent(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		o, err := db.DecodeOccurrence(m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if o.TaskID == v.Task.ID && o.Kind.IsTaskUpdated() {
			t.Errorf("occurrence by the rule = %+v, want none", o)
		}
	}
}

// 実 DB で、ラベル付きの子タスクを複製すると(元と親を LockPair で押さえる経路)、同じ親の子になり、ラベルと
// 複製から元への cloned の関連が保存される。
func TestClone_ChildWithLabel(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	parent := e.create(t, "親")
	child := e.createChild(t, "子", parent.ID)
	l := e.newLabel(t, "bug")
	if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, child.ID, apptask.Patch{Fields: apptask.Fields{Labels: []label.ID{l.ID}, SetLabels: true}}); err != nil {
		t.Fatal(err)
	}
	v, err := e.tasks.Clone(ctx, e.owner.ID, e.ws, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := e.find(t, v.Task.ID)
	if !got.HasParent || got.ParentID != parent.ID || !slices.Equal(got.Labels, []label.ID{l.ID}) {
		t.Errorf("clone = %+v", got)
	}
	rels, err := e.tasks.Relations(ctx, e.owner.ID, e.ws, child.ID)
	if err != nil || len(rels) != 1 || rels[0].From != got.ID || rels[0].To != child.ID || !rels[0].Kind.IsCloned() {
		t.Errorf("relations = %+v, %v", rels, err)
	}
}

// agentRun はワークスペースにエージェントを作り(ワークスペースのメンバーにもなる)、タスク tk の run を owner の依頼で作る。
func (e pgEnv) agentRun(t *testing.T, tk task.Task) (agent.Agent, agentrun.Run) {
	t.Helper()
	n, _ := agent.NewName("coder")
	d, _ := user.NewDisplayName("Coder")
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: e.ws, Name: n, DisplayName: d, Model: agent.DefaultModel}
	if err := e.agents.Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	return a, agentrun.New(tk, a, e.owner.ID, agentrun.DefaultTokenLimit(), agentrun.Override{})
}

func agentAssignee(a agent.Agent) task.Assignee {
	return task.Assignee{Kind: task.AssigneeAgent, ID: uuid.UUID(a.ID)}
}

func (e pgEnv) statusOf(t *testing.T, c status.Category) status.ID {
	t.Helper()
	set, err := e.deps.Statuses.LoadSet(context.Background(), e.ownerScope().Workspace())
	if err != nil {
		t.Fatal(err)
	}
	return set.DefaultOf(c).ID
}

// updates は owner から見たタスクの履歴のうち updated の行を返す。
func (e pgEnv) updates(t *testing.T, id task.ID) []activity.Entry {
	t.Helper()
	esPage, err := e.tasks.Activities(context.Background(), e.owner.ID, e.ws, id, apptask.ActivityPageRequest{})
	es := esPage.Items
	if err != nil {
		t.Fatal(err)
	}
	var out []activity.Entry
	for _, x := range es {
		if x.Kind == activity.EntryUpdated {
			out = append(out, x)
		}
	}
	return out
}

// エージェントとしてタスクを変えると、履歴の行為者はエージェントで依頼者の代わり。非公開プロジェクトの参加者から
// 外された後・見えないプロジェクトへ移された後は ErrNotFound。親・重複元の指定は ErrValidation。
func TestService_UpdateAsAgent(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	private := e.newProject(t, "PR", project.VisibilityPrivate)
	title, _ := task.NewTitle("非公開")
	pv, err := e.tasks.Create(ctx, e.owner.ID, e.ws, private.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	a, ra := e.agentRun(t, pv.Task)
	agentP := project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(a.ID)}
	if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, private.ID, agentP); err != nil {
		t.Fatal(err)
	}

	done := e.statusOf(t, status.CategoryDone)
	v, err := e.tasks.UpdateAsAgent(ctx, ra, pv.Task.ID, apptask.Patch{Fields: apptask.Fields{Status: done, SetStatus: true}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Task.StatusID != done {
		t.Errorf("status = %s, want %s", v.Task.StatusID, done)
	}
	ups := e.updates(t, pv.Task.ID)
	want := activity.Actor{Kind: activity.ActorAgent, Principal: a.Principal(), OnBehalfOf: e.owner.ID.Principal()}
	if len(ups) != 1 || ups[0].Actor != want {
		t.Errorf("updates = %+v, want 1 by %+v", ups, want)
	}

	parent := e.create(t, "親")
	for name, p := range map[string]apptask.Patch{
		"親":     {Parent: parent.ID, HasParent: true, SetParent: true},
		"親から外す": {SetParent: true},
		"重複元":   {DuplicateOf: parent.ID, HasDuplicateOf: true},
	} {
		if _, err := e.tasks.UpdateAsAgent(ctx, ra, pv.Task.ID, p); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}

	if err := e.projects.RemoveParticipant(ctx, e.owner.ID, e.ws, private.ID, agentP); err != nil {
		t.Fatal(err)
	}
	newTitle, _ := task.NewTitle("書けない")
	if _, err := e.tasks.UpdateAsAgent(ctx, ra, pv.Task.ID, apptask.Patch{Title: newTitle, SetTitle: true}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after removed from participants: err = %v, want ErrNotFound", err)
	}

	// 公開プロジェクトのタスクは書けるが、見えないプロジェクトへ移した後は ErrNotFound。
	pub := e.create(t, "公開")
	if _, err := e.tasks.UpdateAsAgent(ctx, ra, pub.ID, apptask.Patch{Title: newTitle, SetTitle: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.Move(ctx, e.owner.ID, e.ws, pub.ID, private.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.UpdateAsAgent(ctx, ra, pub.ID, apptask.Patch{Title: title, SetTitle: true}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after moved to a hidden project: err = %v, want ErrNotFound", err)
	}
	if _, _, err := e.tasks.ReadAsAgent(ctx, ra, pub.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("read after moved to a hidden project: err = %v, want ErrNotFound", err)
	}
}

// エージェントとして人に戻すと、連絡先を担当者に足して印を付け、履歴の行為者はエージェントで依頼者の代わり。連絡先が
// ゼロ値なら印だけを付ける。エージェントが見られなければ ErrNotFound。
func TestService_HandBackAsAgent(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tk := e.create(t, "直す")
	a, ra := e.agentRun(t, tk)
	if err := e.tasks.HandBackAsAgent(ctx, ra, tk.ID, e.owner.ID); err != nil {
		t.Fatal(err)
	}
	got, err := e.tasks.Get(ctx, e.owner.ID, e.ws, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	contact := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}
	if !got.Task.IsHandedBack() || !slices.Equal(got.Task.Assignees, []task.Assignee{contact}) {
		t.Errorf("task = %v %v", got.Task.IsHandedBack(), got.Task.Assignees)
	}
	ups := e.updates(t, tk.ID)
	want := activity.Actor{Kind: activity.ActorAgent, Principal: a.Principal(), OnBehalfOf: e.owner.ID.Principal()}
	if len(ups) != 1 || ups[0].Actor != want || ups[0].Changes[0].Field != activity.FieldAssignees {
		t.Errorf("updates = %+v, want 1 by %+v", ups, want)
	}

	marked := e.create(t, "印だけ")
	if err := e.tasks.HandBackAsAgent(ctx, ra, marked.ID, user.ID{}); err != nil {
		t.Fatal(err)
	}
	if got, err := e.tasks.Get(ctx, e.owner.ID, e.ws, marked.ID); err != nil || !got.Task.IsHandedBack() || len(got.Task.Assignees) != 0 {
		t.Errorf("mark only = %+v, %v", got.Task, err)
	}

	private := e.newProject(t, "PR", project.VisibilityPrivate)
	title, _ := task.NewTitle("見えない")
	pv, err := e.tasks.Create(ctx, e.owner.ID, e.ws, private.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.tasks.HandBackAsAgent(ctx, ra, pv.Task.ID, e.owner.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("hidden task err = %v, want ErrNotFound", err)
	}
}

// エージェントとしてタスクと子タスクを読める。
func TestService_ReadAsAgent(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	parent := e.create(t, "親")
	c1 := e.createChild(t, "子1", parent.ID)
	c2 := e.createChild(t, "子2", parent.ID)
	e.create(t, "無関係")
	_, ra := e.agentRun(t, parent)

	v, children, err := e.tasks.ReadAsAgent(ctx, ra, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Task.ID != parent.ID || v.Key.String() != "TM-1" {
		t.Errorf("view = %+v", v)
	}
	var ids []task.ID
	for _, c := range children {
		ids = append(ids, c.ID)
	}
	want := []task.ID{c1.ID, c2.ID}
	slices.SortFunc(want, func(a, b task.ID) int { return slices.Compare(a[:], b[:]) })
	if !slices.Equal(ids, want) {
		t.Errorf("children = %v, want %v", ids, want)
	}
}

// エージェントとして、タスクに紐づいたプルリクエストを CI の結果つきで読める。非公開のプロジェクトで参加者でなければ
// ErrNotFound。
func TestService_PullRequestsAsAgent(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	private := e.newProject(t, "PR", project.VisibilityPrivate)
	title, _ := task.NewTitle("非公開")
	pv, err := e.tasks.Create(ctx, e.owner.ID, e.ws, private.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	gh := db.NewGitHubRepository(e.tx.DB)
	pr := github.PullRequest{
		ID: github.NewPullRequestID(), WorkspaceID: e.ws, Repository: 10, RepositoryName: "acme/api", Number: 7,
		Title: "Update deps", HeadRef: "renovate/foo", HeadSHA: "sha1", URL: "https://github.com/acme/api/pull/7",
		State: github.PRStateOpen, UpdatedAt: time.Now(), Review: github.ReviewNone,
	}
	if err := gh.SavePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	if _, err := gh.Link(ctx, e.ws, pv.Task.ID, pr.ID, activity.ActorUser, github.LinkRefs); err != nil {
		t.Fatal(err)
	}
	check := github.CheckObservation{Repository: 10, SHA: "sha1", Key: "status:ci", State: github.CheckFailure, UpdatedAt: time.Now()}
	if err := gh.SaveCheck(ctx, e.ws, check); err != nil {
		t.Fatal(err)
	}
	a, ra := e.agentRun(t, pv.Task)

	if _, err := e.tasks.PullRequestsAsAgent(ctx, ra, pv.Task.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("not a participant: err = %v, want ErrNotFound", err)
	}

	agentP := project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(a.ID)}
	if _, err := e.projects.AddParticipant(ctx, e.owner.ID, e.ws, private.ID, agentP); err != nil {
		t.Fatal(err)
	}
	vs, err := e.tasks.PullRequestsAsAgent(ctx, ra, pv.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 || vs[0].PullRequest.ID != pr.ID || !vs[0].CI.IsFailure() || !vs[0].Kind.IsRefs() {
		t.Errorf("views = %+v, want PR #7 with a failed CI linked as refs", vs)
	}
}

// 始めると、未着手・バックログのタスクはエージェントが担当者に足され(元の担当者は残る)、進行中の既定のステータスに
// なる。レビュー中のタスクは担当者だけ足され、ステータスは変わらない。2 回呼んでも履歴は 1 行で、行為者はエージェントが
// 依頼者の代わりに。
func TestService_StartAsAgent(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	inProgress := e.statusOf(t, status.CategoryInProgress)
	ownerA := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}
	notStarted := e.create(t, "未着手")
	if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, notStarted.ID, apptask.Patch{Fields: apptask.Fields{
		Assignees: []task.Assignee{ownerA}, SetAssignees: true,
	}}); err != nil {
		t.Fatal(err)
	}
	a, ra := e.agentRun(t, notStarted)
	wantActor := activity.Actor{Kind: activity.ActorAgent, Principal: a.Principal(), OnBehalfOf: e.owner.ID.Principal()}

	before := len(e.updates(t, notStarted.ID))
	for range 2 {
		if err := e.tasks.StartAsAgent(ctx, ra, notStarted.ID); err != nil {
			t.Fatal(err)
		}
	}
	got := e.find(t, notStarted.ID)
	if got.StatusID != inProgress || !slices.Contains(got.Assignees, agentAssignee(a)) || !slices.Contains(got.Assignees, ownerA) {
		t.Errorf("task = %+v", got)
	}
	if ups := e.updates(t, notStarted.ID)[before:]; len(ups) != 1 || ups[0].Actor != wantActor {
		t.Errorf("updates = %+v, want 1 by %+v", ups, wantActor)
	}

	backlog := e.create(t, "バックログ")
	if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, backlog.ID, apptask.Patch{Fields: apptask.Fields{Status: e.statusOf(t, status.CategoryBacklog), SetStatus: true}}); err != nil {
		t.Fatal(err)
	}
	if err := e.tasks.StartAsAgent(ctx, ra, backlog.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.find(t, backlog.ID); got.StatusID != inProgress || !slices.Contains(got.Assignees, agentAssignee(a)) {
		t.Errorf("backlog task = %+v", got)
	}

	inReview := e.create(t, "レビュー中")
	review := e.statusOf(t, status.CategoryInReview)
	if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, inReview.ID, apptask.Patch{Fields: apptask.Fields{Status: review, SetStatus: true}}); err != nil {
		t.Fatal(err)
	}
	if err := e.tasks.StartAsAgent(ctx, ra, inReview.ID); err != nil {
		t.Fatal(err)
	}
	got = e.find(t, inReview.ID)
	if got.StatusID != review || !slices.Contains(got.Assignees, agentAssignee(a)) {
		t.Errorf("in review task = %+v", got)
	}
}

// newAgent はワークスペースに名前 name のエージェントを作る(ワークスペースのメンバーにもなる)。
func (e pgEnv) newAgent(t *testing.T, name string) agent.Agent {
	t.Helper()
	n, _ := agent.NewName(name)
	d, _ := user.NewDisplayName(name)
	a := agent.Agent{ID: agent.NewID(), WorkspaceID: e.ws, Name: n, DisplayName: d, Model: agent.DefaultModel}
	if err := e.agents.Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	return a
}

// withDispatcher は本物の appagentrun.Dispatcher をつないだ Service と、Dispatcher の SSE の合図の記録を返す。
func (e pgEnv) withDispatcher() (*apptask.Service, *apptest.Recorder) {
	rec := &apptest.Recorder{}
	deps := e.deps
	deps.Agents = appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
		Repo: db.NewAgentRunRepository(e.tx.DB), Agents: e.agents, Projects: db.NewProjectRepository(e.tx.DB), Events: rec, Now: time.Now,
	})
	return apptask.NewService(deps), rec
}

// runsOf はタスク tk の run の行と、run ごとの依頼の件数を返す。
func (e pgEnv) runsOf(t *testing.T, tk task.ID) map[uuid.UUID]int64 {
	t.Helper()
	var ids []uuid.UUID
	if err := e.tx.DB.Table("agent_runs").Where("task_id = ?", uuid.UUID(tk)).Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	out := map[uuid.UUID]int64{}
	for _, id := range ids {
		var n int64
		if err := e.tx.DB.Table("agent_run_inputs").Where("run_id = ?", id).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		out[id] = n
	}
	return out
}

func agentBody(t *testing.T, a agent.Agent, rest string) task.Body {
	t.Helper()
	b, err := task.NewBody("<@agent:" + uuid.UUID(a.ID).String() + "> " + rest)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func onlyInputs(runs map[uuid.UUID]int64) int64 {
	for _, n := range runs {
		return n
	}
	return 0
}

// 作成の本文でエージェントをメンションすると run が 1 つ待機で立つ。本文の編集で、既にあるメンションを残したまま
// 別の文を足しても依頼は増えない。新しく足したメンションでは依頼が増える。ビューアの更新は 403 で run は立たない。
func TestService_TaskBodyMentionsAgent(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tasks, rec := e.withDispatcher()
	a := e.newAgent(t, "coder")
	title, _ := task.NewTitle("依頼")

	v, err := tasks.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title, Body: agentBody(t, a, "直して")})
	if err != nil {
		t.Fatal(err)
	}
	runs := e.runsOf(t, v.Task.ID)
	if len(runs) != 1 || onlyInputs(runs) != 1 {
		t.Fatalf("runs after create = %v, want 1 run with 1 input", runs)
	}
	var state string
	if err := e.tx.DB.Table("agent_runs").Select("state").Where("task_id = ?", uuid.UUID(v.Task.ID)).Scan(&state).Error; err != nil {
		t.Fatal(err)
	}
	if state != string(agentrun.StateQueued) {
		t.Errorf("state = %q, want queued", state)
	}
	if n := countRunEvents(rec); n != 1 {
		t.Errorf("AgentRunChanged = %d, want 1", n)
	}

	// 既にあるメンションを残して文を足す。
	if _, err := tasks.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Body: agentBody(t, a, "直して。急ぎで"), SetBody: true}); err != nil {
		t.Fatal(err)
	}
	if runs := e.runsOf(t, v.Task.ID); len(runs) != 1 || onlyInputs(runs) != 1 {
		t.Errorf("runs after editing text = %v, want 1 run with 1 input", runs)
	}

	// 新しくメンションを足す(別のエージェントと、同じエージェントを消してから戻す)。
	b := e.newAgent(t, "reviewer")
	both, err := task.NewBody("<@agent:" + uuid.UUID(a.ID).String() + "> と <@agent:" + uuid.UUID(b.ID).String() + "> で")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Body: both, SetBody: true}); err != nil {
		t.Fatal(err)
	}
	if runs := e.runsOf(t, v.Task.ID); len(runs) != 2 {
		t.Errorf("runs after adding another agent = %v, want 2", runs)
	}
	plain, _ := task.NewBody("メンションなし")
	if _, err := tasks.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Body: plain, SetBody: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Update(ctx, e.owner.ID, e.ws, v.Task.ID, apptask.Patch{Body: agentBody(t, a, "もう一度"), SetBody: true}); err != nil {
		t.Fatal(err)
	}
	var inputs int64
	if err := e.tx.DB.Table("agent_run_inputs").Joins("JOIN agent_runs ON agent_runs.id = agent_run_inputs.run_id").
		Where("agent_runs.task_id = ? AND agent_runs.agent_id = ?", uuid.UUID(v.Task.ID), uuid.UUID(a.ID)).Count(&inputs).Error; err != nil {
		t.Fatal(err)
	}
	if inputs != 2 {
		t.Errorf("inputs to coder = %d, want 2 (create and re-added mention)", inputs)
	}

	// ビューアは書けないので、メンションしても run は立たない。
	viewer := e.addViewer(t)
	other, err := tasks.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Update(ctx, viewer.ID, e.ws, other.Task.ID, apptask.Patch{Body: agentBody(t, a, "やって"), SetBody: true}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer update: err = %v, want ErrForbidden", err)
	}
	if runs := e.runsOf(t, other.Task.ID); len(runs) != 0 {
		t.Errorf("runs by viewer = %v, want none", runs)
	}
}

func countRunEvents(rec *apptest.Recorder) int {
	n := 0
	for _, ev := range rec.Events() {
		if _, ok := ev.(app.AgentRunChanged); ok {
			n++
		}
	}
	return n
}

// addViewer はワークスペースにビューアを足す。
func (e pgEnv) addViewer(t *testing.T) user.User {
	t.Helper()
	ctx := context.Background()
	viewer := savePGUser(t, db.NewUserRepository(e.tx.DB), "viewer", false)
	wsRepo := db.NewWorkspaceRepository(e.tx.DB)
	scope := access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)
	ws, err := wsRepo.Find(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: viewer.ID.Principal(), DisplayName: viewer.Profile.DisplayName, Role: access.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	return viewer
}

// countingDispatcher は Mentioned が呼ばれた回数を数える。
type countingDispatcher struct{ n int }

func (d *countingDispatcher) Mentioned(context.Context, access.ProjectScope, activity.Actor, task.Task, []mention.Mention, agentrun.Source, string, map[agent.ID]agentrun.Override) error {
	d.n++
	return nil
}

func (d *countingDispatcher) TaskDeleted(context.Context, task.Task) error { return nil }

// ルールの ApplyAutomation、エージェントの UpdateAsAgent・StartAsAgent、複製は、本文にエージェントのメンションが
// あっても Dispatcher を呼ばない。人の Update だけが呼ぶ。
func TestService_DispatchOnlyForHumanWrites(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	d := &countingDispatcher{}
	deps := e.deps
	deps.Agents = d
	tasks := apptask.NewService(deps)
	tk := e.create(t, "本文")
	a, ra := e.agentRun(t, tk)

	if _, err := tasks.UpdateAsAgent(ctx, ra, tk.ID, apptask.Patch{Body: agentBody(t, a, "エージェントが書く"), SetBody: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.tx.InTx(ctx, func(ctx context.Context) error {
		_, err := tasks.ApplyAutomation(ctx, e.ws, e.p.ID, activity.ByRule(uuid.New()), tk.ID, func(task.Task) (apptask.Patch, bool, error) {
			return apptask.Patch{Body: agentBody(t, a, "ルールが書く"), SetBody: true}, true, nil
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := tasks.StartAsAgent(ctx, ra, tk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Clone(ctx, e.owner.ID, e.ws, tk.ID); err != nil {
		t.Fatal(err)
	}
	if d.n != 0 {
		t.Fatalf("Mentioned calls by non-human writes = %d, want 0", d.n)
	}
	// 今の本文に無い相手を足す(既にあるメンションは Added に入らない)。
	human, _ := task.NewBody("<@agent:" + uuid.NewString() + "> 人が書く")
	if _, err := tasks.Update(ctx, e.owner.ID, e.ws, tk.ID, apptask.Patch{Body: human, SetBody: true}); err != nil {
		t.Fatal(err)
	}
	if d.n != 1 {
		t.Errorf("Mentioned calls by a human update = %d, want 1", d.n)
	}
}

// CanWrite は、タスクを編集できる人だけ true。非公開プロジェクトの参加者でない人(見えない)とビューアは false。
func TestService_CanWrite(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	outsider := savePGUser(t, db.NewUserRepository(e.tx.DB), "outsider", false)
	wsRepo := db.NewWorkspaceRepository(e.tx.DB)
	ws, err := wsRepo.Find(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin))
	if err != nil {
		t.Fatal(err)
	}
	if ws, err = ws.AddMember(workspace.Member{Principal: outsider.ID.Principal(), DisplayName: outsider.Profile.DisplayName, Role: access.RoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	viewer := e.addViewer(t)
	public := e.create(t, "公開")
	p := e.newProject(t, "PR", project.VisibilityPrivate)
	title, _ := task.NewTitle("非公開")
	v, err := e.tasks.Create(ctx, e.owner.ID, e.ws, p.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	private := v.Task

	for _, c := range []struct {
		name string
		who  user.ID
		id   task.ID
		want bool
	}{
		{"owner on the private task", e.owner.ID, private.ID, true},
		{"member on the public task", outsider.ID, public.ID, true},
		{"non-participant on the private task", outsider.ID, private.ID, false},
		{"viewer on the public task", viewer.ID, public.ID, false},
	} {
		got, err := e.tasks.CanWrite(ctx, c.who, e.ws, c.id)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: CanWrite = %v, want %v", c.name, got, c.want)
		}
	}
}

// タスクを消すと、確認待ちの run は task_unavailable で中止になる(返事が来ないので、残すと終わらない)。実行中の run は
// agent が終えるので変えない。消せなければ(子タスクがある)確認待ちのまま。
func TestDelete_EndsWaitingReplyRuns(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	tasks, rec := e.withDispatcher()
	runs := db.NewAgentRunRepository(e.tx.DB)
	tk := e.create(t, "タスク")
	// start は a の run を始め、waits なら確認待ちにする。
	start := func(a agent.Agent, waits bool) agentrun.ID {
		t.Helper()
		r := agentrun.New(tk, a, e.owner.ID, agentrun.DefaultTokenLimit(), agentrun.Override{})
		err := e.tx.InTx(ctx, func(ctx context.Context) error {
			if _, _, err := runs.CreateOrAppend(ctx, r, "直して", e.owner.ID, agentrun.SourceComment); err != nil {
				return err
			}
			cur, err := r.Start(time.Now())
			if err != nil {
				return err
			}
			if waits {
				wait := agentrun.ReplyWait{StepSeq: 1, ToolUseID: "tu1", CommentID: comment.NewID(), Since: time.Now()}
				if cur, err = cur.WaitForReply(wait); err != nil {
					return err
				}
			}
			return runs.Save(ctx, cur)
		})
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	find := func(id agentrun.ID) agentrun.Run {
		t.Helper()
		r, err := runs.Find(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	waiting := []agentrun.ID{start(e.newAgent(t, "a"), true), start(e.newAgent(t, "b"), true)}
	running := start(e.newAgent(t, "c"), false)

	title, _ := task.NewTitle("子")
	child, err := e.tasks.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title, Parent: tk.ID, HasParent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := tasks.Delete(ctx, e.owner.ID, e.ws, tk.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("delete with a child: err = %v, want ErrConflict", err)
	}
	if r := find(waiting[0]); !r.State.IsWaitingReply() {
		t.Errorf("state after the refused delete = %s, want waiting_reply", r.State)
	}
	if err := tasks.Delete(ctx, e.owner.ID, e.ws, child.Task.ID); err != nil {
		t.Fatal(err)
	}

	if err := tasks.Delete(ctx, e.owner.ID, e.ws, tk.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range waiting {
		if r := find(id); !r.State.IsCanceled() || r.EndReason != agentrun.ReasonTaskUnavailable || r.EndedAt.IsZero() {
			t.Errorf("run = %+v, want canceled by task_unavailable", r)
		}
	}
	if r := find(running); !r.State.IsRunning() {
		t.Errorf("running run = %+v, want unchanged", r)
	}
	if n := countRunEvents(rec); n != 2 {
		t.Errorf("AgentRunChanged = %d, want 2", n)
	}
}

// 同じ Issue を 2 本同時に取り込んでも、タスクは 1 つだけでき、もう 1 本は ErrConflict。
func TestImportIssue_Concurrent(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	ps, err := e.projects.ProjectScope(ctx, e.owner.ID, e.ws, e.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	w, err := project.NewWorkRepository(ps, 555, "your-org/api", 1, "API", "")
	if err != nil {
		t.Fatal(err)
	}
	works := db.NewWorkRepoRepository(e.tx.DB)
	if err := works.Create(ctx, ps, w); err != nil {
		t.Fatal(err)
	}
	deps := e.deps
	deps.WorkRepos, deps.Issues = works, &fakeIssues{Issues: []github.IssueObservation{openIssue(7, "取り込む", "本文")}}
	a, b := apptask.NewService(deps), apptask.NewService(deps)
	errA, errB := race(
		func() error { _, err := a.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, w.ID, 7); return err },
		func() error { _, err := b.ImportIssue(ctx, e.owner.ID, e.ws, e.p.ID, w.ID, 7); return err },
	)
	if (errA == nil) == (errB == nil) {
		t.Fatalf("errA = %v, errB = %v, want exactly one success", errA, errB)
	}
	if failed := cmp.Or(errA, errB); !errors.Is(failed, domain.ErrConflict) {
		t.Errorf("failed import err = %v, want ErrConflict", failed)
	}
	if got := e.all(t); len(got) != 1 || !got[0].HasIssue {
		t.Errorf("tasks = %+v, want one imported task", got)
	}
}
