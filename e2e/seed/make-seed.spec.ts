import { expect, test } from "@playwright/test";
import { login } from "../support/login";
import { alice, bob } from "../support/users";
import { seed } from "./seed-data";

// テストデータ(seed.sql)を作る手順。空の DB の上で、すべて画面で操作して作る。
// make-seed.sh からだけ流す(playwright.config.ts の make-seed の project)。ふだんの実行では流れない。
test("テストデータを作る", async ({ page, browser }) => {
  // 空の DB では alice はシステム管理者で、招待の画面からワークスペースを作れる
  await login(page, alice);
  await page.getByRole("button", { name: "ワークスペースを作る" }).click();
  const workspaceDialog = page.getByRole("dialog", { name: "ワークスペースを作る" });
  await workspaceDialog.getByLabel("名前").fill(seed.workspace);
  await workspaceDialog.getByRole("button", { name: "作る" }).click();
  const nav = page.getByRole("navigation", { name: "メインメニュー" });
  await expect(nav.getByRole("button", { name: `ワークスペースを切り替える(現在: ${seed.workspace})` })).toBeVisible();

  // ラベル(ワークスペースの設定)
  await nav.getByRole("link", { name: "設定" }).click();
  await page.getByRole("link", { name: "ラベル" }).click();
  await page.getByRole("button", { name: "ラベルを追加" }).click();
  await page.getByLabel("ラベル名").fill(seed.label);
  await page.getByRole("button", { name: "保存" }).click();
  await expect(page.getByRole("list", { name: "ラベルの一覧" }).getByText(seed.label)).toBeVisible();

  // プロジェクトとタスク
  await nav.getByRole("button", { name: "プロジェクトを作る" }).click();
  const projectDialog = page.getByRole("dialog", { name: "プロジェクトを作る" });
  await projectDialog.getByLabel("キー").fill("SEED");
  await projectDialog.getByLabel("名前").fill(seed.project);
  await projectDialog.getByRole("button", { name: "作る" }).click();
  await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
  await page.getByRole("button", { name: "新規タスク" }).click();
  const taskDialog = page.getByRole("dialog", { name: "タスクを作る" });
  await taskDialog.getByLabel("タイトル").fill(seed.task.title);
  await taskDialog.getByRole("button", { name: "作成して開く" }).click();
  await expect(page.getByRole("heading", { name: seed.task.title, level: 1 })).toBeVisible();
  const taskURL = page.url();

  // bob を招待し、bob でログインして招待を受ける
  await nav.getByRole("link", { name: "設定" }).click();
  await page.getByRole("link", { name: "メンバー" }).click();
  await page.getByLabel("メールアドレス").fill(bob.email);
  await page.getByRole("button", { name: "招待する" }).click();
  await expect(page.getByRole("button", { name: `${bob.email} の招待を取り消す` })).toBeVisible();

  const bobContext = await browser.newContext();
  try {
    const bobPage = await bobContext.newPage();
    await login(bobPage, bob);
    await bobPage.getByRole("button", { name: "参加する" }).click();
    await expect(
      bobPage.getByRole("button", { name: `ワークスペースを切り替える(現在: ${seed.workspace})` }),
    ).toBeVisible();
  } finally {
    await bobContext.close();
  }

  // alice でタスクに担当(bob)・ラベル・コメントを付ける
  await page.goto(taskURL);
  await page.getByRole("button", { name: "担当者: 未割り当て" }).click();
  await page.getByRole("dialog", { name: "担当者" }).getByRole("option", { name: bob.name }).click();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: `担当者: ${bob.name}` })).toBeVisible();
  await page.getByRole("button", { name: "ラベル: なし" }).click();
  await page.getByRole("dialog", { name: "ラベル" }).getByRole("option", { name: seed.label }).click();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: `ラベル: ${seed.label}` })).toBeVisible();
  await page.getByRole("textbox", { name: "コメント" }).fill(seed.task.comment);
  await page.getByRole("button", { name: "送信" }).click();
  const comment = page.getByRole("article", { name: `${alice.name} のコメント` });
  await expect(comment).toContainText(seed.task.comment);

  // 保存されたことを、読み込み直して確かめてから dump に進む
  await page.reload();
  await expect(comment).toContainText(seed.task.comment);
  await expect(page.getByRole("button", { name: `担当者: ${bob.name}` })).toBeVisible();
  await expect(page.getByRole("button", { name: `ラベル: ${seed.label}` })).toBeVisible();
});
