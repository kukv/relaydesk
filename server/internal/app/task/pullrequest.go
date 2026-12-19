package apptask

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// FindForPullRequest は、プルリクエストの取り込み(worker)と、エージェントの create_pull_request(ほかのタスクを
// 閉じる PR を断るため)が、ワークスペース ws のタスクをキーで探す。キーの
// プロジェクト部分は ws のプロジェクトの今のキーと比べ、移す前の旧 ID は見ない。そのキーのプロジェクトが無い・その
// 番号のタスクが無いときは (_, false, nil)。見つけたタスクは自動化のスコープ(ワークスペースを FOR SHARE で押さえる)
// で読み、行は押さえない。呼び出し元のトランザクションの中で呼ぶ。
func (s *Service) FindForPullRequest(ctx context.Context, ws workspace.ID, key task.Key) (appgithub.LinkedTask, bool, error) {
	pid, err := s.projectRows.FindIDByKey(ctx, ws, key.Project())
	if errors.Is(err, domain.ErrNotFound) {
		return appgithub.LinkedTask{}, false, nil
	}
	if err != nil {
		return appgithub.LinkedTask{}, false, err
	}
	ps, err := s.projects.AutomationScope(ctx, ws, pid)
	if errors.Is(err, domain.ErrNotFound) {
		return appgithub.LinkedTask{}, false, nil
	}
	if err != nil {
		return appgithub.LinkedTask{}, false, err
	}
	id, err := s.repo.FindIDByNumber(ctx, ps, key.Number())
	if errors.Is(err, domain.ErrNotFound) {
		return appgithub.LinkedTask{}, false, nil
	}
	if err != nil {
		return appgithub.LinkedTask{}, false, err
	}
	return appgithub.LinkedTask{Task: id, Project: pid}, true, nil
}

// LockShared は、人 actor がタスク id のプルリクエストを手で紐づける・外す・読むために、ワークスペースの行を FOR SHARE で
// 押さえてから ProjectScope を作り、タスクの行を FOR SHARE で押さえて読む。権限は呼び出し元が確かめる。ロックを待つ間に
// 非公開にされた・ロールが変わったときに失った権限のまま書かないよう、押さえた後でスコープを作り直す。見えない・
// 無ければ ErrNotFound。呼び出し元のトランザクションの中で呼ぶ。worker の自動修正の処理も、サービスアカウントを actor にして、
// 使い回す PR のタスクを押さえるのに呼ぶ。
func (s *Service) LockShared(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (access.ProjectScope, task.Task, error) {
	first, err := s.lockedScopeOf(ctx, actor, ws, id)
	if err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	t, err := s.repo.FindShared(ctx, first, id)
	if err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	ps, err := s.projects.ProjectScope(ctx, actor, ws, t.ProjectID)
	if err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	return ps, t, nil
}

// RecordPullRequestLink は、行為者 by(取り込みなら GitHub 連携、手動なら人)がスコープのプロジェクトのタスク id に
// プルリクエスト ref を紐づけた(linked が false なら外した)履歴を足し、タスクの SSE の合図を出す。タスクの行を
// FOR SHARE で押さえる(紐づけの行が、並行するタスクの削除の後に残らないため)。タスクが無ければ ErrNotFound。
// 紐づけの行を書いたのと同じトランザクションの中で呼ぶ。
func (s *Service) RecordPullRequestLink(ctx context.Context, ps access.ProjectScope, by activity.Actor, id task.ID, ref activity.PullRequestRef, linked bool) error {
	t, err := s.repo.FindShared(ctx, ps, id)
	if err != nil {
		return err
	}
	kind := activity.EntryPullRequestUnlinked
	if linked {
		kind = activity.EntryPullRequestLinked
	}
	err = s.repo.AppendActivity(ctx, t.WorkspaceID, activity.Entry{
		ID:          activity.NewID(),
		TaskID:      uuid.UUID(id),
		Kind:        kind,
		Actor:       by,
		Changes:     []activity.Change{},
		PullRequest: ref,
		At:          s.now(),
	})
	if err != nil {
		return err
	}
	s.events.Publish(ctx, app.TaskChanged{WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID, TaskID: id})
	return nil
}

// RecordPullRequestOccurrence は、プロジェクト pid のタスク id に紐づいたプルリクエストの変化 kind の出来事を
// 送信箱に書く(行為者は GitHub 連携、段数は 0)。自動化のスコープでタスクを FOR SHARE で読み、紐づいたプルリクエストの
// 今の数を写しに入れる(呼び出し元がプルリクエストの行を変えた後に呼ぶ)。プロジェクト・タスクが無い・タスクが別の
// プロジェクトへ移されたときは何もしない。
func (s *Service) RecordPullRequestOccurrence(ctx context.Context, ws workspace.ID, pid project.ID, id task.ID, kind occurrence.Kind, review occurrence.Review) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.projects.AutomationScope(ctx, ws, pid)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		t, err := s.repo.FindShared(ctx, ps, id)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		prs, err := s.pullRequests.CountForTask(ctx, ps, id)
		if err != nil {
			return err
		}
		return s.occurrences.Record(ctx, occurrence.NewPullRequest(kind, t, review, prs, s.now()))
	})
}
