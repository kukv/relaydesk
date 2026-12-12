// Package config は環境変数からサーバの設定を読み込む。
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	defaultPort        = "8090"
	defaultDatabaseURL = "postgres://relaydesk:relaydesk@localhost:5432/relaydesk?sslmode=disable"
	defaultEventBusURL = "nats://localhost:4222"
	baseScope          = "openid profile email offline_access"

	defaultGitHubAPIURL = "https://api.github.com"
	defaultGitHubWebURL = "https://github.com"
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
	// GitHub は GitHub App の設定。すべて揃っているときだけ連携が有効になる(Enabled)。
	GitHub GitHubConfig
}

// GitHubConfig は GitHub App の設定。
type GitHubConfig struct {
	AppID        int64
	Slug         string
	ClientID     string
	ClientSecret string
	// PrivateKeyPEM は App の秘密鍵(PEM の本文)。
	PrivateKeyPEM string
	WebhookSecret string
	// APIURL と WebURL はテストで差し替えるためのもの。既定は GitHub.com。
	APIURL string
	WebURL string
	// PublicURL は relaydesk の公開 URL(末尾の / は除く)。Webhook と App の Manifest の URL に使う。
	PublicURL string
	// SecretKey は App の秘密を封じる AES-256 の鍵(32 バイト)。
	SecretKey []byte
}

// Integration は App ごとの GitHub 連携が有効かを返す。PUBLIC_URL と SECRET_ENCRYPTION_KEY が両方あるときだけ true。
func (g GitHubConfig) Integration() bool {
	return g.PublicURL != "" && len(g.SecretKey) != 0
}

// Enabled は GitHub 連携が有効かを返す。Load は 6 つの必須の値が揃っているときだけ AppID を入れる。
func (g GitHubConfig) Enabled() bool {
	return g.AppID != 0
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

	github, err := loadGitHub(getenv)
	if err != nil {
		return Config{}, err
	}
	github.PublicURL, github.SecretKey, err = loadIntegration(getenv)
	if err != nil {
		return Config{}, err
	}

	endpoint := valueOrDefault(getenv("STORAGE_ENDPOINT"), defaultStorageEndpoint)
	return Config{
		Port:                   valueOrDefault(getenv("PORT"), defaultPort),
		DatabaseURL:            valueOrDefault(getenv("DATABASE_URL"), defaultDatabaseURL),
		EventBusURL:            valueOrDefault(getenv("EVENT_BUS_URL"), defaultEventBusURL),
		Auth:                   auth,
		GitHub:                 github,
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

// loadGitHub は GITHUB_* を読む。6 つすべてあれば有効、すべて無ければ無効、一部だけならエラー(足りない名前を並べる)。
func loadGitHub(getenv func(string) string) (GitHubConfig, error) {
	vars := []struct {
		name  string
		value string
	}{
		{"GITHUB_APP_ID", getenv("GITHUB_APP_ID")},
		{"GITHUB_APP_SLUG", getenv("GITHUB_APP_SLUG")},
		{"GITHUB_APP_CLIENT_ID", getenv("GITHUB_APP_CLIENT_ID")},
		{"GITHUB_APP_CLIENT_SECRET", getenv("GITHUB_APP_CLIENT_SECRET")},
		{"GITHUB_APP_PRIVATE_KEY", getenv("GITHUB_APP_PRIVATE_KEY")},
		{"GITHUB_WEBHOOK_SECRET", getenv("GITHUB_WEBHOOK_SECRET")},
	}
	var missing []string
	for _, v := range vars {
		if v.value == "" {
			missing = append(missing, v.name)
		}
	}
	if len(missing) == len(vars) {
		// App ごとの連携(PUBLIC_URL と SECRET_ENCRYPTION_KEY)は 6 つの値が無くても有効になるので、URL は入れておく。
		return GitHubConfig{
			APIURL: valueOrDefault(getenv("GITHUB_API_URL"), defaultGitHubAPIURL),
			WebURL: valueOrDefault(getenv("GITHUB_WEB_URL"), defaultGitHubWebURL),
		}, nil
	}
	if len(missing) > 0 {
		return GitHubConfig{}, fmt.Errorf("GitHub 連携の設定が足りない: %s", strings.Join(missing, ", "))
	}
	appID, err := strconv.ParseInt(vars[0].value, 10, 64)
	if err != nil || appID <= 0 {
		return GitHubConfig{}, fmt.Errorf("GITHUB_APP_ID は正の整数で指定する: %q", vars[0].value)
	}
	return GitHubConfig{
		AppID:         appID,
		Slug:          vars[1].value,
		ClientID:      vars[2].value,
		ClientSecret:  vars[3].value,
		PrivateKeyPEM: vars[4].value,
		WebhookSecret: vars[5].value,
		APIURL:        valueOrDefault(getenv("GITHUB_API_URL"), defaultGitHubAPIURL),
		WebURL:        valueOrDefault(getenv("GITHUB_WEB_URL"), defaultGitHubWebURL),
	}, nil
}

// loadIntegration は PUBLIC_URL と SECRET_ENCRYPTION_KEY を読む。両方あれば有効、両方無ければ無効、
// 片方だけ・鍵が base64 で 32 バイトにならないならエラー。エラーの文に鍵の値は入れない。
func loadIntegration(getenv func(string) string) (string, []byte, error) {
	publicURL := strings.TrimRight(getenv("PUBLIC_URL"), "/")
	encoded := getenv("SECRET_ENCRYPTION_KEY")
	switch {
	case publicURL == "" && encoded == "":
		return "", nil, nil
	case publicURL == "":
		return "", nil, errors.New("GitHub 連携の設定が足りない: PUBLIC_URL")
	case encoded == "":
		return "", nil, errors.New("GitHub 連携の設定が足りない: SECRET_ENCRYPTION_KEY")
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return "", nil, errors.New("SECRET_ENCRYPTION_KEY は 32 バイトを標準の base64 で指定する")
	}
	return publicURL, key, nil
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
