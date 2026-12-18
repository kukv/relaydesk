package tasktest

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
)

// WorkRepos は apptask.WorkRepoFinder のインメモリ実装。Repos に置いた作業するリポジトリのうち、スコープのプロジェクトの
// ものだけを返す。
type WorkRepos struct {
	Repos []project.WorkRepository
}

func (f *WorkRepos) Find(_ context.Context, ps access.ProjectScope, id project.WorkRepositoryID) (project.WorkRepository, error) {
	i := slices.IndexFunc(f.Repos, func(w project.WorkRepository) bool {
		return w.ID == id && uuid.UUID(w.ProjectID) == ps.ProjectID()
	})
	if i < 0 {
		return project.WorkRepository{}, fmt.Errorf("%w: work repository", domain.ErrNotFound)
	}
	return f.Repos[i], nil
}

var _ apptask.WorkRepoFinder = (*WorkRepos)(nil)
