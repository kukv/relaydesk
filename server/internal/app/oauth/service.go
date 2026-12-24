// Package appoauth は relaydesk 自身が持つ OAuth 2.1 の認可サーバ(MCP 用)のユースケース。動的クライアント登録・
// 認可の申請と承認・認可コードとリフレッシュトークンの交換・取り消し・アクセストークンの検証・接続の管理を扱う。
// HTTP の口は http が、利用者の無効の判定は MCP の認証が持つ。
package appoauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/oauth"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

type Service struct {
	repo     Repository
	users    Users
	tx       app.TxRunner
	resource string
	now      func() time.Time
	rnd      io.Reader
}

// NewService は Service を作る。resource は受け付けるリソース(<MCP の URL>/mcp。要求の resource は正規化して比べる)、rnd は秘密の乱数源(本番は crypto/rand.Reader)。
func NewService(repo Repository, users Users, tx app.TxRunner, resource string, now func() time.Time, rnd io.Reader) *Service {
	return &Service{repo: repo, users: users, tx: tx, resource: resource, now: now, rnd: rnd}
}

// RegisterClient は公開クライアントを登録する(RFC 7591)。名前は任意で 100 文字まで、戻り先は claude.ai の戻り先か loopback
// だけ。違えば ErrValidation。
func (s *Service) RegisterClient(ctx context.Context, name string, redirectURIs []string) (oauth.Client, error) {
	n, err := oauth.NewClientName(name)
	if err != nil {
		return oauth.Client{}, err
	}
	uris := make([]oauth.RedirectURI, len(redirectURIs))
	for i, raw := range redirectURIs {
		if uris[i], err = oauth.NewRedirectURI(raw); err != nil {
			return oauth.Client{}, err
		}
	}
	c, err := oauth.RegisterClient(n, uris)
	if err != nil {
		return oauth.Client{}, err
	}
	if err := s.repo.CreateClient(ctx, c); err != nil {
		return oauth.Client{}, err
	}
	return c, nil
}

// StartAuthorization は認可のリクエストを検証して申請を保存し、その ID を返す。client_id・redirect_uri が不正なら
// oauth.ErrInvalidRedirect(戻り先へ飛ばさない)、それ以外の不正は oauth.AuthorizeError。
func (s *Service) StartAuthorization(ctx context.Context, p oauth.AuthorizeParams) (oauth.RequestID, error) {
	id, err := oauth.ParseClientID(p.ClientID)
	if err != nil {
		return oauth.RequestID{}, oauth.ErrInvalidRedirect
	}
	c, err := s.repo.FindClient(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return oauth.RequestID{}, oauth.ErrInvalidRedirect
	}
	if err != nil {
		return oauth.RequestID{}, err
	}
	r, err := oauth.StartRequest(c, p, s.resource, s.now())
	if err != nil {
		return oauth.RequestID{}, err
	}
	if err := s.repo.CreateRequest(ctx, r); err != nil {
		return oauth.RequestID{}, err
	}
	return r.ID, nil
}

// GetRequest は承認画面に出す申請を返す。期限切れ・処理済みは ErrNotFound。申請はまだ誰のものでもないので、
// ログイン済みの誰でも参照できる(actor は見ない)。申請の ID は UUIDv7 で推測できず、知っているのは
// /oauth/authorize から承認画面へ戻ってきた本人だけという前提。
func (s *Service) GetRequest(ctx context.Context, _ user.ID, id oauth.RequestID) (oauth.RequestView, error) {
	r, err := s.repo.FindRequest(ctx, id)
	if err != nil {
		return oauth.RequestView{}, err
	}
	c, err := s.repo.FindClient(ctx, r.Client)
	if err != nil {
		return oauth.RequestView{}, err
	}
	return r.View(c, s.now())
}

// Approve は actor として申請を 1 回限りで承認し、利用者 × クライアントの接続を作るか再利用して認可コードを発行する。
// 戻り値は redirect_uri?code=…&state=…。期限切れ・処理済みは ErrNotFound、actor が無効なら ErrForbidden。
func (s *Service) Approve(ctx context.Context, actor user.ID, id oauth.RequestID) (string, error) {
	var redirectTo string
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		// 利用者の行を最初に押さえて無効でないことを確かめる。認証の後に無効にされても(無効化は同じ行を FOR UPDATE で
		// 押さえてから接続をすべて切る)、その後に接続を作らないため。
		u, err := s.users.FindByIDForShare(ctx, actor)
		if err != nil {
			return err
		}
		if err := u.RequireEnabled(); err != nil {
			return err
		}
		r, err := s.repo.TakeRequest(ctx, id)
		if err != nil {
			return err
		}
		// クライアントの行を押さえて接続したことの印を付ける(一度でも接続したクライアントは掃除で消さない)。
		// 掃除がすでに消していれば ErrNotFound で、接続は作らない。
		if err := s.repo.MarkClientConnected(ctx, r.Client, s.now()); err != nil {
			return err
		}
		conn, err := s.repo.EnsureConnection(ctx, oauth.Connect(actor, r.Client, s.now()))
		if err != nil {
			return err
		}
		to, code, err := r.Approve(conn, s.rnd, s.now())
		if err != nil {
			return err
		}
		if err := s.repo.CreateCode(ctx, code); err != nil {
			return err
		}
		redirectTo = to
		return nil
	})
	if err != nil {
		return "", err
	}
	return redirectTo, nil
}

// Deny は申請を 1 回限りで拒否し、redirect_uri?error=access_denied&state=… を返す。期限切れ・処理済みは ErrNotFound。
// GetRequest と同じく、ログイン済みの誰でも拒否できる(actor は見ない)。申請の ID は推測できず、知っているのは
// 承認画面へ戻ってきた本人だけという前提。
func (s *Service) Deny(ctx context.Context, _ user.ID, id oauth.RequestID) (string, error) {
	var redirectTo string
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		r, err := s.repo.TakeRequest(ctx, id)
		if err != nil {
			return err
		}
		redirectTo, err = r.Deny(s.now())
		return err
	})
	if err != nil {
		return "", err
	}
	return redirectTo, nil
}

// ExchangeCode は認可コードをトークンに換える(grant_type=authorization_code)。client_id が不正・未登録なら
// oauth.ErrInvalidClient、resources(要求の resource の値すべて。無ければ送られていない)が受け付けるリソースを 1 つだけ
// 指すのでなければ oauth.ErrInvalidTarget(コードは消費しない)、それ以外の失敗は oauth.ErrInvalidGrant。
// 使用済みのコードが出されたら、その接続を切ってから ErrInvalidGrant を返す。
// 成功したら、同じ接続(再承認で使い直した接続)の既存のトークンをすべて消してから新しい組を発行する。古い系統の
// リフレッシュトークンは、その後 invalid_grant になる。
func (s *Service) ExchangeCode(ctx context.Context, clientID, code, verifier, redirectURI string, resources []string) (oauth.TokenPair, error) {
	client, err := s.tokenClient(ctx, clientID)
	if err != nil {
		return oauth.TokenPair{}, err
	}
	if err := s.requireResource(resources); err != nil {
		return oauth.TokenPair{}, err
	}
	hash, err := oauth.ParseCode(code)
	if err != nil {
		return oauth.TokenPair{}, err
	}
	var pair oauth.TokenPair
	var replayed bool
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		replayed = false
		c, err := s.repo.FindCode(ctx, hash)
		if err != nil {
			return invalidGrant(err)
		}
		conn, err := s.repo.LockConnection(ctx, c.Connection)
		if err != nil {
			return invalidGrant(err)
		}
		// 接続を押さえた後に読み直す(同時の交換が付けた使用済みの印を見るため)。
		if c, err = s.repo.FindCode(ctx, hash); err != nil {
			return invalidGrant(err)
		}
		now := s.now()
		c, err = c.Redeem(conn, client, redirectURI, verifier, now)
		if errors.Is(err, oauth.ErrReplayed) {
			replayed = true
			return s.repo.DeleteConnection(ctx, conn.ID)
		}
		if err != nil {
			return err
		}
		if err := s.repo.MarkCodeUsed(ctx, c); err != nil {
			return err
		}
		// 再承認では接続が使い直される。新しい組を発行する前に、その接続の既存のトークン(古い系統。使用済みのリフレッシュ
		// トークンも)をすべて消し、盗まれた系統が再承認の後も生き続けないようにする。接続の行は LockConnection で押さえている。
		if err := s.repo.DeleteConnectionTokens(ctx, conn.ID); err != nil {
			return err
		}
		pair, err = s.issue(ctx, conn.ID, now)
		return err
	})
	if err != nil {
		return oauth.TokenPair{}, err
	}
	if replayed {
		return oauth.TokenPair{}, fmt.Errorf("%w: code reused; connection revoked", oauth.ErrInvalidGrant)
	}
	return pair, nil
}

// Refresh はリフレッシュトークンを新しいトークンの組に換える(grant_type=refresh_token)。古いリフレッシュトークンは
// 使用済みになる。client_id が不正・未登録なら oauth.ErrInvalidClient、resources(要求の resource の値すべて)が受け付ける
// リソースを 1 つだけ指すのでなければ oauth.ErrInvalidTarget(リフレッシュトークンは消費しない)、それ以外の失敗は
// oauth.ErrInvalidGrant。
// 使用済みのリフレッシュトークンが出されたら、使ってから oauth.RefreshReuseGrace 未満なら接続を切らずに(同時の
// リフレッシュの競合で、先のほうが得たトークンを残す)、それより後ならその接続を切ってから ErrInvalidGrant を返す。
func (s *Service) Refresh(ctx context.Context, clientID, refreshToken string, resources []string) (oauth.TokenPair, error) {
	client, err := s.tokenClient(ctx, clientID)
	if err != nil {
		return oauth.TokenPair{}, err
	}
	if err := s.requireResource(resources); err != nil {
		return oauth.TokenPair{}, err
	}
	hash, err := oauth.ParseRefreshToken(refreshToken)
	if err != nil {
		return oauth.TokenPair{}, err
	}
	var pair oauth.TokenPair
	var replayed bool
	err = s.tx.InTx(ctx, func(ctx context.Context) error {
		replayed = false
		t, err := s.repo.FindToken(ctx, hash)
		if err != nil {
			return invalidGrant(err)
		}
		conn, err := s.repo.LockConnection(ctx, t.Connection)
		if err != nil {
			return invalidGrant(err)
		}
		if t, err = s.repo.FindToken(ctx, hash); err != nil {
			return invalidGrant(err)
		}
		now := s.now()
		t, err = t.Redeem(conn, client, now)
		if errors.Is(err, oauth.ErrReplayed) {
			replayed = true
			return s.repo.DeleteConnection(ctx, conn.ID)
		}
		if err != nil {
			return err
		}
		if err := s.repo.MarkTokenUsed(ctx, t); err != nil {
			return err
		}
		pair, err = s.issue(ctx, conn.ID, now)
		return err
	})
	if err != nil {
		return oauth.TokenPair{}, err
	}
	if replayed {
		return oauth.TokenPair{}, fmt.Errorf("%w: refresh token reused; connection revoked", oauth.ErrInvalidGrant)
	}
	return pair, nil
}

// requireResource はトークンの要求の resource の値すべて(values)を確かめる。送られていなければ通す。2 つ以上・受け付ける
// リソースと正規化して一致しなければ oauth.ErrInvalidTarget。クライアントを確かめた後に呼ぶ(エラーの優先を揃える)。
func (s *Service) requireResource(values []string) error {
	raw, err := oauth.SingleResource(values)
	if err != nil {
		return err
	}
	return oauth.RequireResource(raw, s.resource)
}

// tokenClient はトークンのリクエストの client_id を登録済みのクライアントとして解く。UUID でない・登録されていない
// なら oauth.ErrInvalidClient。
func (s *Service) tokenClient(ctx context.Context, raw string) (oauth.ClientID, error) {
	id, err := oauth.ParseClientID(raw)
	if err != nil {
		return oauth.ClientID{}, fmt.Errorf("%w: malformed client_id", oauth.ErrInvalidClient)
	}
	if _, err := s.repo.FindClient(ctx, id); errors.Is(err, domain.ErrNotFound) {
		return oauth.ClientID{}, fmt.Errorf("%w: unknown client_id", oauth.ErrInvalidClient)
	} else if err != nil {
		return oauth.ClientID{}, err
	}
	return id, nil
}

func (s *Service) issue(ctx context.Context, conn oauth.ConnectionID, now time.Time) (oauth.TokenPair, error) {
	pair, tokens, err := oauth.IssueTokens(conn, s.rnd, now)
	if err != nil {
		return oauth.TokenPair{}, err
	}
	if err := s.repo.CreateTokens(ctx, tokens); err != nil {
		return oauth.TokenPair{}, err
	}
	return pair, nil
}

// invalidGrant は不在(コード・トークン・接続が無い)を ErrInvalidGrant にする。それ以外のエラーはそのまま返す。
func invalidGrant(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: %v", oauth.ErrInvalidGrant, err)
	}
	return err
}

// Revoke はトークンを取り消す(RFC 7009)。リフレッシュトークンなら接続ごと切る。知らないトークンでもエラーにしない。
// clientID(空なら送られていない)が接続のクライアントと違えば、何もせず nil を返す。
func (s *Service) Revoke(ctx context.Context, token, clientID string) error {
	hash, ok := oauth.ParseToken(token)
	if !ok {
		return nil
	}
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		t, err := s.repo.FindToken(ctx, hash)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		conn, err := s.repo.LockConnection(ctx, t.Connection)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// 接続を押さえた後に読み直す(同時の再承認の交換が消したトークンで、新しい組の接続を切らないため)。
		if t, err = s.repo.FindToken(ctx, hash); errors.Is(err, domain.ErrNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		if !conn.RevocableBy(clientID) {
			return nil
		}
		if t.RevokesConnection() {
			return s.repo.DeleteConnection(ctx, t.Connection)
		}
		return s.repo.DeleteToken(ctx, hash)
	})
}

// Authenticate はアクセストークンの利用者を返す。不正・期限切れ・切断済みは domain.ErrUnauthenticated。
// 利用者の無効は見ない(MCP の認証が利用者を解決して判定する)。接続の最後に使った日時を、前回から 1 分以上
// 空いたときだけ書き直す。
func (s *Service) Authenticate(ctx context.Context, accessToken string) (user.ID, error) {
	hash, err := oauth.ParseAccessToken(accessToken)
	if err != nil {
		return user.ID{}, err
	}
	t, err := s.repo.FindToken(ctx, hash)
	if err != nil {
		return user.ID{}, unauthenticated(err)
	}
	now := s.now()
	if err := t.Authenticate(now); err != nil {
		return user.ID{}, err
	}
	conn, err := s.repo.FindConnection(ctx, t.Connection)
	if err != nil {
		return user.ID{}, unauthenticated(err)
	}
	if touched, ok := conn.Touch(now); ok {
		if err := s.repo.TouchConnection(ctx, touched); err != nil {
			return user.ID{}, err
		}
	}
	return conn.User, nil
}

// unauthenticated は不在(トークン・接続が無い)を ErrUnauthenticated にする。それ以外のエラーはそのまま返す。
func unauthenticated(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%w: %v", domain.ErrUnauthenticated, err)
	}
	return err
}

// ListConnections は actor の接続中のアプリを返す。
func (s *Service) ListConnections(ctx context.Context, actor user.ID) ([]oauth.ConnectionView, error) {
	return s.repo.ListConnections(ctx, actor)
}

// Disconnect は actor の接続を切り、そのコードとトークンをすべて無効にする。他人の接続・無い接続は ErrNotFound。
func (s *Service) Disconnect(ctx context.Context, actor user.ID, id oauth.ConnectionID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		conn, err := s.repo.LockConnection(ctx, id)
		if err != nil {
			return err
		}
		if err := conn.OwnedBy(actor); err != nil {
			return err
		}
		return s.repo.DeleteConnection(ctx, id)
	})
}

// RevokeAllForUser は target の接続をすべて切る(appuser.UserDisabledHook の形)。利用者を無効にするトランザクションの
// 中で呼ばれ、その再試行で何度呼ばれてもよい。
func (s *Service) RevokeAllForUser(ctx context.Context, target user.ID) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		return s.repo.DeleteUserConnections(ctx, target)
	})
}
