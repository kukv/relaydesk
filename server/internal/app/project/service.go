// Package appproject はプロジェクトのユースケース。プロジェクトの中の読み書きのスコープ(ProjectScope)を作る。
package appproject

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type Service struct {
	repo    Repository
	scopes  Scoper
	members MembershipChecker
	teams   TeamFinder
	agents  Agents
	tx      app.TxRunner
	events  app.Publisher
	now     func() time.Time
}

func NewService(repo Repository, scopes Scoper, members MembershipChecker, teams TeamFinder, agents Agents, tx app.TxRunner, events app.Publisher) *Service {
	return &Service{repo: repo, scopes: scopes, members: members, teams: teams, agents: agents, tx: tx, events: events, now: time.Now}
}

// View はプロジェクトと、行為者のそのプロジェクトでの実効ロール。
type View struct {
	Project project.Project
	MyRole  access.ProjectRole
}

// resolved は ProjectScope を作るときに読んだもの。
type resolved struct {
	ps      access.ProjectScope
	project project.Project
	myTeams []team.ID
}

// ProjectScope は actor がプロジェクト id で操作するためのスコープを返す。ワークスペースのメンバーでない、
// プロジェクトが無い、見られない(非公開で参加者でない)のいずれも、区別せず ErrNotFound を返す。
// ProjectScope を作ってよいのはここだけ。
func (s *Service) ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error) {
	r, err := s.resolve(ctx, actor, ws, id)
	if err != nil {
		return access.ProjectScope{}, err
	}
	return r.ps, nil
}

// LockedProjectScope はワークスペースの行を FOR SHARE で押さえてから ProjectScope を作る。トランザクションの中で
// 呼び、プロジェクトとタスクを変える操作はすべてここから始める。メンバーを外す操作(ワークスペースの行を FOR UPDATE)
// と直列になるので、外す前に読んだ所属や参加者で保存しない。
func (s *Service) LockedProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error) {
	r, err := s.lockedResolve(ctx, actor, ws, id)
	if err != nil {
		return access.ProjectScope{}, err
	}
	return r.ps, nil
}

// AgentProjectScope はエージェント a がプロジェクト id で操作するためのスコープを返す。役割は人と同じ RoleFor で
// 求める(エージェントはチームに入らないので、チームは引かない)。a が ws のエージェントでない・プロジェクトが無い・
// 見られない(非公開で参加者でない)のいずれも、区別せず ErrNotFound。apptask・appcomment の *AsAgent だけが呼ぶ。
func (s *Service) AgentProjectScope(ctx context.Context, ws workspace.ID, a agent.ID, id project.ID) (access.ProjectScope, error) {
	scope, err := s.scopes.AgentScope(ctx, ws, a)
	if err != nil {
		return access.ProjectScope{}, err
	}
	p, err := s.repo.Find(ctx, scope, id)
	if err != nil {
		return access.ProjectScope{}, err
	}
	return grant(scope, p, nil)
}

// LockedAgentProjectScope はワークスペースの行を FOR SHARE で押さえてから AgentProjectScope を作る。トランザクションの
// 中で呼び、エージェントとしてタスクとコメントを変える操作はここから始める。
func (s *Service) LockedAgentProjectScope(ctx context.Context, ws workspace.ID, a agent.ID, id project.ID) (access.ProjectScope, error) {
	if err := s.members.LockWorkspaceShared(ctx, ws); err != nil {
		return access.ProjectScope{}, err
	}
	return s.AgentProjectScope(ctx, ws, a, id)
}

// AutomationScope は自動化(ルール)がプロジェクト id の中で書くためのスコープを返す。ワークスペースの行を
// FOR SHARE で押さえ、プロジェクトがあれば access.GrantAutomation を返す。無ければ ErrNotFound。トランザクションの
// 中で、worker の apprule(apptask・appcomment の自動化の経路を通して)と appgithub の取り込み(apptask の PR の
// 経路と、紐づけの履歴のスコープと、WorkRepoService.LinksByKeyFrom)だけが呼ぶ。主体を持たないので可視性では
// 絞らない(そのプロジェクトの中だけで動く)。access.GrantAutomation を呼ぶのはここだけ。
func (s *Service) AutomationScope(ctx context.Context, ws workspace.ID, id project.ID) (access.ProjectScope, error) {
	if err := s.members.LockWorkspaceShared(ctx, ws); err != nil {
		return access.ProjectScope{}, err
	}
	ps := access.GrantAutomation(uuid.UUID(ws), uuid.UUID(id))
	if _, err := s.repo.Find(ctx, ps.Workspace(), id); err != nil {
		return access.ProjectScope{}, err
	}
	return ps, nil
}

// Create はプロジェクトを作る。作成者がオーナーになる。
func (s *Service) Create(ctx context.Context, actor user.ID, ws workspace.ID, key project.Key, name project.Name,
	desc project.Description, period calendar.Period, vis project.Visibility,
) (View, error) {
	var created View
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		if err := s.members.LockWorkspaceShared(ctx, ws); err != nil {
			return err
		}
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		p, err := project.Create(scope, key, name, desc, period, vis)
		if err != nil {
			return err
		}
		if err := s.repo.Create(ctx, p); err != nil {
			return err
		}
		// 作成者はオーナーで人の参加者でもあるので、所属するチームによらず見えて owner になる。
		s.events.Publish(ctx, app.ProjectChanged{WorkspaceID: ws, ProjectID: p.ID})
		role, _ := p.RoleFor(scope, nil)
		created = View{Project: p, MyRole: role}
		return nil
	})
	if err != nil {
		return View{}, err
	}
	return created, nil
}

// List は actor が見られるプロジェクトを作成順に返す。
func (s *Service) List(ctx context.Context, actor user.ID, ws workspace.ID) ([]View, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return nil, err
	}
	myTeams, err := s.myTeams(ctx, scope, actor)
	if err != nil {
		return nil, err
	}
	list, err := s.repo.List(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(list))
	for _, p := range list {
		role, ok := p.RoleFor(scope, myTeams)
		if !ok {
			// 一覧の行・参加者・自分のチームは別々の文で読むので、同時のチームや参加者の変更で visibleProjectIDs と
			// RoleFor が食い違うことがある。見えない側に倒して一覧から除く。
			slog.Warn("project listed but not visible by RoleFor", "project_id", p.ID.String())
			continue
		}
		out = append(out, View{Project: p, MyRole: role})
	}
	return out, nil
}

// Get はプロジェクトを返す。
func (s *Service) Get(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (View, error) {
	r, err := s.resolve(ctx, actor, ws, id)
	if err != nil {
		return View{}, err
	}
	if err := r.ps.Require(access.PermProjectRead); err != nil {
		return View{}, err
	}
	return View{Project: r.project, MyRole: r.ps.Role()}, nil
}

// MentionCandidates はプロジェクトのコメントでメンションできる相手。
type MentionCandidates struct {
	Members []workspace.Member
	Teams   []team.Team
}

// MentionCandidates はプロジェクトを見られるワークスペースのメンバー(人とエージェント。サービスアカウントは除く)と、
// プロジェクトを見られるチーム(公開ならすべて、非公開なら参加チーム)を、それぞれ名前順に返す。
func (s *Service) MentionCandidates(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (MentionCandidates, error) {
	r, err := s.resolve(ctx, actor, ws, id)
	if err != nil {
		return MentionCandidates{}, err
	}
	if err := r.ps.Require(access.PermProjectRead); err != nil {
		return MentionCandidates{}, err
	}
	w, err := s.members.Find(ctx, r.ps.Workspace())
	if err != nil {
		return MentionCandidates{}, err
	}
	teams, err := s.teams.List(ctx, r.ps.Workspace())
	if err != nil {
		return MentionCandidates{}, err
	}
	teamsOf := map[user.ID][]team.ID{}
	out := MentionCandidates{Members: []workspace.Member{}, Teams: []team.Team{}}
	for _, t := range teams {
		for _, m := range t.Members {
			teamsOf[m.UserID] = append(teamsOf[m.UserID], t.ID)
		}
		if r.project.HasTeamAccess(t.ID) {
			out.Teams = append(out.Teams, t)
		}
	}
	for _, m := range w.Members {
		// サービスアカウントは人ではないので、メンションしても読む人がいない。
		if m.IsServiceAccount() {
			continue
		}
		if r.project.VisibleTo(m.Principal, teamsOf[user.ID(m.Principal.ID)]) {
			out.Members = append(out.Members, m)
		}
	}
	slices.SortFunc(out.Members, func(a, b workspace.Member) int {
		return cmp.Or(cmp.Compare(a.DisplayName.String(), b.DisplayName.String()), slices.Compare(a.Principal.ID[:], b.Principal.ID[:]))
	})
	slices.SortFunc(out.Teams, func(a, b team.Team) int {
		return cmp.Or(cmp.Compare(a.Name.String(), b.Name.String()), slices.Compare(a.ID[:], b.ID[:]))
	})
	return out, nil
}

// Update はプロジェクトの名前・説明・期間・状態・公開範囲を変える。
func (s *Service) Update(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, name project.Name,
	desc project.Description, period calendar.Period, status project.Status, vis project.Visibility,
) (View, error) {
	return s.mutate(ctx, actor, ws, id, func(ps access.ProjectScope, p project.Project) (project.Project, error) {
		return p.Update(ps, name, desc, period, status, vis)
	})
}

// TransferOwner はオーナーを to に移す。to がワークスペースのメンバーでなければ ErrValidation(権限の判定の後)。
// to がサービスアカウントなら ErrForbidden。
func (s *Service) TransferOwner(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, to user.ID) (View, error) {
	var saved View
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.lockedResolve(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		member, err := s.isWorkspaceMember(ctx, ws, to)
		if err != nil {
			return err
		}
		sa, err := s.isServiceAccount(ctx, r.ps.Workspace(), project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(to)})
		if err != nil {
			return err
		}
		saved, err = s.apply(ctx, r, func(ps access.ProjectScope, p project.Project) (project.Project, error) {
			if err := project.RequireHumanOwner(sa); err != nil {
				return project.Project{}, err
			}
			return p.TransferOwner(ps, to, member)
		})
		return err
	})
	if err != nil {
		return View{}, err
	}
	return saved, nil
}

// Archive はプロジェクトをアーカイブする。すでにアーカイブ済みなら日時を変えない。
func (s *Service) Archive(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (View, error) {
	return s.mutate(ctx, actor, ws, id, func(ps access.ProjectScope, p project.Project) (project.Project, error) {
		return p.Archive(ps, s.now())
	})
}

// Unarchive はプロジェクトのアーカイブを解く。
func (s *Service) Unarchive(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (View, error) {
	return s.mutate(ctx, actor, ws, id, func(ps access.ProjectScope, p project.Project) (project.Project, error) {
		return p.Unarchive(ps)
	})
}

// AddParticipant は x を参加者に加える。人ならワークスペースのメンバー、チームならワークスペースのチーム、
// エージェントならワークスペースのエージェントでなければ ErrValidation(権限の判定の後)。自動化のサービスアカウントは
// ErrForbidden(参加は自動修正の設定だけで変わる)。チームの行はプロジェクトの行より先に FOR SHARE で押さえ、加える途中でチームが
// 削除されて、消えたチームが参加者に残ることを防ぐ。
func (s *Service) AddParticipant(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, x project.Participant) (View, error) {
	var saved View
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.lockedResolve(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		exists, err := s.participantExists(ctx, r.ps.Workspace(), x)
		if err != nil {
			return err
		}
		automation, err := s.isAutomation(ctx, r.ps.Workspace(), x)
		if err != nil {
			return err
		}
		saved, err = s.apply(ctx, r, func(ps access.ProjectScope, p project.Project) (project.Project, error) {
			if err := project.RequireManualChange(automation); err != nil {
				return project.Project{}, err
			}
			return p.AddParticipant(ps, x, exists)
		})
		return err
	})
	if err != nil {
		return View{}, err
	}
	return saved, nil
}

// RemoveParticipant は x を参加者から外す(本人なら脱退)。自動化のサービスアカウントは ErrForbidden(参加は自動修正の設定だけで
// 変わる)。
func (s *Service) RemoveParticipant(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, x project.Participant) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.lockedResolve(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		automation, err := s.isAutomation(ctx, r.ps.Workspace(), x)
		if err != nil {
			return err
		}
		_, err = s.apply(ctx, r, func(ps access.ProjectScope, p project.Project) (project.Project, error) {
			if err := project.RequireManualChange(automation); err != nil {
				return project.Project{}, err
			}
			return p.RemoveParticipant(ps, x)
		})
		return err
	})
}

// ListMilestones はプロジェクトのマイルストーンを期限の昇順で返す。
func (s *Service) ListMilestones(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) ([]project.Milestone, error) {
	ps, err := s.ProjectScope(ctx, actor, ws, id)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.repo.ListMilestones(ctx, ps)
}

// CreateMilestone はプロジェクトにマイルストーンを作る。ProjectScope はワークスペースの行を押さえた後の状態で作る。
func (s *Service) CreateMilestone(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, name project.Name,
	desc project.Description, period calendar.Period,
) (project.Milestone, error) {
	var created project.Milestone
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.LockedProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		created, err = project.NewMilestone(ps, name, desc, period)
		if err != nil {
			return err
		}
		if err := s.repo.CreateMilestone(ctx, ps, created); err != nil {
			return err
		}
		s.events.Publish(ctx, app.ProjectChanged{WorkspaceID: ws, ProjectID: id})
		return nil
	})
	if err != nil {
		return project.Milestone{}, err
	}
	return created, nil
}

// UpdateMilestone はマイルストーンの名前・説明・期間・状態を変える。
func (s *Service) UpdateMilestone(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, mid project.MilestoneID,
	name project.Name, desc project.Description, period calendar.Period, status project.Status,
) (project.Milestone, error) {
	var saved project.Milestone
	err := s.mutateMilestone(ctx, actor, ws, id, mid, func(ctx context.Context, ps access.ProjectScope, m project.Milestone) error {
		var err error
		if saved, err = m.Update(ps, name, desc, period, status); err != nil {
			return err
		}
		if err := s.repo.SaveMilestone(ctx, ps, saved); err != nil {
			return err
		}
		s.events.Publish(ctx, app.ProjectChanged{WorkspaceID: ws, ProjectID: id})
		return nil
	})
	if err != nil {
		return project.Milestone{}, err
	}
	return saved, nil
}

// DeleteMilestone はマイルストーンを削除する。
func (s *Service) DeleteMilestone(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, mid project.MilestoneID) error {
	return s.mutateMilestone(ctx, actor, ws, id, mid, func(ctx context.Context, ps access.ProjectScope, m project.Milestone) error {
		if err := m.CanDelete(ps); err != nil {
			return err
		}
		if err := s.repo.DeleteMilestone(ctx, ps, m.ID); err != nil {
			return err
		}
		s.events.Publish(ctx, app.ProjectChanged{WorkspaceID: ws, ProjectID: id})
		return nil
	})
}

// mutateMilestone はワークスペースの行を押さえ、マイルストーンの行を FOR UPDATE で読んでから、実効ロールを
// 読み直して change を呼ぶ。ロック順はカタログ(マイルストーン)→ プロジェクトなので、プロジェクトの行は押さえず、
// ロックを待つ間に非公開にされた・ロールが変わったときのために、ロックした後の状態で ProjectScope を作り直す。
func (s *Service) mutateMilestone(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, mid project.MilestoneID,
	change func(context.Context, access.ProjectScope, project.Milestone) error,
) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.LockedProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		m, err := s.repo.FindMilestoneForUpdate(ctx, first, mid)
		if err != nil {
			return err
		}
		ps, err := s.ProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		return change(ctx, ps, m)
	})
}

// resolve はワークスペースのスコープを作り、プロジェクトと行為者のチームを読んで実効ロールを求める。
func (s *Service) resolve(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (resolved, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return resolved{}, err
	}
	p, err := s.repo.Find(ctx, scope, id)
	if err != nil {
		return resolved{}, err
	}
	myTeams, err := s.myTeams(ctx, scope, actor)
	if err != nil {
		return resolved{}, err
	}
	ps, err := grant(scope, p, myTeams)
	if err != nil {
		return resolved{}, err
	}
	return resolved{ps: ps, project: p, myTeams: myTeams}, nil
}

// grant は p での行為者の実効ロールを求めて ProjectScope を作る。見えなければ ErrNotFound。
// access.GrantProject を呼ぶのはここだけ。
func grant(scope access.WorkspaceScope, p project.Project, myTeams []team.ID) (access.ProjectScope, error) {
	role, ok := p.RoleFor(scope, myTeams)
	if !ok {
		return access.ProjectScope{}, fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	return access.GrantProject(scope, uuid.UUID(p.ID), role), nil
}

// lockedResolve はワークスペースの行を FOR SHARE で押さえてから resolve する。トランザクションの中で呼ぶ。
// ワークスペースが無ければ ErrNotFound で、非メンバーと区別しない。
func (s *Service) lockedResolve(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (resolved, error) {
	if err := s.members.LockWorkspaceShared(ctx, ws); err != nil {
		return resolved{}, err
	}
	return s.resolve(ctx, actor, ws, id)
}

func (s *Service) myTeams(ctx context.Context, scope access.WorkspaceScope, actor user.ID) ([]team.ID, error) {
	ts, err := s.teams.ListByMember(ctx, scope, actor)
	if err != nil {
		return nil, err
	}
	ids := make([]team.ID, 0, len(ts))
	for _, t := range ts {
		ids = append(ids, t.ID)
	}
	return ids, nil
}

// mutate はワークスペースの行を押さえてスコープを作り、apply でプロジェクトを変えて保存する。
func (s *Service) mutate(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID,
	change func(access.ProjectScope, project.Project) (project.Project, error),
) (View, error) {
	var saved View
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.lockedResolve(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		saved, err = s.apply(ctx, r, change)
		return err
	})
	if err != nil {
		return View{}, err
	}
	return saved, nil
}

// apply はプロジェクトの行をロックして読み、ロックした後の状態で実効ロールを求め直してから change を適用して
// 保存する。ProjectScope はロックの前に読んだ状態で作るので、待つ間に非公開にされた・オーナーを移されたときに、
// 失った権限のまま書かないため(見えなくなっていれば ErrNotFound)。トランザクションの中で呼ぶ。
// 返す実効ロールは変えた後のもの(オーナーを移した元のオーナーは participant になる)。変えた結果、本人から
// 見えなくなる(参加者でないワークスペース管理者が非公開にした)ときは、操作したときのロールを返す。
func (s *Service) apply(ctx context.Context, r resolved,
	change func(access.ProjectScope, project.Project) (project.Project, error),
) (View, error) {
	p, err := s.repo.FindForUpdate(ctx, r.ps)
	if err != nil {
		return View{}, err
	}
	ps, err := grant(r.ps.Workspace(), p, r.myTeams)
	if err != nil {
		return View{}, err
	}
	p, err = change(ps, p)
	if err != nil {
		return View{}, err
	}
	if err := s.repo.Save(ctx, ps, p); err != nil {
		return View{}, err
	}
	s.events.Publish(ctx, app.ProjectChanged{WorkspaceID: workspace.ID(ps.Workspace().WorkspaceID()), ProjectID: p.ID})
	role := ps.Role()
	if after, ok := p.RoleFor(ps.Workspace(), r.myTeams); ok {
		role = after
	}
	return View{Project: p, MyRole: role}, nil
}

// participantExists は x が、人ならワークスペースのメンバーか、チームならワークスペースのチームか、エージェントなら
// ワークスペースのエージェントかを返す。チームの行は FOR SHARE で押さえる。エージェントの行は押さえない(呼び出し側が
// ワークスペースの行を FOR SHARE で押さえており、エージェントの削除と直列になる)。無いことは false で返し、権限の
// 判定より先にエラーにしない。
func (s *Service) participantExists(ctx context.Context, scope access.WorkspaceScope, x project.Participant) (bool, error) {
	if x.Kind.IsUser() {
		return s.isWorkspaceMember(ctx, workspace.ID(scope.WorkspaceID()), user.ID(x.ID))
	}
	if x.Kind.IsAgent() {
		return s.agents.Exists(ctx, workspace.ID(scope.WorkspaceID()), x.ID)
	}
	_, err := s.teams.FindSharedMany(ctx, scope, []team.ID{team.ID(x.ID)})
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, domain.ErrValidation):
		return false, nil
	default:
		return false, err
	}
}

// isServiceAccount は x がワークスペースのサービスアカウントの人の参加者かを返す。チーム・エージェントとメンバーでない人は
// false。
func (s *Service) isServiceAccount(ctx context.Context, scope access.WorkspaceScope, x project.Participant) (bool, error) {
	m, ok, err := s.userMember(ctx, scope, x)
	return ok && m.IsServiceAccount(), err
}

// isAutomation は x がワークスペースの自動化のサービスアカウントかを返す。
func (s *Service) isAutomation(ctx context.Context, scope access.WorkspaceScope, x project.Participant) (bool, error) {
	m, ok, err := s.userMember(ctx, scope, x)
	return ok && m.IsAutomation(), err
}

// userMember は x が人の参加者でワークスペースのメンバーなら、そのメンバーを返す。
func (s *Service) userMember(ctx context.Context, scope access.WorkspaceScope, x project.Participant) (workspace.Member, bool, error) {
	if !x.Kind.IsUser() {
		return workspace.Member{}, false, nil
	}
	w, err := s.members.Find(ctx, scope)
	if err != nil {
		return workspace.Member{}, false, err
	}
	m, ok := w.MemberOf(user.ID(x.ID).Principal())
	return m, ok, nil
}

// isWorkspaceMember は uid がワークスペースのメンバーかを返す。ErrNotFound だけを false にし、他のエラーは返す。
func (s *Service) isWorkspaceMember(ctx context.Context, ws workspace.ID, uid user.ID) (bool, error) {
	_, err := s.members.FindMembership(ctx, ws, uid.Principal())
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, domain.ErrNotFound):
		return false, nil
	default:
		return false, err
	}
}
