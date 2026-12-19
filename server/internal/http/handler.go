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
	profiles      ProfileFetcher
	users         UserSyncer
	admins        SystemAdminManager
	workspaces    WorkspaceManager
	teams         TeamManager
	statuses      StatusManager
	labels        LabelManager
	projects      ProjectManager
	properties    PropertyManager
	tasks         TaskManager
	comments      CommentManager
	notifications NotificationManager
	attachments   AttachmentManager
	search        SearchManager
	rules         RuleManager
	github        GitHubManager
	agents        AgentManager
	agentRuns     AgentRunManager
	workRepos     WorkRepoManager
	autofix       AutofixManager
	oauthApps     OAuthManager
}

// HandlerDeps は Handler が使うユースケース。使わないテストでは nil のままでよい。
type HandlerDeps struct {
	Profiles      ProfileFetcher
	Users         UserSyncer
	Admins        SystemAdminManager
	Workspaces    WorkspaceManager
	Teams         TeamManager
	Statuses      StatusManager
	Labels        LabelManager
	Projects      ProjectManager
	Properties    PropertyManager
	Tasks         TaskManager
	Comments      CommentManager
	Notifications NotificationManager
	Attachments   AttachmentManager
	Search        SearchManager
	Rules         RuleManager
	GitHub        GitHubManager
	Agents        AgentManager
	AgentRuns     AgentRunManager
	WorkRepos     WorkRepoManager
	Autofix       AutofixManager
	// OAuth は承認・接続の REST。nil(server に MCP_URL が無く OAuth が無効)なら、どれも 404 を返す。
	OAuth OAuthManager
}

// UserSyncer は userinfo の属性で利用者を登録・更新する。
type UserSyncer interface {
	SyncSession(ctx context.Context, sub user.AuthSubject, p user.Profile) (user.User, error)
}

// SystemAdminManager はシステム管理者の一覧・追加・削除と、利用者の無効化・有効化。権限の確認は実装側が行う。
type SystemAdminManager interface {
	ListSystemAdmins(ctx context.Context, actor user.ID) ([]user.User, error)
	AddSystemAdmin(ctx context.Context, actor user.ID, email user.Email) (user.User, error)
	RemoveSystemAdmin(ctx context.Context, actor, target user.ID) error
	ListDisabledUsers(ctx context.Context, actor user.ID) ([]user.User, error)
	DisableUser(ctx context.Context, actor user.ID, email user.Email) (user.User, error)
	EnableUser(ctx context.Context, actor, target user.ID) (user.User, error)
}

var _ api.StrictServerInterface = (*Handler)(nil)

// NewHandler は strict handler でラップし、エラーを WriteError に流す ServerInterface を返す。
func NewHandler(d HandlerDeps) api.ServerInterface {
	h := &Handler{
		profiles:      d.Profiles,
		users:         d.Users,
		admins:        d.Admins,
		workspaces:    d.Workspaces,
		teams:         d.Teams,
		statuses:      d.Statuses,
		labels:        d.Labels,
		projects:      d.Projects,
		properties:    d.Properties,
		tasks:         d.Tasks,
		comments:      d.Comments,
		notifications: d.Notifications,
		attachments:   d.Attachments,
		search:        d.Search,
		rules:         d.Rules,
		github:        d.GitHub,
		agents:        d.Agents,
		agentRuns:     d.AgentRuns,
		workRepos:     d.WorkRepos,
		autofix:       d.Autofix,
		oauthApps:     d.OAuth,
	}
	return api.NewStrictHandlerWithOptions(h, []api.StrictMiddlewareFunc{detachContext}, api.StrictGinServerOptions{
		RequestErrorHandlerFunc: func(c *gin.Context, err error) {
			WriteError(c, fmt.Errorf("%w: invalid request: %v", domain.ErrValidation, err))
		},
		HandlerErrorFunc:         WriteError,
		ResponseErrorHandlerFunc: WriteError,
	})
}

// detachContext は handler にプールされない *gin.Context のコピーを渡す。database/sql は渡された ctx の
// Done() を別の goroutine で見続けるため、元の *gin.Context を渡すと、gin が次のリクエストに使い回したときに
// データ競合になる。コピーも ContextWithFallback でリクエストの context(Session・切断)に委譲する。
func detachContext(f api.StrictHandlerFunc, _ string) api.StrictHandlerFunc {
	return func(c *gin.Context, req any) (any, error) {
		return f(c.Copy(), req)
	}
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
