import { expect, type Page } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { login } from "./login";
import { alice } from "./users";

// alice でログインし、テストデータのワークスペース → プロジェクトを画面でたどって開く。
export async function openSeededProject(page: Page): Promise<void> {
  await login(page, alice);
  const nav = page.getByRole("navigation", { name: "メインメニュー" });
  await expect(nav.getByRole("button", { name: `ワークスペースを切り替える(現在: ${seed.workspace})` })).toBeVisible();
  await nav.getByRole("link", { name: seed.project }).click();
  await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
}
