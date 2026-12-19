package apptask

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// HandBack は人 actor(自動化のサービスアカウント)として、タスク id を人に戻す(task.Task.HandBack。連絡先 contact を
// 担当者に足し、人に戻した印を付ける。contact がゼロ値なら印だけ)。印は担当者が変わらなくても保存する。担当者が
// 変われば、人の Update と同じく履歴・通知・出来事を書く。actor のスコープで PermTaskWrite が要る(見えなければ
// ErrNotFound)。worker の自動修正の処理が、サービスアカウントのスコープでタスクを用意した同じトランザクションの中で呼ぶ
// (呼び出し元のトランザクションに入る)。contact がプロジェクトのタスクを書けることは呼び出し元が設定の警告で確かめる。
// ロック順は Update と同じ(ワークスペース(FOR SHARE)→ タスク(FOR UPDATE))。
func (s *Service) HandBack(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, contact user.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.lockedScopeOf(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if err := first.Require(access.PermTaskWrite); err != nil {
			return err
		}
		cur, err := s.repo.FindForUpdate(ctx, first, id)
		if err != nil {
			return err
		}
		ps, _, err := s.freshScope(ctx, actor, ws, cur.ProjectID)
		if err != nil {
			return err
		}
		return s.handBack(ctx, ps, activity.ByPrincipal(ps.Workspace().Principal()), cur, contact)
	})
}

// HandBackAsAgent は run ra のエージェントとして(依頼者の代わりに)、タスク id を人に戻す。戻し方は HandBack と同じで、
// 行為者は ra.Actor()。エージェントが見られない・書けないときは ErrNotFound・ErrForbidden。agent の appagentrun.Executor
// だけが、自動化の run を終えるトランザクションの中で、終わりのコメントと run の行より先に呼ぶ(呼び出し元のトランザクションに
// 入る)。contact がプロジェクトのタスクを書けることは呼び出し元が設定で確かめる。ロック順は UpdateAsAgent と同じ
// (ワークスペース(FOR SHARE)→ タスク(FOR UPDATE))。
func (s *Service) HandBackAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, contact user.ID) error {
	by, err := ra.Actor()
	if err != nil {
		return err
	}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		first, err := s.lockedScopeAsAgent(ctx, ra, id)
		if err != nil {
			return err
		}
		ps, _, cur, err := s.lockTaskAsAgent(ctx, ra, first, id)
		if err != nil {
			return err
		}
		return s.handBack(ctx, ps, by, cur, contact)
	})
}

// handBack は押さえたタスク cur を人に戻して保存し、担当者が変われば行為者 by の履歴・通知・出来事を書いて、SSE の合図を
// 出す。HandBack と HandBackAsAgent が共に通る書き込みの経路。
func (s *Service) handBack(ctx context.Context, ps access.ProjectScope, by activity.Actor, cur task.Task, contact user.ID) error {
	after, err := cur.HandBack(ps, contact)
	if err != nil {
		return err
	}
	if err := s.repo.Save(ctx, ps, after); err != nil {
		return err
	}
	if changes := task.Diff(cur, after); len(changes) > 0 {
		if err := s.record(ctx, ps, by, cur.ID, activity.EntryUpdated, changes); err != nil {
			return err
		}
		if err := s.notifier.TaskUpdated(ctx, ps, by, cur, after); err != nil {
			return err
		}
		if err := s.recordOccurrence(ctx, ps, by, occurrence.KindTaskUpdated, cur, after, changes); err != nil {
			return err
		}
	}
	s.events.Publish(ctx, app.TaskChanged{WorkspaceID: cur.WorkspaceID, ProjectID: cur.ProjectID, TaskID: cur.ID})
	return nil
}
