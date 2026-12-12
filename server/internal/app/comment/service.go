// Package appcomment はタスクのコメントのユースケース。読み書きはすべて、コメントのタスクの所属プロジェクトの
// ProjectScope(appproject.Service が作る)を通す。
package appcomment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Notifier はコメントから通知を作り、自動の購読を足す(appnotification.Notifier が満たす)。コメントを保存したのと
// 同じトランザクションの中で、保存に使った ProjectScope と書いた行為者 by で呼ぶ。
type Notifier interface {
	// CommentPosted はタスク t に書いたコメント c のメンションの相手と、タスクの購読者へ通知する。
	CommentPosted(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment) error
	// CommentEdited は before から after への編集で足されたメンションの相手にだけ通知する。
	CommentEdited(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, before, after comment.Comment) error
}

// Deps は Service が使う Repository と、他のコンテキストの読み取り。
type Deps struct {
	Repo         Repository
	Scopes       Scoper
	Projects     ProjectScoper
	Tasks        TaskLocator
	Tx           app.TxRunner
	Events       app.Publisher
	Notifier     Notifier
	Occurrences  app.OccurrenceRecorder
	PullRequests app.PullRequestCounter
	Now          func() time.Time
}

type Service struct {
	repo         Repository
	scopes       Scoper
	projects     ProjectScoper
	tasks        TaskLocator
	tx           app.TxRunner
	events       app.Publisher
	notifier     Notifier
	occurrences  app.OccurrenceRecorder
	pullRequests app.PullRequestCounter
	now          func() time.Time
}

func NewService(d Deps) *Service {
	return &Service{
		repo:         d.Repo,
		scopes:       d.Scopes,
		projects:     d.Projects,
		tasks:        d.Tasks,
		tx:           d.Tx,
		events:       d.Events,
		notifier:     d.Notifier,
		occurrences:  d.Occurrences,
		pullRequests: d.PullRequests,
		now:          d.Now,
	}
}

// List はタスクのコメントを、削除済みも含めて作成順に返す。見られないプロジェクトのタスクは ErrNotFound。
func (s *Service) List(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]CommentRecord, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	pid, err := s.tasks.Locate(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.repo.ListByTask(ctx, ps, id)
}

// Create はタスクにコメントを書く。hasParent なら parent への返信で、parent が無い・別のタスク・見えないコメントなら
// 区別せず ErrValidation(unknown comment)。ロック順は、ワークスペース(FOR SHARE)→ タスク(FOR SHARE)→
// 親のコメント(FOR UPDATE。読むためだけ)。
func (s *Service) Create(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, parent comment.ID, hasParent bool, body comment.Body) (CommentRecord, error) {
	var created CommentRecord
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		ps, t, err := s.lockTask(ctx, scope, actor, id)
		if err != nil {
			return err
		}
		var p comment.Comment
		if hasParent {
			p, err = s.repo.FindForUpdate(ctx, ps, parent)
			// 無い・別のプロジェクトの親はゼロ値のまま渡し、comment.Create に unknown comment で拒ませる。
			if errors.Is(err, domain.ErrNotFound) {
				p = comment.Comment{}
			} else if err != nil {
				return err
			}
		}
		c, err := comment.Create(ps, t, p, hasParent, body)
		if err != nil {
			return err
		}
		if err := s.repo.Create(ctx, c); err != nil {
			return err
		}
		by := activity.ByPrincipal(ps.Workspace().Principal())
		if err := s.notifier.CommentPosted(ctx, ps, by, t, c); err != nil {
			return err
		}
		if err := s.recordOccurrence(ctx, ps, by, t); err != nil {
			return err
		}
		s.publish(ctx, t, c)
		created, err = s.reload(ctx, ps, c)
		return err
	})
	if err != nil {
		return CommentRecord{}, err
	}
	return created, nil
}

// PostAutomation はルール rule としてプロジェクト pid のタスク id にコメントを書く。タスクが無い・pid にない
// (移された)ときは書かずに (false, nil)。購読者へ commented を通知し(行為者はルール。メンションは読まない)、
// 出来事 comment_added(段数は ctx の段数)を書いて、SSE の合図を出す。呼び出し元(worker の apprule)の
// トランザクションの中で呼ぶ。ロック順は、ワークスペース(FOR SHARE)→ タスク(FOR SHARE)。
func (s *Service) PostAutomation(ctx context.Context, ws workspace.ID, pid project.ID, rule uuid.UUID, id task.ID, body comment.Body) (bool, error) {
	var posted bool
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		posted = false
		ps, err := s.projects.AutomationScope(ctx, ws, pid)
		if err != nil {
			return err
		}
		t, err := s.tasks.FindShared(ctx, ps, id)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		c := comment.PostByRule(t.WorkspaceID, t.ID, rule, body)
		if err := s.repo.Create(ctx, c); err != nil {
			return err
		}
		by := activity.ByRule(rule)
		if err := s.notifier.CommentPosted(ctx, ps, by, t, c); err != nil {
			return err
		}
		if err := s.recordOccurrence(ctx, ps, by, t); err != nil {
			return err
		}
		s.publish(ctx, t, c)
		posted = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return posted, nil
}

// Edit はコメントの本文を差し替える。本人だけができる。足されたメンションの相手に通知する。
func (s *Service) Edit(ctx context.Context, actor user.ID, ws workspace.ID, id comment.ID, body comment.Body) (CommentRecord, error) {
	return s.mutate(ctx, actor, ws, id, func(ps access.ProjectScope, c comment.Comment) (comment.Comment, error) {
		return c.Edit(ps, body, s.now())
	}, s.notifier.CommentEdited)
}

// Delete はコメントの本文を消して削除済みにする。本人だけができる。通知はしない。
func (s *Service) Delete(ctx context.Context, actor user.ID, ws workspace.ID, id comment.ID) error {
	_, err := s.mutate(ctx, actor, ws, id, func(ps access.ProjectScope, c comment.Comment) (comment.Comment, error) {
		return c.Delete(ps)
	}, nil)
	return err
}

// mutate はコメントを押さえ、apply で変えて保存し、notify があれば呼び、イベントを出して、保存したコメントを返す。
// ロック順は、ワークスペース(FOR SHARE)→ タスク(FOR SHARE)→ コメント(FOR UPDATE)。
func (s *Service) mutate(ctx context.Context, actor user.ID, ws workspace.ID, id comment.ID,
	apply func(access.ProjectScope, comment.Comment) (comment.Comment, error),
	notify func(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, before, after comment.Comment) error,
) (CommentRecord, error) {
	var saved CommentRecord
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		tid, err := s.repo.LocateTask(ctx, scope, id)
		if err != nil {
			return err
		}
		ps, t, err := s.lockTask(ctx, scope, actor, tid)
		if err != nil {
			return err
		}
		cur, err := s.repo.FindForUpdate(ctx, ps, id)
		if err != nil {
			return err
		}
		after, err := apply(ps, cur)
		if err != nil {
			return err
		}
		if err := s.repo.Save(ctx, ps, after); err != nil {
			return err
		}
		if notify != nil {
			if err := notify(ctx, ps, activity.ByPrincipal(ps.Workspace().Principal()), t, cur, after); err != nil {
				return err
			}
		}
		s.publish(ctx, t, after)
		saved, err = s.reload(ctx, ps, after)
		return err
	})
	if err != nil {
		return CommentRecord{}, err
	}
	return saved, nil
}

// lockTask はワークスペースの行を FOR SHARE で押さえてから、タスク id の行を FOR SHARE で押さえ、ProjectScope を
// 作り直して返す。トランザクションの中で呼ぶ。作り直すのは、ロックを待つ間に非公開にされた・ロールが変わったときに、
// 失った権限のまま書かないため(見えなければ ErrNotFound、書けなければ ErrForbidden)。
func (s *Service) lockTask(ctx context.Context, scope access.WorkspaceScope, actor user.ID, id task.ID) (access.ProjectScope, task.Task, error) {
	ws := workspace.ID(scope.WorkspaceID())
	pid, err := s.tasks.Locate(ctx, scope, id)
	if err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	first, err := s.projects.LockedProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	// 書けない人には、本文で渡した親のコメントやコメントの状態の検証結果を見せない。
	if err := first.Require(access.PermTaskWrite); err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	t, err := s.tasks.FindShared(ctx, first, id)
	if err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	ps, err := s.freshScope(ctx, actor, ws, t.ProjectID)
	if err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	return ps, t, nil
}

func (s *Service) freshScope(ctx context.Context, actor user.ID, ws workspace.ID, pid project.ID) (access.ProjectScope, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, pid)
	if err != nil {
		return access.ProjectScope{}, err
	}
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return access.ProjectScope{}, err
	}
	return ps, nil
}

func (s *Service) publish(ctx context.Context, t task.Task, c comment.Comment) {
	s.events.Publish(ctx, app.CommentChanged{WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID, TaskID: t.ID, CommentID: c.ID})
}

// reload は保存したコメントを作成日時つきで読み直す(作成日時は保存先が決めるため)。
func (s *Service) reload(ctx context.Context, ps access.ProjectScope, c comment.Comment) (CommentRecord, error) {
	list, err := s.repo.ListByTask(ctx, ps, c.TaskID)
	if err != nil {
		return CommentRecord{}, err
	}
	for _, r := range list {
		if r.Comment.ID == c.ID {
			return r, nil
		}
	}
	return CommentRecord{}, fmt.Errorf("%w: comment", domain.ErrNotFound)
}

// recordOccurrence は行為者 by がタスク t にコメントを書いた出来事を送信箱に書く。写しには t に紐づいたプルリクエストの
// 数を入れる。段数は ctx の段数。
func (s *Service) recordOccurrence(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task) error {
	prs, err := s.pullRequests.CountForTask(ctx, ps, t.ID)
	if err != nil {
		return err
	}
	return s.occurrences.Record(ctx, occurrence.New(occurrence.KindCommentAdded, t, prs, by, []activity.Change{}, app.ChainDepth(ctx), s.now()))
}
