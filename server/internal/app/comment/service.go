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
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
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
	// QuestionPosted はタスク t に書いたエージェントの質問 c を、CommentPosted と同じ相手へ通知する。宛先 to の人とチームの
	// メンバーへは、メンションの代わりに質問の通知を送る。
	QuestionPosted(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment, to []mention.Mention) error
	// CommentEdited は before から after への編集で足されたメンションの相手にだけ通知する。
	CommentEdited(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, before, after comment.Comment) error
}

// AgentDispatcher は人のコメント c のメンションと質問への返信から run を動かす(appagentrun.Dispatcher が満たす)。コメントを
// 保存したのと同じトランザクションの中で、保存に使った ProjectScope と人の行為者 by で呼ぶ。
type AgentDispatcher interface {
	Commented(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment, overrides map[agent.ID]agentrun.Override) error
}

// Deps は Service が使う Repository と、他のコンテキストの読み取り。Agents が nil なら、メンションと返信で run を動かさない。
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
	Agents       AgentDispatcher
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
	agents       AgentDispatcher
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
		agents:       d.Agents,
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
// 親のコメント(FOR UPDATE。読むためだけ)。overrides は本文でメンションしたエージェントごとの、この依頼だけの指定(nil なら指定なし)。
func (s *Service) Create(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, parent comment.ID, hasParent bool, body comment.Body, overrides map[agent.ID]agentrun.Override) (CommentRecord, error) {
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
		by := activity.ByPrincipal(ps.Workspace().Principal())
		if created, err = s.post(ctx, ps, by, t, c, s.notifier.CommentPosted); err != nil {
			return err
		}
		// エージェントのメンションと質問への返信で run を動かす。post はエージェントの PostAsAgent も通るので、人の Create からだけ呼ぶ。
		if s.agents == nil {
			return nil
		}
		return s.agents.Commented(ctx, ps, by, t, c, overrides)
	})
	if err != nil {
		return CommentRecord{}, err
	}
	return created, nil
}

// ListAsAgent は run ra のエージェントとして、タスク id のコメントを削除済みも含めて作成順に返す。エージェントが
// 見られないタスクは ErrNotFound。agent の appagentrun.Executor だけが呼ぶ。
func (s *Service) ListAsAgent(ctx context.Context, ra agentrun.Run, id task.ID) ([]CommentRecord, error) {
	scope, err := s.scopes.AgentScope(ctx, ra.WorkspaceID, ra.AgentID)
	if err != nil {
		return nil, err
	}
	pid, err := s.tasks.Locate(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	ps, err := s.projects.AgentProjectScope(ctx, ra.WorkspaceID, ra.AgentID, pid)
	if err != nil {
		return nil, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return nil, err
	}
	return s.repo.ListByTask(ctx, ps, id)
}

// PostAsAgent は run ra のエージェントとして、タスク id に根のコメントを書く。行為者は ra.Actor()(エージェントが
// 依頼者の代わりに)で、通知・出来事・SSE の合図は Create と同じ経路を通る。エージェントが見られないタスクは
// ErrNotFound。agent の appagentrun.Executor と、HTTP の appagentrun.Service.ApproveProposal(承認の終わりのコメントを、
// そのトランザクションの中で書く)だけが呼ぶ。ロック順は Create と同じ(ワークスペース(FOR SHARE)→
// タスク(FOR SHARE))。
func (s *Service) PostAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body) (CommentRecord, error) {
	return s.postAsAgent(ctx, ra, id, body, s.notifier.CommentPosted)
}

// PostQuestionAsAgent は run ra のエージェントの質問を、PostAsAgent と同じに書く。宛先 to へはメンションの代わりに質問の
// 通知を送る(本文の先頭に to のメンションを付けるのは呼び出し元)。agent の appagentrun.Executor だけが呼ぶ。
func (s *Service) PostQuestionAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body, to []mention.Mention) (CommentRecord, error) {
	return s.postAsAgent(ctx, ra, id, body, func(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment) error {
		return s.notifier.QuestionPosted(ctx, ps, by, t, c, to)
	})
}

// PostProgressAsAgent は run ra のエージェントとして、続きのあるレビューの流れの途中のコメントと、依頼者にもう知らせてある流れの
// 終わりのコメントを、PostAsAgent と同じに書く。
// ただし通知は誰にも送らない(依頼者はタスクを購読しているので、メンションが無くても PostAsAgent では届く)。SSE の合図と
// 出来事は出す。agent の appagentrun.Executor だけが呼ぶ。
func (s *Service) PostProgressAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body) (CommentRecord, error) {
	return s.postAsAgent(ctx, ra, id, body, func(context.Context, access.ProjectScope, activity.Actor, task.Task, comment.Comment) error {
		return nil
	})
}

// notifyFunc は保存したコメント c を、保存に使った ps と書いた行為者 by で通知する。
type notifyFunc func(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment) error

// postAsAgent は PostAsAgent・PostQuestionAsAgent・PostProgressAsAgent の本体。通知の仕方 notify だけが違う。
func (s *Service) postAsAgent(ctx context.Context, ra agentrun.Run, id task.ID, body comment.Body, notify notifyFunc) (CommentRecord, error) {
	by, err := ra.Actor()
	if err != nil {
		return CommentRecord{}, err
	}
	var created CommentRecord
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		created = CommentRecord{}
		scope, err := s.scopes.AgentScope(ctx, ra.WorkspaceID, ra.AgentID)
		if err != nil {
			return err
		}
		ps, t, err := s.lockTaskWith(ctx, scope, id, func(ctx context.Context, pid project.ID) (access.ProjectScope, error) {
			return s.projects.LockedAgentProjectScope(ctx, ra.WorkspaceID, ra.AgentID, pid)
		}, func(ctx context.Context, pid project.ID) (access.ProjectScope, error) {
			return s.projects.AgentProjectScope(ctx, ra.WorkspaceID, ra.AgentID, pid)
		})
		if err != nil {
			return err
		}
		c, err := comment.PostByAgent(ps, t, body)
		if err != nil {
			return err
		}
		created, err = s.post(ctx, ps, by, t, c, notify)
		return err
	})
	if err != nil {
		return CommentRecord{}, err
	}
	return created, nil
}

// post は作ったコメント c を保存し、行為者 by で notify により通知し、出来事を書いて SSE の合図を出し、保存したコメントを
// 返す。人の Create とエージェントの PostAsAgent・PostQuestionAsAgent・PostProgressAsAgent が共に通る。トランザクションの中で呼ぶ。
func (s *Service) post(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task, c comment.Comment, notify notifyFunc) (CommentRecord, error) {
	if err := s.repo.Create(ctx, c); err != nil {
		return CommentRecord{}, err
	}
	if err := notify(ctx, ps, by, t, c); err != nil {
		return CommentRecord{}, err
	}
	if err := s.recordOccurrence(ctx, ps, by, t); err != nil {
		return CommentRecord{}, err
	}
	s.publish(ctx, t, c)
	return s.reload(ctx, ps, c)
}

// PostAutomation はルール rule としてプロジェクト pid のタスク id にコメントを書く。タスクが無い・pid にない
// (移された)ときは書かずに (false, nil)。購読者へ commented を通知し(行為者はルール。メンションは読まない)、
// SSE の合図を出す。ルールが起こした変更なので出来事 comment_added は書かない(ルールの変更でルールを動かさない)。
// 呼び出し元(worker の apprule)のトランザクションの中で呼ぶ。ロック順は、ワークスペース(FOR SHARE)→ タスク(FOR SHARE)。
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
	return s.lockTaskWith(ctx, scope, id, func(ctx context.Context, pid project.ID) (access.ProjectScope, error) {
		return s.projects.LockedProjectScope(ctx, actor, ws, pid)
	}, func(ctx context.Context, pid project.ID) (access.ProjectScope, error) {
		return s.projects.ProjectScope(ctx, actor, ws, pid)
	})
}

// lockTaskWith は lockTask の本体。scope は行為者のワークスペースのスコープ、locked はワークスペースの行を押さえて
// プロジェクトのスコープを作る関数、fresh はタスクを押さえた後でスコープを作り直す関数(人とエージェントで違う)。
func (s *Service) lockTaskWith(ctx context.Context, scope access.WorkspaceScope, id task.ID,
	locked, fresh func(ctx context.Context, pid project.ID) (access.ProjectScope, error),
) (access.ProjectScope, task.Task, error) {
	pid, err := s.tasks.Locate(ctx, scope, id)
	if err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	first, err := locked(ctx, pid)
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
	ps, err := fresh(ctx, t.ProjectID)
	if err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return access.ProjectScope{}, task.Task{}, err
	}
	return ps, t, nil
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
// 数を入れる。ルールが書いたコメントでは書かない(occurrence.Records)。
func (s *Service) recordOccurrence(ctx context.Context, ps access.ProjectScope, by activity.Actor, t task.Task) error {
	if !occurrence.Records(by) {
		return nil
	}
	prs, err := s.pullRequests.CountForTask(ctx, ps, t.ID)
	if err != nil {
		return err
	}
	return s.occurrences.Record(ctx, occurrence.New(occurrence.KindCommentAdded, t, prs, by, []activity.Change{}, s.now()))
}
