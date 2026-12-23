import { expect, type Page, test } from "@playwright/test";
import { seed } from "../seed/seed-data";
import { subscribed, trackEventStreams } from "../support/events";
import { login } from "../support/login";
import { createAndOpenTask, createTask, openSeededProject } from "../support/seeded";
import { unique } from "../support/unique";
import { alice, bob } from "../support/users";

// マイタスク(自分か自分のチームが担当の、完了・キャンセル以外のタスクを期限でまとめた一覧)と検索、Inbox の通知を確かめる。
// テストデータのプロジェクトに一意のタイトルのタスクを作ってから操作し、テストデータのタスクは書き換えない。
// マイタスクにはほかのテストで Alice が担当になったタスクも溜まるので、行は一意のタイトルのリンクで取る。
// 検索は一意の語で探すので、ほかのテストのタスク・コメントは当たらない。
// Inbox は Bob の通知を見る。Bob の未読数はテストデータとほかのテストで増えているので、操作の前の数からの差で確かめ、
// テストデータの通知には触らない(まとめて既読は押さない)。

const properties = (page: Page) => page.getByRole("complementary", { name: "プロパティ" });
const mainMenu = (page: Page) => page.getByRole("navigation", { name: "メインメニュー" });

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
  await mainMenu(page).getByRole("link", { name: "マイタスク" }).click();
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
    await mainMenu(a).getByRole("button", { name: "プロジェクトを作る" }).click();
    const dialog = a.getByRole("dialog", { name: "プロジェクトを作る" });
    await dialog.getByLabel("キー").fill(`S${Date.now().toString(36).toUpperCase()}`);
    await dialog.getByLabel("名前").fill(privateProject);
    await dialog.getByRole("radio", { name: "非公開" }).click();
    await expect(dialog.getByText("参加者(人・チーム)だけが見られます")).toBeVisible();
    await dialog.getByRole("button", { name: "作る" }).click();
    await expect(a.getByRole("heading", { name: privateProject, level: 1 })).toBeVisible();
    await createTask(a, privateTitle);

    // alice(参加者)の検索には両方が出る
    await mainMenu(a).getByRole("button", { name: "検索" }).click();
    await searchBox(a).fill(word);
    const aliceTasks = resultGroup(a, "タスク 2 件");
    await expect(aliceTasks.getByRole("option").filter({ hasText: publicTitle })).toBeVisible();
    await expect(aliceTasks.getByRole("option").filter({ hasText: privateTitle })).toBeVisible();

    // bob(ワークスペースのメンバーで、非公開のプロジェクトの参加者ではない)は、テストデータのワークスペースで探す
    await login(b, bob);
    await b.goto(seededProjectUrl);
    await expect(b.getByRole("heading", { name: seed.project, level: 1 })).toBeVisible();
    await mainMenu(b).getByRole("button", { name: "検索" }).click();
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

// Inbox の画面(開いた後に使う)。未読数はタブのタイトル「(N) Inbox - relaydesk」(0 なら括弧なし)で見る
const notificationList = (page: Page) => page.getByRole("region", { name: "通知の一覧" });
const unreadTitle = (count: number) => (count > 0 ? `(${count}) Inbox - relaydesk` : "Inbox - relaydesk");
const expectUnread = (page: Page, count: number) => expect(page).toHaveTitle(unreadTitle(count));

test("メンションすると相手の Inbox に再読み込みなしで届き、既読・未読・スヌーズを切り替えられる", async ({ browser }) => {
  const aliceContext = await browser.newContext();
  const bobContext = await browser.newContext();
  try {
    const a = await aliceContext.newPage();
    const b = await bobContext.newPage();
    const bobStreams = trackEventStreams(b);

    // alice がテストデータのプロジェクトに一意のタスクを作って開く(URL は /w/<ワークスペース>/tasks/<キー>)。
    // 作っただけでは Bob に通知は届かない(Bob は担当でも購読者でもない)
    const title = unique("メンションするタスク");
    await createAndOpenTask(a, title);
    const workspaceId = new URL(a.url()).pathname.split("/")[2];

    // bob が同じワークスペースの Inbox を開き、開いたときの未読数 N を unread-count の応答から読む。
    // ログイン後の画面が取得中だった応答も届きうるので、遷移で本文が読めなくなった応答は捨てる。テストは 1 本ずつ流れ、
    // この間に Bob の未読数は変わらないので、どの画面の応答でも値は同じ。Inbox のタブのタイトルがその数を表したら N とする
    await login(b, bob);
    let latestUnread: number | undefined;
    b.on("response", async (res) => {
      if (new URL(res.url()).pathname !== `/api/workspaces/${workspaceId}/notifications/unread-count`) return;
      const body: { count?: unknown } | undefined = await res.json().catch(() => undefined);
      if (typeof body?.count === "number") latestUnread = body.count;
    });
    await b.goto(`/w/${workspaceId}/inbox`);
    await expect(b.getByRole("heading", { name: "Inbox", level: 1 })).toBeVisible();
    await expect
      .poll(async () => latestUnread !== undefined && (await b.title()) === unreadTitle(latestUnread))
      .toBe(true);
    const before = latestUnread!; // 上の poll が通った後は必ず数値
    await expect.poll(() => subscribed(b, bobStreams)).toBe(true);
    const bobOpened = bobStreams.opened;
    // 届くまでに bob の画面が再読み込み・遷移していないことを、main frame の遷移の回数で確かめる
    let bobNavigations = 0;
    b.on("framenavigated", (f) => f === b.mainFrame() && bobNavigations++);

    // alice がコメント欄で「@Bob」と打ち、候補から Bob を選んで送る
    const box = a.getByRole("textbox", { name: "コメント" });
    await box.pressSequentially(`@${bob.name}`);
    await a
      .getByRole("listbox", { name: "メンション候補" })
      .getByRole("option", { name: new RegExp(`^${bob.name}`) })
      .click();
    await box.press("End");
    await box.pressSequentially(" 確認してください");
    await a.getByRole("button", { name: "送信" }).click();
    await expect(a.getByRole("article", { name: `${alice.name} のコメント` })).toContainText("確認してください");

    // bob の画面に、再読み込みなしで通知の行が出て未読が 1 増える。メンションでは宛先ごとに理由 1 件にまとめるので
    // (notification.Plan)、Bob に届くのは mentioned の 1 件だけ
    const row = notificationList(b).getByRole("listitem").filter({ hasText: title });
    await expect(row).toContainText(`${alice.name} があなたをメンションしました`);
    await expectUnread(b, before + 1);
    await expect(notificationList(b).getByText(`未読 ${before + 1}`, { exact: true })).toBeVisible();
    await expect(
      mainMenu(b).getByRole("link", { name: /^Inbox/ }).getByText(String(before + 1), { exact: true }),
    ).toBeVisible();
    expect(bobNavigations).toBe(0);
    expect(subscribed(b, bobStreams)).toBe(true);
    expect(bobStreams.opened).toBe(bobOpened);

    // 行を開くと右にそのタスクが出て、既読になる(未読数が N に戻る)
    await expect(row.getByRole("button", { name: "既読にする" })).toBeVisible();
    await row.getByRole("link").click();
    await expect(b.getByRole("region", { name: "選んだ通知のタスク" }).getByRole("heading", { name: title })).toBeVisible();
    await expect(row.getByRole("button", { name: "未読に戻す" })).toBeVisible();
    await expectUnread(b, before);

    // 「未読に戻す」で未読数が N + 1 に戻る
    await row.getByRole("button", { name: "未読に戻す" }).click();
    await expect(row.getByRole("button", { name: "既読にする" })).toBeVisible();
    await expectUnread(b, before + 1);

    // 「1 時間後」にスヌーズすると、未読のままでも未読数に数えず(N)、「すべて」から行が消える。
    // 直前まで行は出ていたので、toHaveCount(0) は取り直しで消えるまで通らない
    await row.getByRole("button", { name: "スヌーズ" }).click();
    await b.getByRole("menuitem", { name: "1 時間後" }).click();
    await expectUnread(b, before);
    await expect(row).toHaveCount(0);

    // 絞り込み「スヌーズ中」でその行が出る
    await b.getByRole("radiogroup", { name: "絞り込み" }).getByRole("radio", { name: "スヌーズ中" }).click();
    await expect(row).toContainText(`${alice.name} があなたをメンションしました`);
    // スヌーズしても未読のまま(既読にはしていない)
    await expect(row.getByRole("button", { name: "既読にする" })).toBeVisible();
  } finally {
    await aliceContext.close();
    await bobContext.close();
  }
});
