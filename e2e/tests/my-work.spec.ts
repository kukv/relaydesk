import { expect, type Page, test } from "@playwright/test";
import { createTask, openSeededProject } from "../support/seeded";
import { unique } from "../support/unique";
import { alice } from "../support/users";

// マイタスク(自分か自分のチームが担当の、完了・キャンセル以外のタスクを期限でまとめた一覧)を確かめる。
// テストデータのプロジェクトに一意のタイトルのタスクを作ってから操作し、テストデータのタスクは書き換えない。
// マイタスクにはほかのテストで Alice が担当になったタスクも溜まるので、行は一意のタイトルのリンクで取る。

const properties = (page: Page) => page.getByRole("complementary", { name: "プロパティ" });

// ブラウザのローカルの今日(YYYY-MM-DD)。マイタスクは画面を描くときのブラウザのローカルの日付で「今日」を決める
// (web/src/features/tasks/dates.ts の todayString)ので、テストを動かす側ではなくブラウザで同じ計算をする
const browserToday = (page: Page): Promise<string> =>
  page.evaluate(() => {
    const now = new Date();
    const pad = (n: number) => String(n).padStart(2, "0");
    return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
  });

// ログイン済みのときに使う。メインメニューからマイタスクを開き、読み込みを終えるまで待つ
// (件数の要約は読み込みの後にだけ出る。読み込み中も見出しは出るので、見出しだけでは待てない)
const openMyTasks = async (page: Page): Promise<void> => {
  await page.getByRole("navigation", { name: "メインメニュー" }).getByRole("link", { name: "マイタスク" }).click();
  await expect(page.getByRole("heading", { name: "マイタスク", level: 1 })).toBeVisible();
  await expect(page.getByText(/^自分と、自分が入っているチームの担当 · /)).toBeVisible();
};

// マイタスクの期限のまとまり(見出しは「今日」などの名前と件数)。見出しと表は同じ section に入る
const bucket = (page: Page, label: string) =>
  page.locator("section").filter({ has: page.getByRole("heading", { name: label, level: 2 }) });

test("自分が担当のタスクがマイタスクの期限の見出しの下に出て、完了にすると消える", async ({ page }) => {
  const assigned = unique("マイタスクに出るタスク");
  const unassigned = unique("担当のいないタスク");
  const main = page.getByRole("main");
  const assignedLink = main.getByRole("link", { name: assigned, exact: true });

  // ブラウザの日付を固定する(Date だけを固定し、タイマーは進む)。期限を入れてからマイタスクを描くまでに
  // 日付をまたいでも「今日」がずれない。固定するのはテストの始まりの今なので、トークンの期限(oidc-client-ts が
  // Date.now で数える)はサインインの時刻から進まず切れない。react-query は staleTime 0 で、取得した時刻と今が
  // 同じでも古いとみなすので、画面を開くたびの取り直しは変わらない
  await page.clock.setFixedTime(new Date());

  // 担当のいないタスクと、担当にするタスクを一覧で作り、担当にするほうを開く
  await openSeededProject(page);
  await createTask(page, unassigned);
  await createTask(page, assigned);
  await assignedLink.click();
  await expect(page.getByRole("heading", { name: assigned, level: 1 })).toBeVisible();

  // 担当に Alice(ログイン中の本人)を入れる
  await properties(page).getByRole("button", { name: "担当者: 未割り当て" }).click();
  await page.getByRole("dialog", { name: "担当者" }).getByRole("option", { name: alice.name, exact: true }).click();
  await page.keyboard.press("Escape");
  await expect(properties(page).getByRole("button", { name: `担当者: ${alice.name}` })).toBeVisible();

  // 期限を今日にする。Enter で確定すると、保存の後に取り直したタスクの値で入力欄が埋まる
  const today = await browserToday(page);
  const dueField = properties(page).getByLabel("期限");
  await dueField.fill(today);
  await dueField.press("Enter");
  await expect(dueField).toHaveValue(today);

  // 「今日」の節に出る。担当のいないタスクは、担当のタスクが出た(読み込みを終えた)後で無いことを見る
  await openMyTasks(page);
  await expect(bucket(page, "今日").getByRole("link", { name: assigned, exact: true })).toBeVisible();
  await expect(main.getByRole("link", { name: unassigned, exact: true })).toHaveCount(0);

  // 期限を消すと「期限なし」の節へ移る
  await assignedLink.click();
  await expect(page.getByRole("heading", { name: assigned, level: 1 })).toBeVisible();
  await expect(dueField).toHaveValue(today);
  await dueField.fill("");
  await dueField.press("Enter");
  // 確定すると入力欄は元の値に戻るので、空になれば保存の後に取り直した値
  await expect(dueField).toHaveValue("");
  await openMyTasks(page);
  await expect(bucket(page, "期限なし").getByRole("link", { name: assigned, exact: true })).toBeVisible();
  await expect(bucket(page, "今日").getByRole("link", { name: assigned, exact: true })).toHaveCount(0);

  // Done(完了の分類)にするとマイタスクから消える
  await assignedLink.click();
  await expect(page.getByRole("heading", { name: assigned, level: 1 })).toBeVisible();
  // 変える前: 新しいタスクはサーバの既定の ToDo
  await expect(properties(page).getByRole("button", { name: "ステータス: ToDo" })).toBeVisible();
  await properties(page).getByRole("button", { name: /^ステータス: / }).click();
  await page.getByRole("menuitemcheckbox", { name: "Done", exact: true }).click();
  await expect(properties(page).getByRole("button", { name: "ステータス: Done" })).toBeVisible();
  // 開き直すと前の一覧(T を含む)がキャッシュからすぐ出て、my-tasks を取り直すと T が消える。
  // toHaveCount(0) は取り直しで消えるまで待つので、取り直しの前に通ることはない
  await openMyTasks(page);
  await expect(main.getByRole("link", { name: assigned, exact: true })).toHaveCount(0);
});
