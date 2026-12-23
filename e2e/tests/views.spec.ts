import { expect, test } from "@playwright/test";
import { createTask, openSeededProject } from "../support/seeded";
import { unique } from "../support/unique";

// タスクの表示(リスト・ボード・ガント)の切り替えを確かめる。
// テストデータのプロジェクトに一意のタイトルのタスクを作り、そのタスクが各表示に出ることを見る。

test("リスト・ボード・ガントを切り替えられ、再読み込みしても同じ表示のまま", async ({ page }) => {
  await openSeededProject(page);
  const title = unique("表示を切り替えるタスク");
  await createTask(page, title);
  const views = page.getByRole("radiogroup", { name: "表示" });
  const main = page.getByRole("main");
  const gantt = page.getByRole("region", { name: "ガント" });
  // タイトルのリンクはどの表示にもあるので、その表示にしか無い置き場所で確かめる。
  // リストは表の中、ボードは列(名前の付いた領域)の中。ガントも領域なので、ボードでは表とガントが無いことも見る
  const listLink = main.getByRole("table").getByRole("link", { name: title });
  const expectBoard = async () => {
    await expect(main.getByRole("region").getByRole("link", { name: title })).toBeVisible();
    await expect(main.getByRole("table")).toHaveCount(0);
    await expect(gantt).toHaveCount(0);
  };

  // 選んだ表示は URL に入るので、再読み込みしても残る
  await views.getByRole("radio", { name: "ボード" }).click();
  await expect(page).toHaveURL(/[?&]view=board/);
  await expectBoard();
  await page.reload();
  await expect(views.getByRole("radio", { name: "ボード" })).toBeChecked();
  await expectBoard();

  await views.getByRole("radio", { name: "ガント" }).click();
  await expect(page).toHaveURL(/[?&]view=gantt/);
  await expect(gantt.getByText(title)).toBeVisible();

  // リストは既定の表示なので、URL から view が消える
  await views.getByRole("radio", { name: "リスト" }).click();
  await expect(page).not.toHaveURL(/view=/);
  await expect(listLink).toBeVisible();
  await expect(gantt).toHaveCount(0);
});

test("ボードでカードを別の列へ動かすと、ステータスが変わり再読み込みしても残る", async ({ page }) => {
  await openSeededProject(page);
  const title = unique("列を動かすタスク");
  await createTask(page, title);
  await page.getByRole("radiogroup", { name: "表示" }).getByRole("radio", { name: "ボード" }).click();
  const column = (name: string) => page.getByRole("region", { name });
  const card = page.getByRole("link", { name: title });
  const movedCard = column("In Progress").getByRole("link", { name: title });
  await expect(card).toBeVisible();
  await expect(movedCard).toHaveCount(0);

  // 列は番号順で、新しいカードは下に来る。画面内に入れてから座標を取る
  await card.scrollIntoViewIfNeeded();
  const from = (await card.boundingBox())!;
  const to = (await column("In Progress").boundingBox())!;
  const x = from.x + from.width / 2;
  const y = from.y + from.height / 2;
  // 画面は保存の前に列を先に動かすので、再読み込みの前に保存の応答を待つ
  const saved = page.waitForResponse((r) => r.request().method() === "PATCH" && r.url().includes("/tasks/"));
  await page.mouse.move(x, y);
  await page.mouse.down();
  // 5px 以上動かすと掴める。落とし先は列の並びの高さいっぱいなので、横へだけ動かせばよい
  await page.mouse.move(x + 10, y);
  await page.mouse.move(to.x + to.width / 2, y, { steps: 10 });
  await page.mouse.up();
  await expect(movedCard).toBeVisible();
  expect((await saved).ok()).toBe(true);

  await page.reload();
  await expect(movedCard).toBeVisible();
});
