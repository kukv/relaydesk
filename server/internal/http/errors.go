package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/app/realtime"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// errNotRegistered は利用者未登録のセッションで登録必須の操作を行ったことを表す。
var errNotRegistered = errors.New("user is not registered")

// errAccountDisabled は無効の利用者からのリクエストを表す。domain.ErrForbidden を包み、code で区別する。
var errAccountDisabled = fmt.Errorf("%w: account is disabled", domain.ErrForbidden)

const internalMessage = "internal error"

// WriteError は err を {"code","message"} 形式のレスポンスに変換して書き、リクエストを打ち切る。
func WriteError(c *gin.Context, err error) {
	status, code, msg := classify(err)
	switch status {
	case http.StatusInternalServerError:
		slog.ErrorContext(c.Request.Context(), "internal error", "error", err, "method", c.Request.Method, "path", c.Request.URL.Path)
	case http.StatusUnauthorized:
		// 原因だけを残す。トークン自体は err に含めないこと。
		slog.InfoContext(c.Request.Context(), "unauthorized", "error", err, "method", c.Request.Method, "path", c.Request.URL.Path)
	}
	c.AbortWithStatusJSON(status, api.Error{Code: code, Message: msg})
}

func classify(err error) (int, api.ErrorCode, string) {
	switch {
	case errors.Is(err, domain.ErrValidation):
		return http.StatusBadRequest, api.ErrorCodeValidation, err.Error()
	case errors.Is(err, errNotRegistered):
		return http.StatusForbidden, api.ErrorCodeNotRegistered, "user is not registered"
	case errors.Is(err, errAccountDisabled):
		return http.StatusForbidden, api.ErrorCodeAccountDisabled, "account is disabled"
	case errors.Is(err, domain.ErrForbidden):
		return http.StatusForbidden, api.ErrorCodeForbidden, "forbidden"
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound, api.ErrorCodeNotFound, "not found"
	case errors.Is(err, domain.ErrConflict):
		return http.StatusConflict, api.ErrorCodeConflict, "conflict"
	case errors.Is(err, realtime.ErrTooManySubscriptions):
		return http.StatusTooManyRequests, api.ErrorCodeTooManyRequests, "too many subscriptions"
	case errors.Is(err, domain.ErrUnauthenticated):
		return http.StatusUnauthorized, api.ErrorCodeUnauthorized, "invalid or missing token"
	default:
		return http.StatusInternalServerError, api.ErrorCodeInternal, internalMessage
	}
}
