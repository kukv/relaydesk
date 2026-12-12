import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { ColorDot } from "../../ui/ColorDot";
import { Dialog } from "../../ui/Dialog";
import { Menu } from "../../ui/Menu";
import { Popover } from "../../ui/Popover";
import { SelectionBar } from "../../ui/SelectionBar";
import { TextField } from "../../ui/TextField";
import { assigneeChoices } from "./assignees";
import {
  allHaveAssignee,
  allHaveLabel,
  assigneeToggleAction,
  bulkFailedMessage,
  dueDateAction,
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
  ctx: Pick<ViewContext, "statuses" | "labels" | "members" | "teams">;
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

// 一覧で選んだタスクへの操作(ステータス・ラベル・担当者・期限・削除)
export function BulkActionBar({ workspaceId, projectId, tasks, ctx, onClear }: Props) {
  const bulk = useBulkAction(workspaceId, projectId);
  const [confirmingDelete, setConfirmingDelete] = useState(false);
  const [editingDue, setEditingDue] = useState(false);
  const [dueDate, setDueDate] = useState("");
  const run = (action: BulkAction) => bulk.mutate({ tasks, action });
  // 期限を変えたら枠を閉じ、次に開いたときは空から入れる
  const runDue = (value: string | null) => {
    run(dueDateAction(value));
    setEditingDue(false);
    setDueDate("");
  };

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
  const assigneeItems = assigneeChoices(ctx.members, ctx.teams).map((c) => ({
    key: c.key,
    label: c.label,
    icon: <Avatar kind={c.kind} name={c.label} size="sm" />,
    checked: allHaveAssignee(c.key, tasks),
    onSelect: () => run(assigneeToggleAction({ kind: c.kind, id: c.key }, tasks)),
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
        <Menu
          trigger={
            <Button variant="secondary" size="sm" disabled={bulk.isPending}>
              担当者
            </Button>
          }
          items={assigneeItems}
        />
        <Popover
          trigger={
            <Button variant="secondary" size="sm" disabled={bulk.isPending}>
              期限
            </Button>
          }
          label="期限をまとめて変える"
          open={editingDue}
          onOpenChange={setEditingDue}
        >
          {/* form にして日付欄の Enter でも設定できるようにする */}
          <form
            className="flex flex-col gap-2 p-2"
            onSubmit={(e) => {
              e.preventDefault();
              if (dueDate !== "") runDue(dueDate);
            }}
          >
            <TextField label="期限" type="date" value={dueDate} onChange={(e) => setDueDate(e.target.value)} />
            <div className="flex justify-end gap-2">
              <Button
                variant="secondary"
                size="sm"
                disabled={!tasks.some((t) => t.dueDate !== undefined)}
                onClick={() => runDue(null)}
              >
                期限を消す
              </Button>
              <Button type="submit" variant="primary" size="sm" disabled={dueDate === ""}>
                設定
              </Button>
            </div>
          </form>
        </Popover>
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
