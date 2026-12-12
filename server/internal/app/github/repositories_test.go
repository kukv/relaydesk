package appgithub_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app/apptest"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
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

func repositoryService(e env) *appgithub.Service {
	return appgithub.NewService(appgithub.Deps{
		Repo: e.repo, API: e.api, Scopes: e.workspaces, Projects: ownerProjects{e.workspaces}, Tx: e.wsRepo.Tx(),
		Events: &apptest.Recorder{}, Config: appgithub.Settings{Enabled: true}, Now: func() time.Time { return t0 },
	})
}

func TestSetProjectRepositories_Validation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.verified(t)
	if _, err := e.svc.CompleteInstall(ctx, e.admin.ID, 1); err != nil {
		t.Fatal(err)
	}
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
