// Package httpapi は REST API の HTTP ハンドラ・認証ミドルウェア・SPA 配信を提供する。
package httpapi

import (
	"context"
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// Handler は api.StrictServerInterface の実装。エラーは返して WriteError に変換させる。
type Handler struct{}

var _ api.StrictServerInterface = (*Handler)(nil)

// NewHandler は strict handler でラップし、エラーを WriteError に流す ServerInterface を返す。
func NewHandler() api.ServerInterface {
	return api.NewStrictHandlerWithOptions(&Handler{}, nil, api.StrictGinServerOptions{
		RequestErrorHandlerFunc: func(c *gin.Context, err error) {
			WriteError(c, fmt.Errorf("%w: invalid request: %v", domain.ErrValidation, err))
		},
		HandlerErrorFunc:         WriteError,
		ResponseErrorHandlerFunc: WriteError,
	})
}

func (h *Handler) GetMe(ctx context.Context, _ api.GetMeRequestObject) (api.GetMeResponseObject, error) {
	me, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetMe200JSONResponse{Id: uuid.UUID(me.ID)}, nil
}
