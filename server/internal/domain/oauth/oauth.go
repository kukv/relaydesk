// Package oauth は relaydesk 自身が持つ OAuth 2.1 の認可サーバ(MCP 用)のドメインモデル。公開クライアント・PKCE(S256)と、
// Claude のアプリ(claude.ai)か loopback の戻り先だけを扱う。クライアント・認可の申請・認可コード・接続(利用者 × クライアント)・トークンを表す。
// どれもワークスペースに属さない(利用者に属する)。
package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// 寿命。
const (
	RequestLifetime      = 10 * time.Minute
	CodeLifetime         = 5 * time.Minute
	AccessTokenLifetime  = time.Hour
	RefreshTokenLifetime = 90 * 24 * time.Hour
	// RefreshReuseGrace は、使ったリフレッシュトークンの再提示を同時のリフレッシュの競合と見なして接続を切らない猶予。
	RefreshReuseGrace = 30 * time.Second
	// touchInterval は接続の最後に使った日時を書き直す最短の間隔。
	touchInterval = time.Minute
)

// 秘密(認可コード・トークン)の接頭辞。後ろに 32 バイトの乱数の base64url が付く。
const (
	codePrefix    = "rdk_code_"
	accessPrefix  = "rdk_at_"
	refreshPrefix = "rdk_rt_"
	secretBytes   = 32
)

var (
	// ErrInvalidRedirect は client_id か redirect_uri が不正なこと。戻り先へは飛ばさない(オープンリダイレクトにしない)。
	ErrInvalidRedirect = fmt.Errorf("%w: invalid client_id or redirect_uri", domain.ErrValidation)
	// ErrInvalidClient はトークンのエンドポイントの invalid_client(RFC 6749 §5.2)。client_id が不正・未登録。
	ErrInvalidClient = fmt.Errorf("%w: invalid_client", domain.ErrValidation)
	// ErrInvalidTarget は resource が受け付けるリソースでないこと(RFC 8707 §2 の invalid_target)。
	ErrInvalidTarget = fmt.Errorf("%w: invalid_target", domain.ErrValidation)
	// ErrInvalidGrant はトークンのエンドポイントの invalid_grant(RFC 6749 §5.2)。
	ErrInvalidGrant = fmt.Errorf("%w: invalid_grant", domain.ErrValidation)
	// ErrReplayed は使用済みの認可コード・リフレッシュトークンの再提示(リフレッシュトークンは使ってから
	// RefreshReuseGrace より後)。ErrInvalidGrant でもある。漏れた秘密が使われたと見なし、呼び出し元はその接続を切る。
	ErrReplayed = fmt.Errorf("%w: replayed", ErrInvalidGrant)
)

// AuthorizeError は認可のリクエストの不正のうち、戻り先へ error を返すもの(RFC 6749 §4.1.2.1)。
// 戻り先そのものが不正なときはこれではなく ErrInvalidRedirect を返す。
type AuthorizeError struct {
	Code, Description, RedirectURI, State string
}

func (e AuthorizeError) Error() string {
	return fmt.Sprintf("authorize: %s: %s", e.Code, e.Description)
}

// Unwrap は ErrValidation として扱えるようにする。
func (e AuthorizeError) Unwrap() error { return domain.ErrValidation }

// Location は error・error_description・state を付けた戻り先の URL を返す。
func (e AuthorizeError) Location() string {
	return withParams(e.RedirectURI, url.Values{"error": {e.Code}, "error_description": {e.Description}}, e.State)
}

// withParams は raw(検証済みの戻り先)の query に params と state を足した URL を返す。もとの query は残す。
func withParams(raw string, params url.Values, state string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for k, vs := range params {
		q[k] = vs
	}
	if state != "" {
		q.Set("state", state)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// SecretHash は秘密(認可コード・トークン)の SHA-256。DB には平文ではなくこれだけを置く。
type SecretHash [sha256.Size]byte

func hashSecret(s string) SecretHash { return sha256.Sum256([]byte(s)) }

// ParseSecretHash は DB に置いたハッシュのバイト列を戻す。
func ParseSecretHash(b []byte) (SecretHash, error) {
	var h SecretHash
	if len(b) != len(h) {
		return SecretHash{}, fmt.Errorf("%w: invalid secret hash", domain.ErrValidation)
	}
	copy(h[:], b)
	return h, nil
}

// newSecret は prefix + 32 バイトの乱数(base64url)の秘密と、そのハッシュを返す。
func newSecret(rnd io.Reader, prefix string) (string, SecretHash, error) {
	b := make([]byte, secretBytes)
	if _, err := io.ReadFull(rnd, b); err != nil {
		return "", SecretHash{}, fmt.Errorf("read random: %w", err)
	}
	s := prefix + base64.RawURLEncoding.EncodeToString(b)
	return s, hashSecret(s), nil
}

// parseSecret は raw が prefix で始まればそのハッシュを返す。
func parseSecret(raw, prefix string) (SecretHash, bool) {
	if !strings.HasPrefix(raw, prefix) || len(raw) == len(prefix) {
		return SecretHash{}, false
	}
	return hashSecret(raw), true
}
