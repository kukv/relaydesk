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
  const link = page.getByRole("main").getByRole("link", { name: title });

  // 選んだ表示は URL に入るので、再読み込みしても残る
  await views.getByRole("radio", { name: "ボード" }).click();
  await expect(page).toHaveURL(/[?&]view=board/);
  await expect(link).toBeVisible();
  await page.reload();
  await expect(views.getByRole("radio", { name: "ボード" })).toBeChecked();
  await expect(link).toBeVisible();

  await views.getByRole("radio", { name: "ガント" }).click();
  await expect(page).toHaveURL(/[?&]view=gantt/);
  await expect(page.getByRole("region", { name: "ガント" }).getByText(title)).toBeVisible();

  // リストは既定の表示なので、URL から view が消える
  await views.getByRole("radio", { name: "リスト" }).click();
  await expect(page).not.toHaveURL(/view=/);
  await expect(link).toBeVisible();
});
