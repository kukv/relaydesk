package project_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func TestNewWorkRepoDescription(t *testing.T) {
	got, err := project.NewWorkRepoDescription("  API のサーバ  ")
	if err != nil || got != "API のサーバ" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := project.NewWorkRepoDescription(strings.Repeat("あ", 200)); err != nil {
		t.Errorf("200 chars should be valid: %v", err)
	}
	for _, raw := range []string{"", "   ", strings.Repeat("あ", 201)} {
		if _, err := project.NewWorkRepoDescription(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewWorkRepoDescription(len %d) err = %v, want ErrValidation", len(raw), err)
		}
	}
}

func TestNewSandboxImage(t *testing.T) {
	for _, raw := range []string{"", "ghcr.io/your-org/img:1", "a", "example.com/x/y@sha256:abc", strings.Repeat("a", 255)} {
		if got, err := project.NewSandboxImage(raw); err != nil || got != raw {
			t.Errorf("NewSandboxImage(len %d) = %q, %v", len(raw), got, err)
		}
	}
	for _, raw := range []string{"ghcr.io/your org/img", " img", "img\t", "-img", strings.Repeat("a", 256)} {
		if _, err := project.NewSandboxImage(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewSandboxImage(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

// 作業するリポジトリを登録・変更・削除できるのはプロジェクトの持ち主(PermProjectManage)だけ。別のプロジェクトの
// スコープでは、存在を漏らさないよう ErrNotFound。
func TestWorkRepository_RequiresManage(t *testing.T) {
	ws := workspace.ID(uuid.New())
	wsScope := access.GrantWorkspace(uuid.UUID(ws), user.ID(uuid.New()).Principal(), access.RoleAdmin)
	pid := project.ID(uuid.New())
	owner := access.GrantProject(wsScope, uuid.UUID(pid), access.ProjectRoleOwner)
	participant := access.GrantProject(wsScope, uuid.UUID(pid), access.ProjectRoleParticipant)
	other := access.GrantProject(wsScope, uuid.New(), access.ProjectRoleOwner)

	if _, err := project.NewWorkRepository(participant, 1, "your-org/app", 2, "d", ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant create err = %v, want ErrForbidden", err)
	}
	w, err := project.NewWorkRepository(owner, 1, "your-org/app", 2, "d", "img")
	if err != nil {
		t.Fatal(err)
	}
	if w.ProjectID != pid || w.GitHubRepositoryID != 1 || w.InstallationID != 2 || w.FullName != "your-org/app" {
		t.Errorf("created = %+v", w)
	}
	if _, err := w.Update(participant, "e", ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant update err = %v, want ErrForbidden", err)
	}
	if _, err := w.Update(other, "e", ""); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project update err = %v, want ErrNotFound", err)
	}
	u, err := w.Update(owner, "e", "")
	if err != nil || u.Description != "e" || u.SandboxImage != "" || u.ID != w.ID {
		t.Errorf("updated = %+v, %v", u, err)
	}
	if err := w.CanDelete(participant); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("participant delete err = %v, want ErrForbidden", err)
	}
	if err := w.CanDelete(other); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project delete err = %v, want ErrNotFound", err)
	}
}

// イメージを作るときに空以外にできるのはワークスペースの管理者だけ。空なら member のオーナーでも作れる。
func TestNewWorkRepository_ImageRequiresAdmin(t *testing.T) {
	ws := uuid.New()
	pid := uuid.New()
	grant := func(role access.WorkspaceRole) access.ProjectScope {
		return access.GrantProject(access.GrantWorkspace(ws, user.ID(uuid.New()).Principal(), role), pid, access.ProjectRoleOwner)
	}
	member, admin := grant(access.RoleMember), grant(access.RoleAdmin)

	if _, err := project.NewWorkRepository(member, 1, "your-org/app", 2, "d", "ghcr.io/x/y:1"); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member with image err = %v, want ErrForbidden", err)
	}
	if _, err := project.NewWorkRepository(member, 1, "your-org/app", 2, "d", ""); err != nil {
		t.Errorf("member without image err = %v", err)
	}
	if w, err := project.NewWorkRepository(admin, 1, "your-org/app", 2, "d", "ghcr.io/x/y:1"); err != nil || w.SandboxImage != "ghcr.io/x/y:1" {
		t.Errorf("admin with image = %+v, %v", w, err)
	}
}

// イメージを変える(空にするのも含む)のは管理者だけ。同じ値のまま説明だけ変えるのは member のオーナーでも通る。
func TestWorkRepositoryUpdate_ImageRequiresAdmin(t *testing.T) {
	ws := uuid.New()
	pid := uuid.New()
	grant := func(role access.WorkspaceRole) access.ProjectScope {
		return access.GrantProject(access.GrantWorkspace(ws, user.ID(uuid.New()).Principal(), role), pid, access.ProjectRoleOwner)
	}
	member, admin := grant(access.RoleMember), grant(access.RoleAdmin)
	w := project.WorkRepository{ID: project.NewWorkRepositoryID(), ProjectID: project.ID(pid), Description: "d", SandboxImage: "ghcr.io/x/y:1"}

	if _, err := w.Update(member, "d", "ghcr.io/x/z:1"); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member change image err = %v, want ErrForbidden", err)
	}
	if _, err := w.Update(member, "d", ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member clear image err = %v, want ErrForbidden", err)
	}
	u, err := w.Update(member, "e", "ghcr.io/x/y:1")
	if err != nil || u.Description != "e" || u.SandboxImage != "ghcr.io/x/y:1" {
		t.Errorf("member same image = %+v, %v", u, err)
	}
	if u, err := w.Update(admin, "d", "ghcr.io/x/z:1"); err != nil || u.SandboxImage != "ghcr.io/x/z:1" {
		t.Errorf("admin change image = %+v, %v", u, err)
	}
}

// タスクのキーを書いた PR を作者を問わずに紐づけてよいのは、公開のプロジェクトか、GitHub の ID が作業するリポジトリと
// 同じリポジトリの PR だけ。ほかのプロジェクトの登録は数えない。
func TestProject_LinksByKeyFrom(t *testing.T) {
	id := project.NewID()
	repos := []project.WorkRepository{{ProjectID: id, GitHubRepositoryID: 10}, {ProjectID: project.NewID(), GitHubRepositoryID: 11}}
	for _, tt := range []struct {
		vis  project.Visibility
		repo int64
		want bool
	}{
		{project.VisibilityPublic, 99, true},
		{project.VisibilityPrivate, 10, true},
		{project.VisibilityPrivate, 11, false},
		{project.VisibilityPrivate, 99, false},
	} {
		p := project.Project{ID: id, Visibility: tt.vis}
		if got := p.LinksByKeyFrom(repos, tt.repo); got != tt.want {
			t.Errorf("%s, repository %d = %v, want %v", tt.vis, tt.repo, got, tt.want)
		}
	}
}
