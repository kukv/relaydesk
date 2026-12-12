import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { Button } from "../../ui/Button";
import { ColorDot } from "../../ui/ColorDot";
import { Dialog } from "../../ui/Dialog";
import { Menu } from "../../ui/Menu";
import { SelectionBar } from "../../ui/SelectionBar";
import {
  allHaveLabel,
  bulkFailedMessage,
  labelToggleAction,
  runBulk,
  statusAction,
  type BulkAction,
} from "./bulk";
import type { Task, ViewContext } from "./view";

type Props = {
  workspaceId: string;
  projectId: string;
  // 選んだタスク(1 件以上)
  tasks: Task[];
  ctx: Pick<ViewContext, "statuses" | "labels">;
  onClear: () => void;
};

// 一括操作を実行する。失敗が混じっても一覧と各タスクを取り直し、失敗があれば通知する
export function useBulkAction(workspaceId: string, projectId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ tasks, action }: { tasks: Task[]; action: BulkAction }) =>
      runBulk(api, workspaceId, tasks, action),
    // 取り直しが終わるまで isPending を保ち、古い一覧のまま次の操作をさせない
    // (ラベルは配列ごと置き換わるので、古い labelIds から計算すると直前の変更を消してしまう)
    onSuccess: (result, { tasks, action }) => {
      const invalidate = (queryKey: unknown[]) => queryClient.invalidateQueries({ queryKey });
      const failedIds = new Set(result.failed.map((f) => f.task.id));
      const pending = [invalidate(["tasks", workspaceId, projectId]), invalidate(["my-tasks", workspaceId])];
      for (const { id } of tasks) {
        // 消せたタスクだけ詳細のキャッシュを捨てる。失敗したものは残っているので取り直す
        if (action.kind === "delete" && !failedIds.has(id)) {
          queryClient.removeQueries({ queryKey: ["task", workspaceId, id] });
        } else {
          pending.push(invalidate(["task", workspaceId, id]));
        }
        pending.push(invalidate(["activities", workspaceId, id]), invalidate(["relations", workspaceId, id]));
      }
      const message = bulkFailedMessage(action, result);
      if (message !== null) showNotice(message);
      return Promise.all(pending);
    },
  });
}

// 一覧で選んだタスクへの操作(ステータス・ラベル・削除)
export function BulkActionBar({ workspaceId, projectId, tasks, ctx, onClear }: Props) {
  const bulk = useBulkAction(workspaceId, projectId);
  const [confirmingDelete, setConfirmingDelete] = useState(false);
  const run = (action: BulkAction) => bulk.mutate({ tasks, action });

  const statusItems = [...ctx.statuses]
    .filter((s) => !s.duplicate)
    .sort((a, b) => a.position - b.position)
    .map((s) => ({
      key: s.id,
      label: s.name,
      icon: <ColorDot color={s.color} />,
      onSelect: () => run(statusAction(s.id)),
    }));
  const labelItems = ctx.labels.map((l) => ({
    key: l.id,
    label: l.name,
    icon: <ColorDot color={l.color} />,
    checked: allHaveLabel(l.id, tasks),
    onSelect: () => run(labelToggleAction(l.id, tasks)),
  }));

  return (
    <>
      <SelectionBar count={tasks.length} onClear={onClear}>
        <Menu
          trigger={
            <Button variant="secondary" size="sm" disabled={bulk.isPending}>
              ステータス
            </Button>
          }
          items={statusItems}
        />
        <Menu
          trigger={
            <Button variant="secondary" size="sm" disabled={bulk.isPending}>
              ラベル
            </Button>
          }
          items={labelItems}
        />
        <Button variant="secondary" size="sm" disabled={bulk.isPending} onClick={() => setConfirmingDelete(true)}>
          <span className="text-danger-ink">削除</span>
        </Button>
      </SelectionBar>
      <Dialog
        open={confirmingDelete}
        onOpenChange={setConfirmingDelete}
        title={`${tasks.length} 件のタスクを削除しますか?`}
        footer={
          <>
            <Button variant="secondary" onClick={() => setConfirmingDelete(false)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              onClick={() => {
                run({ kind: "delete" });
                setConfirmingDelete(false);
              }}
            >
              削除
            </Button>
          </>
        }
      >
        ラベル・担当者・関連・履歴も消えます。元に戻せません
      </Dialog>
    </>
  );
}
