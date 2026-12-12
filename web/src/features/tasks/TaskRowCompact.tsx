import { spaClick } from "../../app/spaLink";
import { Avatar, type AvatarKind } from "../../ui/Avatar";
import { ColorDot } from "../../ui/ColorDot";
import { cx } from "../../ui/cx";
import { LabelChip } from "../../ui/LabelChip";
import { PullRequestBadge, pullRequestTone, type PullRequestCounts } from "./PullRequestBadge";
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
  // 紐づいた PR の数(GitHub 連携が無効なら渡さない)
  pullRequests?: PullRequestCounts;
  // 期限の表示(shortDay)と、期限切れか
  due?: { text: string; overdue: boolean };
};

// スマホの一覧の 1 行(見本 A-mobile)。行全体が詳細へのリンクで、タップ対象は 44px 以上
export function TaskRowCompact({ task, href, onOpen, status, labels, assignees, childCount, pullRequests, due }: Props) {
  const hasPullRequests = pullRequests !== undefined && pullRequestTone(pullRequests) !== null;
  const showMeta = assignees.length > 0 || (childCount !== undefined && childCount.total > 0) || hasPullRequests;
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
          <LabelChip key={l.id} name={l.name} color={l.color} />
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
          {pullRequests && <PullRequestBadge counts={pullRequests} />}
        </span>
      )}
    </a>
  );
}
