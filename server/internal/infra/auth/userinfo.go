package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

const maxDisplayNameRunes = 100

// UserInfoClient は IdP の userinfo エンドポイントから利用者の属性を取得する。
type UserInfoClient struct {
	url string
	hc  *http.Client
}

func NewUserInfoClient(url string, hc *http.Client) *UserInfoClient {
	return &UserInfoClient{url: url, hc: hc}
}

type userInfoResponse struct {
	Sub               string   `json:"sub"`
	Email             string   `json:"email"`
	EmailVerified     flexBool `json:"email_verified"`
	Name              string   `json:"name"`
	PreferredUsername string   `json:"preferred_username"`
}

// flexBool は bool の true と文字列の "true" だけを true とし、他はすべて false とする。
// IdP によっては email_verified を文字列で返すため、型の違いで decode を失敗させない。
type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	*b = string(data) == "true" || string(data) == `"true"`
	return nil
}

// Fetch はアクセストークンで userinfo を取得する。sub が want と異なる、または無い場合は domain.ErrUnauthenticated。401 は domain.ErrUnauthenticated、それ以外の失敗は通常のエラー。
// トークンはエラーに含めない。
func (c *UserInfoClient) Fetch(ctx context.Context, rawToken string, want user.AuthSubject) (user.Profile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return user.Profile{}, fmt.Errorf("build userinfo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+rawToken)
	req.Header.Set("Accept", "application/json")

	res, err := c.hc.Do(req)
	if err != nil {
		// url.Error は URL を含むがヘッダは含まない。
		return user.Profile{}, fmt.Errorf("request userinfo: %w", err)
	}
	defer func() { _ = res.Body.Close() }()

	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return user.Profile{}, fmt.Errorf("userinfo rejected the token: %w", domain.ErrUnauthenticated)
	case res.StatusCode != http.StatusOK:
		return user.Profile{}, fmt.Errorf("userinfo returned status %d", res.StatusCode)
	}

	var body userInfoResponse
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return user.Profile{}, fmt.Errorf("decode userinfo: %w", err)
	}

	// OIDC Core 5.3.2: userinfo の sub は検証済みトークンの sub と一致しなければならない。
	if got, err := user.NewAuthSubject(body.Sub); err != nil || got != want {
		return user.Profile{}, fmt.Errorf("userinfo subject mismatch: %w", domain.ErrUnauthenticated)
	}

	var p user.Profile
	if email, err := user.NewEmail(body.Email); err == nil {
		p.Email = email
		p.HasEmail = true
		p.EmailVerified = bool(body.EmailVerified)
	}

	name, err := deriveDisplayName(body, p)
	if err != nil {
		return user.Profile{}, err
	}
	p.DisplayName = name
	return p, nil
}

// deriveDisplayName は name、preferred_username、email のローカル部の順に表示名を決める。
func deriveDisplayName(body userInfoResponse, p user.Profile) (user.DisplayName, error) {
	candidates := []string{body.Name, body.PreferredUsername}
	if p.HasEmail {
		local, _, _ := strings.Cut(p.Email.String(), "@")
		candidates = append(candidates, local)
	}
	for _, raw := range candidates {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if r := []rune(v); len(r) > maxDisplayNameRunes {
			v = strings.TrimSpace(string(r[:maxDisplayNameRunes]))
		}
		if n, err := user.NewDisplayName(v); err == nil {
			return n, nil
		}
	}
	return user.DisplayName{}, errors.New("userinfo has no usable display name")
}
