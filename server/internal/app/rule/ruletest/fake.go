// Package ruletest はルールのユースケースのテストで使うインメモリのフェイクを提供する。
package ruletest

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	apprule "github.com/kukv/relaydesk/server/internal/app/rule"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type seedKey struct {
	ws  workspace.ID
	key string
}

// Rules は apprule.Repository のインメモリ実装。可視性(visibleProjectIDs)は見ないので、見られないプロジェクトの
// ルールを隠すのは Service が作る ProjectScope に任せる。トランザクションは持たない。
type Rules struct {
	rules      []rule.Rule
	runs       []rule.Run
	processed  map[occurrence.ID]bool
	seeds      map[seedKey]bool
	Workspaces []workspace.ID // WorkspacesMissingSeed が見るワークスペース
}

func NewRules() *Rules {
	return &Rules{processed: map[occurrence.ID]bool{}, seeds: map[seedKey]bool{}}
}

// All はすべてのルールを返す。
func (f *Rules) All() []rule.Rule { return slices.Clone(f.rules) }

func (f *Rules) layer(ws workspace.ID, s rule.Scope) []rule.Rule {
	var out []rule.Rule
	for _, r := range f.rules {
		if r.WorkspaceID == ws && r.Scope == s {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b rule.Rule) int { return cmp.Compare(a.Position, b.Position) })
	if out == nil {
		out = []rule.Rule{}
	}
	return out
}

func (f *Rules) ListWorkspace(_ context.Context, scope access.WorkspaceScope) ([]rule.Rule, error) {
	return f.layer(workspace.ID(scope.WorkspaceID()), rule.WorkspaceScope()), nil
}

func (f *Rules) ListProject(_ context.Context, ps access.ProjectScope) ([]rule.Rule, error) {
	return f.layer(workspace.ID(ps.Workspace().WorkspaceID()), rule.ProjectScope(project.ID(ps.ProjectID()))), nil
}

func (f *Rules) ListWorkspaceForUpdate(ctx context.Context, scope access.WorkspaceScope) ([]rule.Rule, error) {
	return f.ListWorkspace(ctx, scope)
}

func (f *Rules) ListProjectForUpdate(ctx context.Context, ps access.ProjectScope) ([]rule.Rule, error) {
	return f.ListProject(ctx, ps)
}

func (f *Rules) Find(_ context.Context, scope access.WorkspaceScope, id rule.ID) (rule.Rule, error) {
	for _, r := range f.rules {
		if r.ID == id && uuid.UUID(r.WorkspaceID) == scope.WorkspaceID() {
			return r, nil
		}
	}
	return rule.Rule{}, fmt.Errorf("%w: rule", domain.ErrNotFound)
}

func (f *Rules) FindForUpdate(ctx context.Context, scope access.WorkspaceScope, id rule.ID) (rule.Rule, error) {
	return f.Find(ctx, scope, id)
}

func (f *Rules) Create(_ context.Context, r rule.Rule) (rule.Rule, error) {
	r.Position = len(f.layer(r.WorkspaceID, r.Scope))
	f.rules = append(f.rules, r)
	return r, nil
}

func (f *Rules) Save(_ context.Context, scope access.WorkspaceScope, r rule.Rule) error {
	i := f.index(scope, r.ID)
	if i < 0 {
		return fmt.Errorf("%w: rule", domain.ErrNotFound)
	}
	r.Scope = f.rules[i].Scope
	f.rules[i] = r
	return nil
}

func (f *Rules) Delete(_ context.Context, scope access.WorkspaceScope, id rule.ID) error {
	i := f.index(scope, id)
	if i < 0 {
		return fmt.Errorf("%w: rule", domain.ErrNotFound)
	}
	f.rules = slices.Delete(f.rules, i, i+1)
	f.runs = slices.DeleteFunc(f.runs, func(r rule.Run) bool { return r.RuleID == id })
	return nil
}

// Runs は可視性を見ず、ルールの記録を新しい順に返す(タスクのキーは付けない)。
func (f *Rules) Runs(_ context.Context, scope access.WorkspaceScope, id rule.ID, before rule.RunID, hasBefore bool, limit int) ([]apprule.RunView, error) {
	out := []apprule.RunView{}
	for i := len(f.runs) - 1; i >= 0 && len(out) < limit; i-- {
		r := f.runs[i]
		if r.RuleID != id || uuid.UUID(r.WorkspaceID) != scope.WorkspaceID() {
			continue
		}
		if hasBefore && slices.Compare(r.ID[:], before[:]) >= 0 {
			continue
		}
		out = append(out, apprule.RunView{Run: r})
	}
	return out, nil
}

func (f *Rules) EnabledWorkspaceRules(_ context.Context, ws workspace.ID) ([]rule.Rule, error) {
	return slices.DeleteFunc(f.layer(ws, rule.WorkspaceScope()), func(r rule.Rule) bool { return !r.Enabled }), nil
}

func (f *Rules) EnabledProjectRules(_ context.Context, ws workspace.ID, p project.ID) ([]rule.Rule, error) {
	return slices.DeleteFunc(f.layer(ws, rule.ProjectScope(p)), func(r rule.Rule) bool { return !r.Enabled }), nil
}

func (f *Rules) AppendRun(_ context.Context, r rule.Run) error {
	f.runs = append(f.runs, r)
	return nil
}

func (f *Rules) MarkProcessed(_ context.Context, id occurrence.ID, _ time.Time) (bool, error) {
	if f.processed[id] {
		return false, nil
	}
	f.processed[id] = true
	return true, nil
}

func (f *Rules) PurgeRuns(context.Context, time.Time) (int64, error) { return 0, nil }

func (f *Rules) PurgeProcessed(context.Context, time.Time) (int64, error) { return 0, nil }

func (f *Rules) InsertSeed(ctx context.Context, ws workspace.ID, s rule.Seed) (bool, error) {
	k := seedKey{ws: ws, key: s.Key}
	if f.seeds[k] {
		return false, nil
	}
	f.seeds[k] = true
	if _, err := f.Create(ctx, s.Rule); err != nil {
		return false, err
	}
	return true, nil
}

func (f *Rules) WorkspacesMissingSeed(_ context.Context, key string) ([]workspace.ID, error) {
	out := []workspace.ID{}
	for _, ws := range f.Workspaces {
		if !f.seeds[seedKey{ws: ws, key: key}] {
			out = append(out, ws)
		}
	}
	return out, nil
}

// Seeded は ws に既定のルール key の投入の印があるかを返す。
func (f *Rules) Seeded(ws workspace.ID, key string) bool { return f.seeds[seedKey{ws: ws, key: key}] }

func (f *Rules) index(scope access.WorkspaceScope, id rule.ID) int {
	return slices.IndexFunc(f.rules, func(r rule.Rule) bool {
		return r.ID == id && uuid.UUID(r.WorkspaceID) == scope.WorkspaceID()
	})
}

var _ apprule.Repository = (*Rules)(nil)
