package appagentrun_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

// hookedSubtasks は子タスクを作る直前に before を呼び、呼ばれた回数を数える。デッドロックは InTx が再試行で隠すので、
// 回数で見つける。
type hookedSubtasks struct {
	appagentrun.SubtaskCreator
	before func()
	calls  atomic.Int64
}

func (h *hookedSubtasks) CreateSubtasksAsAgent(ctx context.Context, ra agentrun.Run, approver user.ID, subs []agentrun.ProposedSubtask) ([]apptask.TaskView, error) {
	h.calls.Add(1)
	if h.before != nil {
		h.before()
	}
	return h.SubtaskCreator.CreateSubtasksAsAgent(ctx, ra, approver, subs)
}

var errPost = errors.New("post failed")

type failingPoster struct{}

func (failingPoster) PostAsAgent(context.Context, agentrun.Run, task.ID, comment.Body) (appcomment.CommentRecord, error) {
	return appcomment.CommentRecord{}, errPost
}

// withSubtasks は子タスクを作る直前に before を呼ぶ Service と、そのフェイクを返す。
func (s *svcEnv) withSubtasks(before func()) (*appagentrun.Service, *hookedSubtasks) {
	h := &hookedSubtasks{SubtaskCreator: s.deps.Subtasks, before: before}
	d := s.deps
	d.Subtasks = h
	return appagentrun.NewService(d), h
}

// parkProposing は tk に e.agent の run を立て、3 つの子タスクへの分け方を提案させて、run と提案のコメントの ID を返す。
func (e *execEnv) parkProposing(t *testing.T, tk task.Task) (agentrun.ID, comment.ID) {
	t.Helper()
	id := e.queue(t, tk, agentrun.DefaultTokenLimit())
	return id, e.ask(t, id, proposeSubtasks("tu1", "分けます。", threeSubtasks()...))
}

// children は tk の子タスクを番号順に返す。
func (e *execEnv) children(t *testing.T, tk task.Task) []apptask.TaskView {
	t.Helper()
	var ids []uuid.UUID
	if err := e.gdb.Table("tasks").Where("parent_id = ?", uuid.UUID(tk.ID)).Order("number").Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	out := make([]apptask.TaskView, 0, len(ids))
	for _, id := range ids {
		out = append(out, e.taskView(t, task.Task{ID: task.ID(id)}))
	}
	return out
}

func (e *execEnv) question(t *testing.T, c comment.ID) agentrun.Question {
	t.Helper()
	q, err := e.runs.QuestionByComment(context.Background(), e.ws, c)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func (e *execEnv) nextNumber(t *testing.T, p project.ID) int {
	t.Helper()
	var n int
	if err := e.gdb.Table("projects").Select("next_task_number").Where("id = ?", uuid.UUID(p)).Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// approvedText は key1・key2・key3 の子タスクを作った終わりのコメントの本文。
func (e *execEnv) approvedText(key1, key2, key3 string) string {
	return e.mentionAlice() + "子タスクを 3 個作りました(" + key1 + "、" + key2 + "、" + key3 + ")。実装は始めていません。着手は、子タスクでエージェントをメンションして頼んでください。"
}

// mustBeApproved は run id の提案 c が by の承認で終わり、子タスクが 1 組だけあることを確かめて、子タスクを返す。
func (e *execEnv) mustBeApproved(t *testing.T, tk task.Task, id agentrun.ID, c comment.ID, by user.User) []apptask.TaskView {
	t.Helper()
	if r := e.run(t, id); r.State != agentrun.StateCompleted || r.EndReason != agentrun.ReasonCompleted || r.EndedAt.IsZero() || r.ReplyWait != (agentrun.ReplyWait{}) {
		t.Errorf("run = %+v, want completed", r)
	}
	children := e.children(t, tk)
	if len(children) != 3 {
		t.Fatalf("subtasks = %d, want 3", len(children))
	}
	ids := make([]task.ID, 0, len(children))
	for _, v := range children {
		ids = append(ids, v.Task.ID)
	}
	if q := e.question(t, c); q.ApprovedBy != by.ID || !slices.Equal(q.ApprovedTasks, ids) {
		t.Errorf("approved = %v %v, want %v %v", q.ApprovedBy, q.ApprovedTasks, by.ID, ids)
	}
	return children
}

// mustStillPropose は run id が提案 c の返事を待ったままで、承認の跡が何も無いことを確かめる。
func (e *execEnv) mustStillPropose(t *testing.T, id agentrun.ID, c comment.ID) {
	t.Helper()
	if r := e.run(t, id); !r.AwaitsReplyTo(c) {
		t.Errorf("run = %+v, want waiting for the proposal", r)
	}
	if q := e.question(t, c); q.ApprovedBy != (user.ID{}) || len(q.ApprovedTasks) != 0 {
		t.Errorf("question = %+v, want not approved", q)
	}
	e.mustHaveNoSubtasks(t)
}

// addParticipants は alice とエージェントを tk の非公開プロジェクトに加える。
func (e *execEnv) addParticipants(t *testing.T, tk task.Task) {
	t.Helper()
	for _, x := range []project.Participant{e.aliceParticipant(), e.agentParticipant()} {
		if _, err := e.projects.AddParticipant(context.Background(), e.owner.ID, e.ws, tk.ProjectID, x); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *execEnv) aliceParticipant() project.Participant {
	return project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(e.alice.ID)}
}

func (e *execEnv) agentParticipant() project.Participant {
	return project.Participant{Kind: project.ParticipantAgent, ID: uuid.UUID(e.agent.ID)}
}

// 依頼者でない人が承認すると、提案のとおりに子タスクと関連ができ、run は完了する。モデルは呼ばず、新しい run も立てない。
func TestApprove_CreatesSubtasks(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	tk := s.newTask(t, "TM", project.VisibilityPublic)
	id, c := s.parkProposing(t, tk)
	proposal := s.agentComments(t, tk)[0]

	if err := s.svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, c); err != nil {
		t.Fatal(err)
	}

	children := s.mustBeApproved(t, tk, id, c, s.owner)
	type edge struct{ from, to task.ID }
	edges := map[edge]bool{}
	by := activity.Actor{Kind: activity.ActorAgent, Principal: s.agent.Principal(), OnBehalfOf: s.owner.ID.Principal()}
	for i, want := range threeSubtasks() {
		v := children[i]
		if v.Task.Title.String() != want.Title || v.Task.Body.String() != want.Body || v.Key.String() != "TM-"+strconv.Itoa(i+2) {
			t.Errorf("#%d = %s %q %q, want %+v", i+1, v.Key, v.Task.Title, v.Task.Body, want)
		}
		rels, err := s.tasks.Relations(ctx, s.owner.ID, s.ws, v.Task.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rels {
			edges[edge{r.From, r.To}] = true
		}
		entriesPage, err := s.tasks.Activities(ctx, s.owner.ID, s.ws, v.Task.ID, apptask.ActivityPageRequest{})
		entries := entriesPage.Items
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range entries {
			if x.Actor != by {
				t.Errorf("#%d: actor = %+v, want the agent on behalf of the approver", i+1, x.Actor)
			}
		}
	}
	first, second, third := children[0].Task.ID, children[1].Task.ID, children[2].Task.ID
	if len(edges) != 3 || !edges[edge{first, second}] || !edges[edge{first, third}] || !edges[edge{second, third}] {
		t.Errorf("blocks = %v, want 1->2, 1->3, 2->3", edges)
	}
	if got, want := s.agentComments(t, tk), []string{proposal, s.approvedText("TM-2", "TM-3", "TM-4")}; !slices.Equal(got, want) {
		t.Errorf("comments = %q, want %q", got, want)
	}
	want := app.AgentRunChanged{WorkspaceID: s.ws, ProjectID: tk.ProjectID, TaskID: tk.ID, RunID: id}
	if got := s.events.Events(); len(got) != 1 || got[0] != want {
		t.Errorf("events = %+v, want %+v", got, want)
	}
	var runs int64
	if err := s.gdb.Table("agent_runs").Count(&runs).Error; err != nil {
		t.Fatal(err)
	}
	ready, err := s.runs.Ready(ctx, 10, 100)
	if err != nil {
		t.Fatal(err)
	}
	if runs != 1 || len(ready) != 0 {
		t.Errorf("runs = %d, ready = %v, want only the completed run", runs, ready)
	}
}

// 2 人が、どちらも提案が待っているのを見てから同時に承認しても、承認されるのは 1 人だけ。
func TestApprove_Concurrent(t *testing.T) {
	s := newSvcEnv(t)
	tk := s.newTask(t, "TM", project.VisibilityPublic)
	id, c := s.parkProposing(t, tk)
	var arrived atomic.Int64
	both := make(chan struct{})
	svc, subtasks := s.withSubtasks(func() {
		if arrived.Add(1) == 2 {
			close(both)
		}
		<-both
	})
	approve := func(by user.User) func() error {
		return func() error { return svc.ApproveProposal(context.Background(), by.ID, s.ws, id, c) }
	}

	errOwner, errAlice := race(approve(s.owner), approve(s.alice))

	winner, loser := s.owner, errAlice
	if errOwner != nil {
		winner, loser = s.alice, errOwner
	}
	if (errOwner == nil) == (errAlice == nil) || !errors.Is(loser, domain.ErrConflict) {
		t.Fatalf("owner = %v, alice = %v, want one success and one ErrConflict", errOwner, errAlice)
	}
	s.mustBeApproved(t, tk, id, c, winner)
	if got := s.agentComments(t, tk); len(got) != 2 {
		t.Errorf("comments = %q, want the proposal and 1 end comment", got)
	}
	if n := subtasks.calls.Load(); n != 2 {
		t.Errorf("CreateSubtasksAsAgent ran %d times, want 2 (a deadlock was retried)", n)
	}
}

func TestApprove_RacesReply(t *testing.T) {
	ctx := context.Background()
	t.Run("同時", func(t *testing.T) {
		s := newSvcEnv(t)
		svc, subtasks := s.withSubtasks(nil)
		body := commentBody(t, "直してください")
		for i := range 20 {
			tk := s.newTask(t, "R"+string(rune('A'+i)), project.VisibilityPublic)
			id, c := s.parkProposing(t, tk)
			commented, created := s.dispatcher.commented.Load(), subtasks.calls.Load()

			errApprove, errReply := race(
				func() error { return svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, c) },
				func() error {
					_, err := s.replyComments.Create(ctx, s.alice.ID, s.ws, tk.ID, c, true, body, nil)
					return err
				},
			)

			if errReply != nil {
				t.Fatalf("round %d: reply = %v", i, errReply)
			}
			if n, m := s.dispatcher.commented.Load()-commented, subtasks.calls.Load()-created; n != 1 || m > 1 {
				t.Fatalf("round %d: the reply ran %d times, the approval %d times (a deadlock was retried)", i, n, m)
			}
			if errApprove == nil {
				s.mustBeApproved(t, tk, id, c, s.owner)
				continue
			}
			if !errors.Is(errApprove, domain.ErrConflict) {
				t.Fatalf("round %d: approve = %v, want ErrConflict", i, errApprove)
			}
			if r := s.run(t, id); !r.State.IsRunning() {
				t.Errorf("round %d: state = %s, want running", i, r.State)
			}
			if n := len(s.children(t, tk)); n != 0 {
				t.Errorf("round %d: subtasks = %d, want 0", i, n)
			}
		}
	})
	// 待っているのを確かめた後に返信が確定しても、run を押さえてからの確かめ直しで、作ったものごと巻き戻る。
	t.Run("確かめた後の返信", func(t *testing.T) {
		s := newSvcEnv(t)
		tk := s.newTask(t, "TM", project.VisibilityPublic)
		id, c := s.parkProposing(t, tk)
		svc, subtasks := s.withSubtasks(func() { s.reply(t, s.alice, tk, c, "直してください") })

		if err := svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, c); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("approve = %v, want ErrConflict", err)
		}
		if n := subtasks.calls.Load(); n != 1 {
			t.Errorf("CreateSubtasksAsAgent ran %d times, want 1", n)
		}
		if r := s.run(t, id); !r.State.IsRunning() {
			t.Errorf("state = %s, want running", r.State)
		}
		if q := s.question(t, c); len(q.ApprovedTasks) != 0 {
			t.Errorf("question = %+v, want not approved", q)
		}
		s.mustHaveNoSubtasks(t)
		if got := s.agentComments(t, tk); len(got) != 1 {
			t.Errorf("comments = %q, want only the proposal", got)
		}
	})
}

// run が今待っている提案でなければ承認できない。直した提案は承認できる。
func TestApprove_NotAwaitingProposal(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	mustConflict := func(name string, id agentrun.ID, c comment.ID) {
		t.Helper()
		if err := s.svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, c); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("%s: err = %v, want ErrConflict", name, err)
		}
		s.mustHaveNoSubtasks(t)
	}

	asked, q := s.parkAsking(t, s.newTask(t, "QST", project.VisibilityPublic))
	mustConflict("ただの質問", asked, q)
	mustConflict("知らないコメント", asked, comment.NewID())

	canceled, c := s.parkProposing(t, s.newTask(t, "CAN", project.VisibilityPublic))
	s.cancelRun(t, canceled)
	mustConflict("中止した run", canceled, c)

	tk := s.newTask(t, "TM", project.VisibilityPublic)
	id, first := s.parkProposing(t, tk)
	mustConflict("別の run の提案", asked, first)
	s.reply(t, s.owner, tk, first, "直してください")
	mustConflict("返信の後", id, first)
	second := s.ask(t, id, proposeSubtasks("tu2", "直しました。", threeSubtasks()...))
	mustConflict("直す前の提案", id, first)

	if err := s.svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, second); err != nil {
		t.Fatal(err)
	}
	s.mustBeApproved(t, tk, id, second, s.owner)
}

func TestApprove_Permissions(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	wn, _ := workspace.NewName("B")
	other, err := s.workspaces.Create(ctx, s.owner.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	stranger := saveExecUser(t, db.NewUserRepository(s.gdb), "stranger")
	pub, pubProposal := s.parkProposing(t, s.newTask(t, "PUB", project.VisibilityPublic))
	privTask := s.newTask(t, "PRV", project.VisibilityPrivate)
	s.addParticipants(t, privTask)
	priv, privProposal := s.parkProposing(t, privTask)

	for _, x := range []struct {
		name string
		by   user.User
		ws   workspace.ID
		id   agentrun.ID
		c    comment.ID
		want error
	}{
		{"Viewer", s.viewer, s.ws, pub, pubProposal, domain.ErrForbidden},
		{"参加者でない", s.viewer, s.ws, priv, privProposal, domain.ErrNotFound},
		{"メンバーでない", stranger, s.ws, pub, pubProposal, domain.ErrNotFound},
		{"別のワークスペース", s.owner, other.ID, pub, pubProposal, domain.ErrNotFound},
	} {
		if err := s.svc.ApproveProposal(ctx, x.by.ID, x.ws, x.id, x.c); !errors.Is(err, x.want) {
			t.Errorf("%s: err = %v, want %v", x.name, err, x.want)
		}
		s.mustStillPropose(t, x.id, x.c)
	}
}

// 権限を確かめた後、子タスクを作る前に承認する人が参加者から外されたら、子タスクを残さない。
func TestApprove_ApproverLostAccess(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	tk := s.newTask(t, "PRV", project.VisibilityPrivate)
	s.addParticipants(t, tk)
	id, c := s.parkProposing(t, tk)
	svc, subtasks := s.withSubtasks(func() {
		if err := s.projects.RemoveParticipant(ctx, s.owner.ID, s.ws, tk.ProjectID, s.aliceParticipant()); err != nil {
			t.Error(err)
		}
	})

	if err := svc.ApproveProposal(ctx, s.alice.ID, s.ws, id, c); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	if n := subtasks.calls.Load(); n != 1 {
		t.Errorf("CreateSubtasksAsAgent ran %d times, want 1", n)
	}
	s.mustStillPropose(t, id, c)
}

// 終わりのコメントを書けなければ全部が巻き戻り、もう一度承認できる。
func TestApprove_RollsBack(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	tk := s.newTask(t, "TM", project.VisibilityPublic)
	id, c := s.parkProposing(t, tk)
	next := s.nextNumber(t, tk.ProjectID)
	d := s.deps
	d.Comments = failingPoster{}

	if err := appagentrun.NewService(d).ApproveProposal(ctx, s.owner.ID, s.ws, id, c); !errors.Is(err, errPost) {
		t.Errorf("err = %v, want %v", err, errPost)
	}
	s.mustStillPropose(t, id, c)
	var relations int64
	if err := s.gdb.Table("task_relations").Count(&relations).Error; err != nil {
		t.Fatal(err)
	}
	if got := s.nextNumber(t, tk.ProjectID); relations != 0 || got != next {
		t.Errorf("relations = %d, next number = %d, want 0 and %d", relations, got, next)
	}
	if got := s.events.Events(); len(got) != 0 {
		t.Errorf("events = %+v, want none", got)
	}

	if err := s.svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, c); err != nil {
		t.Fatal(err)
	}
	if v := s.mustBeApproved(t, tk, id, c, s.owner)[0]; v.Key.String() != "TM-2" {
		t.Errorf("first key = %s, want TM-2", v.Key)
	}
}

// 待つ間にタスクが変わったら、今のタスクで承認する。子タスクを作れなくなっていれば ErrConflict。
func TestApprove_ParentChanged(t *testing.T) {
	ctx := context.Background()
	t.Run("移した", func(t *testing.T) {
		s := newSvcEnv(t)
		tk := s.newTask(t, "SRC", project.VisibilityPublic)
		dest := s.newTask(t, "DST", project.VisibilityPublic)
		id, c := s.parkProposing(t, tk)
		if _, err := s.tasks.Move(ctx, s.owner.ID, s.ws, tk.ID, dest.ProjectID); err != nil {
			t.Fatal(err)
		}

		if err := s.svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, c); err != nil {
			t.Fatal(err)
		}
		for _, v := range s.mustBeApproved(t, tk, id, c, s.owner) {
			if v.Task.ProjectID != dest.ProjectID {
				t.Errorf("%s: project = %v, want the destination", v.Key, v.Task.ProjectID)
			}
		}
		want := app.AgentRunChanged{WorkspaceID: s.ws, ProjectID: dest.ProjectID, TaskID: tk.ID, RunID: id}
		if got := s.events.Events(); len(got) != 1 || got[0] != want {
			t.Errorf("events = %+v, want %+v", got, want)
		}
	})
	t.Run("子タスクになった", func(t *testing.T) {
		s := newSvcEnv(t)
		tk := s.newTask(t, "TM", project.VisibilityPublic)
		id, c := s.parkProposing(t, tk)
		parent, err := s.tasks.Create(ctx, s.owner.ID, s.ws, tk.ProjectID, apptask.NewTask{Title: mustTitle(t, "親")})
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.tasks.Update(ctx, s.owner.ID, s.ws, tk.ID, apptask.Patch{Parent: parent.Task.ID, HasParent: true, SetParent: true})
		if err != nil {
			t.Fatal(err)
		}

		if err := s.svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, c); !errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrValidation) {
			t.Errorf("err = %v, want only ErrConflict", err)
		}
		if n := len(s.children(t, tk)); n != 0 {
			t.Errorf("subtasks = %d, want 0", n)
		}
		if r := s.run(t, id); !r.AwaitsReplyTo(c) {
			t.Errorf("run = %+v, want waiting for the proposal", r)
		}
	})
	t.Run("エージェントが見られない", func(t *testing.T) {
		s := newSvcEnv(t)
		tk := s.newTask(t, "PRV", project.VisibilityPrivate)
		s.addParticipants(t, tk)
		id, c := s.parkProposing(t, tk)
		if err := s.projects.RemoveParticipant(ctx, s.owner.ID, s.ws, tk.ProjectID, s.agentParticipant()); err != nil {
			t.Fatal(err)
		}

		if err := s.svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, c); !errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want only ErrConflict", err)
		}
		s.mustStillPropose(t, id, c)
	})
}

// 依頼者が編集できなくなっていても、ほかの人は承認できる。
func TestApprove_RequesterLostAccess(t *testing.T) {
	s := newSvcEnv(t)
	tk := s.newTask(t, "TM", project.VisibilityPublic)
	id, c := s.parkProposing(t, tk)
	s.demote(t)

	if err := s.svc.ApproveProposal(context.Background(), s.owner.ID, s.ws, id, c); err != nil {
		t.Fatal(err)
	}
	s.mustBeApproved(t, tk, id, c, s.owner)
}

// 承認はモデルを呼ばないので、トークンの上限と月の予算を使い切っていても通る。
func TestApprove_IgnoresLimits(t *testing.T) {
	ctx := context.Background()
	s := newSvcEnv(t)
	tk := s.newTask(t, "TM", project.VisibilityPublic)
	id, c := s.parkProposing(t, tk)
	r := s.run(t, id).Record(agentrun.Usage{Output: agentrun.DefaultTokenLimit().Int64() + 1})
	if err := s.runs.Save(ctx, r); err != nil {
		t.Fatal(err)
	}
	s.setBudget(t, 1_000_000, 1_000_001)
	if !r.OverLimit() {
		t.Fatal("the run is not over the limit")
	}

	if err := s.svc.ApproveProposal(ctx, s.owner.ID, s.ws, id, c); err != nil {
		t.Fatal(err)
	}
	s.mustBeApproved(t, tk, id, c, s.owner)
}
