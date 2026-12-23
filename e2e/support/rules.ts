import { expect, type Locator, type Page } from "@playwright/test";
import { createTask } from "./seeded";
import { uniqueKey } from "./unique";

// ルール(自動化)の画面の操作。プロジェクトの層のルールは、新しく作ったプロジェクトに足す
// (テストデータのワークスペースの層に足すと、ほかのテストのタスクにも効く)。

const mainMenu = (page: Page) => page.getByRole("navigation", { name: "メインメニュー" });
const projectNav = (page: Page) => page.getByRole("navigation", { name: "プロジェクトの画面" });

// ログイン済みで開いているワークスペースにプロジェクトを作る。作ると、そのプロジェクトのタスクの一覧へ移る。
export async function createProject(page: Page, name: string): Promise<void> {
  await mainMenu(page).getByRole("button", { name: "プロジェクトを作る" }).click();
  const dialog = page.getByRole("dialog", { name: "プロジェクトを作る" });
  await dialog.getByLabel("キー").fill(uniqueKey());
  await dialog.getByLabel("名前").fill(name);
  await dialog.getByRole("button", { name: "作る" }).click();
  await expect(page.getByRole("heading", { name, level: 1 })).toBeVisible();
}

async function openProject(page: Page, project: string): Promise<void> {
  await mainMenu(page).getByRole("link", { name: project }).click();
  await expect(page.getByRole("heading", { name: project, level: 1 })).toBeVisible();
}

export async function openWorkflowTab(page: Page, project: string): Promise<void> {
  await openProject(page, project);
  await projectNav(page).getByRole("link", { name: "ワークフロー" }).click();
  await expect(page.getByRole("heading", { name: "このプロジェクトのルール" })).toBeVisible();
}

// プロジェクトのタスクの一覧でタスクを作り、開いて、キーを返す。
export async function createAndOpenProjectTask(page: Page, project: string, title: string): Promise<string> {
  await openProject(page, project);
  await projectNav(page).getByRole("link", { name: "タスク", exact: true }).click();
  await createTask(page, title);
  await page.getByRole("main").getByRole("link", { name: title, exact: true }).click();
  await expect(page.getByRole("heading", { name: title, level: 1 })).toBeVisible();
  await expect(page).toHaveURL(/\/tasks\/[A-Z0-9]+-\d+$/);
  return new URL(page.url()).pathname.split("/").pop()!;
}

// 開いているタスクのステータスを変える。
export async function setStatus(page: Page, status: string): Promise<void> {
  const properties = page.getByRole("complementary", { name: "プロパティ" });
  await properties.getByRole("button", { name: /^ステータス: / }).click();
  await page.getByRole("menuitemcheckbox", { name: status, exact: true }).click();
  await expect(properties.getByRole("button", { name: `ステータス: ${status}` })).toBeVisible();
}

export type RuleAction = { comment: string } | { label: string };

async function choose(page: Page, select: Locator, option: string): Promise<void> {
  await select.click();
  await page.getByRole("option", { name: option, exact: true }).click();
  await expect(select).toContainText(option);
}

// 開いているワークフロータブで「ステータスが完了の分類になったら actions をする」ルールを作る。
export async function addDoneRule(page: Page, name: string, actions: RuleAction[]): Promise<void> {
  await page.getByRole("button", { name: "ルールを追加" }).click();
  const dialog = page.getByRole("dialog", { name: "ルールを追加" });
  const select = (label: string) => dialog.getByRole("combobox", { name: label, exact: true });
  await dialog.getByLabel("名前", { exact: true }).fill(name);
  await choose(page, select("トリガー"), "ステータスの変更");
  await choose(page, select("変更後"), "Done(分類)");

  for (const [i, action] of actions.entries()) {
    const row = `アクション ${i + 1}`;
    // 1 つ目の行は開いたときからある
    if (i > 0) await dialog.getByRole("button", { name: "アクションを追加" }).click();
    if ("comment" in action) {
      await choose(page, select(`${row} の種類`), "コメントを書く");
      await dialog.getByLabel(`${row} の本文`).fill(action.comment);
    } else {
      await choose(page, select(`${row} の種類`), "ラベルを足す");
      await choose(page, select(`${row} のラベル`), action.label);
    }
  }
  await dialog.getByRole("button", { name: "保存" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("switch", { name, exact: true })).toBeChecked();
}

// 開いているワークフロータブでルールの実行の記録を開く。記録は開くたびに取り直す。
export async function openRunLog(page: Page, rule: string): Promise<Locator> {
  await page.getByRole("button", { name: `${rule} の実行の記録` }).click();
  const dialog = page.getByRole("dialog", { name: `${rule} の実行の記録` });
  await expect(dialog).toBeVisible();
  return dialog;
}
