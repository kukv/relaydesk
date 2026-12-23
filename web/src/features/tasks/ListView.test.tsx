import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice } from "../../app/notice";
import { TasksTab } from "../project/TasksTab";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import { mockMatchMedia } from "../../testing/matchMedia";
import {
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProject,
  sampleProperties,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { keyColumnWidth } from "../../ui/Table";
import { ListView } from "./ListView";
import { defaultViewState, type Task, type ViewContext, type ViewState } from "./view";

const ws = sampleWorkspace.id;
const [priority, estimate] = sampleProperties;
const review = sampleStatuses[4];
const duplicate = sampleStatuses[7];
const [, task2, task3] = sampleTasks;

const ctx: ViewContext = {
  statuses: sampleStatuses,
  members: sampleMembers,
  teams: sampleTeams,
  labels: sampleLabels,
  milestones: sampleMilestones,
  properties: [priority, estimate],
  // WEB-2(In Progress)の期限 12/20 を過ぎ、WEB-3(ToDo)の期限 12/24 はまだ
  today: "2026-12-21",
};

type Params = { params: { path: Record<string, string> }; body?: unknown };

function routes(opts: { tasks?: Task[]; myRole?: "owner" | "participant" | "viewer"; github?: boolean } = {}) {
  const patch = vi.fn((init: unknown) => ({ data: { ...task3, ...((init as Params).body as object) } }));
  const create = vi.fn((init: unknown) => ({
    data: { ...task2, id: "new", key: "WEB-9", ...((init as Params).body as object) },
  }));
  const github = vi.fn(() => ({ data: { enabled: opts.github ?? false, canManage: false, installations: [] } }));
  const r: FakeRoutes = {
    GET: {
      "/api/workspaces/{workspaceId}/projects": () => ({
        data: [{ ...sampleProject, myRole: opts.myRole ?? "owner" }],
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": () => ({ data: opts.tasks ?? sampleTasks }),
      "/api/workspaces/{workspaceId}/statuses": () => ({ data: sampleStatuses }),
      "/api/workspaces/{workspaceId}/members": () => ({ data: sampleMembers }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: sampleTeams }),
      "/api/workspaces/{workspaceId}/labels": () => ({ data: sampleLabels }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones": () => ({ data: sampleMilestones }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties": () => ({
        data: sampleProperties.map((property) => ({ property, selected: true })),
      }),
      "/api/workspaces/{workspaceId}/github": github,
    },
    PATCH: { "/api/workspaces/{workspaceId}/tasks/{taskId}": patch },
    POST: { "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": create },
  };
  return { routes: r, patch, create, github };
}

function withProviders(ui: ReactNode, r: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const wrap = (node: ReactNode) => (
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(r)} auth={auth}>
        {node}
      </AppContextProvider>
    </QueryClientProvider>
  );
  const { rerender } = render(wrap(ui));
  return { client, rerender: (node: ReactNode) => rerender(wrap(node)) };
}

function renderList(opts: { state?: Partial<ViewState>; canEdit?: boolean; tasks?: Task[] } = {}) {
  const api = routes();
  const onOpenTask = vi.fn();
  const list = (state?: Partial<ViewState>) => (
    <ListView
      workspaceId={ws}
      projectId={sampleProject.id}
      tasks={opts.tasks ?? sampleTasks}
      ctx={ctx}
      state={{ ...defaultViewState, ...state }}
      canEdit={opts.canEdit ?? true}
      onOpenTask={onOpenTask}
    />
  );
  const { rerender } = withProviders(list(opts.state), api.routes);
  // 表示の条件(state)だけを変えて描き直す
  const rerenderWith = (state: Partial<ViewState>) => rerender(list(state));
  return { ...api, onOpenTask, rerenderWith, user: userEvent.setup() };
}

function renderTab(opts: { tasks?: Task[]; myRole?: "owner" | "participant" | "viewer"; github?: boolean } = {}) {
  const api = routes(opts);
  const onOpenTask = vi.fn();
  const { client } = withProviders(
    <TasksTab
      workspaceId={ws}
      projectId={sampleProject.id}
      state={defaultViewState}
      onChangeState={() => {}}
      onOpenTask={onOpenTask}
    />,
    api.routes,
  );
  return { ...api, client, onOpenTask, user: userEvent.setup() };
}

const rowOf = (key: string) => screen.getByText(key).closest("tr") as HTMLElement;

afterEach(() => {
  cleanup();
  clearNotice();
  mockMatchMedia(false);
});

describe("ListView", () => {
  it("一覧が複数のページに分かれていても、続きを最後まで読んですべて出す", async () => {
    const api = routes();
    const list = vi.fn((init: unknown) => {
      const cursor = (init as { params: { query: { cursor?: string } } }).params.query.cursor;
      const start = Number(cursor ?? 0);
      const next = start + 2 < sampleTasks.length ? String(start + 2) : undefined;
      const headers: HeadersInit = next === undefined ? {} : { "X-Next-Cursor": next };
      return { data: sampleTasks.slice(start, start + 2), response: new Response(null, { headers }) };
    });
    api.routes.GET!["/api/workspaces/{workspaceId}/projects/{projectId}/tasks"] = list;
    withProviders(
      <TasksTab
        workspaceId={ws}
        projectId={sampleProject.id}
        state={defaultViewState}
        onChangeState={() => {}}
        onOpenTask={() => {}}
      />,
      api.routes,
    );
    // 2 件ずつのページの、後ろのページにあるタスクも出る。
    for (const key of ["WEB-2", "WEB-3", "WEB-4", "WEB-5"]) {
      expect(await screen.findByText(key)).toBeTruthy();
    }
    expect(list).toHaveBeenCalledTimes(Math.ceil(sampleTasks.length / 2));
    for (const [init] of list.mock.calls) {
      expect((init as { signal?: AbortSignal }).signal).toBeInstanceOf(AbortSignal);
    }
  });

  it("ID は折り返さず切らず、列の幅は表示中の最長のキーに合わせる(グループをまたいで揃える)", () => {
    const long = "ABCDEFGHIJ-12345";
    renderList({ tasks: sampleTasks.map((t, i) => (i === 1 ? { ...t, key: long } : t)) });
    const cell = screen.getByText(long);
    expect(cell.className).toContain("whitespace-nowrap");
    expect(cell.className).not.toContain("truncate");
    const widths = screen.getAllByRole("columnheader", { name: "ID" }).map((th) => th.style.width);
    expect(widths.length).toBeGreaterThan(1);
    for (const w of widths) expect(w).toBe(`${keyColumnWidth([long])}px`);
  });

  it("分類ごとの表に分かれ、見本と同じ列(選択・ID・タイトル・ステータス・担当者・選んだプロパティ・期限)を出す", () => {
    renderList();
    const tables = screen.getAllByRole("table");
    // 完了は最初は折りたたむので、ToDo・In Progress・In Review の 3 つ
    expect(tables).toHaveLength(3);
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual([
      "ToDo2",
      "In Progress1",
      "In Review1",
    ]);
    const headers = within(tables[0]).getAllByRole("columnheader").map((th) => th.textContent);
    // 編集できる PC の幅では、先頭に選択のチェックボックスの列が付く(名前は読み上げだけ)
    expect(headers).toEqual(["ToDo をすべて選ぶ", "ID", "タイトル", "ステータス", "担当者", "優先度", "見積もり", "期限"]);
    const row = within(rowOf("WEB-2")).getAllByRole("cell").map((td) => td.textContent);
    // タイトルの欄は 子タスクの数(WEB-3 が子)とラベル、担当者の欄はアバターの頭文字を含む
    expect(row).toEqual([
      "WEB-2 を選ぶ",
      "WEB-2",
      "タスクの一覧を作る子タスク 0/1UI",
      "In Progress",
      "鈴鈴木 一郎",
      "高",
      "5",
      "期限切れ 12/20",
    ]);
  });

  it("完了・キャンセルのグループは「完了・キャンセル(N)を表示」で開く", async () => {
    const { user } = renderList();
    expect(screen.queryByText("WEB-1")).toBeNull();
    await user.click(screen.getByRole("button", { name: "完了・キャンセル(1)を表示" }));
    expect(screen.getAllByRole("table")).toHaveLength(4);
    expect(screen.getByText("WEB-1")).toBeTruthy();
  });

  it("期限切れの日付だけを text-danger-ink で出す(完了したものは出さない)", async () => {
    const { user } = renderList();
    await user.click(screen.getByRole("button", { name: /完了・キャンセル/ }));
    expect(within(rowOf("WEB-2")).getByText("12/20").className).toContain("text-danger-ink");
    expect(within(rowOf("WEB-3")).getByText("12/24").className).not.toContain("text-danger-ink");
    expect(within(rowOf("WEB-1")).getByText("12/5").className).not.toContain("text-danger-ink");
  });

  it("J・K で行の選択が動き、Enter でタスクを開く。タイトルは詳細へのリンク", async () => {
    const { user, onOpenTask } = renderList();
    // 並びは 未着手(WEB-3・WEB-5)→ 進行中(WEB-2)→ レビュー(WEB-4)
    await user.keyboard("j");
    expect(rowOf("WEB-3").getAttribute("aria-current")).toBe("true");
    await user.keyboard("jj");
    expect(rowOf("WEB-2").getAttribute("aria-current")).toBe("true");
    await user.keyboard("k");
    expect(rowOf("WEB-5").getAttribute("aria-current")).toBe("true");
    expect(rowOf("WEB-2").getAttribute("aria-current")).toBeNull();
    await user.keyboard("{Enter}");
    expect(onOpenTask).toHaveBeenCalledWith("WEB-5");
    expect(screen.getByRole("link", { name: "タスクの一覧を作る" }).getAttribute("href")).toBe(
      `/w/${ws}/tasks/WEB-2`,
    );
  });

  it("S で選んだ行のステータスのメニューが開き、選ぶと PATCH に { statusId } を送る", async () => {
    const { user, patch } = renderList();
    await user.keyboard("js");
    const menu = await screen.findByRole("menu");
    await user.click(within(menu).getByRole("menuitemcheckbox", { name: review.name }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0][0]).toMatchObject({
      params: { path: { workspaceId: ws, taskId: task3.id } },
      body: { statusId: review.id },
    });
  });

  it("Duplicate を選ぶと重複元を選ぶダイアログが開き、選ぶと PATCH に { statusId, duplicateOf } を送る", async () => {
    const { user, patch } = renderList();
    await user.click(screen.getByRole("button", { name: `ステータス: ToDo(${task3.key})` }));
    await user.click(await screen.findByRole("menuitemcheckbox", { name: duplicate.name }));
    const dialog = await screen.findByRole("dialog", { name: "重複元のタスクを選ぶ" });
    // 自分自身は候補に出さない
    expect(within(dialog).queryByRole("option", { name: /WEB-3/ })).toBeNull();
    expect(patch).not.toHaveBeenCalled();
    await user.click(await within(dialog).findByRole("option", { name: `${task2.key} ${task2.title}` }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0][0]).toMatchObject({ body: { statusId: duplicate.id, duplicateOf: task2.id } });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("重複元を選ばずにダイアログを閉じたら送らない", async () => {
    const { user, patch } = renderList();
    await user.click(screen.getByRole("button", { name: `ステータス: ToDo(${task3.key})` }));
    await user.click(await screen.findByRole("menuitemcheckbox", { name: duplicate.name }));
    const dialog = await screen.findByRole("dialog", { name: "重複元のタスクを選ぶ" });
    await user.click(within(dialog).getByRole("button", { name: "閉じる" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(patch).not.toHaveBeenCalled();
  });

  it("A で選んだ行の担当者を選び、担当者の全体を PATCH に送る", async () => {
    const { user, patch } = renderList();
    await user.keyboard("ja");
    const dialog = await screen.findByRole("dialog", { name: "担当者" });
    // Viewer は担当者の候補に出さない
    expect(within(dialog).queryByRole("option", { name: sampleMembers[2].displayName })).toBeNull();
    await user.click(within(dialog).getByRole("option", { name: sampleTeams[0].name }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0][0]).toMatchObject({
      body: {
        assignees: [
          { kind: "user", id: sampleMembers[1].principal.id },
          { kind: "team", id: sampleTeams[0].id },
        ],
      },
    });
  });

  it("編集できないときはステータスを変えるボタンも選択のチェックボックスも出さない", () => {
    renderList({ canEdit: false });
    expect(screen.queryByRole("button", { name: /^ステータス:/ })).toBeNull();
    expect(screen.queryAllByRole("checkbox")).toHaveLength(0);
    const headers = within(screen.getAllByRole("table")[0]).getAllByRole("columnheader").map((th) => th.textContent);
    expect(headers[0]).toBe("ID");
  });

  it("絞り込みで 1 件も残らなければ、その旨を出す", () => {
    renderList({ state: { filter: { labelIds: ["none-such"] } } });
    expect(screen.getByText("条件に合うタスクはありません")).toBeTruthy();
  });
});

describe("ListView の複数選択", () => {
  const bar = () => screen.queryByRole("toolbar", { name: "選択したタスクの操作" });
  const box = (name: string) => screen.getByRole("checkbox", { name });

  it("行のチェックボックスで選ぶと件数の帯が出て、0 件に戻すと消える", async () => {
    const { user } = renderList();
    expect(bar()).toBeNull();
    await user.click(box("WEB-3 を選ぶ"));
    await user.click(box("WEB-2 を選ぶ"));
    expect(within(bar() as HTMLElement).getByText("2 件選択中")).toBeTruthy();
    expect(box("WEB-3 を選ぶ").getAttribute("aria-checked")).toBe("true");
    // チェックボックスを押しても行のカーソルは動かない
    expect(rowOf("WEB-3").getAttribute("aria-current")).toBeNull();
    await user.click(box("WEB-3 を選ぶ"));
    await user.click(box("WEB-2 を選ぶ"));
    expect(bar()).toBeNull();
  });

  it("見出しのチェックボックスはグループの全行を選び、一部だけなら mixed になる", async () => {
    const { user } = renderList();
    await user.click(box("WEB-5 を選ぶ"));
    expect(box("ToDo をすべて選ぶ").getAttribute("aria-checked")).toBe("mixed");
    await user.click(box("ToDo をすべて選ぶ"));
    expect(box("ToDo をすべて選ぶ").getAttribute("aria-checked")).toBe("true");
    expect(box("WEB-3 を選ぶ").getAttribute("aria-checked")).toBe("true");
    expect(within(bar() as HTMLElement).getByText("2 件選択中")).toBeTruthy();
    // 他のグループは選ばない
    expect(box("In Progress をすべて選ぶ").getAttribute("aria-checked")).toBe("false");
    await user.click(box("ToDo をすべて選ぶ"));
    expect(bar()).toBeNull();
  });

  it("X で J・K で選んだ行を選び、もう一度 X で外す", async () => {
    const { user } = renderList();
    await user.keyboard("jx");
    expect(box("WEB-3 を選ぶ").getAttribute("aria-checked")).toBe("true");
    expect(within(bar() as HTMLElement).getByText("1 件選択中")).toBeTruthy();
    await user.keyboard("x");
    expect(box("WEB-3 を選ぶ").getAttribute("aria-checked")).toBe("false");
    expect(bar()).toBeNull();
  });

  it("Esc で選択がすべて外れる", async () => {
    const { user } = renderList();
    await user.click(box("WEB-3 を選ぶ"));
    await user.click(box("WEB-2 を選ぶ"));
    await user.keyboard("{Escape}");
    expect(bar()).toBeNull();
    expect(box("WEB-3 を選ぶ").getAttribute("aria-checked")).toBe("false");
  });

  it("ステータスのメニューが開いている間の Esc はメニューだけを閉じ、選択は残す", async () => {
    const { user } = renderList();
    await user.keyboard("jx");
    await user.keyboard("s");
    await screen.findByRole("menu");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(within(bar() as HTMLElement).getByText("1 件選択中")).toBeTruthy();
    expect(box("WEB-3 を選ぶ").getAttribute("aria-checked")).toBe("true");
  });

  it("同じタスクが 2 つのグループに出るとき、片方で選ぶと両方の行にチェックが付き 1 件と数える", async () => {
    // WEB-5 は Bug と UI の 2 つのラベルを持つ
    const { user } = renderList({ state: { group: "label" } });
    const boxes = () => screen.getAllByRole("checkbox", { name: "WEB-5 を選ぶ" });
    expect(boxes()).toHaveLength(2);
    await user.click(boxes()[0]);
    expect(boxes().map((b) => b.getAttribute("aria-checked"))).toEqual(["true", "true"]);
    expect(within(bar() as HTMLElement).getByText("1 件選択中")).toBeTruthy();
  });

  it("絞り込みで見えなくなったタスクは件数に入れない", async () => {
    const { user, rerenderWith } = renderList();
    await user.click(box("WEB-3 を選ぶ"));
    await user.click(box("WEB-5 を選ぶ"));
    expect(within(bar() as HTMLElement).getByText("2 件選択中")).toBeTruthy();
    // UI のラベルを持つタスク(WEB-2・WEB-5)だけにする
    rerenderWith({ filter: { labelIds: [sampleLabels[1].id] } });
    expect(within(bar() as HTMLElement).getByText("1 件選択中")).toBeTruthy();
  });

  it("スマホの幅ではチェックボックスも帯も出さない", () => {
    mockMatchMedia(true);
    renderList();
    expect(screen.getByText("WEB-3")).toBeTruthy();
    expect(screen.queryAllByRole("checkbox")).toHaveLength(0);
    expect(bar()).toBeNull();
  });
});

describe("TasksTab", () => {
  // WEB-2 に PR が 2 件(オープンとマージ済み)
  const withPullRequests = sampleTasks.map((t) =>
    t.key === "WEB-2" ? { ...t, pullRequests: { open: 1, draft: 0, merged: 1, closed: 0 } } : t,
  );

  it("GitHub 連携が有効なら、一覧の行に PR の印(数)を出す", async () => {
    renderTab({ tasks: withPullRequests, github: true });
    await screen.findByText("WEB-2");
    await waitFor(() => expect(rowOf("WEB-2").textContent).toContain("プルリクエスト(オープン) 2"));
    // PR の無いタスクには出さない
    expect(rowOf("WEB-3").textContent).not.toContain("プルリクエスト");
  });

  it("スマホの一覧の行にも PR の印を出す", async () => {
    mockMatchMedia(true);
    renderTab({ tasks: withPullRequests, github: true });
    const link = (await screen.findByText("WEB-2")).closest("a") as HTMLElement;
    await waitFor(() => expect(link.textContent).toContain("プルリクエスト(オープン) 2"));
  });

  it("GitHub 連携が無効なら PR の印を出さない", async () => {
    const { github } = renderTab({ tasks: withPullRequests, github: false });
    await screen.findByText("WEB-2");
    await waitFor(() => expect(github).toHaveBeenCalled());
    await act(() => new Promise((resolve) => setTimeout(resolve, 0)));
    expect(rowOf("WEB-2").textContent).not.toContain("プルリクエスト");
  });

  it("C で作成ダイアログを開く。タイトルが空なら作れず、入れると POST して閉じる", async () => {
    const { user, create } = renderTab();
    await screen.findByText("WEB-2");
    await user.keyboard("c");
    const dialog = await screen.findByRole("dialog", { name: "タスクを作る" });
    const submit = within(dialog).getByRole("button", { name: "作成" });
    expect((submit as HTMLButtonElement).disabled).toBe(true);
    await user.type(within(dialog).getByLabelText("タイトル"), "   ");
    expect((submit as HTMLButtonElement).disabled).toBe(true);
    await user.type(within(dialog).getByLabelText("タイトル"), "検索を作る");
    await user.click(submit);
    await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    expect(create.mock.calls[0][0]).toMatchObject({
      params: { path: { workspaceId: ws, projectId: sampleProject.id } },
      body: { title: "検索を作る" },
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("作成ダイアログで本文も入力でき、入力した本文を送る。空白だけなら送らない", async () => {
    const { user, create } = renderTab();
    await user.click(await screen.findByRole("button", { name: "新規タスク" }));
    const dialog = await screen.findByRole("dialog", { name: "タスクを作る" });
    await user.type(within(dialog).getByLabelText("タイトル"), "検索を作る");
    await user.type(within(dialog).getByLabelText("本文"), "   ");
    await user.click(within(dialog).getByRole("button", { name: "作成" }));
    await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    expect((create.mock.calls[0][0] as Params).body).toEqual({ title: "検索を作る" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await user.click(await screen.findByRole("button", { name: "新規タスク" }));
    const again = await screen.findByRole("dialog", { name: "タスクを作る" });
    await user.type(within(again).getByLabelText("タイトル"), "検索を作る");
    await user.type(within(again).getByLabelText("本文"), "- 条件は AND");
    await user.click(within(again).getByRole("button", { name: "作成" }));
    await waitFor(() => expect(create).toHaveBeenCalledTimes(2));
    expect((create.mock.calls[1][0] as Params).body).toEqual({ title: "検索を作る", body: "- 条件は AND" });
  });

  it("前の値がある取り直しに失敗しても、一覧と作成ダイアログの入力を消さない", async () => {
    const { user, client, routes: r } = renderTab();
    await user.click(await screen.findByRole("button", { name: "新規タスク" }));
    const dialog = await screen.findByRole("dialog", { name: "タスクを作る" });
    await user.type(within(dialog).getByLabelText("タイトル"), "書きかけ");
    r.GET!["/api/workspaces/{workspaceId}/projects/{projectId}/tasks"] = () => Promise.reject(new Error("network"));
    await act(() => client.refetchQueries({ queryKey: ["tasks", ws, sampleProject.id] }));
    await waitFor(() => expect(client.getQueryState(["tasks", ws, sampleProject.id])?.status).toBe("error"));
    expect(screen.queryByText("タスクを読み込めませんでした")).toBeNull();
    expect(screen.getByText("WEB-2")).toBeTruthy();
    const still = screen.getByRole("dialog", { name: "タスクを作る" });
    expect((within(still).getByLabelText("タイトル") as HTMLInputElement).value).toBe("書きかけ");
  });

  it("「作成して開く」は作ったタスクを開く", async () => {
    const { user, onOpenTask } = renderTab();
    await user.click(await screen.findByRole("button", { name: "新規タスク" }));
    const dialog = await screen.findByRole("dialog", { name: "タスクを作る" });
    await user.type(within(dialog).getByLabelText("タイトル"), "検索を作る");
    await user.click(within(dialog).getByRole("button", { name: "作成して開く" }));
    await waitFor(() => expect(onOpenTask).toHaveBeenCalledWith("WEB-9"));
  });

  it("「Issue から取り込む」はタスクを書ける人にだけ出す(viewer には出さない)", async () => {
    renderTab();
    await screen.findByText("WEB-2");
    expect(screen.getByRole("button", { name: "Issue から取り込む" })).toBeTruthy();
    cleanup();
    renderTab({ myRole: "viewer" });
    await screen.findByText("WEB-2");
    expect(screen.queryByRole("button", { name: "Issue から取り込む" })).toBeNull();
  });

  it("Project.myRole が viewer なら「新規タスク」とステータスの変更を出さず、C でも開かない", async () => {
    const { user } = renderTab({ myRole: "viewer" });
    await screen.findByText("WEB-2");
    expect(screen.queryByRole("button", { name: "新規タスク" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^ステータス:/ })).toBeNull();
    await user.keyboard("c");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("担当者を選んでいる間に並びが変わっても、選び始めたタスクに送り続ける", async () => {
    // 並べ替え: 最終更新。PATCH で updatedAt が新しくなり、変えたタスクが先頭へ動く
    const tasks = sampleTasks.map((t) => ({ ...t }));
    let clock = 0;
    const api = routes();
    api.routes.GET!["/api/workspaces/{workspaceId}/projects/{projectId}/tasks"] = () => ({
      data: tasks.map((t) => ({ ...t })),
    });
    api.patch.mockImplementation((init: unknown) => {
      const { params, body } = init as Params;
      const t = tasks.find((x) => x.id === params.path.taskId)!;
      Object.assign(t, body, { updatedAt: `2027-01-01T00:00:0${clock++}Z` });
      return { data: { ...t } };
    });
    withProviders(
      <TasksTab
        workspaceId={ws}
        projectId={sampleProject.id}
        state={{ ...defaultViewState, sort: "updated" }}
        onChangeState={() => {}}
        onOpenTask={() => {}}
      />,
      api.routes,
    );
    const user = userEvent.setup();
    await screen.findByText("WEB-5");
    // 未着手の並びは WEB-3 → WEB-5。2 行目(WEB-5)の担当者を開く
    await user.keyboard("jja");
    const picker = await screen.findByRole("dialog", { name: "担当者" });
    await user.click(within(picker).getByRole("option", { name: sampleMembers[0].displayName }));
    // WEB-5 が先頭へ動くのを待つ
    await waitFor(() => expect(screen.getAllByRole("row")[1].textContent).toContain("WEB-5"));
    // 開いたままの Picker は WEB-5 のもの
    const still = screen.getByRole("dialog", { name: "担当者" });
    await user.click(within(still).getByRole("option", { name: sampleTeams[0].name }));
    await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(2));
    const taskIds = api.patch.mock.calls.map((c) => (c[0] as Params).params.path.taskId);
    expect(taskIds).toEqual([sampleTasks[4].id, sampleTasks[4].id]);
  });

  it("タスクが無ければ空の状態を出す", async () => {
    renderTab({ tasks: [] });
    expect(await screen.findByText("タスクはまだありません")).toBeTruthy();
  });

  it("スマホの幅では表の代わりに 44px 以上の行と、右下の作成ボタンを出す", async () => {
    mockMatchMedia(true);
    renderTab();
    const link = await screen.findByRole("link", { name: /タスクの一覧を作る/ });
    expect(link.getAttribute("href")).toBe(`/w/${ws}/tasks/WEB-2`);
    expect(link.className).toContain("min-h-11");
    expect(screen.queryByRole("table")).toBeNull();
    expect(screen.getByRole("button", { name: "新規タスク" }).className).toContain("fixed");
  });
});
