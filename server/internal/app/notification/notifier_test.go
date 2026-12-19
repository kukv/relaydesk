package appnotification_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appnotification "github.com/kukv/relaydesk/server/internal/app/notification"
	"github.com/kukv/relaydesk/server/internal/app/notification/notificationtest"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type fixedProject struct{ p project.Project }

func (f fixedProject) Find(context.Context, access.WorkspaceScope, project.ID) (project.Project, error) {
	return f.p, nil
}

type fixedWorkspace struct{ w workspace.Workspace }

func (f fixedWorkspace) Find(context.Context, access.WorkspaceScope) (workspace.Workspace, error) {
	return f.w, nil
}

type fixedTeams struct{ ts []team.Team }

func (f fixedTeams) List(context.Context, access.WorkspaceScope) ([]team.Team, error) {
	return f.ts, nil
}

// notifierEnv は行為者 actor と、ワークスペースのメンバー alice・bob・carol がいるワークスペースのプロジェクト p。
// outsider はメンバーでない人。チームと p の公開範囲・参加者はテストごとに決める。
type notifierEnv struct {
	repo                     *notificationtest.Repository
	rec                      *apptest.Recorder
	ws                       workspace.ID
	actor, alice, bob, carol user.ID
	outsider                 user.ID
	agent                    principal.Principal
	p                        project.Project
	teams                    []team.Team
	notifier                 *appnotification.Notifier
	ps                       access.ProjectScope
	members                  workspace.Workspace
}

func newNotifierEnv() *notifierEnv {
	e := &notifierEnv{
		repo:  notificationtest.NewRepository(),
		rec:   &apptest.Recorder{},
		ws:    workspace.NewID(),
		actor: user.NewID(), alice: user.NewID(), bob: user.NewID(), carol: user.NewID(), outsider: user.NewID(),
		agent: principal.Principal{Kind: principal.KindAgent, ID: uuid.New()},
	}
	e.members = workspace.Workspace{ID: e.ws}
	for _, u := range []user.ID{e.actor, e.alice, e.bob, e.carol} {
		e.members.Members = append(e.members.Members, workspace.Member{Principal: u.Principal(), Role: access.RoleMember})
	}
	e.members.Members = append(e.members.Members, workspace.Member{Principal: e.agent, Role: access.RoleMember})
	e.p = project.Project{
		ID: project.NewID(), WorkspaceID: e.ws, Visibility: project.VisibilityPublic, Owner: e.actor,
		Participants: []project.Participant{{Kind: project.ParticipantUser, ID: uuid.UUID(e.actor)}},
	}
	return e
}

// private は p を非公開にし、参加者を actor と users にする。
func (e *notifierEnv) private(users ...user.ID) {
	e.p.Visibility = project.VisibilityPrivate
	for _, u := range users {
		e.p.Participants = append(e.p.Participants, project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(u)})
	}
}

func (e *notifierEnv) team(members ...user.ID) team.Team {
	tm := team.Team{ID: team.NewID(), WorkspaceID: e.ws}
	for _, u := range members {
		tm.Members = append(tm.Members, team.Member{UserID: u, Role: access.TeamRoleMember})
	}
	e.teams = append(e.teams, tm)
	return tm
}

// build はここまでの設定で Notifier と行為者の ProjectScope を作る。
func (e *notifierEnv) build() {
	e.notifier = appnotification.NewNotifier(appnotification.NotifierDeps{
		Repo: e.repo, Projects: fixedProject{e.p}, Members: fixedWorkspace{e.members}, Teams: fixedTeams{e.teams},
		Events: e.rec, Now: time.Now,
	})
	scope := access.GrantWorkspace(uuid.UUID(e.ws), e.actor.Principal(), access.RoleMember)
	e.ps = access.GrantProject(scope, uuid.UUID(e.p.ID), access.ProjectRoleOwner)
}

// by は行為者 actor による変更の行為者。
func (e *notifierEnv) by() activity.Actor { return activity.ByPrincipal(e.actor.Principal()) }

func (e *notifierEnv) task(as ...task.Assignee) task.Task {
	return task.Task{
		ID: task.NewID(), WorkspaceID: e.ws, ProjectID: e.p.ID, StatusID: status.NewID(),
		CreatedBy: e.actor.Principal(), Assignees: as,
	}
}

func (e *notifierEnv) comment(t *testing.T, tk task.Task, raw string) comment.Comment {
	t.Helper()
	b, err := comment.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	return comment.Comment{ID: comment.NewID(), WorkspaceID: e.ws, TaskID: tk.ID, Author: e.actor.Principal(), Body: b}
}

func userAssignee(u user.ID) task.Assignee {
	return task.Assignee{Kind: task.AssigneeUser, ID: uuid.UUID(u)}
}

func teamAssignee(tm team.Team) task.Assignee {
	return task.Assignee{Kind: task.AssigneeTeam, ID: uuid.UUID(tm.ID)}
}

func mentionUser(u user.ID) string { return "<@user:" + uuid.UUID(u).String() + "> " }

func mentionTeam(tm team.Team) string { return "<@team:" + uuid.UUID(tm.ID).String() + "> " }

// received は宛先ごとの通知の種類。
func (e *notifierEnv) received() map[user.ID][]notification.Kind {
	out := map[user.ID][]notification.Kind{}
	for _, n := range e.repo.Notifications() {
		out[n.Recipient] = append(out[n.Recipient], n.Kind)
	}
	return out
}

func sameUsers(got, want []user.ID) bool {
	g, w := slices.Clone(got), slices.Clone(want)
	cmp := func(a, b user.ID) int { return slices.Compare(a[:], b[:]) }
	slices.SortFunc(g, cmp)
	slices.SortFunc(w, cmp)
	return slices.Equal(g, w)
}

func TestTaskCreated_SubscribesCreatorAndAssignees(t *testing.T) {
	e := newNotifierEnv()
	dev := e.team(e.bob)
	e.build()
	tk := e.task(userAssignee(e.actor), userAssignee(e.alice), teamAssignee(dev),
		task.Assignee{Kind: task.AssigneeAgent, ID: e.agent.ID})

	if err := e.notifier.TaskCreated(context.Background(), e.ps, e.by(), tk); err != nil {
		t.Fatal(err)
	}
	// 作成者と人の担当者を購読にする。チームのメンバーとエージェントは購読にしない。
	if got := e.repo.SubscribersOf(tk.ID); !sameUsers(got, []user.ID{e.actor, e.alice}) {
		t.Errorf("subscribers = %v, want actor and alice", got)
	}
	// 担当者(人・チームのメンバー)へ assigned。行為者本人には送らない。
	got := e.received()
	if len(got) != 2 || !slices.Equal(got[e.alice], []notification.Kind{notification.KindAssigned}) ||
		!slices.Equal(got[e.bob], []notification.Kind{notification.KindAssigned}) {
		t.Errorf("received = %v, want assigned to alice and bob", got)
	}
}

func TestTaskCreated_TeamAssigneeNotifiesVisibleMembersOnly(t *testing.T) {
	e := newNotifierEnv()
	e.private(e.carol)
	// dev は参加チームでない。carol は個人で参加しているが、bob は参加していない。
	dev := e.team(e.carol, e.bob)
	e.build()
	tk := e.task(teamAssignee(dev))

	if err := e.notifier.TaskCreated(context.Background(), e.ps, e.by(), tk); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	if len(got) != 1 || len(got[e.carol]) != 1 {
		t.Errorf("received = %v, want only carol", got)
	}
}

func TestTaskUpdated_StatusChangeNotifiesSubscribersExceptActor(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	e.build()
	before := e.task()
	if err := e.repo.Subscribe(ctx, e.ws, before.ID, []user.ID{e.actor, e.alice, e.outsider}); err != nil {
		t.Fatal(err)
	}
	after := before
	after.StatusID = status.NewID()

	if err := e.notifier.TaskUpdated(ctx, e.ps, e.by(), before, after); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	if len(got) != 1 || !slices.Equal(got[e.alice], []notification.Kind{notification.KindStatusChanged}) {
		t.Errorf("received = %v, want status_changed only to alice", got)
	}
}

func TestTaskUpdated_OtherFieldsNotifyNothing(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	e.build()
	before := e.task(userAssignee(e.alice))
	if err := e.repo.Subscribe(ctx, e.ws, before.ID, []user.ID{e.alice, e.bob}); err != nil {
		t.Fatal(err)
	}
	after := before
	after.Title, _ = task.NewTitle("変えた")
	after.Assignees = []task.Assignee{userAssignee(e.alice)}

	if err := e.notifier.TaskUpdated(ctx, e.ps, e.by(), before, after); err != nil {
		t.Fatal(err)
	}
	if got := e.repo.Notifications(); len(got) != 0 {
		t.Errorf("notifications = %v, want none", got)
	}
}

// 足された担当者だけを購読にして assigned を送る。前からの担当者には送らない。
func TestTaskUpdated_AddedAssigneesOnly(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	e.build()
	before := e.task(userAssignee(e.alice))
	after := before
	after.Assignees = []task.Assignee{userAssignee(e.alice), userAssignee(e.bob)}

	if err := e.notifier.TaskUpdated(ctx, e.ps, e.by(), before, after); err != nil {
		t.Fatal(err)
	}
	if got := e.repo.SubscribersOf(before.ID); !sameUsers(got, []user.ID{e.bob}) {
		t.Errorf("subscribers = %v, want bob", got)
	}
	got := e.received()
	if len(got) != 1 || !slices.Equal(got[e.bob], []notification.Kind{notification.KindAssigned}) {
		t.Errorf("received = %v, want assigned only to bob", got)
	}
}

func TestCommentPosted_MentionOfInvisibleUserIgnored(t *testing.T) {
	e := newNotifierEnv()
	e.private(e.alice)
	e.build()
	tk := e.task()
	// carol はメンバーだが参加者でない。outsider はメンバーでない(別のワークスペースの人・存在しない UUID も同じ)。
	c := e.comment(t, tk, mentionUser(e.carol)+mentionUser(e.outsider)+mentionUser(user.NewID())+"<@agent:"+uuid.NewString()+"> ")

	if err := e.notifier.CommentPosted(context.Background(), e.ps, e.by(), tk, c); err != nil {
		t.Fatal(err)
	}
	if got := e.repo.Notifications(); len(got) != 0 {
		t.Errorf("notifications = %v, want none", got)
	}
	if got := e.repo.SubscribersOf(tk.ID); len(got) != 0 {
		t.Errorf("subscribers = %v, want none", got)
	}
}

func TestCommentPosted_SelfMentionNotifiesAuthor(t *testing.T) {
	e := newNotifierEnv()
	e.build()
	tk := e.task()
	c := e.comment(t, tk, mentionUser(e.actor)+" メモ")

	if err := e.notifier.CommentPosted(context.Background(), e.ps, e.by(), tk, c); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	if want := []notification.Kind{notification.KindMentioned}; len(got) != 1 || !slices.Equal(got[e.actor], want) {
		t.Errorf("received = %v, want mentioned to actor only", got)
	}
	// 本人を購読にはしない。
	if got := e.repo.SubscribersOf(tk.ID); len(got) != 0 {
		t.Errorf("subscribers = %v, want none", got)
	}
}

func TestCommentPosted_TeamMentionExpandsToMembers(t *testing.T) {
	e := newNotifierEnv()
	dev := e.team(e.alice, e.bob, e.actor)
	e.build()
	tk := e.task()
	c := e.comment(t, tk, mentionTeam(dev)+"見てください")

	if err := e.notifier.CommentPosted(context.Background(), e.ps, e.by(), tk, c); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	want := []notification.Kind{notification.KindTeamMentioned}
	if len(got) != 2 || !slices.Equal(got[e.alice], want) || !slices.Equal(got[e.bob], want) {
		t.Errorf("received = %v, want team_mentioned to alice and bob", got)
	}
	// チームへのメンションでは購読にしない。
	if got := e.repo.SubscribersOf(tk.ID); len(got) != 0 {
		t.Errorf("subscribers = %v, want none", got)
	}
}

func TestCommentPosted_MentionAndSubscriberGetOne(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	e.build()
	tk := e.task()
	if err := e.repo.Subscribe(ctx, e.ws, tk.ID, []user.ID{e.alice, e.bob}); err != nil {
		t.Fatal(err)
	}
	c := e.comment(t, tk, mentionUser(e.alice)+mentionUser(e.carol))

	if err := e.notifier.CommentPosted(ctx, e.ps, e.by(), tk, c); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	if len(got) != 3 ||
		!slices.Equal(got[e.alice], []notification.Kind{notification.KindMentioned}) ||
		!slices.Equal(got[e.carol], []notification.Kind{notification.KindMentioned}) ||
		!slices.Equal(got[e.bob], []notification.Kind{notification.KindCommented}) {
		t.Errorf("received = %v, want mentioned to alice and carol, commented to bob", got)
	}
	for _, n := range e.repo.Notifications() {
		if !n.HasComment || n.CommentID != c.ID {
			t.Errorf("notification %v must point to the comment", n)
		}
	}
	// メンションされた carol は購読になる。
	if got := e.repo.SubscribersOf(tk.ID); !sameUsers(got, []user.ID{e.alice, e.bob, e.carol}) {
		t.Errorf("subscribers = %v, want alice, bob and carol", got)
	}
}

// 質問の宛先(人とチームのメンバー)には agent_question が 1 件ずつ(mentioned と二重にならない)届く。宛先でない購読者は
// commented。人の宛先は購読になり、チームのメンバーは購読にならない。
func TestQuestionPosted_NotifiesRecipientsOnce(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	dev := e.team(e.bob)
	e.build()
	tk := e.task()
	if err := e.repo.Subscribe(ctx, e.ws, tk.ID, []user.ID{e.carol}); err != nil {
		t.Fatal(err)
	}
	c := e.comment(t, tk, mentionUser(e.alice)+mentionTeam(dev)+"どちらにしますか")
	to := mention.Parse(c.Body.String())

	if err := e.notifier.QuestionPosted(ctx, e.ps, e.by(), tk, c, to); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	question := []notification.Kind{notification.KindAgentQuestion}
	if len(got) != 3 || !slices.Equal(got[e.alice], question) || !slices.Equal(got[e.bob], question) ||
		!slices.Equal(got[e.carol], []notification.Kind{notification.KindCommented}) {
		t.Errorf("received = %v, want agent_question to alice and bob, commented to carol", got)
	}
	for _, n := range e.repo.Notifications() {
		if !n.HasComment || n.CommentID != c.ID {
			t.Errorf("notification %v must point to the comment", n)
		}
	}
	if got := e.repo.SubscribersOf(tk.ID); !sameUsers(got, []user.ID{e.alice, e.carol}) {
		t.Errorf("subscribers = %v, want alice and carol", got)
	}
}

// 非公開プロジェクトを見られない宛先には届かない。
func TestQuestionPosted_InvisibleRecipientGetsNothing(t *testing.T) {
	e := newNotifierEnv()
	e.private(e.alice)
	e.build()
	tk := e.task()
	c := e.comment(t, tk, mentionUser(e.alice)+mentionUser(e.bob)+"どちらにしますか")

	if err := e.notifier.QuestionPosted(context.Background(), e.ps, e.by(), tk, c, mention.Parse(c.Body.String())); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	if len(got) != 1 || !slices.Equal(got[e.alice], []notification.Kind{notification.KindAgentQuestion}) {
		t.Errorf("received = %v, want agent_question to alice only", got)
	}
	if got := e.repo.SubscribersOf(tk.ID); !sameUsers(got, []user.ID{e.alice}) {
		t.Errorf("subscribers = %v, want alice only", got)
	}
}

func TestCommentEdited_OnlyAddedMentions(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	e.build()
	tk := e.task()
	if err := e.repo.Subscribe(ctx, e.ws, tk.ID, []user.ID{e.carol}); err != nil {
		t.Fatal(err)
	}
	before := e.comment(t, tk, mentionUser(e.alice))
	after := before
	after.Body, _ = comment.NewBody(mentionUser(e.alice) + mentionUser(e.bob))

	if err := e.notifier.CommentEdited(ctx, e.ps, e.by(), tk, before, after); err != nil {
		t.Fatal(err)
	}
	// 足された bob にだけ mentioned。購読者の carol に commented は出さない。
	got := e.received()
	if len(got) != 1 || !slices.Equal(got[e.bob], []notification.Kind{notification.KindMentioned}) {
		t.Errorf("received = %v, want mentioned only to bob", got)
	}
}

func TestNotifier_PublishesPerRecipient(t *testing.T) {
	e := newNotifierEnv()
	e.build()
	tk := e.task(userAssignee(e.alice), userAssignee(e.bob))

	if err := e.notifier.TaskCreated(context.Background(), e.ps, e.by(), tk); err != nil {
		t.Fatal(err)
	}
	recipients := []user.ID{}
	for _, ev := range e.rec.Events() {
		n, ok := ev.(app.NotificationChanged)
		if !ok {
			t.Fatalf("unexpected event %#v", ev)
		}
		if n.WorkspaceID != e.ws {
			t.Errorf("workspace = %v", n.WorkspaceID)
		}
		recipients = append(recipients, n.Recipient)
	}
	if len(recipients) != 2 || !sameUsers(recipients, []user.ID{e.alice, e.bob}) {
		t.Errorf("recipients = %v, want alice and bob", recipients)
	}
}

// ルールが人 A を担当に足すと、A 本人にも assigned が届き、通知の行為者はルール。人の A が自分を足したときは届かない。
func TestNotifier_RuleActorNotifiesAssignee(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	e.build()
	before := e.task()
	after := before
	after.Assignees = []task.Assignee{userAssignee(e.actor)}

	if err := e.notifier.TaskUpdated(ctx, e.ps, e.by(), before, after); err != nil {
		t.Fatal(err)
	}
	if got := e.repo.Notifications(); len(got) != 0 {
		t.Fatalf("人の変更: notifications = %v, want none", got)
	}

	rule := activity.ByRule(uuid.New())
	if err := e.notifier.TaskUpdated(ctx, e.ps, rule, before, after); err != nil {
		t.Fatal(err)
	}
	got := e.repo.Notifications()
	if len(got) != 1 || got[0].Recipient != e.actor || got[0].Kind != notification.KindAssigned || got[0].Actor != rule {
		t.Errorf("ルールの変更: notifications = %+v, want assigned to actor by the rule", got)
	}
}

// ルールのコメントは本文のメンションを読まず、購読者へ commented だけを送る。
func TestNotifier_RuleCommentIgnoresMentions(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	e.build()
	tk := e.task()
	if err := e.repo.Subscribe(ctx, e.ws, tk.ID, []user.ID{e.bob}); err != nil {
		t.Fatal(err)
	}
	b, _ := comment.NewBody(mentionUser(e.alice) + "自動")
	rule := uuid.New()
	c := comment.PostByRule(e.ws, tk.ID, rule, b)

	if err := e.notifier.CommentPosted(ctx, e.ps, activity.ByRule(rule), tk, c); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	if len(got) != 1 || !slices.Equal(got[e.bob], []notification.Kind{notification.KindCommented}) {
		t.Errorf("received = %v, want commented only to bob", got)
	}
	if subs := e.repo.SubscribersOf(tk.ID); !sameUsers(subs, []user.ID{e.bob}) {
		t.Errorf("subscribers = %v, want bob", subs)
	}
}

func (e *notifierEnv) newBody(t *testing.T, raw string) task.Body {
	t.Helper()
	b, err := task.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (e *notifierEnv) taskWithBody(t *testing.T, raw string) task.Task {
	t.Helper()
	b, err := task.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	tk := e.task()
	tk.Body = b
	return tk
}

func TestTaskCreated_BodyMentionsNotifyAndSubscribe(t *testing.T) {
	e := newNotifierEnv()
	dev := e.team(e.alice, e.carol)
	e.build()
	tk := e.taskWithBody(t, mentionUser(e.bob)+mentionTeam(dev))

	if err := e.notifier.TaskCreated(context.Background(), e.ps, e.by(), tk); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	team := []notification.Kind{notification.KindTeamMentioned}
	if len(got) != 3 || !slices.Equal(got[e.bob], []notification.Kind{notification.KindMentioned}) ||
		!slices.Equal(got[e.alice], team) || !slices.Equal(got[e.carol], team) {
		t.Errorf("received = %v, want mentioned to bob and team_mentioned to alice and carol", got)
	}
	// メンションされた bob は購読になる(作成者の actor も)。チームのメンバーは購読にしない。
	if subs := e.repo.SubscribersOf(tk.ID); !sameUsers(subs, []user.ID{e.actor, e.bob}) {
		t.Errorf("subscribers = %v, want actor and bob", subs)
	}
}

func TestTaskUpdated_AddedBodyMentionsOnly(t *testing.T) {
	e := newNotifierEnv()
	e.build()
	before := e.taskWithBody(t, mentionUser(e.alice))
	after := before
	after.Body = e.newBody(t, mentionUser(e.alice)+mentionUser(e.bob))

	if err := e.notifier.TaskUpdated(context.Background(), e.ps, e.by(), before, after); err != nil {
		t.Fatal(err)
	}
	got := e.received()
	if len(got) != 1 || !slices.Equal(got[e.bob], []notification.Kind{notification.KindMentioned}) {
		t.Errorf("received = %v, want mentioned only to bob", got)
	}
	if subs := e.repo.SubscribersOf(after.ID); !slices.Contains(subs, e.bob) {
		t.Errorf("subscribers = %v, want bob included", subs)
	}
}

func TestTaskUpdated_RemovedOrReorderedBodyMentionsNotifyNothing(t *testing.T) {
	for name, afterBody := range map[string]func(e *notifierEnv) string{
		"減らした": func(e *notifierEnv) string { return mentionUser(e.bob) },
		"並べ替え": func(e *notifierEnv) string { return mentionUser(e.bob) + mentionUser(e.alice) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newNotifierEnv()
			e.build()
			before := e.taskWithBody(t, mentionUser(e.alice)+mentionUser(e.bob))
			after := before
			after.Body = e.newBody(t, afterBody(e))

			if err := e.notifier.TaskUpdated(context.Background(), e.ps, e.by(), before, after); err != nil {
				t.Fatal(err)
			}
			if got := e.repo.Notifications(); len(got) != 0 {
				t.Errorf("notifications = %v, want none", got)
			}
		})
	}
}

func TestTaskUpdated_BodyMentionAndStatusChange(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	e.build()
	before := e.task()
	if err := e.repo.Subscribe(ctx, e.ws, before.ID, []user.ID{e.carol}); err != nil {
		t.Fatal(err)
	}
	after := before
	after.StatusID = status.NewID()
	after.Body = e.newBody(t, mentionUser(e.bob))

	if err := e.notifier.TaskUpdated(ctx, e.ps, e.by(), before, after); err != nil {
		t.Fatal(err)
	}
	// bob は mentioned(購読にもなるが status_changed は Plan で 1 件にまとまる)、carol は status_changed。
	got := e.received()
	if len(got) != 2 || !slices.Equal(got[e.bob], []notification.Kind{notification.KindMentioned}) ||
		!slices.Equal(got[e.carol], []notification.Kind{notification.KindStatusChanged}) {
		t.Errorf("received = %v, want mentioned to bob and status_changed to carol", got)
	}
	if subs := e.repo.SubscribersOf(after.ID); !slices.Contains(subs, e.bob) {
		t.Errorf("subscribers = %v, want bob included", subs)
	}
}

// サービスアカウントは通知を受け取らない。作ったタスクを購読にせず、購読が残っていても、担当者にされても、メンションされても
// 何も届かない(自動修正のタスクの通知が、誰も読まないサービスアカウントにたまらない)。
func TestNotifier_ServiceAccountReceivesNothing(t *testing.T) {
	ctx := context.Background()
	e := newNotifierEnv()
	sa := user.NewID()
	e.members.Members = append(e.members.Members, workspace.Member{Principal: sa.Principal(), Role: access.RoleMember, ServiceAccount: true})
	e.p.Participants = append(e.p.Participants, project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(sa)})
	e.build()

	created := e.task()
	created.CreatedBy = sa.Principal()
	if err := e.notifier.TaskCreated(ctx, e.ps, activity.ByPrincipal(sa.Principal()), created); err != nil {
		t.Fatal(err)
	}
	if got := e.repo.SubscribersOf(created.ID); len(got) != 0 {
		t.Errorf("subscribers = %v, want none for the service account", got)
	}

	before := e.task()
	if err := e.repo.Subscribe(ctx, e.ws, before.ID, []user.ID{sa, e.alice}); err != nil {
		t.Fatal(err)
	}
	after := before
	after.StatusID = status.NewID()
	after.Assignees = []task.Assignee{userAssignee(sa)}
	if err := e.notifier.TaskUpdated(ctx, e.ps, e.by(), before, after); err != nil {
		t.Fatal(err)
	}
	if err := e.notifier.CommentPosted(ctx, e.ps, e.by(), after, e.comment(t, after, mentionUser(sa)+"見て")); err != nil {
		t.Fatal(err)
	}
	if got := e.received(); len(got[sa]) != 0 || len(got[e.alice]) == 0 {
		t.Errorf("received = %v, want nothing for the service account (alice still gets hers)", got)
	}
}
