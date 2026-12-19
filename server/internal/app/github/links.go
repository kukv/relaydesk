package appgithub

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/occurrence"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// errSavedConcurrently は、手動の紐づけが API から読んだプルリクエストを保存しようとしたら、取り込みが先に同じ
// プルリクエストを保存していたこと。トランザクションは中断しているので、開き直して保存済みの行を読む。
var errSavedConcurrently = errors.New("pull request was saved concurrently")

// TaskPullRequests はタスク id に紐づいたプルリクエストを返す(タスクを見られる人)。紐づいた他のタスクは返さない。
// 連携が無効なら ErrNotFound。読み取りは PullRequestReader に委ねる。
func (s *Service) TaskPullRequests(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]PullRequestView, error) {
	if err := s.requireApps(); err != nil {
		return nil, err
	}
	return s.pullRequests.TaskPullRequests(ctx, actor, ws, id)
}

// PullRequestReader はタスクに紐づいたプルリクエストを DB だけから読む。GitHub の API と App の秘密(Apps・Sealer)を
// 持たないので、GitHub 連携を配線しない mcp モードの MCP の道具も使える。連携が有効かは確かめない(Service.TaskPullRequests
// が確かめてから委ねる)。
type PullRequestReader struct {
	repo   PullRequestStore
	tasks  TaskLocker
	tx     app.TxRunner
	webURL string
}

// PullRequestStore はタスクに紐づいたプルリクエストを読む(Repository に埋め込む。infra/db の GitHubRepository が満たす)。
type PullRequestStore interface {
	// TaskPullRequests はスコープのプロジェクトのタスク t に紐づいたプルリクエストを、CI の結果つきで返す。
	TaskPullRequests(ctx context.Context, ps access.ProjectScope, t task.ID) ([]PullRequestView, error)
}

// TaskLocker はタスクを押さえてスコープを作る(TaskLinker に埋め込む。apptask.Service が満たす)。
type TaskLocker interface {
	// LockShared は人 actor のスコープで、ワークスペース(FOR SHARE)→ タスク(FOR SHARE)の順に押さえ、タスクの
	// プロジェクトのスコープとタスクを返す(手動の紐づけ・外し・一覧)。見えない・無ければ ErrNotFound。
	LockShared(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (access.ProjectScope, task.Task, error)
}

// NewPullRequestReader は PullRequestReader を作る。webURL は GitHub の Web の URL(名前の無い行の名前を PR の URL から
// 出すのに使う)。
func NewPullRequestReader(repo PullRequestStore, tasks TaskLocker, tx app.TxRunner, webURL string) *PullRequestReader {
	return &PullRequestReader{repo: repo, tasks: tasks, tx: tx, webURL: strings.TrimRight(webURL, "/")}
}

// TaskPullRequests はタスク id に紐づいたプルリクエストを返す(タスクを見られる人)。紐づいた他のタスクは返さない。
// 見られない・無いタスクは ErrNotFound。
func (r *PullRequestReader) TaskPullRequests(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]PullRequestView, error) {
	var out []PullRequestView
	err := r.tx.InTx(ctx, func(ctx context.Context) error {
		ps, _, err := r.tasks.LockShared(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if err := ps.Require(access.PermProjectRead); err != nil {
			return err
		}
		out, err = r.repo.TaskPullRequests(ctx, ps, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i] = namedFrom(r.webURL, out[i])
	}
	return out, nil
}

// LinkByURL はプルリクエストを URL で手動でタスク id に紐づけ(PermTaskWrite)、そのプルリクエストと、新しく
// 紐づけたかを返す。URL の形が違う・owner がワークスペースの App のインストールのアカウントに無い・GitHub に無い
// プルリクエストは ErrValidation、App が無ければ ErrNotFound。手で外した印があれば消す。すでに紐づいていれば
// 何もしない(履歴も書かない)。新しく紐づけたとき、保存したプルリクエストがレビューを求められる状態なら、タスクに作成の
// 出来事を書く(OpenedForLink)。新しく紐づけたとき、PR にコメントがあるか PR が開いて(ドラフトを含む)いれば、
// コメントの書き直しの依頼を積む(そうでなくても、積まれた依頼があれば時刻を今に戻す)。
//
// 書けることとインストールを確かめてから、トランザクションの外で API からプルリクエストを読む。保存するときは
// 変化を出さない(基準線)。保存済みの行は (ワークスペース, リポジトリ ID, 番号) で引く。ロック順は、ワークスペース
// (FOR SHARE)→ タスク(FOR SHARE)→ プルリクエストの行(FOR UPDATE)。
func (s *Service) LinkByURL(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, rawURL string) (PullRequestView, bool, error) {
	if err := s.requireApps(); err != nil {
		return PullRequestView{}, false, err
	}
	var fullName string
	var number int
	var in github.Installation
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.writableTask(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if fullName, number, err = github.ParsePullRequestURL(s.webURL(), rawURL); err != nil {
			return err
		}
		if _, _, err := s.repo.FindApp(ctx, ws); err != nil {
			return err
		}
		owner, _, _ := strings.Cut(fullName, "/")
		in, err = s.repo.FindInstallationByAccount(ctx, ps.Workspace(), owner)
		if errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("%w: the github app is not installed on %s", domain.ErrValidation, owner)
		}
		return err
	})
	if err != nil {
		return PullRequestView{}, false, err
	}
	api, _, err := s.apiFor(ctx, ws)
	if err != nil {
		return PullRequestView{}, false, err
	}
	obs, err := api.PullRequestByName(ctx, int64(in.ID), fullName, number)
	if errors.Is(err, domain.ErrNotFound) || err == nil && obs.Repository <= 0 {
		return PullRequestView{}, false, fmt.Errorf("%w: unknown pull request %s#%d", domain.ErrValidation, fullName, number)
	}
	if err != nil {
		return PullRequestView{}, false, err
	}
	if _, _, err := github.ParsePullRequestURL(s.webURL(), obs.URL); err != nil {
		// 画面がリンクにする値なので、GitHub の PR の URL の形でなければ保存しない(javascript: などを通さない)。
		return PullRequestView{}, false, fmt.Errorf("github returned a pull request url of an unexpected form for %s#%d", fullName, number)
	}

	var view PullRequestView
	var created bool
	link := func(ctx context.Context) error {
		view, created = PullRequestView{}, false
		ps, err := s.writableTask(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		p, err := s.repo.FindPullRequestForUpdate(ctx, ws, obs.Repository, obs.Number)
		if errors.Is(err, domain.ErrNotFound) {
			p, _ = github.NewPullRequest(ws, obs, false)
			if err = s.repo.SavePullRequest(ctx, p); errors.Is(err, domain.ErrConflict) {
				return fmt.Errorf("%w: %w", errSavedConcurrently, err)
			}
		}
		if err != nil {
			return err
		}
		if created, err = s.attach(ctx, ws, ps, id, p); err != nil {
			return err
		}
		view, err = s.find(ctx, ps, id, p.ID)
		return err
	}
	err = s.tx.InTx(ctx, link)
	if errors.Is(err, errSavedConcurrently) {
		// 取り込みが先に保存した行を読み直して紐づける。
		err = s.tx.InTx(ctx, link)
	}
	if err != nil {
		return PullRequestView{}, false, err
	}
	return s.named(view), created, nil
}

// LinkStored は保存済みのプルリクエスト(ワークスペース ws のリポジトリ repo の番号 number)を、人 actor としてタスク id に
// 閉じる種類で紐づけ(PermTaskWrite)、新しく紐づけたかを返す。紐づけた後は LinkByURL と同じに、外した印を消し、履歴・
// 作成の出来事(OpenedForLink)・コメントの書き直しの依頼を書く。GitHub の API は呼ばない。プルリクエストが保存されて
// いなければ ErrNotFound、連携が無効なら ErrNotFound。呼び出し元のトランザクションの中でも呼べる。worker の自動修正の処理が、
// サービスアカウントを actor にして、キー無しで保存した Renovate の PR を自分の作ったタスクに紐づけるのに使う。
// ロック順は LinkByURL と同じ(ワークスペース(FOR SHARE)→ タスク(FOR SHARE)→ プルリクエストの行(FOR UPDATE))。
func (s *Service) LinkStored(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, repo github.RepositoryID, number int) (bool, error) {
	if err := s.requireApps(); err != nil {
		return false, err
	}
	var created bool
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		created = false
		ps, err := s.writableTask(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		p, err := s.repo.FindPullRequestForUpdate(ctx, ws, repo, number)
		if err != nil {
			return err
		}
		created, err = s.attach(ctx, ws, ps, id, p)
		return err
	})
	if err != nil {
		return false, err
	}
	return created, nil
}

// attach は押さえたプルリクエスト p を、ps の行為者としてタスク id に閉じる種類で紐づけ、新しく紐づけたかを返す。手で外した
// 印は消す。新しく紐づけたときは、紐づけの履歴と作成の出来事(openForLink)を書き、PR にコメントがあるか PR が開いて
// いれば、コメントの書き直しの依頼を積む。
func (s *Service) attach(ctx context.Context, ws workspace.ID, ps access.ProjectScope, id task.ID, p github.PullRequest) (bool, error) {
	if err := s.repo.ClearUnlink(ctx, id, p.ID); err != nil {
		return false, err
	}
	by := activity.ByPrincipal(ps.Workspace().Principal())
	created, err := s.repo.Link(ctx, ws, id, p.ID, by.Kind, github.LinkCloses)
	if err != nil || !created {
		return false, err
	}
	ref := activity.PullRequestRef{Repository: p.RepositoryName, Number: p.Number, URL: p.URL}
	if err := s.tasks.RecordPullRequestLink(ctx, ps, by, id, ref, true); err != nil {
		return false, err
	}
	if err := s.openForLink(ctx, ws, ps, id, p); err != nil {
		return false, err
	}
	if err := s.requestComment(ctx, ws, p, p.CommentID != 0 || p.State.IsOpen()); err != nil {
		return false, err
	}
	return true, nil
}

// openForLink は、タスク id に新しく紐づけたプルリクエスト p がレビューを求められる状態なら、作成の出来事を書き、
// 作成を知らせた印を保存する。
func (s *Service) openForLink(ctx context.Context, ws workspace.ID, ps access.ProjectScope, id task.ID, p github.PullRequest) error {
	next, oc := p.OpenedForLink()
	if len(oc) == 0 {
		return nil
	}
	if next != p {
		if err := s.repo.SavePullRequest(ctx, next); err != nil {
			return err
		}
	}
	return s.tasks.RecordPullRequestOccurrence(ctx, ws, project.ID(ps.ProjectID()), id, occurrence.KindPullRequestOpened, "")
}

// requestComment は、紐づけを変えたプルリクエスト p のコメントの書き直しの依頼を、write なら積む。write でなくても、
// 積まれた依頼があれば時刻を今に戻す(最初のコメントを書いている最中なら、書き終えた後にもう一度書き直させる)。
func (s *Service) requestComment(ctx context.Context, ws workspace.ID, p github.PullRequest, write bool) error {
	if write {
		return s.repo.RequestComment(ctx, ws, p.ID, s.now())
	}
	return s.repo.TouchCommentRequest(ctx, p.ID, s.now())
}

// Unlink はタスク id からプルリクエスト pr を手動で外し(PermTaskWrite)、外した印を書く(以後、取り込みは紐づけ
// 直さない)。PR にコメントがあれば、コメントの書き直しの依頼を積む(無くても、積まれた依頼があれば時刻を
// 今に戻す)。紐づいていなければ ErrNotFound。連携が無効なら ErrNotFound。
func (s *Service) Unlink(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, pr github.PullRequestID) error {
	if err := s.requireApps(); err != nil {
		return err
	}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.writableTask(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		v, err := s.find(ctx, ps, id, pr)
		if err != nil {
			return err
		}
		p, err := s.repo.FindPullRequestForUpdate(ctx, ws, v.PullRequest.Repository, v.PullRequest.Number)
		if err != nil {
			return err
		}
		removed, err := s.repo.Unlink(ctx, ps, id, pr)
		if err != nil {
			return err
		}
		if !removed {
			return fmt.Errorf("%w: pull request is not linked to the task", domain.ErrNotFound)
		}
		if err := s.requestComment(ctx, ws, p, p.CommentID != 0); err != nil {
			return err
		}
		v = s.named(v)
		ref := activity.PullRequestRef{Repository: v.PullRequest.RepositoryName, Number: v.PullRequest.Number, URL: v.PullRequest.URL}
		return s.tasks.RecordPullRequestLink(ctx, ps, activity.ByPrincipal(ps.Workspace().Principal()), id, ref, false)
	})
}

// writableTask はタスク id を押さえ、書ける(PermTaskWrite)ことを確かめたスコープを返す。
func (s *Service) writableTask(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) (access.ProjectScope, error) {
	ps, _, err := s.tasks.LockShared(ctx, actor, ws, id)
	if err != nil {
		return access.ProjectScope{}, err
	}
	if err := ps.Require(access.PermTaskWrite); err != nil {
		return access.ProjectScope{}, err
	}
	return ps, nil
}

// find はタスク id に紐づいたプルリクエスト pr を返す。紐づいていなければ ErrNotFound。
func (s *Service) find(ctx context.Context, ps access.ProjectScope, id task.ID, pr github.PullRequestID) (PullRequestView, error) {
	vs, err := s.repo.TaskPullRequests(ctx, ps, id)
	if err != nil {
		return PullRequestView{}, err
	}
	for _, v := range vs {
		if v.PullRequest.ID == pr {
			return v, nil
		}
	}
	return PullRequestView{}, fmt.Errorf("%w: pull request is not linked to the task", domain.ErrNotFound)
}

// named は、リポジトリの名前の無いプルリクエスト(配信に repository.full_name が無かったもの)に、URL から owner/repo の
// 名前を入れる。
func (s *Service) named(v PullRequestView) PullRequestView {
	return namedFrom(s.webURL(), v)
}

// namedFrom は名前の無い行の名前を、webURL(GitHub の Web の URL)の上の PR の URL から出す。
func namedFrom(webURL string, v PullRequestView) PullRequestView {
	if v.PullRequest.RepositoryName != "" {
		return v
	}
	if name, _, err := github.ParsePullRequestURL(webURL, v.PullRequest.URL); err == nil {
		v.PullRequest.RepositoryName = name
	}
	return v
}
