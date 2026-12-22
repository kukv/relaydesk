import { expect, test } from "@playwright/test";
import { login } from "../support/login";
import { alice } from "../support/users";

test("偽の IdP を向いている", async ({ request }) => {
  const res = await request.get("/config.json");
  expect((await res.json()).issuer).toBe("http://localhost:58080/relaydesk");
});

test("alice でログインできる", async ({ page }) => {
  await login(page, alice);
  // 空の DB では alice はシステム管理者になり、ワークスペースの無い状態の画面(届いている招待)が出る
  await expect(page).not.toHaveURL(/\/welcome/);
  await expect(page.getByRole("heading", { name: "招待", level: 1 })).toBeVisible();

  // この画面には名前が出ないので、システム管理者の一覧で userinfo の名前とメールアドレスが入ったことを確かめる
  await page.getByRole("link", { name: "システム管理" }).click();
  const admins = page.getByRole("region", { name: "システム管理者" });
  await expect(admins.getByText(alice.name, { exact: true })).toBeVisible();
  await expect(admins.getByText(alice.email, { exact: true })).toBeVisible();
});
