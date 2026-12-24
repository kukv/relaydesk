package appagentrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

const toolWaitForCI = "wait_for_ci"

// CIWaitRequest は wait_for_ci が CI を待つと決めたこと。Tools.Run がエラーとして返し、Executor が run を CI 待ちにする
// (道具の結果は、CI の結果が出たときに WatchCI が保存する)。待つリポジトリ・SHA・PR は DB と GitHub から決めたもの。
type CIWaitRequest struct {
	RepositoryID  int64
	FullName, SHA string
	PullRequest   int
}

func (r *CIWaitRequest) Error() string {
	return fmt.Sprintf("agent run: wait for CI of %s at %s", r.FullName, r.SHA)
}

type waitForCIInput struct {
	Repository *string `json:"repository"`
}

// waitForCI は run がリポジトリ repository に記録したブランチ(push したブランチか checkout した PR のブランチ)の、
// GitHub の今の先頭を待つ SHA にし、そのブランチに開いている PR があることを確かめて *CIWaitRequest を返す。モデルの入力は
// 記録を選ぶのにだけ使い、SHA はモデルの入力からも作業場所からも取らない。GitHub は run を読み直したインストールで呼ぶ
// (r は手の初めに読んだものなので、同じ応答の clone・checkout が決めたインストールを持たない)。待たないとき(入力の誤り・
// 読み直した run が CI の直し直しの上限を超えた・インストールや記録や PR が無い・GitHub の失敗)はそのエラーを返す。
func (t *Tools) waitForCI(ctx context.Context, r agentrun.Run, input json.RawMessage) error {
	var in waitForCIInput
	if err := decodeInput(input, &in); err != nil {
		return err
	}
	if in.Repository == nil {
		return toolInputError{msg: "repository が要ります"}
	}
	cur, err := t.runs.Find(ctx, r.ID)
	if err != nil {
		return err
	}
	if cur.CIRetriesExhausted() {
		return toolInputError{msg: fmt.Sprintf("CI の直し直しの上限(%d 回)に達したので、これ以上 CI を待ちません。直せなかった理由を最後の応答に書いて終えてください。", agentrun.MaxCIRetries)}
	}
	if cur.InstallationID == 0 {
		return toolInputError{msg: "先に clone_repository でリポジトリを取るか、checkout_pull_request で PR を取ってください"}
	}
	want := strings.TrimSpace(cleanText(*in.Repository))
	branches, err := t.runs.Branches(ctx, r.ID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(branches, func(b agentrun.Branch) bool { return strings.EqualFold(b.FullName, want) })
	if i < 0 {
		return toolInputError{msg: "先に push_branch で push するか、checkout_pull_request で PR を取ってから呼んでください"}
	}
	b := branches[i]
	api, err := t.github.APIForWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return err
	}
	head, err := api.Branch(ctx, cur.InstallationID, b.FullName, b.Name)
	if errors.Is(err, domain.ErrNotFound) {
		return toolInputError{msg: fmt.Sprintf("%s にブランチ %s がありません。先に push_branch で push してください", b.FullName, b.Name)}
	}
	if err != nil {
		return err
	}
	number, _, err := api.OpenPullRequestForHead(ctx, cur.InstallationID, b.FullName, b.Name)
	if errors.Is(err, domain.ErrNotFound) {
		return toolInputError{msg: fmt.Sprintf("ブランチ %s に開いている PR がありません。先に create_pull_request で PR を出してください", b.Name)}
	}
	if err != nil {
		return err
	}
	return &CIWaitRequest{RepositoryID: b.RepositoryID, FullName: b.FullName, SHA: head.HeadSHA, PullRequest: number}
}

// WatchCI は CI 待ちの run を待ち始めた順に 1 つずつ見回る。agent の run のリーダーが 30 秒ごとに呼ぶ。タスクが別の
// プロジェクトへ移された run は、GitHub を読まずに task_moved で、始めてから時間の上限を過ぎた run は time_limit で終える。
// そのほかは GitHub で待つ SHA の CI を読み、結果が決まれば(CIWait.Decide)wait_for_ci の結果を保存して実行中に戻す。
// GitHub を読めない(GitHub が無い・App を引けない・CI を読めない)ときは、
// 原因をログに残して実行中として決める(30 分で、読めなかったことを伝えて再開する)。1 つの run の失敗はログだけにして
// 次の run へ進み、panic したらその run を internal_error で終える。
func (e *Executor) WatchCI(ctx context.Context) {
	runs, err := e.repo.WaitingCI(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("agent run: list runs waiting for CI failed", "error", err.Error())
		}
		return
	}
	for _, r := range runs {
		if ctx.Err() != nil {
			return
		}
		if err := e.watchCI(ctx, r); err != nil && ctx.Err() == nil {
			slog.Error("agent run: CI watch failed", "run", r.ID.String(), "error", err.Error())
		}
	}
}

// watchCI は CI 待ちの run r を 1 回見回る。panic したら、Run と同じくログに残して run を internal_error で終える。
func (e *Executor) watchCI(ctx context.Context, r agentrun.Run) (err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("agent run panicked", "run", r.ID.String(), "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			err = e.Abandon(ctx, r.ID)
		}
	}()
	moved, err := e.taskMoved(ctx, r)
	if err != nil {
		return err
	}
	if moved {
		if err := e.end(ctx, r, agentrun.ReasonTaskMoved, endInfo{midRun: true}); err != nil && !errors.Is(err, errHalt) {
			return err
		}
		return nil
	}
	now := e.now()
	if r.Overdue(now) {
		if err := e.end(ctx, r, agentrun.ReasonTimeLimit, endInfo{}); err != nil && !errors.Is(err, errHalt) {
			return err
		}
		return nil
	}
	ci, readErr := e.readCI(ctx, r)
	if readErr != nil {
		if ctx.Err() != nil {
			return nil
		}
		slog.Warn("agent run: CI read failed", "run", r.ID.String(), "error", readErr.Error())
		ci = github.CIPending
	}
	outcome, done := r.CIWait.Decide(ci, now)
	if !done {
		return nil
	}
	return e.resumeCI(ctx, r.ID, r.CIWait, outcome, readErr != nil)
}

// readCI は run r が待つ SHA の CI を GitHub で読む。GitHub 連携が無ければエラー。
func (e *Executor) readCI(ctx context.Context, r agentrun.Run) (github.CIState, error) {
	if e.github == nil {
		return "", errors.New("github integration is disabled")
	}
	api, err := e.github.APIForWorkspace(ctx, r.WorkspaceID)
	if err != nil {
		return "", err
	}
	w := r.CIWait
	checks, err := api.Checks(ctx, r.InstallationID, github.Repository{ID: github.RepositoryID(w.RepositoryID), FullName: w.FullName}, w.SHA)
	if err != nil {
		return "", err
	}
	return github.AggregateCI(checks), nil
}

// resumeCI は run id の CI 待ち w を結果 outcome で終える。1 つのトランザクションで run の行を FOR UPDATE で押さえ、まだ同じ
// 待ち(手と tool_use_id)なら実行中に戻して wait_for_ci の結果を保存する。CI 待ちでない(中止された・別の台が再開した)か
// 別の待ちに変わっていれば何もしない(読んだ結果は今の待ちのものではない)。unreadable はこの回も GitHub から CI を読めなかったこと。
func (e *Executor) resumeCI(ctx context.Context, id agentrun.ID, w agentrun.CIWait, outcome agentrun.CIOutcome, unreadable bool) error {
	return e.tx.InTx(ctx, func(ctx context.Context) error {
		cur, err := e.repo.FindForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if !cur.State.IsWaitingCI() || cur.CIWait.StepSeq != w.StepSeq || cur.CIWait.ToolUseID != w.ToolUseID {
			return nil
		}
		wait := cur.CIWait
		if cur, err = cur.ResumeFromCI(outcome); err != nil {
			return err
		}
		if err := e.repo.Save(ctx, cur); err != nil {
			return err
		}
		content, summary := ciResultText(cur, wait, outcome, unreadable)
		res := agentrun.ToolResult{
			RunID: id, StepSeq: wait.StepSeq, ToolUseID: wait.ToolUseID, Tool: toolWaitForCI,
			Content: cleanText(content), Summary: cleanText(summary),
		}
		// 同じ結果が保存済みなら、それを使って続ける。
		if err := e.repo.SaveToolResult(ctx, res); err != nil && !errors.Is(err, domain.ErrConflict) {
			return err
		}
		return e.changed(ctx, cur)
	})
}

// ciResultText は CI 待ち w が outcome で終わったときの wait_for_ci の結果の文と要約。r は再開した後の run(失敗の回数を
// 足した後)。
func ciResultText(r agentrun.Run, w agentrun.CIWait, outcome agentrun.CIOutcome, unreadable bool) (content, summary string) {
	sha := truncate(w.SHA, 7)
	switch {
	case outcome.IsPassed():
		return fmt.Sprintf("%s の %s の CI が通りました。", w.FullName, sha), "CI が通った"
	case outcome.IsFailed() && r.CIRetriesExhausted():
		return fmt.Sprintf("%s の %s の CI が失敗しました。直し直しの上限(%d 回)に達したので、これ以上 push できません。直せなかった理由を最後の応答に書いて終えてください。",
			w.FullName, sha, agentrun.MaxCIRetries), "CI が失敗した(上限)"
	case outcome.IsFailed():
		return fmt.Sprintf("%s の %s の CI が失敗しました。read_pull_request で失敗したチェックを確かめ、GitHub Actions のジョブなら read_job_log でログを読んで直してください。直し直しはあと %d 回です。",
			w.FullName, sha, r.CIRetriesLeft()), "CI が失敗した"
	case outcome.IsNotFound():
		return fmt.Sprintf("%s の %s には、5 分待っても CI が見つかりませんでした。CI が無いことを最後の応答に書いて終えてください。", w.FullName, sha),
			"CI が見つからなかった"
	case unreadable:
		return fmt.Sprintf("%s の %s の CI の結果を、30 分の間 GitHub から読めませんでした。relaydesk の運用者に relaydesk の agent プロセスのログを確かめるよう頼むことを、最後の応答に書いて終えてください。",
			w.FullName, sha), "CI の結果を読めなかった"
	default:
		return fmt.Sprintf("%s の %s の CI が 30 分で終わりませんでした。終わっていないことを最後の応答に書いて終えてください。", w.FullName, sha),
			"CI が 30 分で終わらなかった"
	}
}
