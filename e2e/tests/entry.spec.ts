import { expect, test, type Page } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { login } from "../support/login";
import { alice, bob } from "../support/users";

// 入口(ログアウト・ワークスペースの作成・招待・切り替え)を確かめる。
// ワークスペースは一意の名前で新しく作り、テストデータのワークスペースは書き換えない。

// 他のテストや前の実行と混ざらない名前
function unique(prefix: string): string {
  return `${prefix} ${Date.now()}`;
}

function switcher(page: Page, workspace: string) {
  return page
    .getByRole("navigation", { name: "メインメニュー" })
    .getByRole("button", { name: `ワークスペースを切り替える(現在: ${workspace})` });
}

// ログイン済みの alice(システム管理者)で、システム管理の画面からワークスペースを作る。作ると、そのワークスペースへ移る。
async function createWorkspace(page: Page, name: string): Promise<void> {
  await page.goto("/admin");
  await page.getByRole("button", { name: "ワークスペースを作る" }).click();
  const dialog = page.getByRole("dialog", { name: "ワークスペースを作る" });
  await dialog.getByLabel("名前").fill(name);
  await dialog.getByRole("button", { name: "作る" }).click();
  await expect(switcher(page, name)).toBeVisible();
}

test("ログアウトするとウェルカム画面に戻る", async ({ page }) => {
  await login(page, alice);
  // 未応答の招待があるとボタンの名前に件数が付くので、先頭で合わせる
  await page.getByRole("button", { name: /^アカウントのメニュー/ }).click();
  // 偽の IdP の end_session を経てから、AUTH_POST_LOGOUT_REDIRECT_URI(/)に戻る
  const endSession = page.waitForRequest((r) => r.url().startsWith("http://localhost:58080/relaydesk/endsession"));
  await page.getByRole("menuitem", { name: "サインアウト" }).click();
  await endSession;
  await expect(page).toHaveURL(/\/welcome$/);
  await expect(page.getByRole("button", { name: "サインイン" })).toBeVisible();
});

test("ワークスペースを作れる", async ({ page }) => {
  await login(page, alice);
  await createWorkspace(page, unique("作ったワークスペース"));
});

test("招待を受けて参加できる", async ({ page, browser }) => {
  await login(page, alice);
  const workspace = unique("招待のワークスペース");
  await createWorkspace(page, workspace);

  // 作ったワークスペースのメンバーの設定から bob を招待する
  await page.getByRole("navigation", { name: "メインメニュー" }).getByRole("link", { name: "設定" }).click();
  await page.getByRole("link", { name: "メンバー" }).click();
  await page.getByLabel("メールアドレス").fill(bob.email);
  await page.getByRole("button", { name: "招待する" }).click();
  await expect(page.getByRole("button", { name: `${bob.email} の招待を取り消す` })).toBeVisible();

  // bob はテストデータのワークスペースのメンバーなので、ログインするとそちらに着く。招待の画面へは自分で移る
  const bobContext = await browser.newContext();
  const bobPage = await bobContext.newPage();
  await login(bobPage, bob);
  await bobPage.goto("/invitations");
  // 他の招待と混ざらないよう、作ったワークスペースの名前で絞る
  await bobPage.getByRole("listitem").filter({ hasText: workspace }).getByRole("button", { name: "参加する" }).click();
  await expect(switcher(bobPage, workspace)).toBeVisible();
  await bobContext.close();
});

test("ワークスペースを切り替えられる", async ({ page }) => {
  await login(page, alice);
  const other = unique("切り替えのワークスペース");
  await createWorkspace(page, other);

  await switcher(page, other).click();
  await page.getByRole("menuitemcheckbox", { name: seed.workspace, exact: true }).click();
  await expect(switcher(page, seed.workspace)).toBeVisible();

  await switcher(page, seed.workspace).click();
  await page.getByRole("menuitemcheckbox", { name: other, exact: true }).click();
  await expect(switcher(page, other)).toBeVisible();
});
