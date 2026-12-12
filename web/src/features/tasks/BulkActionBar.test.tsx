import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import { AppContextProvider } from "../../app/AppProviders";
import type { Auth } from "../../app/auth";
import { clearNotice } from "../../app/notice";
import { NoticeHost } from "../../app/NoticeHost";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import {
  sampleLabels,
  sampleMembers,
  sampleProject,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { BulkActionBar } from "./BulkActionBar";

const ws = sampleWorkspace.id;
const projectId = sampleProject.id;
const [, task2, task3] = sampleTasks;
const selected = [task2, task3];
const review = sampleStatuses[4];
const duplicate = sampleStatuses[7];
const [bug] = sampleLabels;
// task2・task3 のどちらも担当していないメンバー
const [hanako] = sampleMembers;

type Params = { params: { path: Record<string, string> }; body?: unknown };

type Gate = { calls: number; release: () => void };

// 一覧を購読し、2 回目以降の取得は release されるまで終わらせない(取り直しの途中を作る)
const gate: Gate = { calls: 0, release: () => {} };

function TasksProbe() {
  useQuery({
    queryKey: ["tasks", ws, projectId],
    queryFn: async () => {
      gate.calls += 1;
      if (gate.calls > 1) await new Promise<void>((resolve) => (gate.release = resolve));
      return [];
    },
  });
  return null;
}

function setup(opts: { failId?: string; probe?: boolean; tasks?: typeof selected } = {}) {
  const patch = vi.fn((init: unknown) => {
    const { path } = (init as Params).params;
    if (path.taskId === opts.failId) throw new ApiError(409, "conflict", "conflict");
    return { data: {} };
  });
  const del = vi.fn(() => ({ data: undefined }));
  const routes: FakeRoutes = {
    PATCH: { "/api/workspaces/{workspaceId}/tasks/{taskId}": patch },
    DELETE: { "/api/workspaces/{workspaceId}/tasks/{taskId}": del },
  };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(["tasks", ws, projectId], []);
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const onClear = vi.fn();
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <BulkActionBar
          workspaceId={ws}
          projectId={projectId}
          tasks={opts.tasks ?? selected}
          ctx={{ statuses: sampleStatuses, labels: sampleLabels, members: sampleMembers, teams: sampleTeams }}
          onClear={onClear}
        />
        {opts.probe && <TasksProbe />}
        <NoticeHost />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { patch, del, client, user: userEvent.setup() };
}

const bodies = (fn: ReturnType<typeof vi.fn>) => fn.mock.calls.map((c) => (c[0] as Params).body);

afterEach(() => {
  cleanup();
  act(() => clearNotice());
});

describe("BulkActionBar", () => {
  it("ステータスのメニューは重複扱いを除き、選ぶと選んだ全件に PATCH する", async () => {
    const { patch, user } = setup();
    await user.click(screen.getByRole("button", { name: "ステータス" }));
    expect(screen.queryByRole("menuitem", { name: duplicate.name })).toBeNull();
    await user.click(screen.getByRole("menuitem", { name: review.name }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(2));
    expect(bodies(patch)).toEqual([{ statusId: review.id }, { statusId: review.id }]);
  });

  it("2 件とも持たないラベルを選ぶと、それぞれのラベルに足して PATCH する", async () => {
    const { patch, user } = setup();
    await user.click(screen.getByRole("button", { name: "ラベル" }));
    await user.click(screen.getByRole("menuitemcheckbox", { name: bug.name }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(2));
    expect(bodies(patch)).toEqual(
      selected.map((t) => ({ labelIds: [...t.labelIds, bug.id] })),
    );
  });

  it("担当者メニューで選ぶと、持っていないタスクだけに付ける", async () => {
    const { patch, user } = setup();
    await user.click(screen.getByRole("button", { name: "担当者" }));
    await user.click(screen.getByRole("menuitemcheckbox", { name: hanako.displayName }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(2));
    expect(bodies(patch)).toEqual(
      selected.map((t) => ({ assignees: [...t.assignees, { kind: "user", id: hanako.principal.id }] })),
    );
  });

  it("期限を設定すると全件に同じ期限を送る", async () => {
    const { patch, user } = setup();
    await user.click(screen.getByRole("button", { name: "期限" }));
    await user.type(screen.getByLabelText("期限"), "2026-12-31");
    await user.click(screen.getByRole("button", { name: "設定" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(2));
    expect(bodies(patch)).toEqual([{ dueDate: "2026-12-31" }, { dueDate: "2026-12-31" }]);
    expect(screen.queryByRole("dialog", { name: "期限をまとめて変える" })).toBeNull();
  });

  it("期限を消すと期限のあるタスクにだけ null を送る", async () => {
    const { patch, user } = setup();
    await user.click(screen.getByRole("button", { name: "期限" }));
    await user.click(screen.getByRole("button", { name: "期限を消す" }));
    const withDue = selected.filter((t) => t.dueDate);
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(withDue.length));
    expect(bodies(patch)).toEqual(withDue.map(() => ({ dueDate: null })));
  });

  it("日付欄で Enter を押すと設定する", async () => {
    const { patch, user } = setup();
    await user.click(screen.getByRole("button", { name: "期限" }));
    await user.type(screen.getByLabelText("期限"), "2026-12-31{Enter}");
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(2));
    expect(bodies(patch)).toEqual([{ dueDate: "2026-12-31" }, { dueDate: "2026-12-31" }]);
  });

  it("選んだどれにも期限が無ければ期限を消すを押せない", async () => {
    const { user } = setup({ tasks: selected.map((t) => ({ ...t, dueDate: undefined })) });
    await user.click(screen.getByRole("button", { name: "期限" }));
    expect(screen.getByRole("button", { name: "期限を消す" }).hasAttribute("disabled")).toBe(true);
  });

  it("日付が空のときは設定を押せない", async () => {
    const { user } = setup();
    await user.click(screen.getByRole("button", { name: "期限" }));
    expect(screen.getByRole("button", { name: "設定" }).hasAttribute("disabled")).toBe(true);
  });

  it("削除は確認のダイアログで「削除」を押すと選んだ全件に DELETE する", async () => {
    const { del, user } = setup();
    await user.click(screen.getByRole("button", { name: "削除" }));
    expect(screen.getByText("2 件のタスクを削除しますか?")).toBeTruthy();
    // ダイアログが開くと背後のバーは aria-hidden になり、ボタンの「削除」はダイアログのものだけになる
    await user.click(screen.getByRole("button", { name: "削除" }));
    await waitFor(() => expect(del).toHaveBeenCalledTimes(2));
  });

  it("確認のダイアログをキャンセルすると削除しない", async () => {
    const { del, user } = setup();
    await user.click(screen.getByRole("button", { name: "削除" }));
    await user.click(screen.getByRole("button", { name: "キャンセル" }));
    expect(del).not.toHaveBeenCalled();
    expect(screen.queryByText("2 件のタスクを削除しますか?")).toBeNull();
  });

  it("一覧の取り直しが終わるまで操作ボタンを無効にしておく", async () => {
    gate.calls = 0;
    const { user } = setup({ probe: true });
    await user.click(screen.getByRole("button", { name: "ステータス" }));
    await user.click(screen.getByRole("menuitem", { name: review.name }));
    // PATCH は済んでも、取り直し(2 回目の取得)が終わるまでは古い一覧のまま
    await waitFor(() => expect(screen.getByRole("button", { name: "ラベル" }).hasAttribute("disabled")).toBe(true));
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.getByRole("button", { name: "ラベル" }).hasAttribute("disabled")).toBe(true);
    expect(screen.getByRole("button", { name: "担当者" }).hasAttribute("disabled")).toBe(true);
    expect(screen.getByRole("button", { name: "期限" }).hasAttribute("disabled")).toBe(true);
    await act(async () => gate.release());
    await waitFor(() => expect(screen.getByRole("button", { name: "ラベル" }).hasAttribute("disabled")).toBe(false));
  });

  it("1 件が失敗すると通知を出し、それでも一覧を無効化する", async () => {
    const { client, user } = setup({ failId: task3.id });
    await user.click(screen.getByRole("button", { name: "ステータス" }));
    await user.click(screen.getByRole("menuitem", { name: review.name }));
    expect(await screen.findByText("2 件中 1 件を変えられませんでした")).toBeTruthy();
    expect(client.getQueryState(["tasks", ws, projectId])?.isInvalidated).toBe(true);
  });
});
