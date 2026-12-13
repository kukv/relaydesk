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
	if cfg.GitHub.Integration() || !cfg.GitHub.Secrets() {
		t.Errorf("Integration() = %v, Secrets() = %v", cfg.GitHub.Integration(), cfg.GitHub.Secrets())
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
		if !cfg.GitHub.Secrets() {
			t.Error("Secrets() = false")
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
