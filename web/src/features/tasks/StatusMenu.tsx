import { useState, type ReactNode } from "react";
import { ColorDot } from "../../ui/ColorDot";
import { Menu } from "../../ui/Menu";
import { DuplicateOfDialog } from "./DuplicateOfDialog";
import { statusChangePatch, type TaskUpdateInput } from "./useTasks";
import type { Status, Task } from "./view";

type Props = {
  workspaceId: string;
  task: Task;
  statuses: Status[];
  // 変える内容(statusChangePatch の結果)。重複扱いなら重複元を選んだ後にだけ呼ぶ
  onChange: (patch: TaskUpdateInput) => void;
  // ボタンの部品を 1 つ渡す(Menu の trigger)
  trigger: ReactNode;
  // 渡すと開閉を画面が持つ(一覧の S キー)
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
};

// ステータスを選ぶメニュー。重複扱いのステータス(Duplicate)を選んだら、同じプロジェクトのタスクから重複元を選ばせてから送る。
// ダイアログはメニューの外に置く(メニューが閉じてもダイアログは残る)
export function StatusMenu({ workspaceId, task, statuses, onChange, trigger, open, onOpenChange }: Props) {
  const [duplicateStatus, setDuplicateStatus] = useState<Status | null>(null);
  const items = [...statuses]
    .sort((a, b) => a.position - b.position)
    .map((s) => ({
      key: s.id,
      label: s.name,
      icon: <ColorDot color={s.color} />,
      checked: s.id === task.statusId,
      onSelect: () => {
        if (s.id === task.statusId) return;
        if (s.duplicate) setDuplicateStatus(s);
        else onChange(statusChangePatch(s));
      },
    }));

  return (
    <>
      <Menu trigger={trigger} items={items} open={open} onOpenChange={onOpenChange} />
      {/* 行ごとに一覧の取得を購読しないよう、開くときだけ描く */}
      {duplicateStatus !== null && (
        <DuplicateOfDialog
          workspaceId={workspaceId}
          task={task}
          open
          onOpenChange={(next) => {
            if (!next) setDuplicateStatus(null);
          }}
          onSelect={(duplicateOf) => {
            onChange(statusChangePatch(duplicateStatus, duplicateOf));
            setDuplicateStatus(null);
          }}
        />
      )}
    </>
  );
}
