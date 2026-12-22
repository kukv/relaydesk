import { expect, test, type Page } from "@playwright/test";
import { login } from "../support/login";
import { createAndOpenTask } from "../support/seeded";
import { unique } from "../support/unique";
import { alice, bob } from "../support/users";

// SSE(GET /api/workspaces/{id}/events)で、片方のブラウザの変更がもう片方に届くことを確かめる。
// 受け取る側の画面は開いた後に再読み込み・遷移させず、届いたイベントによる取り直しだけで表示が変わることを見る。

// ページが受けた、イベントの購読(SSE)の応答の URL を集める。
// サーバは購読を開いてから応答のヘッダを返す(events_handler.go)ので、200 の応答が来ていれば以降の変更は届く。
function collectEventStreams(page: Page): string[] {
  const urls: string[] = [];
  page.on("response", (res) => {
    if (res.status() === 200 && new URL(res.url()).pathname.endsWith("/events")) urls.push(res.url());
  });
  return urls;
}

// 開いているワークスペースのイベントの購読が始まるまで待つ。
async function expectSubscribed(page: Page, streams: string[]): Promise<void> {
  const workspaceId = new URL(page.url()).pathname.split("/")[2];
  await expect.poll(() => streams.some((u) => new URL(u).pathname === `/api/workspaces/${workspaceId}/events`)).toBe(true);
}

test("片方の変更が、もう片方に再読み込み無しで届く", async ({ browser }) => {
  const aliceContext = await browser.newContext();
  const bobContext = await browser.newContext();
  try {
    const a = await aliceContext.newPage();
    const b = await bobContext.newPage();
    const aliceStreams = collectEventStreams(a);
    const bobStreams = collectEventStreams(b);

    // alice がテストデータのプロジェクトに一意のタスクを作って開く(URL は /w/<ワークスペース>/tasks/<キー>)
    const title = unique("リアルタイムのタスク");
    await createAndOpenTask(a, title);
    const taskUrl = a.url();

    // bob も同じタスクを開く
    await login(b, bob);
    await b.goto(taskUrl);
    await expect(b.getByRole("heading", { name: title, level: 1 })).toBeVisible();
    await expectSubscribed(a, aliceStreams);
    await expectSubscribed(b, bobStreams);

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

    expect(bobNavigations).toBe(0);
    expect(aliceNavigations).toBe(0);
    expect(b.url()).toBe(taskUrl);
    expect(a.url()).toBe(taskUrl);
  } finally {
    await aliceContext.close();
    await bobContext.close();
  }
});
