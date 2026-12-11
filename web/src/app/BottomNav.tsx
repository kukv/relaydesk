import { CircleCheck, FolderKanban, Inbox, Search } from "lucide-react";
import type { ReactNode } from "react";
import { useUnreadCount } from "../features/workspace/useUnreadCounts";
import { cx } from "../ui/cx";
import { spaClick } from "./spaLink";

// 1 項目の高さは 60px(タップ対象 44px 以上)。下の 8px は見本と同じ余白
const itemClass = (active: boolean) =>
  cx(
    "relative flex h-[60px] w-full flex-col items-center justify-center gap-[3px] text-2xs focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent",
    active ? "font-semibold text-accent-hover" : "text-ink-sub",
  );

/** スマホ(840px 未満)の下部メニュー(見本 A-mobile.dc.html)。 */
export function BottomNav({
  workspaceId,
  pathname,
  onNavigate,
  onSearch,
}: {
  workspaceId: string;
  pathname: string;
  onNavigate: (href: string) => void;
  onSearch: () => void;
}) {
  const unread = useUnreadCount(workspaceId).data ?? 0;
  const base = `/w/${workspaceId}`;
  const at = (path: string) => pathname === `${base}${path}` || pathname.startsWith(`${base}${path}/`);

  const link = (href: string, active: boolean, children: ReactNode) => (
    <a
      href={href}
      aria-current={active ? "page" : undefined}
      onClick={(e) => spaClick(e, onNavigate)}
      className={itemClass(active)}
    >
      {children}
    </a>
  );

  return (
    <nav aria-label="下部メニュー" className="h-[68px] shrink-0 border-t border-line bg-surface pb-2">
      <ul className="m-0 grid list-none grid-cols-4 p-0">
        <li>
          {link(
            `${base}/inbox`,
            at("/inbox"),
            <>
              <Inbox aria-hidden="true" className="size-5" strokeWidth={1.8} />
              受信箱
              {unread > 0 && (
                <span className="absolute top-2 left-[calc(50%+6px)] rounded-full bg-accent px-[5px] text-[10px] leading-4 font-semibold text-on-accent tabular-nums">
                  {unread}
                </span>
              )}
            </>,
          )}
        </li>
        <li>
          {link(
            `${base}/my-tasks`,
            at("/my-tasks"),
            <>
              <CircleCheck aria-hidden="true" className="size-5" strokeWidth={1.8} />
              マイタスク
            </>,
          )}
        </li>
        <li>
          {link(
            `${base}/projects`,
            at("/projects"),
            <>
              <FolderKanban aria-hidden="true" className="size-5" strokeWidth={1.8} />
              プロジェクト
            </>,
          )}
        </li>
        <li>
          <button type="button" onClick={onSearch} className={itemClass(false)}>
            <Search aria-hidden="true" className="size-5" strokeWidth={1.8} />
            検索
          </button>
        </li>
      </ul>
    </nav>
  );
}
