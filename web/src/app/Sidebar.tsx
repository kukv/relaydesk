import { useQuery } from "@tanstack/react-query";
import { Bot, CircleCheck, Inbox, Lock, MoreHorizontal, Plus, Search, Settings, Users } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useProjects } from "../features/project/useProjects";
import { useSession } from "../features/session/useSession";
import { useMembers, useMyRole } from "../features/workspace/useMembers";
import { useUnreadCount } from "../features/workspace/useUnreadCounts";
import { WorkspaceSwitcher } from "../features/workspace/WorkspaceSwitcher";
import { activateTheme, getThemePref, setThemePref, type ThemePref } from "../theme/theme";
import { Avatar } from "../ui/Avatar";
import { Badge } from "../ui/Badge";
import { cx } from "../ui/cx";
import { IconButton } from "../ui/IconButton";
import { Kbd } from "../ui/Kbd";
import { Menu, type MenuItem } from "../ui/Menu";
import { useApp } from "./AppProviders";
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

const themes: { value: ThemePref; label: string }[] = [
  { value: "light", label: "ライト" },
  { value: "dark", label: "ダーク" },
  { value: "system", label: "OS に従う" },
];

/** 広い画面のサイドメニュー(デザイン §8.1、見本の <nav aria-label="メインメニュー">)。 */
export function Sidebar({
  workspaceId,
  pathname,
  onNavigate,
  onSignOut,
}: {
  workspaceId: string;
  pathname: string;
  onNavigate: (href: string) => void;
  onSignOut: () => void;
}) {
  const { api } = useApp();
  const me = useSession().data;
  const unread = useUnreadCount(workspaceId).data ?? 0;
  const projects = useProjects(workspaceId).data ?? [];
  const members = useMembers(workspaceId).data;
  const myRole = useMyRole(workspaceId);
  // チームの件数だけを使う。一覧の hook(useTeams)は Task 7 で足すので、同じキーで取る
  const teams = useQuery({
    queryKey: ["teams", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/teams", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty teams response");
      }
      return data;
    },
  }).data;
  const agents = members?.filter((m) => m.principal.kind === "agent").length;
  const [theme, setTheme] = useState(getThemePref);

  const base = `/w/${workspaceId}`;
  const at = (path: string) => pathname === `${base}${path}` || pathname.startsWith(`${base}${path}/`);

  const chooseTheme = (p: ThemePref) => {
    setThemePref(p);
    activateTheme(p);
    setTheme(p);
  };
  const accountItems: MenuItem[] = [
    ...themes.map((t) => ({ label: t.label, checked: theme === t.value, onSelect: () => chooseTheme(t.value) })),
    "separator",
    ...(me?.systemAdmin ? [{ label: "システム管理", onSelect: () => onNavigate("/admin") }] : []),
    { label: "サインアウト", onSelect: onSignOut },
  ];

  return (
    <nav
      aria-label="メインメニュー"
      className="flex h-full w-[232px] shrink-0 flex-col gap-[18px] overflow-y-auto border-r border-line bg-side px-2.5 py-3"
    >
      <WorkspaceSwitcher workspaceId={workspaceId} onSwitch={(id) => onNavigate(`/w/${id}/inbox`)} />

      <div className="flex flex-col gap-px">
        <NavLink href={`${base}/inbox`} active={at("/inbox")} onNavigate={onNavigate}>
          <Inbox aria-hidden="true" className={icon} strokeWidth={1.8} />
          <span className="flex-1">受信箱</span>
          {unread > 0 && <Badge>{unread}</Badge>}
        </NavLink>
        <NavLink href={`${base}/my-tasks`} active={at("/my-tasks")} onNavigate={onNavigate}>
          <CircleCheck aria-hidden="true" className={icon} strokeWidth={1.8} />
          <span className="flex-1">マイタスク</span>
        </NavLink>
        {/* 押して検索のダイアログを開く処理と / のショートカットは Task 16 で足す */}
        <button type="button" className={cx(itemClass(false), "w-full text-left")}>
          <Search aria-hidden="true" className={icon} strokeWidth={1.8} />
          <span className="flex-1">検索</span>
          <Kbd>/</Kbd>
        </button>
      </div>

      <div className="flex flex-col gap-px">
        <SectionLabel
          action={
            (myRole === "admin" || myRole === "member") && (
              // 作成のダイアログ(CreateProjectDialog)は Task 17 で足す
              <IconButton
                size="sm"
                label="プロジェクトを作る"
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
            {/* Project に色が無いので、見本の色の四角は中立の色で出す */}
            <span aria-hidden="true" className="flex w-4 shrink-0 justify-center">
              <span className="size-[9px] rounded-[3px] bg-ink-sub" />
            </span>
            <span className="min-w-0 flex-1 truncate">{p.name}</span>
            {p.visibility === "private" && (
              <Lock role="img" aria-label="非公開" className="size-3 shrink-0 text-ink-sub" strokeWidth={2} />
            )}
          </NavLink>
        ))}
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
        {me && <Avatar kind="user" name={me.displayName} />}
        <span className="min-w-0 flex-1 truncate font-medium">{me?.displayName}</span>
        <Menu
          trigger={
            <IconButton
              size="sm"
              label="アカウントのメニュー"
              icon={<MoreHorizontal aria-hidden="true" className="size-4" strokeWidth={1.8} />}
            />
          }
          items={accountItems}
        />
      </div>
    </nav>
  );
}
