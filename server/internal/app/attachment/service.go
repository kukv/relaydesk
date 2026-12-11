package appattachment

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Deps は Service が使う Repository・ストレージと、他のコンテキストの読み取り。
type Deps struct {
	Repo     Repository
	Storage  Storage
	Scopes   Scoper
	Projects ProjectScoper
	Tasks    TaskLocator
	Tx       app.TxRunner
	Events   app.Publisher
	Now      func() time.Time
}

// Service は添付のユースケース。読み書きはすべて、添付のタスクの所属プロジェクトの ProjectScope を通す。
type Service struct {
	repo     Repository
	storage  Storage
	scopes   Scoper
	projects ProjectScoper
	tasks    TaskLocator
	tx       app.TxRunner
	events   app.Publisher
	now      func() time.Time
}

func NewService(d Deps) *Service {
	return &Service{
		repo:     d.Repo,
		storage:  d.Storage,
		scopes:   d.Scopes,
		projects: d.Projects,
		tasks:    d.Tasks,
		tx:       d.Tx,
		events:   d.Events,
		now:      d.Now,
	}
}

// Upload はタスク t に r の中身を添付する。中身はトランザクションの前にストレージへ置き(トランザクションを再試行しても
// 置き直さないよう、ID もその前に取る)、行の保存に失敗したら置いた中身を消してから元のエラーを返す。見られない
// プロジェクトのタスクは ErrNotFound、書けなければ ErrForbidden(どちらも中身を置く前に返す)。ロック順は、
// ワークスペース(FOR SHARE)→ タスク(FOR SHARE)。
func (s *Service) Upload(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID, name attachment.FileName, ct attachment.ContentType, size attachment.Size, r io.ReadSeeker) (attachment.Attachment, error) {
	if _, err := s.writableScope(ctx, actor, ws, t); err != nil {
		return attachment.Attachment{}, err
	}
	id := attachment.NewID()
	key := attachment.KeyOf(ws, id)
	if err := s.storage.Put(ctx, key, r, size, ct); err != nil {
		return attachment.Attachment{}, err
	}
	var created attachment.Attachment
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		ps, tk, err := s.lockTask(ctx, scope, actor, t)
		if err != nil {
			return err
		}
		a, err := attachment.Create(ps, id, tk, name, ct, size, s.now())
		if err != nil {
			return err
		}
		if err := s.repo.Create(ctx, a); err != nil {
			return err
		}
		s.publish(ctx, tk)
		created = a
		return nil
	})
	if err != nil {
		// 要求が取り消されて失敗したときも消せるよう、取り消しを引き継がない ctx で消す。
		s.deleteObject(context.WithoutCancel(ctx), key)
		return attachment.Attachment{}, err
	}
	return created, nil
}

// List はタスク t の添付を古い順に返す。見られないプロジェクトのタスクは ErrNotFound。
func (s *Service) List(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID) ([]attachment.Attachment, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return nil, err
	}
	ps, err := s.readableScope(ctx, scope, actor, t)
	if err != nil {
		return nil, err
	}
	return s.repo.ListByTask(ctx, ps, t)
}

// DownloadURL は添付 id を取得する期限付きの URL を返す。ブラウザで開いてよい画像だけ inline にする。見られない
// プロジェクトの添付は ErrNotFound。
func (s *Service) DownloadURL(ctx context.Context, actor user.ID, ws workspace.ID, id attachment.ID) (DownloadURL, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return DownloadURL{}, err
	}
	t, err := s.repo.LocateTask(ctx, scope, id)
	if err != nil {
		return DownloadURL{}, err
	}
	ps, err := s.readableScope(ctx, scope, actor, t)
	if err != nil {
		return DownloadURL{}, err
	}
	a, err := s.repo.Find(ctx, ps, id)
	if err != nil {
		return DownloadURL{}, err
	}
	return s.storage.PresignGet(ctx, a.Key(), a.FileName, a.ContentType.IsInlineImage())
}

// Delete は添付 id の行を消し、オブジェクトはコミットの後に消す。見られないプロジェクトの添付は ErrNotFound、書けなければ
// ErrForbidden。ロック順は、ワークスペース(FOR SHARE)→ タスク(FOR SHARE)→ 添付(FOR UPDATE)。
func (s *Service) Delete(ctx context.Context, actor user.ID, ws workspace.ID, id attachment.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		t, err := s.repo.LocateTask(ctx, scope, id)
		if err != nil {
			return err
		}
		ps, tk, err := s.lockTask(ctx, scope, actor, t)
		if err != nil {
			return err
		}
		a, err := s.repo.FindForUpdate(ctx, ps, id)
		if err != nil {
			return err
		}
		if err := a.CanDelete(ps); err != nil {
			return err
		}
		if err := s.repo.Delete(ctx, ps, id); err != nil {
			return err
		}
		s.deleteAfterCommit(ctx, []attachment.ObjectKey{a.Key()})
		s.publish(ctx, tk)
		return nil
	})
}

// RemoveForTask はタスク t の添付の行をすべて消し、オブジェクトはコミットの後に消す。タスクを消す apptask.Service が、
// 同じトランザクションの中で、タスクの行を消す前に呼ぶ(権限はタスクの削除が確かめている)。
func (s *Service) RemoveForTask(ctx context.Context, ps access.ProjectScope, t task.ID) error {
	keys, err := s.repo.DeleteByTask(ctx, ps, t)
	if err != nil {
		return err
	}
	s.deleteAfterCommit(ctx, keys)
	return nil
}

// writableScope はタスク t の所属プロジェクトの ProjectScope を作り、PermTaskWrite を確かめる。トランザクションの
// 外で、中身を置く前に呼ぶ(見られない・書けない人の中身を置かないため)。
func (s *Service) writableScope(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID) (access.ProjectScope, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return access.ProjectScope{}, err
	}
	pid, err := s.tasks.Locate(ctx, scope, t)
	if err != nil {
		return access.ProjectScope{}, err
	}
	return s.freshScope(ctx, actor, ws, pid)
}

// readableScope はタスク t の所属プロジェクトの ProjectScope を作り、PermProjectRead を確かめる。
func (s *Service) readableScope(ctx context.Context, scope access.WorkspaceScope, actor user.ID, t task.ID) (access.ProjectScope, error) {
	pid, err := s.tasks.Locate(ctx, scope, t)
	if err != nil {
		return access.ProjectScope{}, err
	}
	ps, err := s.projects.ProjectScope(ctx, actor, workspace.ID(scope.WorkspaceID()), pid)
	if err != nil {
		return access.ProjectScope{}, err
	}
	if err := ps.Require(access.PermProjectRead); err != nil {
		return access.ProjectScope{}, err
	}
	return ps, nil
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

func (s *Service) publish(ctx context.Context, t task.Task) {
	s.events.Publish(ctx, app.TaskChanged{WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID, TaskID: t.ID})
}

// deleteAfterCommit は keys のオブジェクトの削除をコミットの後に登録する。行はもう消えているので、要求が取り消されて
// いても消せるよう、取り消しを引き継がない ctx で消す。
func (s *Service) deleteAfterCommit(ctx context.Context, keys []attachment.ObjectKey) {
	if len(keys) == 0 {
		return
	}
	dctx := context.WithoutCancel(ctx)
	app.AfterCommit(ctx, func() {
		for _, k := range keys {
			s.deleteObject(dctx, k)
		}
	})
}

// deleteObject はオブジェクトを消す。失敗してもログに残すだけにする(行の変更は確定しているか、元のエラーを返すため)。
func (s *Service) deleteObject(ctx context.Context, key attachment.ObjectKey) {
	if err := s.storage.Delete(ctx, key); err != nil {
		slog.ErrorContext(ctx, "delete attachment object", "key", key.String(), "error", err)
	}
}
