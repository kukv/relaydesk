package apptask_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func proposed(t *testing.T, rawTitle, rawBody string, after ...int) agentrun.ProposedSubtask {
	t.Helper()
	title, err := task.NewTitle(rawTitle)
	if err != nil {
		t.Fatal(err)
	}
	body, err := task.NewBody(rawBody)
	if err != nil {
		t.Fatal(err)
	}
	return agentrun.ProposedSubtask{Title: title, Body: body, After: after}
}

// taskCounts はプロジェクト p のタスクの数と、次の連番を返す。
func (e pgEnv) taskCounts(t *testing.T, p project.Project) (tasks int64, next int) {
	t.Helper()
	if err := e.tx.DB.Table("tasks").Where("project_id = ?", uuid.UUID(p.ID)).Count(&tasks).Error; err != nil {
		t.Fatal(err)
	}
	if err := e.tx.DB.Table("projects").Select("next_task_number").Where("id = ?", uuid.UUID(p.ID)).Scan(&next).Error; err != nil {
		t.Fatal(err)
	}
	return tasks, next
}

// 子タスクは提案の順に連番で作られ、親から引き継ぐのはマイルストーンだけ。After は先に終える方から blocks の関連になる。
// 作成と関連の行為者はエージェントが承認した人(依頼者ではない)の代わりに。親は変わらない。
func TestCreateSubtasksAsAgent(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	rec := &apptest.Recorder{}
	deps := e.deps
	deps.Events = rec
	tasks := apptask.NewService(deps)

	mn, _ := project.NewName("M1")
	ms, err := e.projects.CreateMilestone(ctx, e.owner.ID, e.ws, e.p.ID, mn, project.Description{}, calendar.Period{})
	if err != nil {
		t.Fatal(err)
	}
	due, err := calendar.ParseDate("2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	parent := e.create(t, "親")
	if _, err := e.tasks.Update(ctx, e.owner.ID, e.ws, parent.ID, apptask.Patch{Fields: apptask.Fields{
		Status: e.statusOf(t, status.CategoryInProgress), SetStatus: true,
		Assignees: []task.Assignee{{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}}, SetAssignees: true,
		Labels: []label.ID{e.newLabel(t, "bug").ID}, SetLabels: true,
		Milestone: ms.ID, HasMilestone: true, SetMilestone: true,
		Due: due, HasDue: true, SetDue: true,
	}}); err != nil {
		t.Fatal(err)
	}
	before := e.find(t, parent.ID)
	a, ra := e.agentRun(t, parent)

	subs := []agentrun.ProposedSubtask{proposed(t, "一", "本文1"), proposed(t, "二", "本文2", 1), proposed(t, "三", "本文3", 1, 2)}
	views, err := tasks.CreateSubtasksAsAgent(ctx, ra, e.admin.ID, subs)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 3 {
		t.Fatalf("views = %d, want 3", len(views))
	}
	notStarted := e.statusOf(t, status.CategoryNotStarted)
	ids := make([]task.ID, 0, len(views))
	for i, v := range views {
		ids = append(ids, v.Task.ID)
		got := e.find(t, v.Task.ID)
		if got.Title != subs[i].Title || got.Body != subs[i].Body || got.Number.Int() != parent.Number.Int()+1+i {
			t.Errorf("#%d: title = %s, body = %s, number = %d", i+1, got.Title, got.Body, got.Number.Int())
		}
		if !got.HasParent || got.ParentID != parent.ID || got.ProjectID != e.p.ID || got.StatusID != notStarted {
			t.Errorf("#%d: parent, project or status = %+v", i+1, got)
		}
		if !got.HasMilestone || got.MilestoneID != ms.ID {
			t.Errorf("#%d: milestone = %v, want the parent's", i+1, got.MilestoneID)
		}
		if len(got.Assignees) != 0 || len(got.Labels) != 0 || got.Period != (calendar.Period{}) {
			t.Errorf("#%d: assignees, labels or period are not empty: %+v", i+1, got)
		}
		if got.CreatedBy != a.Principal() {
			t.Errorf("#%d: createdBy = %+v, want the agent", i+1, got.CreatedBy)
		}
	}

	type edge struct{ from, to task.ID }
	edges := map[edge]bool{}
	by := activity.Actor{Kind: activity.ActorAgent, Principal: a.Principal(), OnBehalfOf: e.admin.ID.Principal()}
	for i, id := range ids {
		rels, err := e.tasks.Relations(ctx, e.owner.ID, e.ws, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rels {
			if !r.Kind.IsBlocks() {
				t.Errorf("relation kind = %s, want blocks", r.Kind)
			}
			edges[edge{r.From, r.To}] = true
		}
		// どの子タスクも、作成が 1 行と、ほかの 2 つとの関連が 2 行。
		entriesPage, err := e.tasks.Activities(ctx, e.owner.ID, e.ws, id, apptask.ActivityPageRequest{})
		entries := entriesPage.Items
		if err != nil {
			t.Fatal(err)
		}
		kinds := map[activity.EntryKind]int{}
		for _, x := range entries {
			kinds[x.Kind]++
			if x.Actor != by {
				t.Errorf("#%d: %s actor = %+v, want %+v", i+1, x.Kind, x.Actor, by)
			}
		}
		if len(entries) != 3 || kinds[activity.EntryCreated] != 1 || kinds[activity.EntryRelationAdded] != 2 {
			t.Errorf("#%d: activities = %v", i+1, kinds)
		}
	}
	if len(edges) != 3 || !edges[edge{ids[0], ids[1]}] || !edges[edge{ids[0], ids[2]}] || !edges[edge{ids[1], ids[2]}] {
		t.Errorf("blocks = %v, want 1->2, 1->3, 2->3", edges)
	}

	msgs, err := e.outbox.Unsent(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	var created []task.ID
	for _, m := range msgs {
		o, err := db.DecodeOccurrence(m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if o.TaskID == parent.ID {
			continue // 準備で親を作って変えたときの出来事。
		}
		if !o.Kind.IsTaskCreated() || o.Actor != by {
			t.Errorf("occurrence = %s by %+v", o.Kind, o.Actor)
		}
		created = append(created, o.TaskID)
	}
	if !slices.Equal(created, ids) {
		t.Errorf("task_created = %v, want %v", created, ids)
	}
	var changed []task.ID
	for _, ev := range rec.Events() {
		if c, ok := ev.(app.TaskChanged); ok {
			changed = append(changed, c.TaskID)
		}
	}
	if !slices.Equal(changed, ids) {
		t.Errorf("TaskChanged = %v, want %v", changed, ids)
	}

	if after := e.find(t, parent.ID); after.StatusID != before.StatusID || !slices.Equal(after.Assignees, before.Assignees) {
		t.Errorf("parent = %+v, want unchanged %+v", after, before)
	}
}

// 親が子タスクなら ErrValidation、エージェントが見られないタスクなら ErrNotFound で、タスクも連番も増えない。
func TestCreateSubtasksAsAgent_Rejected(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	child := e.createChild(t, "子", e.create(t, "親").ID)
	private := e.newProject(t, "PR", project.VisibilityPrivate)
	title, _ := task.NewTitle("非公開")
	hidden, err := e.tasks.Create(ctx, e.owner.ID, e.ws, private.ID, apptask.NewTask{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	_, ra := e.agentRun(t, child)
	subs := []agentrun.ProposedSubtask{proposed(t, "一", "本文1"), proposed(t, "二", "本文2", 1)}

	for _, tt := range []struct {
		name string
		on   task.ID
		in   project.Project
		want error
	}{
		{"親が子タスク", child.ID, e.p, domain.ErrValidation},
		{"参加していない非公開プロジェクト", hidden.Task.ID, private, domain.ErrNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ra.TaskID = tt.on
			tasks, next := e.taskCounts(t, tt.in)
			if _, err := e.tasks.CreateSubtasksAsAgent(ctx, ra, e.owner.ID, subs); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if gotTasks, gotNext := e.taskCounts(t, tt.in); gotTasks != tasks || gotNext != next {
				t.Errorf("tasks, next number = %d, %d, want %d, %d", gotTasks, gotNext, tasks, next)
			}
		})
	}
}

// 本文にエージェントのメンションがあっても(提案の検証を通らない値でも)run を起動しない。承認と同じく、外側の
// トランザクションの中で呼ぶ。
func TestCreateSubtasksAsAgent_DoesNotDispatch(t *testing.T) {
	ctx := context.Background()
	e := newPGEnv(t)
	d := &countingDispatcher{}
	deps := e.deps
	deps.Agents = d
	tasks := apptask.NewService(deps)
	parent := e.create(t, "親")
	a, ra := e.agentRun(t, parent)
	body := agentBody(t, a, "やって").String()

	var views []apptask.TaskView
	err := e.tx.InTx(ctx, func(ctx context.Context) error {
		var err error
		views, err = tasks.CreateSubtasksAsAgent(ctx, ra, e.owner.ID, []agentrun.ProposedSubtask{proposed(t, "一", body), proposed(t, "二", body, 1)})
		return err
	})
	if err != nil || len(views) != 2 {
		t.Fatalf("views = %d, err = %v", len(views), err)
	}
	if d.n != 0 {
		t.Errorf("Mentioned calls = %d, want 0", d.n)
	}
}
