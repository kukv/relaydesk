// Package appnotification は通知の作成とタスクの購読のユースケース。通知は、タスクやコメントを変える操作
// (apptask・appcomment)が同じトランザクションの中で Notifier を呼んで作る。
package appnotification

import (
	"context"
	"slices"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// NotifierDeps は Notifier が使う Repository と、他のコンテキストの読み取り。
type NotifierDeps struct {
	Repo     Repository
	Projects ProjectReader
	Members  MemberReader
	Teams    TeamLister
	Events   app.Publisher
	Now      func() time.Time
}

// Notifier はタスクとコメントの変更から通知を作り、自動の購読を足す。どのメソッドも、変更を保存したのと同じ
// トランザクションの中で、変更に使った ProjectScope と、変更の行為者 by(人・エージェント・ルール)で呼ぶ。
// 宛先は notification.Plan で決め、受け取れるのは「ワークスペースのメンバーの人(サービスアカウントを除く)で、そのプロジェクトを
// 見られる人」だけ。サービスアカウントは誰も読まないので、作ったタスクも購読にしない。
type Notifier struct {
	repo     Repository
	projects ProjectReader
	members  MemberReader
	teams    TeamLister
	events   app.Publisher
	now      func() time.Time
}

func NewNotifier(d NotifierDeps) *Notifier {
	return &Notifier{
		repo:     d.Repo,
		projects: d.Projects,
		members:  d.Members,
		teams:    d.Teams,
		events:   d.Events,
		now:      d.Now,
	}
}

// TaskCreated は作成者(人。サービスアカウントを除く)と人の担当者を購読にし、担当者(人と、チームのメンバー)へ assigned を送る。
// 本文でメンションされた人も購読にし、メンションされた人へ mentioned、チームのメンバーへ team_mentioned を送る。
func (n *Notifier) TaskCreated(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task) error {
	a, err := n.audience(ctx, ps)
	if err != nil {
		return err
	}
	users, reasons := a.assigned(t.Assignees)
	subs := a.receivers(users)
	mentioned, err := n.mention(ctx, by, a, t, mention.Parse(t.Body.String()))
	if err != nil {
		return err
	}
	reasons = append(reasons, mentioned...)
	if creator := user.ID(t.CreatedBy.ID); t.CreatedBy.Kind.IsUser() && !a.serviceAccounts[creator] {
		subs = append(subs, creator)
	}
	if err := n.repo.Subscribe(ctx, t.WorkspaceID, t.ID, subs); err != nil {
		return err
	}
	return n.send(ctx, by, a, t, comment.Comment{}, false, reasons)
}

// TaskUpdated は足された人の担当者を購読にして、足された担当者(人と、チームのメンバー)へ assigned を送る。
// 本文に足されたメンションの相手にだけ、購読と mentioned・team_mentioned を足す。
// ステータスが変わったら購読者へ status_changed を送る。ほかの項目の変更では何もしない。
func (n *Notifier) TaskUpdated(ctx context.Context, ps access.ProjectScope, by activity.Actor, before, after task.Task) error {
	added := []task.Assignee{}
	for _, x := range after.Assignees {
		if !slices.Contains(before.Assignees, x) {
			added = append(added, x)
		}
	}
	addedMentions := mention.Added(before.Body.String(), after.Body.String())
	statusChanged := before.StatusID != after.StatusID
	if len(added) == 0 && len(addedMentions) == 0 && !statusChanged {
		return nil
	}
	a, err := n.audience(ctx, ps)
	if err != nil {
		return err
	}
	users, reasons := a.assigned(added)
	if err := n.repo.Subscribe(ctx, after.WorkspaceID, after.ID, a.receivers(users)); err != nil {
		return err
	}
	if len(addedMentions) > 0 {
		mentioned, err := n.mention(ctx, by, a, after, addedMentions)
		if err != nil {
			return err
		}
		reasons = append(reasons, mentioned...)
	}
	if statusChanged {
		subs, err := n.repo.Subscribers(ctx, ps, after.ID)
		if err != nil {
			return err
		}
		reasons = append(reasons, each(notification.KindStatusChanged, subs)...)
	}
	return n.send(ctx, by, a, after, comment.Comment{}, false, reasons)
}

// CommentPosted はメンションされた人を購読にし、メンションされた人へ mentioned、メンションされたチームのメンバーへ
// team_mentioned、購読者へ commented を送る。ルールのコメントはメンションを読まない。
func (n *Notifier) CommentPosted(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment) error {
	return n.commentPosted(ctx, ps, by, t, c, nil)
}

// QuestionPosted はエージェントの質問 c を通知する。メンションと購読は CommentPosted と同じで(宛先のメンションは
// 本文にあるので、購読もそちらで入る)、宛先 to の人と、チームのメンバーへは mentioned・team_mentioned の代わりに
// agent_question を送る。
func (n *Notifier) QuestionPosted(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment, to []mention.Mention) error {
	return n.commentPosted(ctx, ps, by, t, c, to)
}

// commentPosted は CommentPosted の本体。asked は質問の宛先で、人とチームのメンバーへ agent_question の理由を足す。
func (n *Notifier) commentPosted(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment, asked []mention.Mention) error {
	a, err := n.audience(ctx, ps)
	if err != nil {
		return err
	}
	reasons := []notification.Reason{}
	if !c.ByRule() {
		if reasons, err = n.mention(ctx, by, a, t, mention.Parse(c.Body.String())); err != nil {
			return err
		}
	}
	reasons = append(reasons, a.asked(asked)...)
	subs, err := n.repo.Subscribers(ctx, ps, t.ID)
	if err != nil {
		return err
	}
	reasons = append(reasons, each(notification.KindCommented, subs)...)
	return n.send(ctx, by, a, t, c, true, reasons)
}

// CommentEdited は編集で足されたメンションの相手にだけ、CommentPosted と同じく購読と mentioned・team_mentioned を
// 足す。購読者への commented は送らない。
func (n *Notifier) CommentEdited(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, before, after comment.Comment) error {
	added := mention.Added(before.Body.String(), after.Body.String())
	if len(added) == 0 {
		return nil
	}
	a, err := n.audience(ctx, ps)
	if err != nil {
		return err
	}
	reasons, err := n.mention(ctx, by, a, t, added)
	if err != nil {
		return err
	}
	return n.send(ctx, by, a, t, after, true, reasons)
}

// mention はメンションの相手のうち、受け取れる人(行為者本人を除く)を購読にし、通知の理由を返す。本人は購読にしないが、
// 本人へのメンションの通知は理由に残るので Plan で届く。人は mentioned、
// チームはメンバーへ team_mentioned(購読にはしない)。エージェントへのメンションは無視する。
func (n *Notifier) mention(ctx context.Context, by activity.Actor, a audience, t task.Task, ms []mention.Mention) ([]notification.Reason, error) {
	users := []user.ID{}
	reasons := []notification.Reason{}
	for _, m := range ms {
		switch {
		case m.Kind.IsUser():
			u := user.ID(m.ID)
			if u.Principal() != by.Principal {
				users = append(users, u)
			}
			reasons = append(reasons, notification.Reason{Kind: notification.KindMentioned, To: u})
		case m.Kind.IsTeam():
			reasons = append(reasons, each(notification.KindTeamMentioned, a.teamMembers[team.ID(m.ID)])...)
		}
	}
	if err := n.repo.Subscribe(ctx, t.WorkspaceID, t.ID, a.receivers(users)); err != nil {
		return nil, err
	}
	return reasons, nil
}

// send は理由から宛先を決めて通知を保存し、宛先ごとに NotificationChanged を出す。hasComment ならコメント c の通知。
func (n *Notifier) send(ctx context.Context, by activity.Actor, a audience, t task.Task, c comment.Comment, hasComment bool, reasons []notification.Reason) error {
	planned := notification.Plan(by, reasons, a.canReceive)
	if len(planned) == 0 {
		return nil
	}
	now := n.now()
	ns := make([]notification.Notification, 0, len(planned))
	for _, r := range planned {
		ns = append(ns, notification.New(t.WorkspaceID, r.To, r.Kind, t.ID, c.ID, hasComment, by, now))
	}
	if err := n.repo.Insert(ctx, ns); err != nil {
		return err
	}
	for _, x := range ns {
		n.events.Publish(ctx, app.NotificationChanged{WorkspaceID: x.WorkspaceID, Recipient: x.Recipient})
	}
	return nil
}

// audience はプロジェクトと、それを見られるかの判定に要るワークスペースのメンバーとチーム。members は通知を受け取れる人の
// メンバーで、サービスアカウント(serviceAccounts)は入れない。
type audience struct {
	project         project.Project
	members         map[user.ID]bool
	serviceAccounts map[user.ID]bool
	teamMembers     map[team.ID][]user.ID
	teamsOf         map[user.ID][]team.ID
}

func (n *Notifier) audience(ctx context.Context, ps access.ProjectScope) (audience, error) {
	p, err := n.projects.Find(ctx, ps.Workspace(), project.ID(ps.ProjectID()))
	if err != nil {
		return audience{}, err
	}
	w, err := n.members.Find(ctx, ps.Workspace())
	if err != nil {
		return audience{}, err
	}
	ts, err := n.teams.List(ctx, ps.Workspace())
	if err != nil {
		return audience{}, err
	}
	a := audience{
		project: p, members: map[user.ID]bool{}, serviceAccounts: map[user.ID]bool{},
		teamMembers: map[team.ID][]user.ID{}, teamsOf: map[user.ID][]team.ID{},
	}
	for _, m := range w.Members {
		switch {
		case m.IsServiceAccount():
			a.serviceAccounts[user.ID(m.Principal.ID)] = true
		case m.Principal.Kind.IsUser():
			a.members[user.ID(m.Principal.ID)] = true
		}
	}
	for _, t := range ts {
		for _, m := range t.Members {
			a.teamMembers[t.ID] = append(a.teamMembers[t.ID], m.UserID)
			a.teamsOf[m.UserID] = append(a.teamsOf[m.UserID], t.ID)
		}
	}
	return a, nil
}

// canReceive は u がワークスペースのメンバーの人(サービスアカウントを除く)で、プロジェクトを見られるかを返す。
func (a audience) canReceive(u user.ID) bool {
	return a.members[u] && a.project.VisibleTo(u.Principal(), a.teamsOf[u])
}

// receivers は users のうち受け取れる人を返す。
func (a audience) receivers(users []user.ID) []user.ID {
	out := make([]user.ID, 0, len(users))
	for _, u := range users {
		if a.canReceive(u) {
			out = append(out, u)
		}
	}
	return out
}

// assigned は担当者のうち人の ID と、担当者(人と、チームのメンバー)への assigned の理由を返す。
// エージェントの担当者は何も返さない。
func (a audience) assigned(as []task.Assignee) ([]user.ID, []notification.Reason) {
	users := []user.ID{}
	reasons := []notification.Reason{}
	for _, x := range as {
		switch {
		case x.Kind.IsUser():
			users = append(users, user.ID(x.ID))
			reasons = append(reasons, notification.Reason{Kind: notification.KindAssigned, To: user.ID(x.ID)})
		case x.Kind.IsTeam():
			reasons = append(reasons, each(notification.KindAssigned, a.teamMembers[team.ID(x.ID)])...)
		}
	}
	return users, reasons
}

// asked は質問の宛先(人と、チームのメンバー)への agent_question の理由を返す。エージェントの宛先は何も返さない。
func (a audience) asked(to []mention.Mention) []notification.Reason {
	reasons := []notification.Reason{}
	for _, m := range to {
		switch {
		case m.Kind.IsUser():
			reasons = append(reasons, notification.Reason{Kind: notification.KindAgentQuestion, To: user.ID(m.ID)})
		case m.Kind.IsTeam():
			reasons = append(reasons, each(notification.KindAgentQuestion, a.teamMembers[team.ID(m.ID)])...)
		}
	}
	return reasons
}

// each は users のそれぞれへの kind の理由を返す。
func each(kind notification.Kind, users []user.ID) []notification.Reason {
	out := make([]notification.Reason, 0, len(users))
	for _, u := range users {
		out = append(out, notification.Reason{Kind: kind, To: u})
	}
	return out
}
