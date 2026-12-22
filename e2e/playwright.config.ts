import { defineConfig, devices } from "@playwright/test";

const baseURL = "http://localhost:58090";
const issuer = "http://localhost:58080/relaydesk";

export default defineConfig({
  testDir: "./tests",
  // 同じ DB を全テストで使うので、並べて流さない。
  workers: 1,
  retries: process.env.CI ? 1 : 0,
  use: {
    baseURL,
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
  webServer: {
    // run.sh がビルドした、SPA を埋め込んだバイナリ。
    command: "./.bin/relaydesk server",
    url: `${baseURL}/healthz`,
    reuseExistingServer: false,
    timeout: 120_000,
    // サーバは起動の失敗も含めてログ(slog)をすべて stdout に出し、stderr には使い方しか出さない
    // (server/cmd/relaydesk/main.go)。401 の理由などの手がかりを残すため stdout も流す。
    stdout: "pipe",
    stderr: "pipe",
    // Playwright は process.env に重ねて渡す。mise が .env.idp から読む AUTH_* と [env] の MCP_URL(開発用の値)や、
    // シェルにある値で動かないよう、サーバが読む値をここで明示して上書きする(MCP_URL は空にして MCP の口を切る)。
    env: {
      PORT: "58090",
      DATABASE_URL: "postgres://relaydesk:relaydesk@localhost:55432/relaydesk?sslmode=disable",
      EVENT_BUS_URL: "nats://localhost:54222",
      STORAGE_ENDPOINT: "http://localhost:53900",
      STORAGE_PUBLIC_ENDPOINT: "http://localhost:53900",
      // docker/garage-init.sh が用意する固定の値(server/internal/config/config.go の既定値と同じ)。
      STORAGE_REGION: "garage",
      STORAGE_BUCKET: "relaydesk-attachments",
      STORAGE_ACCESS_KEY: "GKdeadbeefdeadbeefdeadbeef",
      STORAGE_SECRET_KEY: "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
      AUTH_ISSUER: issuer,
      AUTH_AUDIENCE: "relaydesk-e2e",
      // 偽の IdP の discovery(/.well-known/openid-configuration)の jwks_uri と userinfo_endpoint。
      AUTH_JWKS_URL: `${issuer}/jwks`,
      AUTH_USERINFO_URL: `${issuer}/userinfo`,
      AUTH_CLIENT_ID: "relaydesk-e2e",
      AUTH_REDIRECT_URI: `${baseURL}/auth/callback`,
      AUTH_POST_LOGOUT_REDIRECT_URI: `${baseURL}/`,
      AUTH_EXTRA_SCOPES: "",
      MCP_URL: "",
      BOOTSTRAP_ADMIN_SUBJECTS: "alice",
      // 両方空なら GitHub 連携は無効のまま起動する(config.go の loadIntegration)。
      PUBLIC_URL: "",
      SECRET_ENCRYPTION_KEY: "",
    },
  },
});
