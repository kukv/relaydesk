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
	wsScope := access.GrantWorkspace(uuid.UUID(ws), user.ID(uuid.New()).Principal(), access.RoleMember)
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
