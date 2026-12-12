import type { DragEndEvent } from "@dnd-kit/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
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
import { boardColumns, moveToColumnPatch } from "./BoardView";
import { defaultViewState, type ViewContext, type ViewState } from "./view";

// jsdom は要素の大きさを持たないので、実際のドラッグはしない。
// DndContext に渡したドロップを受ける関数(onDragEnd)を横取りして直接呼ぶ
const dnd = vi.hoisted(() => ({ onDragEnd: undefined as ((e: DragEndEvent) => void) | undefined }));
vi.mock("@dnd-kit/core", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@dnd-kit/core")>();
  function DndContext(props: ComponentProps<typeof actual.DndContext>) {
    dnd.onDragEnd = props.onDragEnd;
    return <actual.DndContext {...props} />;
  }
  return { ...actual, DndContext };
});

const ws = sampleWorkspace.id;
const [priority] = sampleProperties;
const [high, , , held] = priority.options;
const [backlog, todo, doing, onHold, review, done, cancel, duplicate] = sampleStatuses;
const [, task2, task3] = sampleTasks;

const ctx: ViewContext = {
  statuses: sampleStatuses,
  members: sampleMembers,
  teams: sampleTeams,
  labels: sampleLabels,
  milestones: sampleMilestones,
  properties: [priority],
  today: "2026-12-21",
};
const board = (b: string): ViewState => ({ ...defaultViewState, view: "board", board: b });

type Deferred = { resolve: (v: unknown) => void; reject: (e: unknown) => void };

function renderBoard(state: ViewState) {
  const pending: Deferred[] = [];
  const patch = vi.fn(
    () =>
      new Promise((resolve, reject) => {
        pending.push({ resolve, reject });
      }),
  );
  const getTasks = vi.fn(() => ({ data: sampleTasks }));
  const routes: FakeRoutes = {
    GET: {
      "/api/workspaces/{workspaceId}/projects": () => ({ data: [{ ...sampleProject, myRole: "owner" }] }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": getTasks,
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
  function NoticeText() {
    return <p data-testid="notice">{useNotice()?.message}</p>;
  }
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <TasksTab
          workspaceId={ws}
          projectId={sampleProject.id}
          state={state}
          onChangeState={() => {}}
          onOpenTask={() => {}}
        />
        <NoticeText />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { patch, pending, getTasks, user: userEvent.setup() };
}

// ダイアログが開いている間は外が aria-hidden になるので hidden も含めて探す
const column = (name: string) => screen.getByRole("region", { name, hidden: true });

function drop(taskId: string, columnKey: string | null) {
  act(() => {
    dnd.onDragEnd?.({
      active: { id: taskId },
      over: columnKey === null ? null : { id: columnKey },
    } as unknown as DragEndEvent);
  });
}

afterEach(() => {
  cleanup();
  clearNotice();
  dnd.onDragEnd = undefined;
});

describe("boardColumns", () => {
  it("board が status ならステータスの並び順の列", () => {
    const cols = boardColumns(ctx, board("status"));
    expect(cols.map((c) => c.key)).toEqual(sampleStatuses.map((s) => s.id));
    expect(cols[2]).toEqual({ key: doing.id, label: "In Progress", category: "in_progress", color: doing.color });
  });

  it("単一選択のプロパティなら、アーカイブしていない選択肢 + 未設定の列", () => {
    const cols = boardColumns(ctx, board(priority.id));
    expect(cols.map((c) => c.label)).toEqual(["高", "中", "低", "未設定"]);
    expect(cols.some((c) => c.key === held.id)).toBe(false);
    expect(cols[0]).toEqual({ key: high.id, label: "高", color: high.color });
    expect(cols[3].key).toBe("none");
  });

  it("選んでいない・知らないプロパティの指定ならステータスの列に戻す", () => {
    expect(boardColumns(ctx, board("unknown")).map((c) => c.key)).toEqual(sampleStatuses.map((s) => s.id));
  });
});

describe("moveToColumnPatch", () => {
  it("ステータスの列なら { statusId }", () => {
    expect(moveToColumnPatch(review.id, board("status"))).toEqual({ statusId: review.id });
  });

  it("プロパティの列なら変える値だけの properties", () => {
    expect(moveToColumnPatch(high.id, board(priority.id))).toEqual({
      properties: [{ propertyId: priority.id, value: high.id }],
    });
  });

  it("「未設定」の列なら value: null", () => {
    expect(moveToColumnPatch("none", board(priority.id))).toEqual({
      properties: [{ propertyId: priority.id, value: null }],
    });
  });
});

describe("BoardView", () => {
  it("列はステータスの並び順で、見出しに件数を出す", async () => {
    renderBoard(board("status"));
    await screen.findByRole("region", { name: "Backlog" });
    const names = [backlog, todo, doing, onHold, review, done, cancel, duplicate].map((s) => s.name);
    expect(screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"))).toEqual(names);
    expect(within(column("In Progress")).getByRole("heading", { level: 2 }).textContent).toBe("In Progress1");
    expect(within(column("Duplicate")).getByRole("heading", { level: 2 }).textContent).toBe("Duplicate0");
    expect(within(column("In Progress")).getByText("WEB-2")).toBeTruthy();
  });

  it("単一選択のプロパティを指定すると、列が選択肢 + 未設定になり、アーカイブした選択肢の列は出ない", async () => {
    renderBoard(board(priority.id));
    await screen.findByRole("region", { name: "高" });
    expect(screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"))).toEqual(["高", "中", "低", "未設定"]);
    expect(within(column("高")).getByRole("heading", { level: 2 }).textContent).toBe("高2");
  });

  it("別の列へのドロップで PATCH を送り、保存までは列を先に動かす。成功したら取り直す", async () => {
    const { patch, pending, getTasks } = renderBoard(board("status"));
    await screen.findByRole("region", { name: "ToDo" });
    const fetched = getTasks.mock.calls.length;
    drop(task3.id, review.id);
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0]).toMatchObject([
      { params: { path: { workspaceId: ws, taskId: task3.id } }, body: { statusId: review.id } },
    ]);
    // 保存の前に動いている
    expect(within(column("In Review")).getByText("WEB-3")).toBeTruthy();
    expect(within(column("ToDo")).queryByText("WEB-3")).toBeNull();
    pending[0].resolve({ data: { ...task3, statusId: review.id } });
    await waitFor(() => expect(getTasks.mock.calls.length).toBeGreaterThan(fetched));
  });

  it("保存に失敗したら元の列に戻し、通知を出す", async () => {
    const { pending } = renderBoard(board("status"));
    await screen.findByRole("region", { name: "ToDo" });
    drop(task3.id, review.id);
    await waitFor(() => expect(within(column("In Review")).getByText("WEB-3")).toBeTruthy());
    pending[0].reject(new ApiError(403, "forbidden", "forbidden"));
    await waitFor(() => expect(within(column("ToDo")).getByText("WEB-3")).toBeTruthy());
    expect(within(column("In Review")).queryByText("WEB-3")).toBeNull();
    expect(screen.getByTestId("notice").textContent).toBe("このタスクを変える権限がありません");
  });

  it("プロパティの列へのドロップで、その値だけを送り、カードを動かす", async () => {
    const { patch } = renderBoard(board(priority.id));
    await screen.findByRole("region", { name: "高" });
    drop(task3.id, "none");
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0]).toMatchObject([{ body: { properties: [{ propertyId: priority.id, value: null }] } }]);
    expect(within(column("未設定")).getByText("WEB-3")).toBeTruthy();
  });

  it("同じ列・列の外へのドロップでは送らない", async () => {
    const { patch } = renderBoard(board("status"));
    await screen.findByRole("region", { name: "ToDo" });
    drop(task3.id, todo.id);
    drop(task3.id, null);
    expect(patch).not.toHaveBeenCalled();
  });

  it("Duplicate の列へのドロップは重複元を選ばせ、選んだら { statusId, duplicateOf } を送る", async () => {
    const { patch, user } = renderBoard(board("status"));
    await screen.findByRole("region", { name: "ToDo" });
    drop(task3.id, duplicate.id);
    const dialog = await screen.findByRole("dialog", { name: "重複元のタスクを選ぶ" });
    expect(patch).not.toHaveBeenCalled();
    // 選ぶまでは動かさない
    expect(within(column("ToDo")).getByText("WEB-3")).toBeTruthy();
    await user.click(await within(dialog).findByRole("option", { name: `${task2.key} ${task2.title}` }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(patch.mock.calls[0]).toMatchObject([{ body: { statusId: duplicate.id, duplicateOf: task2.id } }]);
    expect(within(column("Duplicate")).getByText("WEB-3")).toBeTruthy();
  });

  it("重複元を選ばずに閉じたら送らない", async () => {
    const { patch, user } = renderBoard(board("status"));
    await screen.findByRole("region", { name: "ToDo" });
    drop(task3.id, duplicate.id);
    const dialog = await screen.findByRole("dialog", { name: "重複元のタスクを選ぶ" });
    await user.click(within(dialog).getByRole("button", { name: "閉じる" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(patch).not.toHaveBeenCalled();
  });
});
