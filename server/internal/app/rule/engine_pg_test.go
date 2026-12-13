package apprule_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	"github.com/kukv/relaydesk/server/internal/app/attachment/attachmenttest"
	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	appstatus "github.com/kukv/relaydesk/server/internal/app/status"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// enginePG は実 DB で、ルールの書き込みの経路と Engine を main.go の worker と同じに配線したもの。ワークスペースには
// admin(管理者)・owner(member。公開プロジェクト p と非公開プロジェクト priv のオーナー)・member がいる。
// 新しいワークスペースには既定のステータスと既定のルールが入る。
type enginePG struct {
	gdb           *gorm.DB
	outbox        *db.OutboxRepository
	ruleRepo      *db.RuleRepository
	engine        *apprule.Engine
	rules         *apprule.Service
	tasks         *apptask.Service
	comments      *appcomment.Service
	notifications *appnotification.Service
	admin, owner  user.User
	member        user.User
	ws            workspace.ID
	p, priv       project.Project
	set           status.Set
}

func newEnginePG(t *testing.T) enginePG {
	t.Helper()
	ctx := context.Background()
	gdb := dbtest.New(t)
	tx := db.Tx{DB: gdb}
	userRepo := db.NewUserRepository(gdb)
	wsRepo := db.NewWorkspaceRepository(gdb)
	teamRepo := db.NewTeamRepository(gdb)
	statusRepo := db.NewStatusRepository(gdb)
	projectRepo := db.NewProjectRepository(gdb)
	labelRepo := db.NewLabelRepository(gdb)
	propertyRepo := db.NewPropertyRepository(gdb)
	taskRepo := db.NewTaskRepository(gdb)
	notificationRepo := db.NewNotificationRepository(gdb)
	e := enginePG{gdb: gdb, outbox: db.NewOutboxRepository(gdb), ruleRepo: db.NewRuleRepository(gdb)}
	workspaces := appworkspace.NewService(wsRepo, userRepo, tx,
		[]appworkspace.WorkspaceCreatedHook{appstatus.NewSeeder(statusRepo), apprule.NewSeeder(e.ruleRepo, tx)}, nil, time.Now, &apptest.Recorder{})
	projects := appproject.NewService(projectRepo, workspaces, wsRepo, teamRepo, db.NewAgentRepository(gdb), tx, &apptest.Recorder{})
	notifier := appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: notificationRepo, Projects: projectRepo, Members: wsRepo, Teams: teamRepo, Events: &apptest.Recorder{}, Now: time.Now,
	})
	e.tasks = apptask.NewService(apptask.Deps{
		Repo: taskRepo, Scopes: workspaces, Projects: projects, ProjectRows: projectRepo, Members: wsRepo, Teams: teamRepo,
		Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Tx: tx, Now: time.Now, Events: &apptest.Recorder{},
		Notifier: notifier, Attachments: attachmenttest.NoopCleaner{}, Occurrences: e.outbox, PullRequests: db.NewGitHubRepository(gdb),
	})
	e.comments = appcomment.NewService(appcomment.Deps{
		Repo: db.NewCommentRepository(gdb), Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx,
		Events: &apptest.Recorder{}, Now: time.Now, Notifier: notifier, Occurrences: e.outbox, PullRequests: db.NewGitHubRepository(gdb),
	})
	e.notifications = appnotification.NewService(appnotification.Deps{
		Repo: notificationRepo, Scopes: workspaces, Projects: projects, Tasks: taskRepo, Tx: tx, Events: &apptest.Recorder{}, Now: time.Now,
	})
	e.rules = apprule.NewService(apprule.Deps{
		Repo: e.ruleRepo, Scopes: workspaces, Locks: wsRepo, Projects: projects, Statuses: statusRepo, Labels: labelRepo,
		Properties: propertyRepo, Members: wsRepo, Teams: teamRepo, Tx: tx,
	})
	e.engine = apprule.NewEngine(apprule.EngineDeps{
		Repo: e.ruleRepo, Tx: tx, Scopes: projects, Tasks: e.tasks, Comments: e.comments,
		Statuses: statusRepo, Labels: labelRepo, Properties: propertyRepo, Members: wsRepo, Teams: teamRepo, Now: time.Now,
	})

	users := map[string]*user.User{"admin": &e.admin, "owner": &e.owner, "member": &e.member}
	for name, u := range users {
		s, _ := user.NewAuthSubject("sub-" + name)
		n, _ := user.NewDisplayName(name)
		*u = user.Register(s, user.Profile{DisplayName: n})
		if name == "admin" {
			*u = u.GrantSystemAdmin()
		}
		if err := userRepo.Save(ctx, *u); err != nil {
			t.Fatal(err)
		}
	}
	wn, _ := workspace.NewName("A")
	ws, err := workspaces.Create(ctx, e.admin.ID, wn, workspace.Description{})
	if err != nil {
		t.Fatal(err)
	}
	e.ws = ws.ID
	for _, u := range []user.User{e.owner, e.member} {
		if ws, err = ws.AddMember(workspace.Member{Principal: u.ID.Principal(), DisplayName: u.Profile.DisplayName, Role: access.RoleMember}); err != nil {
			t.Fatal(err)
		}
	}
	if err := wsRepo.Save(ctx, ws); err != nil {
		t.Fatal(err)
	}
	newProject := func(raw string, vis project.Visibility) project.Project {
		k, _ := project.NewKey(raw)
		pn, _ := project.NewName(raw)
		v, err := projects.Create(ctx, e.owner.ID, e.ws, k, pn, project.Description{}, calendar.Period{}, vis)
		if err != nil {
			t.Fatal(err)
		}
		return v.Project
	}
	e.p, e.priv = newProject("TM", project.VisibilityPublic), newProject("PRIV", project.VisibilityPrivate)
	if e.set, err = statusRepo.LoadSet(ctx, access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin)); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e enginePG) status(t *testing.T, name string) status.Status {
	t.Helper()
	for _, s := range e.set.Statuses {
		if s.Name.String() == name {
			return s
		}
	}
	t.Fatalf("no status %q", name)
	return status.Status{}
}

func (e enginePG) create(t *testing.T, pid project.ID, raw string, parent task.ID, hasParent bool) task.Task {
	t.Helper()
	title, _ := task.NewTitle(raw)
	v, err := e.tasks.Create(context.Background(), e.owner.ID, e.ws, pid, apptask.NewTask{Title: title, Parent: parent, HasParent: hasParent})
	if err != nil {
		t.Fatal(err)
	}
	return v.Task
}

func (e enginePG) setStatus(t *testing.T, id task.ID, s status.Status, original task.ID) {
	t.Helper()
	p := apptask.Patch{DuplicateOf: original, HasDuplicateOf: s.Duplicate}
	p.Status, p.SetStatus = s.ID, true
	if _, err := e.tasks.Update(context.Background(), e.owner.ID, e.ws, id, p); err != nil {
		t.Fatal(err)
	}
}

func (e enginePG) get(t *testing.T, id task.ID) task.Task {
	t.Helper()
	v, err := e.tasks.Get(context.Background(), e.owner.ID, e.ws, id)
	if err != nil {
		t.Fatal(err)
	}
	return v.Task
}

// next は送信箱の未送信の出来事を書いた順に読み、送信済みにして返す。
func (e enginePG) next(t *testing.T) []occurrence.Occurrence {
	t.Helper()
	ctx := context.Background()
	msgs, err := e.outbox.Unsent(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]occurrence.Occurrence, 0, len(msgs))
	ids := make([]occurrence.ID, 0, len(msgs))
	for _, m := range msgs {
		o, err := db.DecodeOccurrence(m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		out, ids = append(out, o), append(ids, m.ID)
	}
	if err := e.outbox.MarkSent(ctx, ids, time.Now()); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e enginePG) handle(t *testing.T, os []occurrence.Occurrence) {
	t.Helper()
	for _, o := range os {
		if err := e.engine.Handle(context.Background(), o); err != nil {
			t.Fatalf("Handle(%v): %v", o.ID, err)
		}
	}
}

// drain は送信箱が空になるまで出来事を Handle に流し、流した数を返す。
func (e enginePG) drain(t *testing.T) int {
	t.Helper()
	n := 0
	for range 100 {
		os := e.next(t)
		if len(os) == 0 {
			return n
		}
		e.handle(t, os)
		n += len(os)
	}
	t.Fatal("outbox did not drain")
	return n
}

func (e enginePG) runs(t *testing.T, id rule.ID) []rule.Run {
	t.Helper()
	views, err := e.ruleRepo.Runs(context.Background(), access.GrantWorkspace(uuid.UUID(e.ws), e.owner.ID.Principal(), access.RoleMember), id, rule.RunID{}, false, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]rule.Run, 0, len(views))
	for _, v := range views {
		out = append(out, v.Run)
	}
	return out
}

func (e enginePG) statusChanges(t *testing.T, id task.ID) []activity.Entry {
	t.Helper()
	entries, err := e.tasks.Activities(context.Background(), e.owner.ID, e.ws, id)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(entries, func(en activity.Entry) bool {
		return !slices.ContainsFunc(en.Changes, func(c activity.Change) bool { return c.Field == activity.FieldStatus })
	})
}

// 既定のルール 3: 親を Cancel にすると、Duplicate 以外の子が Cancel になり、Duplicate の子はそのまま。子の変更の行為者は
// ルールで、子の出来事は段数 1 で送信箱に入る。子の出来事を流しても何も起きない(子は子を持たない)。
func TestEngine_DefaultRule_CancelsChildren(t *testing.T) {
	ctx := context.Background()
	e := newEnginePG(t)
	defaults, err := e.ruleRepo.EnabledWorkspaceRules(ctx, e.ws)
	if err != nil || len(defaults) != 3 || defaults[0].Trigger.Kind != rule.TriggerStatusChanged {
		t.Fatalf("default rules = %+v, %v", defaults, err)
	}
	byDefault := activity.ByRule(uuid.UUID(defaults[0].ID))
	parent := e.create(t, e.p.ID, "親", task.ID{}, false)
	c1 := e.create(t, e.p.ID, "子1", parent.ID, true)
	c2 := e.create(t, e.p.ID, "子2", parent.ID, true)
	dup := e.create(t, e.p.ID, "子3", parent.ID, true)
	e.setStatus(t, dup.ID, e.status(t, "Duplicate"), c1.ID)
	e.drain(t)

	cancel := e.status(t, "Cancel")
	e.setStatus(t, parent.ID, cancel, task.ID{})
	e.handle(t, e.next(t))

	for _, c := range []task.Task{c1, c2} {
		if got := e.get(t, c.ID); got.StatusID != cancel.ID {
			t.Errorf("child %v status = %v, want Cancel", c.ID, got.StatusID)
		}
		changes := e.statusChanges(t, c.ID)
		if len(changes) != 1 || changes[0].Actor != byDefault {
			t.Errorf("child %v status changes = %+v, want one by the default rule", c.ID, changes)
		}
	}
	if got := e.get(t, dup.ID); got.StatusID != e.status(t, "Duplicate").ID {
		t.Errorf("duplicate child status = %v, want Duplicate", got.StatusID)
	}
	childOccurrences := e.next(t)
	var got []task.ID
	for _, o := range childOccurrences {
		if o.Depth != 1 || o.Actor != byDefault {
			t.Errorf("child occurrence = %+v, want depth 1 by the default rule", o)
		}
		got = append(got, o.TaskID)
	}
	if want := []task.ID{c1.ID, c2.ID}; !slices.Equal(got, want) {
		t.Errorf("child occurrences = %v, want %v", got, want)
	}

	e.handle(t, childOccurrences)
	if n := e.drain(t); n != 0 {
		t.Errorf("child occurrences caused %d more occurrences, want 0", n)
	}
	runs := e.runs(t, defaults[0].ID)
	var outcomes []rule.RunOutcome
	for _, r := range runs {
		outcomes = append(outcomes, r.Outcome)
	}
	// 新しい順: 子 2 つの出来事(子を持たないので no_change)、親の出来事(applied)、準備で子 3 を Duplicate にした
	// 出来事(Duplicate も分類は canceled。子を持たないので no_change)。
	if want := []rule.RunOutcome{rule.OutcomeNoChange, rule.OutcomeNoChange, rule.OutcomeApplied, rule.OutcomeNoChange}; !slices.Equal(outcomes, want) {
		t.Errorf("outcomes = %v, want %v", outcomes, want)
	}
}

// ToDo と In Progress を往復させる 2 つのルールでも、出来事を流し切れば終わる。ルールによるステータスの変更は 5 回
// (段数 1〜5)で、段数 5 の出来事に当たったルールは depth_limit を記録する。
func TestEngine_LoopStopsAtDepth5(t *testing.T) {
	ctx := context.Background()
	e := newEnginePG(t)
	todo, doing := e.status(t, "ToDo"), e.status(t, "In Progress")
	pingPong := func(from, to status.Status) rule.Rule {
		n, _ := rule.NewName(from.Name.String() + "→" + to.Name.String())
		v, err := e.rules.CreateProjectRule(ctx, e.owner.ID, e.ws, e.p.ID, rule.Input{
			Name: n, Enabled: true,
			Trigger: rule.Trigger{Kind: rule.TriggerStatusChanged, To: rule.ByStatus(from.ID), HasTo: true},
			Actions: []rule.Action{{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByStatus(to.ID)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return v.Rule
	}
	toDoing := pingPong(todo, doing)
	toTodo := pingPong(doing, todo)
	tk := e.create(t, e.p.ID, "往復", task.ID{}, false)
	e.drain(t)

	e.setStatus(t, tk.ID, doing, task.ID{})
	e.drain(t)

	byRule := 0
	for _, en := range e.statusChanges(t, tk.ID) {
		if en.Actor.Kind.IsRule() {
			byRule++
		}
	}
	if byRule != occurrence.MaxDepth {
		t.Errorf("status changes by rules = %d, want %d", byRule, occurrence.MaxDepth)
	}
	// 段数 1・3・5 は ToDo への変更。段数 5 の出来事に当たった toDoing が最後に depth_limit を記録する。
	if runs := e.runs(t, toDoing.ID); len(runs) == 0 || !runs[0].Outcome.IsDepthLimit() {
		t.Errorf("toDoing runs = %+v, want the latest to be depth_limit", runs)
	}
	for _, r := range e.runs(t, toTodo.ID) {
		if !r.Outcome.IsApplied() {
			t.Errorf("toTodo run = %+v, want applied", r)
		}
	}
}

// コメントのアクションのルールに同じ出来事を 2 回渡しても、コメントは 1 件。
func TestEngine_CommentPostedOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnginePG(t)
	n, _ := rule.NewName("挨拶")
	body, _ := comment.NewBody("作成ありがとう")
	if _, err := e.rules.CreateProjectRule(ctx, e.owner.ID, e.ws, e.p.ID, rule.Input{
		Name: n, Enabled: true, Trigger: rule.Trigger{Kind: rule.TriggerTaskCreated},
		Actions: []rule.Action{{Kind: rule.ActionPostComment, Target: rule.TargetSelf, Body: body}},
	}); err != nil {
		t.Fatal(err)
	}
	tk := e.create(t, e.p.ID, "t", task.ID{}, false)
	os := e.next(t)
	e.handle(t, os)
	e.handle(t, os)

	list, err := e.comments.List(ctx, e.owner.ID, e.ws, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].Comment.ByRule() {
		t.Errorf("comments = %+v, want 1 by the rule", list)
	}
}

// ルールが担当者を足すと、その人の受信箱に assigned が、行為者ルールで届く(担当者本人が作ったタスクでも)。
func TestEngine_RuleChangeNotifies(t *testing.T) {
	ctx := context.Background()
	e := newEnginePG(t)
	n, _ := rule.NewName("担当")
	v, err := e.rules.CreateProjectRule(ctx, e.owner.ID, e.ws, e.p.ID, rule.Input{
		Name: n, Enabled: true, Trigger: rule.Trigger{Kind: rule.TriggerTaskCreated},
		Actions: []rule.Action{{Kind: rule.ActionAddAssignee, Target: rule.TargetSelf, Assignee: task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.owner.ID)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tk := e.create(t, e.p.ID, "t", task.ID{}, false)
	e.drain(t)

	items, err := e.notifications.Inbox(ctx, e.owner.ID, e.ws, appnotification.InboxFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("inbox = %+v, want 1", items)
	}
	got := items[0].Notification
	if got.Kind != notification.KindAssigned || got.TaskID != tk.ID || got.Actor != activity.ByRule(uuid.UUID(v.Rule.ID)) {
		t.Errorf("notification = %+v, want assigned by the rule", got)
	}
}

// ルールを当てるときのドメインエラー(非公開プロジェクトを見られない人を担当者にする)は、そのルールの変更だけを
// 巻き戻して failed を記録し、次のルールは動く。
func TestEngine_FailedRuleRolledBack(t *testing.T) {
	ctx := context.Background()
	e := newEnginePG(t)
	in := func(name string, actions ...rule.Action) rule.Input {
		n, _ := rule.NewName(name)
		return rule.Input{Name: n, Enabled: true, Trigger: rule.Trigger{Kind: rule.TriggerTaskCreated}, Actions: actions}
	}
	failing, err := e.rules.CreateProjectRule(ctx, e.owner.ID, e.ws, e.priv.ID, in("失敗",
		rule.Action{Kind: rule.ActionSetStatus, Target: rule.TargetSelf, Status: rule.ByCategory(status.CategoryInProgress)},
		rule.Action{Kind: rule.ActionAddAssignee, Target: rule.TargetSelf, Assignee: task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(e.member.ID)}},
	))
	if err != nil {
		t.Fatal(err)
	}
	ln, _ := label.NewName("bug")
	c, _ := color.New("#123456")
	lbl, err := label.Create(access.GrantWorkspace(uuid.UUID(e.ws), e.admin.ID.Principal(), access.RoleAdmin), ln, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.NewLabelRepository(e.gdb).Create(ctx, lbl); err != nil {
		t.Fatal(err)
	}
	ok, err := e.rules.CreateProjectRule(ctx, e.owner.ID, e.ws, e.priv.ID, in("成功",
		rule.Action{Kind: rule.ActionAddLabel, Target: rule.TargetSelf, Label: lbl.ID}))
	if err != nil {
		t.Fatal(err)
	}
	tk := e.create(t, e.priv.ID, "t", task.ID{}, false)
	initial := e.get(t, tk.ID).StatusID
	e.drain(t)

	runs := e.runs(t, failing.Rule.ID)
	if len(runs) != 1 || !runs[0].Outcome.IsFailed() || runs[0].Detail == "" {
		t.Errorf("failing runs = %+v, want one failed with a detail", runs)
	}
	if runs := e.runs(t, ok.Rule.ID); len(runs) != 1 || !runs[0].Outcome.IsApplied() {
		t.Errorf("ok runs = %+v, want one applied", runs)
	}
	got := e.get(t, tk.ID)
	if got.StatusID != initial || len(got.Assignees) != 0 {
		t.Errorf("task = %+v, want the failed rule's status change rolled back", got)
	}
	if !slices.Equal(got.Labels, []label.ID{lbl.ID}) {
		t.Errorf("labels = %v, want [%v]", got.Labels, lbl.ID)
	}
	if changes := e.statusChanges(t, tk.ID); len(changes) != 0 {
		t.Errorf("status changes = %+v, want none", changes)
	}
}
