import { Plus } from "lucide-react";
import { useId, useState } from "react";
import { spaClick } from "../../app/spaLink";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { StatusIcon } from "../../ui/StatusIcon";
import { assigneeName } from "../tasks/assignees";
import { compareKey, type Status, type Task, type Team } from "../tasks/view";
import { CreateTaskDialog } from "../tasks/CreateTaskDialog";
import type { Member } from "../workspace/useMembers";

// 詳細の「子タスク」(見本 A-detail)。子は 2 段までなので、親を持たないタスクだけがこの欄を出す(呼ぶ側が決める)。
// 追加は親を指定した作成ダイアログで作る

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
        <ul className="m-0 list-none overflow-hidden rounded-card border border-line p-0">
          {children.map((child) => {
            const status = statusOf(child);
            const href = `/w/${workspaceId}/tasks/${child.key}`;
            return (
              // スマホは行とリンクをタップ対象 44px にする
              <li
                key={child.id}
                className="flex h-11 items-center gap-2.5 border-b border-line-soft px-3 last:border-b-0 min-[840px]:h-9"
              >
                {status && <StatusIcon category={status.category} color={status.color} size={14} />}
                <a
                  href={href}
                  onClick={(e) => spaClick(e, onNavigate)}
                  className="flex min-w-0 flex-1 items-center gap-2.5 self-stretch text-ink"
                >
                  <span className="w-14 shrink-0 text-ink-sub tabular-nums">{child.key}</span>
                  <span className="truncate font-medium">{child.title}</span>
                </a>
                {child.assignees.slice(0, 1).map((a) => (
                  <Avatar key={a.id} kind={a.kind} name={assigneeName(a, members, teams)} size="sm" />
                ))}
              </li>
            );
          })}
        </ul>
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
