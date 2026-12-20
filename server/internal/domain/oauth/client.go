package oauth

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
)

const (
	maxClientNameLength  = 100
	maxRedirectURILength = 2048
	maxRedirectURIs      = 10
)

// loopbackHosts は戻り先に使える host(RFC 8252 §7.3)。
var loopbackHosts = []string{"localhost", "127.0.0.1", "::1"}

// ClientID は動的に登録したクライアントの ID(client_id)。
type ClientID uuid.UUID

// NewClientID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewClientID() ClientID {
	return ClientID(uuid.Must(uuid.NewV7()))
}

func ParseClientID(raw string) (ClientID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ClientID{}, fmt.Errorf("%w: invalid client id", domain.ErrValidation)
	}
	return ClientID(u), nil
}

func (id ClientID) String() string {
	return uuid.UUID(id).String()
}

// ClientName はクライアントの名前(client_name)。承認画面と接続中のアプリに出す。client_name は任意(RFC 7591)なので、
// 零値は「名前が無い」。
type ClientName struct {
	v string
}

// unnamedClient は名前の無いクライアントを画面に出すときの名前。
const unnamedClient = "名前のないアプリ"

// NewClientName は前後の空白を除いた名前を返す。空なら名前の無い零値。100 文字を超えれば ErrValidation。
func NewClientName(raw string) (ClientName, error) {
	v := strings.TrimSpace(raw)
	if utf8.RuneCountInString(v) > maxClientNameLength {
		return ClientName{}, fmt.Errorf("%w: client name must be at most %d characters", domain.ErrValidation, maxClientNameLength)
	}
	return ClientName{v: v}, nil
}

// String は登録された名前を返す。名前が無ければ空。
func (n ClientName) String() string {
	return n.v
}

// Display は画面に出す名前を返す。名前が無ければ「名前のないアプリ」。
func (n ClientName) Display() string {
	if n.v == "" {
		return unnamedClient
	}
	return n.v
}

// ClaudeCallback は Claude のアプリ(claude.ai の Web・Desktop・スマホ)の戻り先。この文字列との完全一致だけを受ける。
const ClaudeCallback = "https://claude.ai/api/mcp/auth_callback"

// Destination は戻り先の種類。承認画面で、承認した後にどこへ戻るかを示す。
type Destination string

const (
	// DestinationClaude は Claude のアプリ(claude.ai)へ戻る。
	DestinationClaude Destination = "claude"
	// DestinationLocal は利用者の PC で動いているアプリ(loopback)へ戻る。
	DestinationLocal Destination = "local"
)

// IsClaude は Claude のアプリへ戻るなら真。
func (d Destination) IsClaude() bool { return d == DestinationClaude }

// IsLocal は利用者の PC のアプリへ戻るなら真。
func (d Destination) IsLocal() bool { return d == DestinationLocal }

// RedirectURI は戻り先。ClaudeCallback と完全に一致するか、loopback(scheme が http、host が localhost・127.0.0.1・[::1]
// で、fragment と userinfo を持たない)。
type RedirectURI struct {
	v string
}

func NewRedirectURI(raw string) (RedirectURI, error) {
	if raw == ClaudeCallback {
		return RedirectURI{v: raw}, nil
	}
	if len(raw) > maxRedirectURILength || strings.Contains(raw, "#") {
		return RedirectURI{}, fmt.Errorf("%w: invalid redirect uri", domain.ErrValidation)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Opaque != "" || u.User != nil || !slices.Contains(loopbackHosts, u.Hostname()) {
		return RedirectURI{}, fmt.Errorf("%w: redirect uri must be %s or a loopback http uri", domain.ErrValidation, ClaudeCallback)
	}
	return RedirectURI{v: raw}, nil
}

func (r RedirectURI) String() string {
	return r.v
}

// Destination は戻り先の種類を返す。
func (r RedirectURI) Destination() Destination {
	if r.v == ClaudeCallback {
		return DestinationClaude
	}
	return DestinationLocal
}

// Host は戻り先の host(ポートを含む)。承認画面に出す。
func (r RedirectURI) Host() string {
	u, err := url.Parse(r.v)
	if err != nil {
		return ""
	}
	return u.Host
}

// matches は other が r と同じ戻り先なら真。claude.ai の戻り先は完全一致で、loopback はポートを無視して scheme・host・
// path・query が一致すれば真(RFC 8252 §7.3)。
func (r RedirectURI) matches(other RedirectURI) bool {
	if r.Destination().IsClaude() || other.Destination().IsClaude() {
		return r.v == other.v
	}
	a, errA := url.Parse(r.v)
	b, errB := url.Parse(other.v)
	if errA != nil || errB != nil {
		return false
	}
	return a.Scheme == b.Scheme && a.Hostname() == b.Hostname() && a.EscapedPath() == b.EscapedPath() && a.RawQuery == b.RawQuery
}

// Client は動的に登録した公開クライアント(client_secret を持たない)。
type Client struct {
	ID           ClientID
	Name         ClientName
	RedirectURIs []RedirectURI
}

// RegisterClient は新しいクライアントを作る。戻り先は 1〜10 個。
func RegisterClient(name ClientName, uris []RedirectURI) (Client, error) {
	if len(uris) < 1 || len(uris) > maxRedirectURIs {
		return Client{}, fmt.Errorf("%w: redirect uris must be 1-%d", domain.ErrValidation, maxRedirectURIs)
	}
	return Client{ID: NewClientID(), Name: name, RedirectURIs: slices.Clone(uris)}, nil
}

// ResolveRedirect は raw が登録した戻り先のどれかと一致すれば(loopback はポートを無視して)、その戻り先を返す。
// 一致しなければ ErrInvalidRedirect。
func (c Client) ResolveRedirect(raw string) (RedirectURI, error) {
	r, err := NewRedirectURI(raw)
	if err != nil {
		return RedirectURI{}, ErrInvalidRedirect
	}
	if !slices.ContainsFunc(c.RedirectURIs, r.matches) {
		return RedirectURI{}, ErrInvalidRedirect
	}
	return r, nil
}
