package project_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// autofixScopes はプロジェクト pid の持ち主・参加者のスコープと、別のプロジェクトの持ち主のスコープを返す。
func autofixScopes(pid project.ID) (owner, participant, other access.ProjectScope) {
	ws := access.GrantWorkspace(uuid.New(), user.ID(uuid.New()).Principal(), access.RoleMember)
	return access.GrantProject(ws, uuid.UUID(pid), access.ProjectRoleOwner),
		access.GrantProject(ws, uuid.UUID(pid), access.ProjectRoleParticipant),
		access.GrantProject(ws, uuid.New(), access.ProjectRoleOwner)
}

// 設定を変えられるのはプロジェクトを管理できる人(PermProjectManage)だけ。参加者は ErrForbidden、別のプロジェクトの
// スコープは存在を漏らさないよう ErrNotFound。
func TestAutofixSettings_EnableRequiresManage(t *testing.T) {
	pid := project.NewID()
	owner, participant, other := autofixScopes(pid)
	s := project.DefaultAutofixSettings(pid)
	repo, a, contact, now := project.NewWorkRepositoryID(), agent.NewID(), user.ID(uuid.New()), time.Now()

	if _, err := s.Enable(participant, repo, a, contact, now); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant enable err = %v, want ErrForbidden", err)
	}
	if _, err := s.Enable(other, repo, a, contact, now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project enable err = %v, want ErrNotFound", err)
	}
	on, err := s.Enable(owner, repo, a, contact, now)
	if err != nil {
		t.Fatal(err)
	}
	if !on.IsEnabled() || on.WorkRepo != repo || on.Agent != a || on.Contact != contact {
		t.Errorf("enabled = %+v", on)
	}
	if _, err := on.Disable(participant); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant disable err = %v, want ErrForbidden", err)
	}
	off, err := on.Disable(owner)
	if err != nil {
		t.Fatal(err)
	}
	// オフにしても選んだ値は残す(オンに戻すときの既定にする)。
	if off.IsEnabled() || off.Agent != a || off.Contact != contact {
		t.Errorf("disabled = %+v", off)
	}
}

// オンにした時刻は、オフからオンに変えたときだけ新しくする。オンのまま値を変えても変えない。
func TestAutofixSettings_EnabledAtOnlyOnTransition(t *testing.T) {
	pid := project.NewID()
	owner, _, _ := autofixScopes(pid)
	t1 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	t2, t3 := t1.Add(time.Hour), t1.Add(2*time.Hour)
	repo, contact := project.NewWorkRepositoryID(), user.ID(uuid.New())

	on, err := project.DefaultAutofixSettings(pid).Enable(owner, repo, agent.NewID(), contact, t1)
	if err != nil {
		t.Fatal(err)
	}
	if !on.EnabledAt.Equal(t1) {
		t.Errorf("EnabledAt = %v, want %v", on.EnabledAt, t1)
	}
	again, err := on.Enable(owner, repo, agent.NewID(), contact, t2)
	if err != nil {
		t.Fatal(err)
	}
	if !again.EnabledAt.Equal(t1) {
		t.Errorf("EnabledAt after update while on = %v, want %v", again.EnabledAt, t1)
	}
	off, err := again.Disable(owner)
	if err != nil {
		t.Fatal(err)
	}
	back, err := off.Enable(owner, repo, again.Agent, contact, t3)
	if err != nil {
		t.Fatal(err)
	}
	if !back.EnabledAt.Equal(t3) {
		t.Errorf("EnabledAt after off→on = %v, want %v", back.EnabledAt, t3)
	}
}

// 参照先の確かめ: エージェントが見えない・連絡先が書けないなら ErrValidation、同じ GitHub のリポジトリでほかの
// プロジェクトがオンなら ErrConflict。自分のプロジェクトの設定が持っているのは衝突にしない。
func TestAutofixSettings_CheckRefs(t *testing.T) {
	pid := project.NewID()
	owner, _, _ := autofixScopes(pid)
	on, err := project.DefaultAutofixSettings(pid).Enable(owner, project.NewWorkRepositoryID(), agent.NewID(), user.ID(uuid.New()), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := project.AutofixSettings{ProjectID: project.NewID(), Enabled: true}
	ok := project.AutofixRefs{AgentVisible: true, ContactCanWrite: true}
	for name, tc := range map[string]struct {
		refs project.AutofixRefs
		want error
	}{
		"ok":               {ok, nil},
		"held by itself":   {project.AutofixRefs{AgentVisible: true, ContactCanWrite: true, RepoHolder: on}, nil},
		"agent not seen":   {project.AutofixRefs{ContactCanWrite: true}, domain.ErrValidation},
		"contact readonly": {project.AutofixRefs{AgentVisible: true}, domain.ErrValidation},
		"held elsewhere":   {project.AutofixRefs{AgentVisible: true, ContactCanWrite: true, RepoHolder: elsewhere}, domain.ErrConflict},
	} {
		err := on.CheckRefs(tc.refs)
		if (tc.want == nil && err != nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

// 警告はオンのときだけ出す。
func TestAutofixSettings_Warnings(t *testing.T) {
	pid := project.NewID()
	owner, _, _ := autofixScopes(pid)
	off := project.DefaultAutofixSettings(pid)
	if got := off.Warnings(project.AutofixRefs{}); len(got) != 0 {
		t.Errorf("off warnings = %v, want none", got)
	}
	on, err := off.Enable(owner, project.NewWorkRepositoryID(), agent.NewID(), user.ID(uuid.New()), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	got := on.Warnings(project.AutofixRefs{})
	want := []project.AutofixWarning{project.AutofixWarningAgentNotVisible, project.AutofixWarningContactCannotWrite}
	if !slices.Equal(got, want) {
		t.Errorf("warnings = %v, want %v", got, want)
	}
	if got := on.Warnings(project.AutofixRefs{AgentVisible: true, ContactCanWrite: true}); len(got) != 0 {
		t.Errorf("warnings = %v, want none", got)
	}
}

// サービスアカウントは、設定がオンなら人の参加者に足し、オフなら外す。外すときに参加者でなくても失敗しない。
func TestProject_SyncAutofixAccount(t *testing.T) {
	pid := project.NewID()
	owner, participant, _ := autofixScopes(pid)
	p := project.Project{ID: pid, WorkspaceID: workspace.ID(owner.Workspace().WorkspaceID()), Owner: user.ID(uuid.New())}
	sa := user.ID(uuid.New())
	off := project.DefaultAutofixSettings(pid)
	on, err := off.Enable(owner, project.NewWorkRepositoryID(), agent.NewID(), user.ID(uuid.New()), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	saPart := project.Participant{Kind: project.ParticipantUser, ID: uuid.UUID(sa)}

	if _, err := p.SyncAutofixAccount(participant, on, sa); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant sync err = %v, want ErrForbidden", err)
	}
	added, err := p.SyncAutofixAccount(owner, on, sa)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(added.Participants, saPart) {
		t.Errorf("participants = %v, want the service account", added.Participants)
	}
	removed, err := added.SyncAutofixAccount(owner, off, sa)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(removed.Participants, saPart) {
		t.Errorf("participants = %v, want without the service account", removed.Participants)
	}
	if _, err := removed.SyncAutofixAccount(owner, off, sa); err != nil {
		t.Errorf("sync off when absent err = %v, want nil", err)
	}
}

// 手での参加者の変更の相手が自動化のサービスアカウントなら ErrForbidden。
func TestRequireManualChange(t *testing.T) {
	if err := project.RequireManualChange(true); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
	if err := project.RequireManualChange(false); err != nil {
		t.Errorf("person err = %v, want nil", err)
	}
}

// オーナーは人だけ。サービスアカウントには移せない。
func TestRequireHumanOwner(t *testing.T) {
	if err := project.RequireHumanOwner(true); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("err = %v, want ErrForbidden", err)
	}
	if err := project.RequireHumanOwner(false); err != nil {
		t.Errorf("person err = %v, want nil", err)
	}
}
