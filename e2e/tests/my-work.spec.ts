import { expect, type Page, test } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { login } from "../support/login";
import { createTask, openSeededProject } from "../support/seeded";
import { unique } from "../support/unique";
import { alice, bob } from "../support/users";

// マイタスク(自分か自分のチームが担当の、完了・キャンセル以外のタスクを期限でまとめた一覧)と検索を確かめる。
// テストデータのプロジェクトに一意のタイトルのタスクを作ってから操作し、テストデータのタスクは書き換えない。
// マイタスクにはほかのテストで Alice が担当になったタスクも溜まるので、行は一意のタイトルのリンクで取る。
// 検索は一意の語で探すので、ほかのテストのタスク・コメントは当たらない。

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

// 検索のダイアログ(開いた後に使う)。結果は listbox の中に「タスク N 件」「コメント N 件」の group で出る
const searchDialog = (page: Page) => page.getByRole("dialog", { name: "検索" });
const searchBox = (page: Page) => searchDialog(page).getByRole("combobox", { name: "タスクとコメントを検索" });
const resultGroup = (page: Page, name: string) =>
  searchDialog(page).getByRole("listbox", { name: "検索結果" }).getByRole("group", { name, exact: true });

test("タスクのタイトルとコメントから探せて、選ぶとそのタスクが開く", async ({ page }) => {
  // タイトルで探す語と、コメントで探す語。互いのタスクのタイトル・コメントに含めない
  const titleWord = unique("タイトルで探す語");
  const commentWord = unique("コメントで探す語");
  const titled = `${titleWord} のタスク`;
  const commented = unique("コメントを付けたタスク");

  // タイトルに語を持つタスクと、コメントを付けるタスクを作る
  await openSeededProject(page);
  const projectUrl = page.url();
  await createTask(page, titled);
  await createTask(page, commented);
  await page.getByRole("main").getByRole("link", { name: commented, exact: true }).click();
  await expect(page.getByRole("heading", { name: commented, level: 1 })).toBeVisible();
  const commentedPath = new URL(page.url()).pathname;
  const commentedKey = commentedPath.split("/").pop() ?? "";

  await page.getByRole("textbox", { name: "コメント" }).fill(`${commentWord} を書いたコメント`);
  await page.getByRole("button", { name: "送信" }).click();
  await expect(page.getByRole("article", { name: `${alice.name} のコメント` })).toContainText(commentWord);

  // 一覧へ戻ってから「/」で開く(入力欄の中では効かない)。Enter で一覧からタスクへ移ることも見る
  await page.goto(projectUrl);
  await expect(page.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
  await page.keyboard.press("/");
  await expect(searchBox(page)).toBeFocused();

  // タイトルの語 → タスクの group に出て、一致した部分が mark になる
  await searchBox(page).fill(titleWord);
  const titledRow = resultGroup(page, "タスク 1 件").getByRole("option").filter({ hasText: titled });
  await expect(titledRow).toBeVisible();
  await expect(titledRow.locator("mark")).toHaveText(titleWord);

  // コメントの語 → コメントの group に出る。行は抜粋(一致が mark)と「キー タイトル」
  await searchBox(page).fill(commentWord);
  const commentRow = resultGroup(page, "コメント 1 件").getByRole("option").filter({ hasText: commented });
  await expect(commentRow).toBeVisible();
  await expect(commentRow.locator("mark")).toHaveText(commentWord);
  await expect(commentRow).toContainText(`${commentedKey} ${commented}`);
  // 結果はこの 1 行だけなので、先頭として選ばれている
  await expect(commentRow).toHaveAttribute("aria-selected", "true");

  // Enter でそのタスクが開き、ダイアログが閉じる
  await searchBox(page).press("Enter");
  await expect(page).toHaveURL((url) => url.pathname === commentedPath);
  await expect(page.getByRole("heading", { name: commented, level: 1 })).toBeVisible();
  await expect(searchDialog(page)).toBeHidden();
});

test("非公開のプロジェクトのタスクは、参加していない人の検索に出ない", async ({ browser }) => {
  const aliceContext = await browser.newContext();
  const bobContext = await browser.newContext();
  try {
    const a = await aliceContext.newPage();
    const b = await bobContext.newPage();
    // 両方のタスクのタイトルに入れる語。片方のタイトルがもう片方の部分にならないよう、語の後ろで分ける
    const word = unique("非公開を確かめる語");
    const publicTitle = `${word} 公開プロジェクトのタスク`;
    const privateTitle = `${word} 非公開プロジェクトのタスク`;

    // alice がテストデータのプロジェクト(公開)にタスクを作る
    await openSeededProject(a);
    const seededProjectUrl = a.url();
    await createTask(a, publicTitle);

    // alice がテストデータのワークスペースに非公開のプロジェクトを作り(作った人だけが参加者)、タスクを作る。
    // 名前はテストデータのプロジェクトの名前を含めない(ほかのテストがメニューのリンクを部分一致で取る)。
    // キーはワークスペースの中で一意にする(英大文字で始まる英大文字・数字 10 文字まで)
    const privateProject = unique("参加者だけのプロジェクト");
    await a.getByRole("navigation", { name: "メインメニュー" }).getByRole("button", { name: "プロジェクトを作る" }).click();
    const dialog = a.getByRole("dialog", { name: "プロジェクトを作る" });
    await dialog.getByLabel("キー").fill(`S${Date.now().toString(36).toUpperCase()}`);
    await dialog.getByLabel("名前").fill(privateProject);
    await dialog.getByRole("radio", { name: "非公開" }).click();
    await expect(dialog.getByText("参加者(人・チーム)だけが見られます")).toBeVisible();
    await dialog.getByRole("button", { name: "作る" }).click();
    await expect(a.getByRole("heading", { name: privateProject, level: 1 })).toBeVisible();
    await createTask(a, privateTitle);

    // alice(参加者)の検索には両方が出る
    await a.getByRole("navigation", { name: "メインメニュー" }).getByRole("button", { name: "検索" }).click();
    await searchBox(a).fill(word);
    const aliceTasks = resultGroup(a, "タスク 2 件");
    await expect(aliceTasks.getByRole("option").filter({ hasText: publicTitle })).toBeVisible();
    await expect(aliceTasks.getByRole("option").filter({ hasText: privateTitle })).toBeVisible();

    // bob(ワークスペースのメンバーで、非公開のプロジェクトの参加者ではない)は、テストデータのワークスペースで探す
    await login(b, bob);
    await b.goto(seededProjectUrl);
    await expect(b.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
    await b.getByRole("navigation", { name: "メインメニュー" }).getByRole("button", { name: "検索" }).click();
    await searchBox(b).fill(word);
    // 同じ検索で公開側のタスクが出た(結果を受け取った)のを確かめてから、非公開側が無いことを見る
    const bobTasks = resultGroup(b, "タスク 1 件");
    await expect(bobTasks.getByRole("option").filter({ hasText: publicTitle })).toBeVisible();
    await expect(searchDialog(b).getByRole("option").filter({ hasText: privateTitle })).toHaveCount(0);
  } finally {
    await aliceContext.close();
    await bobContext.close();
  }
});
