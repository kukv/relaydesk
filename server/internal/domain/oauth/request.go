package oauth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
)

const maxStateLength = 1024

// challengePattern は S256 の code_challenge(SHA-256 の base64url、43 文字)。
var challengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// verifierPattern は code_verifier(RFC 7636 §4.1。unreserved の 43〜128 文字)。
var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

// RequestID は認可の申請の ID。承認画面の URL に載る。
type RequestID uuid.UUID

// NewRequestID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewRequestID() RequestID {
	return RequestID(uuid.Must(uuid.NewV7()))
}

func ParseRequestID(raw string) (RequestID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return RequestID{}, fmt.Errorf("%w: invalid request id", domain.ErrValidation)
	}
	return RequestID(u), nil
}

func (id RequestID) String() string {
	return uuid.UUID(id).String()
}

// CodeChallenge は PKCE の S256 の code_challenge。
type CodeChallenge struct {
	v string
}

func NewCodeChallenge(raw string) (CodeChallenge, error) {
	if !challengePattern.MatchString(raw) {
		return CodeChallenge{}, fmt.Errorf("%w: invalid code challenge", domain.ErrValidation)
	}
	return CodeChallenge{v: raw}, nil
}

func (c CodeChallenge) String() string {
	return c.v
}

// Verify は verifier の SHA-256 の base64url が challenge と一致すれば真(定数時間で比べる)。
func (c CodeChallenge) Verify(verifier string) bool {
	if !verifierPattern.MatchString(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(c.v)) == 1
}

// AuthorizeParams は /oauth/authorize の query。検証前の生の値。Resources は resource の値すべて(送られていなければ空)。
type AuthorizeParams struct {
	ClientID, RedirectURI, ResponseType, CodeChallenge, CodeChallengeMethod, State string
	Resources                                                                      []string
}

// Request は認可の申請。/oauth/authorize で作り、利用者が承認画面で承認・拒否するまで(最長 10 分)残る。1 回限り。
type Request struct {
	ID            RequestID
	Client        ClientID
	RedirectURI   RedirectURI // クライアントが示した戻り先(実際のポート)
	CodeChallenge CodeChallenge
	State         string
	ExpiresAt     time.Time
}

// RequestView は承認画面に出す申請。
type RequestView struct {
	ID           RequestID
	ClientName   ClientName
	RedirectHost string
	Destination  Destination
}

// CanonicalResource は resource(RFC 8707)を比べるための形にする。scheme・host を小文字にし、既定のポート(https の 443・
// http の 80)と末尾の / を 1 つ除く。パスが既定と違うエスケープ(%2F など)を含むなら、パスはそのまま残す(%2F を / と
// 見なして受け入れないため)。絶対 URI でない・fragment を持つなら ErrValidation。
func CanonicalResource(raw string) (string, error) {
	if strings.Contains(raw, "#") {
		return "", fmt.Errorf("%w: resource must not have a fragment", domain.ErrValidation)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Opaque != "" {
		return "", fmt.Errorf("%w: resource must be an absolute uri", domain.ErrValidation)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	if u.RawPath == "" {
		u.Path = strings.TrimSuffix(u.Path, "/")
	}
	return u.String(), nil
}

// SingleResource は要求の resource の値すべて(values)から 1 つを取り出す。送られていなければ空。受け付けるリソースは
// 1 つだけなので、2 つ以上なら(同じ値でも)ErrInvalidTarget。
func SingleResource(values []string) (string, error) {
	switch len(values) {
	case 0:
		return "", nil
	case 1:
		return values[0], nil
	default:
		return "", fmt.Errorf("%w: multiple resources", ErrInvalidTarget)
	}
}

// RequireResource は要求の resource(raw。空なら送られていない)が、受け付けるリソース want と正規化して一致するかを
// 確かめる。送られていなければ通す。一致しない・正規化できなければ ErrInvalidTarget。
func RequireResource(raw, want string) error {
	if raw == "" {
		return nil
	}
	got, err := CanonicalResource(raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidTarget, err)
	}
	if w, err := CanonicalResource(want); err != nil || got != w {
		return fmt.Errorf("%w: unknown resource", ErrInvalidTarget)
	}
	return nil
}

// StartRequest は client への認可のリクエスト p を検証して申請を作る。resource は受け付けるリソース(<MCP の URL>/mcp)で、
// p.Resources は 1 つまでで、正規化して比べる。
// 戻り先が不正なら ErrInvalidRedirect、それ以外の不正は戻り先へ返す AuthorizeError。
func StartRequest(c Client, p AuthorizeParams, resource string, now time.Time) (Request, error) {
	redirect, err := c.ResolveRedirect(p.RedirectURI)
	if err != nil {
		return Request{}, err
	}
	fail := func(code, desc string) (Request, error) {
		return Request{}, AuthorizeError{Code: code, Description: desc, RedirectURI: redirect.String(), State: p.State}
	}
	if p.ResponseType != "code" {
		return fail("unsupported_response_type", "response_type must be code")
	}
	if p.CodeChallengeMethod != "S256" {
		return fail("invalid_request", "code_challenge_method must be S256")
	}
	challenge, err := NewCodeChallenge(p.CodeChallenge)
	if err != nil {
		return fail("invalid_request", "invalid code_challenge")
	}
	if p.State == "" || len(p.State) > maxStateLength {
		return fail("invalid_request", "state is required")
	}
	raw, err := SingleResource(p.Resources)
	if err != nil {
		return fail("invalid_target", "only one resource is supported")
	}
	if err := RequireResource(raw, resource); err != nil {
		return fail("invalid_target", "unknown resource")
	}
	return Request{
		ID: NewRequestID(), Client: c.ID, RedirectURI: redirect, CodeChallenge: challenge, State: p.State,
		ExpiresAt: now.Add(RequestLifetime),
	}, nil
}

func (r Request) live(now time.Time) error {
	if !now.Before(r.ExpiresAt) {
		return fmt.Errorf("%w: authorization request", domain.ErrNotFound)
	}
	return nil
}

// View は承認画面に出す申請を返す。c は申請のクライアント。期限切れなら ErrNotFound。
func (r Request) View(c Client, now time.Time) (RequestView, error) {
	if err := r.live(now); err != nil {
		return RequestView{}, err
	}
	return RequestView{
		ID: r.ID, ClientName: c.Name, RedirectHost: r.RedirectURI.Host(), Destination: r.RedirectURI.Destination(),
	}, nil
}

// Approve は申請を接続 conn で承認し、認可コードを発行する。戻り値は code と state を付けた戻り先と、保存するコード。
// 期限切れなら ErrNotFound。conn は申請のクライアントの接続でなければならない。
func (r Request) Approve(conn Connection, rnd io.Reader, now time.Time) (string, Code, error) {
	if err := r.live(now); err != nil {
		return "", Code{}, err
	}
	if conn.Client != r.Client {
		return "", Code{}, fmt.Errorf("%w: connection of another client", domain.ErrConflict)
	}
	raw, hash, err := newSecret(rnd, codePrefix)
	if err != nil {
		return "", Code{}, err
	}
	code := Code{
		Hash: hash, Connection: conn.ID, RedirectURI: r.RedirectURI, Challenge: r.CodeChallenge, ExpiresAt: now.Add(CodeLifetime),
	}
	return withParams(r.RedirectURI.String(), url.Values{"code": {raw}}, r.State), code, nil
}

// Deny は申請を拒否し、error=access_denied と state を付けた戻り先を返す。期限切れなら ErrNotFound。
func (r Request) Deny(now time.Time) (string, error) {
	if err := r.live(now); err != nil {
		return "", err
	}
	return withParams(r.RedirectURI.String(), url.Values{"error": {"access_denied"}}, r.State), nil
}
