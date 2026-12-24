import { defineConfig, devices } from "@playwright/test";
import { mcpURL } from "./support/mcp";

const baseURL = "http://localhost:58090";
const issuer = "http://localhost:58080/relaydesk";

// テストデータを作るとき(seed/make-seed.sh)だけ、作成の手順(make-seed)の project にする。
// ふだんの実行(mise run e2e)では tests/ の回帰テストだけを流す。
const makingSeed = process.env.E2E_MAKE_SEED === "1";

// server と worker が同じ config.Load で読む値。Playwright は process.env に重ねて渡すので、mise が .env.idp から読む
// AUTH_* と [env] の MCP_URL(開発用の値)や、シェルにある値で動かないよう、読む値をここで明示して上書きする。
const configEnv = {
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
  // これがあると承認画面と接続中のアプリの REST が有効になる。2 つ目の mcp モードの公開 URL。
  MCP_URL: mcpURL,
  BOOTSTRAP_ADMIN_SUBJECTS: "alice",
  // 両方空なら GitHub 連携は無効のまま起動する(config.go の loadIntegration)。
  PUBLIC_URL: "",
  SECRET_ENCRYPTION_KEY: "",
  // 以下も mise やシェルにある値で動かないよう、空にする(空は config.go の既定値。stream の写しは 1)。
  GITHUB_API_URL: "",
  GITHUB_WEB_URL: "",
  DATABASE_MAX_OPEN_CONNS: "",
  EVENT_BUS_STREAM_REPLICAS: "",
  ANTHROPIC_FEDERATION_RULE_ID: "",
  ANTHROPIC_ORGANIZATION_ID: "",
  ANTHROPIC_IDENTITY_TOKEN_FILE: "",
  ANTHROPIC_SERVICE_ACCOUNT_ID: "",
  ANTHROPIC_WORKSPACE_ID: "",
  SANDBOX_NAMESPACE: "",
  SANDBOX_DEFAULT_IMAGE: "",
  SANDBOX_MAX_PODS: "",
};

export default defineConfig({
  // 同じ DB を全テストで使うので、並べて流さない。
  workers: 1,
  // test.only を残したまま CI で流すと、その 1 本だけ通って緑になるので、CI では落とす。
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  // CI では再試行で通った(flaky な)テストも注釈で目立つよう github を足す。手元は既定の list のまま。
  reporter: process.env.CI ? [["github"], ["list"]] : "list",
  use: {
    baseURL,
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
    // 本物の claude.ai に要求を出さないよう、ブラウザから名前を引けなくする。mcp-consent のテストは context.route で
    // 戻り先を止めるが、route はリダイレクトで移った先には効かない(サーバが /oauth/authorize から 302 で直接返すと通る)。
    launchOptions: { args: ["--host-resolver-rules=MAP claude.ai ~NOTFOUND"] },
  },
  projects: makingSeed
    ? [{ name: "make-seed", testDir: "./seed", use: { ...devices["Desktop Chrome"] } }]
    : [{ name: "chromium", testDir: "./tests", use: { ...devices["Desktop Chrome"] } }],
  webServer: [
    // REST・SPA の口(server モード)。
    {
      // run.sh がビルドした、SPA を埋め込んだバイナリ。
      command: "./.bin/relaydesk server",
      url: `${baseURL}/healthz`,
      reuseExistingServer: false,
      timeout: 120_000,
      // サーバは起動の失敗も含めてログ(slog)をすべて stdout に出し、stderr には使い方しか出さない
      // (server/cmd/relaydesk/main.go)。401 の理由などの手がかりを残すため stdout も流す。
      stdout: "pipe",
      stderr: "pipe",
      env: configEnv,
    },
    // MCP と OAuth の口(mcp モード)。表とロール relaydesk_mcp への付与は server の起動(migrate)が作るので、
    // server の後に置く。Playwright は webServer を配列の順に起動し、url が応答するまで待ってから次を起動する。
    {
      command: "./.bin/relaydesk mcp",
      url: `${mcpURL}/healthz`,
      reuseExistingServer: false,
      timeout: 120_000,
      stdout: "pipe",
      stderr: "pipe",
      env: {
        PORT: new URL(mcpURL).port,
        // 本番と同じく、付与を絞ったロールで繋ぐ(DDL を持つロールだと起動しない)。
        DATABASE_URL: "postgres://relaydesk_mcp:relaydesk_mcp@localhost:55432/relaydesk?sslmode=disable",
        EVENT_BUS_URL: "nats://localhost:54222",
        MCP_URL: mcpURL,
        // /oauth/authorize が承認画面(SPA)へ送る先。
        PUBLIC_URL: baseURL,
        // mise やシェルにある値で動かないよう、空にする。
        GITHUB_WEB_URL: "",
        ANTHROPIC_FEDERATION_RULE_ID: "",
        ANTHROPIC_ORGANIZATION_ID: "",
      },
    },
    // ルール(自動化)を実行する worker モード。表は server の起動(migrate)が作るので server の後に置く。
    // HTTP の口が無いので、url の代わりに起動のログ(server/cmd/relaydesk/main.go の runWorker)が出るまで待つ。
    // これより後に積まれた出来事は、送信箱と JetStream の stream に残るので、受け始める前のものも処理される。
    {
      command: "./.bin/relaydesk worker",
      wait: { stdout: /"msg":"worker started"/ },
      timeout: 120_000,
      stdout: "pipe",
      stderr: "pipe",
      env: configEnv,
    },
  ],
});
