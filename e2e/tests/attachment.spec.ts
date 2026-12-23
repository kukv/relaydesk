import { expect, test } from "@playwright/test";
import { createAndOpenTask } from "../support/seeded";
import { unique } from "../support/unique";
import { alice } from "../support/users";

// 添付を確かめる。画像をコメントに添付して送り、presigned URL の先(Garage)から読めて表示されることを見る。
// 一意のタイトルのタスクを作ってから操作し、テストデータのタスクは書き換えない。

test("画像を添付すると、Garage から読めて表示される", async ({ page }) => {
  await createAndOpenTask(page, unique("添付するタスク"));

  // 「ファイルを添付」の隠れた入力にはラベルが無く role で取れないので、ここだけ型で取る。
  // 本文を編集していない間、ページにある入力はコメント欄の 1 つだけ
  await page.locator('input[type="file"]').setInputFiles("fixtures/pixel.png");
  // アップロードが終わると、コメント欄に画像のリンクが差し込まれる
  const box = page.getByRole("textbox", { name: "コメント" });
  await expect(box).toHaveValue(/^!\[pixel\.png\]\(attachment:[^)]+\)/);
  await page.getByRole("button", { name: "送信" }).click();

  const img = page.getByRole("article", { name: `${alice.name} のコメント` }).getByRole("img", { name: "pixel.png" });
  await expect(img).toBeVisible();
  // 画像はサーバを通さず、署名付きの URL で Garage(STORAGE_PUBLIC_ENDPOINT)から直に読む
  await expect(img).toHaveAttribute("src", /^http:\/\/localhost:53900\/relaydesk-attachments\/.*X-Amz-Signature=/);
  // presigned URL の先(localhost:53900)から実際に読めたこと(読めなければ naturalWidth は 0 のまま)
  await expect.poll(() => img.evaluate((el: HTMLImageElement) => el.naturalWidth)).toBeGreaterThan(0);
});
