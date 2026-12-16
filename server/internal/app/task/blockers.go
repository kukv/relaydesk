package apptask

import (
	"context"
	"fmt"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// OpenBlocker は同じプロジェクトの、終わっていない前提。
type OpenBlocker struct {
	Key    task.Key
	Title  task.Title
	Status status.Name
}

// OpenBlockers は終わっていない前提。Others はほかのプロジェクトの件数、Canceled は(ほかのプロジェクトも含めて)
// キャンセルされたものがあること。
type OpenBlockers struct {
	Same     []OpenBlocker
	Others   int
	Canceled bool
}

// Any は終わっていない前提が 1 つでもあるかを返す。
func (b OpenBlockers) Any() bool { return len(b.Same) > 0 || b.Others > 0 }

// OpenBlockersAsAgent は run ra のエージェントとして、ra のタスクの終わっていない前提を返す。タスクが親を持たなければ
// 空。エージェントが見られなければ ErrNotFound。前提の数えかたはエージェントの可視性で絞らない(見えない前提を黙って
// 通さないため)。worker の appagentrun.Executor だけが呼ぶ。
func (s *Service) OpenBlockersAsAgent(ctx context.Context, ra agentrun.Run) (OpenBlockers, error) {
	pid, err := s.locateAsAgent(ctx, ra, ra.TaskID)
	if err != nil {
		return OpenBlockers{}, err
	}
	ps, err := s.projects.AgentProjectScope(ctx, ra.WorkspaceID, ra.AgentID, pid)
	if err != nil {
		return OpenBlockers{}, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return OpenBlockers{}, err
	}
	rec, err := s.repo.Find(ctx, ps, ra.TaskID)
	if err != nil {
		return OpenBlockers{}, err
	}
	if !rec.Task.HasParent {
		return OpenBlockers{}, nil
	}
	p, err := s.projectRows.Find(ctx, ps.Workspace(), pid)
	if err != nil {
		return OpenBlockers{}, err
	}
	set, err := s.statuses.LoadSet(ctx, ps.Workspace())
	if err != nil {
		return OpenBlockers{}, err
	}
	blockers, err := s.repo.ListBlockers(ctx, ps, ra.TaskID)
	if err != nil {
		return OpenBlockers{}, err
	}
	var out OpenBlockers
	for _, b := range blockers {
		st, ok := set.Find(b.StatusID)
		if !ok {
			return OpenBlockers{}, fmt.Errorf("blocker %s-%d: status %s not found", p.Key, b.Number.Int(), b.StatusID)
		}
		if st.Category.IsDone() {
			continue
		}
		if st.Category.IsCanceled() {
			out.Canceled = true
		}
		if b.ProjectID != pid {
			out.Others++
			continue
		}
		out.Same = append(out.Same, OpenBlocker{Key: task.NewKey(p.Key, b.Number), Title: b.Title, Status: st.Name})
	}
	return out, nil
}
