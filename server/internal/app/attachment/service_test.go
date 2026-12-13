package appattachment_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	"github.com/kukv/relaydesk/server/internal/app/label/labeltest"
	"github.com/kukv/relaydesk/server/internal/app/notification/notificationtest"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/app/project/projecttest"
	"github.com/kukv/relaydesk/server/internal/app/property/propertytest"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	"github.com/kukv/relaydesk/server/internal/app/status/statustest"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/app/task/tasktest"
	"github.com/kukv/relaydesk/server/internal/app/team/teamtest"
	"github.com/kukv/relaydesk/server/internal/app/user/usertest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/app/workspace/workspacetest"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

var errCommit = errors.New("commit failed")

// failingTx は fn を最後まで走らせてから失敗する(コミットに失敗した)トランザクション。fn の中で直接した外部への
// 副作用は残り、app.AfterCommit に登録したものは呼ばれない。
type failingTx struct{ inner app.TxRunner }

func (f failingTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	return f.inner.InTx(ctx, func(ctx context.Context) error {
		if err := fn(ctx); err != nil {
			return err
		}
		return errCommit
	})
}

type env struct {
	storage  *attachmenttest.Storage
	rec      *apptest.Recorder
	projects *appproject.Service
	tx       app.TxRunner
	deps     appattachment.Deps
	owner    user.User
	ws       workspace.ID
	p        project.Project
	t        task.Task
}

// svc は tx でトランザクションを張る Service を返す。Repository とストレージは env のものを共有する。
func (e env) svc(tx app.TxRunner) *appattachment.Service {
	d := e.deps
	d.Tx = tx
	return appattachment.NewService(d)
}

// newEnv は owner(ワークスペース管理者)がオーナーの公開プロジェクト p と、そのタスク t を作る。
func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	users := usertest.NewUsers()
	wsRepo := workspacetest.NewWorkspaces()
	teams := teamtest.NewTeams()
	projectRepo := projecttest.NewProjects(teams)
	statuses := statustest.NewStatuses()
	workspaces := appworkspace.NewService(wsRepo, users, wsRepo.Tx(),
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statuses)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teams, projecttest.NoAgents{}, wsRepo.Tx(), &apptest.Recorder{})
	taskRepo := tasktest.NewTasks(projectRepo, time.Now)
	tasks := apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo,
		Teams: teams, Statuses: statuses, Labels: labeltest.NewLabels(), Properties: propertytest.NewProperties(), Tx: wsRepo.Tx(),
		Now: time.Now, Events: &apptest.Recorder{}, Notifier: notificationtest.Noop{}, Attachments: attachmenttest.NoopCleaner{},
		Occurrences: &apptest.Occurrences{}, PullRequests: &apptest.PullRequests{},
	})
	e := env{storage: attachmenttest.NewStorage(), rec: &apptest.Recorder{}, projects: projects, tx: wsRepo.Tx()}
	e.deps = appattachment.Deps{
		Repo: attachmenttest.NewAttachments(taskRepo), Storage: e.storage, Scopes: workspaces, Projects: projects, Tasks: taskRepo,
		Tx: e.tx, Events: e.rec, Now: time.Now,
	}
	s, _ := user.NewAuthSubject("sub-owner")
	n, _ := user.NewDisplayName("Owner")
	e.owner = user.Register(s, user.Profile{DisplayName: n}).GrantSystemAdmin()
	if err := users.Save(ctx, e.owner); err != nil {
		t.Fatal(err)
	}
	name, _ := workspace.NewName("開発")
	ws, err := workspaces.Create(ctx, e.owner.ID, name, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	key, _ := project.NewKey("TM")
	pn, _ := project.NewName("TM")
	v, err := projects.Create(ctx, e.owner.ID, e.ws, key, pn, project.Description{}, calendar.Period{}, project.VisibilityPublic)
	if err != nil {
		t.Fatal(err)
	}
	e.p = v.Project
	title, _ := task.NewTitle("タスク")
	tv, err := tasks.Create(ctx, e.owner.ID, e.ws, e.p.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	e.t = tv.Task
	return e
}

func (e env) upload(t *testing.T, svc *appattachment.Service, raw string) (attachment.Attachment, error) {
	t.Helper()
	name, _ := attachment.NewFileName("a.txt")
	ct, _ := attachment.NewContentType("text/plain; charset=utf-8")
	size, _ := attachment.NewSize(int64(len(raw)))
	return svc.Upload(context.Background(), e.owner.ID, e.ws, e.t.ID, name, ct, size, bytes.NewReader([]byte(raw)))
}

// アップロードの行を保存するトランザクションが失敗したら、先に置いたオブジェクトを消して、元のエラーを返す。
func TestUpload_TxFailureDeletesObject(t *testing.T) {
	e := newEnv(t)
	if _, err := e.upload(t, e.svc(failingTx{e.tx}), "中身"); !errors.Is(err, errCommit) {
		t.Fatalf("err = %v, want the tx error", err)
	}
	if len(e.storage.Written()) != 1 {
		t.Fatalf("written = %v, want one Put", e.storage.Written())
	}
	if keys := e.storage.Keys(); len(keys) != 0 {
		t.Errorf("objects left after a failed tx = %v", keys)
	}
	if got := e.rec.Events(); len(got) != 0 {
		t.Errorf("events after a failed tx = %+v", got)
	}
}

// 添付を消すと、オブジェクトはコミットの後にだけ消える(トランザクションが失敗したら残る)。消したら TaskChanged が出る。
func TestDelete_ObjectDeletedOnlyAfterCommit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a, err := e.upload(t, e.svc(e.tx), "中身")
	if err != nil {
		t.Fatal(err)
	}
	if !e.storage.Has(a.Key()) {
		t.Fatalf("object %v is not stored", a.Key())
	}
	if err := e.svc(failingTx{e.tx}).Delete(ctx, e.owner.ID, e.ws, a.ID); !errors.Is(err, errCommit) {
		t.Fatalf("err = %v, want the tx error", err)
	}
	if !e.storage.Has(a.Key()) {
		t.Fatal("object was deleted although the tx failed")
	}
	// フェイクの Repository はロールバックしないので、失敗の後に消し直すと行が無い。中身の確認はここまでにする。
	changed := app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: e.t.ID}
	if got, want := e.rec.Events(), []app.Event{changed}; !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want only the upload's %+v", got, want)
	}
}

// 添付を消してコミットしたら、オブジェクトが消えて TaskChanged が出る。
func TestDelete_RemovesObjectAndPublishes(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a, err := e.upload(t, e.svc(e.tx), "中身")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc(e.tx).Delete(ctx, e.owner.ID, e.ws, a.ID); err != nil {
		t.Fatal(err)
	}
	if e.storage.Has(a.Key()) {
		t.Error("object is left after delete")
	}
	changed := app.TaskChanged{WorkspaceID: e.ws, ProjectID: e.p.ID, TaskID: e.t.ID}
	if got, want := e.rec.Events(), []app.Event{changed, changed}; !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v, want %+v", got, want)
	}
	list, err := e.svc(e.tx).List(ctx, e.owner.ID, e.ws, e.t.ID)
	if err != nil || len(list) != 0 {
		t.Errorf("list after delete = %+v, %v", list, err)
	}
}

// タスクの削除が呼ぶ RemoveForTask は、オブジェクトをコミットの後にだけ消す(トランザクションの中では残り、失敗したら残る)。
func TestRemoveForTask_DeletesObjectsAfterCommit(t *testing.T) {
	ctx := context.Background()
	for _, fail := range []bool{false, true} {
		e := newEnv(t)
		first, err := e.upload(t, e.svc(e.tx), "1")
		if err != nil {
			t.Fatal(err)
		}
		second, err := e.upload(t, e.svc(e.tx), "2")
		if err != nil {
			t.Fatal(err)
		}
		tx := e.tx
		if fail {
			tx = failingTx{e.tx}
		}
		svc := e.svc(tx)
		err = tx.InTx(ctx, func(ctx context.Context) error {
			ps, err := e.projects.ProjectScope(ctx, e.owner.ID, e.ws, e.p.ID)
			if err != nil {
				return err
			}
			if err := svc.RemoveForTask(ctx, ps, e.t.ID); err != nil {
				return err
			}
			if !e.storage.Has(first.Key()) || !e.storage.Has(second.Key()) {
				t.Error("objects were deleted inside the tx")
			}
			return nil
		})
		if fail {
			if !errors.Is(err, errCommit) {
				t.Fatalf("err = %v, want the tx error", err)
			}
			if !e.storage.Has(first.Key()) || !e.storage.Has(second.Key()) {
				t.Error("objects were deleted although the tx failed")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if keys := e.storage.Keys(); len(keys) != 0 {
			t.Errorf("objects left after commit = %v", keys)
		}
	}
}
