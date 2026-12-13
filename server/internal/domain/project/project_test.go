package project_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/calendar"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func userScope(ws workspace.ID, uid user.ID, role access.WorkspaceRole) access.WorkspaceScope {
	return access.GrantWorkspace(uuid.UUID(ws), uid.Principal(), role)
}

func userP(uid user.ID) project.Participant {
	return project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(uid)}
}

func teamP(tid team.ID) project.Participant {
	return project.Participant{Kind: project.ParticipantTeam, ID: uuid.UUID(tid)}
}

// newProject は owner が作った公開・非公開のプロジェクトを返す。
func newProject(t *testing.T, ws workspace.ID, owner user.ID, vis project.Visibility) project.Project {
	t.Helper()
	key, err := project.NewKey("TM")
	if err != nil {
		t.Fatal(err)
	}
	name, err := project.NewName("タスク管理")
	if err != nil {
		t.Fatal(err)
	}
	p, err := project.Create(userScope(ws, owner, access.RoleMember), key, name, project.Description{}, calendar.Period{}, vis)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// ownerScope は p のオーナーのプロジェクトスコープを返す。
func ownerScope(p project.Project) access.ProjectScope {
	ws := userScope(p.WorkspaceID, p.Owner, access.RoleMember)
	return access.GrantProject(ws, uuid.UUID(p.ID), access.ProjectRoleOwner)
}

func participantScope(p project.Project, uid user.ID) access.ProjectScope {
	ws := userScope(p.WorkspaceID, uid, access.RoleMember)
	return access.GrantProject(ws, uuid.UUID(p.ID), access.ProjectRoleParticipant)
}

func hasParticipant(p project.Project, want project.Participant) bool {
	for _, x := range p.Participants {
		if x == want {
			return true
		}
	}
	return false
}

func TestNewKey(t *testing.T) {
	for _, raw := range []string{"TM", "A1", "ABCDEFGHIJ"} {
		if _, err := project.NewKey(raw); err != nil {
			t.Errorf("NewKey(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{"tm", "T", "1A", "ABCDEFGHIJK", "T-M", ""} {
		if _, err := project.NewKey(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewKey(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestNewName(t *testing.T) {
	if n, err := project.NewName("  開発  "); err != nil || n.String() != "開発" {
		t.Errorf("trim: %q, %v", n.String(), err)
	}
	if _, err := project.NewName(strings.Repeat("あ", 100)); err != nil {
		t.Errorf("100 characters: %v", err)
	}
	for _, raw := range []string{"", "   ", strings.Repeat("あ", 101)} {
		if _, err := project.NewName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewName(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestNewDescriptionAndContext(t *testing.T) {
	if _, err := project.NewDescription(strings.Repeat("あ", 2000)); err != nil {
		t.Errorf("description 2000: %v", err)
	}
	if _, err := project.NewDescription(strings.Repeat("あ", 2001)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("description 2001: err = %v, want ErrValidation", err)
	}
	if _, err := project.NewContext(strings.Repeat("あ", 100000)); err != nil {
		t.Errorf("context 100000: %v", err)
	}
	if _, err := project.NewContext(strings.Repeat("あ", 100001)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("context 100001: err = %v, want ErrValidation", err)
	}
}

func TestParseStatusAndVisibility(t *testing.T) {
	for _, raw := range []string{"not_started", "in_progress", "done", "canceled"} {
		if _, err := project.ParseStatus(raw); err != nil {
			t.Errorf("ParseStatus(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{"", "in_review", "Done"} {
		if _, err := project.ParseStatus(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseStatus(%q) err = %v, want ErrValidation", raw, err)
		}
	}
	for _, raw := range []string{"public", "private"} {
		if _, err := project.ParseVisibility(raw); err != nil {
			t.Errorf("ParseVisibility(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{"", "internal"} {
		if _, err := project.ParseVisibility(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseVisibility(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestParseParticipantKind(t *testing.T) {
	for _, raw := range []string{"user", "team", "agent"} {
		if _, err := project.ParseParticipantKind(raw); err != nil {
			t.Errorf("ParseParticipantKind(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{"", "robot", "User"} {
		if _, err := project.ParseParticipantKind(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseParticipantKind(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestCreate(t *testing.T) {
	ws, owner := workspace.NewID(), user.NewID()
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	if p.Owner != owner || !hasParticipant(p, userP(owner)) || !p.Status.IsNotStarted() {
		t.Errorf("owner = %v, participants = %v, status = %s", p.Owner, p.Participants, p.Status)
	}
	key, _ := project.NewKey("TM")
	name, _ := project.NewName("x")
	if _, err := project.Create(userScope(ws, user.NewID(), access.RoleViewer), key, name, project.Description{}, calendar.Period{}, project.VisibilityPublic); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("viewer: err = %v, want ErrForbidden", err)
	}
	agent := access.GrantWorkspace(uuid.UUID(ws), principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}, access.RoleMember)
	if _, err := project.Create(agent, key, name, project.Description{}, calendar.Period{}, project.VisibilityPublic); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent: err = %v, want ErrForbidden", err)
	}
}

func TestRoleFor(t *testing.T) {
	ws, owner, other := workspace.NewID(), user.NewID(), user.NewID()
	tm := team.NewID()
	private := newProject(t, ws, owner, project.VisibilityPrivate)
	private, err := private.AddParticipant(ownerScope(private), teamP(tm), true)
	if err != nil {
		t.Fatal(err)
	}
	privateWithViewer, err := private.AddParticipant(ownerScope(private), userP(other), true)
	if err != nil {
		t.Fatal(err)
	}
	public := newProject(t, ws, owner, project.VisibilityPublic)
	agent := access.GrantWorkspace(uuid.UUID(ws), principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}, access.RoleMember)

	tests := []struct {
		name    string
		p       project.Project
		scope   access.WorkspaceScope
		myTeams []team.ID
		want    access.ProjectRole
		visible bool
	}{
		{"非公開で参加者でない ws 管理者", private, userScope(ws, other, access.RoleAdmin), nil, "", false},
		{"非公開で参加者でない member", private, userScope(ws, other, access.RoleMember), []team.ID{team.NewID()}, "", false},
		{"非公開でチーム経由の参加者", private, userScope(ws, other, access.RoleMember), []team.ID{tm}, access.ProjectRoleParticipant, true},
		{"公開で参加者でない member", public, userScope(ws, other, access.RoleMember), nil, access.ProjectRoleParticipant, true},
		{"公開での ws 管理者", public, userScope(ws, other, access.RoleAdmin), nil, access.ProjectRoleOwner, true},
		{"非公開で参加している ws Viewer", privateWithViewer, userScope(ws, other, access.RoleViewer), nil, access.ProjectRoleViewer, true},
		{"公開での ws Viewer", public, userScope(ws, other, access.RoleViewer), nil, access.ProjectRoleViewer, true},
		{"オーナー", private, userScope(ws, owner, access.RoleMember), nil, access.ProjectRoleOwner, true},
		{"別のワークスペースのスコープ", public, userScope(workspace.NewID(), owner, access.RoleAdmin), nil, "", false},
		{"ws Viewer のオーナー", private, userScope(ws, owner, access.RoleViewer), nil, access.ProjectRoleOwner, true},
		{"非公開で参加している ws 管理者", privateWithViewer, userScope(ws, other, access.RoleAdmin), nil, access.ProjectRoleOwner, true},
		{"非公開でのエージェント", private, agent, nil, "", false},
		{"公開でのエージェント", public, agent, nil, access.ProjectRoleParticipant, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.p.RoleFor(tt.scope, tt.myTeams)
			if ok != tt.visible || got != tt.want {
				t.Errorf("RoleFor = %q, %v, want %q, %v", got, ok, tt.want, tt.visible)
			}
		})
	}
}

func TestRequire_OtherProject(t *testing.T) {
	ws, owner := workspace.NewID(), user.NewID()
	p := newProject(t, ws, owner, project.VisibilityPublic)
	other := newProject(t, ws, owner, project.VisibilityPublic)
	if _, err := p.EditContext(ownerScope(other), project.Context{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestRemoveParticipant_Owner(t *testing.T) {
	ws, owner, member := workspace.NewID(), user.NewID(), user.NewID()
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	p, err := p.AddParticipant(ownerScope(p), userP(member), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.RemoveParticipant(ownerScope(p), userP(owner)); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("remove owner: err = %v, want ErrConflict", err)
	}
	left, err := p.RemoveParticipant(participantScope(p, member), userP(member))
	if err != nil {
		t.Fatalf("leave: %v", err)
	}
	if hasParticipant(left, userP(member)) {
		t.Error("member must be removed")
	}
	if !hasParticipant(p, userP(member)) {
		t.Error("original must not change")
	}
	if _, err := p.RemoveParticipant(ownerScope(p), userP(user.NewID())); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("remove non participant: err = %v, want ErrNotFound", err)
	}
	if _, err := p.RemoveParticipant(participantScope(p, member), userP(owner)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant removes other: err = %v, want ErrForbidden", err)
	}
}

func TestAddParticipant(t *testing.T) {
	ws, owner := workspace.NewID(), user.NewID()
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	tm := teamP(team.NewID())
	if _, err := p.AddParticipant(ownerScope(p), tm, false); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("unknown team: err = %v, want ErrValidation", err)
	}
	ag := project.Participant{Kind: project.ParticipantAgent, ID: uuid.New()}
	if _, err := p.AddParticipant(ownerScope(p), ag, false); !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "unknown agent") {
		t.Errorf("unknown agent: err = %v, want ErrValidation(unknown agent)", err)
	}
	if _, err := p.AddParticipant(participantScope(p, user.NewID()), ag, false); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant adds unknown agent: err = %v, want ErrForbidden", err)
	}
	if _, err := p.AddParticipant(participantScope(p, user.NewID()), tm, true); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant: err = %v, want ErrForbidden", err)
	}
	again, err := p.AddParticipant(ownerScope(p), userP(owner), true)
	if err != nil || len(again.Participants) != 1 {
		t.Errorf("already a participant: %v, %v", again.Participants, err)
	}
}

func TestTransferOwner(t *testing.T) {
	ws, owner, to := workspace.NewID(), user.NewID(), user.NewID()
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	got, err := p.TransferOwner(ownerScope(p), to, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Owner != to || !hasParticipant(got, userP(to)) || !hasParticipant(got, userP(owner)) {
		t.Errorf("owner = %v, participants = %v", got.Owner, got.Participants)
	}
	if _, err := p.TransferOwner(ownerScope(p), to, false); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("non member: err = %v, want ErrValidation", err)
	}
	if _, err := p.TransferOwner(participantScope(p, to), to, true); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant: err = %v, want ErrForbidden", err)
	}
}

func TestArchive(t *testing.T) {
	ws, owner, other := workspace.NewID(), user.NewID(), user.NewID()
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	got, err := p.Archive(ownerScope(p), now)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsArchived() || !got.ArchivedAt.Equal(now) {
		t.Fatalf("ArchivedAt = %v", got.ArchivedAt)
	}
	again, err := got.Archive(ownerScope(p), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !again.ArchivedAt.Equal(now) {
		t.Errorf("re-archive changed ArchivedAt = %v, want %v", again.ArchivedAt, now)
	}
	if _, err := p.Archive(participantScope(p, other), now); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant: err = %v, want ErrForbidden", err)
	}
}

func TestUnarchive(t *testing.T) {
	ws, owner, other := workspace.NewID(), user.NewID(), user.NewID()
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	archived, err := p.Archive(ownerScope(p), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	got, err := archived.Unarchive(ownerScope(p))
	if err != nil {
		t.Fatal(err)
	}
	if got.IsArchived() {
		t.Error("still archived")
	}
	if _, err := p.Unarchive(ownerScope(p)); err != nil {
		t.Errorf("not archived: err = %v", err)
	}
	if _, err := archived.Unarchive(participantScope(p, other)); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant: err = %v, want ErrForbidden", err)
	}
}

func TestUpdateKeepsArchived(t *testing.T) {
	ws, owner := workspace.NewID(), user.NewID()
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	archived, err := p.Archive(ownerScope(p), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	got, err := archived.Update(ownerScope(p), archived.Name, archived.Description, archived.Period, archived.Status, archived.Visibility)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsArchived() {
		t.Error("Update cleared ArchivedAt")
	}
}

func TestCanSee(t *testing.T) {
	ws, owner, u := workspace.NewID(), user.NewID(), user.NewID()
	joined, notJoined := team.NewID(), team.NewID()
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	p, err := p.AddParticipant(ownerScope(p), teamP(joined), true)
	if err != nil {
		t.Fatal(err)
	}
	if !p.CanSee(userP(u), []team.ID{joined}) {
		t.Error("member of joined team must see")
	}
	if p.CanSee(userP(u), []team.ID{notJoined}) {
		t.Error("member of other team must not see")
	}
	if !p.CanSee(userP(owner), nil) {
		t.Error("direct participant must see")
	}
	if !p.CanSee(teamP(joined), nil) || p.CanSee(teamP(notJoined), nil) {
		t.Error("only joined team can see")
	}
	public := newProject(t, ws, owner, project.VisibilityPublic)
	if !public.CanSee(userP(u), nil) {
		t.Error("public project must be visible")
	}
}

// 公開なら誰でも、非公開なら人の参加者か参加チームのメンバーだけが見られる。エージェントは参加者になれないので、
// 非公開は見られない。
func TestVisibleTo(t *testing.T) {
	ws, owner, u := workspace.NewID(), user.NewID(), user.NewID()
	joined, notJoined := team.NewID(), team.NewID()
	agent := principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	p, err := p.AddParticipant(ownerScope(p), teamP(joined), true)
	if err != nil {
		t.Fatal(err)
	}
	public := newProject(t, ws, owner, project.VisibilityPublic)
	cases := []struct {
		name    string
		p       project.Project
		who     principal.Principal
		myTeams []team.ID
		want    bool
	}{
		{"公開・参加していない人", public, u.Principal(), nil, true},
		{"公開・エージェント", public, agent, nil, true},
		{"非公開・人の参加者", p, owner.Principal(), nil, true},
		{"非公開・参加チームのメンバー", p, u.Principal(), []team.ID{joined}, true},
		{"非公開・参加していないチームのメンバー", p, u.Principal(), []team.ID{notJoined}, false},
		{"非公開・参加していない人", p, u.Principal(), nil, false},
		{"非公開・エージェント", p, agent, []team.ID{joined}, false},
	}
	for _, c := range cases {
		if got := c.p.VisibleTo(c.who, c.myTeams); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// エージェントは、非公開なら直接の参加者のときだけ、公開ならいつも見られる。
func TestVisibleTo_AgentParticipant(t *testing.T) {
	ws, owner := workspace.NewID(), user.NewID()
	joined := principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}
	other := principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	p, err := p.AddParticipant(ownerScope(p), project.Participant{Kind: project.ParticipantAgent, ID: joined.ID}, true)
	if err != nil {
		t.Fatal(err)
	}
	public := newProject(t, ws, owner, project.VisibilityPublic)
	if !p.VisibleTo(joined, nil) {
		t.Error("private: participant agent must see the project")
	}
	if p.VisibleTo(other, nil) {
		t.Error("private: non-participant agent must not see the project")
	}
	if !public.VisibleTo(other, nil) {
		t.Error("public: any agent must see the project")
	}
	// 人の参加者と同じ ID でも、種類が違えば見えない。
	if p.VisibleTo(principal.Principal{Kind: principal.KindUser, ID: joined.ID}, nil) {
		t.Error("a user with the agent's id must not see the project")
	}
}

// チームは、公開プロジェクトならどれでも、非公開なら参加チームだけが見られる。
func TestHasTeamAccess(t *testing.T) {
	ws, owner := workspace.NewID(), user.NewID()
	joined, notJoined := team.NewID(), team.NewID()
	p := newProject(t, ws, owner, project.VisibilityPrivate)
	p, err := p.AddParticipant(ownerScope(p), teamP(joined), true)
	if err != nil {
		t.Fatal(err)
	}
	if !p.HasTeamAccess(joined) || p.HasTeamAccess(notJoined) {
		t.Error("private: only the joined team must have access")
	}
	public := newProject(t, ws, owner, project.VisibilityPublic)
	if !public.HasTeamAccess(notJoined) {
		t.Error("public: every team must have access")
	}
}
