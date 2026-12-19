package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// endedFlowPhase は終わった流れの段階。終わっていない流れの条件は、これ以外。
const endedFlowPhase = string(agentrun.PhaseEnded)

// agentReviewFlowRow はレビューの流れ 1 件。trigger_run_id に一意で、同じ run から流れは 1 つしか始まらない。
// PRs は流れが見る PR の JSON の配列。エージェントやタスクや run が消えても残すので、外部キーは張らない。
// ゼロ値の ID(実装役が決まらない・今の run が無い)は NULL。
type agentReviewFlowRow struct {
	ID                uuid.UUID  `gorm:"type:uuid;primaryKey"`
	WorkspaceID       uuid.UUID  `gorm:"type:uuid;not null"`
	TaskID            uuid.UUID  `gorm:"type:uuid;not null;index:idx_agent_review_flows_task,priority:1"`
	TriggerRunID      uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:idx_agent_review_flows_trigger"`
	RequesterID       uuid.UUID  `gorm:"type:uuid;not null"`
	Manual            bool       `gorm:"not null;default:false"`
	ImplementerID     *uuid.UUID `gorm:"type:uuid"`
	ImplementerModel  string     `gorm:"type:text;not null;default:''"`
	ImplementerEffort string     `gorm:"type:text;not null;default:''"`
	ReviewerID        uuid.UUID  `gorm:"type:uuid;not null"`
	ReviewerModel     string     `gorm:"type:text;not null;default:''"`
	ReviewerEffort    string     `gorm:"type:text;not null;default:''"`
	Phase             string     `gorm:"type:text;not null;index:idx_agent_review_flows_phase"`
	Round             int        `gorm:"not null"`
	RunID             *uuid.UUID `gorm:"type:uuid"`
	LastRunID         *uuid.UUID `gorm:"type:uuid"`
	Since             *time.Time
	EndReason         string `gorm:"type:text;not null;default:''"`
	PRs               []byte `gorm:"column:prs;type:jsonb;not null"`
	CreatedAt         time.Time
}

func (agentReviewFlowRow) TableName() string { return "agent_review_flows" }

// flowPRJSON は PRs の 1 要素の JSON。
type flowPRJSON struct {
	RepositoryID   int64  `json:"repository_id"`
	InstallationID int64  `json:"installation_id"`
	FullName       string `json:"full_name"`
	Number         int    `json:"number"`
	HeadSHA        string `json:"head_sha"`
	Lines          int    `json:"lines"`
	Must           int    `json:"must"`
	Optional       int    `json:"optional"`
	Drop           string `json:"drop"`
	// PushedByRun は run が push した既存の PR であること。キーの無いころの JSON は false として読む。
	PushedByRun bool `json:"pushed_by_run"`
}

// agentRunPullRequestRow は run が出した PR。ワークスペースの中でリポジトリと番号に一意で、先に出した run を残す。
type agentRunPullRequestRow struct {
	WorkspaceID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	RepositoryID int64     `gorm:"primaryKey;autoIncrement:false"`
	Number       int       `gorm:"primaryKey;autoIncrement:false"`
	RunID        uuid.UUID `gorm:"type:uuid;not null;index:idx_agent_run_pull_requests_run"`
	TaskID       uuid.UUID `gorm:"type:uuid;not null;index:idx_agent_run_pull_requests_task,priority:1"`
	AgentID      uuid.UUID `gorm:"type:uuid;not null"`
	FullName     string    `gorm:"type:text;not null"`
	CreatedAt    time.Time
}

func (agentRunPullRequestRow) TableName() string { return "agent_run_pull_requests" }

// agentRunReviewRow は run が PR に書いたレビュー。Findings は指摘の JSON の配列。
type agentRunReviewRow struct {
	RunID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	RepositoryID   int64     `gorm:"primaryKey;autoIncrement:false"`
	Number         int       `gorm:"primaryKey;autoIncrement:false"`
	FullName       string    `gorm:"type:text;not null"`
	SHA            string    `gorm:"column:sha;type:text;not null"`
	GitHubReviewID int64     `gorm:"column:github_review_id;not null"`
	Summary        string    `gorm:"type:text;not null"`
	Findings       []byte    `gorm:"type:jsonb;not null"`
	CreatedAt      time.Time
}

func (agentRunReviewRow) TableName() string { return "agent_run_reviews" }

// findingJSON は Findings の 1 要素の JSON。
type findingJSON struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Body     string `json:"body"`
	Severity string `json:"severity"`
}

func nullUUID[T ~[16]byte](id T) *uuid.UUID {
	if id == *new(T) {
		return nil
	}
	u := uuid.UUID(id)
	return &u
}

func newFlowRow(f agentrun.ReviewFlow) (agentReviewFlowRow, error) {
	prs := make([]flowPRJSON, 0, len(f.PRs))
	for _, p := range f.PRs {
		prs = append(prs, flowPRJSON{
			RepositoryID: p.RepositoryID, InstallationID: p.InstallationID, FullName: p.FullName, Number: p.Number,
			HeadSHA: p.HeadSHA, Lines: p.Lines, Must: p.Must, Optional: p.Optional, Drop: string(p.Drop), PushedByRun: p.PushedByRun,
		})
	}
	encoded, err := json.Marshal(prs)
	if err != nil {
		return agentReviewFlowRow{}, fmt.Errorf("encode review flow pull requests: %w", err)
	}
	return agentReviewFlowRow{
		ID: uuid.UUID(f.ID), WorkspaceID: uuid.UUID(f.WorkspaceID), TaskID: uuid.UUID(f.TaskID), TriggerRunID: uuid.UUID(f.Trigger),
		RequesterID: uuid.UUID(f.Requester), Manual: f.Manual,
		ImplementerID: nullUUID(f.Implementer), ImplementerModel: string(f.ImplementerModel), ImplementerEffort: string(f.ImplementerEffort),
		ReviewerID: uuid.UUID(f.Reviewer), ReviewerModel: string(f.ReviewerModel), ReviewerEffort: string(f.ReviewerEffort),
		Phase: string(f.Phase), Round: f.Round, RunID: nullUUID(f.Run), LastRunID: nullUUID(f.LastRun), Since: toNullTime(f.Since),
		EndReason: string(f.End), PRs: encoded,
	}, nil
}

func (row agentReviewFlowRow) toDomain() (agentrun.ReviewFlow, error) {
	corrupt := func(err error) (agentrun.ReviewFlow, error) {
		return agentrun.ReviewFlow{}, fmt.Errorf("corrupt review flow %s: %v", row.ID, err)
	}
	phase, err := agentrun.ParseFlowPhase(row.Phase)
	if err != nil {
		return corrupt(err)
	}
	var end agentrun.FlowEnd
	if row.EndReason != "" {
		if end, err = agentrun.ParseFlowEnd(row.EndReason); err != nil {
			return corrupt(err)
		}
	}
	f := agentrun.ReviewFlow{
		ID: agentrun.ReviewFlowID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), TaskID: task.ID(row.TaskID),
		Trigger: agentrun.ID(row.TriggerRunID), Requester: user.ID(row.RequesterID), Manual: row.Manual,
		Reviewer: agent.ID(row.ReviewerID), Phase: phase, Round: row.Round, Since: fromNullTime(row.Since), End: end,
	}
	if row.ImplementerID != nil {
		f.Implementer = agent.ID(*row.ImplementerID)
	}
	if row.RunID != nil {
		f.Run = agentrun.ID(*row.RunID)
	}
	if row.LastRunID != nil {
		f.LastRun = agentrun.ID(*row.LastRunID)
	}
	// 空のモデルと effort は、エージェントの設定を使うことを表す(検証しない)。
	if row.ImplementerModel != "" {
		if f.ImplementerModel, err = agent.ParseModel(row.ImplementerModel); err != nil {
			return corrupt(err)
		}
	}
	if row.ImplementerEffort != "" {
		if f.ImplementerEffort, err = agent.ParseEffort(row.ImplementerEffort); err != nil {
			return corrupt(err)
		}
	}
	if row.ReviewerModel != "" {
		if f.ReviewerModel, err = agent.ParseModel(row.ReviewerModel); err != nil {
			return corrupt(err)
		}
	}
	if row.ReviewerEffort != "" {
		if f.ReviewerEffort, err = agent.ParseEffort(row.ReviewerEffort); err != nil {
			return corrupt(err)
		}
	}
	var prs []flowPRJSON
	if err := json.Unmarshal(row.PRs, &prs); err != nil {
		return corrupt(err)
	}
	for _, p := range prs {
		drop, err := agentrun.ParseFlowDrop(p.Drop)
		if err != nil {
			return corrupt(err)
		}
		f.PRs = append(f.PRs, agentrun.FlowPR{
			RepositoryID: p.RepositoryID, InstallationID: p.InstallationID, FullName: p.FullName, Number: p.Number,
			HeadSHA: p.HeadSHA, Lines: p.Lines, Must: p.Must, Optional: p.Optional, Drop: drop, PushedByRun: p.PushedByRun,
		})
	}
	return f, nil
}

func flowsOf(rows []agentReviewFlowRow) ([]agentrun.ReviewFlow, error) {
	out := make([]agentrun.ReviewFlow, 0, len(rows))
	for _, row := range rows {
		f, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// CreateFlow は流れを足す。同じ Trigger の流れがあれば ErrConflict。ON CONFLICT DO NOTHING で判定する(一意制約違反を
// 起こすと PostgreSQL が呼び出し側のトランザクションを中断させるため)。
func (r *AgentRunRepository) CreateFlow(ctx context.Context, f agentrun.ReviewFlow) error {
	row, err := newFlowRow(f)
	if err != nil {
		return err
	}
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return fmt.Errorf("create review flow: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: review flow already exists", domain.ErrConflict)
	}
	return nil
}

func (r *AgentRunRepository) findFlow(q *gorm.DB) (agentrun.ReviewFlow, error) {
	var row agentReviewFlowRow
	if err := q.Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return agentrun.ReviewFlow{}, fmt.Errorf("%w: review flow", domain.ErrNotFound)
		}
		return agentrun.ReviewFlow{}, fmt.Errorf("find review flow: %w", err)
	}
	return row.toDomain()
}

// FlowForUpdate は流れの行を FOR UPDATE で読む。トランザクションの中で、run の行の後に呼ぶ。
func (r *AgentRunRepository) FlowForUpdate(ctx context.Context, id agentrun.ReviewFlowID) (agentrun.ReviewFlow, error) {
	return r.findFlow(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", uuid.UUID(id)))
}

// FindFlow は流れを押さえずに読む。
func (r *AgentRunRepository) FindFlow(ctx context.Context, id agentrun.ReviewFlowID) (agentrun.ReviewFlow, error) {
	return r.findFlow(conn(ctx, r.DB).Where("id = ?", uuid.UUID(id)))
}

// FlowInScope は scope のワークスペースの流れだけを読む。
func (r *AgentRunRepository) FlowInScope(ctx context.Context, scope access.WorkspaceScope, id agentrun.ReviewFlowID) (agentrun.ReviewFlow, error) {
	return r.findFlow(conn(ctx, r.DB).Where("id = ? AND workspace_id = ?", uuid.UUID(id), scope.WorkspaceID()))
}

// SaveFlow は変わりうる列(段階・回・今の run・直前の run・CI を待ち始めた時刻・終わりの理由・PR の一覧)だけを上書きする。
func (r *AgentRunRepository) SaveFlow(ctx context.Context, f agentrun.ReviewFlow) error {
	row, err := newFlowRow(f)
	if err != nil {
		return err
	}
	res := conn(ctx, r.DB).Model(&agentReviewFlowRow{}).Where("id = ?", row.ID).Updates(map[string]any{
		"phase": row.Phase, "round": row.Round, "run_id": row.RunID, "last_run_id": row.LastRunID, "since": row.Since,
		"end_reason": row.EndReason, "prs": row.PRs,
	})
	if res.Error != nil {
		return fmt.Errorf("save review flow: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: review flow", domain.ErrNotFound)
	}
	return nil
}

// ActiveFlows は終わっていない流れを作成順(ID は時刻順)に返す。無ければ空のスライス。
func (r *AgentRunRepository) ActiveFlows(ctx context.Context) ([]agentrun.ReviewFlow, error) {
	var rows []agentReviewFlowRow
	if err := conn(ctx, r.DB).Where("phase <> ?", endedFlowPhase).Order("created_at, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list active review flows: %w", err)
	}
	return flowsOf(rows)
}

// ActiveFlowsForTask はタスク t の終わっていない流れを、ID 順に FOR UPDATE で押さえて返す。トランザクションの中で呼ぶ。
func (r *AgentRunRepository) ActiveFlowsForTask(ctx context.Context, t task.ID) ([]agentrun.ReviewFlow, error) {
	var rows []agentReviewFlowRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("task_id = ? AND phase <> ?", uuid.UUID(t), endedFlowPhase).Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("lock active review flows: %w", err)
	}
	return flowsOf(rows)
}

// HasActiveFlowForTask はタスク t に終わっていないレビューの流れがあるかを、押さえずに読む。
func (r *AgentRunRepository) HasActiveFlowForTask(ctx context.Context, t task.ID) (bool, error) {
	var n int64
	err := conn(ctx, r.DB).Model(&agentReviewFlowRow{}).Where("task_id = ? AND phase <> ?", uuid.UUID(t), endedFlowPhase).Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("count active review flows of task: %w", err)
	}
	return n > 0, nil
}

// TakenOverByHuman はタスク t を人が引き取ったかを、押さえずに読む。人の依頼の run(自動化の印の無い run)が 1 つでもあるか、
// 自動化の run に依頼者(サービスアカウント)でない人が依頼を足したか(動いている自動化の run への人のメンション)、最後の
// 自動化の run が人の中止(canceled_by_user)で終わったか、最後のレビューの流れが人の中止で終わったとき真。
func (r *AgentRunRepository) TakenOverByHuman(ctx context.Context, t task.ID) (bool, error) {
	var n int64
	if err := conn(ctx, r.DB).Model(&agentRunRow{}).Where("task_id = ? AND NOT automated", uuid.UUID(t)).Count(&n).Error; err != nil {
		return false, fmt.Errorf("count human agent runs of task: %w", err)
	}
	if n > 0 {
		return true, nil
	}
	err := conn(ctx, r.DB).Model(&agentRunInputRow{}).
		Joins("JOIN agent_runs ON agent_runs.id = agent_run_inputs.run_id").
		Where("agent_runs.task_id = ? AND agent_runs.automated AND agent_run_inputs.author_id <> agent_runs.requester_id", uuid.UUID(t)).
		Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("count human inputs of automated agent runs of task: %w", err)
	}
	if n > 0 {
		return true, nil
	}
	var runs []agentRunRow
	if err := conn(ctx, r.DB).Where("task_id = ? AND automated", uuid.UUID(t)).Order("id DESC").Limit(1).Find(&runs).Error; err != nil {
		return false, fmt.Errorf("read last automated agent run of task: %w", err)
	}
	if len(runs) > 0 {
		last, err := runs[0].toDomain()
		if err != nil {
			return false, err
		}
		if last.EndReason.IsCanceledByUser() {
			return true, nil
		}
	}
	var flows []agentReviewFlowRow
	if err := conn(ctx, r.DB).Where("task_id = ?", uuid.UUID(t)).Order("id DESC").Limit(1).Find(&flows).Error; err != nil {
		return false, fmt.Errorf("read last review flow of task: %w", err)
	}
	if len(flows) == 0 {
		return false, nil
	}
	last, err := flows[0].toDomain()
	if err != nil {
		return false, err
	}
	return last.End.IsCanceledByUser(), nil
}

// FlowsForTask は ps のワークスペースのタスク t の流れを、終わったものも含め新しい順に返す。
func (r *AgentRunRepository) FlowsForTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]agentrun.ReviewFlow, error) {
	var rows []agentReviewFlowRow
	err := conn(ctx, r.DB).Where("workspace_id = ? AND task_id = ?", ps.Workspace().WorkspaceID(), uuid.UUID(t)).
		Order("created_at DESC, id DESC").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list review flows: %w", err)
	}
	return flowsOf(rows)
}

// SavePullRequest は run が出した PR を足す。ワークスペースの中で同じリポジトリ・番号の記録があれば何もしない(先に出した
// run を残す)。ON CONFLICT DO NOTHING なので、トランザクションを中断させない。
func (r *AgentRunRepository) SavePullRequest(ctx context.Context, run agentrun.Run, repo int64, fullName string, number int) error {
	row := agentRunPullRequestRow{
		WorkspaceID: uuid.UUID(run.WorkspaceID), RepositoryID: repo, Number: number, RunID: uuid.UUID(run.ID),
		TaskID: uuid.UUID(run.TaskID), AgentID: uuid.UUID(run.AgentID), FullName: fullName,
	}
	if err := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return fmt.Errorf("save agent run pull request: %w", err)
	}
	return nil
}

func pullRequestsOf(rows []agentRunPullRequestRow) []appagentrun.AgentPullRequest {
	out := make([]appagentrun.AgentPullRequest, 0, len(rows))
	for _, row := range rows {
		out = append(out, appagentrun.AgentPullRequest{
			RunID: agentrun.ID(row.RunID), AgentID: agent.ID(row.AgentID), RepositoryID: row.RepositoryID, FullName: row.FullName, Number: row.Number,
		})
	}
	return out
}

// PullRequestsByRun は run が出した PR を、リポジトリの ID・番号の順に返す。
func (r *AgentRunRepository) PullRequestsByRun(ctx context.Context, id agentrun.ID) ([]appagentrun.AgentPullRequest, error) {
	var rows []agentRunPullRequestRow
	if err := conn(ctx, r.DB).Where("run_id = ?", uuid.UUID(id)).Order("repository_id, number").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list agent run pull requests: %w", err)
	}
	return pullRequestsOf(rows), nil
}

// PullRequestsByTask はワークスペース ws のタスク t の run が出した PR を、リポジトリの ID・番号の順に返す。
func (r *AgentRunRepository) PullRequestsByTask(ctx context.Context, ws workspace.ID, t task.ID) ([]appagentrun.AgentPullRequest, error) {
	var rows []agentRunPullRequestRow
	err := conn(ctx, r.DB).Where("workspace_id = ? AND task_id = ?", uuid.UUID(ws), uuid.UUID(t)).
		Order("repository_id, number").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list task pull requests: %w", err)
	}
	return pullRequestsOf(rows), nil
}

// CutBranches はワークスペース ws のタスク t の run が切ったブランチ(pull_request が 0 のもの)を、新しい run
// (ID は時刻順)から、同じ run ではリポジトリの ID 順に返す。
func (r *AgentRunRepository) CutBranches(ctx context.Context, ws workspace.ID, t task.ID) ([]agentrun.Branch, error) {
	var rows []agentRunBranchRow
	err := conn(ctx, r.DB).
		Where("pull_request = 0 AND run_id IN (?)",
			conn(ctx, r.DB).Model(&agentRunRow{}).Select("id").Where("workspace_id = ? AND task_id = ?", uuid.UUID(ws), uuid.UUID(t))).
		Order("run_id DESC, repository_id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list cut branches: %w", err)
	}
	return branchesOf(rows), nil
}

// PushedPullRequestBranches はワークスペース ws のタスク t の run が push した既存の PR のブランチ(pull_request が 0 でなく、
// pushed_by_run のもの)を、新しい run(ID は時刻順)から、同じ run ではリポジトリの ID 順に返す。
func (r *AgentRunRepository) PushedPullRequestBranches(ctx context.Context, ws workspace.ID, t task.ID) ([]agentrun.Branch, error) {
	var rows []agentRunBranchRow
	err := conn(ctx, r.DB).
		Where("pull_request <> 0 AND pushed_by_run AND run_id IN (?)",
			conn(ctx, r.DB).Model(&agentRunRow{}).Select("id").Where("workspace_id = ? AND task_id = ?", uuid.UUID(ws), uuid.UUID(t))).
		Order("run_id DESC, repository_id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list pushed pull request branches: %w", err)
	}
	return branchesOf(rows), nil
}

func branchesOf(rows []agentRunBranchRow) []agentrun.Branch {
	out := make([]agentrun.Branch, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.toDomain())
	}
	return out
}

// SaveRunReview は run が PR に書いたレビューを足すか、同じ run・リポジトリ・番号なら上書きする。
func (r *AgentRunRepository) SaveRunReview(ctx context.Context, rv agentrun.RunReview) error {
	findings := make([]findingJSON, 0, len(rv.Findings))
	for _, f := range rv.Findings {
		findings = append(findings, findingJSON{Path: f.Path, Line: f.Line, Body: f.Body, Severity: string(f.Severity)})
	}
	encoded, err := json.Marshal(findings)
	if err != nil {
		return fmt.Errorf("encode run review findings: %w", err)
	}
	row := agentRunReviewRow{
		RunID: uuid.UUID(rv.RunID), RepositoryID: rv.RepositoryID, Number: rv.Number, FullName: rv.FullName, SHA: rv.SHA,
		GitHubReviewID: rv.GitHubReviewID, Summary: rv.Summary, Findings: encoded,
	}
	err = conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "run_id"}, {Name: "repository_id"}, {Name: "number"}},
		DoUpdates: clause.AssignmentColumns([]string{"full_name", "sha", "github_review_id", "summary", "findings"}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("save agent run review: %w", err)
	}
	return nil
}

// RunReviews は run が書いたレビューを、リポジトリの ID・番号の順に返す。
func (r *AgentRunRepository) RunReviews(ctx context.Context, id agentrun.ID) ([]agentrun.RunReview, error) {
	var rows []agentRunReviewRow
	if err := conn(ctx, r.DB).Where("run_id = ?", uuid.UUID(id)).Order("repository_id, number").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list agent run reviews: %w", err)
	}
	return runReviewsOf(rows)
}

// ReviewsByFlow は流れ id の run が書いたレビューを、run の古い順(ID は時刻順)、同じ run ではリポジトリの ID・番号の順に返す。
func (r *AgentRunRepository) ReviewsByFlow(ctx context.Context, id agentrun.ReviewFlowID) ([]agentrun.RunReview, error) {
	var rows []agentRunReviewRow
	err := conn(ctx, r.DB).
		Where("run_id IN (?)", conn(ctx, r.DB).Model(&agentRunRow{}).Select("id").Where("review_flow_id = ?", uuid.UUID(id))).
		Order("run_id, repository_id, number").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list review flow reviews: %w", err)
	}
	return runReviewsOf(rows)
}

// runReviewsOf は rows をレビューにする。指摘は domain の検証を通して読む。
func runReviewsOf(rows []agentRunReviewRow) ([]agentrun.RunReview, error) {
	out := make([]agentrun.RunReview, 0, len(rows))
	for _, row := range rows {
		var raw []findingJSON
		if err := json.Unmarshal(row.Findings, &raw); err != nil {
			return nil, fmt.Errorf("corrupt agent run review %s/%d/%d: %v", row.RunID, row.RepositoryID, row.Number, err)
		}
		in := make([]agentrun.Finding, 0, len(raw))
		for _, f := range raw {
			in = append(in, agentrun.Finding{Path: f.Path, Line: f.Line, Body: f.Body, Severity: agentrun.Severity(f.Severity)})
		}
		findings, err := agentrun.NewFindings(in)
		if err != nil {
			return nil, fmt.Errorf("corrupt agent run review %s/%d/%d: %v", row.RunID, row.RepositoryID, row.Number, err)
		}
		out = append(out, agentrun.RunReview{
			RunID: agentrun.ID(row.RunID), RepositoryID: row.RepositoryID, FullName: row.FullName, Number: row.Number, SHA: row.SHA,
			GitHubReviewID: row.GitHubReviewID, Summary: row.Summary, Findings: findings,
		})
	}
	return out, nil
}
