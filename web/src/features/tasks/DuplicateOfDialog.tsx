import { Dialog } from "../../ui/Dialog";
import { ErrorState } from "../../ui/ErrorState";
import { Picker } from "../../ui/Picker";
import { Spinner } from "../../ui/Spinner";
import { useTasks } from "./useTasks";
import type { Task } from "./view";

type Props = {
  workspaceId: string;
  // ステータスを変えるタスク。候補は同じプロジェクトの他のタスク
  task: Task;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  // 選んだ重複元のタスクの ID。選ばずに閉じたら呼ばない
  onSelect: (duplicateOf: string) => void;
};

// 重複扱いのステータスにするときに、重複元のタスクを選ばせるダイアログ(一覧のメニュー・ボードのドラッグ・詳細で使う)
export function DuplicateOfDialog({ workspaceId, task, open, onOpenChange, onSelect }: Props) {
  const tasks = useTasks(workspaceId, task.projectId);
  const candidates = (tasks.data ?? []).filter((t) => t.id !== task.id);

  return (
    <Dialog open={open} onOpenChange={onOpenChange} title="重複元のタスクを選ぶ">
      <p className="m-0 mb-2 text-xs text-ink-sub">
        {task.key} を、どのタスクの重複にするかを選んでください
      </p>
      {tasks.isPending ? (
        <div className="flex justify-center p-4 text-ink-sub">
          <Spinner />
        </div>
      ) : tasks.isError ? (
        <ErrorState
          message="タスクを読み込めませんでした"
          onRetry={() => void tasks.refetch()}
          retrying={tasks.isFetching}
        />
      ) : (
        <Picker
          items={candidates}
          getKey={(t) => t.id}
          getLabel={(t) => `${t.key} ${t.title}`}
          selected={[]}
          onChange={([id]) => {
            if (id !== undefined) onSelect(id);
          }}
          placeholder="タスクを探す…"
        />
      )}
    </Dialog>
  );
}
