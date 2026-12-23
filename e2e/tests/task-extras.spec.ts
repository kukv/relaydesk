import { expect, type Page, test } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { login, signInFromWelcome } from "../support/login";
import { createAndOpenTask, createTask, openSeededProject } from "../support/seeded";
import { unique } from "../support/unique";
import { alice } from "../support/users";
import { createWorkspace } from "../support/workspace";

// タスクの詳細の基本以外の操作(子タスク・重複の印など)と、キーや古い形の URL で開くことを確かめる。
// テストデータのプロジェクトに一意のタイトルのタスクを作ってから操作し、テストデータのタスクは書き換えない。
// プロジェクトを足すときは新しいワークスペースを作ってその中に作る。

const properties = (page: Page) => page.getByRole("complementary", { name: "プロパティ" });

// 開いているタスクのキー(URL の末尾)
const taskKey = (page: Page) => new URL(page.url()).pathname.split("/").pop()!;

// 開いている画面のワークスペースの ID(URL の /w/{id}/...)
const workspaceId = (page: Page) => new URL(page.url()).pathname.split("/")[2];

// テストデータのタスク(SEED-1「既存のタスク」)の URL
const seededTaskPath = (ws: string) => `/w/${ws}/tasks/SEED-1`;

test("子タスクを作ると親に完了の数が出て、子を完了にすると親と一覧の数が変わる", async ({ page }) => {
  const parentTitle = unique("親のタスク");
  const childA = unique("子タスクA");
  const childB = unique("子タスクB");
  await createAndOpenTask(page, parentTitle);
  const parentKey = taskKey(page);
  const children = page.getByRole("region", { name: "子タスク", exact: true });
  await expect(children.getByText("子タスクはありません")).toBeVisible();

  // 子の追加の枠には「作成して開く」が無く、作ると親の詳細に留まる
  for (const title of [childA, childB]) {
    await children.getByRole("button", { name: "子タスクを追加" }).click();
    const dialog = page.getByRole("dialog", { name: "子タスクを作る" });
    await dialog.getByLabel("タイトル").fill(title);
    await dialog.getByRole("button", { name: "作成", exact: true }).click();
    await expect(dialog).toBeHidden();
    await expect(children.getByRole("link", { name: title })).toBeVisible();
  }
  await expect(children.getByRole("link")).toHaveCount(2);
  await expect(children.getByText("0/2 完了")).toBeVisible();

  // 一覧ではタイトルの横に読み上げ用の「子タスク 」と数が出る。ほかのテストのタスクの数を拾わないよう、親の行に絞る。
  // ログイン済みなので、メインメニューからプロジェクトの一覧へ移る
  const openList = async () => {
    await page.getByRole("navigation", { name: "メインメニュー" }).getByRole("link", { name: seed.project }).click();
    await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
  };
  const row = page.getByRole("row").filter({ has: page.getByRole("link", { name: parentTitle, exact: true }) });
  await openList();
  await expect(row).toContainText("子タスク 0/2");
  await row.getByRole("link", { name: parentTitle, exact: true }).click();
  await expect(page.getByRole("heading", { name: parentTitle, level: 1 })).toBeVisible();

  // 子の詳細には子タスクの欄が無く、パンくずに親のキーのリンクが出る
  await children.getByRole("link", { name: childA }).click();
  await expect(page.getByRole("heading", { name: childA, level: 1 })).toBeVisible();
  await expect(page).not.toHaveURL(new RegExp(`/tasks/${parentKey}$`));
  // 子のタイトルにも「子タスク」が入るので、完全一致で取る
  await expect(page.getByRole("heading", { name: "子タスク", exact: true })).toHaveCount(0);
  const parentLink = page.getByRole("link", { name: parentKey, exact: true });
  await expect(parentLink).toBeVisible();

  // 新しいタスクのステータスはサーバの既定。完了の分類(Done)でないことを先に見る
  const status = properties(page).getByRole("button", { name: /^ステータス: / });
  await expect(status).not.toHaveAccessibleName(/^ステータス: Done/);
  await status.click();
  await page.getByRole("menuitemcheckbox", { name: "Done", exact: true }).click();
  await expect(properties(page).getByRole("button", { name: "ステータス: Done" })).toBeVisible();

  await parentLink.click();
  await expect(page).toHaveURL(new RegExp(`/tasks/${parentKey}$`));
  await expect(page.getByRole("heading", { name: parentTitle, level: 1 })).toBeVisible();
  await expect(children.getByText("1/2 完了")).toBeVisible();
  await expect(children.getByText("0/2 完了")).toHaveCount(0);

  await openList();
  await expect(row).toContainText("子タスク 1/2");
});

test("ステータスを Duplicate にして重複元を選ぶと、両方のタスクの関連に出る", async ({ page }) => {
  const titleA = unique("重複元のタスク");
  const titleB = unique("重複のタスク");
  const main = page.getByRole("navigation", { name: "メインメニュー" });
  const relations = page.getByRole("region", { name: "関連", exact: true });
  const status = properties(page).getByRole("button", { name: /^ステータス: / });

  // 重複元 A を作って開き、キーを控える
  await createAndOpenTask(page, titleA);
  const keyA = taskKey(page);

  // ログイン済みなので、メインメニューから一覧へ戻って B を作って開く
  await main.getByRole("link", { name: seed.project }).click();
  await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
  await createTask(page, titleB);
  await page.getByRole("main").getByRole("link", { name: titleB, exact: true }).click();
  await expect(page.getByRole("heading", { name: titleB, level: 1 })).toBeVisible();
  const keyB = taskKey(page);
  expect(keyB).not.toBe(keyA);

  // 変える前: 新しいタスクはサーバの既定(「未着手」の分類の ToDo。テストデータで未着手の分類はこれだけ)で、関連も無い
  const initialStatus = properties(page).getByRole("button", { name: "ステータス: ToDo" });
  await expect(initialStatus).toBeVisible();
  await expect(relations.getByText("関連はありません")).toBeVisible();

  // Duplicate を選ぶと重複元を選ぶダイアログが出る。テストデータのプロジェクトには他のテストのタスクも溜まるので、一意のタイトルで絞って選ぶ
  await status.click();
  await page.getByRole("menuitemcheckbox", { name: "Duplicate", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "重複元のタスクを選ぶ" });
  await expect(dialog).toContainText(`${keyB} を、どのタスクの重複にするかを選んでください`);
  await dialog.getByRole("combobox", { name: "タスクを探す…" }).fill(titleA);
  await dialog.getByRole("option", { name: `${keyA} ${titleA}`, exact: true }).click();
  await expect(dialog).toBeHidden();

  // B: ステータスが Duplicate になり、関連の欄の A の行に「duplicates」が出る
  const relationTo = (key: string) =>
    relations.getByRole("listitem").filter({ has: page.getByRole("link", { name: key, exact: true }) });
  const expectDuplicateOfA = async () => {
    await expect(properties(page).getByRole("button", { name: "ステータス: Duplicate" })).toBeVisible();
    await expect(relations.getByRole("listitem")).toHaveCount(1);
    await expect(relationTo(keyA).getByText("duplicates", { exact: true })).toBeVisible();
  };
  await expectDuplicateOfA();

  // 再読み込みしても残る(保存された)
  await page.reload();
  await expect(page.getByRole("heading", { name: titleB, level: 1 })).toBeVisible();
  await expectDuplicateOfA();

  // A: 関連の欄の B の行に「is duplicated by」が出て、A のステータスは Duplicate にならない
  await relationTo(keyA).getByRole("link", { name: keyA, exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`/tasks/${keyA}$`));
  await expect(page.getByRole("heading", { name: titleA, level: 1 })).toBeVisible();
  await expect(relations.getByRole("listitem")).toHaveCount(1);
  await expect(relationTo(keyB).getByText("is duplicated by", { exact: true })).toBeVisible();
  await expect(initialStatus).toBeVisible();
});

test("キーの URL を直接開くとそのタスクが出て、無いキーでは見られない旨が出る", async ({ page }) => {
  await openSeededProject(page);
  const ws = workspaceId(page);
  const seeded = page.getByRole("heading", { name: seed.task.title, level: 1 });

  await page.goto(seededTaskPath(ws));
  await expect(seeded).toBeVisible();

  // 形は正しいが無いキー(形の不正なキーは 400 で別の表示になるので混ぜない)
  await page.goto(`/w/${ws}/tasks/SEED-999999`);
  await expect(page.getByText("このタスクは見られなくなりました")).toBeVisible();
  await expect(page.getByRole("link", { name: "一覧へ戻る" })).toBeVisible();
  await expect(seeded).toHaveCount(0);
});

test("別のプロジェクトへ移したタスクは、古いキーの URL で開くと新しいキーへ移る", async ({ page }) => {
  await login(page, alice);
  await createWorkspace(page, unique("移動のワークスペース"));
  const nav = page.getByRole("navigation", { name: "メインメニュー" });

  // 移し元(OLD)と移し先(NEW)のプロジェクトを作る。ワークスペースごとに新しいので、キーは固定でよい
  const from = unique("移し元のプロジェクト");
  const to = unique("移し先のプロジェクト");
  for (const [key, name] of [
    ["OLD", from],
    ["NEW", to],
  ]) {
    await nav.getByRole("button", { name: "プロジェクトを作る" }).click();
    const dialog = page.getByRole("dialog", { name: "プロジェクトを作る" });
    await dialog.getByLabel("キー").fill(key);
    await dialog.getByLabel("名前").fill(name);
    await dialog.getByRole("button", { name: "作る" }).click();
    await expect(page.getByRole("heading", { name, level: 1 })).toBeVisible();
  }

  // 移し元にタスクを作って開き、古い URL を控える
  const title = unique("移すタスク");
  // メニューのリンクの名前はステータスの分類(ToDo など)から始まるので、部分一致で取る(移し元と移し先は名前が違う)
  await nav.getByRole("link", { name: from }).click();
  await expect(page.getByRole("heading", { name: from, level: 1 })).toBeVisible();
  await page.getByRole("button", { name: "新規タスク" }).click();
  const create = page.getByRole("dialog", { name: "タスクを作る" });
  await create.getByLabel("タイトル").fill(title);
  await create.getByRole("button", { name: "作成して開く" }).click();
  const heading = page.getByRole("heading", { name: title, level: 1 });
  await expect(heading).toBeVisible();
  await expect(page).toHaveURL(/\/tasks\/OLD-\d+$/);
  const oldKey = taskKey(page);
  const oldPath = new URL(page.url()).pathname;

  // 「その他の操作」から移し先のプロジェクトへ移す。移すと詳細の URL が新しいキーに置き換わる
  await page.getByRole("button", { name: "その他の操作" }).click();
  await page.getByRole("menuitem", { name: "別のプロジェクトへ移す" }).click();
  const move = page.getByRole("dialog", { name: "別のプロジェクトへ移す" });
  await move.getByRole("option", { name: to, exact: true }).click();
  await move.getByRole("button", { name: "移す", exact: true }).click();
  await expect(move).toBeHidden();
  await expect(page).toHaveURL(/\/tasks\/NEW-\d+$/);
  const newKey = taskKey(page);
  expect(newKey).not.toBe(oldKey);

  // 古いキーの URL を開き直すと、新しいキーの URL に置き換わってそのタスクが出る(転送されず古いキーのままでも見出しは出るので、URL で確かめる)
  await page.goto(oldPath);
  await expect(page).toHaveURL(new RegExp(`/tasks/${newKey}$`));
  await expect(heading).toBeVisible();
});

test("古い形の URL(teams・agents)は設定の画面へ移る", async ({ page }) => {
  await openSeededProject(page);
  const ws = workspaceId(page);

  for (const [section, name] of [
    ["teams", "チーム"],
    ["agents", "エージェント"],
  ]) {
    await page.goto(`/w/${ws}/${section}`);
    await expect(page).toHaveURL(new RegExp(`/w/${ws}/settings/${section}$`));
    await expect(page.getByRole("heading", { name: "ワークスペース設定", level: 1 })).toBeVisible();
    await expect(page.getByRole("heading", { name, level: 2 })).toBeVisible();
  }
});

test("ログインしていないときにタスクの URL を開くと、ログインした後にその URL へ戻る", async ({ page, browser }) => {
  // ワークスペースの ID を知るためにログインしておく。確かめはログインしていない新しい context で行う
  await openSeededProject(page);
  const path = seededTaskPath(workspaceId(page));

  const context = await browser.newContext();
  try {
    const anon = await context.newPage();
    await anon.goto(path);
    await expect(anon).toHaveURL(/\/welcome$/);
    // login() は / から始めて戻り先を覚え直すので使わず、ウェルカム画面からサインインする
    await signInFromWelcome(anon, alice);
    await expect(anon).toHaveURL(new RegExp(`${path}$`));
    await expect(anon.getByRole("heading", { name: seed.task.title, level: 1 })).toBeVisible();
  } finally {
    await context.close();
  }
});
