import { Dialog } from "../../ui/Dialog";
import { Picker } from "../../ui/Picker";
import { StatusIcon } from "../../ui/StatusIcon";
import type { Status, Task } from "../tasks/view";

type Props = {
  title: string;
  placeholder: string;
  // 選べるタスク(絞り込みと並べ替えは呼ぶ側がする)
  candidates: Task[];
  statuses: Status[];
  onClose: () => void;
  onSelect: (task: Task) => void;
};

// 同じプロジェクトのタスクから、子タスクや親タスクにするものを選ぶダイアログ。選んだら閉じる
export function LinkTaskDialog({ title, placeholder, candidates, statuses, onClose, onSelect }: Props) {
  return (
    <Dialog open onOpenChange={onClose} title={title}>
      <Picker
        items={candidates}
        getKey={(t) => t.id}
        getLabel={(t) => `${t.key} ${t.title}`}
        renderItem={(t) => {
          const status = statuses.find((s) => s.id === t.statusId);
          return (
            <>
              {status && <StatusIcon category={status.category} color={status.color} size={14} decorative />}
              <span className="truncate">
                {t.key} {t.title}
              </span>
            </>
          );
        }}
        selected={[]}
        onChange={([id]) => {
          const task = candidates.find((t) => t.id === id);
          if (task) onSelect(task);
          onClose();
        }}
        placeholder={placeholder}
        emptyText="選べるタスクがありません"
        autoFocus
      />
    </Dialog>
  );
}
