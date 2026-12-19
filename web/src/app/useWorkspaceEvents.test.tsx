import { QueryClient } from "@tanstack/react-query";
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { act, cleanup, render, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import type { Api } from "../api/client";
import { AppProviders } from "./AppProviders";
import type { Auth } from "./auth";
import { clearNotice } from "./notice";
import { useWorkspaceEvents } from "./useWorkspaceEvents";
import type { ConnectWorkspaceEvents, WorkspaceEventHandlers } from "./workspaceEvents";

afterEach(() => {
  cleanup();
  clearNotice();
});

// 受信箱の一覧の実際のキー(`useNotifications`)。受信箱・確認待ち・スヌーズ中
const notificationKeys = (ws: string): unknown[][] => [
  ["notifications", ws, "inbox", "all"],
  ["notifications", ws, "waiting", "all"],
  ["notifications", ws, "snoozed", "all"],
];

// 無効化を確かめるクエリ。対象のワークスペース(w1)の兄弟のキー(別のプロジェクト・別のタスク)と、
// 別のワークスペース(w2)の同じキーを置き、対応のキー「だけ」が無効になることを確かめる。
const seededKeys = (ws: string): unknown[][] => [
  ["tasks", ws, "p1"],
  ["tasks", ws, "p2"],
  ["task", ws, "t1"],
  ["task", ws, "t2"],
  ["activities", ws, "t1"],
  ["activities", ws, "t2"],
  ["comments", ws, "t1"],
  ["comments", ws, "t2"],
  ["agentRuns", ws, "t1"],
  ["agentReviewFlows", ws, "t1"],
  ["relations", ws, "t1"],
  ["relations", ws, "t2"],
  ["subscription", ws, "t1"],
  ["subscription", ws, "t2"],
  ["attachments", ws, "t1"],
  ["attachments", ws, "t2"],
  ["pull-requests", ws, "t1"],
  ["pull-requests", ws, "t2"],
  ["work-repository-issues", ws, "p1", "r1"],
  ["work-repository-issues", ws, "p2", "r1"],
  ["my-tasks", ws],
  ["unread-count", ws],
  ...notificationKeys(ws),
  ["projects", ws],
  ["project", ws, "p1"],
  ["project", ws, "p2"],
  ["milestones", ws, "p1"],
  ["milestones", ws, "p2"],
  ["project-properties", ws, "p1"],
  ["project-properties", ws, "p2"],
  ["statuses", ws],
  ["mention-candidates", ws, "p1"],
  ["mention-candidates", ws, "p2"],
  ["autofix-settings", ws, "p1"],
  ["autofix-settings", ws, "p2"],
];

// フックは遷移(useNavigate)を使うので、メモリの履歴のルーターの中で呼ぶ
function setup(workspaceId = "w1") {
  const connections: { workspaceId: string; handlers: WorkspaceEventHandlers }[] = [];
  const events: ConnectWorkspaceEvents = (id, handlers) => {
    connections.push({ workspaceId: id, handlers });
    return () => {};
  };
  const queryClient = new QueryClient();
  for (const key of [...seededKeys("w1"), ...seededKeys("w2"), ["workspaces"], ["session"]]) {
    queryClient.setQueryData(key, 1);
  }

  const rootRoute = createRootRoute({ component: Outlet });
  const homeRoute = createRoute({ getParentRoute: () => rootRoute, path: "/", component: () => null });
  const wsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/w/$workspaceId",
    component: function Probe() {
      useWorkspaceEvents(workspaceId);
      return null;
    },
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([homeRoute, wsRoute]),
    history: createMemoryHistory({ initialEntries: [`/w/${workspaceId}`] }),
  });
  render(
    <AppProviders api={{} as Api} auth={{} as Auth} events={events} queryClient={queryClient}>
      <RouterProvider router={router} />
    </AppProviders>,
  );
  const invalidated = () =>
    queryClient
      .getQueryCache()
      .getAll()
      .filter((q) => q.state.isInvalidated)
      .map((q) => q.queryKey);
  return { connections, queryClient, router, invalidated };
}

async function connected(ctx: ReturnType<typeof setup>) {
  await waitFor(() => expect(ctx.connections).toHaveLength(1));
  return ctx.connections[0].handlers;
}

describe("useWorkspaceEvents", () => {
  it("表示中のワークスペースに接続する", async () => {
    const ctx = setup("w1");
    await connected(ctx);
    expect(ctx.connections[0].workspaceId).toBe("w1");
  });

  const cases: { name: string; event: Parameters<WorkspaceEventHandlers["onEvent"]>[0]; keys: unknown[][] }[] = [
    {
      name: "task.changed",
      event: { type: "task.changed", taskId: "t1", projectId: "p1" },
      keys: [
        ["tasks", "w1", "p1"],
        ["task", "w1", "t1"],
        ["activities", "w1", "t1"],
        ["relations", "w1", "t1"],
        ["subscription", "w1", "t1"],
        ["attachments", "w1", "t1"],
        ["pull-requests", "w1", "t1"],
        ["work-repository-issues", "w1", "p1", "r1"],
        ["my-tasks", "w1"],
        // 通知はタスクの今の題名を持つ
        ...notificationKeys("w1"),
      ],
    },
    {
      name: "task.removed",
      event: { type: "task.removed", taskId: "t1", projectId: "p1" },
      keys: [
        ["tasks", "w1", "p1"],
        ["task", "w1", "t1"],
        ["activities", "w1", "t1"],
        ["relations", "w1", "t1"],
        ["attachments", "w1", "t1"],
        ["pull-requests", "w1", "t1"],
        ["work-repository-issues", "w1", "p1", "r1"],
        ["my-tasks", "w1"],
        ["unread-count", "w1"],
        ...notificationKeys("w1"),
      ],
    },
    {
      name: "comment.changed",
      event: { type: "comment.changed", taskId: "t1", projectId: "p1", commentId: "c1" },
      keys: [["comments", "w1", "t1"], ["activities", "w1", "t1"]],
    },
    {
      name: "agent_run.changed",
      event: { type: "agent_run.changed", taskId: "t1", projectId: "p1", runId: "r1" },
      // 再開や終了では notification.changed が来ないので、確認待ちの一覧も取り直す(受信箱のほかの一覧は取り直さない)
      keys: [
        ["agentRuns", "w1", "t1"],
        ["agentReviewFlows", "w1", "t1"],
        ["notifications", "w1", "waiting", "all"],
      ],
    },
    {
      name: "project.changed",
      event: { type: "project.changed", projectId: "p1" },
      keys: [
        ["projects", "w1"],
        ["project", "w1", "p1"],
        ["tasks", "w1", "p1"],
        ["milestones", "w1", "p1"],
        ["project-properties", "w1", "p1"],
        // 参加者の変更でメンションの候補が変わる
        ["mention-candidates", "w1", "p1"],
        ["autofix-settings", "w1", "p1"],
        ["my-tasks", "w1"],
        ["unread-count", "w1"],
        ...notificationKeys("w1"),
      ],
    },
    {
      name: "notification.changed",
      event: { type: "notification.changed" },
      keys: [...notificationKeys("w1"), ["unread-count", "w1"]],
    },
  ];

  for (const c of cases) {
    it(`${c.name} は対応のキーだけを無効にし、別のワークスペースは無効にしない`, async () => {
      const ctx = setup("w1");
      const handlers = await connected(ctx);
      act(() => handlers.onEvent(c.event));
      expect(sortKeys(ctx.invalidated())).toEqual(sortKeys(c.keys));
    });
  }

  it("再接続でそのワークスペースのクエリをすべて無効にし、他は無効にしない", async () => {
    const ctx = setup("w1");
    const handlers = await connected(ctx);
    act(() => handlers.onReconnect());
    expect(sortKeys(ctx.invalidated())).toEqual(sortKeys(seededKeys("w1")));
  });

  it.each(["membership.revoked", "onGone"])(
    "%s でワークスペースの一覧を無効にして / へ戻る",
    async (trigger) => {
      const ctx = setup("w1");
      const handlers = await connected(ctx);
      act(() => {
        if (trigger === "onGone") handlers.onGone();
        else handlers.onEvent({ type: "membership.revoked" });
      });
      await waitFor(() => expect(ctx.router.state.location.pathname).toBe("/"));
      expect(ctx.invalidated()).toEqual([["workspaces"]]);
    },
  );
});

function sortKeys(keys: readonly (readonly unknown[])[]): string[] {
  return keys.map((k) => JSON.stringify(k)).sort();
}
