import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice } from "../../app/notice";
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
import { TasksTab } from "../project/TasksTab";
import { defaultViewState, type Task, type ViewState } from "./view";

const ws = sampleWorkspace.id;
const [priority] = sampleProperties;
const [task1, task2, , , task5] = sampleTasks;

function renderGantt(opts: { myRole?: "owner" | "viewer"; tasks?: Task[]; initial?: Partial<ViewState> } = {}) {
  const patch = vi.fn((init: unknown) => {
    const { body } = init as { body: object };
    return { data: { ...task2, ...body } };
  });
  const routes: FakeRoutes = {
    GET: {
      "/api/workspaces/{workspaceId}/projects": () => ({ data: [{ ...sampleProject, myRole: opts.myRole ?? "owner" }] }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": () => ({ data: opts.tasks ?? sampleTasks }),
      "/api/workspaces/{workspaceId}/statuses": () => ({ data: sampleStatuses }),
      "/api/workspaces/{workspaceId}/members": () => ({ data: sampleMembers }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: sampleTeams }),
      "/api/workspaces/{workspaceId}/labels": () => ({ data: sampleLabels }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones": () => ({ data: sampleMilestones }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties": () => ({
        data: [{ property: priority, selected: true }],
      }),
    },
    PATCH: { "/api/workspaces/{workspaceId}/tasks/{taskId}": patch },
  };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  function Demo() {
    const [state, setState] = useState<ViewState>({ ...defaultViewState, view: "gantt", ...opts.initial });
    return (
      <TasksTab
        workspaceId={ws}
        projectId={sampleProject.id}
        state={state}
        onChangeState={setState}
        onOpenTask={() => {}}
      />
    );
  }
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <Demo />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { patch, user: userEvent.setup() };
}

// 掴んで横に動かして離す。jsdom は寸法を持たないので、clientX の差を 1 日の幅で割った日数だけ動く
function drag(el: Element, dx: number) {
  fireEvent.pointerDown(el, { clientX: 100, button: 0 });
  fireEvent.pointerMove(window, { clientX: 100 + dx });
  fireEvent.pointerUp(window, { clientX: 100 + dx });
}

const chart = () => screen.findByRole("region", { name: "ガント" });

beforeEach(() => {
  // 今日を 2026-12-12 に固定する(Date だけを差し替え、タイマーは本物のまま)
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date(2026, 11, 12, 9, 0));
});

afterEach(() => {
  cleanup();
  clearNotice();
  vi.useRealTimers();
  mockMatchMedia(false);
});

describe("GanttView", () => {
  it("行をマイルストーンでまとめ、期限順に並べて最後にマイルストーンなし", async () => {
    renderGantt();
    const region = await chart();
    const names = within(region)
      .getAllByRole("heading", { level: 2 })
      .map((h) => h.textContent);
    expect(names).toEqual(["α 版期限 12/20", "β 版期限 2027/1/31", "マイルストーンなし"]);
    // WEB-2 は α 版の下、WEB-1 はマイルストーンなし
    const links = within(region).getAllByRole("link").map((a) => a.textContent);
    expect(links.indexOf("WEB-2タスクの一覧を作る")).toBeLessThan(links.indexOf("WEB-1ログイン画面を作る"));
  });

  it("今日の線とマイルストーンの◆が出る", async () => {
    renderGantt();
    await chart();
    expect(screen.getByRole("img", { name: "今日 12/12" })).toBeTruthy();
    expect(screen.getByRole("img", { name: "α 版の期限 12/20" })).toBeTruthy();
    expect(screen.getByRole("img", { name: "β 版の期限 2027/1/31" })).toBeTruthy();
  });

  it("日・週・月の切り替えで列の幅が変わる", async () => {
    const { user } = renderGantt();
    await chart();
    // 週: 月曜始まりで 1 列 7 日 × 16px
    expect(screen.getByText("11/23")).toHaveProperty("style.width", "112px");
    expect(screen.getByTitle("WEB-2 12/8 – 12/20")).toHaveProperty("style.width", `${13 * 16}px`);

    await user.click(screen.getByRole("radio", { name: "日" }));
    expect(screen.getByText("11/24")).toHaveProperty("style.width", "32px");
    expect(screen.getByTitle("WEB-2 12/8 – 12/20")).toHaveProperty("style.width", `${13 * 32}px`);

    await user.click(screen.getByRole("radio", { name: "月" }));
    // 11 月は 30 日 × 5px
    expect(screen.getByText("2026年11月")).toHaveProperty("style.width", "150px");
    expect(screen.getByTitle("WEB-2 12/8 – 12/20")).toHaveProperty("style.width", `${13 * 5}px`);
  });

  it("時間軸が枠の幅より短ければ、範囲の終わりを延ばして幅を埋める", async () => {
    // 枠の幅 = 名前の列 240px + 200 日 × 16px。jsdom は寸法を持たないので、ガントの枠の clientWidth だけを差し替える
    const original = Object.getOwnPropertyDescriptor(Element.prototype, "clientWidth")!;
    Object.defineProperty(Element.prototype, "clientWidth", {
      configurable: true,
      get(this: Element) {
        return this.getAttribute("aria-label") === "ガント" ? 240 + 200 * 16 : 0;
      },
    });
    try {
      renderGantt();
      await chart();
      // 週の範囲は 11/23 から。延ばさなければ 2/1 の列で終わる。200 日に足りるまで週ごとに延ばし、最後は 6/7 の列
      expect(await screen.findByText("6/7")).toBeTruthy();
      expect(screen.queryByText("6/14")).toBeNull();
    } finally {
      Object.defineProperty(Element.prototype, "clientWidth", original);
    }
  });

  it("「今日へ」と T で今日の位置へスクロールする", async () => {
    const { user } = renderGantt();
    const region = await chart();
    // 週の範囲は 11/23 から。今日(12/12)は 19 日目
    expect(region.scrollLeft).toBe(19 * 16);
    region.scrollLeft = 0;
    await user.click(screen.getByRole("button", { name: /今日へ/ }));
    expect(region.scrollLeft).toBe(19 * 16);
    region.scrollLeft = 0;
    await user.keyboard("t");
    expect(region.scrollLeft).toBe(19 * 16);
  });

  it("バーの中にタスクのタイトルが出る", async () => {
    renderGantt();
    await chart();
    // 左の列にも同じタイトルが出るので、バー(title 属性)の中に絞る
    expect(within(screen.getByTitle("WEB-2 12/8 – 12/20")).getByText(task2.title)).toBeTruthy();
  });

  it("バーを掴んで動かすと、開始と期限を同じ日数だけ動かして送る", async () => {
    const { patch } = renderGantt();
    await chart();
    // 週の目盛りは 1 日 16px。3 日と少し右へ
    drag(screen.getByTitle("WEB-2 12/8 – 12/20"), 16 * 3 + 5);
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0]).toMatchObject([
      { params: { path: { taskId: task2.id } }, body: { startDate: "2026-12-11", dueDate: "2026-12-23" } },
    ]);
  });

  it("期限のつまみを開始より前へ引くと、開始と同じ日で止めて送る", async () => {
    const { patch } = renderGantt();
    await chart();
    drag(screen.getByTitle("WEB-2 の期限"), -16 * 30);
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0]).toMatchObject([{ body: { startDate: "2026-12-08", dueDate: "2026-12-08" } }]);
  });

  it("開始のつまみで開始日だけを変える", async () => {
    const { patch } = renderGantt();
    await chart();
    drag(screen.getByTitle("WEB-2 の開始日"), -16 * 2);
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0]).toMatchObject([{ body: { startDate: "2026-12-06", dueDate: "2026-12-20" } }]);
  });

  it("期間の無いタスクは点線の枠を動かして期間を決める", async () => {
    const { patch } = renderGantt();
    await chart();
    drag(screen.getByTitle(`${task5.key} の期間を決める`), 16 * 2);
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0]).toMatchObject([
      { params: { path: { taskId: task5.id } }, body: { startDate: "2026-12-14", dueDate: "2026-12-14" } },
    ]);
  });

  it("点線の枠をクリックしただけ(手ぶれ程度の動き)では今日の 1 日を書き込まない", async () => {
    const { patch } = renderGantt();
    await chart();
    // 3px は日単位に丸めると 0 日。しきい値(4px)に届かない動きはクリックとみなす
    drag(screen.getByTitle(`${task5.key} の期間を決める`), 3);
    await new Promise((r) => setTimeout(r, 0));
    expect(patch).not.toHaveBeenCalled();
  });

  it("動かさずに離したら送らない", async () => {
    const { patch } = renderGantt();
    await chart();
    const bar = screen.getByTitle("WEB-2 12/8 – 12/20");
    fireEvent.pointerDown(bar, { clientX: 100, button: 0 });
    fireEvent.pointerUp(window, { clientX: 100 });
    drag(bar, 4);
    await new Promise((r) => setTimeout(r, 0));
    expect(patch).not.toHaveBeenCalled();
  });

  it("片方だけの日付のタスクも、期間が変わらなければ送らない", async () => {
    const { patch } = renderGantt();
    await chart();
    // WEB-3 は期限(12/24)だけ。少しだけ動かす / 期限のつまみを前へ引いて止まる
    drag(screen.getByTitle("WEB-3 12/24"), 4);
    drag(screen.getByTitle("WEB-3 の期限"), -16 * 5);
    await new Promise((r) => setTimeout(r, 0));
    expect(patch).not.toHaveBeenCalled();
  });

  it("スマホでは閲覧だけ(つまみが出ず、ドラッグできない)", async () => {
    mockMatchMedia(true);
    const { patch } = renderGantt();
    await chart();
    expect(screen.queryByTitle("WEB-2 の期限")).toBeNull();
    drag(screen.getByTitle("WEB-2 12/8 – 12/20"), 16 * 3);
    expect(screen.getByTitle(`${task5.key} の期間なし`)).toBeTruthy();
    await new Promise((r) => setTimeout(r, 0));
    expect(patch).not.toHaveBeenCalled();
  });

  it("編集できないロールではドラッグできない", async () => {
    const { patch } = renderGantt({ myRole: "viewer" });
    await chart();
    expect(screen.queryByTitle("WEB-2 の開始日")).toBeNull();
    drag(screen.getByTitle("WEB-2 12/8 – 12/20"), 16 * 3);
    await new Promise((r) => setTimeout(r, 0));
    expect(patch).not.toHaveBeenCalled();
  });

  it("絞り込みを効かせる", async () => {
    renderGantt({ initial: { filter: { milestoneIds: ["none"] } } });
    const region = await chart();
    expect(within(region).queryByText("タスクの一覧を作る")).toBeNull();
    expect(within(region).getAllByText(task1.title).length).toBeGreaterThan(0);
  });
});
