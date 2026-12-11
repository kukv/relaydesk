// Package httpapi は REST API の HTTP ハンドラ・認証ミドルウェア・SPA 配信を提供する。
package httpapi

import (
	"context"
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// Handler は api.StrictServerInterface の実装。エラーは返して WriteError に変換させる。
type Handler struct {
	profiles ProfileFetcher
	users    UserSyncer
	admins   SystemAdminManager
}

// UserSyncer は userinfo の属性で利用者を登録・更新する。
type UserSyncer interface {
	SyncSession(ctx context.Context, sub user.AuthSubject, p user.Profile) (user.User, error)
}

// SystemAdminManager はシステム管理者の一覧・追加・削除。権限の確認は実装側が行う。
type SystemAdminManager interface {
	ListSystemAdmins(ctx context.Context, actor user.ID) ([]user.User, error)
	AddSystemAdmin(ctx context.Context, actor user.ID, email user.Email) (user.User, error)
	RemoveSystemAdmin(ctx context.Context, actor, target user.ID) error
}

var _ api.StrictServerInterface = (*Handler)(nil)

// NewHandler は strict handler でラップし、エラーを WriteError に流す ServerInterface を返す。
func NewHandler(profiles ProfileFetcher, users UserSyncer, admins SystemAdminManager) api.ServerInterface {
	return api.NewStrictHandlerWithOptions(&Handler{profiles: profiles, users: users, admins: admins}, nil, api.StrictGinServerOptions{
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
	return api.GetMe200JSONResponse(toAPIMe(me)), nil
}

// PostSession は未登録でも呼べる。userinfo を引いて登録・更新する(RequireRegistered は呼ばない)。
func (h *Handler) PostSession(ctx context.Context, _ api.PostSessionRequestObject) (api.PostSessionResponseObject, error) {
	s := SessionFrom(ctx)
	profile, err := h.profiles.Fetch(ctx, s.rawToken, s.Subject)
	if err != nil {
		return nil, err
	}
	u, err := h.users.SyncSession(ctx, s.Subject, profile)
	if err != nil {
		return nil, err
	}
	return api.PostSession200JSONResponse(toAPIMe(u)), nil
}

func toAPIMe(u user.User) api.Me {
	me := api.Me{
		Id:            uuid.UUID(u.ID),
		DisplayName:   u.Profile.DisplayName.String(),
		EmailVerified: u.Profile.EmailVerified,
		SystemAdmin:   u.SystemAdmin,
	}
	if u.Profile.HasEmail {
		e := u.Profile.Email.String()
		me.Email = &e
	}
	return me
}
