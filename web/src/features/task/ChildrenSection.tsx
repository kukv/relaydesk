import { Plus } from "lucide-react";
import { useId, useState } from "react";
import { Button } from "../../ui/Button";
import { compareKey, type Status, type Task, type Team } from "../tasks/view";
import { CreateTaskDialog } from "../tasks/CreateTaskDialog";
import { useUpdateTask } from "../tasks/useTasks";
import type { Member } from "../workspace/useMembers";
import { LinkedTaskList, LinkedTaskRow } from "./LinkedTaskRow";

// 詳細の「子タスク」(見本 A-detail)。子は 2 段までなので、親を持たないタスクだけがこの欄を出す(呼ぶ側が決める)。
// 追加は親を指定した作成ダイアログで作る。既存のタスクの紐づけは「その他の操作」(TaskPage)から、外すのは行のメニューから行う

type Props = {
  workspaceId: string;
  task: Task;
  // 同じプロジェクトのタスクの全件(子タスクはここから parentId で引く)
  tasks: Task[];
  statuses: Status[];
  members: Member[];
  teams: Team[];
  canEdit: boolean;
  onNavigate: (href: string) => void;
};

export function ChildrenSection({ workspaceId, task, tasks, statuses, members, teams, canEdit, onNavigate }: Props) {
  const headingId = useId();
  const [creating, setCreating] = useState(false);
  const update = useUpdateTask(workspaceId);
  const children = tasks.filter((t) => t.parentId === task.id).sort(compareKey);
  const statusOf = (t: Task) => statuses.find((s) => s.id === t.statusId);
  const done = children.filter((t) => statusOf(t)?.category === "done").length;

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2">
      <div className="flex items-center gap-2.5">
        <h2 id={headingId} className="m-0 text-ui font-semibold">
          子タスク
        </h2>
        {children.length > 0 && (
          <span className="text-xs text-ink-sub tabular-nums">
            {done}/{children.length} 完了
          </span>
        )}
        <span className="flex-1" />
        {canEdit && (
          <Button variant="ghost" size="sm" aria-label="子タスクを追加" onClick={() => setCreating(true)}>
            <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
            追加
          </Button>
        )}
      </div>
      {children.length === 0 ? (
        <p className="m-0 text-xs text-ink-sub">子タスクはありません</p>
      ) : (
        <LinkedTaskList canEdit={canEdit}>
          {children.map((child) => (
            <LinkedTaskRow
              key={child.id}
              workspaceId={workspaceId}
              task={child}
              status={statusOf(child)}
              members={members}
              teams={teams}
              onUnlink={canEdit ? () => update.mutate({ task: child, patch: { parentId: null } }) : undefined}
              onNavigate={onNavigate}
            />
          ))}
        </LinkedTaskList>
      )}
      <CreateTaskDialog
        workspaceId={workspaceId}
        projectId={task.projectId}
        parentId={task.id}
        open={creating}
        onOpenChange={setCreating}
      />
    </section>
  );
}
