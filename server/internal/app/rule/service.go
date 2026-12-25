// Package apprule は自動化ルールの管理のユースケース。ワークスペースの層はワークスペースのスコープ、プロジェクトの層は
// プロジェクトのスコープ(appproject.Service が作る)を通す。ルールが壊れているかは保存せず、読むたびに今のカタログと
// 照らして求める。
package apprule

import (
	"context"
	"fmt"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/label"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/team"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	defaultRunsLimit = 50
	maxRunsLimit     = 100
)

// Deps は Service が使うもの。カタログ(ステータス・ラベル・プロパティ・メンバー・チーム)は既存の Repository の
// スコープ付きの読み取りで組む。
type Deps struct {
	Repo     Repository
	Scopes   Scoper
	Locks    WorkspaceLocker
	Projects ProjectScoper
	// ProjectRows はプロジェクトの行を押さえる。
	ProjectRows ProjectLocker
	Statuses    StatusReader
	Labels      LabelReader
	Properties  PropertyReader
	Members     MemberReader
	Teams       TeamReader
	Tx          app.TxRunner
}

type Service struct {
	repo     Repository
	scopes   Scoper
	locks    WorkspaceLocker
	projects ProjectScoper
	rows     ProjectLocker
	catalogs catalogs
	tx       app.TxRunner
}

func NewService(d Deps) *Service {
	return &Service{
		repo: d.Repo, scopes: d.Scopes, locks: d.Locks, projects: d.Projects, rows: d.ProjectRows, tx: d.Tx,
		catalogs: catalogs{statuses: d.Statuses, labels: d.Labels, properties: d.Properties, members: d.Members, teams: d.Teams},
	}
}

// layer はルールの層の権限の判定に渡すスコープの組。プロジェクトの層なら has が true で ps を持つ。
type layer struct {
	ws  access.WorkspaceScope
	ps  access.ProjectScope
	has bool
}

// ListWorkspaceRules はワークスペースの層のルールを並び順に返す。メンバーなら誰でも読める。
func (s *Service) ListWorkspaceRules(ctx context.Context, actor user.ID, ws workspace.ID) ([]RuleView, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return nil, err
	}
	rules, err := s.repo.ListWorkspace(ctx, scope)
	if err != nil {
		return nil, err
	}
	return s.views(ctx, layer{ws: scope}, rules)
}

// ListProjectRules はプロジェクトの層のルールを並び順に返す。見られないプロジェクトは ErrNotFound。
func (s *Service) ListProjectRules(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) ([]RuleView, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, id)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	rules, err := s.repo.ListProject(ctx, ps)
	if err != nil {
		return nil, err
	}
	return s.views(ctx, layer{ws: ps.Workspace(), ps: ps, has: true}, rules)
}

// Get はルールを返す(どちらの層も)。見られないプロジェクトのルールは、無いルールと同じ ErrNotFound。
func (s *Service) Get(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID) (RuleView, error) {
	r, l, err := s.read(ctx, actor, ws, id)
	if err != nil {
		return RuleView{}, err
	}
	return s.view(ctx, l, r)
}

// CreateWorkspaceRule はワークスペースの層の末尾にルールを足す(管理者だけ)。層がすでに一杯なら ErrValidation。
// 並行する作成で上限を超えないよう、ワークスペースの行を FOR UPDATE で押さえてから数える。FOR SHARE から上げると
// デッドロックするので、最初から FOR UPDATE で取る。ワークスペースの書き込みをすべて待たせるロックなので、権限の
// 無い人には取らせない。
func (s *Service) CreateWorkspaceRule(ctx context.Context, actor user.ID, ws workspace.ID, in rule.Input) (RuleView, error) {
	var out RuleView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		if err := first.Require(access.PermWorkspaceConfigure); err != nil {
			return err
		}
		if _, err := s.locks.FindForUpdate(ctx, first); err != nil {
			return err
		}
		// ロックを待つ間に役割が変わった場合を拾う。
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		existing, err := s.repo.ListWorkspace(ctx, scope)
		if err != nil {
			return err
		}
		out, err = s.create(ctx, layer{ws: scope}, existing, in)
		return err
	})
	if err != nil {
		return RuleView{}, err
	}
	return out, nil
}

// CreateProjectRule はプロジェクトの層の末尾にルールを足す(プロジェクトを管理できる人だけ)。層がすでに一杯なら
// ErrValidation。並行する作成で上限を超えないよう、プロジェクトの行を FOR UPDATE で押さえてから数える(ロックの順は
// ワークスペース → プロジェクト)。タスクの作成も待たせるロックなので、権限の無い人には取らせない。
func (s *Service) CreateProjectRule(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, in rule.Input) (RuleView, error) {
	var out RuleView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.projects.LockedProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if err := first.Require(access.PermProjectManage); err != nil {
			return err
		}
		if _, err := s.rows.FindForUpdate(ctx, first); err != nil {
			return err
		}
		// ロックを待つ間に役割が変わった場合を拾う。
		ps, err := s.projects.ProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		existing, err := s.repo.ListProject(ctx, ps)
		if err != nil {
			return err
		}
		out, err = s.create(ctx, layer{ws: ps.Workspace(), ps: ps, has: true}, existing, in)
		return err
	})
	if err != nil {
		return RuleView{}, err
	}
	return out, nil
}

// create は層 l(今のルールが existing)に in のルールを足す。権限と中身は集約が判定し、その後で層の件数を確かめる
// (権限の無い人には件数の上限より先に ErrForbidden を返す)。
func (s *Service) create(ctx context.Context, l layer, existing []rule.Rule, in rule.Input) (RuleView, error) {
	c, err := s.catalogs.of(ctx, l)
	if err != nil {
		return RuleView{}, err
	}
	r, err := rule.Create(l.ws, l.ps, l.has, in, c)
	if err != nil {
		return RuleView{}, err
	}
	if len(existing) >= rule.MaxRulesPerLayer {
		return RuleView{}, fmt.Errorf("%w: a layer can have at most %d rules", domain.ErrValidation, rule.MaxRulesPerLayer)
	}
	if r, err = s.repo.Create(ctx, r); err != nil {
		return RuleView{}, err
	}
	return viewOf(l, r, c), nil
}

// Update はルールの中身(名前・有効・トリガー・条件・アクション)を in に置き換える。壊れたままの中身は ErrValidation。
func (s *Service) Update(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID, in rule.Input) (RuleView, error) {
	return s.mutate(ctx, actor, ws, id, func(l layer, r rule.Rule, c rule.Catalog) (rule.Rule, error) {
		return r.Update(l.ws, l.ps, l.has, in, c)
	})
}

// SetEnabled はルールの有効・無効だけを変える。中身を検証しないので、壊れたルールでも止められる。
func (s *Service) SetEnabled(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID, enabled bool) (RuleView, error) {
	return s.mutate(ctx, actor, ws, id, func(l layer, r rule.Rule, _ rule.Catalog) (rule.Rule, error) {
		return r.SetEnabled(l.ws, l.ps, l.has, enabled)
	})
}

// Delete はルールと、その実行の記録を消す。
func (s *Service) Delete(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		r, l, err := s.lockedRule(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if err := r.Delete(l.ws, l.ps, l.has); err != nil {
			return err
		}
		return s.repo.Delete(ctx, l.ws, id)
	})
}

// ReorderWorkspaceRules はワークスペースの層のルールを ids の順に並べ替え、並べ替えた一覧を返す。
func (s *Service) ReorderWorkspaceRules(ctx context.Context, actor user.ID, ws workspace.ID, ids []rule.ID) ([]RuleView, error) {
	var out []RuleView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.lockedScope(ctx, actor, ws)
		if err != nil {
			return err
		}
		rules, err := s.repo.ListWorkspaceForUpdate(ctx, scope)
		if err != nil {
			return err
		}
		out, err = s.reorder(ctx, layer{ws: scope}, rules, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ReorderProjectRules はプロジェクトの層のルールを ids の順に並べ替え、並べ替えた一覧を返す。ルールの行を押さえた後の
// 状態で ProjectScope を作り直してから権限を判定する。
func (s *Service) ReorderProjectRules(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID, ids []rule.ID) ([]RuleView, error) {
	var out []RuleView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.projects.LockedProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		rules, err := s.repo.ListProjectForUpdate(ctx, first)
		if err != nil {
			return err
		}
		ps, err := s.projects.ProjectScope(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		out, err = s.reorder(ctx, layer{ws: ps.Workspace(), ps: ps, has: true}, rules, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) reorder(ctx context.Context, l layer, rules []rule.Rule, ids []rule.ID) ([]RuleView, error) {
	saved, err := rule.Reorder(l.ws, l.ps, l.has, rules, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range saved {
		if err := s.repo.Save(ctx, l.ws, r); err != nil {
			return nil, err
		}
	}
	return s.views(ctx, l, saved)
}

// Runs はルールの実行の記録を新しい順に返す。見られないプロジェクトのルールは ErrNotFound で、見られないプロジェクトの
// タスクの記録は返さない。limit は 1〜100 で、0 なら 50。それ以外は ErrValidation。
func (s *Service) Runs(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID, before rule.RunID, hasBefore bool, limit int) ([]RunView, error) {
	switch {
	case limit == 0:
		limit = defaultRunsLimit
	case limit < 1 || limit > maxRunsLimit:
		return nil, fmt.Errorf("%w: limit must be between 1 and %d", domain.ErrValidation, maxRunsLimit)
	}
	_, l, err := s.read(ctx, actor, ws, id)
	if err != nil {
		return nil, err
	}
	return s.repo.Runs(ctx, l.ws, id, before, hasBefore, limit)
}

// read はルールを読み、その層の読む権限を確かめる。
func (s *Service) read(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID) (rule.Rule, layer, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return rule.Rule{}, layer{}, err
	}
	if err := scope.Require(access.PermWorkspaceRead); err != nil {
		return rule.Rule{}, layer{}, err
	}
	r, err := s.repo.Find(ctx, scope, id)
	if err != nil {
		return rule.Rule{}, layer{}, err
	}
	l, err := s.layerOf(ctx, actor, ws, scope, r)
	if err != nil {
		return rule.Rule{}, layer{}, err
	}
	if l.has {
		if err := l.ps.Require(access.PermProjectRead); err != nil {
			return rule.Rule{}, layer{}, err
		}
	}
	return r, l, nil
}

// mutate はルールの行を押さえて change を当て、保存する。
func (s *Service) mutate(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID,
	change func(layer, rule.Rule, rule.Catalog) (rule.Rule, error),
) (RuleView, error) {
	var out RuleView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		r, l, err := s.lockedRule(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		c, err := s.catalogs.of(ctx, l)
		if err != nil {
			return err
		}
		if r, err = change(l, r, c); err != nil {
			return err
		}
		if err := s.repo.Save(ctx, l.ws, r); err != nil {
			return err
		}
		out = viewOf(l, r, c)
		return nil
	})
	if err != nil {
		return RuleView{}, err
	}
	return out, nil
}

// lockedRule はワークスペースの行を FOR SHARE で押さえ、ルールの行を FOR UPDATE で読んでから、ルールの層のスコープを
// 作る(押さえた後の状態で ProjectScope を作り、ロックを待つ間に非公開にされた・役割が変わった場合を拾う)。
// ロックの順はワークスペース → ルール。トランザクションの中で呼ぶ。
func (s *Service) lockedRule(ctx context.Context, actor user.ID, ws workspace.ID, id rule.ID) (rule.Rule, layer, error) {
	scope, err := s.lockedScope(ctx, actor, ws)
	if err != nil {
		return rule.Rule{}, layer{}, err
	}
	r, err := s.repo.FindForUpdate(ctx, scope, id)
	if err != nil {
		return rule.Rule{}, layer{}, err
	}
	l, err := s.layerOf(ctx, actor, ws, scope, r)
	if err != nil {
		return rule.Rule{}, layer{}, err
	}
	return r, l, nil
}

// layerOf はルール r の層のスコープを作る。プロジェクトの層で、そのプロジェクトが見られなければ ErrNotFound。
func (s *Service) layerOf(ctx context.Context, actor user.ID, ws workspace.ID, scope access.WorkspaceScope, r rule.Rule) (layer, error) {
	pid, ok := r.Scope.Project()
	if !ok {
		return layer{ws: scope}, nil
	}
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return layer{}, err
	}
	return layer{ws: ps.Workspace(), ps: ps, has: true}, nil
}

// lockedScope はワークスペースの行を FOR SHARE で押さえてからスコープを作る。ワークスペースが無ければ ErrNotFound で、
// 非メンバーと区別しない。
func (s *Service) lockedScope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	if err := s.locks.LockWorkspaceShared(ctx, ws); err != nil {
		return access.WorkspaceScope{}, err
	}
	return s.scopes.Scope(ctx, actor, ws)
}

func (s *Service) view(ctx context.Context, l layer, r rule.Rule) (RuleView, error) {
	c, err := s.catalogs.of(ctx, l)
	if err != nil {
		return RuleView{}, err
	}
	return viewOf(l, r, c), nil
}

func (s *Service) views(ctx context.Context, l layer, rules []rule.Rule) ([]RuleView, error) {
	c, err := s.catalogs.of(ctx, l)
	if err != nil {
		return nil, err
	}
	out := make([]RuleView, 0, len(rules))
	for _, r := range rules {
		out = append(out, viewOf(l, r, c))
	}
	return out, nil
}

func viewOf(l layer, r rule.Rule, c rule.Catalog) RuleView {
	return RuleView{Rule: r, Problems: r.Problems(c), CanEdit: r.CanEdit(l.ws, l.ps, l.has)}
}

// catalogs はルールと照らすカタログを組む。ステータス・ラベル・メンバー・チームはスコープのワークスペースのもの。
// プロパティは、ワークスペースの層なら共通の定義だけ、プロジェクトの層なら共通の定義とそのプロジェクトの専用の定義
// (別のプロジェクトの専用の定義は入れない。入れると、見えないプロジェクトの定義の有無が 400 と 200 の違いで漏れる)。
type catalogs struct {
	statuses   StatusReader
	labels     LabelReader
	properties PropertyReader
	members    MemberReader
	teams      TeamReader
}

func (c catalogs) of(ctx context.Context, l layer) (rule.Catalog, error) {
	cat, err := c.base(ctx, l.ws)
	if err != nil {
		return rule.Catalog{}, err
	}
	if !l.has {
		defs, err := c.properties.ListShared(ctx, l.ws)
		if err != nil {
			return rule.Catalog{}, err
		}
		for _, d := range defs {
			cat.Properties[d.ID] = d
		}
		return cat, nil
	}
	pps, err := c.properties.ListForProject(ctx, l.ps)
	if err != nil {
		return rule.Catalog{}, err
	}
	for _, p := range pps {
		cat.Properties[p.Definition.ID] = p.Definition
	}
	return cat, nil
}

// used はプロジェクトで使うプロパティ(選択した共通の定義と、そのプロジェクトの専用の定義)を返す。
func (c catalogs) used(ctx context.Context, ps access.ProjectScope) (map[property.ID]bool, error) {
	pps, err := c.properties.ListForProject(ctx, ps)
	if err != nil {
		return nil, err
	}
	out := make(map[property.ID]bool, len(pps))
	for _, p := range pps {
		if p.Selected || p.Definition.ProjectOnly {
			out[p.Definition.ID] = true
		}
	}
	return out, nil
}

func (c catalogs) base(ctx context.Context, scope access.WorkspaceScope) (rule.Catalog, error) {
	set, err := c.statuses.LoadSet(ctx, scope)
	if err != nil {
		return rule.Catalog{}, err
	}
	labels, err := c.labels.List(ctx, scope)
	if err != nil {
		return rule.Catalog{}, err
	}
	ws, err := c.members.Find(ctx, scope)
	if err != nil {
		return rule.Catalog{}, err
	}
	teams, err := c.teams.List(ctx, scope)
	if err != nil {
		return rule.Catalog{}, err
	}
	cat := rule.Catalog{
		Statuses:   make(map[status.ID]status.Status, len(set.Statuses)),
		Labels:     make(map[label.ID]label.Label, len(labels)),
		Properties: map[property.ID]property.Definition{},
		Members:    make(map[principal.Principal]bool, len(ws.Members)),
		Teams:      make(map[team.ID]bool, len(teams)),
	}
	for _, st := range set.Statuses {
		cat.Statuses[st.ID] = st
	}
	for _, x := range labels {
		cat.Labels[x.ID] = x
	}
	for _, m := range ws.Members {
		cat.Members[m.Principal] = true
	}
	for _, t := range teams {
		cat.Teams[t.ID] = true
	}
	return cat, nil
}
