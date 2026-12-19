import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useEffect } from "react";
import { useApp } from "./AppProviders";
import { showNotice } from "./notice";
import type { WorkspaceEvent } from "./workspaceEvents";

/** イベントごとに無効にするクエリのキー。新しいクエリを足したらここにも足す。 */
function keysFor(
  ws: string,
  e: Exclude<WorkspaceEvent, { type: "membership.revoked" }>,
): unknown[][] {
  switch (e.type) {
    case "task.changed":
      return [
        ["tasks", ws, e.projectId],
        ["task", ws, e.taskId],
        ["activities", ws, e.taskId],
        // 関連の追加・削除と、担当・メンションでの購読の変化もタスクの変更として届く
        ["relations", ws, e.taskId],
        ["subscription", ws, e.taskId],
        // 添付の追加・削除もタスクの変更として届く
        ["attachments", ws, e.taskId],
        // PR の紐づけ・外しと、紐づいた PR の状態・レビュー・CI の変化もタスクの変更として届く
        ["pull-requests", ws, e.taskId],
        // 取り込みの候補の Issue は取り込み済みかどうかを持つ(タスクの作成・変更で変わる)
        ["work-repository-issues", ws, e.projectId],
        ["my-tasks", ws],
        // 通知はタスクの今の題名を持つ
        ["notifications", ws],
      ];
    case "task.removed":
      return [
        ["tasks", ws, e.projectId],
        ["task", ws, e.taskId],
        ["activities", ws, e.taskId],
        ["relations", ws, e.taskId],
        ["attachments", ws, e.taskId],
        ["pull-requests", ws, e.taskId],
        ["work-repository-issues", ws, e.projectId],
        ["my-tasks", ws],
        ["unread-count", ws],
        ["notifications", ws],
      ];
    case "comment.changed":
      return [
        ["comments", ws, e.taskId],
        ["activities", ws, e.taskId],
      ];
    case "agent_run.changed":
      // 確認待ちの一覧は run の状態で決まる。再開や終了では notification.changed が来ないので、ここで取り直す
      return [
        ["agentRuns", ws, e.taskId],
        // 自動レビューの流れも run と一緒に動くので、一緒に取り直す
        ["agentReviewFlows", ws, e.taskId],
        ["notifications", ws, "waiting"],
      ];
    case "project.changed":
      return [
        ["projects", ws],
        ["project", ws, e.projectId],
        ["tasks", ws, e.projectId],
        // マイルストーンとプロジェクトのプロパティ(選択・専用の定義)の変更も project.changed で届く
        ["milestones", ws, e.projectId],
        ["project-properties", ws, e.projectId],
        // 参加者の変更でメンションの候補が変わる
        ["mention-candidates", ws, e.projectId],
        // 自動修正のオン・オフ(サービスアカウントの参加)と、参加者の変更による警告の変化も project.changed で届く
        ["autofix-settings", ws, e.projectId],
        // 公開範囲・参加者の変更でマイタスクに出るタスクが変わる
        ["my-tasks", ws],
        ["unread-count", ws],
        ["notifications", ws],
      ];
    case "notification.changed":
      return [
        ["notifications", ws],
        ["unread-count", ws],
      ];
  }
}

/** ワークスペースのイベントを受けて、該当するクエリを無効にする。 */
export function useWorkspaceEvents(workspaceId: string): void {
  const { events } = useApp();
  const queryClient = useQueryClient();
  const navigate = useNavigate();

  useEffect(() => {
    // ワークスペースから外れた。revoked の受信と、接続時の 403/404 で同じ扱いにする。
    // / は一覧を取り直してから行き先を決めるので、外れたワークスペースへ戻らない
    const left = () => {
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      showNotice("このワークスペースのメンバーではなくなりました");
      void navigate({ to: "/", replace: true });
    };
    return events(workspaceId, {
      onEvent(e) {
        if (e.type === "membership.revoked") {
          left();
          return;
        }
        for (const queryKey of keysFor(workspaceId, e)) {
          void queryClient.invalidateQueries({ queryKey });
        }
      },
      // 切断中に取りこぼしたイベントがありうるので、このワークスペースのクエリを全部取り直す
      onReconnect() {
        void queryClient.invalidateQueries({ predicate: (q) => q.queryKey[1] === workspaceId });
      },
      onGone: left,
    });
  }, [events, workspaceId, queryClient, navigate]);
}
