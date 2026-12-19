package projecttest

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	appproject "github.com/kukv/relaydesk/server/internal/app/project"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// WorkRepos は appproject.AutofixWorkRepos のインメモリ実装。登録はテストが Add で足す。
type WorkRepos struct {
	byID map[project.WorkRepositoryID]workRepo
}

type workRepo struct {
	ws workspace.ID
	w  project.WorkRepository
}

func NewWorkRepos() *WorkRepos {
	return &WorkRepos{byID: map[project.WorkRepositoryID]workRepo{}}
}

// Add はワークスペース ws の登録 w を足す。
func (f *WorkRepos) Add(ws workspace.ID, w project.WorkRepository) {
	f.byID[w.ID] = workRepo{ws: ws, w: w}
}

func (f *WorkRepos) FindShared(_ context.Context, ps access.ProjectScope, id project.WorkRepositoryID) (project.WorkRepository, error) {
	r, ok := f.byID[id]
	if !ok || uuid.UUID(r.ws) != ps.Workspace().WorkspaceID() || uuid.UUID(r.w.ProjectID) != ps.ProjectID() {
		return project.WorkRepository{}, fmt.Errorf("%w: unknown work repository", domain.ErrValidation)
	}
	return r.w, nil
}

func (f *WorkRepos) ListForWorker(_ context.Context, ws workspace.ID, p project.ID) ([]project.WorkRepository, error) {
	out := []project.WorkRepository{}
	for _, r := range f.byID {
		if r.ws == ws && r.w.ProjectID == p {
			out = append(out, r.w)
		}
	}
	return out, nil
}

// Autofix は appproject.AutofixRepository のインメモリ実装。GitHub のリポジトリ ID は repos の登録から引く。
// 同時にオンにしたときの一意の守り(本物は部分一意索引)と、EnabledForRepository でアーカイブ済みのプロジェクトを除くこと
// (本物は projects を見る)は持たない。
type Autofix struct {
	repos *WorkRepos
	rows  map[project.ID]autofixRow
}

type autofixRow struct {
	ws workspace.ID
	s  project.AutofixSettings
}

func NewAutofix(repos *WorkRepos) *Autofix {
	return &Autofix{repos: repos, rows: map[project.ID]autofixRow{}}
}

func (f *Autofix) Find(_ context.Context, ps access.ProjectScope) (project.AutofixSettings, error) {
	r, ok := f.rows[project.ID(ps.ProjectID())]
	if !ok || uuid.UUID(r.ws) != ps.Workspace().WorkspaceID() {
		return project.DefaultAutofixSettings(project.ID(ps.ProjectID())), nil
	}
	return r.s, nil
}

func (f *Autofix) FindForUpdate(ctx context.Context, ps access.ProjectScope) (project.AutofixSettings, error) {
	return f.Find(ctx, ps)
}

func (f *Autofix) Save(_ context.Context, ps access.ProjectScope, s project.AutofixSettings) error {
	if uuid.UUID(s.ProjectID) != ps.ProjectID() {
		return fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	f.rows[s.ProjectID] = autofixRow{ws: workspace.ID(ps.Workspace().WorkspaceID()), s: s}
	return nil
}

func (f *Autofix) EnabledForRepository(_ context.Context, ws workspace.ID, githubRepo int64) (project.AutofixSettings, error) {
	for _, r := range f.rows {
		w, ok := f.repos.byID[r.s.WorkRepo]
		if r.ws == ws && r.s.IsEnabled() && ok && w.w.GitHubRepositoryID == githubRepo {
			return r.s, nil
		}
	}
	return project.AutofixSettings{}, fmt.Errorf("%w: autofix settings", domain.ErrNotFound)
}

// DisableForAgent は設定をオフにするだけで、参加者には触れない(本物は参加者からサービスアカウントも外す)。
func (f *Autofix) DisableForAgent(_ context.Context, ws workspace.ID, a agent.ID) error {
	for id, r := range f.rows {
		if r.ws == ws && r.s.Agent == a {
			r.s.Enabled = false
			f.rows[id] = r
		}
	}
	return nil
}

// AgentList は appproject.AgentFinder と appproject.Agents のインメモリ実装。
type AgentList struct {
	byID map[agent.ID]agent.Agent
}

func NewAgentList() *AgentList {
	return &AgentList{byID: map[agent.ID]agent.Agent{}}
}

func (f *AgentList) Add(a agent.Agent)  { f.byID[a.ID] = a }
func (f *AgentList) Remove(id agent.ID) { delete(f.byID, id) }

func (f *AgentList) Find(_ context.Context, ws workspace.ID, id agent.ID) (agent.Agent, error) {
	a, ok := f.byID[id]
	if !ok || a.WorkspaceID != ws {
		return agent.Agent{}, fmt.Errorf("%w: agent", domain.ErrNotFound)
	}
	return a, nil
}

func (f *AgentList) Exists(ctx context.Context, ws workspace.ID, id uuid.UUID) (bool, error) {
	_, err := f.Find(ctx, ws, agent.ID(id))
	return err == nil, nil
}

var (
	_ appproject.AutofixWorkRepos  = (*WorkRepos)(nil)
	_ appproject.AutofixRepository = (*Autofix)(nil)
	_ appproject.AgentFinder       = (*AgentList)(nil)
	_ appproject.Agents            = (*AgentList)(nil)
)

// DisableForWorkRepository は設定をオフにするだけで、参加者には触れない(本物は参加者からサービスアカウントも外す)。
func (f *Autofix) DisableForWorkRepository(_ context.Context, ps access.ProjectScope, id project.WorkRepositoryID) error {
	r, ok := f.rows[project.ID(ps.ProjectID())]
	if ok && uuid.UUID(r.ws) == ps.Workspace().WorkspaceID() && r.s.WorkRepo == id {
		r.s.Enabled = false
		f.rows[project.ID(ps.ProjectID())] = r
	}
	return nil
}
