package appgithub_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/app/github/githubtest"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ownerProjects は、どのプロジェクトでも呼び出した人をオーナーにするスコープの作り手。
type ownerProjects struct{ workspaces appgithub.Scoper }

func (o ownerProjects) ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error) {
	scope, err := o.workspaces.Scope(ctx, actor, ws)
	if err != nil {
		return access.ProjectScope{}, err
	}
	return access.GrantProject(scope, uuid.UUID(id), access.ProjectRoleOwner), nil
}

func (o ownerProjects) LockedProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error) {
	return o.ProjectScope(ctx, actor, ws, id)
}

func (o ownerProjects) AutomationScope(context.Context, workspace.ID, project.ID) (access.ProjectScope, error) {
	panic("not used")
}

// noSealer は使われない Sealer(連携を有効にするためだけに渡す)。
type noSealer struct{}

func (noSealer) Seal([]byte, []byte) ([]byte, error) { panic("not used") }
func (noSealer) Open([]byte, []byte) ([]byte, error) { panic("not used") }

func repositoryService(e env) *appgithub.Service {
	return appgithub.NewService(appgithub.Deps{
		Repo: e.repo, Apps: &githubtest.Apps{}, Sealer: noSealer{}, Scopes: e.workspaces, Projects: ownerProjects{e.workspaces},
		Tx: e.wsRepo.Tx(), Events: &apptest.Recorder{}, Now: func() time.Time { return t0 },
	})
}

func TestSetProjectRepositories_Validation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.repo.SeedInstallation(github.Installation{ID: 1, WorkspaceID: e.ws, Account: "acct-a", AccountType: github.AccountOrganization},
		github.Repository{ID: 10, FullName: "acct-a/x"}, github.Repository{ID: 11, FullName: "acct-a/y"})
	svc, pid := repositoryService(e), project.ID(uuid.New())
	tests := []struct {
		name string
		in   []appgithub.RepositoryChoice
		ok   bool
	}{
		{"empty", nil, true},
		{"one default", []appgithub.RepositoryChoice{{ID: 10, Default: true}, {ID: 11}}, true},
		{"no default", []appgithub.RepositoryChoice{{ID: 10}}, false},
		{"two defaults", []appgithub.RepositoryChoice{{ID: 10, Default: true}, {ID: 11, Default: true}}, false},
		{"duplicate", []appgithub.RepositoryChoice{{ID: 10, Default: true}, {ID: 10}}, false},
		{"unknown", []appgithub.RepositoryChoice{{ID: 99, Default: true}}, false},
	}
	for _, tt := range tests {
		_, err := svc.SetProjectRepositories(ctx, e.admin.ID, e.ws, pid, tt.in)
		if tt.ok && err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		if !tt.ok && !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", tt.name, err)
		}
	}
}
