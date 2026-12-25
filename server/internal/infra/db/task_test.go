package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

type taskFixture struct {
	projectFixture
	tasks     *db.TaskRepository
	labels    *db.LabelRepository
	statuses  *db.StatusRepository
	props     *db.PropertyRepository
	pub, priv project.Project
	st        status.Status
}

// newTaskFixture はワークスペース A に alice がオーナーの公開プロジェクト pub と非公開プロジェクト priv を作る。
func newTaskFixture(t *testing.T) taskFixture {
	t.Helper()
	f := taskFixture{projectFixture: newProjectFixture(t)}
	f.tasks = db.NewTaskRepository(f.gdb)
	f.labels = db.NewLabelRepository(f.gdb)
	f.statuses = db.NewStatusRepository(f.gdb)
	f.props = db.NewPropertyRepository(f.gdb)
	f.pub = newProject(t, f.a, "PUB", project.VisibilityPublic)
	f.priv = newProject(t, f.a, "PRIV", project.VisibilityPrivate)
	for _, p := range []project.Project{f.pub, f.priv} {
		if err := f.repo.Create(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	f.st = status.Status{ID: status.NewID(), WorkspaceID: f.pub.WorkspaceID}
	return f
}

func (f taskFixture) newTask(t *testing.T, p project.Project, number int, raw string) task.Task {
	t.Helper()
	n, _ := task.NewNumber(number)
	title, _ := task.NewTitle(raw)
	tk, err := task.Create(ownerScope(p, f.a), n, title, task.Body{}, f.st, task.Task{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (f taskFixture) save(t *testing.T, p project.Project, tk task.Task) {
	t.Helper()
	if err := f.tasks.Create(context.Background(), ownerScope(p, f.a), tk); err != nil {
		t.Fatal(err)
	}
}

func (f taskFixture) find(t *testing.T, p project.Project, id task.ID) task.Task {
	t.Helper()
	rec, err := f.tasks.Find(context.Background(), ownerScope(p, f.a), id)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Task
}

// 本体・ラベル・担当者・プロパティの値を保存して読み戻せる。プロパティの値は、プロジェクトで使っていない定義の
// ものも読み書きする。ラベルと担当者は差分で置き換わる。同じ番号は ErrConflict、別のプロジェクトのスコープでは読めない。
func TestTaskRepository_SaveAndFind(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	ps := ownerScope(f.pub, f.a)
	l1, l2 := newLabel(t, f.labels, f.a, "l1"), newLabel(t, f.labels, f.a, "l2")
	def := createShared(t, f.props, f.a, "メモ", property.TypeText) // pub では選択していない
	v, err := def.ParseValue(json.RawMessage(`"覚え書き"`), nil, property.Value{}, false)
	if err != nil {
		t.Fatal(err)
	}
	due, _ := calendar.ParseDate("2026-12-24")
	period, _ := calendar.NewPeriod(calendar.Date{}, false, due, true)
	alice := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(f.alice.ID)}
	allExist := func(task.Assignee) bool { return true }
	noTeams := func(user.ID) []team.ID { return nil }

	tk := f.newTask(t, f.pub, 1, "最初")
	if tk, err = tk.SetLabels(ps, []label.Label{l1}); err != nil {
		t.Fatal(err)
	}
	if tk, err = tk.SetAssignees(ps, []task.Assignee{alice}, allExist, f.pub, noTeams); err != nil {
		t.Fatal(err)
	}
	if tk, err = tk.SetProperty(ps, def, v, true); err != nil {
		t.Fatal(err)
	}
	if tk, err = tk.Reschedule(ps, period); err != nil {
		t.Fatal(err)
	}
	f.save(t, f.pub, tk)

	got := f.find(t, f.pub, tk.ID)
	if len(task.Diff(tk, got)) != 0 || got.Number.Int() != 1 || got.CreatedBy != f.alice.ID.Principal() {
		t.Errorf("round trip: %+v vs %+v (diff %+v)", tk, got, task.Diff(tk, got))
	}

	if tk, err = tk.SetLabels(ps, []label.Label{l2}); err != nil {
		t.Fatal(err)
	}
	if tk, err = tk.SetAssignees(ps, nil, allExist, f.pub, noTeams); err != nil {
		t.Fatal(err)
	}
	if tk, err = tk.SetProperty(ps, def, property.Value{}, false); err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Save(ctx, ps, tk); err != nil {
		t.Fatal(err)
	}
	got = f.find(t, f.pub, tk.ID)
	if !slices.Equal(got.Labels, []label.ID{l2.ID}) || len(got.Assignees) != 0 || len(got.Properties) != 0 {
		t.Errorf("after save: %+v", got)
	}

	if err := f.tasks.Create(ctx, ps, f.newTask(t, f.pub, 1, "同じ番号")); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("same number: got %v, want ErrConflict", err)
	}
	if _, err := f.tasks.Find(ctx, ownerScope(f.priv, f.a), tk.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("find from another project: got %v, want ErrNotFound", err)
	}
	if _, _, err := f.tasks.LockPair(ctx, ownerScope(f.priv, f.a), tk.ID, tk.ID); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("lock pair from another project: got %v, want ErrValidation", err)
	}
}

// 参加者でない人のスコープでは、非公開プロジェクトのタスクは無いタスクと同じ ErrNotFound になる。
func TestTaskRepository_LocateHidesPrivate(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	pubTask, privTask := f.newTask(t, f.pub, 1, "公開"), f.newTask(t, f.priv, 1, "非公開")
	f.save(t, f.pub, pubTask)
	f.save(t, f.priv, privTask)
	outsider := access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleAdmin)

	if pid, err := f.tasks.Locate(ctx, outsider, pubTask.ID); err != nil || pid != f.pub.ID {
		t.Errorf("public task: %v, %v", pid, err)
	}
	if _, err := f.tasks.Locate(ctx, outsider, privTask.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("private task for a non-participant: got %v, want ErrNotFound", err)
	}
	if pid, err := f.tasks.Locate(ctx, f.a, privTask.ID); err != nil || pid != f.priv.ID {
		t.Errorf("private task for the owner: %v, %v", pid, err)
	}
}

// CurrentProject は可視性で絞らず、ワークスペースとタスクの ID でタスクの今のプロジェクトを返す。別のワークスペース・
// 無いタスクは ErrNotFound。
func TestTaskRepository_CurrentProject(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	privTask := f.newTask(t, f.priv, 1, "非公開")
	f.save(t, f.priv, privTask)

	if pid, err := f.tasks.CurrentProject(ctx, workspace.ID(f.a.WorkspaceID()), privTask.ID); err != nil || pid != f.priv.ID {
		t.Errorf("private task: %v, %v", pid, err)
	}
	if _, err := f.tasks.CurrentProject(ctx, workspace.ID(f.b.WorkspaceID()), privTask.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another workspace: got %v, want ErrNotFound", err)
	}
	if _, err := f.tasks.CurrentProject(ctx, workspace.ID(f.a.WorkspaceID()), task.NewID()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing task: got %v, want ErrNotFound", err)
	}
}

// 担当のタスクは、スコープの行為者が見られるプロジェクトのものだけを、プロジェクトの作成順、その中は番号順に返す。
// 参加者でない人には、担当でも非公開プロジェクトのタスクは返さない。別のワークスペースのタスクは返さない。
func TestTaskRepository_ListAssignedToHidesInvisible(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	outsider := access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleMember)
	me := task.Assignee{Kind: task.AssigneeUser, ID: outsider.Principal().ID}
	myTeam := team.NewID()
	assigned := func(p project.Project, number int, raw string, as ...task.Assignee) task.Task {
		tk := f.newTask(t, p, number, raw)
		tk.Assignees = as
		f.save(t, p, tk)
		return tk
	}
	privTask := assigned(f.priv, 1, "非公開", me)
	pubTeam := assigned(f.pub, 2, "チーム", task.Assignee{Kind: task.AssigneeTeam, ID: uuid.UUID(myTeam)})
	pubMine := assigned(f.pub, 1, "本人", me, task.Assignee{Kind: task.AssigneeTeam, ID: uuid.UUID(myTeam)})
	assigned(f.pub, 3, "他人", task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(f.alice.ID)})
	assigned(f.pub, 4, "別のチーム", task.Assignee{Kind: task.AssigneeTeam, ID: uuid.New()})

	pubB := newProject(t, f.b, "PUB", project.VisibilityPublic)
	if err := f.repo.Create(ctx, pubB); err != nil {
		t.Fatal(err)
	}
	n, _ := task.NewNumber(1)
	title, _ := task.NewTitle("B")
	inB, err := task.Create(ownerScope(pubB, f.b), n, title, task.Body{}, status.Status{ID: status.NewID(), WorkspaceID: pubB.WorkspaceID}, task.Task{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	inB.Assignees = []task.Assignee{me}
	if err := f.tasks.Create(ctx, ownerScope(pubB, f.b), inB); err != nil {
		t.Fatal(err)
	}

	ids := func(recs []apptask.SummaryRecord) []task.ID {
		out := []task.ID{}
		for _, r := range recs {
			out = append(out, r.Task.ID)
		}
		return out
	}
	got, _, err := f.tasks.ListAssignedTo(ctx, outsider, outsider.Principal(), []team.ID{myTeam}, task.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []task.ID{pubMine.ID, pubTeam.ID}; !slices.Equal(ids(got), want) {
		t.Errorf("non-participant = %v, want %v", ids(got), want)
	}
	if len(got) == 2 && len(got[0].Task.Assignees) != 2 {
		t.Errorf("assignees of %s = %+v", got[0].Task.Title.String(), got[0].Task.Assignees)
	}
	// 同じ担当者でも、非公開プロジェクトを見られるスコープ(オーナー)なら返す。
	got, _, err = f.tasks.ListAssignedTo(ctx, f.a, outsider.Principal(), nil, task.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []task.ID{pubMine.ID, privTask.ID}; !slices.Equal(ids(got), want) {
		t.Errorf("owner's scope = %v, want %v", ids(got), want)
	}
}

// アーカイブ済みプロジェクトのタスクは、担当でもマイタスクに返さない。
func TestTaskRepository_ListAssignedToHidesArchived(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	me := task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(f.alice.ID)}
	for _, p := range []project.Project{f.pub, f.priv} {
		tk := f.newTask(t, p, 1, p.Key.String())
		tk.Assignees = []task.Assignee{me}
		f.save(t, p, tk)
	}
	ps := ownerScope(f.priv, f.a)
	err := db.Tx{DB: f.gdb}.InTx(ctx, func(ctx context.Context) error {
		cur, err := f.repo.FindForUpdate(ctx, ps)
		if err != nil {
			return err
		}
		if cur, err = cur.Archive(ps, time.Now()); err != nil {
			return err
		}
		return f.repo.Save(ctx, ps, cur)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := f.tasks.ListAssignedTo(ctx, f.a, principal.Principal{ID: uuid.UUID(f.alice.ID)}, nil, task.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Task.Title.String() != "PUB" {
		t.Errorf("assigned = %+v, want only the PUB task", got)
	}
}

// 見られるタスクの一覧は、スコープの行為者が見られるプロジェクトのものだけを、プロジェクトの作成順、その中は番号順に
// 返す。参加者でない人には非公開プロジェクトのタスクを返さない。別のワークスペースのタスクは返さない。
func TestTaskRepository_ListVisibleHidesInvisible(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	outsider := access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleMember)
	privTask := f.newTask(t, f.priv, 1, "非公開")
	pub2, pub1 := f.newTask(t, f.pub, 2, "公開 2"), f.newTask(t, f.pub, 1, "公開 1")
	for _, x := range []struct {
		p  project.Project
		tk task.Task
	}{{f.priv, privTask}, {f.pub, pub2}, {f.pub, pub1}} {
		f.save(t, x.p, x.tk)
	}
	pubB := newProject(t, f.b, "PUB", project.VisibilityPublic)
	if err := f.repo.Create(ctx, pubB); err != nil {
		t.Fatal(err)
	}
	n, _ := task.NewNumber(1)
	title, _ := task.NewTitle("B")
	inB, err := task.Create(ownerScope(pubB, f.b), n, title, task.Body{}, status.Status{ID: status.NewID(), WorkspaceID: pubB.WorkspaceID}, task.Task{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Create(ctx, ownerScope(pubB, f.b), inB); err != nil {
		t.Fatal(err)
	}

	ids := func(recs []apptask.SummaryRecord) []task.ID {
		out := []task.ID{}
		for _, r := range recs {
			out = append(out, r.Task.ID)
		}
		return out
	}
	got, _, err := f.tasks.ListVisible(ctx, outsider, task.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []task.ID{pub1.ID, pub2.ID}; !slices.Equal(ids(got), want) {
		t.Errorf("non-participant = %v, want %v", ids(got), want)
	}
	got, _, err = f.tasks.ListVisible(ctx, f.a, task.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []task.ID{pub1.ID, pub2.ID, privTask.ID}; !slices.Equal(ids(got), want) {
		t.Errorf("owner's scope = %v, want %v", ids(got), want)
	}
}

// キーで引くと、スコープのワークスペースのそのプロジェクトのその番号のタスクを返す。参加者でない人のスコープでは、
// 非公開プロジェクトのタスクは無いキーと同じ ErrNotFound になる。
func TestTaskRepository_FindByKeyHidesPrivate(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	pubTask, privTask := f.newTask(t, f.pub, 1, "公開"), f.newTask(t, f.priv, 1, "非公開")
	f.save(t, f.pub, pubTask)
	f.save(t, f.priv, privTask)
	pubB := newProject(t, f.b, "PUB", project.VisibilityPublic)
	if err := f.repo.Create(ctx, pubB); err != nil {
		t.Fatal(err)
	}
	n, _ := task.NewNumber(2)
	title, _ := task.NewTitle("B")
	inB, err := task.Create(ownerScope(pubB, f.b), n, title, task.Body{}, status.Status{ID: status.NewID(), WorkspaceID: pubB.WorkspaceID}, task.Task{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Create(ctx, ownerScope(pubB, f.b), inB); err != nil {
		t.Fatal(err)
	}
	outsider := access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleAdmin)
	key := func(raw string) task.Key {
		k, err := task.ParseKey(raw)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}

	if got, err := f.tasks.FindByKey(ctx, outsider, key("PUB-1")); err != nil || got.ID != pubTask.ID {
		t.Errorf("PUB-1: %v, %v", got.ID, err)
	}
	if got, err := f.tasks.FindByKey(ctx, f.a, key("PRIV-1")); err != nil || got.ID != privTask.ID {
		t.Errorf("PRIV-1 for the owner: %v, %v", got.ID, err)
	}
	for _, raw := range []string{"PRIV-1", "PUB-2", "PUB-9", "NOPE-1"} {
		if _, err := f.tasks.FindByKey(ctx, outsider, key(raw)); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s for a non-participant: got %v, want ErrNotFound", raw, err)
		}
	}
}

// 履歴は古い順に、行為者ごと読み戻せる。相手のタスクが見えない行は返さない。
func TestTaskRepository_ListActivitiesHidesInvisibleRelated(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	tk, other, hidden := f.newTask(t, f.pub, 1, "本人"), f.newTask(t, f.pub, 2, "公開の相手"), f.newTask(t, f.priv, 1, "非公開の相手")
	f.save(t, f.pub, tk)
	f.save(t, f.pub, other)
	f.save(t, f.priv, hidden)
	agent := principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}
	byAgent, err := activity.ByAgent(agent, f.alice.ID.Principal())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	entries := []activity.Entry{
		{ID: activity.NewID(), TaskID: uuid.UUID(tk.ID), Kind: activity.EntryCreated, Actor: activity.ByPrincipal(f.alice.ID.Principal()), Changes: []activity.Change{}, At: at},
		{ID: activity.NewID(), TaskID: uuid.UUID(tk.ID), Kind: activity.EntryRelationAdded, Actor: activity.ByRule(uuid.New()), Changes: []activity.Change{}, RelatedTaskID: uuid.UUID(hidden.ID), At: at.Add(time.Minute)},
		{
			ID: activity.NewID(), TaskID: uuid.UUID(tk.ID), Kind: activity.EntryUpdated, Actor: byAgent, RelatedTaskID: uuid.UUID(other.ID), At: at.Add(2 * time.Minute),
			Changes: []activity.Change{{Field: activity.FieldDueDate, From: json.RawMessage(`null`), To: json.RawMessage(`"2026-12-24"`)}},
		},
	}
	// 別のタスクの行は、相手が見えても tk の履歴に混ざらない。
	ofOther := activity.Entry{ID: activity.NewID(), TaskID: uuid.UUID(other.ID), Kind: activity.EntryRelationAdded, Actor: activity.ByPrincipal(f.alice.ID.Principal()), Changes: []activity.Change{}, RelatedTaskID: uuid.UUID(tk.ID), At: at}
	for _, e := range append(slices.Clone(entries), ofOther) {
		if err := f.tasks.AppendActivity(ctx, f.pub.WorkspaceID, e); err != nil {
			t.Fatal(err)
		}
	}

	all, _, err := f.tasks.ListActivities(ctx, ownerScope(f.pub, f.a), tk.ID, activity.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[1].Actor.RuleID != entries[1].Actor.RuleID || all[2].Actor != byAgent ||
		string(all[2].Changes[0].From) != "null" || string(all[2].Changes[0].To) != `"2026-12-24"` || !all[2].At.Equal(entries[2].At) {
		t.Fatalf("owner's activities = %+v", all)
	}

	outsider := access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleMember)
	got, _, err := f.tasks.ListActivities(ctx, access.GrantProject(outsider, uuid.UUID(f.pub.ID), access.ProjectRoleParticipant), tk.ID, activity.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != entries[0].ID || got[1].ID != entries[2].ID {
		t.Errorf("non-participant's activities = %+v", got)
	}
}

// ラベルを消すと付いていたタスクから外れ、マイルストーンを消すとそのタスクのマイルストーンが外れる。
// ステータスはタスクが使っていれば InUse が true。
func TestTaskRepository_CatalogDeletionDetachesTasks(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	ps := ownerScope(f.pub, f.a)
	l := newLabel(t, f.labels, f.a, "bug")
	m := saveMilestone(t, f.projectFixture, ps, "M1", "")
	tk := f.newTask(t, f.pub, 1, "対象")
	tk, err := tk.SetLabels(ps, []label.Label{l})
	if err != nil {
		t.Fatal(err)
	}
	if tk, err = tk.SetMilestone(ps, m, true); err != nil {
		t.Fatal(err)
	}
	f.save(t, f.pub, tk)

	if used, err := f.statuses.InUse(ctx, f.a, f.st.ID); err != nil || !used {
		t.Errorf("InUse of the task's status: %v, %v", used, err)
	}
	if used, err := f.statuses.InUse(ctx, f.a, status.NewID()); err != nil || used {
		t.Errorf("InUse of an unused status: %v, %v", used, err)
	}
	if used, err := f.statuses.InUse(ctx, f.b, f.st.ID); err != nil || used {
		t.Errorf("InUse from another workspace: %v, %v", used, err)
	}

	if err := f.labels.Delete(ctx, f.a, l.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.DeleteMilestone(ctx, ps, m.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.find(t, f.pub, tk.ID); len(got.Labels) != 0 || got.HasMilestone {
		t.Errorf("after deletion: %+v", got)
	}
}

// プロパティの値の列には jsonb_path_ops の GIN インデックスがある。
func TestTaskRepository_PropertiesIndex(t *testing.T) {
	f := newTaskFixture(t)
	var def string
	if err := f.gdb.Raw("SELECT indexdef FROM pg_indexes WHERE indexname = 'idx_tasks_properties'").Scan(&def).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def, "USING gin") || !strings.Contains(def, "jsonb_path_ops") {
		t.Errorf("index = %q", def)
	}
}

// 関連は同じ組・同じ種類を二重に保存できない(ErrConflict)。一覧は From・To のどちらの側からも引け、参加者でない人の
// スコープでは相手が非公開プロジェクトのタスクの関連を返さない。LockForRelation の相手が見えない・別のワークスペースの
// タスク・無いタスクなら、区別せず ErrValidation。関連は id のタスクの側からしか消せず、タスクを消すと関連も消える。
func TestTaskRepository_Relations(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	tk, other, hidden := f.newTask(t, f.pub, 1, "本人"), f.newTask(t, f.pub, 2, "公開の相手"), f.newTask(t, f.priv, 1, "非公開の相手")
	for _, x := range []struct {
		p  project.Project
		tk task.Task
	}{{f.pub, tk}, {f.pub, other}, {f.priv, hidden}} {
		f.save(t, x.p, x.tk)
	}
	ps := ownerScope(f.pub, f.a)
	toOther, err := task.Relate(ps, tk, other, task.RelationBlocks)
	if err != nil {
		t.Fatal(err)
	}
	toHidden, err := task.Relate(ps, tk, hidden, task.RelationRelated)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []task.Relation{toOther, toHidden} {
		if err := f.tasks.CreateRelation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	again := toOther
	again.ID = task.NewRelationID()
	if err := f.tasks.CreateRelation(ctx, again); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("same pair and kind: err = %v, want ErrConflict", err)
	}

	relIDs := func(ps access.ProjectScope, id task.ID) []task.RelationID {
		t.Helper()
		rels, err := f.tasks.ListRelations(ctx, ps, id)
		if err != nil {
			t.Fatal(err)
		}
		out := []task.RelationID{}
		for _, r := range rels {
			out = append(out, r.ID)
		}
		return out
	}
	if got := relIDs(ps, tk.ID); !slices.Equal(got, []task.RelationID{toOther.ID, toHidden.ID}) {
		t.Errorf("owner's relations = %v", got)
	}
	if got := relIDs(ps, other.ID); !slices.Equal(got, []task.RelationID{toOther.ID}) {
		t.Errorf("relations of the counterpart = %v", got)
	}
	outsider := access.GrantProject(access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleAdmin), uuid.UUID(f.pub.ID), access.ProjectRoleOwner)
	if got := relIDs(outsider, tk.ID); !slices.Equal(got, []task.RelationID{toOther.ID}) {
		t.Errorf("non-participant's relations = %v", got)
	}

	if a, b, err := f.tasks.LockForRelation(ctx, outsider, tk.ID, other.ID); err != nil || a.ID != tk.ID || b.ID != other.ID {
		t.Errorf("lock visible pair: %v, %v, %v", a.ID, b.ID, err)
	}
	if _, b, err := f.tasks.LockForRelation(ctx, ps, tk.ID, hidden.ID); err != nil || b.ID != hidden.ID {
		t.Errorf("lock a private task for the owner: %v, %v", b.ID, err)
	}
	pubB := newProject(t, f.b, "PUB", project.VisibilityPublic)
	if err := f.repo.Create(ctx, pubB); err != nil {
		t.Fatal(err)
	}
	n, _ := task.NewNumber(1)
	title, _ := task.NewTitle("B")
	inB, err := task.Create(ownerScope(pubB, f.b), n, title, task.Body{}, status.Status{ID: status.NewID(), WorkspaceID: pubB.WorkspaceID}, task.Task{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Create(ctx, ownerScope(pubB, f.b), inB); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]task.ID{"hidden": hidden.ID, "other workspace": inB.ID, "unknown": task.NewID()} {
		if _, _, err := f.tasks.LockForRelation(ctx, outsider, tk.ID, to); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown task") {
			t.Errorf("lock %s: err = %v, want ErrValidation unknown task", name, err)
		}
	}
	if _, _, err := f.tasks.LockForRelation(ctx, ps, hidden.ID, tk.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("lock a from-task of another project: err = %v, want ErrNotFound", err)
	}

	if err := f.tasks.DeleteRelation(ctx, ps, other.ID, toHidden.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete another task's relation: err = %v, want ErrNotFound", err)
	}
	if err := f.tasks.DeleteRelation(ctx, ps, other.ID, toOther.ID); err != nil {
		t.Fatal(err)
	}
	if got := relIDs(ps, tk.ID); !slices.Equal(got, []task.RelationID{toHidden.ID}) {
		t.Errorf("relations after delete = %v", got)
	}
	if err := f.tasks.Delete(ctx, ownerScope(f.priv, f.a), hidden.ID); err != nil {
		t.Fatal(err)
	}
	if got := relIDs(ps, tk.ID); len(got) != 0 {
		t.Errorf("relations after deleting the counterpart = %v", got)
	}
	var n2 int64
	if err := f.gdb.Table("task_relations").Count(&n2).Error; err != nil || n2 != 0 {
		t.Errorf("task_relations rows = %d, %v", n2, err)
	}
}

// 移したタスクは移し先のスコープで読め、移し元のスコープでは ErrNotFound。移し元のタスクでなければ ErrNotFound、移し先に
// 同じ番号があれば ErrConflict。同じ旧 ID を 2 度足すと ErrConflict。
func TestTaskRepository_MoveAndAlias(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	tk := f.newTask(t, f.pub, 1, "移す")
	f.save(t, f.pub, tk)
	f.save(t, f.priv, f.newTask(t, f.priv, 1, "先にある"))
	from, to := ownerScope(f.pub, f.a), ownerScope(f.priv, f.a)

	taken, err := tk.MoveTo(from, to, tk.Number) // PRIV-1 は使われている
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Move(ctx, from, to, taken); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("move to a used number: err = %v, want ErrConflict", err)
	}
	n2, _ := task.NewNumber(2)
	moved, err := tk.MoveTo(from, to, n2)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Move(ctx, to, to, moved); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("move from the wrong project: err = %v, want ErrNotFound", err)
	}
	if err := f.tasks.Move(ctx, from, to, moved); err != nil {
		t.Fatal(err)
	}
	if got := f.find(t, f.priv, tk.ID); got.Number != n2 {
		t.Errorf("number = %d", got.Number.Int())
	}
	if _, err := f.tasks.Find(ctx, from, tk.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("find in the old project: err = %v, want ErrNotFound", err)
	}

	if err := f.tasks.AddAlias(ctx, tk.WorkspaceID, f.pub.ID, tk.Number, tk.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.AddAlias(ctx, tk.WorkspaceID, f.pub.ID, tk.Number, tk.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate alias: err = %v, want ErrConflict", err)
	}
}

// タスクを消すと、そのタスクのコメントも消える。ほかのタスクのコメントは残る。
func TestTaskRepository_DeleteRemovesComments(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	comments := db.NewCommentRepository(f.gdb)
	gone, kept := f.newTask(t, f.pub, 1, "消す"), f.newTask(t, f.pub, 2, "残す")
	f.save(t, f.pub, gone)
	f.save(t, f.pub, kept)
	c := f.newComment(t, comments, f.pub, gone, "消える")
	f.newComment(t, comments, f.pub, kept, "残る")
	ps := ownerScope(f.pub, f.a)

	if err := f.tasks.Delete(ctx, ps, gone.ID); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := f.gdb.Table("comments").Where("id = ?", uuid.UUID(c.ID)).Count(&n).Error; err != nil || n != 0 {
		t.Errorf("comment of the deleted task remains: %d, %v", n, err)
	}
	if list, err := comments.ListByTask(ctx, ps, kept.ID); err != nil || len(list) != 1 {
		t.Errorf("comment of another task: %+v, %v", list, err)
	}
}

// タスクを消すと、そのタスクとプルリクエストの紐づけと手で外した印も消える。ほかのタスクの紐づけは残る。
func TestTaskRepo_DeleteRemovesPullRequestLinks(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	gone, kept := f.newTask(t, f.pub, 1, "消す"), f.newTask(t, f.pub, 2, "残す")
	f.save(t, f.pub, gone)
	f.save(t, f.pub, kept)
	pr1 := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")
	pr2 := f.savePR(t, f.a, 10, 2, github.PRStateOpen, false, "sha2")
	f.link(t, gone, pr1)
	f.link(t, kept, pr1)
	f.link(t, gone, pr2)
	ps := ownerScope(f.pub, f.a)
	if ok, err := f.gh.Unlink(ctx, ps, gone.ID, pr2.ID); err != nil || !ok {
		t.Fatalf("unlink = %v, %v", ok, err)
	}

	if err := f.tasks.Delete(ctx, ps, gone.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"task_pull_requests", "task_pull_request_unlinks"} {
		var n int64
		if err := f.gdb.Table(table).Where("task_id = ?", uuid.UUID(gone.ID)).Count(&n).Error; err != nil || n != 0 {
			t.Errorf("%s of the deleted task remain: %d, %v", table, n, err)
		}
	}
	if got, err := f.gh.LinkedTaskIDs(ctx, pr1.ID); err != nil || len(got) != 1 || got[0].Task != kept.ID {
		t.Errorf("linked = %+v, %v", got, err)
	}
}

// タスクを消すと、紐づいていたプルリクエストのうちコメントのあるものに、消した時刻の書き直しの依頼を積む(あれば
// attempts を 0 に戻す)。コメントの無いプルリクエストには積まない。
func TestTaskRepo_DeleteRequestsPullRequestComments(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	gone := f.newTask(t, f.pub, 1, "消す")
	f.save(t, f.pub, gone)
	commented := f.savePR(t, f.a, 10, 1, github.PRStateOpen, false, "sha1")
	again := f.savePR(t, f.a, 10, 2, github.PRStateOpen, false, "sha2")
	silent := f.savePR(t, f.a, 10, 3, github.PRStateOpen, false, "sha3")
	for _, p := range []github.PullRequest{commented, again, silent} {
		f.link(t, gone, p)
	}
	for _, p := range []github.PullRequest{commented, again} {
		if err := f.gh.SavePullRequestComment(ctx, p.ID, 55); err != nil {
			t.Fatal(err)
		}
	}
	// again には、失敗して先の時刻に延ばされた依頼がある。
	future := time.Now().Add(time.Hour)
	if err := f.gh.RequestComment(ctx, f.pub.WorkspaceID, again.ID, future); err != nil {
		t.Fatal(err)
	}
	reqs, err := f.gh.ReadyCommentRequests(ctx, future, 10)
	if err != nil || len(reqs) != 1 {
		t.Fatalf("requests = %+v, %v", reqs, err)
	}
	if err := f.gh.RetryCommentRequest(ctx, reqs[0], 3, future); err != nil {
		t.Fatal(err)
	}

	if err := f.tasks.Delete(ctx, ownerScope(f.pub, f.a), gone.ID); err != nil {
		t.Fatal(err)
	}
	got, err := f.gh.ReadyCommentRequests(ctx, time.Now(), 10)
	if err != nil {
		t.Fatal(err)
	}
	want := map[github.PullRequestID]bool{commented.ID: true, again.ID: true}
	if len(got) != 2 {
		t.Fatalf("requests = %+v, want #1 and #2 now", got)
	}
	for _, r := range got {
		if !want[r.PullRequest] || r.Attempts != 0 || r.Workspace != f.pub.WorkspaceID {
			t.Errorf("request = %+v", r)
		}
	}
}

// プルリクエストの紐づけ・外しの履歴は、プルリクエストの参照ごと読み戻せる。ほかの行の参照はゼロ値。
func TestTaskRepository_PullRequestActivity(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	tk := f.newTask(t, f.pub, 1, "本人")
	f.save(t, f.pub, tk)
	at := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	ref := activity.PullRequestRef{Repository: "acct/x", Number: 42, URL: "https://github.example/acct/x/pull/42"}
	entries := []activity.Entry{
		{ID: activity.NewID(), TaskID: uuid.UUID(tk.ID), Kind: activity.EntryCreated, Actor: activity.ByPrincipal(f.alice.ID.Principal()), Changes: []activity.Change{}, At: at},
		{ID: activity.NewID(), TaskID: uuid.UUID(tk.ID), Kind: activity.EntryPullRequestLinked, Actor: activity.ByGitHub(), Changes: []activity.Change{}, PullRequest: ref, At: at.Add(time.Minute)},
		{ID: activity.NewID(), TaskID: uuid.UUID(tk.ID), Kind: activity.EntryPullRequestUnlinked, Actor: activity.ByPrincipal(f.alice.ID.Principal()), Changes: []activity.Change{}, PullRequest: ref, At: at.Add(2 * time.Minute)},
	}
	for _, e := range entries {
		if err := f.tasks.AppendActivity(ctx, f.pub.WorkspaceID, e); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := f.tasks.ListActivities(ctx, ownerScope(f.pub, f.a), tk.ID, activity.Cursor{}, task.PageSize{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].PullRequest != (activity.PullRequestRef{}) || got[1].PullRequest != ref || got[2].PullRequest != ref ||
		!got[1].Kind.IsPullRequestLinked() || !got[2].Kind.IsPullRequestUnlinked() || !got[1].Actor.Kind.IsGitHub() {
		t.Fatalf("activities = %+v", got)
	}
}

// FindIDByNumber はスコープのプロジェクトの番号でタスクを引く。別のプロジェクトの番号は ErrNotFound。
func TestTaskRepository_FindIDByNumber(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	tk, hidden := f.newTask(t, f.pub, 3, "公開"), f.newTask(t, f.priv, 4, "非公開")
	f.save(t, f.pub, tk)
	f.save(t, f.priv, hidden)
	ps := ownerScope(f.pub, f.a)
	n3, _ := task.NewNumber(3)
	n4, _ := task.NewNumber(4)
	if id, err := f.tasks.FindIDByNumber(ctx, ps, n3); err != nil || id != tk.ID {
		t.Errorf("number 3 = %v, %v", id, err)
	}
	if _, err := f.tasks.FindIDByNumber(ctx, ps, n4); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("number 4 err = %v, want ErrNotFound", err)
	}
}

// importedTask は Issue から取り込んだタスクを作る。
func (f taskFixture) importedTask(t *testing.T, p project.Project, ps access.ProjectScope, number int, repoID int64, issueNumber int) task.Task {
	t.Helper()
	n, _ := task.NewNumber(number)
	title, _ := task.NewTitle("取り込み")
	src, err := task.NewIssueSource(repoID, "your-org/web", issueNumber, "https://github.com/your-org/web/issues/1")
	if err != nil {
		t.Fatal(err)
	}
	tk, err := task.Import(ps, n, title, task.Body{}, f.st, src)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// 取り込み元の Issue は保存して読み戻せ、同じワークスペースの同じ Issue の 2 件目は ErrConflict(issue already imported)。
// 別のワークスペースなら作れ、取り込んだタスクを消すと同じ Issue をまた取り込める。番号の重複は今まで通りの文言。
func TestTaskRepository_ImportedIssue(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	ps := ownerScope(f.pub, f.a)
	first := f.importedTask(t, f.pub, ps, 1, 100, 7)
	f.save(t, f.pub, first)
	got := f.find(t, f.pub, first.ID)
	if !got.HasIssue || got.Issue != first.Issue {
		t.Errorf("issue = %+v (has %v), want %+v", got.Issue, got.HasIssue, first.Issue)
	}
	plain := f.newTask(t, f.pub, 2, "普通")
	f.save(t, f.pub, plain)
	if f.find(t, f.pub, plain.ID).HasIssue {
		t.Error("a plain task must not have an issue")
	}

	dup := f.importedTask(t, f.pub, ps, 3, 100, 7)
	err := f.tasks.Create(ctx, ps, dup)
	if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "issue already imported") {
		t.Errorf("same issue twice: got %v, want ErrConflict(issue already imported)", err)
	}
	// 同じプロジェクトでなくても、同じワークスペースなら重複。
	privDup := f.importedTask(t, f.priv, ownerScope(f.priv, f.a), 1, 100, 7)
	if err := f.tasks.Create(ctx, ownerScope(f.priv, f.a), privDup); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "issue already imported") {
		t.Errorf("same issue in another project: got %v", err)
	}
	// 別の番号の Issue は作れる。
	f.save(t, f.pub, f.importedTask(t, f.pub, ps, 4, 100, 8))
	// 番号の重複は今まで通り。
	numDup := f.importedTask(t, f.pub, ps, 1, 100, 9)
	if err := f.tasks.Create(ctx, ps, numDup); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "task number already used") {
		t.Errorf("same number: got %v", err)
	}

	pubB := newProject(t, f.b, "PUB", project.VisibilityPublic)
	if err := f.repo.Create(ctx, pubB); err != nil {
		t.Fatal(err)
	}
	psB := ownerScope(pubB, f.b)
	n, _ := task.NewNumber(1)
	title, _ := task.NewTitle("B")
	src, _ := task.NewIssueSource(100, "your-org/web", 7, "https://github.com/your-org/web/issues/7")
	inB, err := task.Import(psB, n, title, task.Body{}, status.Status{ID: status.NewID(), WorkspaceID: pubB.WorkspaceID}, src)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Create(ctx, psB, inB); err != nil {
		t.Errorf("same issue in another workspace: %v", err)
	}

	if err := f.tasks.Delete(ctx, ps, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Create(ctx, ps, dup); err != nil {
		t.Errorf("re-import after delete: %v", err)
	}
}

// Save と Move は取り込み元の Issue を書き換えない。
func TestTaskRepository_SaveMoveKeepIssue(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	ps := ownerScope(f.pub, f.a)
	tk := f.importedTask(t, f.pub, ps, 1, 100, 7)
	f.save(t, f.pub, tk)
	renamed := tk
	renamed.Title, _ = task.NewTitle("変えた")
	renamed.Issue, renamed.HasIssue = task.IssueSource{}, false
	if err := f.tasks.Save(ctx, ps, renamed); err != nil {
		t.Fatal(err)
	}
	if got := f.find(t, f.pub, tk.ID); !got.HasIssue || got.Issue != tk.Issue || got.Title != renamed.Title {
		t.Errorf("after Save: %+v", got)
	}
	pps := ownerScope(f.priv, f.a)
	moved := renamed
	moved.ProjectID = f.priv.ID
	moved.Number, _ = task.NewNumber(5)
	if err := f.tasks.Move(ctx, ps, pps, moved); err != nil {
		t.Fatal(err)
	}
	if got := f.find(t, f.priv, tk.ID); !got.HasIssue || got.Issue != tk.Issue {
		t.Errorf("after Move: %+v", got)
	}
}

// ImportedIssues はそのリポジトリから取り込んだタスクを、見えないプロジェクトのものはキーを伏せて返す。
func TestTaskRepository_ImportedIssues(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	pubTask := f.importedTask(t, f.pub, ownerScope(f.pub, f.a), 3, 100, 7)
	privTask := f.importedTask(t, f.priv, ownerScope(f.priv, f.a), 4, 100, 8)
	other := f.importedTask(t, f.pub, ownerScope(f.pub, f.a), 5, 200, 7)
	f.save(t, f.pub, pubTask)
	f.save(t, f.priv, privTask)
	f.save(t, f.pub, other)
	f.save(t, f.pub, f.newTask(t, f.pub, 6, "普通"))

	outsider := access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleAdmin)
	got, err := f.tasks.ImportedIssues(ctx, outsider, 100)
	if err != nil {
		t.Fatal(err)
	}
	pubKey, _ := task.ParseKey("PUB-3")
	want := map[int]apptask.ImportedIssue{
		7: {Number: 7, Task: pubTask.ID, Key: pubKey, Visible: true},
		8: {Number: 8},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for _, g := range got {
		if g != want[g.Number] {
			t.Errorf("issue %d = %+v, want %+v", g.Number, g, want[g.Number])
		}
	}
	got, err = f.tasks.ImportedIssues(ctx, f.a, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range got {
		if !g.Visible || g.Key.String() == "" {
			t.Errorf("owner must see %+v", g)
		}
	}
	if got, err := f.tasks.ImportedIssues(ctx, f.a, 999); err != nil || len(got) != 0 {
		t.Errorf("unknown repo: %v, %v", got, err)
	}
}

// 人に戻した印は Save で書き、読み戻せる(担当者が変わらなくても書く)。作ったばかりのタスクは持たない。
func TestTaskRepository_SaveHandedBack(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	tk := f.newTask(t, f.pub, 1, "直す")
	f.save(t, f.pub, tk)
	if f.find(t, f.pub, tk.ID).IsHandedBack() {
		t.Fatal("new task is handed back")
	}
	back, err := tk.HandBack(ownerScope(f.pub, f.a), user.ID{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Save(ctx, ownerScope(f.pub, f.a), back); err != nil {
		t.Fatal(err)
	}
	if !f.find(t, f.pub, tk.ID).IsHandedBack() {
		t.Error("handed back mark was not saved")
	}
}

// 子の ID は昇順に limit 件までで、0 なら全件。
func TestTaskRepository_ListChildIDsLimit(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	parent := f.newTask(t, f.pub, 1, "親")
	f.save(t, f.pub, parent)
	ids := []task.ID{}
	for i := range 3 {
		c := f.newTask(t, f.pub, i+2, "子")
		c.ParentID, c.HasParent = parent.ID, true
		f.save(t, f.pub, c)
		ids = append(ids, c.ID)
	}
	for limit, want := range map[int][]task.ID{0: ids, 2: ids[:2], 4: ids} {
		if got, err := f.tasks.ListChildIDs(ctx, ownerScope(f.pub, f.a), parent.ID, limit); err != nil || !slices.Equal(got, want) {
			t.Errorf("limit %d = %v, %v, want %v", limit, got, err, want)
		}
	}
}
