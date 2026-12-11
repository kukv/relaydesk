// Package auth は IdP が発行した JWT を JWKS で検証する。
package auth

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jwx-go/jwkfetch/v4"
	"github.com/lestrrat-go/httprc/v3"
	"github.com/lestrrat-go/jwx/v4/jwa"
	"github.com/lestrrat-go/jwx/v4/jwk"
	"github.com/lestrrat-go/jwx/v4/jws"
	"github.com/lestrrat-go/jwx/v4/jwt"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

const (
	jwksMinRefreshInterval = time.Hour
	acceptableSkew         = 30 * time.Second
	// 未知 kid による強制再取得の最小間隔(約 10 回/分)。
	forcedRefreshInterval = 6 * time.Second
)

// ErrInvalidToken は検証に失敗したトークン(署名・期限・iss/aud・sub など)を表す。
// domain.ErrUnauthenticated をラップするので、上位層は infra に依存せず判定できる。
var ErrInvalidToken = fmt.Errorf("invalid token: %w", domain.ErrUnauthenticated)

// Verifier は JWKS をキャッシュして RS256 の JWT を検証する。
type Verifier struct {
	cache    *jwkfetch.Cache
	jwksURL  string
	issuer   string
	audience string

	mu          sync.Mutex
	lastRefresh time.Time
}

// NewVerifier は JWKS を登録して初回取得まで行う。取得に失敗したらエラーを返す。
// ctx はバックグラウンドの JWKS 更新処理の寿命を決めるため、プロセス寿命の context を渡すこと。
func NewVerifier(ctx context.Context, jwksURL, issuer, audience string) (*Verifier, error) {
	cache, err := jwkfetch.NewCache(ctx, httprc.NewClient())
	if err != nil {
		return nil, fmt.Errorf("create jwks cache: %w", err)
	}
	if err := cache.Register(ctx, jwksURL, jwkfetch.WithMinInterval(jwksMinRefreshInterval)); err != nil {
		return nil, fmt.Errorf("register jwks %q: %w", jwksURL, err)
	}
	return &Verifier{cache: cache, jwksURL: jwksURL, issuer: issuer, audience: audience}, nil
}

// Verify はトークンを検証して sub を返す。失敗は ErrInvalidToken をラップする。
func (v *Verifier) Verify(ctx context.Context, rawToken string) (user.AuthSubject, error) {
	// JWKS 側の alg 有無に依存しないよう、ヘッダの alg / kid を自前で確認して RS256 を固定する。
	msg, err := jws.Parse([]byte(rawToken))
	if err != nil {
		return user.AuthSubject{}, invalid("parse: %v", err)
	}
	sigs := msg.Signatures()
	if len(sigs) != 1 {
		return user.AuthSubject{}, invalid("unexpected signature count %d", len(sigs))
	}
	hdr := sigs[0].ProtectedHeaders()
	if alg, ok := hdr.Algorithm(); !ok || alg != jwa.RS256() {
		return user.AuthSubject{}, invalid("unsupported alg %v", alg)
	}
	kid, ok := hdr.KeyID()
	if !ok || kid == "" {
		return user.AuthSubject{}, invalid("missing kid")
	}

	set, err := v.cache.Lookup(ctx, v.jwksURL)
	if err != nil {
		return user.AuthSubject{}, fmt.Errorf("lookup jwks: %w", err)
	}
	key, ok := set.LookupKeyID(kid)
	if !ok {
		// 鍵ローテーション直後の可能性があるため、レート制限付きで 1 回だけ再取得して引き直す。
		set, err = v.refreshOnMiss(ctx)
		if err != nil {
			return user.AuthSubject{}, fmt.Errorf("refresh jwks: %w", err)
		}
		if key, ok = set.LookupKeyID(kid); !ok {
			return user.AuthSubject{}, invalid("unknown kid %q", kid)
		}
	}

	tok, err := jwt.Parse([]byte(rawToken),
		jwt.WithKey(jwa.RS256(), key),
		jwt.WithValidate(true),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(v.audience),
		jwt.WithAcceptableSkew(acceptableSkew),
		jwt.WithRequiredClaim(jwt.ExpirationKey),
	)
	if err != nil {
		return user.AuthSubject{}, invalid("%v", err)
	}

	sub, ok := tok.Subject()
	if !ok {
		return user.AuthSubject{}, invalid("missing sub")
	}
	subject, err := user.NewAuthSubject(sub)
	if err != nil {
		return user.AuthSubject{}, invalid("%v", err)
	}
	return subject, nil
}

// refreshOnMiss は forcedRefreshInterval 以内に再取得済みなら再取得せずキャッシュを返す。
func (v *Verifier) refreshOnMiss(ctx context.Context) (jwk.Set, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if time.Since(v.lastRefresh) < forcedRefreshInterval {
		return v.cache.Lookup(ctx, v.jwksURL)
	}
	v.lastRefresh = time.Now()
	return v.cache.Refresh(ctx, v.jwksURL)
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidToken, fmt.Sprintf(format, args...))
}
