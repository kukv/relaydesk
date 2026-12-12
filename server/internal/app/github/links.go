package appgithub

import (
	"context"
	"errors"
	"fmt"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// errSavedConcurrently は、手動の紐づけが API から読んだプルリクエストを保存しようとしたら、取り込みが先に同じ
// プルリクエストを保存していたこと。トランザクションは中断しているので、開き直して保存済みの行を読む。
var errSavedConcurrently = errors.New("pull request was saved concurrently")

// TaskPullRequests はタスク id に紐づいたプルリクエストを返す(タスクを見られる人)。紐づいた他のタスクは返さない。
// 連携が無効なら ErrNotFound。
func (s *Service) TaskPullRequests(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]PullRequestView, error) {
	if err := s.requireApps(); err != nil {
		return nil, err
	}
	var out []PullRequestView
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, _, err := s.tasks.LockShared(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if err := ps.Require(access.PermProjectRead); err != nil {
			return err
		}
		out, err = s.repo.TaskPullRequests(ctx, ps, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i] = s.named(out[i])
	}
	return out, nil
}

// LinkByURL はプルリクエストを URL で手動でタスク id に紐づけ(PermTaskWrite)、そのプルリクエストと、新しく
// 紐づけたかを返す。URL の形が違う・ワークスペースのリポジトリでない・GitHub に無いプルリクエストは ErrValidation。
// 手で外した印があれば消す。すでに紐づいていれば何もしない(履歴も書かない)。出来事は作らない。
//
// 書けることとリポジトリを確かめてから、保存していないプルリクエストだけをトランザクションの外で API から読む。
// 保存するときは変化を出さない(基準線)。ロック順は、ワークスペース(FOR SHARE)→ タスク(FOR SHARE)→
// プルリクエストの行(FOR UPDATE)。
func (s *Service) LinkByURL(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, rawURL string) (PullRequestView, bool, error) {
	if err := s.requireApps(); err != nil {
		return PullRequestView{}, false, err
	}
	var repo github.Repository
	var number int
	stored := false
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		ps, err := s.writableTask(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		if repo, number, err = s.repositoryOf(ctx, ps, rawURL); err != nil {
			return err
		}
		_, err = s.repo.FindPullRequestForUpdate(ctx, repo.ID, number)
		stored = err == nil
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return PullRequestView{}, false, err
	}
	var obs github.PullRequestObservation
	if !stored {
		api, _, err := s.apiFor(ctx, ws)
		if err != nil {
			return PullRequestView{}, false, err
		}
		obs, err = api.PullRequest(ctx, int64(repo.Installation), repo, number)
		if errors.Is(err, domain.ErrNotFound) {
			return PullRequestView{}, false, fmt.Errorf("%w: unknown pull request %s#%d", domain.ErrValidation, repo.FullName, number)
		}
		if err != nil {
			return PullRequestView{}, false, err
		}
	}

	var view PullRequestView
	var created bool
	link := func(ctx context.Context) error {
		view, created = PullRequestView{}, false
		ps, err := s.writableTask(ctx, actor, ws, id)
		if err != nil {
			return err
		}
		p, err := s.repo.FindPullRequestForUpdate(ctx, repo.ID, number)
		if errors.Is(err, domain.ErrNotFound) && !stored {
			p, _ = github.NewPullRequest(ws, obs, false)
			if err = s.repo.SavePullRequest(ctx, p); errors.Is(err, domain.ErrConflict) {
				return fmt.Errorf("%w: %w", errSavedConcurrently, err)
			}
		}
		if err != nil {
			return err
		}
		if p.WorkspaceID != ws {
			return fmt.Errorf("%w: unknown pull request %s#%d", domain.ErrValidation, repo.FullName, number)
		}
		if err := s.repo.ClearUnlink(ctx, id, p.ID); err != nil {
			return err
		}
		by := activity.ByPrincipal(ps.Workspace().Principal())
		if created, err = s.repo.Link(ctx, ws, id, p.ID, by.Kind); err != nil {
			return err
		}
		if created {
			ref := activity.PullRequestRef{Repository: repo.FullName, Number: p.Number, URL: p.URL}
			if err := s.tasks.RecordPullRequestLink(ctx, ps, by, id, ref, true); err != nil {
				return err
			}
		}
		view, err = s.find(ctx, ps, id, p.ID)
		return err
	}
	err = s.tx.InTx(ctx, link)
	if errors.Is(err, errSavedConcurrently) {
		// 取り込みが先に保存した行を読み直して紐づける。
		stored = true
		err = s.tx.InTx(ctx, link)
	}
	if err != nil {
		return PullRequestView{}, false, err
	}
	return s.named(view), created, nil
}

// Unlink はタスク id からプルリクエスト pr を手動で外し(PermTaskWrite)、外した印を書く(以後、取り込みは紐づけ
// 直さない)。紐づいていなければ ErrNotFound。連携が無効なら ErrNotFound。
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
		if _, err := s.repo.FindPullRequestForUpdate(ctx, v.PullRequest.Repository, v.PullRequest.Number); err != nil {
			return err
		}
		removed, err := s.repo.Unlink(ctx, ps, id, pr)
		if err != nil {
			return err
		}
		if !removed {
			return fmt.Errorf("%w: pull request is not linked to the task", domain.ErrNotFound)
		}
		v = s.named(v)
		ref := activity.PullRequestRef{Repository: v.Repository.FullName, Number: v.PullRequest.Number, URL: v.PullRequest.URL}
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

// repositoryOf は URL のリポジトリを、スコープのワークスペースのリポジトリから引く。形が違う・無ければ ErrValidation。
func (s *Service) repositoryOf(ctx context.Context, ps access.ProjectScope, rawURL string) (github.Repository, int, error) {
	name, number, err := github.ParsePullRequestURL(s.webURL(), rawURL)
	if err != nil {
		return github.Repository{}, 0, err
	}
	repo, err := s.repo.FindRepositoryByName(ctx, ps.Workspace(), name)
	if errors.Is(err, domain.ErrNotFound) {
		return github.Repository{}, 0, fmt.Errorf("%w: unknown repository %s", domain.ErrValidation, name)
	}
	if err != nil {
		return github.Repository{}, 0, err
	}
	return repo, number, nil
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

// named は、リポジトリを外した後で名前の無いプルリクエストに、URL から owner/repo の名前を入れる。
func (s *Service) named(v PullRequestView) PullRequestView {
	if v.Repository.FullName != "" {
		return v
	}
	if name, _, err := github.ParsePullRequestURL(s.webURL(), v.PullRequest.URL); err == nil {
		v.Repository.FullName = name
	}
	return v
}
