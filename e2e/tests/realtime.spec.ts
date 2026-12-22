import { expect, test, type Page, type Request } from "@playwright/test";
import { login } from "../support/login";
import { createAndOpenTask } from "../support/seeded";
import { unique } from "../support/unique";
import { alice, bob } from "../support/users";

// SSE(GET /api/workspaces/{id}/events)で、片方のブラウザの変更がもう片方に届くことを確かめる。
// 受け取る側の画面は開いた後に再読み込み・遷移させず、届いたイベントによる取り直しだけで表示が変わることを見る。

// ページのイベントの購読(SSE)の接続を追う。
// サーバは購読を開いてから 200 のヘッダを返す(events_handler.go)ので、200 を返して終わっていない接続があれば以降の変更は届く。
// 読み直しで切れた接続は requestfailed、サーバが閉じた接続は requestfinished で、今の接続から外す。
// opened は 200 を受けた回数。クライアントは再接続のとき全クエリを取り直すので、確かめる間に増えていないことも見る。
type EventStreams = { live: Set<Request>; opened: number };

function trackEventStreams(page: Page): EventStreams {
  const streams: EventStreams = { live: new Set(), opened: 0 };
  page.on("response", (res) => {
    if (res.status() === 200 && new URL(res.url()).pathname.endsWith("/events")) {
      streams.live.add(res.request());
      streams.opened++;
    }
  });
  page.on("requestfinished", (req) => streams.live.delete(req));
  page.on("requestfailed", (req) => streams.live.delete(req));
  return streams;
}

// 開いているワークスペースのイベントを、今のページが購読しているか。
function subscribed(page: Page, streams: EventStreams): boolean {
  const workspaceId = new URL(page.url()).pathname.split("/")[2];
  return [...streams.live].some((r) => new URL(r.url()).pathname === `/api/workspaces/${workspaceId}/events`);
}

test("片方の変更が、もう片方に再読み込み無しで届く", async ({ browser }) => {
  const aliceContext = await browser.newContext();
  const bobContext = await browser.newContext();
  try {
    const a = await aliceContext.newPage();
    const b = await bobContext.newPage();
    const aliceStreams = trackEventStreams(a);
    const bobStreams = trackEventStreams(b);

    // alice がテストデータのプロジェクトに一意のタスクを作って開く(URL は /w/<ワークスペース>/tasks/<キー>)
    const title = unique("リアルタイムのタスク");
    await createAndOpenTask(a, title);
    const taskUrl = a.url();

    // bob も同じタスクを開く
    await login(b, bob);
    await b.goto(taskUrl);
    await expect(b.getByRole("heading", { name: title, level: 1 })).toBeVisible();
    await expect.poll(() => subscribed(a, aliceStreams)).toBe(true);
    await expect.poll(() => subscribed(b, bobStreams)).toBe(true);
    const aliceOpened = aliceStreams.opened;
    const bobOpened = bobStreams.opened;

    // 受け取る側が再読み込み・遷移していないことを、最後に main frame の遷移の回数で確かめる
    let aliceNavigations = 0;
    let bobNavigations = 0;
    a.on("framenavigated", (f) => f === a.mainFrame() && aliceNavigations++);
    b.on("framenavigated", (f) => f === b.mainFrame() && bobNavigations++);

    // alice がステータスを変える → bob の画面に新しいステータスが出る
    const status = "In Progress";
    await a.getByRole("complementary", { name: "プロパティ" }).getByRole("button", { name: /^ステータス: / }).click();
    await a.getByRole("menuitemcheckbox", { name: status }).click();
    await expect(
      b.getByRole("complementary", { name: "プロパティ" }).getByRole("button", { name: `ステータス: ${status}` }),
    ).toBeVisible();

    // bob がコメントを書く → alice の画面に出る
    const text = unique("bob のコメント");
    await b.getByRole("textbox", { name: "コメント" }).fill(text);
    await b.getByRole("button", { name: "送信" }).click();
    await expect(a.getByRole("article", { name: `${bob.name} のコメント` }).filter({ hasText: text })).toBeVisible();

    // 届いたのは同じ接続のイベントで、再接続(全クエリの取り直し)によるものではない
    expect(subscribed(a, aliceStreams)).toBe(true);
    expect(subscribed(b, bobStreams)).toBe(true);
    expect(aliceStreams.opened).toBe(aliceOpened);
    expect(bobStreams.opened).toBe(bobOpened);
    expect(bobNavigations).toBe(0);
    expect(aliceNavigations).toBe(0);
    expect(b.url()).toBe(taskUrl);
    expect(a.url()).toBe(taskUrl);
  } finally {
    await aliceContext.close();
    await bobContext.close();
  }
});
