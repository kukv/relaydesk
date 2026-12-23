import { expect, type Page } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { login } from "./login";
import { alice } from "./users";

// alice でログインし、テストデータのワークスペース → プロジェクトを画面でたどって開く。
export async function openSeededProject(page: Page): Promise<void> {
  await login(page, alice);
  await openSeededProjectFromHome(page);
}

// ログイン済みの alice で / を開いた直後の画面から、テストデータのプロジェクトを開く。
export async function openSeededProjectFromHome(page: Page): Promise<void> {
  const nav = page.getByRole("navigation", { name: "メインメニュー" });
  await expect(nav.getByRole("button", { name: `ワークスペースを切り替える(現在: ${seed.workspace})` })).toBeVisible();
  await nav.getByRole("link", { name: seed.project }).click();
  await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
}

// テストデータのプロジェクトにタスクを作って開く。
export async function createAndOpenTask(page: Page, title: string): Promise<void> {
  await openSeededProject(page);
  await page.getByRole("button", { name: "新規タスク" }).click();
  const dialog = page.getByRole("dialog", { name: "タスクを作る" });
  await dialog.getByLabel("タイトル").fill(title);
  await dialog.getByRole("button", { name: "作成して開く" }).click();
  await expect(page.getByRole("heading", { name: title, level: 1 })).toBeVisible();
}

// 今のプロジェクトの一覧でタスクを作り、一覧に留まる。openSeededProject の後に呼ぶ。
export async function createTask(page: Page, title: string): Promise<void> {
  await page.getByRole("button", { name: "新規タスク" }).click();
  const dialog = page.getByRole("dialog", { name: "タスクを作る" });
  await dialog.getByLabel("タイトル").fill(title);
  await dialog.getByRole("button", { name: "作成", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("main").getByRole("link", { name: title })).toBeVisible();
}
