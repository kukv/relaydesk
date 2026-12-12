package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func mustRuleName(t *testing.T, raw string) rule.Name {
	t.Helper()
	n, err := rule.NewName(raw)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// fullRule はトリガー・条件・アクションのすべての形(StatusRef の両方の形、配列の値を含む)を持つルール。保存先は
// カタログを見ないので、参照先は実在しなくてよい。
func fullRule(t *testing.T, ws workspace.ID, s rule.Scope) rule.Rule {
	t.Helper()
	body, err := comment.NewBody("自動で書いた")
	if err != nil {
		t.Fatal(err)
	}
	opt1, opt2 := uuid.New(), uuid.New()
	multi, _ := json.Marshal([]string{opt1.String(), opt2.String()})
	return rule.Rule{
		ID: rule.NewID(), WorkspaceID: ws, Scope: s, Name: mustRuleName(t, "全部入り"), Enabled: true,
		Trigger: rule.Trigger{
			Kind: rule.TriggerStatusChanged, From: rule.ByStatus(status.NewID()), HasFrom: true,
			To: rule.ByCategory(status.CategoryDone), HasTo: true,
		},
		Conditions: []rule.Condition{
			{Kind: rule.ConditionStatus, Op: rule.OpNeq, Status: rule.ByCategory(status.CategoryCanceled)},
			{Kind: rule.ConditionStatus, Op: rule.OpEq, Status: rule.ByStatus(status.NewID())},
			{Kind: rule.ConditionLabel, Op: rule.OpContains, Label: label.NewID()},
			{Kind: rule.ConditionProperty, Op: rule.OpEq, Property: property.NewID(), Value: multi},
			{Kind: rule.ConditionProperty, Op: rule.OpEmpty, Property: property.NewID()},
			{Kind: rule.ConditionIsSubtask, Subtask: true},
		},
		Actions: []rule.Action{
			{Kind: rule.ActionSetStatus, Target: rule.TargetChildren, Status: rule.ByCategory(status.CategoryCanceled)},
			{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByStatus(status.NewID())},
			{Kind: rule.ActionSetProperty, Target: rule.TargetSelf, Property: property.NewID(), Value: json.RawMessage(`{"a":[1,2]}`)},
			{Kind: rule.ActionAddLabel, Target: rule.TargetSelf, Label: label.NewID()},
			{Kind: rule.ActionRemoveAssignee, Target: rule.TargetSelf, Assignee: task.Assignee{Kind: task.AssigneeTeam, ID: uuid.New()}},
			{Kind: rule.ActionPostComment, Target: rule.TargetSelf, Body: body},
		},
	}
}

// トリガー・条件・アクション(StatusRef の両方の形、配列の値)を保存して読むと同じになる。is_subtask の演算子は使わない
// ので保存せず、どんな値が来ても読み込みは失敗しない。
func TestRuleRepository_RoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewRuleRepository(f.gdb)
	ws := workspace.ID(f.a.WorkspaceID())

	r := fullRule(t, ws, rule.WorkspaceScope())
	r.Trigger = rule.Trigger{Kind: rule.TriggerTaskUpdated, Fields: []activity.Field{activity.FieldStatus, activity.FieldLabels}}
	stored := r
	stored.Conditions = append([]rule.Condition(nil), r.Conditions...)
	stored.Conditions[5].Op = "garbage"
	if _, err := repo.Create(ctx, stored); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Find(ctx, f.a, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, r) {
		t.Errorf("round trip:\n got %+v\nwant %+v", got, r)
	}

	pr := fullRule(t, ws, rule.ProjectScope(f.pub.ID))
	pr, err = repo.Create(ctx, pr)
	if err != nil {
		t.Fatal(err)
	}
	list, err := repo.ListProject(ctx, ownerScope(f.pub, f.a))
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0], pr) {
		t.Errorf("project round trip: %+v, %v\nwant %+v", list, err, pr)
	}

	// 上書きでも同じ。層は変わらない。
	pr.Name, pr.Enabled = mustRuleName(t, "改名"), false
	pr.Conditions = []rule.Condition{}
	if err := repo.Save(ctx, f.a, pr); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.Find(ctx, f.a, pr.ID); err != nil || !reflect.DeepEqual(got, pr) {
		t.Errorf("after save: %+v, %v\nwant %+v", got, err, pr)
	}
	// 別のワークスペースのスコープでは読めず、上書き・削除もできない。
	if _, err := repo.Find(ctx, f.b, r.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace find: %v, want ErrNotFound", err)
	}
	if err := repo.Save(ctx, f.b, r); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace save: %v, want ErrNotFound", err)
	}
	if err := repo.Delete(ctx, f.b, r.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other workspace delete: %v, want ErrNotFound", err)
	}
}

// PR のトリガー(レビューの結果の指定つき)と条件 all_pull_requests_merged は、保存して読むと同じになる。
// all_pull_requests_merged の演算子は使わないので保存しない。
func TestRuleRepository_PullRequestRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewRuleRepository(f.gdb)
	ws := workspace.ID(f.a.WorkspaceID())
	for _, tr := range []rule.Trigger{
		{Kind: rule.TriggerPullRequestOpened},
		{Kind: rule.TriggerPullRequestMerged},
		{Kind: rule.TriggerPullRequestClosed},
		{Kind: rule.TriggerPullRequestReviewed},
		{Kind: rule.TriggerPullRequestReviewed, Review: rule.ReviewFilterApproved},
		{Kind: rule.TriggerPullRequestReviewed, Review: rule.ReviewFilterChangesRequested},
	} {
		r := fullRule(t, ws, rule.WorkspaceScope())
		r.Trigger = tr
		r.Conditions = []rule.Condition{{Kind: rule.ConditionAllPullRequestsMerged}}
		stored := r
		stored.Conditions = []rule.Condition{{Kind: rule.ConditionAllPullRequestsMerged, Op: "garbage"}}
		if _, err := repo.Create(ctx, stored); err != nil {
			t.Fatal(err)
		}
		got, err := repo.Find(ctx, f.a, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		r.Position = got.Position
		if !reflect.DeepEqual(got, r) {
			t.Errorf("round trip:\n got %+v\nwant %+v", got, r)
		}
	}
}

// 層ごとに末尾に並び、有効なものだけの一覧は並び順に、有効なルールだけを返す。
func TestRuleRepository_LayersAndEnabled(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewRuleRepository(f.gdb)
	ws := workspace.ID(f.a.WorkspaceID())
	create := func(s rule.Scope, enabled bool) rule.Rule {
		r := fullRule(t, ws, s)
		r.Enabled = enabled
		r, err := repo.Create(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	w0, w1 := create(rule.WorkspaceScope(), true), create(rule.WorkspaceScope(), false)
	p0, p1 := create(rule.ProjectScope(f.pub.ID), false), create(rule.ProjectScope(f.pub.ID), true)
	if w0.Position != 0 || w1.Position != 1 || p0.Position != 0 || p1.Position != 1 {
		t.Errorf("positions: %d %d %d %d", w0.Position, w1.Position, p0.Position, p1.Position)
	}
	ids := func(rs []rule.Rule, err error) []rule.ID {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out := []rule.ID{}
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return out
	}
	if got := ids(repo.ListWorkspace(ctx, f.a)); !reflect.DeepEqual(got, []rule.ID{w0.ID, w1.ID}) {
		t.Errorf("workspace layer = %v", got)
	}
	if got := ids(repo.EnabledWorkspaceRules(ctx, ws)); !reflect.DeepEqual(got, []rule.ID{w0.ID}) {
		t.Errorf("enabled workspace rules = %v", got)
	}
	if got := ids(repo.EnabledProjectRules(ctx, ws, f.pub.ID)); !reflect.DeepEqual(got, []rule.ID{p1.ID}) {
		t.Errorf("enabled project rules = %v", got)
	}
	if got := ids(repo.EnabledProjectRules(ctx, ws, f.priv.ID)); len(got) != 0 {
		t.Errorf("enabled rules of another project = %v", got)
	}
	// 有効なルールは作った順(ID 順)ではなく並び順に返す。
	w0.Position, w1.Position, w1.Enabled = 1, 0, true
	for _, r := range []rule.Rule{w0, w1} {
		if err := repo.Save(ctx, f.a, r); err != nil {
			t.Fatal(err)
		}
	}
	if got := ids(repo.EnabledWorkspaceRules(ctx, ws)); !reflect.DeepEqual(got, []rule.ID{w1.ID, w0.ID}) {
		t.Errorf("enabled workspace rules after reorder = %v, want position order", got)
	}
}

func TestRuleRepository_MarkProcessed(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewRuleRepository(f.gdb)
	id := occurrence.NewID()
	old := time.Now().Add(-8 * 24 * time.Hour)
	if first, err := repo.MarkProcessed(ctx, id, old); err != nil || !first {
		t.Fatalf("first mark = %v, %v, want true", first, err)
	}
	if first, err := repo.MarkProcessed(ctx, id, time.Now()); err != nil || first {
		t.Errorf("second mark = %v, %v, want false", first, err)
	}
	if n, err := repo.PurgeProcessed(ctx, time.Now().Add(-7*24*time.Hour)); err != nil || n != 1 {
		t.Errorf("purge = %d, %v, want 1", n, err)
	}
	if first, err := repo.MarkProcessed(ctx, id, time.Now()); err != nil || !first {
		t.Errorf("mark after purge = %v, %v, want true", first, err)
	}
}

func (f taskFixture) appendRun(t *testing.T, repo *db.RuleRepository, r rule.Rule, tk task.Task, at time.Time) rule.Run {
	t.Helper()
	o := occurrence.Occurrence{ID: occurrence.NewID(), TaskID: tk.ID}
	run := rule.NewRun(r, o, rule.OutcomeApplied, "", at)
	if err := repo.AppendRun(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	return run
}

// 実行の記録は、見る人が見られるプロジェクトのタスクのものだけを新しい順に返す。before で続きを引け、タスクの今の
// キーが付く。古い記録は掃除で消える。
func TestRuleRepository_RunsFilteredByVisibility(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewRuleRepository(f.gdb)
	r, err := repo.Create(ctx, fullRule(t, workspace.ID(f.a.WorkspaceID()), rule.WorkspaceScope()))
	if err != nil {
		t.Fatal(err)
	}
	pubTask, privTask := f.newTask(t, f.pub, 1, "公開"), f.newTask(t, f.priv, 1, "非公開")
	f.save(t, f.pub, pubTask)
	f.save(t, f.priv, privTask)
	now := time.Now()
	old := f.appendRun(t, repo, r, pubTask, now.Add(-31*24*time.Hour))
	priv := f.appendRun(t, repo, r, privTask, now)
	pub := f.appendRun(t, repo, r, pubTask, now)

	runIDs := func(scope access.WorkspaceScope, before rule.RunID, hasBefore bool, limit int) []rule.RunID {
		t.Helper()
		vs, err := repo.Runs(ctx, scope, r.ID, before, hasBefore, limit)
		if err != nil {
			t.Fatal(err)
		}
		out := []rule.RunID{}
		for _, v := range vs {
			out = append(out, v.Run.ID)
		}
		return out
	}
	// alice は priv のオーナー、bob はワークスペースのメンバーだが priv の参加者でない。
	bob := access.GrantWorkspace(f.a.WorkspaceID(), f.bob.ID.Principal(), access.RoleMember)
	if got := runIDs(f.a, rule.RunID{}, false, 50); !reflect.DeepEqual(got, []rule.RunID{pub.ID, priv.ID, old.ID}) {
		t.Errorf("owner runs = %v", got)
	}
	if got := runIDs(bob, rule.RunID{}, false, 50); !reflect.DeepEqual(got, []rule.RunID{pub.ID, old.ID}) {
		t.Errorf("non-participant runs = %v, want only the public task's", got)
	}
	if got := runIDs(f.a, pub.ID, true, 1); !reflect.DeepEqual(got, []rule.RunID{priv.ID}) {
		t.Errorf("before = %v", got)
	}
	vs, err := repo.Runs(ctx, f.a, r.ID, rule.RunID{}, false, 1)
	if err != nil || len(vs) != 1 || vs[0].TaskKey.String() != "PUB-1" || vs[0].Run.TaskID != pubTask.ID || !vs[0].Run.Outcome.IsApplied() {
		t.Errorf("run view = %+v, %v", vs, err)
	}
	if got := runIDs(f.b, rule.RunID{}, false, 50); len(got) != 0 {
		t.Errorf("other workspace runs = %v", got)
	}
	if n, err := repo.PurgeRuns(ctx, now.Add(-30*24*time.Hour)); err != nil || n != 1 {
		t.Errorf("purge = %d, %v, want 1", n, err)
	}
	if got := runIDs(f.a, rule.RunID{}, false, 50); !reflect.DeepEqual(got, []rule.RunID{pub.ID, priv.ID}) {
		t.Errorf("runs after purge = %v", got)
	}
	// ルールを消すと記録も消える。
	if err := repo.Delete(ctx, f.a, r.ID); err != nil {
		t.Fatal(err)
	}
	if got := runIDs(f.a, rule.RunID{}, false, 50); len(got) != 0 {
		t.Errorf("runs after rule delete = %v", got)
	}
}

// 見られないプロジェクトのルールは、ID で読んでも無いルールと同じ ErrNotFound。
func TestRuleRepository_FindHidesInvisibleProjects(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewRuleRepository(f.gdb)
	r, err := repo.Create(ctx, fullRule(t, workspace.ID(f.a.WorkspaceID()), rule.ProjectScope(f.priv.ID)))
	if err != nil {
		t.Fatal(err)
	}
	bob := access.GrantWorkspace(f.a.WorkspaceID(), f.bob.ID.Principal(), access.RoleAdmin)
	if _, err := repo.Find(ctx, bob, r.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("non-participant find: %v, want ErrNotFound", err)
	}
	if _, err := repo.Find(ctx, f.a, r.ID); err != nil {
		t.Errorf("owner find: %v", err)
	}
}

func TestRuleRepository_TaskDeleteRemovesRuns(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewRuleRepository(f.gdb)
	r, err := repo.Create(ctx, fullRule(t, workspace.ID(f.a.WorkspaceID()), rule.WorkspaceScope()))
	if err != nil {
		t.Fatal(err)
	}
	gone, kept := f.newTask(t, f.pub, 1, "消す"), f.newTask(t, f.pub, 2, "残す")
	f.save(t, f.pub, gone)
	f.save(t, f.pub, kept)
	f.appendRun(t, repo, r, gone, time.Now())
	keptRun := f.appendRun(t, repo, r, kept, time.Now())
	if err := f.tasks.Delete(ctx, ownerScope(f.pub, f.a), gone.ID); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := f.gdb.Table("rule_runs").Where("task_id = ?", uuid.UUID(gone.ID)).Count(&n).Error; err != nil || n != 0 {
		t.Errorf("runs of the deleted task = %d, %v, want 0", n, err)
	}
	vs, err := repo.Runs(ctx, f.a, r.ID, rule.RunID{}, false, 50)
	if err != nil || len(vs) != 1 || vs[0].Run.ID != keptRun.ID {
		t.Errorf("remaining runs = %+v, %v", vs, err)
	}
}

// 既定のルールは印が無いときだけ入り、印は消したルールの後も残る。印の無いワークスペースだけを返す。
func TestRuleRepository_Seeds(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewRuleRepository(f.gdb)
	a, b := workspace.ID(f.a.WorkspaceID()), workspace.ID(f.b.WorkspaceID())
	seed := rule.DefaultRules(a)[0]
	existing, err := repo.Create(ctx, fullRule(t, a, rule.WorkspaceScope()))
	if err != nil {
		t.Fatal(err)
	}
	if first, err := repo.InsertSeed(ctx, a, seed); err != nil || !first {
		t.Fatalf("first seed = %v, %v", first, err)
	}
	again := rule.DefaultRules(a)[0]
	if first, err := repo.InsertSeed(ctx, a, again); err != nil || first {
		t.Errorf("second seed = %v, %v, want false", first, err)
	}
	list, err := repo.ListWorkspace(ctx, f.a)
	if err != nil || len(list) != 2 || list[0].ID != existing.ID || list[1].ID != seed.Rule.ID || list[1].Position != 1 {
		t.Errorf("rules after seeding = %+v, %v", list, err)
	}
	missing, err := repo.WorkspacesMissingSeed(ctx, rule.SeedCancelChildren)
	if err != nil || !reflect.DeepEqual(missing, []workspace.ID{b}) {
		t.Errorf("missing = %v, %v, want only B", missing, err)
	}
	if err := repo.Delete(ctx, f.a, seed.Rule.ID); err != nil {
		t.Fatal(err)
	}
	if missing, _ := repo.WorkspacesMissingSeed(ctx, rule.SeedCancelChildren); !reflect.DeepEqual(missing, []workspace.ID{b}) {
		t.Errorf("missing after deleting the seeded rule = %v", missing)
	}
}
