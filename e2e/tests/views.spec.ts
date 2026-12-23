import { expect, type Locator, type Page, test } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { createTask, openSeededProject } from "../support/seeded";
import { unique } from "../support/unique";
import { bob } from "../support/users";

// タスクの表示(リスト・ボード・ガント)の切り替え、ボードのドラッグでのステータス変更、
// リストで選んだタスクの一括変更と一括削除を確かめる。
// テストデータのプロジェクトに一意のタイトルのタスクを作り、そのタスクだけを操作する。

// リストで行を選び、一括操作のバーが件数を出すまで待って、そのバーを返す
async function selectRows(page: Page, titles: string[]): Promise<Locator> {
  for (const title of titles) {
    await page.getByRole("row").filter({ hasText: title }).getByRole("checkbox", { name: /を選ぶ$/ }).check();
  }
  const bar = page.getByRole("toolbar", { name: "選択したタスクの操作" });
  await expect(bar.getByText(`${titles.length} 件選択中`)).toBeVisible();
  return bar;
}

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
  const card = page.getByRole("main").getByRole("link", { name: title });
  const movedCard = column("In Progress").getByRole("link", { name: title });
  await expect(card).toBeVisible();
  await expect(movedCard).toHaveCount(0);

  // 列の中は番号順で、新しいカードは下に来る。画面内に入れてから座標を取る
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

test("2 件を選んでステータス・ラベル・担当者・期限をまとめて変え、再読み込みしても残る", async ({ page }) => {
  await openSeededProject(page);
  const titles = [unique("まとめて変えるタスク1"), unique("まとめて変えるタスク2")];
  for (const title of titles) await createTask(page, title);
  const status = "In Progress";
  const due = "2027-02-01";
  const rows = titles.map((title) => page.getByRole("row").filter({ hasText: title }));
  // 新しいタスクのステータスはサーバの既定。変える先と同じだと、何もしなくても後の確かめが通る
  for (const row of rows) {
    await expect(row.getByRole("button", { name: /^ステータス: / })).not.toHaveAccessibleName(
      new RegExp(`^ステータス: ${status}`),
    );
  }

  const bar = await selectRows(page, titles);
  const menu = page.getByRole("menu");

  // 保存と取り直しの間はバーのボタンが押せないので、次の操作は Playwright の自動待ちで順になる
  await bar.getByRole("button", { name: "ステータス" }).click();
  await page.getByRole("menuitem", { name: status, exact: true }).click();
  await expect(menu).toBeHidden();

  await bar.getByRole("button", { name: "ラベル" }).click();
  await page.getByRole("menuitemcheckbox", { name: seed.label, exact: true }).click();
  await expect(menu).toBeHidden();

  await bar.getByRole("button", { name: "担当者" }).click();
  await page.getByRole("menuitemcheckbox", { name: bob.name, exact: true }).click();
  await expect(menu).toBeHidden();

  await bar.getByRole("button", { name: "期限" }).click();
  const dialog = page.getByRole("dialog", { name: "期限をまとめて変える" });
  await dialog.getByLabel("期限").fill(due);
  await dialog.getByRole("button", { name: "設定" }).click();
  await expect(dialog).toBeHidden();
  // 枠は保存の前に閉じる。一覧は保存の後に取り直すので、行に期限が出るまで待ってから離れる
  for (const row of rows) await expect(row).toContainText("2/1");

  const properties = page.getByRole("complementary", { name: "プロパティ" });
  for (const title of titles) {
    await page.getByRole("main").getByRole("link", { name: title }).click();
    await expect(page.getByRole("heading", { name: title, level: 1 })).toBeVisible();
    await page.reload();
    await expect(properties.getByRole("button", { name: `ステータス: ${status}` })).toBeVisible();
    await expect(properties.getByRole("button", { name: `担当者: ${bob.name}` })).toBeVisible();
    await expect(properties.getByRole("button", { name: `ラベル: ${seed.label}` })).toBeVisible();
    await expect(properties.getByLabel("期限")).toHaveValue(due);
    await page.goBack();
  }
});

test("2 件を選んで削除すると一覧から消え、再読み込みしても出ない", async ({ page }) => {
  await openSeededProject(page);
  const titles = [unique("まとめて消すタスク1"), unique("まとめて消すタスク2")];
  for (const title of titles) await createTask(page, title);
  const links = titles.map((title) => page.getByRole("main").getByRole("link", { name: title }));

  const bar = await selectRows(page, titles);
  await bar.getByRole("button", { name: "削除" }).click();
  const dialog = page.getByRole("dialog", { name: "2 件のタスクを削除しますか?" });
  await dialog.getByRole("button", { name: "削除" }).click();
  await expect(dialog).toBeHidden();
  // 枠は削除の前に閉じる。一覧はすべての削除の後に取り直すので、行が消えるまで待ってから再読み込みする
  for (const link of links) await expect(link).toHaveCount(0);

  await page.reload();
  // 一覧の読み込み前もリンクは無いので、表にほかのタスク(テストデータ)が出るまで待ってから確かめる
  await expect(page.getByRole("main").getByRole("table").getByRole("link", { name: seed.task.title })).toBeVisible();
  for (const link of links) await expect(link).toHaveCount(0);
});
