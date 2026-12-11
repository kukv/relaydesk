package appsearch

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/search"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const (
	resultLimit  = 50
	excerptWidth = 40
)

// Result は検索結果。タスクとコメントをそれぞれ 50 件まで持つ。
type Result struct {
	Tasks    []TaskHit
	Comments []CommentResult
}

// CommentResult はコメントの当たりに、本文のうち一致した周りの抜粋を付けたもの。
type CommentResult struct {
	CommentHit
	Excerpt string
}

// Service はワークスペースの中のキーワード検索。ワークスペースのメンバーなら使え、見られないプロジェクトの
// タスクとそのコメントは結果に出ない。
type Service struct {
	repo   Repository
	scopes Scoper
}

func NewService(repo Repository, scopes Scoper) *Service {
	return &Service{repo: repo, scopes: scopes}
}

// Search は ws の中でタスク(タイトルと本文)とコメントを q で引く。メンバーでなければ ErrNotFound。
func (s *Service) Search(ctx context.Context, actor user.ID, ws workspace.ID, q search.Query) (Result, error) {
	scope, err := s.scopes.Scope(ctx, actor, ws)
	if err != nil {
		return Result{}, err
	}
	tasks, err := s.repo.Tasks(ctx, scope, q, resultLimit)
	if err != nil {
		return Result{}, err
	}
	hits, err := s.repo.Comments(ctx, scope, q, resultLimit)
	if err != nil {
		return Result{}, err
	}
	comments := make([]CommentResult, 0, len(hits))
	for _, h := range hits {
		comments = append(comments, CommentResult{CommentHit: h, Excerpt: search.Excerpt(h.Body.String(), q, excerptWidth)})
	}
	return Result{Tasks: tasks, Comments: comments}, nil
}
