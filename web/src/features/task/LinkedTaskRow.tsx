import { MoreHorizontal } from "lucide-react";
import type { ReactNode } from "react";
import { spaClick } from "../../app/spaLink";
import { Avatar } from "../../ui/Avatar";
import { cx } from "../../ui/cx";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { StatusIcon } from "../../ui/StatusIcon";
import { assigneeName } from "../tasks/assignees";
import type { Status, Task, Team } from "../tasks/view";
import type { Member } from "../workspace/useMembers";

// 詳細の子タスクと関連の一覧。状態・キー・タイトル・担当者(・メニュー)の列。キーは折り返さず、一番長いものに合わせて幅を取り、
// どの行のタイトルも同じ位置から始める。列の幅は一覧(ul)の grid が決め、行は subgrid でそれに乗る
export function LinkedTaskList({ canEdit, children }: { canEdit: boolean; children: ReactNode }) {
  return (
    <ul
      className={cx(
        "m-0 grid list-none gap-x-2.5 overflow-hidden rounded-card border border-line p-0",
        canEdit
          ? "grid-cols-[max-content_max-content_minmax(0,1fr)_max-content_max-content]"
          : "grid-cols-[max-content_max-content_minmax(0,1fr)_max-content]",
      )}
    >
      {children}
    </ul>
  );
}

export function LinkedTaskRow({
  workspaceId,
  task,
  placeholder = "読み込み中…",
  status,
  members,
  teams,
  onUnlink,
  onNavigate,
}: {
  workspaceId: string;
  // 読み込み中・読めなかったときは undefined
  task: Task | undefined;
  // task が無いときにタイトルの代わりに出す文
  placeholder?: string;
  status: Status | undefined;
  members: Member[];
  teams: Team[];
  // 省くとメニューを出さない(閲覧のみ)
  onUnlink?: () => void;
  onNavigate: (href: string) => void;
}) {
  const assignee = task?.assignees[0];
  return (
    // スマホは行・リンク・メニューのボタンをタップ対象 44px にする
    <li className="col-span-full grid h-11 grid-cols-subgrid items-center border-b border-line-soft px-3 last:border-b-0 min-[840px]:h-9">
      {status ? <StatusIcon category={status.category} color={status.color} size={14} /> : <span />}
      {task ? (
        <a
          href={`/w/${workspaceId}/tasks/${task.key}`}
          onClick={(e) => spaClick(e, onNavigate)}
          className="col-span-2 grid min-w-0 grid-cols-subgrid items-center self-stretch text-ink"
        >
          <span className="whitespace-nowrap text-ink-sub tabular-nums">{task.key}</span>
          <span className="truncate font-medium">{task.title}</span>
        </a>
      ) : (
        <span className="col-span-2 text-ink-sub">{placeholder}</span>
      )}
      {assignee ? <Avatar kind={assignee.kind} name={assigneeName(assignee, members, teams)} size="sm" /> : <span />}
      {onUnlink && (
        <Menu
          trigger={
            <IconButton
              size="sm"
              label={task ? `${task.key} のメニュー` : "メニュー"}
              className="max-[839px]:size-11"
              icon={<MoreHorizontal aria-hidden="true" className="size-3.5" strokeWidth={2} />}
            />
          }
          items={[{ label: "外す", danger: true, onSelect: onUnlink }]}
        />
      )}
    </li>
  );
}
