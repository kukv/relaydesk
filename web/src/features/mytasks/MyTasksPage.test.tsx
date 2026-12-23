import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import { mockMatchMedia } from "../../testing/matchMedia";
import { myTasksRoutes, sampleMyTasks } from "../../testing/myTasksRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { PROJECT_MARK_GAP_PX, PROJECT_MARK_PX } from "../../ui/ProjectMark";
import { keyColumnWidth } from "../../ui/Table";
import { MyTasksPage } from "./MyTasksPage";

const ws = sampleWorkspace.id;
// 2026-12-12 は土曜(今週は翌日の日曜だけ)。ローカル時刻の正午で作る
const now = new Date(2026, 11, 12, 12);
const tasks = sampleMyTasks("2026-12-12");
const myTasksPath = "/api/workspaces/{workspaceId}/my-tasks";

function setup(routes: FakeRoutes = myTasksRoutes({ tasks })) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const onOpenTask = vi.fn();
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <MyTasksPage workspaceId={ws} onOpenTask={onOpenTask} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { client, onOpenTask, user: userEvent.setup() };
}

const rowOf = (key: string) => screen.getByText(key).closest("tr") as HTMLElement;

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(now);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  mockMatchMedia(false);
});

describe("MyTasksPage", () => {
  it("ID は折り返さず切らず、列の幅は表示中の最長のキーと印に合わせる", async () => {
    const long = "ABCDEFGHIJ-12345";
    setup(myTasksRoutes({ tasks: tasks.map((t, i) => (i === 1 ? { ...t, key: long } : t)) }));
    await screen.findAllByRole("table");
    const cell = screen.getByText(long).closest("td") as HTMLElement;
    expect(cell.className).toContain("whitespace-nowrap");
    expect(cell.className).not.toContain("truncate");
    for (const th of screen.getAllByRole("columnheader", { name: "ID" })) {
      expect(th.style.width).toBe(`${keyColumnWidth([long], PROJECT_MARK_PX + PROJECT_MARK_GAP_PX)}px`);
    }
    // 表の最小の幅は ID の列の幅に追従し、長いキーでもタイトルの列が潰れない(ステータス 128 + 担当者 128 + 期限 96 + タイトル 100)
    for (const table of screen.getAllByRole("table")) {
      expect(table.style.minWidth).toBe(`${keyColumnWidth([long], PROJECT_MARK_PX + PROJECT_MARK_GAP_PX) + 452}px`);
    }
  });

  it("切り替えの無い 1 つの一覧で、期限の 5 つのまとまりを順に出す(完了・キャンセルは出さない)", async () => {
    setup();
    await screen.findAllByRole("table");
    expect(screen.getByRole("heading", { level: 1, name: "マイタスク" })).toBeTruthy();
    expect(screen.queryByRole("tablist")).toBeNull();
    expect(screen.queryByRole("radiogroup")).toBeNull();
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual([
      "期限切れ1",
      "今日1",
      "今週1",
      "それ以降1",
      "期限なし1",
    ]);
    expect(within(rowOf("WEB-2")).getByText("12/11").className).toContain("text-danger-ink");
    expect(rowOf("WEB-4").closest("section")?.querySelector("h2")?.textContent).toBe("今日1");
    expect(rowOf("OPS-1").closest("section")?.querySelector("h2")?.textContent).toBe("今週1");
    // 完了した期限切れのタスク(WEB-1)は出さない
    expect(screen.queryByText("WEB-1")).toBeNull();
  });

  it("列は ID(プロジェクトの印)・タイトル・プロジェクト・ステータス・担当者・期限", async () => {
    setup();
    const tables = await screen.findAllByRole("table");
    const headers = within(tables[0]).getAllByRole("columnheader").map((th) => th.textContent);
    expect(headers).toEqual(["ID", "タイトル", "プロジェクト", "ステータス", "担当者", "期限"]);
    const cells = within(rowOf("OPS-1")).getAllByRole("cell");
    expect(cells.map((td) => td.textContent)).toEqual([
      "OPS-1",
      "バックアップの保存先を決める",
      "サーバー基盤",
      "ToDo",
      "佐佐藤 花子",
      "12/13",
    ]);
    // Project に色が無いので、ID の前の印は中立の色
    expect(cells[0].querySelector("[data-project-mark]")?.className).toContain("bg-ink-sub");
  });

  it("自分の担当とチーム経由の担当が並び、チーム経由の行は担当者の欄にチームのアバター(角丸)と名前", async () => {
    setup();
    await screen.findAllByRole("table");
    const mine = within(rowOf("WEB-2")).getAllByRole("cell")[4];
    expect(mine.textContent).toBe("佐佐藤 花子");
    expect(mine.querySelector("[title='佐藤 花子']")?.className).toContain("rounded-full");
    const team = within(rowOf("WEB-4")).getAllByRole("cell")[4];
    expect(team.textContent).toBe("フフロントエンド");
    expect(team.querySelector("[title='フロントエンド']")?.className).toContain("rounded-control");
  });

  it("J・K で行を選び、Enter で詳細を開く。タイトルは詳細へのリンク", async () => {
    const { user, onOpenTask } = setup();
    await screen.findAllByRole("table");
    await user.keyboard("jj");
    expect(rowOf("WEB-4").getAttribute("aria-current")).toBe("true");
    await user.keyboard("jk");
    expect(rowOf("WEB-4").getAttribute("aria-current")).toBe("true");
    await user.keyboard("{Enter}");
    expect(onOpenTask).toHaveBeenCalledWith("WEB-4");
    expect(screen.getByRole("link", { name: "バックアップの保存先を決める" }).getAttribute("href")).toBe(
      `/w/${ws}/tasks/OPS-1`,
    );
  });

  it("一覧が複数のページに分かれていても、続きを最後まで読んですべて出す", async () => {
    const routes = myTasksRoutes({ tasks });
    const [first, ...rest] = tasks;
    const list = vi.fn((init: unknown) => {
      const { cursor } = (init as { params: { query: { cursor?: string } } }).params.query;
      return cursor === undefined
        ? { data: [first], response: new Response(null, { headers: { "X-Next-Cursor": "2" } }) }
        : { data: rest };
    });
    routes.GET = { ...routes.GET, [myTasksPath]: list };
    setup(routes);
    await screen.findAllByRole("table");
    for (const key of ["WEB-2", "WEB-4", "OPS-1"]) {
      expect(screen.getByText(key)).toBeTruthy();
    }
    expect(list).toHaveBeenCalledTimes(2);
    // どのページの読み取りも、打ち切れるように signal を渡す。
    for (const [init] of list.mock.calls) {
      expect((init as { signal?: AbortSignal }).signal).toBeInstanceOf(AbortSignal);
    }
  });

  it("担当のタスクが無ければ空の状態を出す", async () => {
    setup(myTasksRoutes({ tasks: [] }));
    expect(await screen.findByText("担当のタスクはありません")).toBeTruthy();
  });

  it("取得に失敗したら、することの分かる文と再試行を出し、再試行で取り直す", async () => {
    const routes = myTasksRoutes({ tasks });
    const list = vi.fn().mockRejectedValueOnce(new Error("network")).mockReturnValue({ data: tasks });
    routes.GET = { ...routes.GET, [myTasksPath]: list };
    const { user } = setup(routes);
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("マイタスクを読み込めませんでした");
    await user.click(within(alert).getByRole("button", { name: "再試行" }));
    expect(await screen.findByText("WEB-2")).toBeTruthy();
    expect(list).toHaveBeenCalledTimes(2);
  });

  it("前の値がある取り直しに失敗しても、一覧を失敗の表示に替えない", async () => {
    const routes = myTasksRoutes({ tasks });
    const { client } = setup(routes);
    await screen.findAllByRole("table");
    routes.GET![myTasksPath] = () => Promise.reject(new Error("network"));
    await act(() => client.refetchQueries({ queryKey: ["my-tasks", ws] }));
    await waitFor(() => expect(client.getQueryState(["my-tasks", ws])?.status).toBe("error"));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText("WEB-2")).toBeTruthy();
  });

  it("スマホの幅では表の代わりに 44px 以上の行を出す", async () => {
    mockMatchMedia(true);
    setup();
    const link = await screen.findByRole("link", { name: /バックアップの保存先を決める/ });
    expect(link.getAttribute("href")).toBe(`/w/${ws}/tasks/OPS-1`);
    expect(link.className).toContain("min-h-11");
    expect(screen.queryByRole("table")).toBeNull();
  });
});
