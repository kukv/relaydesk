import { expect, type Page, test } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { subscribed, trackEventStreams } from "../support/events";
import { signInFromWelcome } from "../support/login";
import {
  authorizeUrl,
  catchRedirects,
  claudeRedirect,
  connectMcp,
  exchangeCode,
  initializeMessage,
  loopbackRedirect,
  type McpClient,
  postMcp,
  redirectedParams,
  registerClient,
} from "../support/mcp";
import { openSeededProjectFromHome } from "../support/seeded";
import { unique } from "../support/unique";
import { alice } from "../support/users";

// MCP のクライアントの接続を確かめる: 登録 → 認可 → ログイン → 承認画面 → 許可・拒否 → トークンで /mcp を使う。
// 道具ごとの動き・リフレッシュ・取り消しは Go のテスト(TestMCPServer_EndToEnd と mcpapi)が確かめるので、ここでは
// 画面を通して使えるようになることと、プロセスをまたぐ経路だけを見る。
// 接続はほかのテストや前の実行の分も溜まるので、アプリは一意の名前で登録して、その名前で行を取る。

const expiredMessage = "この承認の依頼は期限切れか、すでに処理されました";

// 認可の URL を開き、承認画面が出るまで待つ。未ログインならウェルカム画面を経るので、signIn を渡す。
async function openConsent(page: Page, client: McpClient, { signIn = false } = {}): Promise<void> {
  await page.goto(authorizeUrl(client));
  if (signIn) await signInFromWelcome(page, alice);
  await expect(page.getByRole("heading", { name: "アプリの接続を承認する" })).toBeVisible();
}

// 承認画面で許可して、戻り先に付いてきた認可コードを返す。
async function approve(page: Page, client: McpClient): Promise<string> {
  await page.getByRole("button", { name: "許可する" }).click();
  const params = await redirectedParams(page, client);
  expect(params.get("state")).toBe(client.state);
  const code = params.get("code");
  expect(code).toBeTruthy();
  return code!;
}

const connection = (page: Page, name: string) => page.getByRole("listitem").filter({ hasText: name });

test("PC のアプリを許可すると MCP が使え、接続中のアプリから切断すると使えなくなる", async ({ page, request }) => {
  const name = unique("PC のアプリ");
  // 登録は port なし、認可は port 付き(loopback は port を無視して照合する)
  const registered = await registerClient(request, name, "http://127.0.0.1/callback");
  const client = { ...registered, redirectUri: loopbackRedirect };
  await catchRedirects(page, client.redirectUri);

  await openConsent(page, client, { signIn: true });
  await expect(page.getByText("この PC で動いているアプリ", { exact: true })).toBeVisible();
  await expect(page.getByText(new URL(loopbackRedirect).host, { exact: true })).toBeVisible();
  await expect(page.getByText(`アプリが名乗っている名前: ${name}`, { exact: true })).toBeVisible();

  const token = await exchangeCode(request, client, await approve(page, client));
  const call = await connectMcp(request, token);
  const { workspaces } = await call<{ workspaces: { name: string }[] }>("list_workspaces");
  expect(workspaces.map((w) => w.name)).toContain(seed.workspace);

  // アカウントのメニューから接続中のアプリを開いて切断する
  await page.goto("/");
  await page.getByRole("button", { name: /^アカウントのメニュー/ }).click();
  await page.getByRole("menuitem", { name: "接続中のアプリ" }).click();
  await expect(page.getByRole("heading", { name: "接続中のアプリ", level: 1 })).toBeVisible();
  await expect(connection(page, name)).toBeVisible();
  await page.getByRole("button", { name: `${name} を切断` }).click();
  const dialog = page.getByRole("dialog", { name: "アプリを切断しますか" });
  await dialog.getByRole("button", { name: "切断する" }).click();
  // ダイアログは切断できたときだけ閉じる
  await expect(dialog).toBeHidden();
  await expect(connection(page, name)).toHaveCount(0);

  // さっきまで使えたトークンが通らない
  expect((await postMcp(request, token, initializeMessage)).status()).toBe(401);
});

test("拒否すると access_denied で戻って接続されず、答えた後の承認画面は開き直せない", async ({ page, request }) => {
  // 処理済みの承認画面は、API が 404 を返した後も react-query の既定の再試行(1・2・4 秒の間隔で 3 回)を終えるまで
  // 約 7 秒読み込み中のまま。それを 2 回待つと既定の時間切れ(30 秒)に近いので、3 倍にする
  test.slow();
  const approvedName = unique("許可するアプリ");
  const deniedName = unique("拒否するアプリ");
  const approved = await registerClient(request, approvedName, loopbackRedirect);
  const denied = await registerClient(request, deniedName, loopbackRedirect);
  await catchRedirects(page, loopbackRedirect);

  // 比べる相手として、先に 1 つ許可しておく
  await openConsent(page, approved, { signIn: true });
  const approvedConsentUrl = page.url();
  await approve(page, approved);

  await openConsent(page, denied);
  await expect(page.getByText(`アプリが名乗っている名前: ${deniedName}`, { exact: true })).toBeVisible();
  const deniedConsentUrl = page.url();
  await page.getByRole("button", { name: "拒否する" }).click();
  const params = await redirectedParams(page, denied);
  expect(params.get("error")).toBe("access_denied");
  expect(params.get("state")).toBe(denied.state);
  expect(params.has("code")).toBe(false);

  // 接続中のアプリには許可したほうだけが出る
  await page.goto("/connections");
  await expect(connection(page, approvedName)).toBeVisible();
  await expect(connection(page, deniedName)).toHaveCount(0);

  // 許可した依頼も拒否した依頼も、開き直すと処理済みになる
  for (const url of [approvedConsentUrl, deniedConsentUrl]) {
    await page.goto(url);
    // 上の再試行を待つので、既定の 5 秒より長く待つ
    await expect(page.getByRole("alert")).toHaveText(expiredMessage, { timeout: 15_000 });
    await expect(page.getByRole("button", { name: "許可する" })).toHaveCount(0);
  }
});

test("claude.ai のアプリは戻り先が Claude と示され、許可すると claude.ai へ戻る", async ({ page, request }) => {
  const name = unique("claude.ai のアプリ");
  const client = await registerClient(request, name, claudeRedirect);
  await catchRedirects(page, claudeRedirect);

  await openConsent(page, client, { signIn: true });
  await expect(page.getByText("Claude(Anthropic のクラウド)", { exact: true })).toBeVisible();
  await expect(page.getByText("claude.ai", { exact: true })).toBeVisible();
  await expect(page.getByText(`アプリが名乗っている名前: ${name}`, { exact: true })).toBeVisible();

  await approve(page, client);
});

test("MCP で作ったタスクが、開いている一覧に再読み込みなしで出る", async ({ page, request }) => {
  const client = await registerClient(request, unique("タスクを作るアプリ"), loopbackRedirect);
  await catchRedirects(page, client.redirectUri);
  await openConsent(page, client, { signIn: true });
  const token = await exchangeCode(request, client, await approve(page, client));

  // テストデータのプロジェクトの一覧を開いて、購読が始まるのを待つ
  const streams = trackEventStreams(page);
  await page.goto("/");
  await openSeededProjectFromHome(page);
  await expect(page.getByRole("main").getByRole("link", { name: seed.task.title, exact: true })).toBeVisible();
  await expect.poll(() => subscribed(page, streams)).toBe(true);
  const opened = streams.opened;
  let navigations = 0;
  page.on("framenavigated", (f) => f === page.mainFrame() && navigations++);

  const workspaceId = new URL(page.url()).pathname.split("/")[2];
  const call = await connectMcp(request, token);
  const { projects } = await call<{ projects: { id: string; name: string }[] }>("list_projects", { workspaceId });
  const project = projects.find((p) => p.name === seed.project);
  expect(project).toBeDefined();
  const title = unique("MCP で作るタスク");
  await call("create_task", { workspaceId, projectId: project!.id, title });

  await expect(page.getByRole("main").getByRole("link", { name: title, exact: true })).toBeVisible();
  // 届いたのは同じ接続のイベントで、再接続や遷移による取り直しではない
  expect(subscribed(page, streams)).toBe(true);
  expect(streams.opened).toBe(opened);
  expect(navigations).toBe(0);
});
