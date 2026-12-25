package appattachment

import (
	"context"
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

// ストレージや DB が応答しないとき、待ち続けないための期限。アップロードは同時処理数の枠を握るので、止まった要求が
// 枠を占めないよう、本文の読み取り(期限は http の側で掛ける)のほかの段はすべてこれで打ち切る。
const (
	// storeTimeout は中身を置いて行を保存するまで(SDK の再試行を含む)の期限。いちばん大きい 10 MiB でも、毎秒 180 KB
	// ほどで置ければ間に合う。中身を読む前の権限の確認にも、別に同じ長さを掛ける。
	storeTimeout = time.Minute
	// deleteTimeout はオブジェクト 1 つを消す期限。中身を送らないので短くてよい。
	deleteTimeout = 10 * time.Second
)

// Upload はタスク t に、read が返すファイルを添付する。見られないプロジェクトのタスクは ErrNotFound、書けなければ
// ErrForbidden で、どちらも read を呼ぶ前に返す(添付できない人の中身を、メモリに読まないため)。read のエラーは
// そのまま返す。中身はトランザクションの前にストレージへ置き(トランザクションを再試行しても置き直さないよう、ID も
// その前に取る)、中身か行の保存に失敗したら置いた中身を消してから元のエラーを返す。ただしコミットの失敗では、確定
// したのに応答だけが届かなかったことがあるので、中身を残してキーをログに出す(行の指す中身を失うより、どの行からも
// 指されない中身が残るほうがよい)。ロック順は、ワークスペース(FOR SHARE)→ タスク(FOR SHARE)。
func (s *Service) Upload(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID, read func() (File, error)) (attachment.Attachment, error) {
	if _, err := s.writableScope(ctx, actor, ws, t); err != nil {
		return attachment.Attachment{}, err
	}
	f, err := read()
	if err != nil {
		return attachment.Attachment{}, err
	}
	id := attachment.NewID()
	key := attachment.KeyOf(ws, id)
	// 要求が取り消されて失敗したときも消せるよう、取り消しを引き継がない ctx で消す。
	dctx := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	if err := s.storage.Put(ctx, key, f.Content, f.Size, f.ContentType); err != nil {
		// 期限切れや切断では、応答が届かなかっただけで置き終えていることがある。
		s.deleteObject(dctx, key)
		return attachment.Attachment{}, err
	}
	var created attachment.Attachment
	var committing bool // トランザクションの関数が最後まで進み、残りはコミットだけか
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		committing = false
		scope, err := s.scopes.Scope(ctx, actor, ws)
		if err != nil {
			return err
		}
		ps, tk, err := s.lockTask(ctx, scope, actor, t)
		if err != nil {
			return err
		}
		a, err := attachment.Create(ps, id, tk, f.Name, f.ContentType, f.Size, s.now())
		if err != nil {
			return err
		}
		if err := s.repo.Create(ctx, a); err != nil {
			return err
		}
		s.publish(ctx, tk)
		created, committing = a, true
		return nil
	})
	if err != nil {
		if committing {
			slog.ErrorContext(ctx, "attachment commit failed, object kept", "key", key.String(), "error", err)
		} else {
			s.deleteObject(dctx, key)
		}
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
// 外で、中身を読む前に呼ぶ。
func (s *Service) writableScope(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID) (access.ProjectScope, error) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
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
	ctx, cancel := context.WithTimeout(ctx, deleteTimeout)
	defer cancel()
	if err := s.storage.Delete(ctx, key); err != nil {
		slog.ErrorContext(ctx, "delete attachment object", "key", key.String(), "error", err)
	}
}
