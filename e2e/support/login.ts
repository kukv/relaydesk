import type { Page } from "@playwright/test";
import type { E2EUser } from "./users";

// 偽の IdP(mock-oauth2-server)の画面でサインインし、relaydesk に戻るまで待つ。
// 画面で入れた claims は、ID トークン・アクセストークン・userinfo の応答にそのまま入る。
export async function login(page: Page, user: E2EUser): Promise<void> {
  await page.goto("/");
  await signInFromWelcome(page, user);
}

// ウェルカム画面(/welcome)に居るところから、login と同じ手順でサインインする。
// 未ログインで開いた URL へサインインの後に戻ることを確かめるときに使う(login は / から始めるので戻り先が変わる)。
export async function signInFromWelcome(page: Page, user: E2EUser): Promise<void> {
  const origin = new URL(page.url()).origin;
  await page.getByRole("button", { name: "サインイン" }).click();

  await page.getByPlaceholder("Enter any user/subject").fill(user.sub);
  await page
    .locator('textarea[name="claims"]')
    .fill(JSON.stringify({ email: user.email, email_verified: true, name: user.name }));
  await page.getByRole("button", { name: "Sign-in" }).click();

  // /auth/callback でトークンを受け取り、relaydesk の画面へ移るまで待つ。
  await page.waitForURL((url) => url.origin === origin && url.pathname !== "/auth/callback");
}
