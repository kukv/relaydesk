import { expect, type Locator, type Page, test } from "@playwright/test";
import { login } from "../support/login";
import { unique } from "../support/unique";
import { alice, bob } from "../support/users";
import { createWorkspace, switcher } from "../support/workspace";

// ワークスペースの設定(ステータス・ラベル・カスタムプロパティ・メンバー)を変えると、タスクの側に効くことを確かめる。
// テストデータのワークスペースはほかのテストが前提にしている(ボードの列の並びなど)ので触らず、
// テストごとに新しいワークスペースとプロジェクトを作って操作する。

const properties = (page: Page) => page.getByRole("complementary", { name: "プロパティ" });

// alice でログインし、新しいワークスペースとプロジェクトを作って、そのプロジェクトにタスクを作って開く。
// 作ったプロジェクトの名前を返す。
async function setUp(page: Page, taskTitle: string): Promise<string> {
  await login(page, alice);
  await createWorkspace(page, unique("設定のワークスペース"));

  const nav = page.getByRole("navigation", { name: "メインメニュー" });
  const project = unique("設定のプロジェクト");
  await nav.getByRole("button", { name: "プロジェクトを作る" }).click();
  const dialog = page.getByRole("dialog", { name: "プロジェクトを作る" });
  // ワークスペースごとに新しいので、キーは固定でよい
  await dialog.getByLabel("キー").fill("SET");
  await dialog.getByLabel("名前").fill(project);
  await dialog.getByRole("button", { name: "作る" }).click();
  await expect(page.getByRole("heading", { name: project, level: 1 })).toBeVisible();

  await page.getByRole("button", { name: "新規タスク" }).click();
  const create = page.getByRole("dialog", { name: "タスクを作る" });
  await create.getByLabel("タイトル").fill(taskTitle);
  await create.getByRole("button", { name: "作成して開く" }).click();
  await expect(page.getByRole("heading", { name: taskTitle, level: 1 })).toBeVisible();
  return project;
}

// 今のワークスペースの設定の節を開く。戻ってくるためにタスクの URL を返す
async function openSettings(page: Page, section: string): Promise<string> {
  const back = page.url();
  // プロジェクトの名前にも「設定」が入るので、完全一致で取る
  await page.getByRole("navigation", { name: "メインメニュー" }).getByRole("link", { name: "設定", exact: true }).click();
  await page.getByRole("navigation", { name: "設定の項目" }).getByRole("link", { name: section }).click();
  await expect(page.getByRole("heading", { name: section, level: 2 })).toBeVisible();
  return back;
}

// name の行の並べ替えのつまみをキーボードで掴み、上の above の行の位置へ動かして置く。保存の応答を待つ。
// 掴むまで・動くまでを待ってから次のキーを押す。掴むと、つまみは押された状態になる。読み上げ(Sortable.tsx の announcements)は
// 掴んだ直後に「自分の位置へ動かしました」で上書きされるので、掴んだことはつまみで、動いたことは読み上げで確かめる
async function moveUp(page: Page, list: Locator, name: string, above: string): Promise<void> {
  const handle = list.getByRole("button", { name: `${name} を並べ替え` });
  const announce = page.getByRole("status");
  const saved = page.waitForResponse((r) => r.request().method() !== "GET" && /\/(statuses|properties)/.test(r.url()));
  await handle.focus();
  await page.keyboard.press("Space");
  await expect(handle).toHaveAttribute("aria-pressed", "true");
  // dnd-kit の KeyboardSensor は、掴んだ後に矢印キーの受け付けを setTimeout(0) で始める。その前の ArrowUp は捨てられるので、
  // ページで setTimeout(0) を 1 回待つ(先に積まれた受け付けの開始が先に動く)
  await page.evaluate(() => new Promise((resolve) => setTimeout(resolve, 0)));
  await page.keyboard.press("ArrowUp");
  await expect(announce.filter({ hasText: `${name} を ${above} の位置へ動かしました` })).toBeAttached();
  await page.keyboard.press("Space");
  expect((await saved).ok()).toBe(true);
}

test("ステータスを足して並べ替えると、タスクのステータスのメニューにその順で出て選べる", async ({ page }) => {
  const task = unique("ステータスのタスク");
  await setUp(page, task);
  const back = await openSettings(page, "ステータス");
  const name = unique("足したステータス");

  await page.getByRole("button", { name: "In Progress にステータスを追加" }).click();
  await page.getByLabel("ステータス名").fill(name);
  await page.getByRole("button", { name: "保存" }).click();
  const inProgress = page.getByRole("list", { name: "In Progress" });
  // 足したステータスは分類の最後に入る。並べ替えの前後で順が違うことを確かめるため、先に今の順を見る
  await expect(inProgress.getByRole("listitem")).toHaveText(["In Progress", name]);

  await moveUp(page, inProgress, name, "In Progress");
  await expect(inProgress.getByRole("listitem")).toHaveText([name, "In Progress"]);
  await page.reload();
  await expect(inProgress.getByRole("listitem")).toHaveText([name, "In Progress"]);

  // タスクのステータスのメニューは、ワークスペースのステータスを並び順に出す
  await page.goto(back);
  await properties(page).getByRole("button", { name: /^ステータス: / }).click();
  await expect(page.getByRole("menuitemcheckbox")).toHaveText([
    "Backlog",
    "ToDo",
    name,
    "In Progress",
    "On Hold",
    "In Review",
    "Done",
    "Cancel",
    "Duplicate",
  ]);
  await page.getByRole("menuitemcheckbox", { name, exact: true }).click();
  await expect(properties(page).getByRole("button", { name: `ステータス: ${name}` })).toBeVisible();
  await page.reload();
  await expect(properties(page).getByRole("button", { name: `ステータス: ${name}` })).toBeVisible();
});

test("ラベルを足すと、タスクに付けられる", async ({ page }) => {
  const task = unique("ラベルのタスク");
  await setUp(page, task);
  const back = await openSettings(page, "ラベル");
  const name = unique("足したラベル");

  await page.getByRole("button", { name: "ラベルを追加" }).click();
  await page.getByLabel("ラベル名").fill(name);
  await page.getByRole("button", { name: "保存" }).click();
  await expect(page.getByRole("list", { name: "ラベルの一覧" }).getByRole("listitem")).toHaveText([name]);

  await page.goto(back);
  await properties(page).getByRole("button", { name: "ラベル: なし" }).click();
  await page.getByRole("dialog", { name: "ラベル" }).getByRole("option", { name }).click();
  await page.keyboard.press("Escape");
  await expect(properties(page).getByRole("button", { name: `ラベル: ${name}` })).toBeVisible();
  await page.reload();
  await expect(properties(page).getByRole("button", { name: `ラベル: ${name}` })).toBeVisible();
});

test("カスタムプロパティを足して並べ替え、プロジェクトで選ぶと、タスクにその順で出て値を入れられる", async ({ page }) => {
  const task = unique("プロパティのタスク");
  const project = await setUp(page, task);
  const taskUrl = await openSettings(page, "カスタムプロパティ");
  const text = unique("テキストのプロパティ");
  const select = unique("単一選択のプロパティ");
  const option = "高";

  await page.getByRole("button", { name: "プロパティを追加" }).click();
  let dialog = page.getByRole("dialog", { name: "プロパティを追加" });
  await dialog.getByLabel("名前").fill(text);
  await dialog.getByRole("button", { name: "追加する" }).click();
  await expect(dialog).toBeHidden();

  await page.getByRole("button", { name: "プロパティを追加" }).click();
  dialog = page.getByRole("dialog", { name: "プロパティを追加" });
  await dialog.getByLabel("名前").fill(select);
  await dialog.getByLabel("型").click();
  await page.getByRole("option", { name: "単一選択" }).click();
  await dialog.getByRole("button", { name: "選択肢を追加" }).click();
  await dialog.getByLabel("選択肢 1 の名前").fill(option);
  await dialog.getByRole("button", { name: "追加する" }).click();
  await expect(dialog).toBeHidden();

  const list = page.getByRole("list", { name: "カスタムプロパティ" });
  const names = list.getByRole("listitem").getByText(/のプロパティ /);
  await expect(names).toHaveText([text, select]);
  await moveUp(page, list, select, text);
  await expect(names).toHaveText([select, text]);
  await page.reload();
  await expect(names).toHaveText([select, text]);

  // 共通の定義はプロジェクトで選んだものだけがタスクに出る
  await page.getByRole("navigation", { name: "メインメニュー" }).getByRole("link", { name: project }).click();
  await page.getByRole("navigation", { name: "プロジェクトの画面" }).getByRole("link", { name: "設定", exact: true }).click();
  const selection = page.getByRole("list", { name: "ワークスペースのプロパティ" });
  // 印は保存の応答で取り直した選択から付く(押した時点では変わらない)ので、check() ではなく押して印を待つ
  for (const name of [text, select]) {
    const box = selection.getByRole("checkbox", { name });
    await expect(box).not.toBeChecked();
    await box.click();
    await expect(box).toBeChecked();
  }

  await page.goto(taskUrl);
  await expect(properties(page).getByRole("term").filter({ hasText: /のプロパティ / })).toHaveText([select, text]);
  await properties(page).getByRole("button", { name: `${select}: —` }).click();
  await page.getByRole("menuitemcheckbox", { name: option, exact: true }).click();
  await expect(properties(page).getByRole("button", { name: `${select}: ${option}` })).toBeVisible();
  await page.reload();
  await expect(properties(page).getByRole("button", { name: `${select}: ${option}` })).toBeVisible();
});

test("メンバーのロールを変えると設定の操作が変わり、外すとワークスペースを開けなくなる", async ({ page, browser }) => {
  await login(page, alice);
  const workspace = unique("メンバーのワークスペース");
  await createWorkspace(page, workspace);
  const workspaceId = new URL(page.url()).pathname.split("/")[2];
  await openSettings(page, "メンバー");
  await page.getByLabel("メールアドレス").fill(bob.email);
  await page.getByRole("button", { name: "招待する" }).click();
  await expect(page.getByRole("button", { name: `${bob.email} の招待を取り消す` })).toBeVisible();

  const bobContext = await browser.newContext();
  try {
    const bobPage = await bobContext.newPage();
    await login(bobPage, bob);
    await bobPage.goto("/invitations");
    await bobPage.getByRole("listitem").filter({ hasText: workspace }).getByRole("button", { name: "参加する" }).click();
    await expect(switcher(bobPage, workspace)).toBeVisible();

    // 招待で入った人はメンバー。ラベルを足す操作は管理者だけに出る。
    // ロールを読み込む前も操作は出ないので、ロールで出るサイドメニューの「プロジェクトを作る」(管理者とメンバー)を待ってから確かめる
    const labelsUrl = `/w/${workspaceId}/settings/labels`;
    await bobPage.goto(labelsUrl);
    await expect(bobPage.getByRole("heading", { name: "ラベル", level: 2 })).toBeVisible();
    await expect(
      bobPage.getByRole("navigation", { name: "メインメニュー" }).getByRole("button", { name: "プロジェクトを作る" }),
    ).toBeVisible();
    await expect(bobPage.getByRole("button", { name: "ラベルを追加" })).toHaveCount(0);

    // 設定の変更にはイベントが無いので、bob の招待の受け入れは読み込み直して取り直す
    await page.reload();
    await page.getByRole("button", { name: `${bob.name} のロール: メンバー`, exact: true }).click();
    await page.getByRole("menuitemcheckbox", { name: "管理者", exact: true }).click();
    await expect(page.getByRole("button", { name: `${bob.name} のロール: 管理者`, exact: true })).toBeVisible();
    await bobPage.reload();
    await expect(bobPage.getByRole("button", { name: "ラベルを追加" })).toBeVisible();

    await page.getByRole("button", { name: `${bob.name} を外す` }).click();
    const dialog = page.getByRole("dialog", { name: "メンバーを外しますか" });
    await dialog.getByRole("button", { name: "外す" }).click();
    await expect(dialog).toBeHidden();
    await expect(page.getByRole("button", { name: `${bob.name} を外す` })).toHaveCount(0);

    // 外れたワークスペースの URL を開くと、ほかのワークスペースへ戻される(どこへ戻るかはほかのテストの招待で変わる)
    await bobPage.goto(labelsUrl);
    await expect(bobPage).not.toHaveURL(new RegExp(`/w/${workspaceId}(/|$)`));
    const bobSwitcher = bobPage
      .getByRole("navigation", { name: "メインメニュー" })
      .getByRole("button", { name: /^ワークスペースを切り替える/ });
    await expect(bobSwitcher).toBeVisible();
    await expect(bobSwitcher).not.toHaveAccessibleName(`ワークスペースを切り替える(現在: ${workspace})`);
  } finally {
    await bobContext.close();
  }
});
