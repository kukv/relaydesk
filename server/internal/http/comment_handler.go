package httpapi

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	appcomment "github.com/kukv/relaydesk/server/internal/app/comment"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
	"github.com/kukv/relaydesk/server/internal/http/listbudget"
)

// CommentManager はコメントのユースケース。メンバーでない人の操作と、見られないプロジェクトのタスクのコメントの操作は
// 実装側が ErrNotFound にする。
type CommentManager interface {
	List(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, page appcomment.PageRequest) (appcomment.Page, error)
	Create(ctx context.Context, actor user.ID, ws workspace.ID, id task.ID, parent comment.ID, hasParent bool, body comment.Body, overrides map[agent.ID]agentrun.Override) (appcomment.CommentRecord, error)
	Edit(ctx context.Context, actor user.ID, ws workspace.ID, id comment.ID, body comment.Body) (appcomment.CommentRecord, error)
	Delete(ctx context.Context, actor user.ID, ws workspace.ID, id comment.ID) error
}

func (h *Handler) ListTaskComments(ctx context.Context, req api.ListTaskCommentsRequestObject) (api.ListTaskCommentsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	page, err := toCommentPageRequest(req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	res, err := h.comments.List(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), page)
	if err != nil {
		return nil, err
	}
	items := make([]api.Comment, 0, len(res.Items))
	for _, r := range res.Items {
		items = append(items, toAPIComment(r))
	}
	n, err := listbudget.FitLatest(items, commentListBudget)
	if err != nil {
		return nil, err
	}
	out := api.ListTaskComments200JSONResponse{Body: items[len(items)-n:]}
	if next := res.Latest(n).Next(); !next.IsZero() {
		cursor := next.String()
		out.Headers.XNextCursor = &cursor
	}
	return out, nil
}

// commentListBudget はコメントの一覧の 1 回の応答に入れるコメントのバイト数の上限。
const commentListBudget = 1 << 20

func toCommentPageRequest(cursor *string, limit *int) (appcomment.PageRequest, error) {
	var page appcomment.PageRequest
	var err error
	if cursor != nil {
		if page.Before, err = comment.ParseCursor(*cursor); err != nil {
			return appcomment.PageRequest{}, err
		}
	}
	if limit != nil {
		if page.Size, err = task.NewPageSize(*limit); err != nil {
			return appcomment.PageRequest{}, err
		}
	}
	return page, nil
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
	overrides, err := toAgentOverrides(req.Body.AgentOptions)
	if err != nil {
		return nil, err
	}
	var parent comment.ID
	if req.Body.ParentId != nil {
		parent = comment.ID(*req.Body.ParentId)
	}
	r, err := h.comments.Create(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), parent, req.Body.ParentId != nil, body, overrides)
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

// maxAgentOptions はコメント 1 件で送れるエージェントごとの指定の数の上限(openapi の maxItems)。
const maxAgentOptions = 20

// toAgentOverrides はエージェントごとの指定を、エージェントの ID の map にする。省略した項目はゼロ値(指定なし)のまま。
// 不正な値・同じエージェントの指定の重複・上限を超えた数は ErrValidation。
func toAgentOverrides(opts *[]api.AgentMentionOption) (map[agent.ID]agentrun.Override, error) {
	if opts == nil {
		return nil, nil
	}
	if len(*opts) > maxAgentOptions {
		return nil, fmt.Errorf("%w: too many agent options", domain.ErrValidation)
	}
	out := make(map[agent.ID]agentrun.Override, len(*opts))
	for _, o := range *opts {
		id := agent.ID(o.AgentId)
		if _, dup := out[id]; dup {
			return nil, fmt.Errorf("%w: duplicate agent option %s", domain.ErrValidation, id)
		}
		var v agentrun.Override
		var err error
		if o.Model != nil {
			if v.Model, err = agent.ParseModel(string(*o.Model)); err != nil {
				return nil, err
			}
		}
		if o.Effort != nil {
			if v.Effort, err = agent.ParseEffort(string(*o.Effort)); err != nil {
				return nil, err
			}
		}
		if o.Mode != nil {
			if v.Mode, err = agentrun.ParseMode(string(*o.Mode)); err != nil {
				return nil, err
			}
		}
		out[id] = v
	}
	return out, nil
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
