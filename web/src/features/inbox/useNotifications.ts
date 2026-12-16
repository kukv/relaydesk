import { useInfiniteQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";

export type Notification = components["schemas"]["Notification"];
export type NotificationView = "inbox" | "snoozed" | "waiting";

/** 1 回に取る件数(API の既定と同じ)。これより少なければ続きは無い。 */
export const notificationPageSize = 50;

/** 通知の種類ごとの文(行為者の名前の後に続ける)。種類は schema の NotificationKind。 */
export function notificationText(n: Notification): string {
  switch (n.kind) {
    case "mentioned":
      return "あなたをメンションしました";
    case "team_mentioned":
      // 通知はどのチームかを持たない
      return "あなたのチームをメンションしました";
    case "assigned":
      return "あなたを担当者にしました";
    case "status_changed":
      return "ステータスを変えました";
    case "commented":
      return "コメントしました";
    case "agent_question":
      return "あなたの確認を待っています";
  }
}

/**
 * 受信箱の通知(新しい順)。キー `["notifications", ws, view, "unread" | "all"]`。
 * SSE の notification.changed などは `["notifications", ws]` を無効化するので、前方一致でどの絞り込みも取り直す。
 * agent_run.changed は `["notifications", ws, "waiting"]` だけを無効化する(確認待ちは run の状態で決まるため)。
 * 続きは前の一覧の最後の通知の ID を before に渡して 50 件ずつ取る。
 */
export function useNotifications(workspaceId: string, view: NotificationView, unreadOnly = false) {
  const { api } = useApp();
  return useInfiniteQuery({
    queryKey: ["notifications", workspaceId, view, unreadOnly ? "unread" : "all"],
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/notifications", {
        params: {
          path: { workspaceId },
          query: {
            view,
            limit: notificationPageSize,
            ...(unreadOnly ? { unreadOnly: true } : {}),
            ...(pageParam === undefined ? {} : { before: pageParam }),
          },
        },
      });
      if (data === undefined) throw new Error("empty notifications response");
      return data;
    },
    getNextPageParam: (last) => (last.length < notificationPageSize ? undefined : last[last.length - 1].id),
  });
}

// failed は「〜できませんでした」までの文
function failedMessage(error: unknown, failed: string): string {
  if (error instanceof ApiError && error.status === 404) return "この通知は見られなくなりました";
  // スヌーズの期限が過ぎた・30 日より先(画面を開いたままの選択肢など)
  if (error instanceof ApiError && error.status === 400) return `${failed}。選び直してもう一度試してください`;
  return `${failed}。時間をおいてもう一度試してください`;
}

// 既読・未読に戻す・スヌーズ・まとめて既読は別々の mutation にする(mutate ごとのコールバックは同じ mutation の
// 最後の呼び出しの分しか呼ばれないため)。成功したら通知の一覧と未読数を取り直す。失敗の通知は hook が出す
// (スマホでは行を選ぶと詳細へ移るので、画面が消えた後でも出るように mutation の側に置く)
function useNotificationMutation<T>(workspaceId: string, failed: string, mutationFn: (input: T) => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn,
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["notifications", workspaceId] }),
        queryClient.invalidateQueries({ queryKey: ["unread-count", workspaceId] }),
      ]),
    onError: (error) => showNotice(failedMessage(error, failed)),
  });
}

/** 通知の既読・未読を変える(read: true で既読、false で未読に戻す)。既読と未読に戻すは別のインスタンスで使う。 */
export function useSetNotificationRead(workspaceId: string) {
  const { api } = useApp();
  return useNotificationMutation(
    workspaceId,
    "通知の既読・未読を変えられませんでした",
    async (input: { id: string; read: boolean }) => {
      await api.PATCH("/api/workspaces/{workspaceId}/notifications/{notificationId}", {
        params: { path: { workspaceId, notificationId: input.id } },
        body: { read: input.read },
      });
    },
  );
}

/** 通知を until(ISO 8601)までスヌーズする。 */
export function useSnoozeNotification(workspaceId: string) {
  const { api } = useApp();
  return useNotificationMutation(
    workspaceId,
    "スヌーズできませんでした",
    async (input: { id: string; until: string }) => {
      await api.PATCH("/api/workspaces/{workspaceId}/notifications/{notificationId}", {
        params: { path: { workspaceId, notificationId: input.id } },
        body: { snoozedUntil: input.until },
      });
    },
  );
}

/** 見られる通知の未読をすべて既読にする(スヌーズ中も含む)。 */
export function useReadAllNotifications(workspaceId: string) {
  const { api } = useApp();
  return useNotificationMutation(workspaceId, "まとめて既読にできませんでした", async () => {
    await api.POST("/api/workspaces/{workspaceId}/notifications/read-all", {
      params: { path: { workspaceId } },
    });
  });
}
