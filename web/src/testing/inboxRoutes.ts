import { ApiError } from "../api/client";
import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { sampleNotifications } from "./samples";
import { taskRoutes } from "./taskRoutes";

type Notification = components["schemas"]["Notification"];

type Init = {
  params: {
    path: Record<string, string>;
    query?: { view?: "inbox" | "snoozed" | "waiting"; unreadOnly?: boolean; before?: string; limit?: number };
  };
  body?: unknown;
};

// 受信箱の Story とテスト用の偽の API。右のプレビュー(タスク詳細)のために taskRoutes を土台にし、
// 通知の一覧・未読数・既読・スヌーズ・まとめて既読を足す。state.notifications を書き換えると取り直しの結果が変わる。
// スヌーズ中は「snoozedUntil を持つもの」とみなす(本物は期限を過ぎると受信箱へ戻る)
export function inboxRoutes(opts: { notifications?: Notification[] } & Parameters<typeof taskRoutes>[0] = {}) {
  const task = taskRoutes(opts);
  const state = { notifications: [...(opts.notifications ?? sampleNotifications)] };
  const snoozed = (n: Notification) => n.snoozedUntil !== undefined;
  const find = (id: string) => {
    const n = state.notifications.find((x) => x.id === id);
    if (n === undefined) throw new ApiError(404, "not_found", "notification not found");
    return n;
  };

  const routes: FakeRoutes = {
    ...task.routes,
    GET: {
      ...task.routes.GET,
      "/api/workspaces/{workspaceId}/notifications": (init) => {
        const query = (init as Init).params.query ?? {};
        const view = query.view ?? "inbox";
        let list = state.notifications
          .filter((n) => (view === "snoozed" ? snoozed(n) : !snoozed(n)))
          // 確認待ちは、返事を待っている質問。偽の API では agent_question の通知がそれにあたる
          .filter((n) => view !== "waiting" || n.kind === "agent_question")
          .filter((n) => !query.unreadOnly || !n.read)
          .sort((a, b) => b.createdAt.localeCompare(a.createdAt));
        if (query.before !== undefined) {
          const i = list.findIndex((n) => n.id === query.before);
          list = list.slice(i + 1);
        }
        return { data: list.slice(0, query.limit ?? 50) };
      },
      "/api/workspaces/{workspaceId}/notifications/unread-count": () => ({
        data: { count: state.notifications.filter((n) => !n.read && !snoozed(n)).length },
      }),
    },
    PATCH: {
      ...task.routes.PATCH,
      "/api/workspaces/{workspaceId}/notifications/{notificationId}": (init) => {
        const { params, body } = init as Init;
        const input = body as components["schemas"]["NotificationUpdateInput"];
        const next = { ...find(params.path.notificationId) };
        if (input.read !== undefined) next.read = input.read;
        if (input.snoozedUntil !== undefined) next.snoozedUntil = input.snoozedUntil ?? undefined;
        state.notifications = state.notifications.map((n) => (n.id === next.id ? next : n));
        return { data: next };
      },
    },
    POST: {
      ...task.routes.POST,
      "/api/workspaces/{workspaceId}/notifications/read-all": () => {
        state.notifications = state.notifications.map((n) => ({ ...n, read: true }));
        return {};
      },
    },
  };
  return { routes, state };
}
