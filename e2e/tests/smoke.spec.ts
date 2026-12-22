import { expect, test } from "@playwright/test";
import { login } from "../support/login";
import { alice } from "../support/users";

test("偽の IdP を向いている", async ({ request }) => {
  const res = await request.get("/config.json");
  expect((await res.json()).issuer).toBe("http://localhost:58080/relaydesk");
});

test("alice でログインできる", async ({ page }) => {
  await login(page, alice);
  // テストデータでは alice はワークスペースのメンバーなので、ワークスペースの画面に着く
  await expect(page).not.toHaveURL(/\/welcome/);
  await expect(page.getByRole("navigation", { name: "メインメニュー" })).toBeVisible();

  // システム管理者の一覧に名前とメールアドレスが出ることを確かめる。ただし alice の行はテストデータ(seed.sql)に
  // もう入っているので、今回のログインで userinfo から入ったことの証明にはならない。
  // userinfo の中身が入ることは、空の DB で流す make-seed(seed/make-seed.spec.ts)の bob のログインで確かめている
  await page.goto("/admin");
  const admins = page.getByRole("region", { name: "システム管理者" });
  await expect(admins.getByText(alice.name, { exact: true })).toBeVisible();
  await expect(admins.getByText(alice.email, { exact: true })).toBeVisible();
});
