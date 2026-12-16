package appagentrun

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	apptask "github.com/kukv/relaydesk/server/internal/app/task"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// errNotAwaitingProposal は、run が承認しようとした提案の返事を待っていないこと(返信・承認・中止の後や、提案でない質問)。
var errNotAwaitingProposal = fmt.Errorf("%w: agent run is not waiting for this proposal", domain.ErrConflict)

// ApproveProposal は run id が返事を待っている提案 proposal を承認する。1 つのトランザクションで、提案の子タスクを作り、
// 終わりのコメントを書いて、run を完了にする。run のタスクを書ける人だけができ、依頼者の権限・トークンの上限・月の予算は見ない。
// run が別のワークスペースのもの・タスクが無い・見られないプロジェクトのタスクは ErrNotFound、その提案を待っていない・
// 今は子タスクを作れない(createProposed)ときは ErrConflict。ロック順は、ワークスペース(FOR SHARE)→ 既定のステータス
// (FOR SHARE)→ プロジェクト(FOR UPDATE。連番)→ タスク(FOR UPDATE)→ run(FOR UPDATE)。タスクを先に押さえると連番を取る
// 操作と待ち合うので、Cancel と違って子タスクを作る前に FindShared を呼ばない。
func (s *Service) ApproveProposal(ctx context.Context, actor user.ID, ws workspace.ID, id agentrun.ID, proposal comment.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		r, err := s.repo.FindInScope(ctx, scope, id)
		if err != nil {
			return err
		}
		pid, err := s.tasks.Locate(ctx, scope, r.TaskID)
		if err != nil {
			return err
		}
		ps, err := s.projects.LockedProjectScope(ctx, actor, ws, pid)
		if err != nil {
			return err
		}
		if err := ps.Require(access.PermTaskWrite); err != nil {
			return err
		}
		// 明らかに古い承認を、子タスクを作る前に断る。同時の承認・返信・中止は、run を押さえた後の確かめ直しで断る。
		q, err := s.repo.QuestionByComment(ctx, ws, proposal)
		if errors.Is(err, domain.ErrNotFound) {
			return errNotAwaitingProposal
		}
		if err != nil {
			return err
		}
		if q.RunID != r.ID || !q.IsProposal() || !r.AwaitsReplyTo(proposal) {
			return errNotAwaitingProposal
		}
		created, err := s.createProposed(ctx, r, actor, q.Subtasks)
		if err != nil {
			return err
		}
		// ロックを待つ間に承認する人が権限を失ったか、タスクが移されたかもしれないので、できた先のプロジェクトで確かめ直す。
		pid = created[0].Task.ProjectID
		if ps, err = s.projects.ProjectScope(ctx, actor, ws, pid); err != nil {
			return err
		}
		if err := ps.Require(access.PermTaskWrite); err != nil {
			return err
		}
		body, err := approvedBody(r.Requester, created)
		if err != nil {
			return err
		}
		if _, err := s.comments.PostAsAgent(ctx, r, r.TaskID, body); err != nil {
			return err
		}
		if r, err = s.repo.FindForUpdate(ctx, id); err != nil {
			return err
		}
		if !r.AwaitsReplyTo(proposal) {
			return errNotAwaitingProposal
		}
		if r, err = r.End(agentrun.ReasonCompleted, s.now()); err != nil {
			return err
		}
		if err := s.repo.Save(ctx, r); err != nil {
			return err
		}
		ids := make([]task.ID, 0, len(created))
		for _, v := range created {
			ids = append(ids, v.Task.ID)
		}
		if err := s.repo.ApproveQuestion(ctx, proposal, actor, ids); err != nil {
			return err
		}
		s.events.Publish(ctx, app.AgentRunChanged{WorkspaceID: r.WorkspaceID, ProjectID: pid, TaskID: r.TaskID, RunID: r.ID})
		return nil
	})
}

// createProposed は提案の子タスク subs を、run r のエージェントとして approver の代わりに作る。エージェントがタスクを
// 見られない・書けない、タスクが子タスクになったときは、承認する人の権限や入力の誤りではなく、提案した後にタスクの
// 状態が変わったことなので、ErrConflict にして返す。
func (s *Service) createProposed(ctx context.Context, r agentrun.Run, approver user.ID, subs []agentrun.ProposedSubtask) ([]apptask.TaskView, error) {
	created, err := s.subtasks.CreateSubtasksAsAgent(ctx, r, approver, subs)
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden) || errors.Is(err, domain.ErrValidation) {
		return nil, fmt.Errorf("%w: cannot create the proposed subtasks: %v", domain.ErrConflict, err)
	}
	return created, err
}

// approvedBody は承認で子タスク created を作った終わりのコメントの本文。先頭に依頼者のメンションを付ける。
func approvedBody(requester user.ID, created []apptask.TaskView) (comment.Body, error) {
	keys := make([]string, 0, len(created))
	for _, v := range created {
		keys = append(keys, v.Key.String())
	}
	return comment.NewBody(fmt.Sprintf("<@user:%s> 子タスクを %d つ作りました(%s)。実装は始めていません。着手は、子タスクでエージェントをメンションして頼んでください。",
		uuid.UUID(requester), len(created), strings.Join(keys, "、")))
}
