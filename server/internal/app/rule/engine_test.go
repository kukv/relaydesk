package apprule_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// applied はフェイクの ApplyAutomation が変えた 1 回分。
type applied struct {
	Rule uuid.UUID
	Task task.ID
}

// fakeTasks はルールの書き込みの経路のフェイク。タスクが無い・別のプロジェクトなら、build を呼ばず (false, nil)。
type fakeTasks struct {
	tasks    map[task.ID]task.Task
	children map[task.ID][]task.ID
	fail     map[task.ID]error
	calls    []applied
}

func (f *fakeTasks) ApplyAutomation(ctx context.Context, ws workspace.ID, pid project.ID, by activity.Actor, id task.ID,
	build func(cur task.Task) (apptask.Patch, bool, error),
) (bool, error) {
	if err := f.fail[id]; err != nil {
		return false, err
	}
	cur, ok := f.tasks[id]
	if !ok || cur.WorkspaceID != ws || cur.ProjectID != pid {
		return false, nil
	}
	p, ok, err := build(cur)
	if err != nil || !ok {
		return false, err
	}
	if p.SetStatus {
		cur.StatusID = p.Status
	}
	if p.SetLabels {
		cur.Labels = p.Labels
	}
	if p.SetAssignees {
		cur.Assignees = p.Assignees
	}
	f.tasks[id] = cur
	f.calls = append(f.calls, applied{Rule: by.RuleID, Task: id})
	return true, nil
}

func (f *fakeTasks) ChildIDs(_ context.Context, _ access.ProjectScope, id task.ID, limit int) ([]task.ID, error) {
	ids := f.children[id]
	return slices.Clone(ids[:min(limit, len(ids))]), nil
}

type fakeComments struct{ posted []applied }

func (f *fakeComments) PostAutomation(ctx context.Context, _ workspace.ID, _ project.ID, r uuid.UUID, id task.ID, _ comment.Body) (bool, error) {
	f.posted = append(f.posted, applied{Rule: r, Task: id})
	return true, nil
}

// savepointTx はフェイクの TxRunner に、何も巻き戻さない InSavepoint を足したもの。
type savepointTx struct{ app.TxRunner }

func (savepointTx) InSavepoint(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type engineEnv struct {
	env
	engine   *apprule.Engine
	tasks    *fakeTasks
	comments *fakeComments
	set      status.Set
}

func newEngineEnv(t *testing.T) engineEnv {
	t.Helper()
	e := engineEnv{env: newEnv(t), tasks: &fakeTasks{tasks: map[task.ID]task.Task{}, children: map[task.ID][]task.ID{}, fail: map[task.ID]error{}}, comments: &fakeComments{}}
	set, err := e.statuses.LoadSet(context.Background(), e.scope())
	if err != nil {
		t.Fatal(err)
	}
	e.set = set
	e.engine = apprule.NewEngine(apprule.EngineDeps{
		Repo: e.rules, Tx: savepointTx{e.wsRepo.Tx()}, Scopes: e.projects, Tasks: e.tasks, Comments: e.comments,
		Statuses: e.statuses, Labels: e.labels, Properties: e.properties, Members: e.wsRepo, Teams: e.teams, Now: time.Now,
	})
	return e
}

func (e engineEnv) status(t *testing.T, name string) status.Status {
	t.Helper()
	for _, s := range e.set.Statuses {
		if s.Name.String() == name {
			return s
		}
	}
	t.Fatalf("no status %q", name)
	return status.Status{}
}

// task は公開プロジェクトのタスクをフェイクに置く。
func (e engineEnv) task(t *testing.T, statusName string) task.Task {
	t.Helper()
	tk := task.Task{ID: task.NewID(), WorkspaceID: e.ws, ProjectID: e.pub.ID, StatusID: e.status(t, statusName).ID}
	e.tasks.tasks[tk.ID] = tk
	return tk
}

// addRule はルールを層の末尾に足す。
func (e engineEnv) addRule(t *testing.T, scope rule.Scope, trigger rule.Trigger, conds []rule.Condition, actions ...rule.Action) rule.Rule {
	t.Helper()
	r, err := e.rules.Create(context.Background(), rule.Rule{
		ID: rule.NewID(), WorkspaceID: e.ws, Scope: scope, Name: mustRuleName(t, "r"), Enabled: true,
		Trigger: trigger, Conditions: conds, Actions: actions,
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func addLabel(l label.Label) rule.Action {
	return rule.Action{Kind: rule.ActionAddLabel, Target: rule.TargetSelf, Label: l.ID}
}

func (e engineEnv) runs(t *testing.T, r rule.Rule) []rule.Run {
	t.Helper()
	views, err := e.rules.Runs(context.Background(), e.scope(), r.ID, rule.RunID{}, false, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]rule.Run, 0, len(views))
	for _, v := range views {
		out = append(out, v.Run)
	}
	return out
}

// outcomes はルール r の記録の結果を新しい順に返す。
func (e engineEnv) outcomes(t *testing.T, r rule.Rule) []rule.RunOutcome {
	t.Helper()
	var out []rule.RunOutcome
	for _, run := range e.runs(t, r) {
		out = append(out, run.Outcome)
	}
	return out
}

func (e engineEnv) created(tk task.Task) occurrence.Occurrence {
	return occurrence.New(occurrence.KindTaskCreated, tk, github.PullRequestCounts{}, activity.ByPrincipal(e.owner.ID.Principal()), nil, time.Now())
}

var onCreate = rule.Trigger{Kind: rule.TriggerTaskCreated}

// ルールはワークスペースの層 → プロジェクトの層の順に、それぞれ並び順に動く(作った順ではない)。
func TestEngine_OrderWorkspaceThenProject(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	tk := e.task(t, "ToDo")
	pr := e.addRule(t, rule.ProjectScope(e.pub.ID), onCreate, nil, addLabel(e.label(t, "p")))
	w1 := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(e.label(t, "w1")))
	w2 := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(e.label(t, "w2")))
	w1.Position, w2.Position = w2.Position, w1.Position
	for _, r := range []rule.Rule{w1, w2} {
		if err := e.rules.Save(ctx, e.scope(), r); err != nil {
			t.Fatal(err)
		}
	}

	if err := e.engine.Handle(ctx, e.created(tk)); err != nil {
		t.Fatal(err)
	}

	var got []uuid.UUID
	for _, c := range e.tasks.calls {
		got = append(got, c.Rule)
	}
	want := []uuid.UUID{uuid.UUID(w2.ID), uuid.UUID(w1.ID), uuid.UUID(pr.ID)}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	for _, r := range []rule.Rule{w1, w2, pr} {
		if got := e.outcomes(t, r); !slices.Equal(got, []rule.RunOutcome{rule.OutcomeApplied}) {
			t.Errorf("rule %v outcomes = %v, want [applied]", r.ID, got)
		}
	}
}

// 条件は出来事の写しで判定し、今のタスクの値を見ない。
func TestEngine_ConditionUsesSnapshot(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	tk := e.task(t, "ToDo")
	o := e.created(tk) // 写しのステータスは ToDo
	cur := e.tasks.tasks[tk.ID]
	cur.StatusID = e.status(t, "In Progress").ID // 今のタスクはもう In Progress
	e.tasks.tasks[tk.ID] = cur
	statusIs := func(name string) []rule.Condition {
		return []rule.Condition{{Kind: rule.ConditionStatus, Op: rule.OpEq, Status: rule.ByStatus(e.status(t, name).ID)}}
	}
	todo := e.addRule(t, rule.WorkspaceScope(), onCreate, statusIs("ToDo"), addLabel(e.label(t, "a")))
	doing := e.addRule(t, rule.WorkspaceScope(), onCreate, statusIs("In Progress"), addLabel(e.label(t, "b")))

	if err := e.engine.Handle(ctx, o); err != nil {
		t.Fatal(err)
	}

	want := []applied{{Rule: uuid.UUID(todo.ID), Task: tk.ID}}
	if !reflect.DeepEqual(e.tasks.calls, want) {
		t.Errorf("calls = %+v, want %+v", e.tasks.calls, want)
	}
	if got := e.outcomes(t, doing); len(got) != 0 {
		t.Errorf("unmatched rule has runs %v, want none", got)
	}
}

// 参照先が消えたルールは broken を記録して何もせず、ほかのルールは動く。条件の参照先が消えても、当たらないことに
// せず broken を記録する。
func TestEngine_BrokenRuleSkipped(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	tk := e.task(t, "ToDo")
	gone := e.label(t, "gone")
	gone2 := e.label(t, "gone2")
	brokenAction := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(gone))
	brokenCond := e.addRule(t, rule.WorkspaceScope(), onCreate,
		[]rule.Condition{{Kind: rule.ConditionLabel, Op: rule.OpContains, Label: gone2.ID}}, addLabel(e.label(t, "x")))
	ok := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(e.label(t, "ok")))
	for _, l := range []label.Label{gone, gone2} {
		if err := e.labels.Delete(ctx, e.scope(), l.ID); err != nil {
			t.Fatal(err)
		}
	}

	if err := e.engine.Handle(ctx, e.created(tk)); err != nil {
		t.Fatal(err)
	}

	for _, r := range []rule.Rule{brokenAction, brokenCond} {
		runs := e.runs(t, r)
		if len(runs) != 1 || !runs[0].Outcome.IsBroken() || runs[0].Detail != "使っているラベルが削除されました" {
			t.Errorf("broken rule runs = %+v, want one broken with the Japanese text for missing_label", runs)
		}
	}
	if got := e.outcomes(t, ok); !slices.Equal(got, []rule.RunOutcome{rule.OutcomeApplied}) {
		t.Errorf("ok rule outcomes = %v, want [applied]", got)
	}
	if len(e.tasks.calls) != 1 || e.tasks.calls[0].Rule != uuid.UUID(ok.ID) {
		t.Errorf("calls = %+v, want only the ok rule", e.tasks.calls)
	}
}

// プロジェクトで使っていないプロパティを使うルールは skipped で、何もしない。プロジェクトで選べば動く。
func TestEngine_UnusedPropertySkipped(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	tk := e.task(t, "ToDo")
	name, _ := property.NewName("メモ")
	def, err := property.CreateShared(e.scope(), name, property.TypeText, nil)
	if err != nil {
		t.Fatal(err)
	}
	if def, err = e.properties.Create(ctx, def); err != nil {
		t.Fatal(err)
	}
	setMemo := rule.Action{Kind: rule.ActionSetProperty, Target: rule.TargetSelf, Property: def.ID, Value: json.RawMessage(`"x"`)}
	r := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, setMemo)
	// 条件が成り立たないルールは、使っていないプロパティを使っていても記録しない。
	unmatched := e.addRule(t, rule.WorkspaceScope(), onCreate,
		[]rule.Condition{{Kind: rule.ConditionLabel, Op: rule.OpContains, Label: e.label(t, "none").ID}}, setMemo)

	if err := e.engine.Handle(ctx, e.created(tk)); err != nil {
		t.Fatal(err)
	}
	runs := e.runs(t, r)
	if len(runs) != 1 || !runs[0].Outcome.IsSkipped() || runs[0].Detail != "このプロジェクトで使っていないプロパティを使っています" {
		t.Errorf("runs = %+v, want one skipped with the Japanese detail", runs)
	}
	if got := e.outcomes(t, unmatched); len(got) != 0 {
		t.Errorf("unmatched rule outcomes = %v, want none", got)
	}
	if len(e.tasks.calls) != 0 {
		t.Errorf("calls = %+v, want none", e.tasks.calls)
	}

	ps := access.GrantProject(e.scope(), uuid.UUID(e.pub.ID), access.ProjectRoleOwner)
	if err := e.properties.SaveSelection(ctx, ps, []property.ID{def.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.engine.Handle(ctx, e.created(tk)); err != nil {
		t.Fatal(err)
	}
	if got := e.outcomes(t, r); !slices.Equal(got, []rule.RunOutcome{rule.OutcomeApplied, rule.OutcomeSkipped}) {
		t.Errorf("outcomes after selecting = %v, want [applied skipped]", got)
	}
}

// 段数 1 以上の出来事(ルールが起こした変更でも出来事を作っていたときに、送信箱や JetStream に残ったもの)では、
// 当たるはずのルールも評価せず、記録も残さない。Fail に渡しても failed を記録しない。
func TestEngine_IgnoresOldRuleOccurrence(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	tk := e.task(t, "ToDo")
	hit := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(e.label(t, "a")))
	o := e.created(tk)
	o.Actor, o.Depth = activity.ByRule(uuid.New()), 1

	if err := e.engine.Handle(ctx, o); err != nil {
		t.Fatal(err)
	}
	o.ID = occurrence.NewID()
	if err := e.engine.Fail(ctx, o, errors.New("ERROR: deadlock detected (SQLSTATE 40P01)")); err != nil {
		t.Fatal(err)
	}

	if len(e.tasks.calls) != 0 {
		t.Errorf("calls = %+v, want none", e.tasks.calls)
	}
	if got := e.outcomes(t, hit); len(got) != 0 {
		t.Errorf("outcomes = %v, want none", got)
	}
}

// 同じ出来事の 2 回目は何もしない。
func TestEngine_SecondDeliveryIsNoop(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	tk := e.task(t, "ToDo")
	r := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, rule.Action{Kind: rule.ActionPostComment, Target: rule.TargetSelf})
	o := e.created(tk)

	for range 2 {
		if err := e.engine.Handle(ctx, o); err != nil {
			t.Fatal(err)
		}
	}

	if len(e.comments.posted) != 1 {
		t.Errorf("posted = %+v, want 1", e.comments.posted)
	}
	if got := e.outcomes(t, r); !slices.Equal(got, []rule.RunOutcome{rule.OutcomeApplied}) {
		t.Errorf("outcomes = %v, want [applied]", got)
	}
}

// 変わらなければ no_change、タスクが消えていれば skipped。
func TestEngine_NoChangeAndGoneTask(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	tk := e.task(t, "ToDo")
	r := e.addRule(t, rule.WorkspaceScope(), onCreate, nil,
		rule.Action{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByCategory(status.CategoryNotStarted)})

	if err := e.engine.Handle(ctx, e.created(tk)); err != nil {
		t.Fatal(err)
	}
	delete(e.tasks.tasks, tk.ID)
	if err := e.engine.Handle(ctx, e.created(tk)); err != nil {
		t.Fatal(err)
	}

	if got := e.outcomes(t, r); !slices.Equal(got, []rule.RunOutcome{rule.OutcomeSkipped, rule.OutcomeNoChange}) {
		t.Errorf("outcomes = %v, want [skipped no_change]", got)
	}
	if runs := e.runs(t, r); len(runs) != 2 || runs[0].Detail != "タスクが削除されたか、別のプロジェクトへ移されました" {
		t.Errorf("runs = %+v, want the skipped run to have the Japanese detail", runs)
	}
}

// ルールを当てるときのドメインエラーは、そのルールに failed を記録して次のルールへ進む。それ以外のエラーは出来事ごと
// 失敗させる(再試行させる)。プロジェクトが無ければ何もしない。
func TestEngine_ApplyErrors(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	parent, child := e.task(t, "ToDo"), e.task(t, "ToDo")
	e.tasks.children[parent.ID] = []task.ID{child.ID}
	e.tasks.fail[child.ID] = fmt.Errorf("%w: cannot see the project", domain.ErrValidation)
	failing := e.addRule(t, rule.WorkspaceScope(), onCreate, nil,
		rule.Action{Kind: rule.ActionAddLabel, Target: rule.TargetChildren, Label: e.label(t, "c").ID})
	ok := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(e.label(t, "ok")))

	if err := e.engine.Handle(ctx, e.created(parent)); err != nil {
		t.Fatal(err)
	}
	runs := e.runs(t, failing)
	if len(runs) != 1 || !runs[0].Outcome.IsFailed() || runs[0].Detail != "ルールの設定がこのタスクに当てられませんでした" {
		t.Errorf("failing rule runs = %+v, want one failed with the fixed message for ErrValidation", runs)
	}
	if got := e.outcomes(t, ok); !slices.Equal(got, []rule.RunOutcome{rule.OutcomeApplied}) {
		t.Errorf("ok rule outcomes = %v, want [applied]", got)
	}

	boom := errors.New("connection reset")
	e.tasks.fail[child.ID] = boom
	if err := e.engine.Handle(ctx, e.created(parent)); !errors.Is(err, boom) {
		t.Errorf("non-domain error: err = %v, want %v", err, boom)
	}

	gone := e.created(parent)
	gone.ProjectID = project.NewID()
	if err := e.engine.Handle(ctx, gone); err != nil {
		t.Errorf("gone project: err = %v, want nil", err)
	}
}

// Fail は Handle なら当てたはずのルールそれぞれに failed(理由は固定の文言で、cause の文は残さない)を記録し、処理済みに
// する。当たらないルール・壊れたルールは記録しない。
func TestEngine_Fail_RecordsFailed(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	tk := e.task(t, "ToDo")
	hit := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(e.label(t, "a")))
	miss := e.addRule(t, rule.WorkspaceScope(), rule.Trigger{Kind: rule.TriggerCommentAdded}, nil, addLabel(e.label(t, "b")))
	gone := e.label(t, "gone")
	broken := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(gone))
	if err := e.labels.Delete(ctx, e.scope(), gone.ID); err != nil {
		t.Fatal(err)
	}
	o := e.created(tk)

	if err := e.engine.Fail(ctx, o, errors.New("ERROR: deadlock detected (SQLSTATE 40P01)")); err != nil {
		t.Fatal(err)
	}

	runs := e.runs(t, hit)
	if len(runs) != 1 || !runs[0].Outcome.IsFailed() || runs[0].Detail != "内部のエラーで失敗しました" || runs[0].OccurrenceID != o.ID {
		t.Errorf("runs = %+v, want one failed with the fixed message", runs)
	}
	for _, r := range []rule.Rule{miss, broken} {
		if got := e.outcomes(t, r); len(got) != 0 {
			t.Errorf("rule %v outcomes = %v, want none", r.ID, got)
		}
	}
	if len(e.tasks.calls) != 0 {
		t.Errorf("calls = %+v, want none", e.tasks.calls)
	}
	// 処理済みなので、後から届いても何もしない。
	if err := e.engine.Handle(ctx, o); err != nil {
		t.Fatal(err)
	}
	if len(e.tasks.calls) != 0 || len(e.runs(t, hit)) != 1 {
		t.Errorf("Handle after Fail changed something: calls = %+v", e.tasks.calls)
	}
}

// 既定のルール 2 は、マージの出来事の写しで紐づいた PR がすべてマージ済みのときだけ、タスクを done の分類にする。
func TestEngine_DefaultRule2_NeedsAllMerged(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	seed := rule.DefaultRules(e.ws)[2]
	if seed.Key != rule.SeedPullRequestMerged {
		t.Fatalf("seed = %q", seed.Key)
	}
	r, err := e.rules.Create(ctx, seed.Rule)
	if err != nil {
		t.Fatal(err)
	}
	tk := e.task(t, "In Review")

	half := occurrence.NewPullRequest(occurrence.KindPullRequestMerged, tk, "", github.PullRequestCounts{Open: 1, Merged: 1}, time.Now())
	if err := e.engine.Handle(ctx, half); err != nil {
		t.Fatal(err)
	}
	if len(e.tasks.calls) != 0 || e.tasks.tasks[tk.ID].StatusID != e.status(t, "In Review").ID {
		t.Fatalf("1 of 2 merged changed the task: calls = %+v", e.tasks.calls)
	}

	all := occurrence.NewPullRequest(occurrence.KindPullRequestMerged, tk, "", github.PullRequestCounts{Merged: 2}, time.Now())
	if err := e.engine.Handle(ctx, all); err != nil {
		t.Fatal(err)
	}
	want := []applied{{Rule: uuid.UUID(r.ID), Task: tk.ID}}
	if !reflect.DeepEqual(e.tasks.calls, want) {
		t.Errorf("calls = %+v, want %+v", e.tasks.calls, want)
	}
	if got := e.tasks.tasks[tk.ID].StatusID; got != e.status(t, "Done").ID {
		t.Errorf("status = %v, want Done", got)
	}
}

// 出来事 1 件で当てる数の上限に収まらないルールは、1 つも当てずに failed を理由付きで記録する。残りに収まる後ろの
// ルールは動く。
func TestEngine_EffectLimit(t *testing.T) {
	ctx := context.Background()
	e := newEngineEnv(t)
	parent := e.task(t, "ToDo")
	const children = rule.MaxEffectsPerOccurrence - 1
	for range children {
		e.tasks.children[parent.ID] = append(e.tasks.children[parent.ID], e.task(t, "ToDo").ID)
	}
	toChildren := func(name string) rule.Action {
		return rule.Action{Kind: rule.ActionAddLabel, Target: rule.TargetChildren, Label: e.label(t, name).ID}
	}
	tooMany := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(e.label(t, "a")), addLabel(e.label(t, "b")), toChildren("c"))
	fits := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, toChildren("d"))
	rest := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(e.label(t, "e")))
	full := e.addRule(t, rule.WorkspaceScope(), onCreate, nil, addLabel(e.label(t, "f")))

	if err := e.engine.Handle(ctx, e.created(parent)); err != nil {
		t.Fatal(err)
	}

	for _, r := range []rule.Rule{tooMany, full} {
		runs := e.runs(t, r)
		if len(runs) != 1 || !runs[0].Outcome.IsFailed() || runs[0].Detail != "1 つのきっかけで、ほかのルールと合わせて行える操作の上限(200 件)を超えるため、何も変更しませんでした" {
			t.Errorf("over-limit rule runs = %+v, want one failed with the limit message", runs)
		}
	}
	for _, r := range []rule.Rule{fits, rest} {
		if got := e.outcomes(t, r); !slices.Equal(got, []rule.RunOutcome{rule.OutcomeApplied}) {
			t.Errorf("rule within the limit outcomes = %v, want [applied]", got)
		}
	}
	if len(e.tasks.calls) != rule.MaxEffectsPerOccurrence {
		t.Errorf("calls = %d, want %d", len(e.tasks.calls), rule.MaxEffectsPerOccurrence)
	}
}
