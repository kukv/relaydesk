package apprule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/property"
	"github.com/kukv/relaydesk/server/internal/domain/rule"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// skipped の記録の Detail。実行の記録の画面にそのまま出す。
const (
	detailUnusedProperty = "このプロジェクトで使っていないプロパティを使っています"
	detailTaskGone       = "タスクが削除されたか、別のプロジェクトへ移されました"
)

// broken の記録の Detail に使う、壊れている理由ごとの文。web のルールの一覧の表示と同じ文言にする。
var problemTexts = map[rule.Problem]string{
	rule.ProblemMissingStatus:   "使っているステータスが削除されました",
	rule.ProblemMissingLabel:    "使っているラベルが削除されました",
	rule.ProblemMissingProperty: "使っているプロパティが削除されたか、アーカイブされました",
	rule.ProblemArchivedOption:  "使っている選択肢がアーカイブされました",
	rule.ProblemMissingAssignee: "使っている人がワークスペースにいません",
}

// 失敗の記録の Detail。実行の記録は API でメンバーに見えるので、元のエラーの文(SQL やドライバの文を含みうる)は残さず、
// 種類ごとの固定の文言にする。元のエラーはログにだけ出す。
const (
	detailValidation = "ルールの設定がこのタスクに当てられませんでした"
	detailForbidden  = "権限が足りないため変更できませんでした"
	detailNotFound   = "対象が見つかりませんでした"
	detailConflict   = "ほかの変更と競合しました"
	detailInternal   = "内部のエラーで失敗しました"
)

// detailEffectLimit は、出来事 1 件で当てる数の上限に収まらなかったルールの failed の記録の Detail。
var detailEffectLimit = fmt.Sprintf("1 つのきっかけで、ほかのルールと合わせて行える操作の上限(%d 件)を超えるため、何も変更しませんでした", rule.MaxEffectsPerOccurrence)

// EngineDeps は Engine が使うもの。カタログは Service と同じ読み取り(自動化のスコープで読む)で組む。
type EngineDeps struct {
	Repo       Repository
	Tx         SavepointRunner
	Scopes     AutomationScoper
	Tasks      TaskAutomator
	Comments   CommentAutomator
	Statuses   StatusReader
	Labels     LabelReader
	Properties PropertyReader
	Members    MemberReader
	Teams      TeamReader
	Now        func() time.Time
}

// Engine は worker で出来事を受けてルールを実行する。1 つの出来事を 1 つのトランザクションで処理し、動いたルールの
// 変更・実行の記録・処理済みの印をまとめて書く。
type Engine struct {
	repo     Repository
	tx       SavepointRunner
	scopes   AutomationScoper
	tasks    TaskAutomator
	comments CommentAutomator
	catalogs catalogs
	now      func() time.Time
}

func NewEngine(d EngineDeps) *Engine {
	return &Engine{
		repo: d.Repo, tx: d.Tx, scopes: d.Scopes, tasks: d.Tasks, comments: d.Comments, now: d.Now,
		catalogs: catalogs{statuses: d.Statuses, labels: d.Labels, properties: d.Properties, members: d.Members, teams: d.Teams},
	}
}

// Handle は出来事 o に当たるルールを、ワークスペースの層 → プロジェクトの層の順に、それぞれ並び順に実行して記録する。
// 処理済みの出来事・プロジェクトが無くなった出来事・ルールが起こした変更の古い出来事(Occurrence.FromRule)は何もしない。
// ルールを当てるときのドメインエラーは、そのルールの変更だけを巻き戻して failed を記録し、次のルールへ進む。それ以外の
// エラーは全体を巻き戻して返す(届け直して再試行する)。
// 当てる数の合計が rule.MaxEffectsPerOccurrence に収まらないルールは、何も当てずに failed を記録し、残りに収まる後の
// ルールは動かす。再試行しても同じ結果になるので、エラーにはしない。
func (e *Engine) Handle(ctx context.Context, o occurrence.Occurrence) error {
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		ev, ok, err := e.begin(ctx, o)
		if err != nil || !ok {
			return err
		}
		for _, r := range ev.rules {
			if err := e.handleRule(ctx, &ev, o, r); err != nil {
				return err
			}
		}
		return nil
	})
}

// Fail は再試行しても処理できなかった出来事 o について、Handle なら当てたはずのルール(トリガーが当たり、壊れておらず、
// プロジェクトで使うプロパティだけを使い、条件が成り立つもの)それぞれに failed を記録し、処理済みにする。Handle が何も
// しない出来事では何も記録しない。当てたはずかは DB を変えずに判定する。Detail は cause の種類ごとの固定の文言にする。
// 当てる数の上限に収まるかは見ない(収まらなくても failed になるのは同じ)。
func (e *Engine) Fail(ctx context.Context, o occurrence.Occurrence, cause error) error {
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		ev, ok, err := e.begin(ctx, o)
		if err != nil || !ok {
			return err
		}
		detail := failureDetail(cause)
		for _, r := range ev.rules {
			if !ev.wouldApply(r, o) {
				continue
			}
			if err := e.record(ctx, r, o, rule.OutcomeFailed, detail); err != nil {
				return err
			}
		}
		return nil
	})
}

// evaluation は 1 つの出来事を処理する間に使う、スコープ・カタログ・ルール。
type evaluation struct {
	ps access.ProjectScope
	// workspace はワークスペースの層のルールと照らすカタログ、project はプロジェクトの層のルールと照らすカタログ
	// (共通の定義とそのプロジェクトの専用の定義)。
	workspace, project rule.Catalog
	// used はプロジェクトで使うプロパティ(選択した共通の定義と、専用の定義)。
	used  map[property.ID]bool
	rules []rule.Rule
	// budget はこの出来事でここまでにルールが当てた数。巻き戻したルールの分も含む(DB の仕事はしたため)。
	budget rule.EffectBudget
}

func (ev evaluation) statuses() map[status.ID]status.Status { return ev.project.Statuses }

// holds はルール r の条件がすべて、出来事の写しで成り立つかを返す。
func (ev evaluation) holds(r rule.Rule, o occurrence.Occurrence) bool {
	for _, c := range r.Conditions {
		if !c.Holds(o.Snapshot, ev.statuses(), ev.project.Properties) {
			return false
		}
	}
	return true
}

// wouldApply は Handle がルール r のアクションを当てる(broken・skipped にも、当たらないにもならない)かを返す。
// 当てる数の上限に収まるかは見ない(収まらないルールも failed になる)。
func (ev evaluation) wouldApply(r rule.Rule, o occurrence.Occurrence) bool {
	return r.Trigger.Fires(o, ev.statuses()) && len(r.Problems(ev.catalogOf(r))) == 0 &&
		r.UsesOnly(ev.used) && ev.holds(r, o)
}

func (ev evaluation) catalogOf(r rule.Rule) rule.Catalog {
	if r.Scope.IsProject() {
		return ev.project
	}
	return ev.workspace
}

// begin は出来事 o を処理済みにし、処理に使うスコープ・カタログ・有効なルールを読む。すでに処理済み・プロジェクトが
// 無い・ルールが起こした変更の古い出来事(ルールの変更でルールを動かさない)のときは ok が false。
func (e *Engine) begin(ctx context.Context, o occurrence.Occurrence) (evaluation, bool, error) {
	first, err := e.repo.MarkProcessed(ctx, o.ID, e.now())
	if err != nil || !first || o.FromRule() {
		return evaluation{}, false, err
	}
	ps, err := e.scopes.AutomationScope(ctx, o.WorkspaceID, o.ProjectID)
	if errors.Is(err, domain.ErrNotFound) {
		return evaluation{}, false, nil
	}
	if err != nil {
		return evaluation{}, false, err
	}
	ev := evaluation{ps: ps}
	if ev.workspace, err = e.catalogs.of(ctx, layer{ws: ps.Workspace()}); err != nil {
		return evaluation{}, false, err
	}
	if ev.project, err = e.catalogs.of(ctx, layer{ws: ps.Workspace(), ps: ps, has: true}); err != nil {
		return evaluation{}, false, err
	}
	if ev.used, err = e.catalogs.used(ctx, ps); err != nil {
		return evaluation{}, false, err
	}
	wsRules, err := e.repo.EnabledWorkspaceRules(ctx, o.WorkspaceID)
	if err != nil {
		return evaluation{}, false, err
	}
	projectRules, err := e.repo.EnabledProjectRules(ctx, o.WorkspaceID, o.ProjectID)
	if err != nil {
		return evaluation{}, false, err
	}
	ev.rules = slices.Concat(wsRules, projectRules)
	return ev, true, nil
}

// handleRule はルール r を出来事 o で評価し、当たれば実行して記録する。トリガーが当たらない・条件が成り立たない
// ルールは記録しない。参照先が消えたルールは、条件より先に broken にする(条件の参照先が消えても記録を残す)。
// 使っていないプロパティを使うルールは、条件が成り立つときだけ skipped にする。
func (e *Engine) handleRule(ctx context.Context, ev *evaluation, o occurrence.Occurrence, r rule.Rule) error {
	if !r.Trigger.Fires(o, ev.statuses()) {
		return nil
	}
	if problems := r.Problems(ev.catalogOf(r)); len(problems) > 0 {
		return e.record(ctx, r, o, rule.OutcomeBroken, joinProblems(problems))
	}
	if !ev.holds(r, o) {
		return nil
	}
	if !r.UsesOnly(ev.used) {
		return e.record(ctx, r, o, rule.OutcomeSkipped, detailUnusedProperty)
	}
	outcome, detail, err := e.apply(ctx, ev, o, r)
	if err != nil {
		return err
	}
	return e.record(ctx, r, o, outcome, detail)
}

// apply はルール r のアクションを SAVEPOINT の中で順に当てる。ドメインエラーならルールの変更だけを巻き戻して failed
// を返し、それ以外のエラーはそのまま返す。
func (e *Engine) apply(ctx context.Context, ev *evaluation, o occurrence.Occurrence, r rule.Rule) (rule.RunOutcome, string, error) {
	var outcome rule.RunOutcome
	var detail string
	err := e.tx.InSavepoint(ctx, func(ctx context.Context) error {
		var err error
		outcome, detail, err = e.effects(ctx, ev, o, r)
		return err
	})
	switch {
	case err == nil:
		return outcome, detail, nil
	case isDomainError(err):
		slog.Warn("rule failed", "rule", r.ID.String(), "occurrence", o.ID.String(), "error", err)
		return rule.OutcomeFailed, failureDetail(err), nil
	default:
		return "", "", err
	}
}

// effects は実行の計画の Effect を順に当て、結果と記録の Detail を返す。1 つでも変われば applied、出来事のタスクが
// 消えていれば skipped、どれも変わらなければ no_change。出来事 1 件で当てる数の上限に収まらなければ、何も当てずに failed。
func (e *Engine) effects(ctx context.Context, ev *evaluation, o occurrence.Occurrence, r rule.Rule) (rule.RunOutcome, string, error) {
	by := activity.ByRule(uuid.UUID(r.ID))
	set := status.Set{Statuses: slices.Collect(maps.Values(ev.statuses()))}
	plan := r.Plan(set)
	var children []task.ID
	if slices.ContainsFunc(plan, func(eff rule.Effect) bool { return eff.Target.IsChildren() }) {
		// 上限を超えることが分かれば足りるので、子が多くても上限 + 1 件までしか読まない。
		var err error
		if children, err = e.tasks.ChildIDs(ctx, ev.ps, o.TaskID, rule.MaxEffectsPerOccurrence+1); err != nil {
			return "", "", err
		}
	}
	budget, ok := ev.budget.Spend(plan, len(children))
	if !ok {
		slog.Warn("rule over the effect limit", "rule", r.ID.String(), "occurrence", o.ID.String())
		return rule.OutcomeFailed, detailEffectLimit, nil
	}
	ev.budget = budget
	changed, gone := false, false
	for _, eff := range plan {
		targets := []task.ID{o.TaskID}
		if eff.Target.IsChildren() {
			targets = children
		}
		for _, id := range targets {
			ok, reached, err := e.effect(ctx, ev, o, r, by, eff, id)
			if err != nil {
				return "", "", err
			}
			changed = changed || ok
			gone = gone || (!reached && eff.Target.IsSelf())
		}
	}
	switch {
	case changed:
		return rule.OutcomeApplied, "", nil
	case gone:
		return rule.OutcomeSkipped, detailTaskGone, nil
	default:
		return rule.OutcomeNoChange, "", nil
	}
}

// effect は Effect をタスク id に当て、変わったか(changed)と、タスクがあったか(reached)を返す。
func (e *Engine) effect(ctx context.Context, ev *evaluation, o occurrence.Occurrence, r rule.Rule, by activity.Actor,
	eff rule.Effect, id task.ID,
) (changed, reached bool, err error) {
	if eff.HasComment {
		posted, err := e.comments.PostAutomation(ctx, o.WorkspaceID, o.ProjectID, uuid.UUID(r.ID), id, eff.Comment)
		return posted, posted, err
	}
	changed, err = e.tasks.ApplyAutomation(ctx, o.WorkspaceID, o.ProjectID, by, id, func(cur task.Task) (apptask.Patch, bool, error) {
		reached = true
		m := eff.Patch.ApplyTo(cur, ev.statuses())
		return patchOf(m), !m.Empty(), nil
	})
	return changed, reached, err
}

func (e *Engine) record(ctx context.Context, r rule.Rule, o occurrence.Occurrence, outcome rule.RunOutcome, detail string) error {
	return e.repo.AppendRun(ctx, rule.NewRun(r, o, outcome, detail, e.now()))
}

// patchOf は今のタスクに当てる値を apptask の変更にする。
func patchOf(m rule.Mutation) apptask.Patch {
	var p apptask.Patch
	p.Status, p.SetStatus = m.Status, m.SetStatus
	p.Labels, p.SetLabels = m.Labels, m.SetLabels
	p.Assignees, p.SetAssignees = m.Assignees, m.SetAssignees
	if m.SetProperty {
		p.Properties = map[property.ID]apptask.PropertyInput{m.Property: {Raw: m.Value}}
	}
	return p
}

func joinProblems(ps []rule.Problem) string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, problemTexts[p])
	}
	return strings.Join(out, "。")
}

// failureDetail は失敗の記録に残す、err の種類ごとの固定の文言を返す。
func failureDetail(err error) string {
	switch {
	case errors.Is(err, domain.ErrValidation):
		return detailValidation
	case errors.Is(err, domain.ErrForbidden):
		return detailForbidden
	case errors.Is(err, domain.ErrNotFound):
		return detailNotFound
	case errors.Is(err, domain.ErrConflict):
		return detailConflict
	default:
		return detailInternal
	}
}

// isDomainError は err が、そのルールの中身や対象の状態から来る失敗(再試行しても変わらない)かを返す。
func isDomainError(err error) bool {
	return errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrForbidden) ||
		errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrConflict)
}
