import { Link2, Plus, X } from "lucide-react";
import { useId, useState } from "react";
import { spaClick } from "../../app/spaLink";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { IconButton } from "../../ui/IconButton";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { StatusIcon } from "../../ui/StatusIcon";
import { assigneeName } from "../tasks/assignees";
import { compareKey, type Status, type Task, type Team } from "../tasks/view";
import { CreateTaskDialog } from "../tasks/CreateTaskDialog";
import { useUpdateTask } from "../tasks/useTasks";
import type { Member } from "../workspace/useMembers";

// 詳細の「子タスク」(見本 A-detail)。子は 2 段までなので、親を持たないタスクだけがこの欄を出す(呼ぶ側が決める)。
// 追加は親を指定した作成ダイアログで作る。既存のタスクは、そのタスクの parentId を変えて紐づけ・外しをする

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
  const [linking, setLinking] = useState(false);
  const update = useUpdateTask(workspaceId);
  const children = tasks.filter((t) => t.parentId === task.id).sort(compareKey);
  const statusOf = (t: Task) => statuses.find((s) => s.id === t.statusId);
  const done = children.filter((t) => statusOf(t)?.category === "done").length;
  // 紐づけられるのは、親も子も持たないタスク。別の親の子は黙って付け替えないよう出さない(子の側の「親タスク」で変える)
  const parentIds = new Set(tasks.map((t) => t.parentId));
  const candidates = tasks
    .filter((t) => t.id !== task.id && t.parentId === undefined && !parentIds.has(t.id))
    .sort(compareKey);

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
          <Popover
            label="既存のタスクを子タスクにする"
            open={linking}
            onOpenChange={setLinking}
            trigger={
              <Button variant="ghost" size="sm" aria-label="既存のタスクを子タスクにする">
                <Link2 aria-hidden="true" className="size-3.5" strokeWidth={2} />
                既存を紐づけ
              </Button>
            }
          >
            <Picker
              items={candidates}
              getKey={(t) => t.id}
              getLabel={(t) => `${t.key} ${t.title}`}
              selected={[]}
              onChange={([id]) => {
                const child = candidates.find((t) => t.id === id);
                if (child) update.mutate({ task: child, patch: { parentId: task.id } });
                setLinking(false);
              }}
              placeholder="子タスクにするタスクを探す…"
              emptyText="紐づけられるタスクがありません"
            />
          </Popover>
        )}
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
        // 状態・キー・タイトル・担当者(・外すボタン)の列。キーは折り返さず、一番長いものに合わせて幅を取り、どの行のタイトルも同じ位置から始める。列の幅は一覧(ul)の grid が決め、行は subgrid でそれに乗る
        <ul
          className={`m-0 grid list-none gap-x-2.5 overflow-hidden rounded-card border border-line p-0 ${
            canEdit
              ? "grid-cols-[max-content_max-content_minmax(0,1fr)_max-content_max-content]"
              : "grid-cols-[max-content_max-content_minmax(0,1fr)_max-content]"
          }`}
        >
          {children.map((child) => {
            const status = statusOf(child);
            const href = `/w/${workspaceId}/tasks/${child.key}`;
            const assignee = child.assignees[0];
            return (
              // スマホは行とリンクをタップ対象 44px にする
              <li
                key={child.id}
                className="col-span-full grid h-11 grid-cols-subgrid items-center border-b border-line-soft px-3 last:border-b-0 min-[840px]:h-9"
              >
                {status ? <StatusIcon category={status.category} color={status.color} size={14} /> : <span />}
                <a
                  href={href}
                  onClick={(e) => spaClick(e, onNavigate)}
                  className="col-span-2 grid min-w-0 grid-cols-subgrid items-center self-stretch text-ink"
                >
                  <span className="whitespace-nowrap text-ink-sub tabular-nums">{child.key}</span>
                  <span className="truncate font-medium">{child.title}</span>
                </a>
                {assignee ? <Avatar kind={assignee.kind} name={assigneeName(assignee, members, teams)} size="sm" /> : <span />}
                {canEdit && (
                  <IconButton
                    size="sm"
                    label={`${child.key} を子タスクから外す`}
                    className="max-[839px]:size-11"
                    onClick={() => update.mutate({ task: child, patch: { parentId: null } })}
                    icon={<X aria-hidden="true" className="size-3.5" strokeWidth={2} />}
                  />
                )}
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
