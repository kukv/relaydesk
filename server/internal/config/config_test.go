package config

import (
	"bytes"
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
)

// requiredEnv は Load が必須とする環境変数の最小セット。
func requiredEnv() map[string]string {
	return map[string]string{
		"AUTH_ISSUER":       "http://idp.localhost",
		"AUTH_AUDIENCE":     "relaydesk",
		"AUTH_JWKS_URL":     "http://idp.localhost/keys",
		"AUTH_USERINFO_URL": "http://idp.localhost/userinfo",
		"AUTH_CLIENT_ID":    "client",
		"AUTH_REDIRECT_URI": "http://localhost:8090/callback",
	}
}

func getenvFrom(env map[string]string) func(string) string {
	return func(k string) string { return env[k] }
}

func TestLoad_RequiresAuth(t *testing.T) {
	for _, name := range []string{
		"AUTH_ISSUER",
		"AUTH_AUDIENCE",
		"AUTH_JWKS_URL",
		"AUTH_USERINFO_URL",
		"AUTH_CLIENT_ID",
		"AUTH_REDIRECT_URI",
	} {
		t.Run(name, func(t *testing.T) {
			env := requiredEnv()
			env[name] = ""
			_, err := Load(getenvFrom(env))
			if err == nil {
				t.Fatal("エラーになるはずが nil")
			}
			if !strings.Contains(err.Error(), name) {
				t.Errorf("エラー文に %s が入っていない: %v", name, err)
			}
		})
	}
}

func TestLoad_Defaults(t *testing.T) {
	cfg, err := Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != "8090" {
		t.Errorf("Port = %q", cfg.Port)
	}
	want := "postgres://relaydesk:relaydesk@localhost:5432/relaydesk?sslmode=disable"
	if cfg.DatabaseURL != want {
		t.Errorf("DatabaseURL = %q", cfg.DatabaseURL)
	}
}

func TestAuthConfig_Scope(t *testing.T) {
	const base = "openid profile email offline_access"
	tests := []struct {
		name  string
		extra string
		want  string
	}{
		{"空", "", base},
		{"2 つ", "a b", base + " a b"},
		{"前後と連続の空白", "  a   b  ", base + " a b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := requiredEnv()
			env["AUTH_EXTRA_SCOPES"] = tt.extra
			cfg, err := Load(getenvFrom(env))
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Auth.Scope(); got != tt.want {
				t.Errorf("Scope() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoad_BootstrapAdminSubjects(t *testing.T) {
	env := requiredEnv()
	env["BOOTSTRAP_ADMIN_SUBJECTS"] = " s1, ,s2 "
	cfg, err := Load(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"s1", "s2"}; !reflect.DeepEqual(cfg.BootstrapAdminSubjects, want) {
		t.Errorf("BootstrapAdminSubjects = %v, want %v", cfg.BootstrapAdminSubjects, want)
	}

	cfg, err = Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.BootstrapAdminSubjects) != 0 {
		t.Errorf("未設定なら空のはず: %v", cfg.BootstrapAdminSubjects)
	}
}

func TestLoad_EventBusURL(t *testing.T) {
	cfg, err := Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EventBusURL != "nats://localhost:4222" {
		t.Errorf("既定の EventBusURL = %q", cfg.EventBusURL)
	}

	env := requiredEnv()
	env["EVENT_BUS_URL"] = "nats://nats.example:4222"
	cfg, err = Load(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EventBusURL != "nats://nats.example:4222" {
		t.Errorf("上書きした EventBusURL = %q", cfg.EventBusURL)
	}
}

func TestLoad_EventBusStreamReplicas(t *testing.T) {
	cfg, err := Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EventBusStreamReplicas != 1 {
		t.Errorf("既定の EventBusStreamReplicas = %d", cfg.EventBusStreamReplicas)
	}

	env := requiredEnv()
	env["EVENT_BUS_STREAM_REPLICAS"] = "3"
	cfg, err = Load(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EventBusStreamReplicas != 3 {
		t.Errorf("上書きした EventBusStreamReplicas = %d", cfg.EventBusStreamReplicas)
	}

	for _, bad := range []string{"0", "6", "-1", "three"} {
		env := requiredEnv()
		env["EVENT_BUS_STREAM_REPLICAS"] = bad
		if _, err := Load(getenvFrom(env)); err == nil {
			t.Errorf("EVENT_BUS_STREAM_REPLICAS=%q でエラーにならない", bad)
		}
	}
}

func TestLoad_StorageDefaults(t *testing.T) {
	cfg, err := Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatal(err)
	}
	// compose.yml の Garage と docker/garage-init.sh の固定キーに合わせる。
	want := StorageConfig{
		Endpoint:       "http://localhost:3900",
		PublicEndpoint: "http://localhost:3900",
		Region:         "garage",
		Bucket:         "relaydesk-attachments",
		AccessKey:      "GKdeadbeefdeadbeefdeadbeef",
		SecretKey:      "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
	}
	if cfg.Storage != want {
		t.Errorf("Storage = %+v, want %+v", cfg.Storage, want)
	}
}

func TestLoad_StorageOverrides(t *testing.T) {
	env := requiredEnv()
	env["STORAGE_ENDPOINT"] = "http://garage:3900"
	env["STORAGE_REGION"] = "r1"
	env["STORAGE_BUCKET"] = "b1"
	env["STORAGE_ACCESS_KEY"] = "ak"
	env["STORAGE_SECRET_KEY"] = "sk"
	cfg, err := Load(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	want := StorageConfig{
		Endpoint:       "http://garage:3900",
		PublicEndpoint: "http://garage:3900",
		Region:         "r1",
		Bucket:         "b1",
		AccessKey:      "ak",
		SecretKey:      "sk",
	}
	if cfg.Storage != want {
		t.Errorf("PublicEndpoint 未設定なら Endpoint を使うはず: %+v", cfg.Storage)
	}

	env["STORAGE_PUBLIC_ENDPOINT"] = "https://files.example"
	cfg, err = Load(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Storage.PublicEndpoint != "https://files.example" || cfg.Storage.Endpoint != "http://garage:3900" {
		t.Errorf("Storage = %+v", cfg.Storage)
	}
}

// GitHub の API と画面の URL は、既定が GitHub.com で、環境変数で差し替えられる。
func TestLoad_GitHubURLs(t *testing.T) {
	cfg, err := Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GitHub.APIURL != "https://api.github.com" || cfg.GitHub.WebURL != "https://github.com" {
		t.Errorf("URL の既定 = %q, %q", cfg.GitHub.APIURL, cfg.GitHub.WebURL)
	}
	env := requiredEnv()
	env["GITHUB_API_URL"] = "http://localhost:9999"
	env["GITHUB_WEB_URL"] = "http://localhost:9998"
	if cfg, err = Load(getenvFrom(env)); err != nil {
		t.Fatal(err)
	}
	if cfg.GitHub.APIURL != "http://localhost:9999" || cfg.GitHub.WebURL != "http://localhost:9998" {
		t.Errorf("URL = %q, %q", cfg.GitHub.APIURL, cfg.GitHub.WebURL)
	}
}

func TestLoad_SecretKeyOnly(t *testing.T) {
	env := requiredEnv()
	env["SECRET_ENCRYPTION_KEY"] = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	cfg, err := Load(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GitHub.Integration() || len(cfg.GitHub.SecretKey) != 32 {
		t.Errorf("Integration() = %v, SecretKey の長さ = %d", cfg.GitHub.Integration(), len(cfg.GitHub.SecretKey))
	}
}

func TestLoad_PublicURLOnly(t *testing.T) {
	env := requiredEnv()
	env["PUBLIC_URL"] = "https://relaydesk.example"
	_, err := Load(getenvFrom(env))
	if err == nil || !strings.Contains(err.Error(), "SECRET_ENCRYPTION_KEY") {
		t.Errorf("エラー = %v", err)
	}
}

func TestLoad_GitHubIntegration(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	t.Run("both set", func(t *testing.T) {
		env := requiredEnv()
		env["PUBLIC_URL"] = "https://relaydesk.example/"
		env["SECRET_ENCRYPTION_KEY"] = key
		cfg, err := Load(getenvFrom(env))
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.GitHub.Integration() {
			t.Error("Integration() = false")
		}
		if cfg.GitHub.PublicURL != "https://relaydesk.example" {
			t.Errorf("PublicURL = %q", cfg.GitHub.PublicURL)
		}
		if len(cfg.GitHub.SecretKey) != 32 {
			t.Errorf("SecretKey の長さ = %d", len(cfg.GitHub.SecretKey))
		}
	})
	t.Run("none set", func(t *testing.T) {
		cfg, err := Load(getenvFrom(requiredEnv()))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.GitHub.Integration() {
			t.Error("Integration() = true")
		}
	})
	t.Run("only key", func(t *testing.T) {
		env := requiredEnv()
		env["SECRET_ENCRYPTION_KEY"] = key
		cfg, err := Load(getenvFrom(env))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.GitHub.Integration() {
			t.Error("Integration() = true")
		}
		if len(cfg.GitHub.SecretKey) != 32 {
			t.Errorf("SecretKey の長さ = %d", len(cfg.GitHub.SecretKey))
		}
	})
	t.Run("only public url", func(t *testing.T) {
		env := requiredEnv()
		env["PUBLIC_URL"] = "https://relaydesk.example"
		_, err := Load(getenvFrom(env))
		if err == nil || !strings.Contains(err.Error(), "SECRET_ENCRYPTION_KEY") {
			t.Errorf("SECRET_ENCRYPTION_KEY が無いときのエラー = %v", err)
		}
	})
	t.Run("bad key length", func(t *testing.T) {
		bad := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 31))
		for _, k := range []string{bad, "not base64 !!"} {
			env := requiredEnv()
			env["PUBLIC_URL"] = "https://relaydesk.example"
			env["SECRET_ENCRYPTION_KEY"] = k
			_, err := Load(getenvFrom(env))
			if err == nil {
				t.Fatalf("%q でエラーにならない", k)
			}
			if strings.Contains(err.Error(), k) {
				t.Errorf("エラー文に鍵の値が入っている: %v", err)
			}
		}
	})
}

func TestLoad_Anthropic_Disabled(t *testing.T) {
	cfg, err := Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Anthropic.Enabled() {
		t.Errorf("5 つとも空なのに有効: %+v", cfg.Anthropic)
	}
}

func TestLoad_Anthropic_Enabled(t *testing.T) {
	env := requiredEnv()
	env["ANTHROPIC_FEDERATION_RULE_ID"] = "fdrl_example"
	env["ANTHROPIC_ORGANIZATION_ID"] = "00000000-0000-0000-0000-000000000000"
	env["ANTHROPIC_IDENTITY_TOKEN_FILE"] = "/var/run/secrets/anthropic.com/token"
	env["ANTHROPIC_SERVICE_ACCOUNT_ID"] = "svac_example"
	env["ANTHROPIC_WORKSPACE_ID"] = "wrkspc_example"
	cfg, err := Load(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	want := AnthropicConfig{
		FederationRuleID:  "fdrl_example",
		OrganizationID:    "00000000-0000-0000-0000-000000000000",
		IdentityTokenFile: "/var/run/secrets/anthropic.com/token",
		ServiceAccountID:  "svac_example",
		WorkspaceID:       "wrkspc_example",
	}
	if cfg.Anthropic != want {
		t.Errorf("Anthropic = %+v", cfg.Anthropic)
	}
	if !cfg.Anthropic.Enabled() {
		t.Error("有効になるはずが無効")
	}
}

func TestLoad_Anthropic_Partial(t *testing.T) {
	tests := []struct {
		name, key, value, want string
	}{
		// 足りない方の変数を、エラー文の「〜も必要」で示す。
		{"ルール ID だけ", "ANTHROPIC_FEDERATION_RULE_ID", "fdrl_example", "ANTHROPIC_FEDERATION_RULE_ID には ANTHROPIC_ORGANIZATION_ID も必要"},
		{"組織 ID だけ", "ANTHROPIC_ORGANIZATION_ID", "00000000-0000-0000-0000-000000000000", "ANTHROPIC_ORGANIZATION_ID には ANTHROPIC_FEDERATION_RULE_ID も必要"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := requiredEnv()
			env[tt.key] = tt.value
			_, err := Load(getenvFrom(env))
			if err == nil {
				t.Fatal("エラーになるはずが nil")
			}
			if err.Error() != tt.want {
				t.Errorf("エラー文 = %q, want %q", err, tt.want)
			}
		})
	}
}

func TestLoad_Anthropic_BadPrefix(t *testing.T) {
	base := map[string]string{
		"ANTHROPIC_FEDERATION_RULE_ID": "fdrl_example",
		"ANTHROPIC_ORGANIZATION_ID":    "00000000-0000-0000-0000-000000000000",
	}
	tests := []struct {
		name, key, value, mention string
	}{
		{"ルール ID", "ANTHROPIC_FEDERATION_RULE_ID", "rule_x", "fdrl_"},
		{"SA ID", "ANTHROPIC_SERVICE_ACCOUNT_ID", "sa_x", "svac_"},
		{"ワークスペース ID", "ANTHROPIC_WORKSPACE_ID", "ws_x", "wrkspc_"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := requiredEnv()
			for k, v := range base {
				env[k] = v
			}
			env[tt.key] = tt.value
			_, err := Load(getenvFrom(env))
			if err == nil {
				t.Fatal("エラーになるはずが nil")
			}
			if !strings.Contains(err.Error(), tt.mention) {
				t.Errorf("エラー文に %s が入っていない: %v", tt.mention, err)
			}
		})
	}

	t.Run("default は通る", func(t *testing.T) {
		env := requiredEnv()
		for k, v := range base {
			env[k] = v
		}
		env["ANTHROPIC_WORKSPACE_ID"] = "default"
		cfg, err := Load(getenvFrom(env))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Anthropic.WorkspaceID != "default" {
			t.Errorf("WorkspaceID = %q", cfg.Anthropic.WorkspaceID)
		}
	})
}

func TestLoad_Anthropic_OptionalWithoutEnabled(t *testing.T) {
	for name, value := range map[string]string{
		"ANTHROPIC_IDENTITY_TOKEN_FILE": "/var/run/secrets/anthropic.com/token",
		"ANTHROPIC_SERVICE_ACCOUNT_ID":  "svac_example",
		"ANTHROPIC_WORKSPACE_ID":        "wrkspc_example",
	} {
		t.Run(name, func(t *testing.T) {
			env := requiredEnv()
			env[name] = value
			_, err := Load(getenvFrom(env))
			if err == nil {
				t.Fatal("エラーになるはずが nil")
			}
			// 片方だけのときの文ではなく、ルール ID と組織 ID の両方が要ると示す文になる。
			want := "ANTHROPIC_IDENTITY_TOKEN_FILE・ANTHROPIC_SERVICE_ACCOUNT_ID・ANTHROPIC_WORKSPACE_ID には ANTHROPIC_FEDERATION_RULE_ID と ANTHROPIC_ORGANIZATION_ID も必要"
			if err.Error() != want {
				t.Errorf("エラー文 = %q, want %q", err, want)
			}
		})
	}
}

// 値の前後の空白(ファイルから読んだ値の末尾の改行など)は除いてから確かめる。
func TestLoad_Anthropic_TrimSpace(t *testing.T) {
	env := requiredEnv()
	env["ANTHROPIC_FEDERATION_RULE_ID"] = "fdrl_example\n"
	env["ANTHROPIC_ORGANIZATION_ID"] = " 00000000-0000-0000-0000-000000000000 "
	env["ANTHROPIC_IDENTITY_TOKEN_FILE"] = "/var/run/secrets/anthropic.com/token\n"
	env["ANTHROPIC_SERVICE_ACCOUNT_ID"] = "\tsvac_example"
	env["ANTHROPIC_WORKSPACE_ID"] = "default\n"
	cfg, err := Load(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	want := AnthropicConfig{
		FederationRuleID:  "fdrl_example",
		OrganizationID:    "00000000-0000-0000-0000-000000000000",
		IdentityTokenFile: "/var/run/secrets/anthropic.com/token",
		ServiceAccountID:  "svac_example",
		WorkspaceID:       "default",
	}
	if cfg.Anthropic != want {
		t.Errorf("Anthropic = %+v", cfg.Anthropic)
	}
}

// 空白だけの値は空とみなす(全部空白なら無効)。
func TestLoad_Anthropic_BlankIsEmpty(t *testing.T) {
	env := requiredEnv()
	env["ANTHROPIC_FEDERATION_RULE_ID"] = " "
	env["ANTHROPIC_ORGANIZATION_ID"] = "\n"
	cfg, err := Load(getenvFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Anthropic.Enabled() {
		t.Errorf("空白だけなのに有効: %+v", cfg.Anthropic)
	}
}

func TestLoadSandbox(t *testing.T) {
	cfg, err := Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Sandbox.Enabled() {
		t.Error("sandbox must be disabled without SANDBOX_NAMESPACE")
	}
	if cfg.Sandbox.DefaultImage != "ghcr.io/kukv/relaydesk-sandbox:latest" {
		t.Errorf("default image = %q", cfg.Sandbox.DefaultImage)
	}

	env := requiredEnv()
	env["SANDBOX_NAMESPACE"] = " relaydesk-sandbox "
	env["SANDBOX_DEFAULT_IMAGE"] = "registry.example/sandbox:1"
	cfg, err = Load(getenvFrom(env))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Sandbox.Enabled() || cfg.Sandbox.Namespace != "relaydesk-sandbox" {
		t.Errorf("namespace = %q, enabled = %v", cfg.Sandbox.Namespace, cfg.Sandbox.Enabled())
	}
	if cfg.Sandbox.DefaultImage != "registry.example/sandbox:1" {
		t.Errorf("image = %q", cfg.Sandbox.DefaultImage)
	}
}

// リリースのビルドが埋めた版があれば、既定のイメージはその版のタグになる。
func TestLoadSandbox_DefaultImageFollowsVersion(t *testing.T) {
	prev := version
	version = "1.2.3"
	t.Cleanup(func() { version = prev })
	cfg, err := Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Sandbox.DefaultImage != "ghcr.io/kukv/relaydesk-sandbox:1.2.3" {
		t.Errorf("default image = %q", cfg.Sandbox.DefaultImage)
	}
}

// SANDBOX_MAX_PODS は作業場所の Pod の枠。空なら 3、1〜100 の整数だけを受け付ける。
func TestLoad_SandboxMaxPods(t *testing.T) {
	cfg, err := Load(getenvFrom(requiredEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sandbox.MaxPods != 3 {
		t.Errorf("既定の MaxPods = %d", cfg.Sandbox.MaxPods)
	}

	for raw, want := range map[string]int{"1": 1, "5": 5, "100": 100} {
		env := requiredEnv()
		env["SANDBOX_MAX_PODS"] = raw
		cfg, err := Load(getenvFrom(env))
		if err != nil {
			t.Fatalf("SANDBOX_MAX_PODS=%q: %v", raw, err)
		}
		if cfg.Sandbox.MaxPods != want {
			t.Errorf("SANDBOX_MAX_PODS=%q で MaxPods = %d", raw, cfg.Sandbox.MaxPods)
		}
	}

	for _, bad := range []string{"0", "101", "-1", "abc"} {
		env := requiredEnv()
		env["SANDBOX_MAX_PODS"] = bad
		if _, err := Load(getenvFrom(env)); err == nil {
			t.Errorf("SANDBOX_MAX_PODS=%q でエラーにならない", bad)
		}
	}
}

// DATABASE_MAX_OPEN_CONNS は 1 プロセスの DB の接続の上限。空なら 7、4〜100 の整数だけを受け付ける。
func TestLoad_DatabaseMaxOpenConns(t *testing.T) {
	for raw, want := range map[string]int{"": 7, "4": 4, "10": 10, "100": 100} {
		env := requiredEnv()
		env["DATABASE_MAX_OPEN_CONNS"] = raw
		cfg, err := Load(getenvFrom(env))
		if err != nil {
			t.Fatalf("DATABASE_MAX_OPEN_CONNS=%q: %v", raw, err)
		}
		if cfg.DatabaseMaxOpenConns != want {
			t.Errorf("DATABASE_MAX_OPEN_CONNS=%q で DatabaseMaxOpenConns = %d, want %d", raw, cfg.DatabaseMaxOpenConns, want)
		}
	}

	for _, bad := range []string{"0", "3", "101", "-1", "abc"} {
		env := requiredEnv()
		env["DATABASE_MAX_OPEN_CONNS"] = bad
		if _, err := Load(getenvFrom(env)); err == nil {
			t.Errorf("DATABASE_MAX_OPEN_CONNS=%q でエラーにならない", bad)
		}
	}
}

func TestConfig_MCPEnabled(t *testing.T) {
	for _, tc := range []struct {
		mcpURL string
		want   bool
	}{
		{"", false},
		{"https://mcp.example/", true},
	} {
		env := requiredEnv()
		env["MCP_URL"] = tc.mcpURL
		cfg, err := Load(getenvFrom(env))
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.MCPEnabled(); got != tc.want {
			t.Errorf("MCP_URL=%q: MCPEnabled() = %v, want %v", tc.mcpURL, got, tc.want)
		}
		// 末尾の / は除く。
		if tc.want && cfg.MCP.URL != "https://mcp.example" {
			t.Errorf("MCP.URL = %q", cfg.MCP.URL)
		}
	}
}

// server の MCP_URL は任意だが、渡すなら scheme と host のある絶対 URL に限る。
func TestLoad_MCPURLMustBeAbsolute(t *testing.T) {
	for _, bad := range []string{"mcp.example", "/mcp", "https://", "localhost:8091"} {
		env := requiredEnv()
		env["MCP_URL"] = bad
		if _, err := Load(getenvFrom(env)); err == nil || !strings.Contains(err.Error(), "MCP_URL") {
			t.Errorf("MCP_URL=%q: err = %v, want mention of MCP_URL", bad, err)
		}
	}
}

// mcp モードは鍵・GitHub・Anthropic の秘密と任意の値・AUTH_* を読まない(Anthropic はルール ID と組織 ID だけを読む)。
// MCP_URL と PUBLIC_URL が揃わなければ起動しない。
func TestLoadMCP(t *testing.T) {
	base := func() map[string]string {
		return map[string]string{"MCP_URL": "https://mcp.example/", "PUBLIC_URL": "https://relaydesk.example//"}
	}

	t.Run("MCP_URL と PUBLIC_URL があれば鍵が無くても読める", func(t *testing.T) {
		env := base()
		// server なら loadIntegration が落とす組み合わせ(PUBLIC_URL だけ)や、壊れた値も mcp モードは読まない。
		env["EVENT_BUS_STREAM_REPLICAS"] = "99"
		// Anthropic の秘密(トークンのファイル)と任意の値は読まないので、ルール ID と組織 ID が無くてもエラーにしない。
		env["ANTHROPIC_IDENTITY_TOKEN_FILE"] = "/var/run/secrets/anthropic.com/token"
		env["ANTHROPIC_SERVICE_ACCOUNT_ID"] = "broken"
		cfg, err := LoadMCP(getenvFrom(env))
		if err != nil {
			t.Fatal(err)
		}
		want := MCPModeConfig{
			Port: defaultPort, DatabaseURL: defaultDatabaseURL, EventBusURL: defaultEventBusURL,
			PublicURL: "https://relaydesk.example", MCPURL: "https://mcp.example", GitHubWebURL: defaultGitHubWebURL,
		}
		if cfg != want {
			t.Errorf("got %+v, want %+v", cfg, want)
		}
	})

	t.Run("PORT・DATABASE_URL・EVENT_BUS_URL・GITHUB_WEB_URL を読む", func(t *testing.T) {
		env := base()
		env["PORT"], env["DATABASE_URL"], env["EVENT_BUS_URL"] = "8091", "postgres://mcp@db/relaydesk", "nats://nats:4222"
		env["GITHUB_WEB_URL"] = "https://ghe.example"
		cfg, err := LoadMCP(getenvFrom(env))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Port != "8091" || cfg.DatabaseURL != "postgres://mcp@db/relaydesk" || cfg.EventBusURL != "nats://nats:4222" || cfg.GitHubWebURL != "https://ghe.example" {
			t.Errorf("got %+v", cfg)
		}
	})

	for _, name := range []string{"MCP_URL", "PUBLIC_URL"} {
		for _, bad := range []string{"mcp.example", "/mcp", "https://", "localhost:8091", "://mcp.example"} {
			t.Run(name+" が絶対 URL でなければエラー: "+bad, func(t *testing.T) {
				env := base()
				env[name] = bad
				_, err := LoadMCP(getenvFrom(env))
				if err == nil || !strings.Contains(err.Error(), name) {
					t.Errorf("err = %v, want mention of %s", err, name)
				}
			})
		}
	}

	t.Run("ルール ID と組織 ID だけを読み、揃えばエージェントが有効", func(t *testing.T) {
		env := base()
		env["ANTHROPIC_FEDERATION_RULE_ID"] = " fdrl_example\n"
		env["ANTHROPIC_ORGANIZATION_ID"] = "00000000-0000-0000-0000-000000000000"
		env["ANTHROPIC_IDENTITY_TOKEN_FILE"] = "/var/run/secrets/anthropic.com/token"
		env["ANTHROPIC_SERVICE_ACCOUNT_ID"] = "svac_example"
		env["ANTHROPIC_WORKSPACE_ID"] = "wrkspc_example"
		read := map[string]bool{}
		cfg, err := LoadMCP(func(k string) string { read[k] = true; return env[k] })
		if err != nil {
			t.Fatal(err)
		}
		want := AnthropicConfig{FederationRuleID: "fdrl_example", OrganizationID: "00000000-0000-0000-0000-000000000000"}
		if cfg.Anthropic != want || !cfg.Anthropic.Enabled() {
			t.Errorf("Anthropic = %+v", cfg.Anthropic)
		}
		for _, k := range []string{"ANTHROPIC_IDENTITY_TOKEN_FILE", "ANTHROPIC_SERVICE_ACCOUNT_ID", "ANTHROPIC_WORKSPACE_ID"} {
			if read[k] {
				t.Errorf("%s を読んだ", k)
			}
		}
	})

	t.Run("ルール ID と組織 ID が無ければエージェントは無効", func(t *testing.T) {
		cfg, err := LoadMCP(getenvFrom(base()))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Anthropic.Enabled() {
			t.Errorf("Anthropic = %+v", cfg.Anthropic)
		}
	})

	// server と同じ検証(片方だけ・接頭辞の違いはエラー)。
	for _, tc := range []struct{ name, rule, org, want string }{
		{"ルール ID だけ", "fdrl_example", "", "ANTHROPIC_FEDERATION_RULE_ID には ANTHROPIC_ORGANIZATION_ID も必要"},
		{"組織 ID だけ", "", "00000000-0000-0000-0000-000000000000", "ANTHROPIC_ORGANIZATION_ID には ANTHROPIC_FEDERATION_RULE_ID も必要"},
		{"ルール ID の接頭辞が違う", "rule_x", "00000000-0000-0000-0000-000000000000", "ANTHROPIC_FEDERATION_RULE_ID は fdrl_ で始まる ID を指定する"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := base()
			env["ANTHROPIC_FEDERATION_RULE_ID"], env["ANTHROPIC_ORGANIZATION_ID"] = tc.rule, tc.org
			_, err := LoadMCP(getenvFrom(env))
			if err == nil || err.Error() != tc.want {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}

	for _, name := range []string{"MCP_URL", "PUBLIC_URL"} {
		t.Run(name+" が無ければエラー", func(t *testing.T) {
			env := base()
			env[name] = ""
			_, err := LoadMCP(getenvFrom(env))
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("err = %v, want mention of %s", err, name)
			}
		})
	}
}
