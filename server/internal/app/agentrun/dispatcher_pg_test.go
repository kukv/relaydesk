package appagentrun_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

// 実行中の run があるエージェントへの指定付きの依頼は、黙って実行中の run に足さずに ErrConflict で断る(呼び出し元の
// トランザクションが巻き戻り、コメントも作らない)。run のモデル・effort・モードは変えない。
func TestMentionedRejectsOverrideForActiveRun(t *testing.T) {
	ctx := context.Background()
	e := newExecEnv(t)
	tk := e.newTask(t, "APP", project.VisibilityPublic)
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	before := e.run(t, id)
	if before.Model != agent.ModelOpus55 || before.Effort != agent.EffortHigh || before.Mode != agentrun.ModeEdit {
		t.Fatalf("run = %s/%s/%s, want opus/high/edit", before.Model, before.Effort, before.Mode)
	}

	d := appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
		Repo: e.runs, Agents: e.agentRepo, Projects: db.NewProjectRepository(e.gdb), Events: &apptest.Recorder{},
	})
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(e.ws), e.alice.ID.Principal(), access.RoleMember), uuid.UUID(tk.ProjectID), access.ProjectRoleParticipant)
	o := map[agent.ID]agentrun.Override{e.agent.ID: {Model: agent.ModelHaiku55, Effort: agent.EffortLow, Mode: agentrun.ModeExplore}}
	ms := []mention.Mention{{Kind: mention.KindAgent, ID: uuid.UUID(e.agent.ID)}}
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		return d.Mentioned(ctx, ps, activity.ByPrincipal(e.alice.ID.Principal()), tk, ms, agentrun.SourceComment, "追加の依頼", o)
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}

	after := e.run(t, id)
	if after.Model != before.Model || after.Effort != before.Effort || after.Mode != before.Mode {
		t.Errorf("run = %s/%s/%s, want unchanged %s/%s/%s", after.Model, after.Effort, after.Mode, before.Model, before.Effort, before.Mode)
	}
	inputs, err := e.runs.PendingInputs(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 1 {
		t.Errorf("inputs = %d, want 1 (追加の依頼は足さない)", len(inputs))
	}
	var n int64
	if err := e.gdb.Table("agent_runs").Where("task_id = ?", uuid.UUID(tk.ID)).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("runs = %d, want 1", n)
	}
}

// レビュー役の run が動いている間に、モードを指定せずにもう一度メンションしても、409 にならずに依頼がその run に足される
// (既定のモードは指定ではないので、動いている run の値を変える依頼と見なさない)。
func TestMentioned_ReviewerBusy(t *testing.T) {
	ctx := context.Background()
	e := newFlowEnv(t)
	tk := e.newTask(t, "APP", project.VisibilityPublic)
	e.setReviewer(t, e.reviewer.ID)
	id := e.askReview(t, tk, e.reviewer)

	d := appagentrun.NewDispatcher(appagentrun.DispatcherDeps{
		Repo: e.runs, Agents: e.agentRepo, Projects: db.NewProjectRepository(e.gdb), Events: &apptest.Recorder{},
	})
	ps := access.GrantProject(access.GrantWorkspace(uuid.UUID(e.ws), e.alice.ID.Principal(), access.RoleMember), uuid.UUID(tk.ProjectID), access.ProjectRoleParticipant)
	ms := []mention.Mention{{Kind: mention.KindAgent, ID: uuid.UUID(e.reviewer.ID)}}
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		return d.Mentioned(ctx, ps, activity.ByPrincipal(e.alice.ID.Principal()), tk, ms, agentrun.SourceComment, "追加の依頼", nil)
	})
	if err != nil {
		t.Fatalf("err = %v, want none", err)
	}
	inputs, err := e.runs.PendingInputs(ctx, id)
	if err != nil || len(inputs) != 2 {
		t.Errorf("inputs = %d, %v, want 2", len(inputs), err)
	}
	if r := e.run(t, id); r.Mode != agentrun.ModeReview {
		t.Errorf("mode = %s, want review", r.Mode)
	}
	var n int64
	if err := e.gdb.Table("agent_runs").Where("task_id = ?", uuid.UUID(tk.ID)).Count(&n).Error; err != nil || n != 1 {
		t.Errorf("runs = %d, %v, want 1", n, err)
	}

	// 指定があれば、今までどおり 409。
	o := map[agent.ID]agentrun.Override{e.reviewer.ID: {Mode: agentrun.ModeReview}}
	err = e.tx.InTx(ctx, func(ctx context.Context) error {
		return d.Mentioned(ctx, ps, activity.ByPrincipal(e.alice.ID.Principal()), tk, ms, agentrun.SourceComment, "指定付き", o)
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("with override = %v, want ErrConflict", err)
	}
}
