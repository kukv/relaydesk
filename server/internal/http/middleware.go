package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// TokenVerifier は Bearer トークンを検証して subject を返す。
type TokenVerifier interface {
	Verify(ctx context.Context, raw string) (user.AuthSubject, error)
}

// ProfileFetcher は Bearer トークンで IdP の userinfo を引き、want と sub が一致する属性を返す。
type ProfileFetcher interface {
	Fetch(ctx context.Context, raw string, want user.AuthSubject) (user.Profile, error)
}

// UserResolver は IdP の subject から登録済みの利用者を引く。未登録なら domain.ErrNotFound を返す。
type UserResolver interface {
	Resolve(ctx context.Context, sub user.AuthSubject) (user.User, error)
}

// Session は認証済みリクエストの利用者状態。Registered が false なら User は零値。
type Session struct {
	Subject    user.AuthSubject
	User       user.User
	Registered bool
	// rawToken は userinfo の取得に使う Bearer トークン。ログや応答に出さない。
	rawToken string
}

type sessionKey struct{}

// SessionFrom は Authenticate が格納した Session を返す。なければ零値。
// strict handler には *gin.Context が渡るが、ContextWithFallback によりリクエストの context を引ける。
func SessionFrom(ctx context.Context) Session {
	s, _ := ctx.Value(sessionKey{}).(Session)
	return s
}

// RequireRegistered は登録済み利用者を返す。未登録なら errNotRegistered を返す。
func RequireRegistered(ctx context.Context) (user.User, error) {
	s := SessionFrom(ctx)
	if !s.Registered {
		return user.User{}, errNotRegistered
	}
	return s.User, nil
}

// Authenticate は Bearer トークンを検証し、利用者を解決して Session をリクエスト context に格納する。
// 利用者の検索が ErrNotFound 以外で失敗した場合は 500 とし、未登録扱いにはしない。
// 無効の利用者は 403(code account_disabled)で打ち切る。
func Authenticate(v TokenVerifier, users UserResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			WriteError(c, fmt.Errorf("%w: missing bearer token", domain.ErrUnauthenticated))
			return
		}
		sub, err := v.Verify(c.Request.Context(), raw)
		if err != nil {
			WriteError(c, err)
			return
		}
		s := Session{Subject: sub, rawToken: raw}
		u, err := users.Resolve(c.Request.Context(), sub)
		switch {
		case err == nil && u.Disabled():
			WriteError(c, errAccountDisabled)
			return
		case err == nil:
			s.User, s.Registered = u, true
		case errors.Is(err, domain.ErrNotFound):
			// 未登録として続行する。
		default:
			WriteError(c, fmt.Errorf("resolve user: %w", err))
			return
		}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), sessionKey{}, s))
		c.Next()
	}
}

func bearerToken(header string) (string, bool) {
	scheme, value, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	value = strings.TrimSpace(value)
	return value, value != ""
}

// AccessLog はリクエストごとに method・path・status・latency を slog に出す。/healthz は除く。
func AccessLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.URL.Path == "/healthz" {
			c.Next()
			return
		}
		start := time.Now()
		c.Next()
		slog.InfoContext(c.Request.Context(), "access",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"latency", time.Since(start),
		)
	}
}
