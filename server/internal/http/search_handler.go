package httpapi

import (
	"context"

	"github.com/google/uuid"

	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	"github.com/kukv/relaydesk/server/internal/domain/search"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// SearchManager はキーワード検索のユースケース。メンバーでない人は実装側が ErrNotFound にし、見られない
// プロジェクトのタスクとそのコメントは結果に含めない。
type SearchManager interface {
	Search(ctx context.Context, actor user.ID, ws workspace.ID, q search.Query) (appsearch.Result, error)
}

func (h *Handler) SearchWorkspace(ctx context.Context, req api.SearchWorkspaceRequestObject) (api.SearchWorkspaceResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	q, err := search.NewQuery(req.Params.Q)
	if err != nil {
		return nil, err
	}
	res, err := h.search.Search(ctx, actor.ID, workspace.ID(req.WorkspaceId), q)
	if err != nil {
		return nil, err
	}
	out := api.SearchResult{
		Tasks:    make([]api.SearchTaskHit, 0, len(res.Tasks)),
		Comments: make([]api.SearchCommentHit, 0, len(res.Comments)),
	}
	for _, t := range res.Tasks {
		out.Tasks = append(out.Tasks, api.SearchTaskHit{
			Id: uuid.UUID(t.TaskID), ProjectId: uuid.UUID(t.ProjectID), Key: t.Key.String(), Title: t.Title.String(), UpdatedAt: t.UpdatedAt,
		})
	}
	for _, c := range res.Comments {
		out.Comments = append(out.Comments, api.SearchCommentHit{
			Id: uuid.UUID(c.CommentID), TaskId: uuid.UUID(c.TaskID), TaskKey: c.Key.String(), TaskTitle: c.TaskTitle.String(),
			Excerpt: c.Excerpt, CreatedAt: c.CreatedAt,
		})
	}
	return api.SearchWorkspace200JSONResponse(out), nil
}
