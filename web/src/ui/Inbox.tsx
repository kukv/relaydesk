import type { MouseEvent, ReactNode } from "react";
import { cx } from "./cx";

// 受信箱の部品(見本 A-inbox)。日の区切りの見出しと、通知の 1 行

/** 今日・昨日・それ以前の区切り。id を一覧(ul)の aria-labelledby に渡す。 */
export function InboxDayHeading({ id, children }: { id: string; children: ReactNode }) {
  return (
    <h2 id={id} className="m-0 px-4 pt-3 pb-1 text-xs font-semibold text-ink-sub">
      {children}
    </h2>
  );
}

type RowProps = {
  href: string;
  onClick: (e: MouseEvent<HTMLAnchorElement>) => void;
  selected: boolean;
  unread: boolean;
  avatar: ReactNode;
  // リンクの中身(何が起きたか・タスクのキーとタイトル)
  children: ReactNode;
  time: string;
  // 行の右の操作(既読・スヌーズ)。リンクの外に並べる
  actions: ReactNode;
};

/**
 * 通知の 1 行(li)。未読は左に点、選んだ行はアクセントの地と左の帯。リンクと操作のボタンは入れ子にせず並べる。
 * スマホのタップ対象のため行は 44px 以上。
 */
export function InboxRow({ href, onClick, selected, unread, avatar, children, time, actions }: RowProps) {
  return (
    <li
      className={cx(
        "relative flex min-h-11 gap-2.5 border-b border-line-soft py-2.5 pr-3 pl-3",
        selected ? "bg-accent-soft" : "hover:bg-ink/4",
      )}
    >
      {selected && <span aria-hidden="true" className="absolute inset-y-0 left-0 w-0.5 bg-accent" />}
      {unread ? (
        <span role="img" aria-label="未読" className="mt-2 size-1.5 shrink-0 rounded-full bg-accent" />
      ) : (
        <span aria-hidden="true" className="size-1.5 shrink-0" />
      )}
      <span className="mt-0.5">{avatar}</span>
      <a
        href={href}
        onClick={onClick}
        aria-current={selected ? "true" : undefined}
        className="flex min-w-0 flex-1 flex-col gap-0.5 text-ink no-underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
      >
        {children}
      </a>
      <div className="flex shrink-0 flex-col items-end gap-1">
        <span className="text-xs text-ink-sub tabular-nums">{time}</span>
        <div className="flex gap-0.5">{actions}</div>
      </div>
    </li>
  );
}

/** 行の中の「何が起きたか」(種類の印 + 文)。未読は印をアクセントの色にする。 */
export function InboxRowEvent({ icon, unread, children }: { icon: ReactNode; unread: boolean; children: ReactNode }) {
  return (
    <span className="flex items-center gap-1.5 text-xs text-ink-sub">
      <span aria-hidden="true" className={cx("flex", unread ? "text-accent-hover" : "text-ink-sub")}>
        {icon}
      </span>
      <span className="min-w-0 truncate">{children}</span>
    </span>
  );
}

/** 行の中のタスク(キー + タイトル)。未読はタイトルを太く。 */
export function InboxRowTask({ taskKey, title, unread }: { taskKey: string; title: string; unread: boolean }) {
  return (
    <span className="flex min-w-0 items-baseline gap-1.5">
      <span className="shrink-0 text-xs text-ink-sub tabular-nums">{taskKey}</span>
      <span className={cx("min-w-0 truncate text-sm", unread ? "font-semibold" : "font-medium")}>{title}</span>
    </span>
  );
}
