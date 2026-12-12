package httpapi

import (
	"context"

	"github.com/google/uuid"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// CommentManager はコメントのユースケース。メンバーでない人の操作と、見られないプロジェクトのタスクのコメントの操作は
// 実装側が ErrNotFound にする。
type CommentManager interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID) ([]appcomment.CommentRecord, error)
	Create(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, parent comment.ID, hasParent bool, body comment.Body) (appcomment.CommentRecord, error)
	Edit(ctx context.Context, actor user.ID, ws workspace.ID, id comment.ID, body comment.Body) (appcomment.CommentRecord, error)
	Delete(ctx context.Context, actor user.ID, ws workspace.ID, id comment.ID) error
}

func (h *Handler) ListTaskComments(ctx context.Context, req api.ListTaskCommentsRequestObject) (api.ListTaskCommentsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.comments.List(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListTaskComments200JSONResponse, 0, len(list))
	for _, r := range list {
		out = append(out, toAPIComment(r))
	}
	return out, nil
}

func (h *Handler) CreateTaskComment(ctx context.Context, req api.CreateTaskCommentRequestObject) (api.CreateTaskCommentResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	body, err := comment.NewBody(req.Body.Body)
	if err != nil {
		return nil, err
	}
	var parent comment.ID
	if req.Body.ParentId != nil {
		parent = comment.ID(*req.Body.ParentId)
	}
	r, err := h.comments.Create(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), parent, req.Body.ParentId != nil, body)
	if err != nil {
		return nil, err
	}
	return api.CreateTaskComment201JSONResponse(toAPIComment(r)), nil
}

func (h *Handler) UpdateComment(ctx context.Context, req api.UpdateCommentRequestObject) (api.UpdateCommentResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	body, err := comment.NewBody(req.Body.Body)
	if err != nil {
		return nil, err
	}
	r, err := h.comments.Edit(ctx, actor.ID, workspace.ID(req.WorkspaceId), comment.ID(req.CommentId), body)
	if err != nil {
		return nil, err
	}
	return api.UpdateComment200JSONResponse(toAPIComment(r)), nil
}

func (h *Handler) DeleteComment(ctx context.Context, req api.DeleteCommentRequestObject) (api.DeleteCommentResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.comments.Delete(ctx, actor.ID, workspace.ID(req.WorkspaceId), comment.ID(req.CommentId)); err != nil {
		return nil, err
	}
	return api.DeleteComment204Response{}, nil
}

// toAPIComment はコメントを、本文から読み取ったメンションを添えて表す(削除済みは本文が空なのでメンションも空)。
// 書いた人は ID だけを返し、表示名は画面がメンバーの一覧から引く。ルールのコメントは author の代わりに ruleId を
// 返し、メンションを読まない。
func toAPIComment(r appcomment.CommentRecord) api.Comment {
	c := r.Comment
	mentions := make([]api.Mention, 0)
	out := api.Comment{
		Id:        uuid.UUID(c.ID),
		TaskId:    uuid.UUID(c.TaskID),
		Body:      c.Body.String(),
		Deleted:   c.Deleted,
		CreatedAt: r.CreatedAt,
	}
	if c.ByRule() {
		rule := c.Rule
		out.RuleId = &rule
	} else {
		author := toAPIPrincipal(c.Author)
		out.Author = &author
		for _, m := range mention.Parse(c.Body.String()) {
			mentions = append(mentions, api.Mention{Kind: api.MentionKind(m.Kind), Id: m.ID})
		}
	}
	out.Mentions = mentions
	if c.HasParent {
		p := uuid.UUID(c.ParentID)
		out.ParentId = &p
	}
	if !c.EditedAt.IsZero() {
		e := c.EditedAt
		out.EditedAt = &e
	}
	return out
}
