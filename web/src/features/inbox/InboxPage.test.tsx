import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice } from "../../app/notice";
import { fakeApi, pendingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { inboxRoutes } from "../../testing/inboxRoutes";
import { mockMatchMedia } from "../../testing/matchMedia";
import {
  sampleMembers,
  sampleProjectRules,
  sampleServiceAccounts,
  sampleTasks,
  sampleWorkspace,
  sampleWorkspaceRules,
} from "../../testing/samples";
import { InboxPage } from "./InboxPage";
import { notificationText, type Notification } from "./useNotifications";

const ws = sampleWorkspace.id;
const [task1, task2, , task4] = sampleTasks;
const ichiro = sampleMembers[1].principal;

// ローカル時刻で作る(どのタイムゾーンで流しても今日・昨日の区切りが同じになる)
const local = (m: number, d: number, h: number) => new Date(2026, m - 1, d, h);
const now = local(12, 12, 12);

function notification(id: string, over: Partial<Notification>): Notification {
  return {
    id,
    kind: "mentioned",
    taskId: task2.id,
    taskKey: task2.key,
    taskTitle: task2.title,
    actor: { kind: "user", principal: ichiro },
    read: false,
    createdAt: now.toISOString(),
    ...over,
  };
}

// 今日の未読(WEB-2)・昨日の未読(WEB-4)・それ以前の既読(WEB-1)・スヌーズ中(WEB-2)
const today = notification("n1", { createdAt: local(12, 12, 10).toISOString() });
const yesterday = notification("n2", {
  kind: "assigned",
  taskId: task4.id,
  taskKey: task4.key,
  taskTitle: task4.title,
  createdAt: local(12, 11, 17).toISOString(),
});
const older = notification("n3", {
  kind: "commented",
  taskId: task1.id,
  taskKey: task1.key,
  taskTitle: task1.title,
  read: true,
  createdAt: local(12, 8, 9).toISOString(),
});
const snoozed = notification("n4", {
  kind: "status_changed",
  snoozedUntil: local(12, 13, 9).toISOString(),
  createdAt: local(12, 12, 8).toISOString(),
});
const notifications = [today, yesterday, older, snoozed];

type Init = { params: { path: Record<string, string>; query?: Record<string, unknown> }; body?: unknown };

// 偽の API の受け口を vi.fn で包み、呼ばれた内容を確かめられるようにする
function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const original = routes[method]?.[path] as FakeRoute;
  const fn = vi.fn(original);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

const listPath = "/api/workspaces/{workspaceId}/notifications";
const patchPath = "/api/workspaces/{workspaceId}/notifications/{notificationId}";

function setup(server = inboxRoutes({ notifications })) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const onNavigate = vi.fn();
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(server.routes)} auth={auth}>
        <InboxPage workspaceId={ws} onNavigate={onNavigate} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { server, client, onNavigate };
}

const user = () => userEvent.setup();

// 行(li)。タスクのキーで探す
async function row(key: string) {
  const link = await screen.findByRole("link", { name: new RegExp(key) });
  return within(link.closest("li") as HTMLElement);
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(now);
});
afterEach(() => {
  cleanup();
  clearNotice();
  vi.useRealTimers();
  vi.restoreAllMocks();
  mockMatchMedia(false);
});

describe("notificationText", () => {
  it.each([
    ["mentioned", "あなたをメンションしました"],
    ["team_mentioned", "あなたのチームをメンションしました"],
    ["assigned", "あなたを担当者にしました"],
    ["status_changed", "ステータスを変えました"],
    ["commented", "コメントしました"],
    ["agent_question", "あなたの確認を待っています"],
  ] as const)("%s は「%s」", (kind, text) => {
    expect(notificationText(notification("x", { kind }))).toBe(text);
  });
});

describe("InboxPage の一覧", () => {
  it("絞り込みは すべて / 未読 / 確認待ち / スヌーズ中 の順", async () => {
    setup();
    const filter = await screen.findByRole("radiogroup", { name: "絞り込み" });
    expect(
      within(filter)
        .getAllByRole("radio")
        .map((r) => r.textContent),
    ).toEqual(["すべて", "未読", "確認待ち", "スヌーズ中"]);
  });

  it("確認待ちは view=waiting で取り、質問の通知だけを「あなたの確認を待っています」と出す。既読にしても消えない", async () => {
    const question = notification("n5", {
      kind: "agent_question",
      actor: { kind: "agent", principal: { kind: "agent", id: "a1" } },
    });
    const server = inboxRoutes({ notifications: [...notifications, question] });
    const list = spy(server.routes, "GET", listPath);
    setup(server);
    await screen.findByRole("list", { name: "今日" });

    await user().click(screen.getByRole("radio", { name: "確認待ち" }));
    expect(await screen.findByText(/あなたの確認を待っています/)).toBeTruthy();
    expect((list.mock.lastCall?.[0] as Init).params.query).toMatchObject({ view: "waiting" });
    expect(screen.queryByRole("link", { name: new RegExp(task4.key) })).toBeNull();

    await user().click((await row(task2.key)).getByRole("button", { name: "既読にする" }));
    expect(await (await row(task2.key)).findByRole("button", { name: "未読に戻す" })).toBeTruthy();
    expect(screen.getByText(/あなたの確認を待っています/)).toBeTruthy();
  });

  it("確認待ちが空なら「確認を待っているものはありません」と出す", async () => {
    setup();
    await screen.findByRole("list", { name: "今日" });
    await user().click(screen.getByRole("radio", { name: "確認待ち" }));
    expect(await screen.findByText("確認を待っているものはありません")).toBeTruthy();
  });

  it("今日・昨日・それ以前で区切り、行為者と種類の文・キー・タイトルを出す。スヌーズ中は出さない", async () => {
    setup();
    const todayList = within(await screen.findByRole("list", { name: "今日" }));
    expect(todayList.getByRole("link").textContent).toContain(`鈴木 一郎 があなたをメンションしました`);
    expect(todayList.getByRole("link").textContent).toContain(task2.key);
    expect(todayList.getByText("10:00")).toBeTruthy();
    const yesterdayList = within(screen.getByRole("list", { name: "昨日" }));
    expect(yesterdayList.getByRole("link").textContent).toContain("鈴木 一郎 があなたを担当者にしました");
    expect(yesterdayList.getByRole("link").textContent).toContain(task4.key);
    const olderList = within(screen.getByRole("list", { name: "それ以前" }));
    expect(olderList.getByRole("link").textContent).toContain(task1.key);
    expect(olderList.getByText("12/8")).toBeTruthy();
    // 未読の印は未読の 2 つだけ。スヌーズ中の通知(ステータスの変更)は出さない
    expect(screen.getAllByRole("img", { name: "未読" })).toHaveLength(2);
    expect(screen.queryByText(/ステータスを変えました/)).toBeNull();
  });

  it("未読は未読だけ、スヌーズ中はスヌーズ中だけを取り直して出す", async () => {
    const server = inboxRoutes({ notifications });
    const list = spy(server.routes, "GET", listPath);
    setup(server);
    await screen.findByRole("list", { name: "今日" });

    await user().click(screen.getByRole("radio", { name: "未読" }));
    await waitFor(() => expect(screen.queryByRole("link", { name: new RegExp(task1.key) })).toBeNull());
    expect(screen.getByRole("link", { name: new RegExp(task4.key) })).toBeTruthy();
    expect((list.mock.lastCall?.[0] as Init).params.query).toMatchObject({ view: "inbox", unreadOnly: true });

    await user().click(screen.getByRole("radio", { name: "スヌーズ中" }));
    expect(await screen.findByText(/ステータスを変えました/)).toBeTruthy();
    expect(screen.queryByRole("link", { name: new RegExp(task4.key) })).toBeNull();
    expect((list.mock.lastCall?.[0] as Init).params.query).toMatchObject({ view: "snoozed" });
  });

  it("行為者が削除したサービスアカウントでも名前を出す", async () => {
    const [, removed] = sampleServiceAccounts;
    const actor = { kind: "user" as const, principal: { kind: "user" as const, id: removed.id } };
    setup(inboxRoutes({ notifications: [{ ...today, actor }], serviceAccounts: sampleServiceAccounts }));
    const list = within(await screen.findByRole("list", { name: "今日" }));
    await waitFor(() => expect(list.getByRole("link").textContent).toContain(`${removed.name} が`));
  });

  it("行為者がワークスペースのルールなら、ルールの名前を出す", async () => {
    const [rule] = sampleWorkspaceRules;
    setup(inboxRoutes({ notifications: [{ ...today, actor: { kind: "rule", ruleId: rule.id } }] }));
    const list = within(await screen.findByRole("list", { name: "今日" }));
    await waitFor(() =>
      expect(list.getByRole("link").textContent).toContain(`ルール「${rule.name}」 があなたをメンションしました`),
    );
  });

  it("ワークスペースの層に無いルールは ID で引き、プロジェクトのルールは名前、消えたルール(404)は「削除されたルール」と出す", async () => {
    const [rule] = sampleProjectRules;
    const server = inboxRoutes({
      notifications: [
        { ...today, actor: { kind: "rule", ruleId: rule.id } },
        { ...yesterday, actor: { kind: "rule", ruleId: "00000000-0000-4000-8000-0000000011ff" } },
      ],
    });
    const byId = spy(server.routes, "GET", "/api/workspaces/{workspaceId}/rules/{ruleId}");
    setup(server);
    const todayList = within(await screen.findByRole("list", { name: "今日" }));
    await waitFor(() =>
      expect(todayList.getByRole("link").textContent).toContain(`ルール「${rule.name}」 があなたをメンションしました`),
    );
    const yesterdayList = within(screen.getByRole("list", { name: "昨日" }));
    await waitFor(() => expect(yesterdayList.getByRole("link").textContent).toContain("削除されたルール が"));
    // 一覧にあるルールは ID で引かない
    expect(byId).toHaveBeenCalledTimes(2);
  });

  it("ID で引いている間は「削除されたルール」と出さず、「ルール」とだけ出す", async () => {
    const [rule] = sampleProjectRules;
    const server = inboxRoutes({ notifications: [{ ...today, actor: { kind: "rule", ruleId: rule.id } }] });
    server.routes.GET = { ...server.routes.GET, "/api/workspaces/{workspaceId}/rules/{ruleId}": pendingRoute };
    setup(server);
    const todayList = within(await screen.findByRole("list", { name: "今日" }));
    expect(todayList.getByRole("link").textContent).toContain("ルール があなたをメンションしました");
    expect(screen.queryByText(/削除されたルール/)).toBeNull();
  });

  it("通知が 0 件なら空の状態を出す", async () => {
    setup(inboxRoutes({ notifications: [] }));
    expect(await screen.findByText("通知はありません")).toBeTruthy();
  });

  it("取得に失敗したら再試行を出し、押すと取り直す", async () => {
    const server = inboxRoutes({ notifications });
    const original = server.routes.GET?.[listPath] as FakeRoute;
    const list = vi.fn().mockRejectedValueOnce(new Error("network")).mockImplementation(original);
    server.routes.GET = { ...server.routes.GET, [listPath]: list };
    setup(server);
    expect(await screen.findByText("通知を読み込めませんでした")).toBeTruthy();
    await user().click(screen.getByRole("button", { name: "再試行" }));
    expect(await screen.findByRole("list", { name: "今日" })).toBeTruthy();
  });

  // 50 件(1 回分)+ 1 件。新しい順に n00 … n50
  const many = () =>
    Array.from({ length: 51 }, (_, i) =>
      notification(`n${String(i).padStart(2, "0")}`, {
        taskKey: `WEB-${100 + i}`,
        read: true,
        createdAt: new Date(local(12, 1, 12).getTime() - i * 60_000).toISOString(),
      }),
    );

  // jsdom は大きさを持たない(どれも 0)ので、一覧の高さとスクロールの位置を差し替える
  function mockListSize(size: { scrollHeight: number; clientHeight: number; scrollTop: number }) {
    for (const [name, value] of Object.entries(size)) {
      vi.spyOn(HTMLElement.prototype, name as keyof typeof size, "get").mockImplementation(() => value);
    }
  }

  it("下までスクロールすると最後の通知の ID を before に渡して続きを取る", async () => {
    // 一覧が画面より長い(最初は上にいる)
    mockListSize({ scrollHeight: 3000, clientHeight: 600, scrollTop: 0 });
    const server = inboxRoutes({ notifications: many() });
    const list = spy(server.routes, "GET", listPath);
    setup(server);
    expect(await screen.findByRole("link", { name: /WEB-149/ })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /WEB-150/ })).toBeNull();
    expect(list).toHaveBeenCalledTimes(1);

    mockListSize({ scrollHeight: 3000, clientHeight: 600, scrollTop: 2400 });
    fireEvent.scroll(screen.getByRole("region", { name: "通知の一覧" }));
    expect(await screen.findByRole("link", { name: /WEB-150/ })).toBeTruthy();
    expect((list.mock.lastCall?.[0] as Init).params.query).toMatchObject({ before: "n49", limit: 50 });
  });

  it("最初の 50 件が画面の高さを埋めないときは、スクロールしなくても続きを取る", async () => {
    // 一覧が画面より短い(スクロールできないので scroll は起きない)
    mockListSize({ scrollHeight: 500, clientHeight: 600, scrollTop: 0 });
    const server = inboxRoutes({ notifications: many() });
    const list = spy(server.routes, "GET", listPath);
    setup(server);
    expect(await screen.findByRole("link", { name: /WEB-150/ })).toBeTruthy();
    expect((list.mock.lastCall?.[0] as Init).params.query).toMatchObject({ before: "n49", limit: 50 });
    // 続きが無くなったら止まる
    expect(list).toHaveBeenCalledTimes(2);
  });

  it("notification.changed(Task 5 の対応は [notifications, ws] を無効化する)で取り直し、新しい通知が出る", async () => {
    const { server, client } = setup();
    await screen.findByRole("list", { name: "今日" });
    server.state.notifications.push(
      notification("n5", { kind: "commented", taskKey: "WEB-99", createdAt: local(12, 12, 11).toISOString() }),
    );
    await act(() => client.invalidateQueries({ queryKey: ["notifications", ws] }));
    expect(await screen.findByRole("link", { name: /WEB-99/ })).toBeTruthy();
  });
});

describe("InboxPage の操作", () => {
  it("行を選ぶと右にタスクが出て、未読なら PATCH { read: true } で既読にする", async () => {
    const server = inboxRoutes({ notifications });
    const patch = spy(server.routes, "PATCH", patchPath);
    setup(server);
    await user().click(await screen.findByRole("link", { name: new RegExp(task2.key) }));

    const preview = within(screen.getByRole("region", { name: "選んだ通知のタスク" }));
    expect(await preview.findByRole("heading", { level: 2, name: task2.title })).toBeTruthy();
    expect(screen.getByRole("link", { name: new RegExp(task2.key) }).getAttribute("aria-current")).toBe("true");
    expect(patch).toHaveBeenCalledWith(
      expect.objectContaining({
        params: { path: { workspaceId: ws, notificationId: today.id } },
        body: { read: true },
      }),
    );
    await waitFor(() => expect(screen.getAllByRole("img", { name: "未読" })).toHaveLength(1));
  });

  it("既読の行を選んでも PATCH しない", async () => {
    const server = inboxRoutes({ notifications });
    const patch = spy(server.routes, "PATCH", patchPath);
    setup(server);
    await user().click(await screen.findByRole("link", { name: new RegExp(task1.key) }));
    const preview = within(screen.getByRole("region", { name: "選んだ通知のタスク" }));
    expect(await preview.findByRole("heading", { level: 2, name: task1.title })).toBeTruthy();
    expect(patch).not.toHaveBeenCalled();
  });

  it("「まとめて既読」で read-all を送り、未読の印が消える", async () => {
    const server = inboxRoutes({ notifications });
    const readAll = spy(server.routes, "POST", "/api/workspaces/{workspaceId}/notifications/read-all");
    setup(server);
    await screen.findByRole("list", { name: "今日" });
    await user().click(screen.getByRole("button", { name: "まとめて既読" }));
    expect(readAll).toHaveBeenCalledWith({ params: { path: { workspaceId: ws } } });
    await waitFor(() => expect(screen.queryAllByRole("img", { name: "未読" })).toHaveLength(0));
  });

  it("既読の行の「未読に戻す」で PATCH { read: false }、未読の行の「既読にする」で PATCH { read: true }", async () => {
    const server = inboxRoutes({ notifications });
    const patch = spy(server.routes, "PATCH", patchPath);
    setup(server);
    await user().click((await row(task1.key)).getByRole("button", { name: "未読に戻す" }));
    expect(patch).toHaveBeenLastCalledWith(
      expect.objectContaining({
        params: { path: { workspaceId: ws, notificationId: older.id } },
        body: { read: false },
      }),
    );
    await waitFor(() => expect(screen.getAllByRole("img", { name: "未読" })).toHaveLength(3));

    await user().click((await row(task4.key)).getByRole("button", { name: "既読にする" }));
    expect(patch).toHaveBeenLastCalledWith(
      expect.objectContaining({
        params: { path: { workspaceId: ws, notificationId: yesterday.id } },
        body: { read: true },
      }),
    );
    await waitFor(() => expect(screen.getAllByRole("img", { name: "未読" })).toHaveLength(2));
  });

  it("スヌーズの「明日 9:00」で PATCH { snoozedUntil } を送り、一覧から消える", async () => {
    const server = inboxRoutes({ notifications });
    const patch = spy(server.routes, "PATCH", patchPath);
    setup(server);
    await user().click((await row(task4.key)).getByRole("button", { name: "スヌーズ" }));
    await user().click(await screen.findByRole("menuitem", { name: "明日 9:00" }));
    expect(patch).toHaveBeenCalledWith(
      expect.objectContaining({
        params: { path: { workspaceId: ws, notificationId: yesterday.id } },
        body: { snoozedUntil: local(12, 13, 9).toISOString() },
      }),
    );
    await waitFor(() => expect(screen.queryByRole("link", { name: new RegExp(task4.key) })).toBeNull());
  });

  it("スマホの幅では右にタスクを出さず、行を選ぶとタスクの詳細へ移り既読にする", async () => {
    mockMatchMedia(true);
    const server = inboxRoutes({ notifications });
    const patch = spy(server.routes, "PATCH", patchPath);
    const { onNavigate } = setup(server);
    await user().click(await screen.findByRole("link", { name: new RegExp(task2.key) }));
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/${task2.key}`);
    expect(screen.queryByRole("region", { name: "選んだ通知のタスク" })).toBeNull();
    expect(patch).toHaveBeenCalledWith(expect.objectContaining({ body: { read: true } }));
  });
});
