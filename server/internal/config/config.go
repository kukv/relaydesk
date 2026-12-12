// Package config は環境変数からサーバの設定を読み込む。
package config

import (
	"fmt"
	"strings"
)

const (
	defaultPort        = "8090"
	defaultDatabaseURL = "postgres://relaydesk:relaydesk@localhost:5432/relaydesk?sslmode=disable"
	defaultEventBusURL = "nats://localhost:4222"
	baseScope          = "openid profile email offline_access"
)

// ローカルの Garage(compose.yml と docker/garage-init.sh)に合わせた開発用の値。本番は STORAGE_* で上書きする。
const (
	defaultStorageEndpoint  = "http://localhost:3900"
	defaultStorageRegion    = "garage"
	defaultStorageBucket    = "relaydesk-attachments"
	defaultStorageAccessKey = "GKdeadbeefdeadbeefdeadbeef"
	defaultStorageSecretKey = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
)

type Config struct {
	Port        string
	DatabaseURL string
	// EventBusURL は複数台の間でイベントを運ぶメッセージ基盤(NATS)の URL。server は SSE の合図に、worker は SSE の合図と
	// ルールの出来事(JetStream。nats-server に -js が要る)に使う。
	EventBusURL string
	Auth        AuthConfig
	// BootstrapAdminSubjects は最初のシステム管理者にする IdP の subject。
	// システム管理者が 1 人もいないときだけ使う。
	BootstrapAdminSubjects []string
	Storage                StorageConfig
}

// StorageConfig は添付を置く S3 互換のオブジェクトストレージへの接続設定。
type StorageConfig struct {
	// Endpoint は server が読み書きに使う接続先。
	Endpoint string
	// PublicEndpoint は presigned URL に入れる、ブラウザから届く接続先。署名にホスト名が入るので Endpoint と別に持つ。
	PublicEndpoint string
	Region         string
	Bucket         string
	AccessKey      string
	SecretKey      string
}

type AuthConfig struct {
	Issuer                string
	Audience              string
	JWKSURL               string
	UserInfoURL           string
	ClientID              string
	RedirectURI           string
	PostLogoutRedirectURI string
	// ExtraScopes は IdP 固有のスコープなど、基本のスコープに足すもの。
	ExtraScopes []string
}

// Load は環境変数(getenv 経由)から設定を読み込む。
// AUTH_ISSUER / AUTH_AUDIENCE / AUTH_JWKS_URL / AUTH_USERINFO_URL / AUTH_CLIENT_ID / AUTH_REDIRECT_URI は必須。
func Load(getenv func(string) string) (Config, error) {
	auth := AuthConfig{
		Issuer:                getenv("AUTH_ISSUER"),
		Audience:              getenv("AUTH_AUDIENCE"),
		JWKSURL:               getenv("AUTH_JWKS_URL"),
		UserInfoURL:           getenv("AUTH_USERINFO_URL"),
		ClientID:              getenv("AUTH_CLIENT_ID"),
		RedirectURI:           getenv("AUTH_REDIRECT_URI"),
		PostLogoutRedirectURI: getenv("AUTH_POST_LOGOUT_REDIRECT_URI"),
		ExtraScopes:           strings.Fields(getenv("AUTH_EXTRA_SCOPES")),
	}

	required := []struct {
		name  string
		value string
	}{
		{"AUTH_ISSUER", auth.Issuer},
		{"AUTH_AUDIENCE", auth.Audience},
		{"AUTH_JWKS_URL", auth.JWKSURL},
		{"AUTH_USERINFO_URL", auth.UserInfoURL},
		{"AUTH_CLIENT_ID", auth.ClientID},
		{"AUTH_REDIRECT_URI", auth.RedirectURI},
	}
	for _, r := range required {
		if r.value == "" {
			return Config{}, fmt.Errorf("%s is not set", r.name)
		}
	}

	endpoint := valueOrDefault(getenv("STORAGE_ENDPOINT"), defaultStorageEndpoint)
	return Config{
		Port:                   valueOrDefault(getenv("PORT"), defaultPort),
		DatabaseURL:            valueOrDefault(getenv("DATABASE_URL"), defaultDatabaseURL),
		EventBusURL:            valueOrDefault(getenv("EVENT_BUS_URL"), defaultEventBusURL),
		Auth:                   auth,
		BootstrapAdminSubjects: splitList(getenv("BOOTSTRAP_ADMIN_SUBJECTS")),
		Storage: StorageConfig{
			Endpoint:       endpoint,
			PublicEndpoint: valueOrDefault(getenv("STORAGE_PUBLIC_ENDPOINT"), endpoint),
			Region:         valueOrDefault(getenv("STORAGE_REGION"), defaultStorageRegion),
			Bucket:         valueOrDefault(getenv("STORAGE_BUCKET"), defaultStorageBucket),
			AccessKey:      valueOrDefault(getenv("STORAGE_ACCESS_KEY"), defaultStorageAccessKey),
			SecretKey:      valueOrDefault(getenv("STORAGE_SECRET_KEY"), defaultStorageSecretKey),
		},
	}, nil
}

// Scope は OIDC の scope を空白区切りで返す。ExtraScopes があれば末尾に足す。
func (a AuthConfig) Scope() string {
	return strings.Join(append([]string{baseScope}, a.ExtraScopes...), " ")
}

// splitList はカンマ区切りの値を分け、前後の空白と空の要素を除く。
func splitList(value string) []string {
	var out []string
	for _, s := range strings.Split(value, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func valueOrDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
