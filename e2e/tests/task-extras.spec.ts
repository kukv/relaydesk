import { expect, type Page, test } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { createAndOpenTask, createTask, openSeededProject } from "../support/seeded";
import { unique } from "../support/unique";

// タスクの詳細の基本以外の操作(子タスク・重複の印など)を確かめる。
// テストデータのプロジェクトに一意のタイトルのタスクを作ってから操作し、テストデータのタスクは書き換えない。

const properties = (page: Page) => page.getByRole("complementary", { name: "プロパティ" });

// 開いているタスクのキー(URL の末尾)
const taskKey = (page: Page) => new URL(page.url()).pathname.split("/").pop()!;

test("子タスクを作ると親に完了の数が出て、子を完了にすると親と一覧の数が変わる", async ({ page }) => {
  const parentTitle = unique("親のタスク");
  const childA = unique("子タスクA");
  const childB = unique("子タスクB");
  await createAndOpenTask(page, parentTitle);
  const parentKey = taskKey(page);
  const children = page.getByRole("region", { name: "子タスク", exact: true });
  await expect(children.getByText("子タスクはありません")).toBeVisible();

  // 子の追加の枠には「作成して開く」が無く、作ると親の詳細に留まる
  for (const title of [childA, childB]) {
    await children.getByRole("button", { name: "子タスクを追加" }).click();
    const dialog = page.getByRole("dialog", { name: "子タスクを作る" });
    await dialog.getByLabel("タイトル").fill(title);
    await dialog.getByRole("button", { name: "作成", exact: true }).click();
    await expect(dialog).toBeHidden();
    await expect(children.getByRole("link", { name: title })).toBeVisible();
  }
  await expect(children.getByRole("link")).toHaveCount(2);
  await expect(children.getByText("0/2 完了")).toBeVisible();

  // 一覧ではタイトルの横に読み上げ用の「子タスク 」と数が出る。ほかのテストのタスクの数を拾わないよう、親の行に絞る。
  // ログイン済みなので、メインメニューからプロジェクトの一覧へ移る
  const openList = async () => {
    await page.getByRole("navigation", { name: "メインメニュー" }).getByRole("link", { name: seed.project }).click();
    await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
  };
  const row = page.getByRole("row").filter({ has: page.getByRole("link", { name: parentTitle, exact: true }) });
  await openList();
  await expect(row).toContainText("子タスク 0/2");
  await row.getByRole("link", { name: parentTitle, exact: true }).click();
  await expect(page.getByRole("heading", { name: parentTitle, level: 1 })).toBeVisible();

  // 子の詳細には子タスクの欄が無く、パンくずに親のキーのリンクが出る
  await children.getByRole("link", { name: childA }).click();
  await expect(page.getByRole("heading", { name: childA, level: 1 })).toBeVisible();
  await expect(page).not.toHaveURL(new RegExp(`/tasks/${parentKey}$`));
  // 子のタイトルにも「子タスク」が入るので、完全一致で取る
  await expect(page.getByRole("heading", { name: "子タスク", exact: true })).toHaveCount(0);
  const parentLink = page.getByRole("link", { name: parentKey, exact: true });
  await expect(parentLink).toBeVisible();

  // 新しいタスクのステータスはサーバの既定。完了の分類(Done)でないことを先に見る
  const status = properties(page).getByRole("button", { name: /^ステータス: / });
  await expect(status).not.toHaveAccessibleName(/^ステータス: Done/);
  await status.click();
  await page.getByRole("menuitemcheckbox", { name: "Done", exact: true }).click();
  await expect(properties(page).getByRole("button", { name: "ステータス: Done" })).toBeVisible();

  await parentLink.click();
  await expect(page).toHaveURL(new RegExp(`/tasks/${parentKey}$`));
  await expect(page.getByRole("heading", { name: parentTitle, level: 1 })).toBeVisible();
  await expect(children.getByText("1/2 完了")).toBeVisible();
  await expect(children.getByText("0/2 完了")).toHaveCount(0);

  await openList();
  await expect(row).toContainText("子タスク 1/2");
});

test("ステータスを Duplicate にして重複元を選ぶと、両方のタスクの関連に出る", async ({ page }) => {
  const titleA = unique("重複元のタスク");
  const titleB = unique("重複のタスク");
  const main = page.getByRole("navigation", { name: "メインメニュー" });
  const relations = page.getByRole("region", { name: "関連", exact: true });
  const status = properties(page).getByRole("button", { name: /^ステータス: / });

  // 重複元 A を一覧で作って開き、キーを控える
  await openSeededProject(page);
  await createTask(page, titleA);
  await page.getByRole("main").getByRole("link", { name: titleA, exact: true }).click();
  await expect(page.getByRole("heading", { name: titleA, level: 1 })).toBeVisible();
  const keyA = taskKey(page);

  // ログイン済みなので、メインメニューから一覧へ戻って B を作って開く
  await main.getByRole("link", { name: seed.project }).click();
  await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
  await createTask(page, titleB);
  await page.getByRole("main").getByRole("link", { name: titleB, exact: true }).click();
  await expect(page.getByRole("heading", { name: titleB, level: 1 })).toBeVisible();
  const keyB = taskKey(page);
  expect(keyB).not.toBe(keyA);

  // 変える前: Duplicate でなく、関連も無い
  await expect(status).toBeVisible();
  await expect(status).not.toHaveAccessibleName("ステータス: Duplicate");
  await expect(relations.getByText("関連はありません")).toBeVisible();

  // Duplicate を選ぶと重複元を選ぶダイアログが出る。テストデータのプロジェクトには他のテストのタスクも溜まるので、一意のタイトルで絞って選ぶ
  await status.click();
  await page.getByRole("menuitemcheckbox", { name: "Duplicate", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "重複元のタスクを選ぶ" });
  await expect(dialog).toContainText(`${keyB} を、どのタスクの重複にするかを選んでください`);
  await dialog.getByRole("combobox", { name: "タスクを探す…" }).fill(titleA);
  await dialog.getByRole("option", { name: `${keyA} ${titleA}`, exact: true }).click();
  await expect(dialog).toBeHidden();

  // B: ステータスが Duplicate になり、関連の欄の A の行に「duplicates」が出る
  const relationTo = (key: string) =>
    relations.getByRole("listitem").filter({ has: page.getByRole("link", { name: key, exact: true }) });
  const expectDuplicateOfA = async () => {
    await expect(properties(page).getByRole("button", { name: "ステータス: Duplicate" })).toBeVisible();
    await expect(relations.getByRole("listitem")).toHaveCount(1);
    await expect(relationTo(keyA).getByText("duplicates", { exact: true })).toBeVisible();
  };
  await expectDuplicateOfA();

  // 再読み込みしても残る(保存された)
  await page.reload();
  await expect(page.getByRole("heading", { name: titleB, level: 1 })).toBeVisible();
  await expectDuplicateOfA();

  // A: 関連の欄の B の行に「is duplicated by」が出て、A のステータスは Duplicate にならない
  await relationTo(keyA).getByRole("link", { name: keyA, exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`/tasks/${keyA}$`));
  await expect(page.getByRole("heading", { name: titleA, level: 1 })).toBeVisible();
  await expect(relations.getByRole("listitem")).toHaveCount(1);
  await expect(relationTo(keyB).getByText("is duplicated by", { exact: true })).toBeVisible();
  await expect(status).toBeVisible();
  await expect(status).not.toHaveAccessibleName("ステータス: Duplicate");
});
