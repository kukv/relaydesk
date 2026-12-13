package oauth

import (
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

// ConnectionID は接続の ID。
type ConnectionID uuid.UUID

// NewConnectionID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewConnectionID() ConnectionID {
	return ConnectionID(uuid.Must(uuid.NewV7()))
}

func ParseConnectionID(raw string) (ConnectionID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return ConnectionID{}, fmt.Errorf("%w: invalid connection id", domain.ErrValidation)
	}
	return ConnectionID(u), nil
}

func (id ConnectionID) String() string {
	return uuid.UUID(id).String()
}

// Connection は利用者がクライアントに与えた認可(利用者 × クライアントで 1 つ)。切ると、その認可コードとトークンが
// すべて無効になる。
type Connection struct {
	ID     ConnectionID
	User   user.ID
	Client ClientID
	// ConnectedAt は接続を作った日時(接続中のアプリの一覧に出す)。
	ConnectedAt time.Time
	// LastUsedAt はアクセストークンで最後に認証した日時。零値なら未使用。
	LastUsedAt time.Time
}

// ConnectionView は接続中のアプリの一覧の 1 件。
type ConnectionView struct {
	ID          ConnectionID
	ClientName  ClientName
	ConnectedAt time.Time
	// LastUsedAt は零値なら未使用。
	LastUsedAt time.Time
}

// Connect は利用者 u とクライアント c の、now に作った新しい接続を作る。
func Connect(u user.ID, c ClientID, now time.Time) Connection {
	return Connection{ID: NewConnectionID(), User: u, Client: c, ConnectedAt: now}
}

// RevocableBy は取り消しのリクエストの client_id(空なら送られていない)で、この接続のトークンを取り消せるかを返す。
// 公開クライアントで認証が無いので、client_id が無ければ取り消せる。送られたときは接続のクライアントと一致するときだけ
// (RFC 7009 §2.1: 別のクライアントに発行したトークンは取り消さない)。
func (c Connection) RevocableBy(rawClientID string) bool {
	if rawClientID == "" {
		return true
	}
	id, err := ParseClientID(rawClientID)
	return err == nil && id == c.Client
}

// OwnedBy は接続が actor のものでなければ ErrNotFound を返す(他人の接続の有無を漏らさない)。
func (c Connection) OwnedBy(actor user.ID) error {
	if c.User != actor {
		return fmt.Errorf("%w: connection", domain.ErrNotFound)
	}
	return nil
}

// Touch は最後に使った日時を now にしたコピーと、書き直すべきかを返す。前回から 1 分未満なら書き直さない。
func (c Connection) Touch(now time.Time) (Connection, bool) {
	if !c.LastUsedAt.IsZero() && now.Sub(c.LastUsedAt) < touchInterval {
		return c, false
	}
	c.LastUsedAt = now
	return c, true
}

// Code は認可コード(5 分・1 回限り)。使った後も、再使用を見つけるために使用済みの印を付けて残す。
type Code struct {
	Hash        SecretHash
	Connection  ConnectionID
	RedirectURI RedirectURI
	Challenge   CodeChallenge
	ExpiresAt   time.Time
	// UsedAt は使った日時。零値なら未使用。
	UsedAt time.Time
}

// ParseCode は認可コードのハッシュを返す。形が違えば ErrInvalidGrant。
func ParseCode(raw string) (SecretHash, error) {
	h, ok := parseSecret(raw, codePrefix)
	if !ok {
		return SecretHash{}, fmt.Errorf("%w: malformed code", ErrInvalidGrant)
	}
	return h, nil
}

// Redeem はコードをトークンに換える。conn はコードの接続、client・redirectURI・verifier はトークンのリクエストの値。
// 使用済みなら ErrReplayed(呼び出し元は接続を切る)、期限切れ・別のクライアント・戻り先の違い・PKCE の不一致は
// ErrInvalidGrant。成功すれば使用済みにしたコピーを返す。
func (c Code) Redeem(conn Connection, client ClientID, redirectURI, verifier string, now time.Time) (Code, error) {
	if !c.UsedAt.IsZero() {
		return Code{}, fmt.Errorf("%w: code already used", ErrReplayed)
	}
	if !now.Before(c.ExpiresAt) {
		return Code{}, fmt.Errorf("%w: code expired", ErrInvalidGrant)
	}
	if conn.ID != c.Connection || conn.Client != client {
		return Code{}, fmt.Errorf("%w: code of another client", ErrInvalidGrant)
	}
	if redirectURI != c.RedirectURI.String() {
		return Code{}, fmt.Errorf("%w: redirect_uri mismatch", ErrInvalidGrant)
	}
	if !c.Challenge.Verify(verifier) {
		return Code{}, fmt.Errorf("%w: code_verifier mismatch", ErrInvalidGrant)
	}
	c.UsedAt = now
	return c, nil
}

// TokenKind はトークンの種類。
type TokenKind string

const (
	TokenAccess  TokenKind = "access"
	TokenRefresh TokenKind = "refresh"
)

func ParseTokenKind(raw string) (TokenKind, error) {
	switch k := TokenKind(raw); k {
	case TokenAccess, TokenRefresh:
		return k, nil
	}
	return "", fmt.Errorf("%w: unknown token kind %q", domain.ErrValidation, raw)
}

func (k TokenKind) IsAccess() bool  { return k == TokenAccess }
func (k TokenKind) IsRefresh() bool { return k == TokenRefresh }

// Token は接続に発行したアクセストークン(1 時間)かリフレッシュトークン(90 日・1 回限り)。平文は持たない。
type Token struct {
	Hash       SecretHash
	Kind       TokenKind
	Connection ConnectionID
	ExpiresAt  time.Time
	// UsedAt はリフレッシュに使った日時。零値なら未使用。アクセストークンでは使わない。
	UsedAt time.Time
}

// TokenPair はクライアントへ返すトークン。平文はここにだけ現れ、保存しない。
type TokenPair struct {
	AccessToken, RefreshToken string
	// ExpiresIn はアクセストークンの寿命。
	ExpiresIn time.Duration
}

// IssueTokens は接続 conn に新しいアクセストークンとリフレッシュトークンを発行する。保存するのは戻り値の Token
// (アクセス・リフレッシュの順)だけ。
func IssueTokens(conn ConnectionID, rnd io.Reader, now time.Time) (TokenPair, []Token, error) {
	access, accessHash, err := newSecret(rnd, accessPrefix)
	if err != nil {
		return TokenPair{}, nil, err
	}
	refresh, refreshHash, err := newSecret(rnd, refreshPrefix)
	if err != nil {
		return TokenPair{}, nil, err
	}
	return TokenPair{AccessToken: access, RefreshToken: refresh, ExpiresIn: AccessTokenLifetime},
		[]Token{
			{Hash: accessHash, Kind: TokenAccess, Connection: conn, ExpiresAt: now.Add(AccessTokenLifetime)},
			{Hash: refreshHash, Kind: TokenRefresh, Connection: conn, ExpiresAt: now.Add(RefreshTokenLifetime)},
		}, nil
}

// ParseAccessToken はアクセストークンのハッシュを返す。形が違えば ErrUnauthenticated。
func ParseAccessToken(raw string) (SecretHash, error) {
	h, ok := parseSecret(raw, accessPrefix)
	if !ok {
		return SecretHash{}, fmt.Errorf("%w: malformed access token", domain.ErrUnauthenticated)
	}
	return h, nil
}

// ParseRefreshToken はリフレッシュトークンのハッシュを返す。形が違えば ErrInvalidGrant。
func ParseRefreshToken(raw string) (SecretHash, error) {
	h, ok := parseSecret(raw, refreshPrefix)
	if !ok {
		return SecretHash{}, fmt.Errorf("%w: malformed refresh token", ErrInvalidGrant)
	}
	return h, nil
}

// ParseToken はアクセストークンかリフレッシュトークンのハッシュを返す(取り消し用)。どちらの形でもなければ偽。
func ParseToken(raw string) (SecretHash, bool) {
	if h, ok := parseSecret(raw, accessPrefix); ok {
		return h, true
	}
	return parseSecret(raw, refreshPrefix)
}

// Authenticate はアクセストークンとして使えるかを確かめる。リフレッシュトークン・期限切れは ErrUnauthenticated。
func (t Token) Authenticate(now time.Time) error {
	if !t.Kind.IsAccess() || !now.Before(t.ExpiresAt) {
		return fmt.Errorf("%w: invalid access token", domain.ErrUnauthenticated)
	}
	return nil
}

// Redeem はリフレッシュトークンを新しいトークンに換える。conn はトークンの接続、client はリクエストの client_id。
// 使用済みなら、使ってから RefreshReuseGrace 未満は ErrInvalidGrant(接続は切らない)、それより後は ErrReplayed
// (呼び出し元は接続を切る)。アクセストークン・期限切れ・別のクライアントは ErrInvalidGrant。
// 成功すれば使用済みにしたコピーを返す。
func (t Token) Redeem(conn Connection, client ClientID, now time.Time) (Token, error) {
	if !t.Kind.IsRefresh() {
		return Token{}, fmt.Errorf("%w: not a refresh token", ErrInvalidGrant)
	}
	if !t.UsedAt.IsZero() {
		// 資格情報を共有するクライアント(Claude Code の複数のセッション)は、ほぼ同時に同じトークンでリフレッシュする。
		// 使った直後の再提示は漏れではなくその競合と見なし、先に得たトークンを残すため接続を切らない。
		if now.Sub(t.UsedAt) < RefreshReuseGrace {
			return Token{}, fmt.Errorf("%w: refresh token just used", ErrInvalidGrant)
		}
		return Token{}, fmt.Errorf("%w: refresh token already used", ErrReplayed)
	}
	if !now.Before(t.ExpiresAt) {
		return Token{}, fmt.Errorf("%w: refresh token expired", ErrInvalidGrant)
	}
	if conn.ID != t.Connection || conn.Client != client {
		return Token{}, fmt.Errorf("%w: refresh token of another client", ErrInvalidGrant)
	}
	t.UsedAt = now
	return t, nil
}

// RevokesConnection は、このトークンを取り消すと接続ごと切るなら真。リフレッシュトークンの取り消しは、同じ認可の
// アクセストークンも無効にする(RFC 7009 §2.1)。
func (t Token) RevokesConnection() bool {
	return t.Kind.IsRefresh()
}
