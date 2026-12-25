// Package config は環境変数からサーバの設定を読み込む。
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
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

	// sandboxImageRepo は run の作業場所の既定のイメージのリポジトリ。タグは version(無ければ latest)。
	sandboxImageRepo = "ghcr.io/kukv/relaydesk-sandbox"
)

// version はリリースのビルドが -ldflags "-X github.com/kukv/relaydesk/server/internal/config.version=1.2.3" で埋める版。
// 開発のビルドでは空。
var version string

// defaultSandboxImage は run の作業場所の既定のイメージ。リリースのビルドなら同じ版のタグ、開発のビルドなら latest。
func defaultSandboxImage() string {
	return sandboxImageRepo + ":" + valueOrDefault(version, "latest")
}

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
	// DatabaseMaxOpenConns は server・worker・agent が 1 プロセスで開く DB の接続の上限。mcp は同時に処理する要求の数から
	// 決まるので使わない(cmd/relaydesk の mcpMaxOpenConns)。
	DatabaseMaxOpenConns int
	// EventBusURL は複数台の間でイベントを運ぶメッセージ基盤(NATS)の URL。server と agent は SSE の合図に、worker は SSE の合図と
	// ルールの出来事(JetStream。nats-server に -js が要る)に使う。
	EventBusURL string
	// EventBusStreamReplicas は worker が作る出来事の stream を写す nats-server の数(1〜5)。既定は 1。
	EventBusStreamReplicas int
	Auth                   AuthConfig
	// BootstrapAdminSubjects は最初のシステム管理者にする IdP の subject。
	// システム管理者が 1 人もいないときだけ使う。
	BootstrapAdminSubjects []string
	Storage                StorageConfig
	// GitHub は GitHub 連携の設定。PUBLIC_URL と SECRET_ENCRYPTION_KEY が揃っているときだけ連携が有効になる(Integration)。
	GitHub GitHubConfig
	// Anthropic はエージェントが Anthropic に認証する Workload Identity Federation の設定。
	Anthropic AnthropicConfig
	// Sandbox はエージェントがコードを変える作業場所(k8s の Pod)の設定。
	Sandbox SandboxConfig
	// MCP は mcp モード(MCP と OAuth の口)の設定。server は MCP_URL があるときだけ承認・接続の REST を有効にする。
	MCP MCPConfig
}

// MCPConfig は mcp モードの公開 URL。
type MCPConfig struct {
	// URL は mcp モードの公開 URL(MCP_URL。末尾の / は除く)。OAuth の発行者で、リソースは URL + "/mcp"。
	URL string
}

// MCPEnabled は MCP_URL があるときだけ true。
func (c Config) MCPEnabled() bool {
	return c.MCP.URL != ""
}

// MCPModeConfig は mcp モードの設定。鍵・GitHub App・IdP・ストレージは読まない。Anthropic はエージェントが有効かを
// 決める識別子(ルール ID と組織 ID。秘密ではない)だけを読む。
type MCPModeConfig struct {
	Port        string
	DatabaseURL string
	// EventBusURL は SSE の合図を運ぶ NATS の URL。
	EventBusURL string
	// PublicURL は SPA の公開 URL(PUBLIC_URL。末尾の / は除く)。認可の申請の後に、ブラウザを承認画面へ送る先。
	PublicURL string
	// MCPURL は mcp モードの公開 URL(MCP_URL。末尾の / は除く)。OAuth の発行者で、リソースは MCPURL + "/mcp"。
	MCPURL string
	// GitHubWebURL は GitHub の Web の URL(GITHUB_WEB_URL。既定は GitHub.com)。紐づいたプルリクエストのうち名前の無い
	// 行の名前を、PR の URL から出すのに使う。App と秘密は読まない。
	GitHubWebURL string
	// Anthropic は FederationRuleID と OrganizationID だけを持つ(Enabled で、メンションから run を立てるかを server と
	// 揃える)。トークンのファイルと任意の値は読まないので空。
	Anthropic AnthropicConfig
}

// LoadMCP は mcp モードの設定を環境変数(getenv 経由)から読む。MCP_URL と PUBLIC_URL は必須で、絶対 URL に限る。
// server と違い、SECRET_ENCRYPTION_KEY の検証(loadIntegration)を通らない。ANTHROPIC_* はルール ID と組織 ID だけを、
// server と同じ検証(loadAnthropicFederation)で読む。
func LoadMCP(getenv func(string) string) (MCPModeConfig, error) {
	cfg := MCPModeConfig{
		Port:        valueOrDefault(getenv("PORT"), defaultPort),
		DatabaseURL: valueOrDefault(getenv("DATABASE_URL"), defaultDatabaseURL),
		EventBusURL: valueOrDefault(getenv("EVENT_BUS_URL"), defaultEventBusURL),
		PublicURL:   strings.TrimRight(getenv("PUBLIC_URL"), "/"),
		MCPURL:      strings.TrimRight(getenv("MCP_URL"), "/"),
		// GitHub の API は呼ばないので、GITHUB_API_URL は読まない。
		GitHubWebURL: valueOrDefault(getenv("GITHUB_WEB_URL"), defaultGitHubWebURL),
	}
	for _, v := range []struct{ name, value string }{{"MCP_URL", cfg.MCPURL}, {"PUBLIC_URL", cfg.PublicURL}} {
		if err := requireAbsoluteURL(v.name, v.value); err != nil {
			return MCPModeConfig{}, err
		}
	}
	var err error
	cfg.Anthropic.FederationRuleID, cfg.Anthropic.OrganizationID, err = loadAnthropicFederation(getenv)
	if err != nil {
		return MCPModeConfig{}, err
	}
	return cfg, nil
}

// requireAbsoluteURL は value が scheme と host を持つ URL かを確かめる。発行者・リダイレクト先に使うので、相対の値や
// 書き損じ(scheme の抜け)を起動の時点で断る。エラーの文には値を入れる(秘密ではない)。
func requireAbsoluteURL(name, value string) error {
	if value == "" {
		return fmt.Errorf("%s is not set", name)
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%s は scheme と host のある絶対 URL で指定する: %q", name, value)
	}
	return nil
}

// SandboxConfig は run ごとの作業場所の設定。
type SandboxConfig struct {
	// Namespace は作業場所の Pod を立てる k8s の namespace。
	Namespace string
	// DefaultImage はリポジトリがイメージを決めていないときのエージェントのコンテナと、どのリポジトリでも取得用のコンテナ
	// (読み取りのトークンを渡す)に使うイメージ。
	DefaultImage string
	// MaxPods は作業場所の Pod を同時に持てる数(クラスタ全体)。namespace の ResourceQuota の Pod の数に合わせる。
	MaxPods int
}

// Enabled は namespace があるときだけ true。
func (s SandboxConfig) Enabled() bool {
	return s.Namespace != ""
}

// AnthropicConfig は Anthropic の Workload Identity Federation(WIF)の設定。デプロイ全体で 1 つ。
type AnthropicConfig struct {
	// FederationRuleID はフェデレーションルールの ID(fdrl_ で始まる)。
	FederationRuleID string
	// OrganizationID は Anthropic の組織 ID。
	OrganizationID string
	// IdentityTokenFile は OIDC の ID トークンが置かれたファイルのパス。有無も中身も config では確かめない。
	IdentityTokenFile string
	// ServiceAccountID はサービスアカウントの ID(svac_ で始まる)。任意。
	ServiceAccountID string
	// WorkspaceID はワークスペースの ID(wrkspc_ で始まる、または default)。任意。
	WorkspaceID string
}

// Enabled はルール ID と組織 ID が両方あるときだけ true。
func (a AnthropicConfig) Enabled() bool {
	return a.FederationRuleID != "" && a.OrganizationID != ""
}

// GitHubConfig は GitHub 連携の設定。App はワークスペースごとに登録するので、App の値は持たない。
type GitHubConfig struct {
	// APIURL と WebURL はテストで差し替えるためのもの。既定は GitHub.com。
	APIURL string
	WebURL string
	// PublicURL は relaydesk の公開 URL(末尾の / は除く)。Webhook と App の Manifest の URL に使う。
	PublicURL string
	// SecretKey は秘密(App の秘密)を封じる AES-256 の鍵(32 バイト)。
	SecretKey []byte
}

// Integration は App ごとの GitHub 連携が有効かを返す。PUBLIC_URL と SECRET_ENCRYPTION_KEY が両方あるときだけ true。
func (g GitHubConfig) Integration() bool {
	return g.PublicURL != "" && len(g.SecretKey) != 0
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

	github := GitHubConfig{
		APIURL: valueOrDefault(getenv("GITHUB_API_URL"), defaultGitHubAPIURL),
		WebURL: valueOrDefault(getenv("GITHUB_WEB_URL"), defaultGitHubWebURL),
	}
	var err error
	github.PublicURL, github.SecretKey, err = loadIntegration(getenv)
	if err != nil {
		return Config{}, err
	}

	anthropic, err := loadAnthropic(getenv)
	if err != nil {
		return Config{}, err
	}

	mcpURL := strings.TrimRight(getenv("MCP_URL"), "/")
	if mcpURL != "" {
		if err := requireAbsoluteURL("MCP_URL", mcpURL); err != nil {
			return Config{}, err
		}
	}

	maxOpenConns, err := loadDatabaseMaxOpenConns(getenv("DATABASE_MAX_OPEN_CONNS"))
	if err != nil {
		return Config{}, err
	}

	replicas, err := loadStreamReplicas(getenv("EVENT_BUS_STREAM_REPLICAS"))
	if err != nil {
		return Config{}, err
	}

	maxPods, err := loadSandboxMaxPods(getenv("SANDBOX_MAX_PODS"))
	if err != nil {
		return Config{}, err
	}

	endpoint := valueOrDefault(getenv("STORAGE_ENDPOINT"), defaultStorageEndpoint)
	return Config{
		Port:                   valueOrDefault(getenv("PORT"), defaultPort),
		DatabaseURL:            valueOrDefault(getenv("DATABASE_URL"), defaultDatabaseURL),
		EventBusURL:            valueOrDefault(getenv("EVENT_BUS_URL"), defaultEventBusURL),
		DatabaseMaxOpenConns:   maxOpenConns,
		EventBusStreamReplicas: replicas,
		Auth:                   auth,
		GitHub:                 github,
		Anthropic:              anthropic,
		Sandbox: SandboxConfig{
			Namespace:    strings.TrimSpace(getenv("SANDBOX_NAMESPACE")),
			DefaultImage: valueOrDefault(strings.TrimSpace(getenv("SANDBOX_DEFAULT_IMAGE")), defaultSandboxImage()),
			MaxPods:      maxPods,
		},
		BootstrapAdminSubjects: splitList(getenv("BOOTSTRAP_ADMIN_SUBJECTS")),
		MCP:                    MCPConfig{URL: mcpURL},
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

// loadDatabaseMaxOpenConns は DATABASE_MAX_OPEN_CONNS を読む。空なら 7。4〜100 だけを受け付ける。worker は leader の
// advisory lock が最大 3 本を占め続けるので、3 以下では出来事の処理に使える接続が残らない。
func loadDatabaseMaxOpenConns(raw string) (int, error) {
	if raw == "" {
		return 7, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 4 || n > 100 {
		return 0, fmt.Errorf("DATABASE_MAX_OPEN_CONNS は 4〜100 の整数で指定する: %q", raw)
	}
	return n, nil
}

// loadStreamReplicas は EVENT_BUS_STREAM_REPLICAS を読む。空なら 1。JetStream の上限に合わせて 1〜5 だけを受け付ける。
func loadStreamReplicas(raw string) (int, error) {
	if raw == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 5 {
		return 0, fmt.Errorf("EVENT_BUS_STREAM_REPLICAS は 1〜5 の整数で指定する: %q", raw)
	}
	return n, nil
}

// loadSandboxMaxPods は SANDBOX_MAX_PODS を読む。空なら 3(作業場所の namespace の ResourceQuota の既定に合わせる)。
// 1〜100 だけを受け付ける。
func loadSandboxMaxPods(raw string) (int, error) {
	if raw == "" {
		return 3, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 100 {
		return 0, fmt.Errorf("SANDBOX_MAX_PODS は 1〜100 の整数で指定する: %q", raw)
	}
	return n, nil
}

// loadIntegration は PUBLIC_URL と SECRET_ENCRYPTION_KEY を読む。両方あれば GitHub 連携が有効、両方無ければ無効。
// 鍵だけならエラーにせず、鍵だけを返す(連携は無効のまま)。PUBLIC_URL だけ・鍵が base64 で
// 32 バイトにならないならエラー。エラーの文に鍵の値は入れない。
func loadIntegration(getenv func(string) string) (string, []byte, error) {
	publicURL := strings.TrimRight(getenv("PUBLIC_URL"), "/")
	encoded := getenv("SECRET_ENCRYPTION_KEY")
	switch {
	case publicURL == "" && encoded == "":
		return "", nil, nil
	case encoded == "":
		return "", nil, errors.New("PUBLIC_URL には SECRET_ENCRYPTION_KEY も必要")
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return "", nil, errors.New("SECRET_ENCRYPTION_KEY は 32 バイトを標準の base64 で指定する")
	}
	return publicURL, key, nil
}

// loadAnthropic は ANTHROPIC_* を読む(前後の空白は除く)。ルール ID と組織 ID が両方あれば有効、全部空なら無効。
// 片方だけ、接頭辞が違う、ルール ID と組織 ID が無いのに他の値だけがあるときはエラー(設定漏れを黙って無効にしない)。
func loadAnthropic(getenv func(string) string) (AnthropicConfig, error) {
	get := func(key string) string { return strings.TrimSpace(getenv(key)) }
	a := AnthropicConfig{
		IdentityTokenFile: get("ANTHROPIC_IDENTITY_TOKEN_FILE"),
		ServiceAccountID:  get("ANTHROPIC_SERVICE_ACCOUNT_ID"),
		WorkspaceID:       get("ANTHROPIC_WORKSPACE_ID"),
	}
	var err error
	if a.FederationRuleID, a.OrganizationID, err = loadAnthropicFederation(getenv); err != nil {
		return AnthropicConfig{}, err
	}
	if !a.Enabled() {
		if a.IdentityTokenFile != "" || a.ServiceAccountID != "" || a.WorkspaceID != "" {
			return AnthropicConfig{}, errors.New("ANTHROPIC_IDENTITY_TOKEN_FILE・ANTHROPIC_SERVICE_ACCOUNT_ID・ANTHROPIC_WORKSPACE_ID には ANTHROPIC_FEDERATION_RULE_ID と ANTHROPIC_ORGANIZATION_ID も必要")
		}
		return AnthropicConfig{}, nil
	}
	if a.ServiceAccountID != "" && !strings.HasPrefix(a.ServiceAccountID, "svac_") {
		return AnthropicConfig{}, errors.New("ANTHROPIC_SERVICE_ACCOUNT_ID は svac_ で始まる ID を指定する")
	}
	if a.WorkspaceID != "" && a.WorkspaceID != "default" && !strings.HasPrefix(a.WorkspaceID, "wrkspc_") {
		return AnthropicConfig{}, errors.New("ANTHROPIC_WORKSPACE_ID は wrkspc_ で始まる ID か default を指定する")
	}
	return a, nil
}

// loadAnthropicFederation は ANTHROPIC_FEDERATION_RULE_ID と ANTHROPIC_ORGANIZATION_ID を読む(前後の空白は除く。どちらも
// 秘密ではない)。両方空なら空のまま返す。片方だけ・ルール ID が fdrl_ で始まらないならエラー。
func loadAnthropicFederation(getenv func(string) string) (ruleID, orgID string, err error) {
	ruleID = strings.TrimSpace(getenv("ANTHROPIC_FEDERATION_RULE_ID"))
	orgID = strings.TrimSpace(getenv("ANTHROPIC_ORGANIZATION_ID"))
	switch {
	case ruleID == "" && orgID == "":
		return "", "", nil
	case orgID == "":
		return "", "", errors.New("ANTHROPIC_FEDERATION_RULE_ID には ANTHROPIC_ORGANIZATION_ID も必要")
	case ruleID == "":
		return "", "", errors.New("ANTHROPIC_ORGANIZATION_ID には ANTHROPIC_FEDERATION_RULE_ID も必要")
	case !strings.HasPrefix(ruleID, "fdrl_"):
		return "", "", errors.New("ANTHROPIC_FEDERATION_RULE_ID は fdrl_ で始まる ID を指定する")
	}
	return ruleID, orgID, nil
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
