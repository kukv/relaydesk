import { expect, type Page, test } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { subscribed, trackEventStreams } from "../support/events";
import {
  addDoneRule,
  createAndOpenProjectTask,
  createProject,
  openRunLog,
  openWorkflowTab,
  setStatus,
} from "../support/rules";
import { createAndOpenTask, openSeededProject } from "../support/seeded";
import { unique } from "../support/unique";

// ルール(自動化)が worker で実行されることを確かめる(playwright.config.ts の worker モードの webServer)。
//
// 「動かない」は、同じ出来事で動く目印のルールの結果が出た後に確かめる。根拠(server/internal/app/rule/engine.go):
// Engine.Handle は 1 つの出来事に当たるルールを 1 つのトランザクション(InTx)で全部評価し、コメントなどの変更と実行の
// 記録をまとめてコミットする。だから目印のコメントが画面に出た時点で、同じ出来事でほかのルールが書くはずの
// コメントと記録もコミット済みで、コメントの一覧は 1 回の応答なので本体は一緒に出る。固定の待ちは要らない。
// ただしルールの名前は本体と別の応答で届くことがある(一覧に無い別のプロジェクトのルールは 1 つずつ引き、届くまで
// 吹き出しは「ルール のコメント」)。だから「コメントが無い」は名前で絞らず、タスクのコメントの総数で確かめる。

const properties = (page: Page) => page.getByRole("complementary", { name: "プロパティ" });

// 開いているタスクのコメントの全部
const comments = (page: Page) => page.getByRole("article", { name: /のコメント$/ });

// ルールが書いたコメント。吹き出しの名前は「ルール「名前」」になる
const commentBy = (page: Page, rule: string) => page.getByRole("article", { name: `ルール「${rule}」 のコメント` });

test("プロジェクトで作ったルールが、タスクの操作で再読み込みなしに効き、実行の記録に残る", async ({ page }) => {
  const project = unique("ルールのプロジェクト");
  const rule = unique("完了したら印を付ける");
  const text = unique("完了しました");
  const streams = trackEventStreams(page);
  await openSeededProject(page);
  await createProject(page, project);
  await openWorkflowTab(page, project);
  await addDoneRule(page, rule, [{ label: seed.label }, { comment: text }]);
  const key = await createAndOpenProjectTask(page, project, unique("ルールで変わるタスク"));

  // 変える前
  await expect(properties(page).getByRole("button", { name: "ステータス: ToDo" })).toBeVisible();
  await expect(properties(page).getByRole("button", { name: "ラベル: なし" })).toBeVisible();
  // 履歴の行(作成)が出ていれば、アクティビティは読み込み済み
  await expect(page.getByRole("list", { name: "アクティビティ" }).getByRole("listitem")).toHaveCount(1);
  await expect(commentBy(page, rule)).toHaveCount(0);

  await expect.poll(() => subscribed(page, streams)).toBe(true);
  const opened = streams.opened;
  let navigations = 0;
  page.on("framenavigated", (f) => f === page.mainFrame() && navigations++);

  await setStatus(page, "Done");
  await expect(properties(page).getByRole("button", { name: `ラベル: ${seed.label}` })).toBeVisible();
  await expect(commentBy(page, rule).filter({ hasText: text })).toBeVisible();
  // 再読み込みも遷移もせず、再接続(全クエリの取り直し)もしていない
  expect(navigations).toBe(0);
  expect(subscribed(page, streams)).toBe(true);
  expect(streams.opened).toBe(opened);

  await openWorkflowTab(page, project);
  const runs = (await openRunLog(page, rule)).getByRole("list", { name: "実行の記録" }).getByRole("listitem");
  await expect(runs).toHaveCount(1);
  await expect(runs.getByRole("link", { name: key, exact: true })).toBeVisible();
  await expect(runs.getByText("変更しました", { exact: true })).toBeVisible();
});

test("既定のルールで、親タスクをキャンセルすると子タスクもキャンセルになる", async ({ page }) => {
  const rule = "親タスクがキャンセルされたら子タスクもキャンセルにする";
  const parent = unique("キャンセルする親");
  const child = unique("キャンセルされる子");
  await createAndOpenTask(page, parent);
  const children = page.getByRole("region", { name: "子タスク", exact: true });
  await children.getByRole("button", { name: "子タスクを追加" }).click();
  const dialog = page.getByRole("dialog", { name: "子タスクを作る" });
  await dialog.getByLabel("タイトル").fill(child);
  await dialog.getByRole("button", { name: "作成", exact: true }).click();
  await expect(dialog).toBeHidden();

  // 変える前の子は ToDo
  await children.getByRole("link", { name: child }).click();
  await expect(page.getByRole("heading", { name: child, level: 1 })).toBeVisible();
  await expect(properties(page).getByRole("button", { name: "ステータス: ToDo" })).toBeVisible();
  await page.goBack();
  await expect(page.getByRole("heading", { name: parent, level: 1 })).toBeVisible();

  await setStatus(page, "Cancel");
  await children.getByRole("link", { name: child }).click();
  await expect(page.getByRole("heading", { name: child, level: 1 })).toBeVisible();
  await expect(properties(page).getByRole("button", { name: "ステータス: Cancel" })).toBeVisible();
  // 子を変えたのは既定のルール(履歴の行為者がルールになる)
  await expect(
    page.getByRole("list", { name: "アクティビティ" }).getByRole("listitem").filter({ hasText: `ルール「${rule}」 が` }),
  ).toContainText("Cancel");
});

test("無効にしたルールは動かない", async ({ page }) => {
  const project = unique("無効化のプロジェクト");
  const target = unique("無効にするルール");
  const marker = unique("目印のルール");
  await openSeededProject(page);
  await createProject(page, project);
  await openWorkflowTab(page, project);
  await addDoneRule(page, target, [{ comment: "無効にするルールのコメント" }]);
  await addDoneRule(page, marker, [{ comment: "目印のコメント" }]);

  // 有効な間は、両方のルールが動く
  const firstKey = await createAndOpenProjectTask(page, project, unique("有効な間のタスク"));
  await setStatus(page, "Done");
  await expect(commentBy(page, marker)).toBeVisible();
  await expect(commentBy(page, target)).toBeVisible();

  await openWorkflowTab(page, project);
  const toggle = page.getByRole("switch", { name: target, exact: true });
  await expect(toggle).toBeChecked();
  await toggle.click();
  // 切り替えはサーバに保存して取り直した後に画面に出る
  await expect(toggle).not.toBeChecked();

  await createAndOpenProjectTask(page, project, unique("無効にした後のタスク"));
  await setStatus(page, "Done");
  await expect(commentBy(page, marker)).toBeVisible();
  await expect(comments(page)).toHaveCount(1);

  // 実行の記録も、有効な間の 1 件だけ
  await openWorkflowTab(page, project);
  const runs = (await openRunLog(page, target)).getByRole("list", { name: "実行の記録" }).getByRole("listitem");
  await expect(runs).toHaveCount(1);
  await expect(runs.getByRole("link", { name: firstKey, exact: true })).toBeVisible();
});

test("プロジェクトのルールは、別のプロジェクトのタスクには効かない", async ({ page }) => {
  const projectA = unique("範囲のプロジェクトA");
  const projectB = unique("範囲のプロジェクトB");
  const ruleA = unique("Aのルール");
  const ruleB = unique("Bのルール");
  await openSeededProject(page);
  for (const [project, rule] of [
    [projectA, ruleA],
    [projectB, ruleB],
  ]) {
    await createProject(page, project);
    await openWorkflowTab(page, project);
    await addDoneRule(page, rule, [{ comment: `${rule}のコメント` }]);
  }

  // B のタスクには B のルール(目印)だけが効く
  await createAndOpenProjectTask(page, projectB, unique("Bのタスク"));
  await setStatus(page, "Done");
  await expect(commentBy(page, ruleB)).toBeVisible();
  await expect(comments(page)).toHaveCount(1);

  // A のルールは、A のタスクには効く
  const keyA = await createAndOpenProjectTask(page, projectA, unique("Aのタスク"));
  await setStatus(page, "Done");
  await expect(commentBy(page, ruleA)).toBeVisible();
  await expect(comments(page)).toHaveCount(1);

  // A のルールの実行の記録は、A のタスクの 1 件だけ
  await openWorkflowTab(page, projectA);
  const runs = (await openRunLog(page, ruleA)).getByRole("list", { name: "実行の記録" }).getByRole("listitem");
  await expect(runs).toHaveCount(1);
  await expect(runs.getByRole("link", { name: keyA, exact: true })).toBeVisible();
});
