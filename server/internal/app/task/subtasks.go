package apptask

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// CreateSubtasksAsAgent は run ra のエージェントとして、ra のタスクの子タスクを subs の順に作り、After を blocks の関連にする。
// 行為者はエージェントが approver の代わりに。appagentrun.Service.ApproveProposal だけが、そのトランザクションの中で呼ぶ。
// エージェントがタスクを見られなければ ErrNotFound、書けなければ ErrForbidden、タスクが子タスクなら ErrValidation。
// ロック順は Create と同じ(ワークスペース(FOR SHARE)→ 既定のステータス(FOR SHARE)→ プロジェクト(連番。FOR UPDATE)→
// 親のタスク(FOR UPDATE))。
func (s *Service) CreateSubtasksAsAgent(ctx context.Context, ra agentrun.Run, approver user.ID, subs []agentrun.ProposedSubtask) ([]TaskView, error) {
	by, err := ra.ActorFor(approver)
	if err != nil {
		return nil, err
	}
	var created []TaskView
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		created = make([]TaskView, 0, len(subs))
		first, err := s.lockedScopeAsAgent(ctx, ra, ra.TaskID)
		if err != nil {
			return err
		}
		set, err := s.statuses.LoadSet(ctx, first.Workspace())
		if err != nil {
			return err
		}
		r, err := s.loadRefs(ctx, first, Fields{Status: set.DefaultOf(status.CategoryNotStarted).ID, SetStatus: true})
		if err != nil {
			return err
		}
		numbers := make([]task.Number, len(subs))
		for i := range numbers {
			if numbers[i], err = s.nextNumber(ctx, first); err != nil {
				return err
			}
		}
		ps, p, parent, err := s.lockTaskAsAgent(ctx, ra, first, ra.TaskID)
		if err != nil {
			return err
		}
		children := make([]task.Task, len(subs))
		for i, sub := range subs {
			if children[i], err = task.Create(ps, numbers[i], sub.Title, sub.Body, r.status, parent, true, parent.HasParent); err != nil {
				return err
			}
			if err := s.saveCreated(ctx, ps, by, children[i]); err != nil {
				return err
			}
		}
		for i, sub := range subs {
			for _, n := range sub.After {
				rel, err := task.Relate(ps, children[n-1], children[i], task.RelationBlocks)
				if err != nil {
					return err
				}
				if err := s.repo.CreateRelation(ctx, rel); err != nil {
					return err
				}
				if err := s.recordRelation(ctx, ps, by, activity.EntryRelationAdded, rel); err != nil {
					return err
				}
			}
		}
		for _, c := range children {
			v, err := s.reload(ctx, ps, p, c.ID)
			if err != nil {
				return err
			}
			created = append(created, v)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}
