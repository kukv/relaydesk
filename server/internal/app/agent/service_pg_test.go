package appagent_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app"
	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
	"github.com/kukv/relaydesk/server/internal/infra/secretbox"
)

// recordingHook は呼ばれたメンバーを記録する。err があればそれを返す。
type recordingHook struct {
	called []principal.Principal
	err    error
}

func (h *recordingHook) MemberRemoved(_ context.Context, _ workspace.ID, who principal.Principal) error {
	h.called = append(h.called, who)
	return h.err
}

type fixture struct {
	ctx           context.Context
	gdb           *gorm.DB
	workspaces    *db.WorkspaceRepository
	wsSvc         *appworkspace.Service
	agents        *db.AgentRepository
	box           *secretbox.Box
	hook          *recordingHook
	runs          *db.AgentRunRepository
	rec           *apptest.Recorder
	svc           *appagent.Service
	admin, member user.User
	outsider      user.User
	ws            workspace.ID
}

// setup は管理者 1 人・メンバー 1 人のワークスペースと、鍵のあるサービスを作る。
func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	users := db.NewUserRepository(gdb)
	workspaces := db.NewWorkspaceRepository(gdb)
	tx := db.Tx{DB: gdb}
	wsSvc := appworkspace.NewService(workspaces, users, tx, nil, nil, time.Now, &apptest.Recorder{})
	box, err := secretbox.New(bytes.Repeat([]byte{5}, 32))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		ctx: ctx, gdb: gdb, workspaces: workspaces, wsSvc: wsSvc, agents: db.NewAgentRepository(gdb), box: box, hook: &recordingHook{},
		runs: db.NewAgentRunRepository(gdb), rec: &apptest.Recorder{},
		admin: saveUser(t, users, "Admin", true), member: saveUser(t, users, "Member", false), outsider: saveUser(t, users, "Outsider", true),
	}
	f.svc = f.newService(box)
	f.ws = f.newWorkspace(t, f.admin, "開発", f.member)
	return f
}

func (f *fixture) newService(sealer appagent.Sealer) *appagent.Service {
	return appagent.NewService(appagent.Deps{
		Agents: f.agents, Workspaces: f.workspaces, Scoper: f.wsSvc, Sealer: sealer, Tx: db.Tx{DB: f.gdb},
		Hooks: []appworkspace.MemberRemovedHook{f.hook}, Runs: f.runs, Events: f.rec, Now: time.Now,
	})
}

// newWorkspace は owner が管理者のワークスペースを作り、members を役割 member で足す。
func (f *fixture) newWorkspace(t *testing.T, owner user.User, name string, members ...user.User) workspace.ID {
	t.Helper()
	n, _ := workspace.NewName(name)
	ws, err := f.wsSvc.Create(f.ctx, owner.ID, n, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		ws, err = ws.AddMember(workspace.Member{Principal: m.ID.Principal(), DisplayName: m.Profile.DisplayName, Role: access.RoleMember})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := f.workspaces.Save(f.ctx, ws); err != nil {
		t.Fatal(err)
	}
	return ws.ID
}

func (f *fixture) create(t *testing.T, name, key string) agent.Agent {
	t.Helper()
	a, err := f.svc.Create(f.ctx, f.admin.ID, f.ws, appagent.CreateInput{Name: name, DisplayName: "Reviewer " + name, APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	return a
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

func ptr(s string) *string { return &s }

func TestService_CreateAndAPIKey(t *testing.T) {
	f := setup(t)
	const key = "sk-ant-test-create-0001"
	a, err := f.svc.Create(f.ctx, f.admin.ID, f.ws, appagent.CreateInput{Name: "reviewer", DisplayName: "Reviewer", APIKey: "  " + key + " "})
	if err != nil {
		t.Fatal(err)
	}
	if !a.KeyConfigured || a.Model != agent.DefaultModel || a.CreatedAt.IsZero() {
		t.Errorf("created = %+v; want KeyConfigured, default model and CreatedAt", a)
	}
	got, err := f.svc.APIKey(f.ctx, f.ws, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != key {
		t.Errorf("APIKey = %q, want the trimmed key", got)
	}
	var raw []byte
	if err := f.gdb.Raw("SELECT api_key FROM agents WHERE id = ?", uuid.UUID(a.ID)).Row().Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || bytes.Contains(raw, []byte(key)) {
		t.Errorf("api_key column must hold a sealed value without the plaintext")
	}
	role, err := f.workspaces.FindMembership(f.ctx, f.ws, a.Principal())
	if err != nil || !role.Can(access.PermWorkspaceRead) || role.Can(access.PermWorkspaceConfigure) {
		t.Errorf("membership = %v, %v; want role member", role, err)
	}
	if _, err := f.svc.Create(f.ctx, f.admin.ID, f.ws, appagent.CreateInput{Name: "reviewer", DisplayName: "Other", APIKey: key}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate name: err = %v, want ErrConflict", err)
	}
	if _, err := f.svc.Create(f.ctx, f.admin.ID, f.ws, appagent.CreateInput{Name: "bad key", DisplayName: "X", APIKey: key}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("invalid name: err = %v, want ErrValidation", err)
	}
}

func TestService_NonAdminForbidden(t *testing.T) {
	f := setup(t)
	a := f.create(t, "reviewer", "sk-ant-test-0002")
	if _, err := f.svc.Create(f.ctx, f.member.ID, f.ws, appagent.CreateInput{Name: "writer", DisplayName: "Writer", APIKey: "k"}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Create: err = %v, want ErrForbidden", err)
	}
	if _, err := f.svc.Update(f.ctx, f.member.ID, f.ws, a.ID, appagent.UpdateInput{DisplayName: ptr("X")}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Update: err = %v, want ErrForbidden", err)
	}
	if err := f.svc.Delete(f.ctx, f.member.ID, f.ws, a.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("Delete: err = %v, want ErrForbidden", err)
	}
	view, err := f.svc.List(f.ctx, f.member.ID, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	if !view.Enabled || view.CanManage || len(view.Agents) != 1 || view.Agents[0].ID != a.ID {
		t.Errorf("List = %+v; want enabled, not manageable, the one agent", view)
	}
	view, err = f.svc.List(f.ctx, f.admin.ID, f.ws)
	if err != nil || !view.CanManage {
		t.Errorf("admin List = %+v, %v; want CanManage", view, err)
	}
}

func TestService_NonMemberNotFound(t *testing.T) {
	f := setup(t)
	a := f.create(t, "reviewer", "sk-ant-test-0003")
	if _, err := f.svc.List(f.ctx, f.outsider.ID, f.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("List: err = %v, want ErrNotFound", err)
	}
	if _, err := f.svc.Create(f.ctx, f.outsider.ID, f.ws, appagent.CreateInput{Name: "writer", DisplayName: "Writer", APIKey: "k"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Create: err = %v, want ErrNotFound", err)
	}
	if _, err := f.svc.Update(f.ctx, f.outsider.ID, f.ws, a.ID, appagent.UpdateInput{DisplayName: ptr("X")}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Update: err = %v, want ErrNotFound", err)
	}
	if err := f.svc.Delete(f.ctx, f.outsider.ID, f.ws, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Delete: err = %v, want ErrNotFound", err)
	}

	// 自分が管理者の別のワークスペースから、このワークスペースのエージェントの ID を指しても届かない。
	other := f.newWorkspace(t, f.outsider, "別")
	if _, err := f.svc.Update(f.ctx, f.outsider.ID, other, a.ID, appagent.UpdateInput{DisplayName: ptr("X")}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Update across workspaces: err = %v, want ErrNotFound", err)
	}
	if err := f.svc.Delete(f.ctx, f.outsider.ID, other, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Delete across workspaces: err = %v, want ErrNotFound", err)
	}
	if _, err := f.svc.APIKey(f.ctx, other, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("APIKey across workspaces: err = %v, want ErrNotFound", err)
	}
	if _, err := f.svc.APIKey(f.ctx, f.ws, a.ID); err != nil {
		t.Errorf("agent must survive: %v", err)
	}
}

func TestService_Disabled(t *testing.T) {
	f := setup(t)
	a := f.create(t, "reviewer", "sk-ant-test-0004")
	svc := f.newService(nil)
	view, err := svc.List(f.ctx, f.admin.ID, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	if view.Enabled || view.Agents == nil || len(view.Agents) != 0 {
		t.Errorf("List = %+v; want disabled with an empty list", view)
	}
	if _, err := svc.List(f.ctx, f.outsider.ID, f.ws); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("List by non-member: err = %v, want ErrNotFound", err)
	}
	if _, err := svc.Create(f.ctx, f.admin.ID, f.ws, appagent.CreateInput{Name: "writer", DisplayName: "Writer", APIKey: "k"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Create: err = %v, want ErrNotFound", err)
	}
	if _, err := svc.Update(f.ctx, f.admin.ID, f.ws, a.ID, appagent.UpdateInput{DisplayName: ptr("X")}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Update: err = %v, want ErrNotFound", err)
	}
	if err := svc.Delete(f.ctx, f.admin.ID, f.ws, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Delete: err = %v, want ErrNotFound", err)
	}
	if _, err := svc.APIKey(f.ctx, f.ws, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("APIKey: err = %v, want ErrNotFound", err)
	}
}

func TestService_UpdateKey(t *testing.T) {
	f := setup(t)
	a := f.create(t, "reviewer", "sk-ant-test-old")

	got, err := f.svc.Update(f.ctx, f.admin.ID, f.ws, a.ID, appagent.UpdateInput{DisplayName: ptr("Renamed"), Model: ptr(string(agent.ModelHaiku55))})
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName.String() != "Renamed" || got.Model != agent.ModelHaiku55 || got.Instructions != a.Instructions || !got.KeyConfigured {
		t.Errorf("Update = %+v; want new display name and model, other fields kept", got)
	}
	if key, err := f.svc.APIKey(f.ctx, f.ws, a.ID); err != nil || key != "sk-ant-test-old" {
		t.Errorf("APIKey without a new key = %q, %v; want the old key", key, err)
	}

	if _, err := f.svc.Update(f.ctx, f.admin.ID, f.ws, a.ID, appagent.UpdateInput{APIKey: ptr(" sk-ant-test-new ")}); err != nil {
		t.Fatal(err)
	}
	if key, err := f.svc.APIKey(f.ctx, f.ws, a.ID); err != nil || key != "sk-ant-test-new" {
		t.Errorf("APIKey after replace = %q, %v; want the new key", key, err)
	}

	if _, err := f.svc.Update(f.ctx, f.admin.ID, f.ws, a.ID, appagent.UpdateInput{APIKey: ptr("  ")}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("blank key: err = %v, want ErrValidation", err)
	}
	if _, err := f.svc.Update(f.ctx, f.admin.ID, f.ws, a.ID, appagent.UpdateInput{Model: ptr("gpt")}); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("unknown model: err = %v, want ErrValidation", err)
	}
	if _, err := f.svc.Update(f.ctx, f.admin.ID, f.ws, agent.NewID(), appagent.UpdateInput{DisplayName: ptr("X")}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing agent: err = %v, want ErrNotFound", err)
	}
}

func TestService_DeleteRemovesMembership(t *testing.T) {
	t.Run("hook fails", func(t *testing.T) {
		f := setup(t)
		a := f.create(t, "reviewer", "sk-ant-test-0005")
		f.hook.err = errors.New("hook failed")
		if err := f.svc.Delete(f.ctx, f.admin.ID, f.ws, a.ID); err == nil {
			t.Fatal("Delete must fail when a hook fails")
		}
		if _, err := f.svc.APIKey(f.ctx, f.ws, a.ID); err != nil {
			t.Errorf("agent must be rolled back: %v", err)
		}
		if _, err := f.workspaces.FindMembership(f.ctx, f.ws, a.Principal()); err != nil {
			t.Errorf("membership must be rolled back: %v", err)
		}
	})

	f := setup(t)
	a := f.create(t, "reviewer", "sk-ant-test-0006")
	if err := f.svc.Delete(f.ctx, f.admin.ID, f.ws, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.workspaces.FindMembership(f.ctx, f.ws, a.Principal()); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("membership: err = %v, want ErrNotFound", err)
	}
	if _, err := f.svc.APIKey(f.ctx, f.ws, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("APIKey: err = %v, want ErrNotFound", err)
	}
	if len(f.hook.called) != 1 || f.hook.called[0] != a.Principal() {
		t.Errorf("hook called with %+v; want the agent principal once", f.hook.called)
	}
	if err := f.svc.Delete(f.ctx, f.admin.ID, f.ws, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("second Delete: err = %v, want ErrNotFound", err)
	}
}

func TestService_SealBoundToAgent(t *testing.T) {
	f := setup(t)
	const keyA, keyB = "sk-ant-test-agent-a", "sk-ant-test-agent-b"
	a := f.create(t, "agent-a", keyA)
	b := f.create(t, "agent-b", keyB)
	var sealedA []byte
	if err := f.gdb.Raw("SELECT api_key FROM agents WHERE id = ?", uuid.UUID(a.ID)).Row().Scan(&sealedA); err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Exec("UPDATE agents SET api_key = ? WHERE id = ?", sealedA, uuid.UUID(b.ID)).Error; err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.APIKey(f.ctx, f.ws, b.ID)
	if err == nil {
		t.Fatalf("APIKey of B with A's seal = %q; want an error", got)
	}
	if strings.Contains(err.Error(), keyA) || strings.Contains(err.Error(), keyB) {
		t.Errorf("error text must not contain a key: %v", err)
	}
}

func TestService_LastAdminUnaffected(t *testing.T) {
	f := setup(t)
	f.create(t, "reviewer", "sk-ant-test-0007")
	err := f.wsSvc.RemoveMember(f.ctx, f.admin.ID, f.ws, f.admin.ID.Principal())
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("removing the sole admin: err = %v, want ErrConflict", err)
	}
}

// 削除はメンバーを外す操作と同じく、フックより先にワークスペースの行を FOR UPDATE で押さえる。プロジェクトを変える
// 操作(ワークスペースの行を FOR SHARE)が終わるまで待ち、その後で消す。
func TestService_DeleteLocksWorkspace(t *testing.T) {
	f := setup(t)
	a := f.create(t, "reviewer", "sk-ant-test-0007")
	done := make(chan error, 1)
	var finished bool
	var deleteErr error
	err := f.gdb.Transaction(func(otx *gorm.DB) error {
		if err := otx.Exec("SELECT id FROM workspaces WHERE id = ? FOR SHARE", uuid.UUID(f.ws)).Error; err != nil {
			return err
		}
		go func() { done <- f.svc.Delete(context.Background(), f.admin.ID, f.ws, a.ID) }()
		select {
		case deleteErr = <-done:
			finished = true
			t.Errorf("Delete finished while the workspace row was held FOR SHARE: %v", deleteErr)
		case <-time.After(300 * time.Millisecond):
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !finished {
		deleteErr = <-done
	}
	if deleteErr != nil {
		t.Fatalf("Delete after the lock was released: %v", deleteErr)
	}
	if len(f.hook.called) != 1 {
		t.Errorf("hook called %d times, want 1", len(f.hook.called))
	}
}

// run を作る。running なら始める、ended なら完了で終える。run には外部キーが無いので、タスクとプロジェクトの ID は作り物でよい。
func (f *fixture) newRun(t *testing.T, a agent.Agent, running, ended bool) agentrun.Run {
	t.Helper()
	tk := task.Task{ID: task.NewID(), WorkspaceID: f.ws, ProjectID: project.NewID()}
	r := agentrun.New(tk, a, f.admin.ID, agentrun.DefaultTokenLimit())
	err := db.Tx{DB: f.gdb}.InTx(f.ctx, func(ctx context.Context) error {
		if _, _, err := f.runs.CreateOrAppend(ctx, r, "やって", f.admin.ID, agentrun.SourceComment); err != nil {
			return err
		}
		var err error
		if running || ended {
			if r, err = r.Start(time.Now()); err != nil {
				return err
			}
		}
		if ended {
			if r, err = r.End(agentrun.ReasonCompleted, time.Now()); err != nil {
				return err
			}
		}
		return f.runs.Save(ctx, r)
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// エージェントを消すと、実行中・待機の run が agent_deleted で中止になり、run ごとに AgentRunChanged が出る。
// 終わった run と、別のエージェントの run は変わらない。
func TestService_DeleteAgentCancelsRuns(t *testing.T) {
	f := setup(t)
	a := f.create(t, "reviewer", "sk-ant-test-0010")
	keep := f.create(t, "keeper", "sk-ant-test-0011")
	running := f.newRun(t, a, true, false)
	queued := f.newRun(t, a, false, false)
	done := f.newRun(t, a, true, true)
	other := f.newRun(t, keep, true, false)

	if err := f.svc.Delete(f.ctx, f.admin.ID, f.ws, a.ID); err != nil {
		t.Fatal(err)
	}
	for _, r := range []agentrun.Run{running, queued} {
		got, err := f.runs.Find(f.ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.State.IsCanceled() || got.EndReason != agentrun.ReasonAgentDeleted || got.EndedAt.IsZero() {
			t.Errorf("run %v = %+v, want canceled by agent_deleted", r.ID, got)
		}
	}
	if got, err := f.runs.Find(f.ctx, done.ID); err != nil || !got.State.IsCompleted() || got.EndReason != agentrun.ReasonCompleted {
		t.Errorf("completed run = %+v, %v; want unchanged", got, err)
	}
	if got, err := f.runs.Find(f.ctx, other.ID); err != nil || !got.State.IsRunning() {
		t.Errorf("other agent's run = %+v, %v; want running", got, err)
	}
	want := map[agentrun.ID]bool{running.ID: true, queued.ID: true}
	events := f.rec.Events()
	if len(events) != len(want) {
		t.Fatalf("events = %v, want %d AgentRunChanged", events, len(want))
	}
	for _, ev := range events {
		rc, ok := ev.(app.AgentRunChanged)
		if !ok || !want[rc.RunID] || rc.WorkspaceID != f.ws {
			t.Errorf("event = %#v", ev)
		}
		delete(want, rc.RunID)
	}
}

// 封を開けないキー(別の鍵で封をした)は、使えるキーが無いのと同じ ErrNotFound になる。
func TestService_APIKeyCannotOpen(t *testing.T) {
	f := setup(t)
	a := f.create(t, "reviewer", "sk-ant-test-0020")
	other, err := secretbox.New(bytes.Repeat([]byte{6}, 32))
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.newService(other).APIKey(f.ctx, f.ws, a.ID)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("APIKey = %v, want ErrNotFound", err)
	}
	if err != nil && strings.Contains(err.Error(), "sk-ant-test-0020") {
		t.Errorf("error contains the key: %v", err)
	}
}

// taskLocator はタスクの今のプロジェクトを表から返す。無いタスクは ErrNotFound。
type taskLocator map[task.ID]project.ID

func (l taskLocator) Locate(_ context.Context, _ access.WorkspaceScope, id task.ID) (project.ID, error) {
	pid, ok := l[id]
	if !ok {
		return project.ID{}, domain.ErrNotFound
	}
	return pid, nil
}

// エージェントを消して run を中止にしたときの合図は、タスクの今のプロジェクトへ出る。消した人が今のプロジェクトを
// 引けなければ、run を立てたときのプロジェクトへ出る。
func TestService_DeleteAgentEventsGoToCurrentProject(t *testing.T) {
	f := setup(t)
	a := f.create(t, "reviewer", "sk-ant-test-0021")
	moved := f.newRun(t, a, true, false)
	hidden := f.newRun(t, a, false, false)
	dest := project.NewID()
	svc := appagent.NewService(appagent.Deps{
		Agents: f.agents, Workspaces: f.workspaces, Scoper: f.wsSvc, Sealer: f.box, Tx: db.Tx{DB: f.gdb},
		Hooks: []appworkspace.MemberRemovedHook{f.hook}, Runs: f.runs, Tasks: taskLocator{moved.TaskID: dest}, Events: f.rec, Now: time.Now,
	})

	if err := svc.Delete(f.ctx, f.admin.ID, f.ws, a.ID); err != nil {
		t.Fatal(err)
	}
	want := map[agentrun.ID]project.ID{moved.ID: dest, hidden.ID: hidden.ProjectID}
	events := f.rec.Events()
	if len(events) != len(want) {
		t.Fatalf("events = %v, want %d AgentRunChanged", events, len(want))
	}
	for _, ev := range events {
		rc, ok := ev.(app.AgentRunChanged)
		if !ok || rc.ProjectID != want[rc.RunID] {
			t.Errorf("event = %#v, want project %v", ev, want[rc.RunID])
		}
	}
}
