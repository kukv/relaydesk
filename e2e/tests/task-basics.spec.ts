import { expect, test, type Page } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { login } from "../support/login";
import { unique } from "../support/unique";
import { alice, bob } from "../support/users";

// タスクの基本(作成・プロパティの変更・コメント)を確かめる。
// テストデータのプロジェクトに一意のタイトルのタスクを作ってから操作し、テストデータのタスクは書き換えない。

// alice でログインし、テストデータのプロジェクトを開く。
async function openSeededProject(page: Page): Promise<void> {
  await login(page, alice);
  const nav = page.getByRole("navigation", { name: "メインメニュー" });
  await expect(nav.getByRole("button", { name: `ワークスペースを切り替える(現在: ${seed.workspace})` })).toBeVisible();
  await nav.getByRole("link", { name: seed.project }).click();
  await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
}

// テストデータのプロジェクトにタスクを作って開く。
async function createAndOpenTask(page: Page, title: string): Promise<void> {
  await openSeededProject(page);
  await page.getByRole("button", { name: "新規タスク" }).click();
  const dialog = page.getByRole("dialog", { name: "タスクを作る" });
  await dialog.getByLabel("タイトル").fill(title);
  await dialog.getByRole("button", { name: "作成して開く" }).click();
  await expect(page.getByRole("heading", { name: title, level: 1 })).toBeVisible();
}

test("タスクを作れる", async ({ page }) => {
  await openSeededProject(page);
  const title = unique("作ったタスク");
  await page.getByRole("button", { name: "新規タスク" }).click();
  const dialog = page.getByRole("dialog", { name: "タスクを作る" });
  await dialog.getByLabel("タイトル").fill(title);
  await dialog.getByRole("button", { name: "作成", exact: true }).click();
  await expect(dialog).toBeHidden();

  // 一覧に出て、そこから開ける
  await page.getByRole("main").getByRole("link", { name: title }).click();
  await expect(page.getByRole("heading", { name: title, level: 1 })).toBeVisible();
});

test("ステータス・担当・ラベル・期限を変え、再読み込みしても残る", async ({ page }) => {
  await createAndOpenTask(page, unique("プロパティを変えるタスク"));
  const properties = page.getByRole("complementary", { name: "プロパティ" });
  const status = "In Progress";
  const due = "2027-01-15";

  // 新しいタスクのステータスはサーバの既定なので、名前の先頭で合わせる
  await properties.getByRole("button", { name: /^ステータス: / }).click();
  await page.getByRole("menuitemcheckbox", { name: status }).click();
  await expect(properties.getByRole("button", { name: `ステータス: ${status}` })).toBeVisible();

  await properties.getByRole("button", { name: "担当者: 未割り当て" }).click();
  await page.getByRole("dialog", { name: "担当者" }).getByRole("option", { name: bob.name }).click();
  await page.keyboard.press("Escape");
  await expect(properties.getByRole("button", { name: `担当者: ${bob.name}` })).toBeVisible();

  await properties.getByRole("button", { name: "ラベル: なし" }).click();
  await page.getByRole("dialog", { name: "ラベル" }).getByRole("option", { name: seed.label }).click();
  await page.keyboard.press("Escape");
  await expect(properties.getByRole("button", { name: `ラベル: ${seed.label}` })).toBeVisible();

  // 期限は Enter で確定して送る。入力欄は送る前から新しい値を出すので、保存の応答を待つ
  const dueField = properties.getByLabel("期限");
  await dueField.fill(due);
  const saved = page.waitForResponse((r) => r.request().method() === "PATCH" && r.url().includes("/tasks/") && r.ok());
  await dueField.press("Enter");
  await saved;
  // 保存の後に取り直したタスクの値が入るまで待つ(取り直しの途中で再読み込みすると、サーバに中断のエラーが残る)
  await expect(dueField).toHaveValue(due);

  await page.reload();
  await expect(properties.getByRole("button", { name: `ステータス: ${status}` })).toBeVisible();
  await expect(properties.getByRole("button", { name: `担当者: ${bob.name}` })).toBeVisible();
  await expect(properties.getByRole("button", { name: `ラベル: ${seed.label}` })).toBeVisible();
  await expect(properties.getByLabel("期限")).toHaveValue(due);
});

test("コメントを書き、再読み込みしても残る", async ({ page }) => {
  await createAndOpenTask(page, unique("コメントするタスク"));
  const text = unique("書いたコメント");
  await page.getByRole("textbox", { name: "コメント" }).fill(text);
  await page.getByRole("button", { name: "送信" }).click();
  const comment = page.getByRole("article", { name: `${alice.name} のコメント` });
  await expect(comment).toContainText(text);

  await page.reload();
  await expect(comment).toContainText(text);
});
