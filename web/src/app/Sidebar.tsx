import { Bot, CircleCheck, Inbox, Lock, MoreHorizontal, Plus, Search, Settings, Users } from "lucide-react";
import type { ReactNode } from "react";
import { ProjectStatusIcon } from "../features/project/ProjectLayout";
import { activeProjects, useProjects } from "../features/project/useProjects";
import { useSession } from "../features/session/useSession";
import { useTeams } from "../features/tasks/useTasks";
import { useMembers, useMyRole } from "../features/workspace/useMembers";
import { useUnreadCount } from "../features/workspace/useUnreadCounts";
import { WorkspaceSwitcher } from "../features/workspace/WorkspaceSwitcher";
import { Badge } from "../ui/Badge";
import { cx } from "../ui/cx";
import { IconButton } from "../ui/IconButton";
import { Kbd } from "../ui/Kbd";
import { AccountAvatar, AccountMenu } from "./AccountMenu";
import { spaClick } from "./spaLink";

const icon = "size-4 shrink-0";

const itemClass = (active: boolean) =>
  cx(
    "flex items-center gap-2.5 rounded-control px-2 py-1.5 text-ink hover:bg-ink/6 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
    active ? "bg-side-selected font-semibold [&>svg]:text-accent-hover" : "[&>svg]:text-ink-sub",
  );

function NavLink({
  href,
  active,
  onNavigate,
  children,
}: {
  href: string;
  active: boolean;
  onNavigate: (href: string) => void;
  children: ReactNode;
}) {
  return (
    <a
      href={href}
      aria-current={active ? "page" : undefined}
      onClick={(e) => spaClick(e, onNavigate)}
      className={itemClass(active)}
    >
      {children}
    </a>
  );
}

// 「プロジェクト」「ワークスペース」の区分のラベル
function SectionLabel({ children, action }: { children: string; action?: ReactNode }) {
  return (
    <div className="flex min-h-6 items-center justify-between pr-1 pb-1 pl-2">
      <span className="text-2xs font-semibold tracking-wider text-ink-sub">{children}</span>
      {action}
    </div>
  );
}

/** 広い画面のサイドメニュー(デザイン §8.1、見本の <nav aria-label="メインメニュー">)。 */
export function Sidebar({
  workspaceId,
  pathname,
  onNavigate,
  onSearch,
  onCreateProject,
  onSignOut,
}: {
  workspaceId: string;
  pathname: string;
  onNavigate: (href: string) => void;
  onSearch: () => void;
  // 「プロジェクトを作る」(+)。ダイアログは Shell が持つ
  onCreateProject: () => void;
  onSignOut: () => void;
}) {
  const me = useSession().data;
  const unread = useUnreadCount(workspaceId).data ?? 0;
  const allProjects = useProjects(workspaceId).data ?? [];
  const projects = activeProjects(allProjects);
  const archivedCount = allProjects.length - projects.length;
  const members = useMembers(workspaceId).data;
  const myRole = useMyRole(workspaceId);
  const teams = useTeams(workspaceId).data;
  const agents = members?.filter((m) => m.principal.kind === "agent").length;

  const base = `/w/${workspaceId}`;
  const at = (path: string) => pathname === `${base}${path}` || pathname.startsWith(`${base}${path}/`);

  return (
    <nav
      aria-label="メインメニュー"
      className="flex h-full w-[232px] shrink-0 flex-col gap-[18px] overflow-y-auto border-r border-line bg-side px-2.5 py-3"
    >
      <WorkspaceSwitcher workspaceId={workspaceId} onSwitch={(id) => onNavigate(`/w/${id}/inbox`)} />

      <div className="flex flex-col gap-px">
        <NavLink href={`${base}/inbox`} active={at("/inbox")} onNavigate={onNavigate}>
          <Inbox aria-hidden="true" className={icon} strokeWidth={1.8} />
          <span className="flex-1">Inbox</span>
          {unread > 0 && <Badge>{unread}</Badge>}
        </NavLink>
        <NavLink href={`${base}/my-tasks`} active={at("/my-tasks")} onNavigate={onNavigate}>
          <CircleCheck aria-hidden="true" className={icon} strokeWidth={1.8} />
          <span className="flex-1">マイタスク</span>
        </NavLink>
        <button type="button" onClick={onSearch} aria-keyshortcuts="/" className={cx(itemClass(false), "w-full text-left")}>
          <Search aria-hidden="true" className={icon} strokeWidth={1.8} />
          <span className="flex-1">検索</span>
          <Kbd>/</Kbd>
        </button>
      </div>

      <div className="flex flex-col gap-px">
        <SectionLabel
          action={
            (myRole === "admin" || myRole === "member") && (
              <IconButton
                size="sm"
                label="プロジェクトを作る"
                onClick={onCreateProject}
                icon={<Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />}
              />
            )
          }
        >
          プロジェクト
        </SectionLabel>
        {projects.map((p) => (
          <NavLink
            key={p.id}
            href={`${base}/projects/${p.id}/tasks`}
            active={at(`/projects/${p.id}`)}
            onNavigate={onNavigate}
          >
            <span className="flex w-4 shrink-0 justify-center">
              <ProjectStatusIcon status={p.status} label />
            </span>
            <span className="min-w-0 flex-1 truncate">{p.name}</span>
            {p.visibility === "private" && (
              <Lock role="img" aria-label="非公開" className="size-3 shrink-0 text-ink-sub" strokeWidth={2} />
            )}
          </NavLink>
        ))}
        {archivedCount > 0 && (
          // アーカイブ済みはここから一覧ページ(開く・解除する入口)へ行く
          <NavLink href={`${base}/projects`} active={pathname === `${base}/projects`} onNavigate={onNavigate}>
            <span className="flex-1 text-ink-sub">アーカイブ済み({archivedCount})</span>
          </NavLink>
        )}
      </div>

      <div className="flex flex-col gap-px">
        <SectionLabel>ワークスペース</SectionLabel>
        <NavLink href={`${base}/teams`} active={at("/teams")} onNavigate={onNavigate}>
          <Users aria-hidden="true" className={icon} strokeWidth={1.8} />
          <span className="flex-1">チーム</span>
          {teams !== undefined && <span className="text-2xs text-ink-sub tabular-nums">{teams.length}</span>}
        </NavLink>
        <NavLink href={`${base}/agents`} active={at("/agents")} onNavigate={onNavigate}>
          <Bot aria-hidden="true" className={icon} strokeWidth={1.8} />
          <span className="flex-1">エージェント</span>
          {agents !== undefined && <span className="text-2xs text-ink-sub tabular-nums">{agents}</span>}
        </NavLink>
        <NavLink href={`${base}/settings/general`} active={at("/settings")} onNavigate={onNavigate}>
          <Settings aria-hidden="true" className={icon} strokeWidth={1.8} />
          <span className="flex-1">設定</span>
        </NavLink>
      </div>

      <div className="mt-auto flex items-center gap-2.5 border-t border-line px-1 pt-2.5">
        {me && <AccountAvatar name={me.displayName} ringClassName="ring-side" />}
        <span className="min-w-0 flex-1 truncate font-medium">{me?.displayName}</span>
        <AccountMenu
          icon={<MoreHorizontal aria-hidden="true" className="size-4" strokeWidth={1.8} />}
          onNavigate={onNavigate}
          onSignOut={onSignOut}
        />
      </div>
    </nav>
  );
}
