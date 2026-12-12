package githubapi

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/lestrrat-go/jwx/v4/jwa"
	"github.com/lestrrat-go/jwx/v4/jwt"
)

const (
	// jwtBackdate は時計のずれに備えて iat を過去にする幅。
	jwtBackdate = 60 * time.Second
	// jwtLifetime は exp までの長さ。GitHub の上限は 10 分。
	jwtLifetime = 9 * time.Minute
)

// parsePrivateKey は PKCS#1 と PKCS#8 の PEM から RSA の秘密鍵を読む。
func parsePrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, errors.New("PEM として読めない")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("PKCS#1 でも PKCS#8 でも読めない: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("RSA の鍵ではない")
	}
	return key, nil
}

// appJWT は App として認証するための JWT(RS256)を作る。
func (c *Client) appJWT() (string, error) {
	now := c.now()
	tok, err := jwt.NewBuilder().
		Issuer(strconv.FormatInt(c.appID, 10)).
		IssuedAt(now.Add(-jwtBackdate)).
		Expiration(now.Add(jwtLifetime)).
		Build()
	if err != nil {
		return "", fmt.Errorf("build app jwt: %w", err)
	}
	raw, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256(), c.key))
	if err != nil {
		return "", fmt.Errorf("sign app jwt: %w", err)
	}
	return string(raw), nil
}
