import { spaClick } from "../../app/spaLink";
import { Avatar, type AvatarKind } from "../../ui/Avatar";
import { ColorDot } from "../../ui/ColorDot";
import { cx } from "../../ui/cx";
import type { Label, Status, Task } from "./view";

export type ChildCount = { done: number; total: number };

type Props = {
  task: Task;
  href: string;
  onOpen: () => void;
  status?: Status;
  labels: Label[];
  assignees: { kind: AvatarKind; name: string }[];
  childCount?: ChildCount;
  // 期限の表示(shortDay)と、期限切れか
  due?: { text: string; overdue: boolean };
};

// スマホの一覧の 1 行(見本 A-mobile)。行全体が詳細へのリンクで、タップ対象は 44px 以上
export function TaskRowCompact({ task, href, onOpen, status, labels, assignees, childCount, due }: Props) {
  const showMeta = assignees.length > 0 || (childCount !== undefined && childCount.total > 0);
  return (
    <a
      href={href}
      onClick={(e) => spaClick(e, onOpen)}
      className="flex min-h-11 flex-col gap-1 border-b border-line-soft px-3 py-2.5 text-ink no-underline last:border-b-0 hover:bg-ink/4 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent"
    >
      <span className="flex items-center gap-1.5 text-xs text-ink-sub">
        <span className="tabular-nums">{task.key}</span>
        {status && (
          <>
            <ColorDot color={status.color} />
            {status.name}
          </>
        )}
        {labels.map((l) => (
          <span key={l.id} className="inline-flex items-center gap-1 rounded-chip bg-ink/6 px-1.5 text-2xs text-ink">
            <ColorDot color={l.color} />
            {l.name}
          </span>
        ))}
        {due && (
          <span className={cx("ml-auto tabular-nums", due.overdue && "font-medium text-danger-ink")}>
            {due.overdue && <span className="sr-only">期限切れ </span>}
            {due.text}
          </span>
        )}
      </span>
      <span className="text-sm font-medium">{task.title}</span>
      {showMeta && (
        <span className="flex items-center gap-2 text-xs text-ink-sub">
          {assignees.map((a, i) => (
            <span key={i} className="inline-flex items-center gap-1.5">
              <Avatar kind={a.kind} name={a.name} size="sm" />
              {a.name}
            </span>
          ))}
          {childCount !== undefined && childCount.total > 0 && (
            <span className="tabular-nums">
              子タスク {childCount.done}/{childCount.total}
            </span>
          )}
        </span>
      )}
    </a>
  );
}
