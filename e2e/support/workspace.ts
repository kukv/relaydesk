import { expect, type Page } from "@playwright/test";

export function switcher(page: Page, workspace: string) {
  return page
    .getByRole("navigation", { name: "メインメニュー" })
    .getByRole("button", { name: `ワークスペースを切り替える(現在: ${workspace})` });
}

// ログイン済みの alice(システム管理者)で、システム管理の画面からワークスペースを作る。作ると、そのワークスペースへ移る。
export async function createWorkspace(page: Page, name: string): Promise<void> {
  await page.goto("/admin");
  await page.getByRole("button", { name: "ワークスペースを作る" }).click();
  const dialog = page.getByRole("dialog", { name: "ワークスペースを作る" });
  await dialog.getByLabel("名前").fill(name);
  await dialog.getByRole("button", { name: "作る" }).click();
  await expect(switcher(page, name)).toBeVisible();
}
