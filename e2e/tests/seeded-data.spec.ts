import { expect, test, type Page } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { login } from "../support/login";
import { alice, bob } from "../support/users";

// 固定したテストデータ(seed/seed.sql)の上で、既存のタスクを開いて操作できることを確かめる(回帰テスト)。
// テストデータを書き換えるテストは、一意の値を足すだけにし、他のテストが見る値(タイトル・コメント・ラベル・担当)は変えない。

// alice でログインし、テストデータのワークスペース → プロジェクト → タスクを画面でたどって開く。
async function openSeededTask(page: Page): Promise<void> {
  await login(page, alice);
  const nav = page.getByRole("navigation", { name: "メインメニュー" });
  await expect(nav.getByRole("button", { name: `ワークスペースを切り替える(現在: ${seed.workspace})` })).toBeVisible();
  await nav.getByRole("link", { name: seed.project }).click();
  await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
  await page.getByRole("main").getByRole("link", { name: seed.task.title }).click();
  await expect(page.getByRole("heading", { name: seed.task.title, level: 1 })).toBeVisible();
}

// 他のテストや前の実行と混ざらない文言
function unique(prefix: string): string {
  return `${prefix} ${Date.now()}`;
}

test("既存のタスクを開いて表示できる", async ({ page }) => {
  await openSeededTask(page);
  // コメントのテストが先に流れると Alice のコメントが増えるので、既存のコメントの文言で絞る
  const comments = page.getByRole("article", { name: `${alice.name} のコメント` });
  await expect(comments.filter({ hasText: seed.task.comment })).toBeVisible();
  const properties = page.getByRole("complementary", { name: "プロパティ" });
  await expect(properties.getByRole("button", { name: `ラベル: ${seed.label}` })).toBeVisible();
  await expect(properties.getByRole("button", { name: `担当者: ${bob.name}` })).toBeVisible();
});

test("既存のタスクを編集し、再読み込みしても残る", async ({ page }) => {
  await openSeededTask(page);
  // タイトルは他のテストがたどるので変えず、本文を一意の値にする
  const body = unique("編集した本文");
  const bodyRegion = page.getByRole("region", { name: "本文" });
  await bodyRegion.getByRole("button", { name: "本文を編集" }).click();
  await bodyRegion.getByRole("textbox", { name: "本文" }).fill(body);
  await bodyRegion.getByRole("button", { name: "保存" }).click();
  // 保存が終わると表示に戻る
  await expect(bodyRegion.getByRole("button", { name: "本文を編集" })).toBeVisible();
  await expect(bodyRegion.getByText(body)).toBeVisible();

  await page.reload();
  await expect(page.getByRole("region", { name: "本文" }).getByText(body)).toBeVisible();
  await expect(page.getByRole("heading", { name: seed.task.title, level: 1 })).toBeVisible();
});

test("既存のタスクにコメントを書ける", async ({ page }) => {
  await openSeededTask(page);
  const text = unique("足したコメント");
  await page.getByRole("textbox", { name: "コメント" }).fill(text);
  await page.getByRole("button", { name: "送信" }).click();
  const comments = page.getByRole("article", { name: `${alice.name} のコメント` });
  await expect(comments.filter({ hasText: text })).toBeVisible();

  await page.reload();
  await expect(comments.filter({ hasText: text })).toBeVisible();
  await expect(comments.filter({ hasText: seed.task.comment })).toBeVisible();
});
