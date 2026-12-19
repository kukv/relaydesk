package db

import (
	"context"
	"database/sql"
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
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// activeRunStates はまだ終わっていない(待機・実行中・CI 待ち・確認待ち)run の条件。部分一意の索引 idx_agent_runs_active の where と、
// それを的にする ON CONFLICT の WHERE を同じ形に保つ。GORM のタグは索引の設定をカンマで区切るので、IN (...) ではなく OR で
// 書く。AND と並べても崩れないように括弧で囲む。
const activeRunStates = "(state = 'queued' OR state = 'running' OR state = 'waiting_ci' OR state = 'waiting_reply')"

// readyRunStates は agent が進める(待機・実行中の)run の条件。CI 待ちの run は agent の goroutine を使わないので、
// 拾わず、ワークスペースの同時実行数にも数えない。
const readyRunStates = "(state = 'queued' OR state = 'running')"

// podRunStates は作業場所の Pod を持ちうる(実行中・CI 待ちの)run の条件。Pod は clone で立ち、確認待ちでは消える。DB では
// Pod の有無が分からないので、まだ clone していない実行中の run も数える(多めに数える側に倒す)。
const podRunStates = "(state = 'running' OR state = 'waiting_ci')"

// agentRunRow は run 1 件。同じタスク・同じエージェントの実行中の run は、部分一意の索引で 1 つに限る。
// エージェントやタスクが消えても残すので、外部キーは張らない。
type agentRunRow struct {
	ID               uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID      uuid.UUID `gorm:"type:uuid;not null;index:idx_agent_runs_workspace_task,priority:1"`
	ProjectID        uuid.UUID `gorm:"type:uuid;not null"`
	TaskID           uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_agent_runs_active,priority:1,where:state = 'queued' OR state = 'running' OR state = 'waiting_ci' OR state = 'waiting_reply';index:idx_agent_runs_workspace_task,priority:2"`
	AgentID          uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_agent_runs_active,priority:2,where:state = 'queued' OR state = 'running' OR state = 'waiting_ci' OR state = 'waiting_reply'"`
	RequesterID      uuid.UUID `gorm:"type:uuid;not null"`
	Model            string    `gorm:"type:text;not null"`
	Effort           string    `gorm:"type:text;not null;default:'high'"`
	Mode             string    `gorm:"type:text;not null;default:'edit'"`
	State            string    `gorm:"type:text;not null;index:idx_agent_runs_state"`
	EndReason        string    `gorm:"type:text;not null;default:''"`
	InputTokens      int64     `gorm:"not null;default:0"`
	CacheWriteTokens int64     `gorm:"not null;default:0"`
	CacheReadTokens  int64     `gorm:"not null;default:0"`
	OutputTokens     int64     `gorm:"not null;default:0"`
	TokenLimit       int64     `gorm:"not null"`
	InstallationID   int64     `gorm:"not null;default:0"`
	SandboxLosses    int       `gorm:"not null;default:0"`
	CreatedAt        time.Time
	StartedAt        *time.Time
	EndedAt          *time.Time
	// CIWait* は run の CI の待ち先(agentrun.Run.CIWait)。待ち先が無ければゼロ値で、ci_wait_since は NULL。
	CIWaitStepSeq      int    `gorm:"not null;default:0"`
	CIWaitToolUseID    string `gorm:"type:text;not null;default:''"`
	CIWaitRepositoryID int64  `gorm:"not null;default:0"`
	CIWaitFullName     string `gorm:"type:text;not null;default:''"`
	CIWaitSHA          string `gorm:"type:text;not null;default:''"`
	CIWaitPullRequest  int    `gorm:"not null;default:0"`
	CIWaitSince        *time.Time
	CIFailures         int `gorm:"not null;default:0"`
	// LastCI は最後の CI 待ちの結果(agentrun.Run.LastCI)。まだ待っていないか、待った後に push したら空。
	LastCI string `gorm:"column:last_ci;type:text;not null;default:''"`
	// ReplyWait* は run の確認待ちの待ち先(agentrun.Run.ReplyWait)。待ち先が無ければ comment_id と since は NULL。
	// WaitedMs は返事を待った時間の合計(ミリ秒)。
	ReplyWaitStepSeq   int        `gorm:"not null;default:0"`
	ReplyWaitToolUseID string     `gorm:"type:text;not null;default:''"`
	ReplyWaitCommentID *uuid.UUID `gorm:"type:uuid"`
	ReplyWaitSince     *time.Time
	WaitedMs           int64 `gorm:"type:bigint;not null;default:0"`
	// ReviewFlowID は run が属するレビューの流れ(agentrun.Run.Flow)。流れの外ならNULL(列の無かったころの行も)。
	// 流れが消えても run は残すので、外部キーは張らない。
	ReviewFlowID *uuid.UUID `gorm:"type:uuid"`
	// Automated は自動化が立てた run の印(agentrun.Run.Automated)。足すときに決まり、Save では書き換えない。
	Automated bool `gorm:"not null;default:false"`
}

func (agentRunRow) TableName() string { return "agent_runs" }

// agentRunQuestionRow は run がタスクに書いた質問。コメントごとに 1 行で、workspace_id は run の行から埋める。
// Options は選択肢の JSON の配列(自由に答える質問は空の配列)。エージェントやコメントが消えても残すので、外部キーは張らない。
// Subtasks は子タスクの提案(`{title, body, after}` の JSON の配列)、ApprovedBy・ApprovedTaskIDs は承認した人と
// できた子タスクの ID(番号順の JSON の配列)。ただの質問と未承認では、どれも NULL。
type agentRunQuestionRow struct {
	CommentID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	RunID       uuid.UUID `gorm:"type:uuid;not null;index:idx_agent_run_questions_run"`
	AgentID     uuid.UUID `gorm:"type:uuid;not null"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null"`
	Options     []byte    `gorm:"type:jsonb;not null"`
	Subtasks    []byte    `gorm:"type:jsonb"`
	// ApprovedBy は承認した人。
	ApprovedBy      *uuid.UUID `gorm:"type:uuid"`
	ApprovedTaskIDs []byte     `gorm:"type:jsonb"`
	CreatedAt       time.Time
}

// proposedSubtaskJSON は Subtasks の 1 要素の JSON。
type proposedSubtaskJSON struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	After []int  `json:"after"`
}

func (agentRunQuestionRow) TableName() string { return "agent_run_questions" }

func (row agentRunQuestionRow) toDomain() (agentrun.Question, error) {
	var options []string
	if err := json.Unmarshal(row.Options, &options); err != nil {
		return agentrun.Question{}, fmt.Errorf("corrupt agent run question %s: %v", row.CommentID, err)
	}
	if len(options) == 0 {
		options = nil
	}
	q := agentrun.Question{
		RunID: agentrun.ID(row.RunID), AgentID: agent.ID(row.AgentID), CommentID: comment.ID(row.CommentID), Options: options,
	}
	if row.Subtasks != nil {
		var subtasks []proposedSubtaskJSON
		if err := json.Unmarshal(row.Subtasks, &subtasks); err != nil {
			return agentrun.Question{}, fmt.Errorf("corrupt agent run question %s subtasks: %v", row.CommentID, err)
		}
		for _, st := range subtasks {
			title, err := task.NewTitle(st.Title)
			if err != nil {
				return agentrun.Question{}, fmt.Errorf("corrupt agent run question %s subtask title: %v", row.CommentID, err)
			}
			body, err := task.NewBody(st.Body)
			if err != nil {
				return agentrun.Question{}, fmt.Errorf("corrupt agent run question %s subtask body: %v", row.CommentID, err)
			}
			after := st.After
			if len(after) == 0 {
				after = nil
			}
			q.Subtasks = append(q.Subtasks, agentrun.ProposedSubtask{Title: title, Body: body, After: after})
		}
	}
	if row.ApprovedBy != nil {
		q.ApprovedBy = user.ID(*row.ApprovedBy)
	}
	if row.ApprovedTaskIDs != nil {
		var ids []uuid.UUID
		if err := json.Unmarshal(row.ApprovedTaskIDs, &ids); err != nil {
			return agentrun.Question{}, fmt.Errorf("corrupt agent run question %s approved tasks: %v", row.CommentID, err)
		}
		for _, id := range ids {
			q.ApprovedTasks = append(q.ApprovedTasks, task.ID(id))
		}
	}
	return q, nil
}

// agentPushClaimRow はタスクで push する権利を持つ run。タスクごとに 1 行で、持っている run が終われば別の run が奪う。
// タスクや run が消えても残すので、外部キーは張らない。
type agentPushClaimRow struct {
	TaskID uuid.UUID `gorm:"type:uuid;primaryKey"`
	RunID  uuid.UUID `gorm:"type:uuid;not null"`
}

func (agentPushClaimRow) TableName() string { return "agent_push_claims" }

// agentRunBranchRow は run がリポジトリに push したブランチ。run とリポジトリごとに 1 行。
type agentRunBranchRow struct {
	RunID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	RepositoryID int64     `gorm:"primaryKey;autoIncrement:false"`
	FullName     string    `gorm:"type:text;not null"`
	Name         string    `gorm:"type:text;not null"`
	PullRequest  int       `gorm:"not null;default:0"`
	ExpectedHead string    `gorm:"type:text;not null;default:''"`
	HeadMoves    int       `gorm:"not null;default:0"`
	// PushedByRun は run がこのブランチに push したこと。列が無いころの行は push していないものとする。
	PushedByRun bool `gorm:"not null;default:false"`
}

func (agentRunBranchRow) TableName() string { return "agent_run_branches" }

func (row agentRunBranchRow) toDomain() agentrun.Branch {
	return agentrun.Branch{
		RunID: agentrun.ID(row.RunID), RepositoryID: row.RepositoryID, FullName: row.FullName, Name: row.Name,
		PullRequest: row.PullRequest, ExpectedHead: row.ExpectedHead, HeadMoves: row.HeadMoves, PushedByRun: row.PushedByRun,
	}
}

// agentRunInputRow は run への依頼 1 件。consumed_step は依頼を入れた手の seq で、まだなら NULL。
type agentRunInputRow struct {
	RunID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	Seq          int       `gorm:"primaryKey;autoIncrement:false"`
	AuthorID     uuid.UUID `gorm:"type:uuid;not null"`
	Source       string    `gorm:"type:text;not null"`
	Body         string    `gorm:"type:text;not null"`
	ConsumedStep *int
}

func (agentRunInputRow) TableName() string { return "agent_run_inputs" }

// agentRunStepRow は会話の 1 手。追記だけで書き換えない。
type agentRunStepRow struct {
	RunID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	Seq              int       `gorm:"primaryKey;autoIncrement:false"`
	Kind             string    `gorm:"type:text;not null"`
	Content          []byte    `gorm:"type:jsonb;not null"`
	InputTokens      int64     `gorm:"not null;default:0"`
	CacheWriteTokens int64     `gorm:"not null;default:0"`
	CacheReadTokens  int64     `gorm:"not null;default:0"`
	OutputTokens     int64     `gorm:"not null;default:0"`
	// Context* は最後の message の反復の使用量(agentrun.Step.Context)。列の無かったころの行は 0。
	ContextInputTokens      int64 `gorm:"not null;default:0"`
	ContextCacheWriteTokens int64 `gorm:"not null;default:0"`
	ContextCacheReadTokens  int64 `gorm:"not null;default:0"`
	ContextOutputTokens     int64 `gorm:"not null;default:0"`
	// Compacted は応答に要約の入った compaction のブロックがあること(agentrun.Step.Compacted)。列の無かったころの行は false。
	Compacted bool `gorm:"not null;default:false"`
	CreatedAt time.Time
}

func (agentRunStepRow) TableName() string { return "agent_run_steps" }

// agentRunToolResultRow はツールの呼び出し 1 回の結果。
type agentRunToolResultRow struct {
	RunID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	StepSeq   int       `gorm:"primaryKey;autoIncrement:false"`
	ToolUseID string    `gorm:"type:text;primaryKey"`
	Tool      string    `gorm:"type:text;not null"`
	IsError   bool      `gorm:"not null"`
	Content   string    `gorm:"type:text;not null"`
	Summary   string    `gorm:"type:text;not null"`
	CreatedAt time.Time
}

func (agentRunToolResultRow) TableName() string { return "agent_run_tool_results" }

// agentSettingsRow はワークスペースごとのエージェントの設定。行が無ければ既定の値。後から足した列は、既にある行に
// 既定の値が入るよう default を付ける(AutoMigrate)。
type agentSettingsRow struct {
	WorkspaceID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	RunTokenLimit      int64     `gorm:"not null"`
	MaxConcurrentRuns  int       `gorm:"not null;default:2"`
	MonthlyTokenBudget int64     `gorm:"not null;default:20000000"`
	// ReviewerAgentID は自動のレビューをするエージェント。NULL はなし(列の無かったころの行も)。
	ReviewerAgentID *uuid.UUID `gorm:"type:uuid"`
	MaxReviewLines  int        `gorm:"not null;default:1000"`
}

func (agentSettingsRow) TableName() string { return "agent_settings" }

// agentTokenUsageRow はワークスペースの月(UTC の月初の日付)ごとのトークンの使用量(重み付き)。run や手の行を
// 消しても使用量は戻らないよう、run とは別に持つ。
type agentTokenUsageRow struct {
	WorkspaceID uuid.UUID `gorm:"type:uuid;primaryKey"`
	Month       time.Time `gorm:"type:date;primaryKey"`
	Weighted    int64     `gorm:"not null;default:0"`
}

func (agentTokenUsageRow) TableName() string { return "agent_token_usage" }

func (row agentRunRow) toDomain() (agentrun.Run, error) {
	model, err := agent.ParseModel(row.Model)
	if err != nil {
		return agentrun.Run{}, fmt.Errorf("corrupt agent run %s: %v", row.ID, err)
	}
	effort, err := agent.ParseEffort(row.Effort)
	if err != nil {
		return agentrun.Run{}, fmt.Errorf("corrupt agent run %s: %v", row.ID, err)
	}
	mode, err := agentrun.ParseMode(row.Mode)
	if err != nil {
		return agentrun.Run{}, fmt.Errorf("corrupt agent run %s: %v", row.ID, err)
	}
	state, err := agentrun.ParseState(row.State)
	if err != nil {
		return agentrun.Run{}, fmt.Errorf("corrupt agent run %s: %v", row.ID, err)
	}
	var reason agentrun.EndReason
	if row.EndReason != "" {
		if reason, err = agentrun.ParseEndReason(row.EndReason); err != nil {
			return agentrun.Run{}, fmt.Errorf("corrupt agent run %s: %v", row.ID, err)
		}
	}
	limit, err := agentrun.NewTokenLimit(row.TokenLimit)
	if err != nil {
		return agentrun.Run{}, fmt.Errorf("corrupt agent run %s: %v", row.ID, err)
	}
	lastCI, err := agentrun.ParseCIOutcome(row.LastCI)
	if err != nil {
		return agentrun.Run{}, fmt.Errorf("corrupt agent run %s: %v", row.ID, err)
	}
	var flow agentrun.ReviewFlowID
	if row.ReviewFlowID != nil {
		flow = agentrun.ReviewFlowID(*row.ReviewFlowID)
	}
	return agentrun.Run{
		ID: agentrun.ID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), ProjectID: project.ID(row.ProjectID),
		TaskID: task.ID(row.TaskID), AgentID: agent.ID(row.AgentID), Requester: user.ID(row.RequesterID),
		Model: model, Effort: effort, Mode: mode, State: state, EndReason: reason,
		Usage: agentrun.Usage{
			Input: row.InputTokens, CacheWrite: row.CacheWriteTokens, CacheRead: row.CacheReadTokens, Output: row.OutputTokens,
		},
		TokenLimit: limit, StartedAt: fromNullTime(row.StartedAt), EndedAt: fromNullTime(row.EndedAt),
		InstallationID: row.InstallationID, SandboxLosses: row.SandboxLosses,
		CIWait: agentrun.CIWait{
			StepSeq: row.CIWaitStepSeq, ToolUseID: row.CIWaitToolUseID, RepositoryID: row.CIWaitRepositoryID,
			FullName: row.CIWaitFullName, SHA: row.CIWaitSHA, PullRequest: row.CIWaitPullRequest, Since: fromNullTime(row.CIWaitSince),
		},
		CIFailures: row.CIFailures,
		LastCI:     lastCI,
		ReplyWait: agentrun.ReplyWait{
			StepSeq: row.ReplyWaitStepSeq, ToolUseID: row.ReplyWaitToolUseID, CommentID: fromNullCommentID(row.ReplyWaitCommentID),
			Since: fromNullTime(row.ReplyWaitSince),
		},
		Waited:    time.Duration(row.WaitedMs) * time.Millisecond,
		Flow:      flow,
		Automated: row.Automated,
	}, nil
}

func fromNullCommentID(id *uuid.UUID) comment.ID {
	if id == nil {
		return comment.ID{}
	}
	return comment.ID(*id)
}

func toNullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func toNullCommentID(id comment.ID) *uuid.UUID {
	if id == (comment.ID{}) {
		return nil
	}
	u := uuid.UUID(id)
	return &u
}

func fromNullTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}

func (row agentRunInputRow) toDomain() (agentrun.Input, error) {
	src, err := agentrun.ParseSource(row.Source)
	if err != nil {
		return agentrun.Input{}, fmt.Errorf("corrupt agent run input %s/%d: %v", row.RunID, row.Seq, err)
	}
	return agentrun.Input{RunID: agentrun.ID(row.RunID), Seq: row.Seq, Author: user.ID(row.AuthorID), Source: src, Body: row.Body}, nil
}

func (row agentRunToolResultRow) toDomain() agentrun.ToolResult {
	return agentrun.ToolResult{
		RunID: agentrun.ID(row.RunID), StepSeq: row.StepSeq, ToolUseID: row.ToolUseID, Tool: row.Tool,
		IsError: row.IsError, Content: row.Content, Summary: row.Summary,
	}
}

// maxCreateOrAppendAttempts は CreateOrAppend が run を足す・押さえるのを試す回数の上限。
const maxCreateOrAppendAttempts = 3

type AgentRunRepository struct{ DB *gorm.DB }

func NewAgentRunRepository(db *gorm.DB) *AgentRunRepository {
	return &AgentRunRepository{DB: db}
}

// CreateOrAppend は、まず run を INSERT ... ON CONFLICT DO NOTHING で足す(一意制約違反を起こすと PostgreSQL が
// 呼び出し側のトランザクションを中断させるため)。足せなければ実行中の行を FOR UPDATE で押さえて依頼を足す。
// 押さえるまでの間に別のトランザクションがその run を終えると、状態の条件に合わず行が読めないので、足し直す。
// どの文もエラーにならない形なので、呼び出し側の 1 つのトランザクションの中で繰り返せる(READ COMMITTED なので、
// 文ごとに他のトランザクションのコミットが見える)。
func (r *AgentRunRepository) CreateOrAppend(ctx context.Context, run agentrun.Run, body string, author user.ID, src agentrun.Source) (agentrun.ID, bool, error) {
	c := conn(ctx, r.DB)
	row := newAgentRunRow(run)
	onActive := onActiveRun()
	for range maxCreateOrAppendAttempts {
		res := c.Clauses(onActive).Create(&row)
		if res.Error != nil {
			return agentrun.ID{}, false, fmt.Errorf("create agent run: %w", res.Error)
		}
		if res.RowsAffected == 1 {
			if err := r.appendInput(c, run.ID, 0, body, author, src); err != nil {
				return agentrun.ID{}, false, err
			}
			return run.ID, true, nil
		}
		var active agentRunRow
		err := c.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
			Where("task_id = ? AND agent_id = ? AND "+activeRunStates, row.TaskID, row.AgentID).Take(&active).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue // 押さえる前に終わった。足し直す。
		}
		if err != nil {
			return agentrun.ID{}, false, fmt.Errorf("lock active agent run: %w", err)
		}
		id := agentrun.ID(active.ID)
		if err := r.appendNextInput(c, id, body, author, src); err != nil {
			return agentrun.ID{}, false, err
		}
		return id, false, nil
	}
	return agentrun.ID{}, false, fmt.Errorf("%w: active agent run kept changing", domain.ErrConflict)
}

// newAgentRunRow は新しい run の行(足すときに決まる列だけ)。
func newAgentRunRow(run agentrun.Run) agentRunRow {
	row := agentRunRow{
		ID: uuid.UUID(run.ID), WorkspaceID: uuid.UUID(run.WorkspaceID), ProjectID: uuid.UUID(run.ProjectID),
		TaskID: uuid.UUID(run.TaskID), AgentID: uuid.UUID(run.AgentID), RequesterID: uuid.UUID(run.Requester),
		Model: string(run.Model), Effort: string(run.Effort), Mode: string(run.Mode), State: string(run.State), EndReason: string(run.EndReason),
		InputTokens: run.Usage.Input, CacheWriteTokens: run.Usage.CacheWrite, CacheReadTokens: run.Usage.CacheRead, OutputTokens: run.Usage.Output,
		TokenLimit: run.TokenLimit.Int64(), StartedAt: toNullTime(run.StartedAt), EndedAt: toNullTime(run.EndedAt),
		InstallationID: run.InstallationID, SandboxLosses: run.SandboxLosses, Automated: run.Automated,
	}
	if run.InFlow() {
		flow := uuid.UUID(run.Flow)
		row.ReviewFlowID = &flow
	}
	return row
}

// onActiveRun は、終わっていない run が同じタスク・エージェントにあれば足さない ON CONFLICT(部分一意の索引が的)。
func onActiveRun() clause.OnConflict {
	return clause.OnConflict{
		Columns:     []clause.Column{{Name: "task_id"}, {Name: "agent_id"}},
		TargetWhere: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: activeRunStates}}},
		DoNothing:   true,
	}
}

// CreateRun は、同じタスク・同じエージェントの終わっていない run が無いときだけ run を足し、依頼を seq 0 で足して true を返す。
// あれば何もせず false。INSERT ... ON CONFLICT DO NOTHING なので、一意制約違反で呼び出し側のトランザクションを中断させない。
// 競り合う別のトランザクションが未確定なら、その結果が決まるまで待ってから、足すか足さないかが決まる。
func (r *AgentRunRepository) CreateRun(ctx context.Context, run agentrun.Run, body string, author user.ID, src agentrun.Source) (bool, error) {
	c := conn(ctx, r.DB)
	row := newAgentRunRow(run)
	res := c.Clauses(onActiveRun()).Create(&row)
	if res.Error != nil {
		return false, fmt.Errorf("create agent run: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	if err := r.appendInput(c, run.ID, 0, body, author, src); err != nil {
		return false, err
	}
	return true, nil
}

// HasActiveRun はタスク t でエージェント a の終わっていない run があるかを、押さえずに読む。
func (r *AgentRunRepository) HasActiveRun(ctx context.Context, t task.ID, a agent.ID) (bool, error) {
	var n int64
	err := conn(ctx, r.DB).Model(&agentRunRow{}).
		Where("task_id = ? AND agent_id = ? AND "+activeRunStates, uuid.UUID(t), uuid.UUID(a)).Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("count active agent runs: %w", err)
	}
	return n > 0, nil
}

// HasActiveRunForTask はタスク t で、エージェントを問わず終わっていない run があるかを、押さえずに読む。
func (r *AgentRunRepository) HasActiveRunForTask(ctx context.Context, t task.ID) (bool, error) {
	var n int64
	err := conn(ctx, r.DB).Model(&agentRunRow{}).Where("task_id = ? AND "+activeRunStates, uuid.UUID(t)).Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("count active agent runs of task: %w", err)
	}
	return n > 0, nil
}

// HasActiveAutomatedRun はワークスペース ws で、GitHub のリポジトリ githubRepo の PR に紐づいたタスクに、終わっていない
// 自動化の run か、自動化の run が始めた終わっていないレビューの流れ(CI やレビュー役を待つ間は run が無い)があるかを、
// 押さえずに読む。
func (r *AgentRunRepository) HasActiveAutomatedRun(ctx context.Context, ws workspace.ID, githubRepo int64) (bool, error) {
	const linked = `EXISTS (SELECT 1 FROM task_pull_requests l JOIN pull_requests p ON p.id = l.pull_request_id
		WHERE l.task_id = %[1]s.task_id AND p.workspace_id = %[1]s.workspace_id AND p.repository_id = ?)`
	var n int64
	err := conn(ctx, r.DB).Model(&agentRunRow{}).
		Where("agent_runs.workspace_id = ? AND agent_runs.automated AND "+activeRunStates, uuid.UUID(ws)).
		Where(fmt.Sprintf(linked, "agent_runs"), githubRepo).
		Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("count active automated agent runs: %w", err)
	}
	if n > 0 {
		return true, nil
	}
	err = conn(ctx, r.DB).Model(&agentReviewFlowRow{}).
		Joins("JOIN agent_runs t ON t.id = agent_review_flows.trigger_run_id").
		Where("agent_review_flows.workspace_id = ? AND agent_review_flows.phase <> ? AND t.automated", uuid.UUID(ws), endedFlowPhase).
		Where(fmt.Sprintf(linked, "agent_review_flows"), githubRepo).
		Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("count active automated review flows: %w", err)
	}
	return n > 0, nil
}

func (r *AgentRunRepository) appendInput(c *gorm.DB, id agentrun.ID, seq int, body string, author user.ID, src agentrun.Source) error {
	row := agentRunInputRow{RunID: uuid.UUID(id), Seq: seq, AuthorID: uuid.UUID(author), Source: string(src), Body: body}
	if err := c.Create(&row).Error; err != nil {
		return fmt.Errorf("create agent run input: %w", err)
	}
	return nil
}

// appendNextInput は run id の次の seq で依頼を足す。run の行を押さえた後に呼ぶ(seq が重ならない)。
func (r *AgentRunRepository) appendNextInput(c *gorm.DB, id agentrun.ID, body string, author user.ID, src agentrun.Source) error {
	var next int
	err := c.Model(&agentRunInputRow{}).Select("COALESCE(MAX(seq), -1) + 1").Where("run_id = ?", uuid.UUID(id)).Scan(&next).Error
	if err != nil {
		return fmt.Errorf("next agent run input seq: %w", err)
	}
	return r.appendInput(c, id, next, body, author, src)
}

// AppendInput は run id の依頼を次の seq で足す。トランザクションの中で、run の行(FOR UPDATE)を押さえた後に呼ぶ。
func (r *AgentRunRepository) AppendInput(ctx context.Context, id agentrun.ID, body string, author user.ID, src agentrun.Source) error {
	return r.appendNextInput(conn(ctx, r.DB), id, body, author, src)
}

// FindForUpdate は run の行を FOR UPDATE で読む。トランザクションの中で呼ぶ。
func (r *AgentRunRepository) FindForUpdate(ctx context.Context, id agentrun.ID) (agentrun.Run, error) {
	return r.find(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", uuid.UUID(id)))
}

func (r *AgentRunRepository) Find(ctx context.Context, id agentrun.ID) (agentrun.Run, error) {
	return r.find(conn(ctx, r.DB).Where("id = ?", uuid.UUID(id)))
}

// FindInScope は scope のワークスペースの run だけを読む。
func (r *AgentRunRepository) FindInScope(ctx context.Context, scope access.WorkspaceScope, id agentrun.ID) (agentrun.Run, error) {
	return r.find(conn(ctx, r.DB).Where("id = ? AND workspace_id = ?", uuid.UUID(id), scope.WorkspaceID()))
}

func (r *AgentRunRepository) find(q *gorm.DB) (agentrun.Run, error) {
	var row agentRunRow
	if err := q.Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return agentrun.Run{}, fmt.Errorf("%w: agent run", domain.ErrNotFound)
		}
		return agentrun.Run{}, fmt.Errorf("find agent run: %w", err)
	}
	return row.toDomain()
}

// Save は変わりうる列(状態・終わりの理由・使用量・始めた時刻・終えた時刻・インストール・サンドボックスの消えた回数・
// CI の待ち先・CI の失敗の回数・確認待ちの待ち先・返事を待った時間・レビューの流れ)だけを上書きする。流れのゼロ値は NULL。
func (r *AgentRunRepository) Save(ctx context.Context, run agentrun.Run) error {
	w, rw := run.CIWait, run.ReplyWait
	res := conn(ctx, r.DB).Model(&agentRunRow{}).Where("id = ?", uuid.UUID(run.ID)).Updates(map[string]any{
		"state": string(run.State), "end_reason": string(run.EndReason),
		"input_tokens": run.Usage.Input, "cache_write_tokens": run.Usage.CacheWrite,
		"cache_read_tokens": run.Usage.CacheRead, "output_tokens": run.Usage.Output,
		"started_at": toNullTime(run.StartedAt), "ended_at": toNullTime(run.EndedAt),
		"installation_id": run.InstallationID, "sandbox_losses": run.SandboxLosses,
		"ci_wait_step_seq": w.StepSeq, "ci_wait_tool_use_id": w.ToolUseID, "ci_wait_repository_id": w.RepositoryID,
		"ci_wait_full_name": w.FullName, "ci_wait_sha": w.SHA, "ci_wait_pull_request": w.PullRequest,
		"ci_wait_since": toNullTime(w.Since), "ci_failures": run.CIFailures, "last_ci": string(run.LastCI),
		"reply_wait_step_seq": rw.StepSeq, "reply_wait_tool_use_id": rw.ToolUseID,
		"reply_wait_comment_id": toNullCommentID(rw.CommentID), "reply_wait_since": toNullTime(rw.Since),
		"waited_ms": run.Waited.Milliseconds(), "review_flow_id": nullUUID(run.Flow),
	})
	if res.Error != nil {
		return fmt.Errorf("save agent run: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: agent run", domain.ErrNotFound)
	}
	return nil
}

// readyRunsSQL は進める run を選ぶ。ワークスペースごとに実行中を先、次に作成順で順位 rn を付け、rn がそのワークスペースの
// 同時実行数(設定の行が無ければ既定の値 @default)以内のものだけを、実行中を先 → rn → 作成順で並べる。滞留のある
// ワークスペースが枠を取り合っても、ほかのワークスペースの 1 件目が先に来る。待機の run は、同時実行数で残ったものに
// 同じ順で番号 slot を付け、Pod の枠 @max_pods からクラスタ全体の Pod を持ちうる run の数を引いた残りの数までだけを返す
// (同時実行数で拾えない run は枠の空きを取らない)。実行中の run は枠に関わらず返す。数えるのも拾うのも 1 つの文なので、
// 同じスナップショットで決まる(拾うのは agent のリーダーの 1 台だけ)。
const readyRunsSQL = `
WITH ranked AS (
	SELECT id, workspace_id, created_at, state = 'running' AS running,
		row_number() OVER (PARTITION BY workspace_id ORDER BY state = 'running' DESC, created_at, id) AS rn
	FROM agent_runs
	WHERE ` + readyRunStates + `
), allowed AS (
	SELECT ranked.id, ranked.running, ranked.rn, ranked.created_at,
		row_number() OVER (PARTITION BY ranked.running ORDER BY ranked.rn, ranked.created_at, ranked.id) AS slot
	FROM ranked
	LEFT JOIN agent_settings s ON s.workspace_id = ranked.workspace_id
	WHERE ranked.rn <= COALESCE(s.max_concurrent_runs, @default)
)
SELECT id
FROM allowed
WHERE running OR slot <= @max_pods - (SELECT count(*) FROM agent_runs WHERE ` + podRunStates + `)
ORDER BY running DESC, rn, created_at, id
LIMIT @limit`

// Ready は待機・実行中の run を、ワークスペースごとの同時実行数の内で、ワークスペースの間で公平に limit 件まで返す。待機の
// run は、作業場所の Pod の枠 maxPods(クラスタ全体)に空きがある分だけ返す。
func (r *AgentRunRepository) Ready(ctx context.Context, limit, maxPods int) ([]agentrun.ID, error) {
	var ids []uuid.UUID
	err := conn(ctx, r.DB).Raw(readyRunsSQL,
		sql.Named("default", agentrun.DefaultMaxConcurrentRuns().Int()), sql.Named("max_pods", maxPods),
		sql.Named("limit", limit)).Scan(&ids).Error
	if err != nil {
		return nil, fmt.Errorf("list ready agent runs: %w", err)
	}
	out := make([]agentrun.ID, 0, len(ids))
	for _, id := range ids {
		out = append(out, agentrun.ID(id))
	}
	return out, nil
}

// WaitingCI は CI 待ちの run を、待ち始めた順(同じなら ID 順)に返す。無ければ空のスライス。
func (r *AgentRunRepository) WaitingCI(ctx context.Context) ([]agentrun.Run, error) {
	var rows []agentRunRow
	err := conn(ctx, r.DB).Where("state = ?", string(agentrun.StateWaitingCI)).Order("ci_wait_since, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list agent runs waiting for CI: %w", err)
	}
	out := make([]agentrun.Run, 0, len(rows))
	for _, row := range rows {
		run, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}

// Steps は run の手を seq 順に返す。要約の入った compaction の手(compacted)があれば、最後のその手から後だけを返す。
func (r *AgentRunRepository) Steps(ctx context.Context, id agentrun.ID) ([]agentrun.Step, error) {
	var rows []agentRunStepRow
	// 要約の入った compaction の手があれば、最後のその手から後だけを読む(プロバイダはそれより前を使わない。履歴を
	// 全部読むと、長い run で agent のメモリが際限なく増える)。
	from := conn(ctx, r.DB).Model(&agentRunStepRow{}).Select("COALESCE(MAX(seq), 0)").Where("run_id = ? AND compacted", uuid.UUID(id))
	if err := conn(ctx, r.DB).Where("run_id = ? AND seq >= (?)", uuid.UUID(id), from).Order("seq").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list agent run steps: %w", err)
	}
	out := make([]agentrun.Step, 0, len(rows))
	for _, row := range rows {
		kind, err := agentrun.ParseStepKind(row.Kind)
		if err != nil {
			return nil, fmt.Errorf("corrupt agent run step %s/%d: %v", row.RunID, row.Seq, err)
		}
		out = append(out, agentrun.Step{
			RunID: agentrun.ID(row.RunID), Seq: row.Seq, Kind: kind, Content: row.Content,
			Usage: agentrun.Usage{
				Input: row.InputTokens, CacheWrite: row.CacheWriteTokens, CacheRead: row.CacheReadTokens, Output: row.OutputTokens,
			},
			Context: agentrun.Usage{
				Input: row.ContextInputTokens, CacheWrite: row.ContextCacheWriteTokens, CacheRead: row.ContextCacheReadTokens, Output: row.ContextOutputTokens,
			},
			Compacted: row.Compacted,
		})
	}
	return out, nil
}

// AppendStep は ON CONFLICT DO NOTHING で同じ seq の重複を判定する(トランザクションを中断させないため)。
func (r *AgentRunRepository) AppendStep(ctx context.Context, s agentrun.Step) error {
	row := agentRunStepRow{
		RunID: uuid.UUID(s.RunID), Seq: s.Seq, Kind: string(s.Kind), Content: s.Content,
		InputTokens: s.Usage.Input, CacheWriteTokens: s.Usage.CacheWrite, CacheReadTokens: s.Usage.CacheRead, OutputTokens: s.Usage.Output,
		ContextInputTokens: s.Context.Input, ContextCacheWriteTokens: s.Context.CacheWrite,
		ContextCacheReadTokens: s.Context.CacheRead, ContextOutputTokens: s.Context.Output, Compacted: s.Compacted,
	}
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return fmt.Errorf("append agent run step: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: agent run step already exists", domain.ErrConflict)
	}
	return nil
}

// ToolResults は手 stepSeq のツールの結果を保存した順に返す。
func (r *AgentRunRepository) ToolResults(ctx context.Context, id agentrun.ID, stepSeq int) ([]agentrun.ToolResult, error) {
	var rows []agentRunToolResultRow
	err := conn(ctx, r.DB).Where("run_id = ? AND step_seq = ?", uuid.UUID(id), stepSeq).Order("created_at, tool_use_id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list agent run tool results: %w", err)
	}
	out := make([]agentrun.ToolResult, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.toDomain())
	}
	return out, nil
}

// SaveToolResult は ON CONFLICT DO NOTHING で重複を判定する(トランザクションを中断させないため)。
func (r *AgentRunRepository) SaveToolResult(ctx context.Context, x agentrun.ToolResult) error {
	row := agentRunToolResultRow{
		RunID: uuid.UUID(x.RunID), StepSeq: x.StepSeq, ToolUseID: x.ToolUseID, Tool: x.Tool,
		IsError: x.IsError, Content: x.Content, Summary: x.Summary,
	}
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return fmt.Errorf("save agent run tool result: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: agent run tool result already exists", domain.ErrConflict)
	}
	return nil
}

// PendingInputs はまだ手に入れていない依頼を seq 順に返す。
func (r *AgentRunRepository) PendingInputs(ctx context.Context, id agentrun.ID) ([]agentrun.Input, error) {
	var rows []agentRunInputRow
	err := conn(ctx, r.DB).Where("run_id = ? AND consumed_step IS NULL", uuid.UUID(id)).Order("seq").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list pending agent run inputs: %w", err)
	}
	out := make([]agentrun.Input, 0, len(rows))
	for _, row := range rows {
		in, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}

// ConsumeInputs は seq が upTo 以下のまだ入れていない依頼に、入れた手の seq を記録する。
func (r *AgentRunRepository) ConsumeInputs(ctx context.Context, id agentrun.ID, upTo int, stepSeq int) error {
	err := conn(ctx, r.DB).Model(&agentRunInputRow{}).
		Where("run_id = ? AND seq <= ? AND consumed_step IS NULL", uuid.UUID(id), upTo).
		Update("consumed_step", stepSeq).Error
	if err != nil {
		return fmt.Errorf("consume agent run inputs: %w", err)
	}
	return nil
}

// CancelActiveForAgent は実行中の run を ID 順に FOR UPDATE で押さえ、agent_deleted で終えて保存する。
func (r *AgentRunRepository) CancelActiveForAgent(ctx context.Context, ws workspace.ID, a agent.ID, now time.Time) ([]agentrun.Run, error) {
	var rows []agentRunRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("workspace_id = ? AND agent_id = ? AND "+activeRunStates, uuid.UUID(ws), uuid.UUID(a)).
		Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("lock active agent runs: %w", err)
	}
	out := make([]agentrun.Run, 0, len(rows))
	for _, row := range rows {
		run, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		if run, err = run.End(agentrun.ReasonAgentDeleted, now); err != nil {
			return nil, err
		}
		if err := r.Save(ctx, run); err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}

// ListForTask は ps のワークスペースのタスク t の run を新しい順に返す。ツールの結果は content の列を読まない。run ごとの
// 始まりと書いたレビューの指摘の数も、run の数によらず 1 回ずつの問い合わせで読む。
func (r *AgentRunRepository) ListForTask(ctx context.Context, ps access.ProjectScope, t task.ID) ([]appagentrun.RunRecord, error) {
	c := conn(ctx, r.DB)
	var rows []agentRunRow
	err := c.Where("workspace_id = ? AND task_id = ?", ps.Workspace().WorkspaceID(), uuid.UUID(t)).
		Order("created_at DESC, id DESC").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list agent runs: %w", err)
	}
	out := make([]appagentrun.RunRecord, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	var results []agentRunToolResultRow
	err = c.Select("run_id", "step_seq", "tool_use_id", "tool", "is_error", "summary", "created_at").
		Where("run_id IN ?", ids).Order("step_seq, created_at, tool_use_id").Find(&results).Error
	if err != nil {
		return nil, fmt.Errorf("list agent run tool summaries: %w", err)
	}
	var questionRows []agentRunQuestionRow
	if err = c.Where("run_id IN ?", ids).Order("created_at, comment_id").Find(&questionRows).Error; err != nil {
		return nil, fmt.Errorf("list agent run questions: %w", err)
	}
	questions := make(map[uuid.UUID][]agentrun.Question, len(rows))
	for _, x := range questionRows {
		q, err := x.toDomain()
		if err != nil {
			return nil, err
		}
		questions[x.RunID] = append(questions[x.RunID], q)
	}
	// run の始まりは最初の依頼(seq 0)の出どころ、レビューの指摘の数は書いたレビューの合計。どちらも run の ID の集合で 1 回ずつ引く。
	var inputRows []agentRunInputRow
	if err = c.Select("run_id", "source").Where("run_id IN ? AND seq = 0", ids).Find(&inputRows).Error; err != nil {
		return nil, fmt.Errorf("list agent run first inputs: %w", err)
	}
	origins := make(map[uuid.UUID]agentrun.Origin, len(inputRows))
	for _, x := range inputRows {
		src, err := agentrun.ParseSource(x.Source)
		if err != nil {
			return nil, fmt.Errorf("corrupt agent run input %s/0: %v", x.RunID, err)
		}
		origins[x.RunID] = src.Origin()
	}
	var reviewRows []agentRunReviewRow
	if err = c.Where("run_id IN ?", ids).Find(&reviewRows).Error; err != nil {
		return nil, fmt.Errorf("list agent run reviews: %w", err)
	}
	reviews, err := runReviewsOf(reviewRows)
	if err != nil {
		return nil, err
	}
	type counts struct{ must, optional int }
	reviewed := make(map[agentrun.ID]counts, len(reviews))
	for _, rv := range reviews {
		m, o := rv.Counts()
		n := reviewed[rv.RunID]
		reviewed[rv.RunID] = counts{n.must + m, n.optional + o}
	}
	steps := make(map[uuid.UUID][]appagentrun.StepRecord, len(rows))
	for _, x := range results {
		steps[x.RunID] = append(steps[x.RunID], appagentrun.StepRecord{ToolResult: x.toDomain(), At: x.CreatedAt.UTC()})
	}
	for _, row := range rows {
		run, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		rec := appagentrun.RunRecord{
			Run: run, CreatedAt: row.CreatedAt.UTC(), Origin: origins[row.ID], Steps: steps[row.ID], Questions: questions[row.ID],
		}
		if n, ok := reviewed[run.ID]; ok {
			rec.Reviewed, rec.MustFix, rec.Optional = true, n.must, n.optional
		}
		out = append(out, rec)
	}
	return out, nil
}

// Settings はワークスペースのエージェントの設定を返す。行が無ければ既定の値。
func (r *AgentRunRepository) Settings(ctx context.Context, ws workspace.ID) (agentrun.Settings, error) {
	var row agentSettingsRow
	err := conn(ctx, r.DB).Where("workspace_id = ?", uuid.UUID(ws)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return agentrun.DefaultSettings(), nil
	}
	if err != nil {
		return agentrun.Settings{}, fmt.Errorf("find agent settings: %w", err)
	}
	limit, err := agentrun.NewTokenLimit(row.RunTokenLimit)
	if err != nil {
		return agentrun.Settings{}, fmt.Errorf("corrupt agent settings %s: %v", row.WorkspaceID, err)
	}
	concurrent, err := agentrun.NewMaxConcurrentRuns(row.MaxConcurrentRuns)
	if err != nil {
		return agentrun.Settings{}, fmt.Errorf("corrupt agent settings %s: %v", row.WorkspaceID, err)
	}
	budget, err := agentrun.NewMonthlyTokenBudget(row.MonthlyTokenBudget)
	if err != nil {
		return agentrun.Settings{}, fmt.Errorf("corrupt agent settings %s: %v", row.WorkspaceID, err)
	}
	lines, err := agentrun.NewMaxReviewLines(row.MaxReviewLines)
	if err != nil {
		return agentrun.Settings{}, fmt.Errorf("corrupt agent settings %s: %v", row.WorkspaceID, err)
	}
	var reviewer agent.ID
	if row.ReviewerAgentID != nil {
		reviewer = agent.ID(*row.ReviewerAgentID)
	}
	return agentrun.Settings{
		RunTokenLimit: limit, MaxConcurrentRuns: concurrent, MonthlyTokenBudget: budget, Reviewer: reviewer, MaxReviewLines: lines,
	}, nil
}

// SaveSettings は scope のワークスペースの設定の行を足すか、トークンの上限・同時実行数・月の予算を上書きする。レビュー役と
// 行数の上限は変えない(行を足すときは既定)。
func (r *AgentRunRepository) SaveSettings(ctx context.Context, scope access.WorkspaceScope, s agentrun.Settings) error {
	row := agentSettingsRow{
		WorkspaceID: scope.WorkspaceID(), RunTokenLimit: s.RunTokenLimit.Int64(),
		MaxConcurrentRuns: s.MaxConcurrentRuns.Int(), MonthlyTokenBudget: s.MonthlyTokenBudget.Int64(),
	}
	err := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "workspace_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"run_token_limit", "max_concurrent_runs", "monthly_token_budget"}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("save agent settings: %w", err)
	}
	return nil
}

// SaveReviewSettings は scope のワークスペースのレビュー役と行数の上限だけを上書きする。行が無ければ、ほかの値は既定で足す。
// reviewer のゼロ値はレビュー役なし(NULL)。
func (r *AgentRunRepository) SaveReviewSettings(ctx context.Context, scope access.WorkspaceScope, reviewer agent.ID, lines agentrun.MaxReviewLines) error {
	d := agentrun.DefaultSettings()
	row := agentSettingsRow{
		WorkspaceID: scope.WorkspaceID(), RunTokenLimit: d.RunTokenLimit.Int64(),
		MaxConcurrentRuns: d.MaxConcurrentRuns.Int(), MonthlyTokenBudget: d.MonthlyTokenBudget.Int64(),
		MaxReviewLines: lines.Int(),
	}
	if reviewer != (agent.ID{}) {
		id := uuid.UUID(reviewer)
		row.ReviewerAgentID = &id
	}
	err := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "workspace_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"reviewer_agent_id", "max_review_lines"}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("save agent review settings: %w", err)
	}
	return nil
}

// ClearReviewer はワークスペース ws のレビュー役が a のときだけ「なし」にする。行が無い・別のエージェントなら何もしない。
func (r *AgentRunRepository) ClearReviewer(ctx context.Context, ws workspace.ID, a agent.ID) error {
	err := conn(ctx, r.DB).Model(&agentSettingsRow{}).
		Where("workspace_id = ? AND reviewer_agent_id = ?", uuid.UUID(ws), uuid.UUID(a)).
		Update("reviewer_agent_id", nil).Error
	if err != nil {
		return fmt.Errorf("clear agent reviewer: %w", err)
	}
	return nil
}

// MonthlyUsage はワークスペースの月 month(UTC の月初)のトークンの使用量(重み付き)を返す。無ければ 0。
func (r *AgentRunRepository) MonthlyUsage(ctx context.Context, ws workspace.ID, month time.Time) (int64, error) {
	var used []int64
	err := conn(ctx, r.DB).Model(&agentTokenUsageRow{}).
		Where("workspace_id = ? AND month = ?", uuid.UUID(ws), month.Format(time.DateOnly)).Pluck("weighted", &used).Error
	if err != nil {
		return 0, fmt.Errorf("find agent token usage: %w", err)
	}
	if len(used) == 0 {
		return 0, nil
	}
	return used[0], nil
}

// AddMonthlyUsage はワークスペースの月 month(UTC の月初)の使用量に u の重み付きの値を足す。同時に足しても失わない
// よう、1 つの文(INSERT ... ON CONFLICT DO UPDATE)で足し込む。
func (r *AgentRunRepository) AddMonthlyUsage(ctx context.Context, ws workspace.ID, month time.Time, u agentrun.Usage) error {
	err := conn(ctx, r.DB).Exec(`
INSERT INTO agent_token_usage (workspace_id, month, weighted) VALUES (?, ?, ?)
ON CONFLICT (workspace_id, month) DO UPDATE SET weighted = agent_token_usage.weighted + EXCLUDED.weighted`,
		uuid.UUID(ws), month.Format(time.DateOnly), u.Weighted()).Error
	if err != nil {
		return fmt.Errorf("add agent token usage: %w", err)
	}
	return nil
}

// claimPushSQL は push の権利の行を足す。あれば、持っている run が同じか終わっている(run の行が無いのも含む)ときだけ
// 奪う。ON CONFLICT DO UPDATE は権利の行を押さえてから WHERE を今の値で確かめるので、同時に奪おうとしても片方だけが
// 書き、もう片方は 0 行になる。一意制約違反を起こさない形なので、呼び出し側のトランザクションを中断させない。
// 持っている run の行はロックせずに読む(終わった run は実行中に戻らないので、読んだ後に変わっても奪いすぎない)。
const claimPushSQL = `
INSERT INTO agent_push_claims (task_id, run_id) VALUES (@task, @run)
ON CONFLICT (task_id) DO UPDATE SET run_id = EXCLUDED.run_id
WHERE agent_push_claims.run_id = EXCLUDED.run_id
	OR NOT EXISTS (SELECT 1 FROM agent_runs WHERE id = agent_push_claims.run_id AND ` + activeRunStates + `)`

// ClaimPush はタスク taskID で push する権利を run id に取る。別の実行中の run が持っていれば ErrConflict。
// トランザクションの中で呼ぶ。押さえるのは権利の行だけ(run の行の後に取る。タスクと、持っている run の行は押さえない)。
func (r *AgentRunRepository) ClaimPush(ctx context.Context, taskID task.ID, id agentrun.ID) error {
	res := conn(ctx, r.DB).Exec(claimPushSQL, sql.Named("task", uuid.UUID(taskID)), sql.Named("run", uuid.UUID(id)))
	if res.Error != nil {
		return fmt.Errorf("claim agent push: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: another agent run is pushing for this task", domain.ErrConflict)
	}
	return nil
}

// Branches は run が push したブランチをリポジトリの ID 順に返す。無ければ空のスライス。
func (r *AgentRunRepository) Branches(ctx context.Context, id agentrun.ID) ([]agentrun.Branch, error) {
	var rows []agentRunBranchRow
	if err := conn(ctx, r.DB).Where("run_id = ?", uuid.UUID(id)).Order("repository_id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list agent run branches: %w", err)
	}
	return branchesOf(rows), nil
}

// SaveQuestion は質問を足す。workspace_id は run の行から埋める。run が無ければ ErrNotFound、同じコメントの質問が
// あれば ErrConflict(どちらもトランザクションは中断しない)。
func (r *AgentRunRepository) SaveQuestion(ctx context.Context, q agentrun.Question) error {
	run, err := r.Find(ctx, q.RunID)
	if err != nil {
		return err
	}
	options, err := json.Marshal(append([]string{}, q.Options...))
	if err != nil {
		return fmt.Errorf("encode agent run question options: %w", err)
	}
	row := agentRunQuestionRow{
		CommentID: uuid.UUID(q.CommentID), RunID: uuid.UUID(q.RunID), AgentID: uuid.UUID(q.AgentID),
		WorkspaceID: uuid.UUID(run.WorkspaceID), Options: options,
	}
	if q.IsProposal() {
		subtasks := make([]proposedSubtaskJSON, 0, len(q.Subtasks))
		for _, st := range q.Subtasks {
			subtasks = append(subtasks, proposedSubtaskJSON{Title: st.Title.String(), Body: st.Body.String(), After: append([]int{}, st.After...)})
		}
		if row.Subtasks, err = json.Marshal(subtasks); err != nil {
			return fmt.Errorf("encode agent run question subtasks: %w", err)
		}
	}
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return fmt.Errorf("save agent run question: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: agent run question already exists", domain.ErrConflict)
	}
	return nil
}

// ApproveQuestion はコメント id の質問に、承認した人 by とできた子タスク tasks(番号順)を記録する。質問が無ければ ErrNotFound。
func (r *AgentRunRepository) ApproveQuestion(ctx context.Context, id comment.ID, by user.ID, tasks []task.ID) error {
	ids := make([]uuid.UUID, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, uuid.UUID(t))
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return fmt.Errorf("encode agent run question approved tasks: %w", err)
	}
	res := conn(ctx, r.DB).Model(&agentRunQuestionRow{}).Where("comment_id = ?", uuid.UUID(id)).
		Updates(map[string]any{"approved_by": uuid.UUID(by), "approved_task_ids": encoded})
	if res.Error != nil {
		return fmt.Errorf("approve agent run question: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: agent run question", domain.ErrNotFound)
	}
	return nil
}

// QuestionByComment はワークスペース ws のコメント id の質問を返す。無ければ ErrNotFound。
func (r *AgentRunRepository) QuestionByComment(ctx context.Context, ws workspace.ID, id comment.ID) (agentrun.Question, error) {
	var row agentRunQuestionRow
	err := conn(ctx, r.DB).Where("workspace_id = ? AND comment_id = ?", uuid.UUID(ws), uuid.UUID(id)).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return agentrun.Question{}, fmt.Errorf("%w: agent run question", domain.ErrNotFound)
	}
	if err != nil {
		return agentrun.Question{}, fmt.Errorf("find agent run question: %w", err)
	}
	return row.toDomain()
}

// LockWaitingReply はタスク taskID の確認待ちの run を、エージェントの ID 順に FOR UPDATE で押さえて返す。
// トランザクションの中で呼ぶ。無ければ空のスライス。
func (r *AgentRunRepository) LockWaitingReply(ctx context.Context, taskID task.ID) ([]agentrun.Run, error) {
	var rows []agentRunRow
	err := conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("task_id = ? AND state = ?", uuid.UUID(taskID), string(agentrun.StateWaitingReply)).
		Order("agent_id, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("lock agent runs waiting for a reply: %w", err)
	}
	out := make([]agentrun.Run, 0, len(rows))
	for _, row := range rows {
		run, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}

// ReleasePush はタスク taskID の push の権利を、run id が持っていれば手放す。別の run が持っていれば何もしない。
func (r *AgentRunRepository) ReleasePush(ctx context.Context, taskID task.ID, id agentrun.ID) error {
	err := conn(ctx, r.DB).Where("task_id = ? AND run_id = ?", uuid.UUID(taskID), uuid.UUID(id)).Delete(&agentPushClaimRow{}).Error
	if err != nil {
		return fmt.Errorf("release agent push: %w", err)
	}
	return nil
}

// SaveBranch は run とリポジトリのブランチの行を足すか、名前・PR の番号・分かっている先頭・先頭の変わった回数・push した印を
// 上書きする。
func (r *AgentRunRepository) SaveBranch(ctx context.Context, b agentrun.Branch) error {
	row := agentRunBranchRow{
		RunID: uuid.UUID(b.RunID), RepositoryID: b.RepositoryID, FullName: b.FullName, Name: b.Name,
		PullRequest: b.PullRequest, ExpectedHead: b.ExpectedHead, HeadMoves: b.HeadMoves, PushedByRun: b.PushedByRun,
	}
	err := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "run_id"}, {Name: "repository_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"full_name", "name", "pull_request", "expected_head", "head_moves", "pushed_by_run"}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("save agent run branch: %w", err)
	}
	return nil
}
