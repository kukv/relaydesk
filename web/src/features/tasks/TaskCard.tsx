import { ListTree } from "lucide-react";
import type { HTMLAttributes, Ref } from "react";
import { spaClick } from "../../app/spaLink";
import type { AvatarKind } from "../../ui/Avatar";
import { AvatarStack } from "../../ui/AvatarStack";
import { BoardCard } from "../../ui/Board";
import { cx } from "../../ui/cx";
import { LabelChip } from "../../ui/LabelChip";
import { PullRequestBadge, type PullRequestCounts } from "./PullRequestBadge";
import type { ChildCount } from "./TaskRowCompact";
import type { Label, Task } from "./view";

type Props = {
  task: Task;
  // 詳細へのリンク。ドラッグ中に指に付いてくるカード(lifted)では省く
  href?: string;
  onOpen?: () => void;
  labels: Label[];
  assignees: { kind: AvatarKind; name: string }[];
  childCount?: ChildCount;
  // 紐づいた PR の数(GitHub 連携が無効なら渡さない)
  pullRequests?: PullRequestCounts;
  // 期限の表示(shortDay)と、期限切れか
  due?: { text: string; overdue: boolean };
  variant?: "default" | "lifted" | "placeholder";
  // ドラッグのつまみ(useDraggable の ref と listeners)
  ref?: Ref<HTMLAnchorElement>;
  dragProps?: HTMLAttributes<HTMLAnchorElement>;
};

// ボードのカード(見本 A-board): 番号・タイトル・ラベル・子タスクの数・期限・担当者
export function TaskCard({
  task,
  href,
  onOpen,
  labels,
  assignees,
  childCount,
  pullRequests,
  due,
  variant,
  ref,
  dragProps,
}: Props) {
  return (
    <BoardCard
      ref={ref}
      {...dragProps}
      href={href}
      onClick={onOpen && ((e) => spaClick(e, onOpen))}
      variant={variant}
      aria-hidden={variant === "lifted" ? true : undefined}
    >
      <span className="text-2xs text-ink-sub tabular-nums">{task.key}</span>
      <span className="leading-snug font-medium">{task.title}</span>
      {labels.length > 0 && (
        <span className="flex flex-wrap gap-1.5">
          {labels.map((l) => (
            <LabelChip key={l.id} name={l.name} color={l.color} />
          ))}
        </span>
      )}
      <span className="flex items-center gap-2 text-2xs text-ink-sub">
        {childCount && (
          <span className="flex items-center gap-0.5 tabular-nums">
            <ListTree aria-hidden="true" className="size-3" strokeWidth={2} />
            <span className="sr-only">子タスク </span>
            {childCount.done}/{childCount.total}
          </span>
        )}
        {pullRequests && <PullRequestBadge counts={pullRequests} />}
        <span className={cx("flex-1 tabular-nums", due?.overdue && "font-medium text-danger-ink")}>
          {due && (due.overdue ? `${due.text} 期限切れ` : due.text)}
        </span>
        {assignees.length > 0 ? <AvatarStack items={assignees} max={3} /> : <span>未割り当て</span>}
      </span>
    </BoardCard>
  );
}
